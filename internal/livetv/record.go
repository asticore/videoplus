package livetv

import (
	"context"
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/library"
)

const (
	kindID      = "livetv"
	trashFor    = 7 * 24 * time.Hour
	trashPrefix = ".videoplus-trash-"
)

// recording is one row, as the recorder needs it.
type recording struct {
	id, channel                               int64
	channelName, title, subtitle, description string
	season, episode                           int
	start, stop                               int64 // with the extra time
	aired                                     int64
	status                                    string
}

const recordingColumns = `id, coalesce(channel_id, 0), channel_name, title, subtitle, description, season, episode, start - pad_before * 60000, stop + pad_after * 60000, start, status`

func scanRecording(row interface{ Scan(...any) error }) (recording, error) {
	var x recording
	err := row.Scan(&x.id, &x.channel, &x.channelName, &x.title, &x.subtitle, &x.description, &x.season, &x.episode, &x.start, &x.stop, &x.aired, &x.status)
	return x, err
}

// schedule starts recordings on time and keeps series up to date.
func (s *service) schedule(ctx context.Context) {
	// Cut off by a restart: carry on, or save what there is.
	if _, err := s.db.ExecContext(ctx, `UPDATE livetv_recordings SET status = CASE WHEN stop + pad_after * 60000 > ? THEN 'scheduled' ELSE 'saving' END WHERE status = 'recording'`, db.Now()); err != nil && ctx.Err() == nil {
		s.log.Error("could not continue recordings", "error", err)
	}
	var planned time.Time
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	plan := true
	for ctx.Err() == nil {
		if plan || time.Since(planned) > 10*time.Minute {
			planned = time.Now()
			if err := errors.Join(s.followGuide(ctx), s.applyRules(ctx), s.purge(ctx, `trashed_at < ?`, db.Now()-trashFor.Milliseconds())); err != nil && ctx.Err() == nil {
				s.log.Error("could not plan recordings", "error", err)
			}
		}
		if err := s.startDue(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("could not start recordings", "error", err)
		}
		plan = false
		select {
		case <-ctx.Done():
		case <-tick.C:
		case <-s.wake:
			plan = true
		}
	}
}

