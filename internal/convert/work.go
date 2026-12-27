package convert

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

var (
	errHeld      = errors.New("it is not the time for this")
	errCancelled = errors.New("cancelled")
)

// system may see every library whose module is on.
var system = auth.User{Role: auth.RoleAdmin, AllLibraries: true}

// dispatch hands queued tasks to every computer that has room.
func (s *service) dispatch(ctx context.Context, wg *sync.WaitGroup) error {
	set, err := s.settings(ctx)
	if err != nil {
		return err
	}
	// Moving files takes no effort, so it does not wait for quiet hours.
	open, err := s.tasks(ctx, `status IN ('ready','undoing') AND run_at <= ?`, db.Now())
	if err != nil {
		return err
	}
	for _, t := range open {
		if t.status == "undoing" {
			err = s.undo(ctx, t.id)
		} else {
			err = s.swap(ctx, t.id)
		}
		s.log(ctx, "could not finish a conversion", err)
	}
	limits, err := s.workerSettings(ctx)
	if err != nil {
		return err
	}
	for id, w := range s.Nodes.Workers() {
		why, err := s.waiting(ctx, set, id)
		if err != nil {
			return err
		}
		if why != "" {
			if set.StopNow || set.Paused {
				s.stopAll(id)
			}
			continue
		}
		own := s.limits(limits, id)
		for s.busy(id, false) < own.Limit {
			t, err := s.claim(ctx, "convert", id)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
			s.start(ctx, wg, t, id, func(ctx context.Context) { s.convert(ctx, t, id, w, own) })
		}
		// Checks run on the main host, which can read every file.
		if id == nodes.LocalID && s.busy(id, true) == 0 {
			t, err := s.claim(ctx, "check", id)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			s.start(ctx, wg, t, id, func(ctx context.Context) { s.check(ctx, t) })
		}
	}
	return nil
}

func (s *service) busy(worker int64, check bool) (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.running {
		if r.worker == worker && r.check == check {
			n++
		}
	}
	return n
}

func (s *service) stopAll(worker int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.running {
		if r.worker == worker {
			r.cancel(errHeld)
		}
	}
}

func (s *service) start(ctx context.Context, wg *sync.WaitGroup, t task, worker int64, work func(context.Context)) {
	ctx, cancel := context.WithCancelCause(ctx)
	s.mu.Lock()
	s.running[t.id] = &running{worker, t.kind == "check", cancel}
	s.mu.Unlock()
	s.changed()
	wg.Go(func() {
		defer func() {
			cancel(nil)
			s.mu.Lock()
			delete(s.running, t.id)
			s.mu.Unlock()
			s.changed()
			s.signal()
		}()
		work(ctx)
	})
}