func (s *service) startDue(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT `+recordingColumns+` FROM livetv_recordings WHERE status = 'saving' OR status = 'scheduled' AND start - pad_before * 60000 <= ?`, db.Now())
	if err != nil {
		return err
	}
	defer rows.Close()
	var due []recording
	for rows.Next() {
		x, err := scanRecording(rows)
		if err != nil {
			return err
		}
		due = append(due, x)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, x := range due {
		s.mu.Lock()
		if s.running[x.id] == nil {
			run, cancel := context.WithCancel(ctx)
			s.running[x.id] = cancel
			s.wg.Go(func() {
				s.record(ctx, run, x)
				cancel()
				s.mu.Lock()
				delete(s.running, x.id)
				s.mu.Unlock()
				s.changed("recordings")
			})
		}
		s.mu.Unlock()
	}
	return nil
}

func partFile(id int64) string { return fmt.Sprintf(".videoplus-recording-%d.ts", id) }

// record receives one programme and saves it. server ends when the module stops,
// and then the recording goes on later. run also ends when a person stops it.
func (s *service) record(server, run context.Context, x recording) {
	fail := func(err error) {
		if server.Err() != nil {
			return
		}
		msg := redact(err.Error())
		if _, e := s.db.ExecContext(server, `UPDATE livetv_recordings SET status = 'failed', error = ? WHERE id = ?`, msg, x.id); e != nil {
			s.log.Error("could not save a recording's state", "error", e)
		}
		s.log.Warn("recording failed", "title", x.title, "error", msg)
		s.hub.Publish(events.Event{Type: "livetv.recording.failed", Audience: events.Admins, Data: events.Notice{Title: "A recording failed", Body: x.title + ": " + msg, URL: "/livetv/recordings"}})
	}
	set, err := s.settings(server)
	if err != nil {
		fail(err)
		return
	}
	root, lib, err := s.folder(server, set)
	if err != nil {
		fail(err)
		return
	}
	part := filepath.Join(root, partFile(x.id))
	var problem error
	if x.status == "scheduled" {
		if _, err := s.db.ExecContext(server, `UPDATE livetv_recordings SET status = 'recording', error = '' WHERE id = ?`, x.id); err != nil {
			fail(err)
			return
		}
		s.changed("recordings")
		problem = s.receiveTo(run, part, x)
		if server.Err() != nil {
			return // it is still marked as recording, so it continues
		}
	}
	if st, err := os.Stat(part); err != nil || st.Size() == 0 {
		os.Remove(part)
		if problem == nil {
			problem = errors.New("nothing was received while it was on")
		}
		fail(problem)
		return
	}
	if _, err := s.db.ExecContext(server, `UPDATE livetv_recordings SET status = 'saving' WHERE id = ?`, x.id); err != nil {
		fail(err)
		return
	}
	s.changed("recordings")
	rel, err := s.finish(server, root, part, x, set.MarkAds)
	if err != nil {
		fail(err)
		return
	}
	msg := ""
	if problem != nil {
		msg = "Part of it is missing: " + redact(problem.Error())
	}
	if _, err := s.db.ExecContext(server, `UPDATE livetv_recordings SET status = 'done', error = ?, library_id = ?, root = ?, rel = ? WHERE id = ?`, msg, lib, root, rel, x.id); err != nil {
		fail(err)
		return
	}
	if err := s.lib.QueueScan(server, lib, false); err != nil && server.Err() == nil {
		s.log.Error("could not add a recording to its library", "error", err)
	}
}

// receiveTo appends the channel to a file until the programme ends. The error
// says what went wrong on the way, even if most of it was received.
func (s *service) receiveTo(ctx context.Context, part string, x recording) error {
	if x.channel == 0 {
		return errors.New("the channel is gone")
	}
	out, err := os.OpenFile(part, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("could not write to the recordings folder: %w", err)
	}
	defer out.Close()
	st, err := out.Stat()
	if err != nil {
		return err
	}
	from := time.UnixMilli(x.start)
	if st.Size() > 0 {
		from = time.Now() // continuing after a restart
	}
	var problem, last error
	missing := time.Time{} // since when nothing came
	stop := time.UnixMilli(x.stop)
	for ctx.Err() == nil && time.Now().Before(stop) {
		// Allow for some delay at the end.
		until, cancel := context.WithDeadline(ctx, stop.Add(20*time.Second))
		f, err := s.live(until, x.channel, x.channelName)
		if err == nil {
			c := f.from(from)
			for {
				var seg segment
				if seg, err = c.copy(until, out); err != nil {
					break
				}
				if !missing.IsZero() {
					if gone := time.Since(missing); gone > 20*time.Second {
						problem = fmt.Errorf("the channel stopped for %s (%v)", gone.Round(time.Second), last)
					}
					missing = time.Time{}
				}
				if from = seg.at.Add(time.Duration(seg.seconds * float64(time.Second))); !from.Before(stop) {
					break
				}
				// The guide or a person may have changed the end.
				if seg.n%20 == 0 {
					var end int64
					if s.db.QueryRowContext(ctx, `SELECT stop + pad_after * 60000 FROM livetv_recordings WHERE id = ?`, x.id).Scan(&end) == nil && end != stop.UnixMilli() {
						stop = time.UnixMilli(end)
						break
					}
				}
			}
			s.letGo(f)
		}
		cancel()
		if !from.Before(stop) {
			break
		}
		if err == nil {
			continue
		}
		var pe *os.PathError
		if errors.As(err, &pe) && pe.Path == part {
			return fmt.Errorf("could not write the recording: %w", pe.Err)
		}
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			break
		}
		if last = err; missing.IsZero() {
			missing = time.Now()
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}
	}
	if ctx.Err() == nil && !missing.IsZero() && last != nil {
		problem = last
	}
	return problem
}

// folder is where recordings go.
func (s *service) folder(ctx context.Context, set Settings) (root string, lib int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT f.path FROM library_paths f JOIN libraries l ON l.id = f.library_id
		WHERE l.id = ? AND l.kind = ? AND f.node_id = 1 ORDER BY f.path LIMIT 1`, set.LibraryID, kindID).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, errors.New("choose a folder for recordings in Settings, Live TV first")
	}
	return root, set.LibraryID, err
}

// fileName makes a safe name for a file or folder on every system.
func fileName(title string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, title)
	name = strings.Trim(strings.Join(strings.Fields(name), " "), ". ")
	if r := []rune(name); len(r) > 60 {
		name = strings.TrimRight(string(r[:60]), ". ")
	}
	if name == "" {
		return "Recording"
	}
	return name
}

func (x recording) rel() string {
	name := fileName(x.title)
	dir := name
	if x.episode > 0 {
		name += fmt.Sprintf(" - S%02dE%02d", x.season, x.episode)
	}
	if x.subtitle != "" {
		name += " - " + fileName(x.subtitle)
	}
	return dir + "/" + name + time.UnixMilli(x.aired).Format(" (2006-01-02 15.04)")
}

// finish turns what was received into a normal video file.
func (s *service) finish(ctx context.Context, root, part string, x recording, markAds bool) (string, error) {
	rel := x.rel()
	full := func(ext string) string { return filepath.Join(root, filepath.FromSlash(rel)+ext) }
	if err := os.MkdirAll(filepath.Dir(full("")), 0o755); err != nil {
		return "", fmt.Errorf("could not write to the recordings folder: %w", err)
	}
	for _, ext := range []string{".mkv", ".ts"} {
		if _, err := os.Stat(full(ext)); err == nil {
			rel += fmt.Sprintf(" %d", x.id)
			break
		}
	}
	if err := writeNFO(full(".nfo"), x); err != nil {
		return "", err
	}
	args := []string{"-fflags", "+genpts", "-i", "file:" + part}
	if markAds {
		meta := part + ".chapters"
		defer os.Remove(meta)
		if breaks, length, err := s.findAds(ctx, part); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			s.log.Warn("could not look for adverts", "title", x.title, "error", redact(err.Error()))
		} else if len(breaks) > 0 && os.WriteFile(meta, chapters(breaks, length), 0o600) == nil {
			args = append(args, "-f", "ffmetadata", "-i", "file:"+meta, "-map_metadata", "1", "-map_chapters", "1")
		}
	}
	tmp := part + ".mkv"
	err := s.media.RunLong(ctx, append(args, "-map", "0:v:0?", "-map", "0:a?", "-c", "copy", "-metadata", "title="+x.title, "-f", "matroska", "file:"+tmp)...)
	if ctx.Err() != nil {
		os.Remove(tmp)
		return "", ctx.Err()
	}
	if err == nil {
		if err := os.Rename(tmp, full(".mkv")); err != nil {
			return "", err
		}
		return rel + ".mkv", os.Remove(part)
	}
	// Keep what was received. It plays, only seeking is slower.
	os.Remove(tmp)
	s.log.Warn("could not tidy a recording, so it was kept as received", "title", x.title, "error", err)
	return rel + ".ts", os.Rename(part, full(".ts"))
}

// nfo describes a recording in the format Kodi, Plex and Jellyfin know.
type nfo struct {
	XMLName xml.Name `xml:"episodedetails"`
	Title   string   `xml:"title"`
	Show    string   `xml:"showtitle"`
	Season  int      `xml:"season,omitempty"`
	Episode int      `xml:"episode,omitempty"`
	Plot    string   `xml:"plot,omitempty"`
	Aired   string   `xml:"aired"`
	Studio  string   `xml:"studio"`
}

func writeNFO(file string, x recording) error {
	title := x.subtitle
	if title == "" {
		title = x.title
	}
	raw, err := xml.MarshalIndent(nfo{Title: title, Show: x.title, Season: x.season, Episode: x.episode, Plot: x.description,
		Aired: time.UnixMilli(x.aired).Format("2006-01-02"), Studio: x.channelName}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append([]byte(xml.Header), raw...), 0o644)
}