// claim takes the next task whose file can be reached. A computer prefers its
// own files, because they do not have to travel.
func (s *service) claim(ctx context.Context, kind string, worker int64) (task, error) {
	var near []string
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT node_id FROM convert_tasks WHERE status = 'queued' AND kind = ?`, kind)
	if err != nil {
		return task{}, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return task{}, err
		}
		if _, err := s.Nodes.Get(id); err == nil {
			near = append(near, fmt.Sprint(id))
		}
	}
	if err := rows.Close(); err != nil {
		return task{}, err
	}
	now := db.Now()
	return scanTask(s.DB.QueryRowContext(ctx, `UPDATE convert_tasks SET status = 'running', worker_id = ?1, started_at = ?2, progress = 0, note = '' WHERE id = (
			SELECT id FROM convert_tasks WHERE status = 'queued' AND kind = ?3 AND run_at <= ?2 AND node_id IN (`+strings.Join(near, ",")+`)
			ORDER BY node_id = ?1 DESC, id LIMIT 1) RETURNING `+taskColumns, worker, now, kind))
}

// finish saves how a task ended. It works while the server shuts down.
func (s *service) finish(ctx context.Context, t task, status, note string) {
	ctx = context.WithoutCancel(ctx)
	_, err := s.DB.ExecContext(ctx, `UPDATE convert_tasks SET status = ?, note = ?, finished_at = ? WHERE id = ?`, status, note, db.Now(), t.id)
	s.log(ctx, "could not save a conversion", err)
}

// again puts a task back in the queue.
func (s *service) again(ctx context.Context, t task, note string, after time.Duration) {
	ctx = context.WithoutCancel(ctx)
	_, err := s.DB.ExecContext(ctx, `UPDATE convert_tasks SET status = 'queued', note = ?, progress = 0, worker_id = NULL, run_at = ? WHERE id = ?`, note, db.Now()+after.Milliseconds(), t.id)
	s.log(ctx, "could not save a conversion", err)
}

// interrupted handles the ways a task can stop that are nobody's fault.
func (s *service) interrupted(ctx context.Context, t task, err error) bool {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errCancelled):
		if t.kind == "check" {
			_, err := s.DB.ExecContext(context.WithoutCancel(ctx), `DELETE FROM convert_tasks WHERE id = ?`, t.id)
			s.log(ctx, "could not cancel a check", err)
		} else {
			s.finish(ctx, t, "kept", "You cancelled this. The original was not touched.")
		}
	case errors.Is(cause, errHeld):
		s.again(ctx, t, "", 0)
	case ctx.Err() != nil:
		s.again(ctx, t, "", 0)
	case errors.Is(err, nodes.ErrOffline):
		s.again(ctx, t, "A computer went offline. This is tried again.", 2*time.Minute)
	default:
		return false
	}
	return true
}

func sentence(err error) string {
	m := strings.TrimSpace(err.Error())
	if m == "" {
		return "Something went wrong"
	}
	return strings.ToUpper(m[:1]) + m[1:]
}

func (s *service) convert(ctx context.Context, t task, workerID int64, w nodes.Worker, own WorkerSettings) {
	pl, tmp, note, err := s.make(ctx, t, workerID, w, own)
	drop := func() {
		if tmp.Rel != "" {
			s.log(ctx, "could not remove a temporary file", s.removeIfThere(context.WithoutCancel(ctx), tmp))
		}
	}
	if err != nil {
		drop()
		if s.interrupted(ctx, t, err) {
			return
		}
		msg := sentence(err)
		if strings.Contains(msg, "No space left") {
			msg = "The disk is full. " + msg
		}
		s.Log.Warn("conversion failed", "file", t.at.Rel, "error", err)
		s.finish(ctx, t, "failed", "The original was not touched. "+msg)
		return
	}
	if pl.skip != "" {
		s.finish(ctx, t, "kept", pl.skip+".")
		return
	}
	e, score, problem, err := s.verify(ctx, t, pl, tmp)
	if err != nil || problem != "" {
		drop()
		switch {
		case err != nil && s.interrupted(ctx, t, err):
		case err != nil:
			s.finish(ctx, t, "failed", "The new file could not be checked, so the original was kept. "+sentence(err))
		default:
			s.save(ctx, t, `size_after = ?, score = ?`, e.Size, score)
			s.finish(ctx, t, "kept", problem)
		}
		return
	}
	rule, err := t.convertRule()
	if err != nil {
		s.finish(ctx, t, "failed", sentence(err))
		return
	}
	out := withExt(t.at.Rel, pl.ext)
	if rule.KeepBoth {
		out = strings.TrimSuffix(t.at.Rel, path.Ext(t.at.Rel)) + " - converted" + pl.ext
	}
	s.save(ctx, t, `status = 'ready', out_rel = ?, size_after = ?, out_modified = ?, score = ?, progress = 1, run_at = 0, note = ?`, out, e.Size, e.Modified, score, note)
	s.log(ctx, "could not replace a file", s.swap(ctx, t.id))
}

func (s *service) save(ctx context.Context, t task, set string, args ...any) {
	ctx = context.WithoutCancel(ctx)
	_, err := s.DB.ExecContext(ctx, `UPDATE convert_tasks SET `+set+` WHERE id = ?`, append(args, t.id)...)
	s.log(ctx, "could not save a conversion", err)
}

// make converts to a hidden file beside the original.
func (s *service) make(ctx context.Context, t task, workerID int64, w nodes.Worker, own WorkerSettings) (pl plan, tmp nodes.Location, note string, err error) {
	rule, err := t.convertRule()
	if err != nil {
		return pl, tmp, "", err
	}
	f, err := s.Library.File(ctx, system, t.file)
	if errors.Is(err, sql.ErrNoRows) || err == nil && *f.Location != t.at {
		return pl, tmp, "", errors.New("the file is no longer in the library")
	}
	if err != nil {
		return pl, tmp, "", err
	}
	now, err := s.stat(ctx, t.at)
	if err != nil {
		return pl, tmp, "", err
	}
	if now.Size != t.size || now.Modified != t.modified {
		return pl, tmp, "", errors.New("the file changed after it was added to the queue")
	}
	if _, err := s.mover(t.at.Node); err != nil {
		return pl, tmp, "", err
	}
	if pl = makePlan(rule, f.Probe, t.size, t.at.Rel); pl.skip != "" {
		return pl, tmp, "", nil
	}
	if pl.sdr && workerID == nodes.LocalID && !(s.Media.Has(ctx, "zscale") && s.Media.Has(ctx, "tonemap")) {
		return pl, tmp, "", errors.New("this FFmpeg cannot turn HDR into normal colour, because it was built without zscale")
	}
	names, err := s.names(ctx, t.at)
	if err != nil {
		return pl, tmp, "", err
	}
	if out := withExt(t.at.Rel, pl.ext); !rule.KeepBoth && taken(names, out, t.at.Rel) {
		return pl, tmp, "", fmt.Errorf("there is already a file called %s", path.Base(out))
	}
	tmp = t.newFile(pl.ext)
	if err := s.removeIfThere(ctx, tmp); err != nil {
		return pl, tmp, "", err
	}
	length := time.Duration(f.Probe.DurationMs) * time.Millisecond
	var last time.Time
	began := time.Now()
	report := func(done time.Duration) {
		if time.Since(last) < time.Second {
			return
		}
		last = time.Now()
		p := min(max(float64(done)/float64(length), 0), 0.99)
		left := int64(0)
		if p > 0.01 {
			left = int64(float64(time.Since(began).Milliseconds()) * (1 - p) / p)
		}
		_, err := s.DB.ExecContext(ctx, `UPDATE convert_tasks SET progress = ? WHERE id = ?`, p, t.id)
		s.log(ctx, "could not save progress", err)
		s.Hub.Publish(events.Event{Type: "convert.progress", Data: Progress{t.id, p, left}})
	}
	job := nodes.Task{Input: t.at, Args: pl.args(own), Output: tmp}
	err = w.Convert(ctx, job, report)
	if err != nil && ctx.Err() == nil && own.Hardware != "" && pl.video && !errors.Is(err, nodes.ErrOffline) {
		// Graphics chips refuse some files, and may not be there at all.
		s.Log.Warn("hardware conversion failed, using the processor", "file", t.at.Rel, "error", err)
		note = "The graphics chip could not convert this, so the processor did."
		own.Hardware = ""
		job.Args = pl.args(own)
		began = time.Now()
		err = w.Convert(ctx, job, report)
	}
	return pl, tmp, note, err
}

// Progress is a live update for one running file.
type Progress struct {
	ID       int64   `json:"id"`
	Progress float64 `json:"progress"`
	LeftMs   int64   `json:"leftMs"` // 0 when not known yet
}

// Below these the difference is easy to see. A static, noisy or dark film
// normally scores well above them.
const (
	minScore = 0.90
	minPoint = 0.80
)

// verify decides whether the new file is good enough. problem is for the person.
func (s *service) verify(ctx context.Context, t task, pl plan, tmp nodes.Location) (e nodes.Entry, score *float64, problem string, err error) {
	if e, err = s.stat(ctx, tmp); err != nil {
		return e, nil, "", err
	}
	node, err := s.Nodes.Get(tmp.Node)
	if err != nil {
		return e, nil, "", err
	}
	got, err := node.Probe(ctx, tmp.Root, tmp.Rel)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, nodes.ErrOffline) || errors.Is(err, media.ErrNoFFmpeg) {
			return e, nil, "", err
		}
		return e, nil, "The new file could not be read, so the original was kept.", nil
	}
	off := math.Abs(float64(got.DurationMs - pl.probe.DurationMs))
	switch {
	case got.Video == nil || got.Video.Width != pl.width || got.Video.Height != pl.height:
		return e, nil, "The picture in the new file is not right, so the original was kept.", nil
	case off > max(2000, float64(pl.probe.DurationMs)/100):
		return e, nil, "The new file is not as long as the original, so the original was kept. The original may be damaged.", nil
	case len(got.Audio) != len(pl.audio) || len(got.Subtitles) != len(pl.subs):
		return e, nil, "The new file is missing a sound or subtitle track, so the original was kept.", nil
	}
	if pl.video && !pl.opt.AnySize && float64(e.Size) > float64(t.size)*(1-float64(pl.opt.MinSaving)/100) {
		return e, nil, "The new file was not small enough to be worth it, so the original was kept.", nil
	}
	if !pl.video {
		return e, nil, "", nil // the picture was copied as it is
	}
	if pl.sdr {
		// Colours are meant to differ, so only see that the new file can be read.
		_, err := s.samples(ctx, pl, tmp, nil)
		return e, nil, badSample(err), hard(err)
	}
	points, err := s.samples(ctx, pl, tmp, &t.at)
	if err != nil {
		return e, nil, badSample(err), hard(err)
	}
	sum, low := 0.0, 1.0
	for _, p := range points {
		sum += p
		low = min(low, p)
	}
	avg := sum / float64(len(points))
	if avg < minScore || low < minPoint {
		return e, &avg, fmt.Sprintf("The new file looked too different from the original (%.0f%% alike), so the original was kept. Try a higher quality.", avg*100), nil
	}
	return e, &avg, "", nil
}

// errSample means that a part of the new file could not be decoded.
var errSample = errors.New("a part of the file could not be read")

func badSample(err error) string {
	if errors.Is(err, errSample) {
		return "A part of the new file could not be compared with the original, so the original was kept."
	}
	return ""
}

func hard(err error) error {
	if errors.Is(err, errSample) {
		return nil
	}
	return err
}