// identify reads "Show/Show - S01E02 - Title (2026-01-31 20.00).mkv" and the
// .nfo file next to it.
func identify(f library.File) (library.Placement, bool) {
	dir, file := path.Split(f.Rel)
	dir = strings.TrimSuffix(dir, "/")
	stem := strings.TrimSuffix(file, path.Ext(file))
	n := nfo{Title: stem, Show: stem}
	for _, name := range f.Siblings(dir) {
		if name == stem+".nfo" {
			if raw, err := f.Read(path.Join(dir, name)); err == nil {
				_ = xml.Unmarshal(raw, &n) // the file name is good enough without it
			}
		}
	}
	sp := library.Spec{Type: "movie", Key: f.Rel, Title: n.Show, Overview: n.Plot, Released: n.Aired}
	if n.Studio != "" {
		sp.Genres = []string{n.Studio}
	}
	if n.Episode == 0 {
		if n.Title != n.Show {
			sp.Title += ": " + n.Title
		}
		return library.Placement{Items: []library.Spec{sp}}, sp.Title != ""
	}
	if sp.Type, sp.Title = "episode", n.Title; n.Title == n.Show {
		sp.Title = fmt.Sprintf("Episode %d", n.Episode)
	}
	sp.Season, sp.Number = &n.Season, &n.Episode
	season := library.Spec{Type: "season", Key: fmt.Sprintf("s%d", n.Season), Title: fmt.Sprintf("Season %d", n.Season), Season: &n.Season}
	return library.Placement{Parents: []library.Spec{{Type: "show", Key: library.SortTitle(n.Show), Title: n.Show}, season}, Items: []library.Spec{sp}}, true
}

// followGuide moves planned recordings when their programme moves.
func (s *service) followGuide(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.start, r.title, c.guide_id FROM livetv_recordings r JOIN livetv_channels c ON c.id = r.channel_id
		WHERE r.status IN ('scheduled', 'recording') AND r.rule_id IS NULL AND c.guide_id IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type plan struct {
		id, start, guide int64
		title            string
	}
	var list []plan
	for rows.Next() {
		var p plan
		if err := rows.Scan(&p.id, &p.start, &p.title, &p.guide); err != nil {
			return err
		}
		list = append(list, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, p := range list {
		var start, stop int64
		err := s.db.QueryRowContext(ctx, `SELECT start, stop FROM livetv_programmes WHERE guide_id = ? AND title = ? AND start BETWEEN ? AND ? ORDER BY abs(start - ?) LIMIT 1`,
			p.guide, p.title, p.start-3*3600_000, p.start+3*3600_000, p.start).Scan(&start, &stop)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE livetv_recordings SET start = CASE status WHEN 'scheduled' THEN ? ELSE start END, stop = ? WHERE id = ?`, start, stop, p.id); err != nil {
			return err
		}
	}
	return nil
}

type airing struct {
	Programme
	channel int64
	name    string
}

// same tells whether two airings are the same episode.
func same(title, subtitle string, season, episode int, start int64) string {
	title = strings.ToLower(title)
	switch {
	case episode > 0:
		return fmt.Sprintf("%s|%d|%d", title, season, episode)
	case subtitle != "":
		return title + "|" + strings.ToLower(subtitle)
	}
	return title + "|" + time.UnixMilli(start).Format("2006-01-02")
}

// applyRules plans the next two weeks of every series.
func (s *service) applyRules(ctx context.Context) error {
	set, err := s.settings(ctx)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, user_id, title, coalesce(channel_id, 0), new_only FROM livetv_rules ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var rules []Rule
	for rows.Next() {
		var x Rule
		if err := rows.Scan(&x.ID, &x.user, &x.Title, &x.ChannelID, &x.NewOnly); err != nil {
			return err
		}
		rules = append(rules, x)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	changed := false
	for _, r := range rules {
		c, err := s.applyRule(ctx, r, set)
		if err != nil {
			return err
		}
		changed = changed || c
	}
	if changed {
		s.changed("recordings")
	}
	return nil
}

func (s *service) applyRule(ctx context.Context, r Rule, set Settings) (changed bool, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.name, `+programmeColumns+` FROM livetv_programmes p JOIN livetv_channels c ON c.guide_id = p.guide_id JOIN livetv_groups g ON g.id = c.group_id
		WHERE p.title = ? COLLATE NOCASE AND p.start > ? AND (? = 0 OR c.id = ?) AND (? = 0 OR p.repeat = 0) AND c.hidden = 0 AND g.hidden = 0
		ORDER BY p.start, g.position, c.position`, r.Title, db.Now()-60_000, r.ChannelID, r.ChannelID, r.NewOnly)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var list []airing
	for rows.Next() {
		var a airing
		if err := rows.Scan(append([]any{&a.channel, &a.name}, a.fields()...)...); err != nil {
			return false, err
		}
		list = append(list, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, coalesce(rule_id, 0), coalesce(channel_id, 0), subtitle, season, episode, start, status FROM livetv_recordings WHERE title = ? COLLATE NOCASE AND status <> 'failed'`, r.Title)
		if err != nil {
			return err
		}
		defer rows.Close()
		have := map[string]bool{}
		type slot struct{ channel, start int64 }
		planned := map[slot]int64{}
		for rows.Next() {
			var id, rule int64
			var at slot
			var subtitle, status string
			var season, episode int
			if err := rows.Scan(&id, &rule, &at.channel, &subtitle, &season, &episode, &at.start, &status); err != nil {
				return err
			}
			if rule == r.ID && status == "scheduled" {
				planned[at] = id
			} else {
				have[same(r.Title, subtitle, season, episode, at.start)] = true
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, a := range list {
			k := same(r.Title, a.Subtitle, a.Season, a.Episode, a.Start)
			if have[k] {
				continue
			}
			have[k] = true
			at := slot{a.channel, a.Start}
			if planned[at] != 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE livetv_recordings SET stop = ? WHERE id = ?`, a.Stop, planned[at]); err != nil {
					return err
				}
				delete(planned, at)
				continue
			}
			changed = true
			if _, err := tx.ExecContext(ctx, `INSERT INTO livetv_recordings (user_id, rule_id, channel_id, channel_name, title, subtitle, description, season, episode, start, stop, pad_before, pad_after, status, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'scheduled', ?)`, r.user, r.ID, a.channel, a.name, a.Title, a.Subtitle, a.Description, a.Season, a.Episode, a.Start, a.Stop, set.PadBefore, set.PadAfter, db.Now()); err != nil {
				return err
			}
		}
		for at, id := range planned { // no longer in the guide
			if at.start < db.Now()+int64(set.PadBefore)*60_000 {
				continue // about to start, or late to be marked as recording
			}
			changed = true
			if _, err := tx.ExecContext(ctx, `DELETE FROM livetv_recordings WHERE id = ? AND status = 'scheduled'`, id); err != nil {
				return err
			}
		}
		return nil
	})
	return changed, err
}

// files is how a recording is renamed and removed: only ever through the
// hidden-name steps that nodes allows.
type files interface {
	Rename(ctx context.Context, root, from, to string) error
	Remove(ctx context.Context, root, rel string) error
}

func (s *service) files() (files, error) {
	n, err := s.nodes.Get(1)
	if err != nil {
		return nil, err
	}
	f, ok := n.(files)
	if !ok {
		return nil, errors.New("this computer cannot change files")
	}
	return f, nil
}

func hiddenName(rel string) string {
	dir, file := path.Split(rel)
	return dir + trashPrefix + file
}

func gone(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return errors.Is(err, os.ErrNotExist)
}

// purge deletes trashed recordings for good.
func (s *service) purge(ctx context.Context, where string, arg any) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, root, rel FROM livetv_recordings WHERE status = 'trashed' AND `+where, arg)
	if err != nil {
		return err
	}
	defer rows.Close()
	type place struct {
		id        int64
		root, rel string
	}
	var list []place
	for rows.Next() {
		var p place
		if err := rows.Scan(&p.id, &p.root, &p.rel); err != nil {
			return err
		}
		list = append(list, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, p := range list {
		f, err := s.files()
		if err != nil {
			return err
		}
		if err := f.Remove(ctx, p.root, hiddenName(p.rel)); err != nil && !gone(p.root, hiddenName(p.rel)) {
			s.log.Warn("could not delete a trashed recording", "error", err)
			continue
		}
		// Our own description of it, which is useless without the video.
		if gone(p.root, p.rel) {
			full := filepath.Join(p.root, filepath.FromSlash(p.rel))
			os.Remove(strings.TrimSuffix(full, filepath.Ext(full)) + ".nfo")
			os.Remove(filepath.Dir(full)) // only works when it is empty
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE livetv_recordings SET status = 'removed' WHERE id = ?`, p.id); err != nil {
			return err
		}
	}
	return nil
}
