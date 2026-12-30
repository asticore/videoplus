package convert

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

var errNoLibrary = httpx.NotFound("There is no library with videos like that.")

// Overview is the main page.
type Overview struct {
	Saved     int64           `json:"saved"` // bytes, counting originals that are still kept
	Held      int64           `json:"held"`  // bytes used by originals that can be put back
	HeldFiles int             `json:"heldFiles"`
	Converted int             `json:"converted"`
	Queued    int             `json:"queued"`
	Checks    int             `json:"checks"` // files waiting for a health check
	Damaged   int             `json:"damaged"`
	Running   []Task          `json:"running"`
	Libraries []LibrarySaving `json:"libraries"`
	Workers   []Worker        `json:"workers"`
	Settings  Settings        `json:"settings"`
}

type LibrarySaving struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Converted int    `json:"converted"`
	Before    int64  `json:"before"`
	After     int64  `json:"after"`
}

// Worker is a computer that converts files.
type Worker struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Online  bool   `json:"online"`
	Busy    int    `json:"busy"`
	Waiting string `json:"waiting"` // why it does nothing right now
	// Found is the hardware that was seen to work, or "". Only known for the main host.
	Found string `json:"found"`
	WorkerSettings
}

// Task is one file in the queue or the history.
type Task struct {
	ID         int64    `json:"id"`
	Kind       string   `json:"kind"`   // convert, check
	Status     string   `json:"status"` // queued, running, ready, done, kept, failed, undoing, undone
	Name       string   `json:"name"`
	Library    string   `json:"library"`
	Worker     string   `json:"worker"`
	Progress   float64  `json:"progress"`
	Note       string   `json:"note"`
	SizeBefore int64    `json:"sizeBefore"`
	SizeAfter  int64    `json:"sizeAfter"`
	Score      *float64 `json:"score"` // how alike the pictures are, 0 to 1
	CanUndo    bool     `json:"canUndo"`
	KeepBoth   bool     `json:"keepBoth"`
	FinishedAt *int64   `json:"finishedAt"`
}

type TaskPage struct {
	Tasks []Task `json:"tasks"`
	Total int    `json:"total"`
}

// Queued says how many files were added.
type Queued struct {
	Added int `json:"added"`
}

type CheckInput struct {
	Thorough bool `json:"thorough"`
	OnlyNew  bool `json:"onlyNew"`
}

// Damaged is a file that failed its health check.
type Damaged struct {
	FileID      int64  `json:"fileId"`
	ItemID      int64  `json:"itemId"`
	ItemType    string `json:"itemType"`
	Title       string `json:"title"`
	Name        string `json:"name"`
	Library     string `json:"library"`
	Problem     string `json:"problem"`
	CheckedAt   int64  `json:"checkedAt"`
	RequestedAt *int64 `json:"requestedAt"`
}

type Health struct {
	Checked int       `json:"checked"`
	Total   int       `json:"total"`
	Damaged []Damaged `json:"damaged"`
}

// ReplaceRequest is the live event "library.replace". A module that finds
// downloads can answer it.
type ReplaceRequest struct {
	ItemID    int64  `json:"itemId"`
	FileID    int64  `json:"fileId"`
	LibraryID int64  `json:"libraryId"`
	Reason    string `json:"reason"`
}

type TdarrInput struct {
	URL string `json:"url"` // "" disconnects
	// Key is left as it was when empty, unless the address changes.
	Key      string `json:"key"`
	PathFrom string `json:"pathFrom"`
	PathTo   string `json:"pathTo"`
}

func (s *service) routes() []httpx.Route {
	r := func(method, path, summary string, req, resp any, h func(http.ResponseWriter, *http.Request) error) httpx.Route {
		return httpx.Route{Method: method, Path: "/api/convert" + path, Access: httpx.Admin, Summary: summary, Req: req, Resp: resp, Handle: h}
	}
	return []httpx.Route{
		r("GET", "/overview", "Space saved, running files and computers", nil, Overview{}, s.handleOverview),
		r("PUT", "/settings", "Change when files are converted", Settings{}, Settings{}, s.handleSettings),
		r("PUT", "/workers/{id}", "Change the limits of a computer", WorkerSettings{}, WorkerSettings{}, s.handleWorker),
		r("GET", "/presets", "Ready-made conversion rules", nil, []Preset{}, func(w http.ResponseWriter, _ *http.Request) error { return httpx.JSON(w, presets) }),
		r("GET", "/libraries", "Libraries with videos, and their rules", nil, []Library{}, s.handleLibraries),
		r("GET", "/libraries/{id}", "One library, with the languages in its files", nil, Library{}, s.handleLibrary),
		r("PUT", "/libraries/{id}", "Change the rule of a library", Rule{}, Rule{}, s.handleRule),
		r("POST", "/libraries/{id}/preview", "What a rule would do, without changing anything", Rule{}, Preview{}, s.handlePreview),
		r("POST", "/libraries/{id}/start", "Convert the files that the saved rule applies to", nil, Queued{}, s.handleStart),
		r("POST", "/libraries/{id}/check", "Check the files of a library for damage", CheckInput{}, Queued{}, s.handleCheck),
		r("GET", "/tasks", "The queue (view=queue) or the history (view=history)", nil, TaskPage{}, s.handleTasks),
		r("DELETE", "/tasks", "Empty the queue. Running files finish.", nil, nil, s.handleClear),
		r("DELETE", "/tasks/{id}", "Cancel one file", nil, nil, s.handleCancel),
		r("POST", "/tasks/{id}/replace", "Agree to replace the original with the new file", nil, nil, s.handleApprove),
		r("GET", "/check-libraries", "Libraries whose files can be checked for damage", nil, []Library{}, s.handleCheckLibraries),
		r("POST", "/tasks/{id}/undo", "Put the original back", nil, nil, s.handleUndo),
		r("POST", "/tasks/{id}/retry", "Try one file again with the library's current rule", nil, nil, s.handleRetry),
		r("DELETE", "/originals", "Delete the originals of every converted file, which frees their space and ends undo", nil, Queued{}, s.handleDeleteOriginals),
		r("GET", "/health", "Damaged files", nil, Health{}, s.handleHealth),
		r("POST", "/health/{id}/replace", "Ask for another copy of a damaged file", nil, nil, s.handleReplace),
		r("GET", "/tdarr", "The connection to a Tdarr server", nil, Tdarr{}, s.handleTdarr),
		r("PUT", "/tdarr", "Connect to a Tdarr server, or disconnect", TdarrInput{}, Tdarr{}, s.handleSaveTdarr),
	}
}

func (s *service) handleOverview(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	o := Overview{Libraries: []LibrarySaving{}}
	var err error
	if o.Settings, err = s.settings(ctx); err != nil {
		return err
	}
	err = s.DB.QueryRowContext(ctx, `SELECT
		coalesce(sum(CASE WHEN status = 'done' AND NOT json_extract(rule, '$.keepBoth') THEN size_before - size_after END), 0),
		coalesce(sum(CASE WHEN old_rel <> '' THEN size_before END), 0), count(CASE WHEN old_rel <> '' THEN 1 END),
		count(CASE WHEN status = 'done' THEN 1 END), count(CASE WHEN status = 'queued' AND kind = 'convert' THEN 1 END),
		count(CASE WHEN status = 'queued' AND kind = 'check' THEN 1 END), (`+damagedCount+`) FROM convert_tasks`).
		Scan(&o.Saved, &o.Held, &o.HeldFiles, &o.Converted, &o.Queued, &o.Checks, &o.Damaged)
	if err != nil {
		return err
	}
	if o.Running, _, err = s.list(ctx, `t.status IN ('running','ready','undoing')`, 50, 0); err != nil {
		return err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT l.id, l.name, count(*), sum(t.size_before), sum(t.size_after) FROM convert_tasks t JOIN libraries l ON l.id = t.library_id
		WHERE t.status = 'done' AND NOT json_extract(t.rule, '$.keepBoth') GROUP BY l.id ORDER BY sum(t.size_before - t.size_after) DESC`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var l LibrarySaving
		if err := rows.Scan(&l.ID, &l.Name, &l.Converted, &l.Before, &l.After); err != nil {
			rows.Close()
			return err
		}
		o.Libraries = append(o.Libraries, l)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if o.Workers, err = s.workers(ctx, o.Settings); err != nil {
		return err
	}
	return httpx.JSON(w, o)
}

func (s *service) workers(ctx context.Context, set Settings) ([]Worker, error) {
	limits, err := s.workerSettings(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name FROM nodes WHERE worker = 1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	out := []Worker{}
	for rows.Next() {
		var w Worker
		if err := rows.Scan(&w.ID, &w.Name); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, w)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	online := s.Nodes.Workers()
	for i := range out {
		w := &out[i]
		_, w.Online = online[w.ID]
		w.WorkerSettings = s.limits(limits, w.ID)
		w.Busy = s.busy(w.ID, false)
		if w.ID == nodes.LocalID {
			_, w.Found, _ = strings.Cut(s.Media.Encoder(ctx).Encoder, "h264_")
		}
		if w.Waiting, err = s.waiting(ctx, set, w.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	var in Settings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	for _, at := range []string{in.From, in.To} {
		if t, err := time.Parse("15:04", at); err != nil || t.Format("15:04") != at {
			return httpx.BadRequest("Enter times such as 23:00.")
		}
	}
	switch {
	case in.Hours && in.From == in.To:
		return httpx.BadRequest("The start and end time are the same.")
	case !slices.Contains([]string{"none", "main", "all"}, in.Streaming):
		return httpx.BadRequest("%q is not a choice for what to do while someone is watching.", in.Streaming)
	case !slices.Contains([]string{"", "quick", "thorough"}, in.CheckNew):
		return httpx.BadRequest("%q is not a kind of check.", in.CheckNew)
	}
	if err := settings.Set(r.Context(), s.DB, settingsKey, in); err != nil {
		return err
	}
	s.changed()
	s.signal()
	return httpx.JSON(w, in)
}

func (s *service) handleWorker(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in WorkerSettings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	switch {
	case in.Limit < 0 || in.Limit > 16:
		return httpx.BadRequest("A computer can convert 0 to 16 files at once.")
	case in.Threads < 0 || in.Threads > 256:
		return httpx.BadRequest("Enter 0 to 256 processor threads.")
	case !slices.Contains([]string{"", "nvenc", "qsv", "vaapi", "videotoolbox", "amf"}, in.Hardware):
		return httpx.BadRequest("%q is not a kind of graphics chip.", in.Hardware)
	}
	var n int
	if err := s.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM nodes WHERE id = ? AND worker = 1`, id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return httpx.NotFound("That computer does not convert files.")
	}
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	all, err := s.workerSettings(r.Context())
	if err != nil {
		return err
	}
	all[id] = in
	if err := settings.Set(r.Context(), s.DB, workersKey, all); err != nil {
		return err
	}
	s.changed()
	s.signal()
	return httpx.JSON(w, in)
}

func (s *service) handleLibraries(w http.ResponseWriter, r *http.Request) error {
	list, err := s.libraries(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, list)
}

func (s *service) pathLibrary(r *http.Request) (Library, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return Library{}, err
	}
	return s.library(r.Context(), id)
}

func (s *service) handleLibrary(w http.ResponseWriter, r *http.Request) error {
	l, err := s.pathLibrary(r)
	if err != nil {
		return err
	}
	if l.AudioLanguages, err = s.tracksIn(r.Context(), l.ID, "audio"); err != nil {
		return err
	}
	if l.SubtitleLanguages, err = s.tracksIn(r.Context(), l.ID, "subtitles"); err != nil {
		return err
	}
	return httpx.JSON(w, l)
}

func readRule(w http.ResponseWriter, r *http.Request) (Rule, error) {
	var in Rule
	if err := httpx.Body(w, r, &in); err != nil {
		return in, err
	}
	return in.clean(), in.check()
}

func (s *service) handleRule(w http.ResponseWriter, r *http.Request) error {
	l, err := s.pathLibrary(r)
	if err != nil {
		return err
	}
	in, err := readRule(w, r)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(r.Context(), `INSERT INTO convert_rules (library_id, rule) VALUES (?, ?) ON CONFLICT DO UPDATE SET rule = excluded.rule`, l.ID, string(raw)); err != nil {
		return err
	}
	if in.TdarrLibrary != l.Rule.TdarrLibrary {
		// Another Tdarr library has to be told about every file.
		if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM convert_sent WHERE file_id IN (SELECT id FROM files WHERE library_id = ?)`, l.ID); err != nil {
			return err
		}
	}
	// Files that wait should use the new rule, or leave the queue.
	res, err := s.DB.ExecContext(r.Context(), `DELETE FROM convert_tasks WHERE kind = 'convert' AND status = 'queued' AND library_id = ? AND rule_key <> ?`, l.ID, in.key())
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		if _, err := s.queue(r.Context(), l.ID, in, 0); err != nil {
			return err
		}
	}
	s.changed()
	return httpx.JSON(w, in)
}

func (s *service) handlePreview(w http.ResponseWriter, r *http.Request) error {
	l, err := s.pathLibrary(r)
	if err != nil {
		return err
	}
	in, err := readRule(w, r)
	if err != nil {
		return err
	}
	p, err := s.preview(r.Context(), l.ID, in)
	if err != nil {
		return err
	}
	return httpx.JSON(w, p)
}

func (s *service) handleStart(w http.ResponseWriter, r *http.Request) error {
	l, err := s.pathLibrary(r)
	if err != nil {
		return err
	}
	if !l.Saved {
		return httpx.Conflict("Choose what to do with this library first.")
	}
	if l.Rule.TdarrLibrary == "" && s.Media.Version(r.Context()) == "" {
		return httpx.Unavailable("FFmpeg is not installed. Settings, Health shows how to fix it.")
	}
	n, err := s.queue(r.Context(), l.ID, l.Rule, 0)
	if err != nil {
		return err
	}
	return httpx.JSON(w, Queued{n})
}

func (s *service) handleCheck(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	libs, err := s.checkable(r.Context())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(libs, func(l Library) bool { return l.ID == id })
	if i < 0 {
		return errNoLibrary
	}
	l := libs[i]
	var in CheckInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if s.Media.Version(r.Context()) == "" {
		return httpx.Unavailable("FFmpeg is not installed. Settings, Health shows how to fix it.")
	}
	n, err := s.queueChecks(r.Context(), l.ID, in.Thorough, in.OnlyNew, 0)
	if err != nil {
		return err
	}
	return httpx.JSON(w, Queued{n})
}

func (s *service) list(ctx context.Context, where string, limit, offset int) ([]Task, int, error) {
	var total int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM convert_tasks t WHERE `+where).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := "t.id"
	if strings.Contains(where, "'done'") {
		order = "t.finished_at DESC, t.id DESC"
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT t.id, t.kind, t.status, t.rel, t.out_rel, coalesce(l.name, ''), coalesce(n.name, ''), t.progress, t.note, t.size_before, t.size_after, t.score, t.old_rel <> '',
			coalesce(json_extract(t.rule, '$.keepBoth'), 0), t.finished_at
		FROM convert_tasks t LEFT JOIN libraries l ON l.id = t.library_id LEFT JOIN nodes n ON n.id = t.worker_id
		WHERE `+where+` ORDER BY `+order+` LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		var t Task
		var made string
		if err := rows.Scan(&t.ID, &t.Kind, &t.Status, &t.Name, &made, &t.Library, &t.Worker, &t.Progress, &t.Note, &t.SizeBefore, &t.SizeAfter, &t.Score, &t.CanUndo, &t.KeepBoth, &t.FinishedAt); err != nil {
			return nil, 0, err
		}
		t.Name = path.Base(cmp.Or(made, t.Name))
		t.CanUndo = t.Status == "done" && (t.CanUndo || t.KeepBoth)
		out = append(out, t)
	}
	return out, total, rows.Err()
}

func (s *service) handleTasks(w http.ResponseWriter, r *http.Request) error {
	where := `t.status IN ('done','kept','failed','undone')`
	if r.URL.Query().Get("view") == "queue" {
		where = `t.status = 'queued'`
	}
	list, total, err := s.list(r.Context(), where, httpx.QueryInt(r, "limit", 50, 1, 200), httpx.QueryInt(r, "offset", 0, 0, 1<<30))
	if err != nil {
		return err
	}
	return httpx.JSON(w, TaskPage{list, total})
}

func (s *service) handleClear(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM convert_tasks WHERE status = 'queued'`); err != nil {
		return err
	}
	s.changed()
	return httpx.NoContent(w)
}

func (s *service) pathTask(r *http.Request) (task, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return task{}, err
	}
	return s.task(r.Context(), id)
}

func (s *service) handleCancel(w http.ResponseWriter, r *http.Request) error {
	t, err := s.pathTask(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	job := s.running[t.id]
	s.mu.Unlock()
	switch {
	case job != nil:
		job.cancel(errCancelled)
	case t.status == "ready":
		err = s.discard(r.Context(), t)
	case t.status == "queued" && t.kind == "check":
		_, err = s.DB.ExecContext(r.Context(), `DELETE FROM convert_tasks WHERE id = ? AND status = 'queued'`, t.id)
	case t.status == "queued":
		// Kept in the history, or a library that converts by itself would add it again.
		_, err = s.DB.ExecContext(r.Context(), `UPDATE convert_tasks SET status = 'kept', note = 'You cancelled this. The original was not touched.', finished_at = ? WHERE id = ? AND status = 'queued'`, db.Now(), t.id)
	default:
		return httpx.Conflict("This file is already finished.")
	}
	if err != nil {
		return err
	}
	s.changed()
	return httpx.NoContent(w)
}

// discard throws away a new file that is waiting, and keeps the original.
func (s *service) discard(ctx context.Context, t task) error {
	s.swapping.Lock()
	defer s.swapping.Unlock()
	t, err := s.task(ctx, t.id)
	if err != nil || t.status != "ready" {
		return err
	}
	var approved bool
	if err := s.DB.QueryRowContext(ctx, `SELECT approved FROM convert_tasks WHERE id = ?`, t.id).Scan(&approved); err != nil {
		return err
	}
	if approved {
		return httpx.Conflict("It is being replaced now. You can undo it afterwards.")
	}
	if err := s.removeIfThere(ctx, t.newFile(path.Ext(t.out))); err != nil {
		return httpx.Unavailable("The new file could not be removed. %s.", sentence(err))
	}
	s.finish(ctx, t, "kept", "You discarded the new file. The original was not touched.")
	return nil
}

func (s *service) handleApprove(w http.ResponseWriter, r *http.Request) error {
	t, err := s.pathTask(r)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(r.Context(), `UPDATE convert_tasks SET approved = 1, run_at = 0, note = '' WHERE id = ? AND status = 'ready'`, t.id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, httpx.Conflict("This file is not waiting to be replaced."))
	}
	if err := s.swap(r.Context(), t.id); err != nil {
		return err
	}
	s.changed()
	return httpx.NoContent(w)
}

func (s *service) handleCheckLibraries(w http.ResponseWriter, r *http.Request) error {
	l, err := s.checkable(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, l)
}

func (s *service) handleUndo(w http.ResponseWriter, r *http.Request) error {
	t, err := s.pathTask(r)
	if err != nil {
		return err
	}
	rule, err := t.convertRule()
	if err != nil {
		return err
	}
	if t.status != "done" || t.old == "" && !rule.KeepBoth {
		return httpx.Conflict("The original is not kept any more, so this cannot be undone.")
	}
	names, err := s.names(r.Context(), t.at)
	if err != nil {
		return httpx.Unavailable("The folder could not be read. %s.", sentence(err))
	}
	if !rule.KeepBoth && !has(names, t.old) {
		return httpx.Conflict("The original is not where it was kept, so this cannot be undone.")
	}
	final := t.at
	final.Rel = t.out
	// Undo deletes the converted file, so it must still be the one we made.
	if has(names, t.out) {
		e, err := s.stat(r.Context(), final)
		if err != nil {
			return httpx.Unavailable("The converted file could not be read. %s.", sentence(err))
		}
		if e.Size != t.outSize || e.Modified != t.outModified {
			return httpx.Conflict("The converted file was replaced or changed since, so this cannot be undone.")
		}
	}
	if busy, err := s.watched(r.Context(), final); err != nil {
		return err
	} else if busy {
		return httpx.Conflict("Someone is watching this now. Try again later.")
	}
	res, err := s.DB.ExecContext(r.Context(), `UPDATE convert_tasks SET status = 'undoing', run_at = 0 WHERE id = ? AND status = 'done'`, t.id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return cmp.Or(err, httpx.Conflict("This is already being undone."))
	}
	if err := s.undo(r.Context(), t.id); err != nil {
		return err
	}
	if t, err = s.task(r.Context(), t.id); err != nil {
		return err
	}
	if t.status == "undoing" {
		return httpx.Unavailable("%s This is tried again in two minutes.", t.note)
	}
	return httpx.NoContent(w)
}

func (s *service) handleRetry(w http.ResponseWriter, r *http.Request) error {
	t, err := s.pathTask(r)
	if err != nil {
		return err
	}
	if t.status != "kept" && t.status != "failed" && t.status != "undone" {
		return httpx.Conflict("This file does not have to be tried again.")
	}
	rule, err := s.rule(r.Context(), t.library)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(rule)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(r.Context(), `UPDATE OR IGNORE convert_tasks AS t SET status = 'queued', rule = ?, rule_key = ?, note = '', out_rel = '', size_after = 0, out_modified = 0, score = NULL, progress = 0, finished_at = NULL,
			run_at = ?, size_before = f.size, modified = f.modified_at FROM files f WHERE t.id = ? AND f.id = t.file_id AND f.missing_at IS NULL AND f.rel = t.rel`,
		string(raw), rule.key(), db.Now(), t.id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return cmp.Or(err, httpx.Conflict("The file is no longer in the library, or is already in the queue."))
	}
	s.changed()
	s.signal()
	return httpx.NoContent(w)
}

func (s *service) handleDeleteOriginals(w http.ResponseWriter, r *http.Request) error {
	n, err := s.deleteOriginals(r.Context(), `1`)
	if err != nil {
		return httpx.Unavailable("%d originals were deleted, but not all of them. %s.", n, sentence(err))
	}
	return httpx.JSON(w, Queued{n})
}

// A result only counts while the file is still the one that was checked.
const healthFrom = ` FROM convert_health h JOIN files f ON f.id = h.file_id AND f.size = h.size AND f.modified_at = h.modified AND f.missing_at IS NULL`
const damagedCount = `SELECT count(*)` + healthFrom + ` WHERE h.problem <> ''`

func (s *service) handleHealth(w http.ResponseWriter, r *http.Request) error {
	out := Health{Damaged: []Damaged{}}
	libs, err := s.checkable(r.Context())
	if err != nil {
		return err
	}
	for _, l := range libs {
		out.Total += l.Files
	}
	if err := s.DB.QueryRowContext(r.Context(), `SELECT count(*)`+healthFrom).Scan(&out.Checked); err != nil {
		return err
	}
	rows, err := s.DB.QueryContext(r.Context(), `SELECT h.file_id, coalesce(i.id, 0), coalesce(i.type, ''), coalesce(i.title, ''), f.rel, l.name, h.problem, h.checked_at, h.requested_at`+healthFrom+`
		JOIN libraries l ON l.id = f.library_id LEFT JOIN items i ON i.id = (SELECT min(item_id) FROM item_files x WHERE x.file_id = f.id)
		WHERE h.problem <> '' ORDER BY h.checked_at DESC LIMIT 500`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var d Damaged
		if err := rows.Scan(&d.FileID, &d.ItemID, &d.ItemType, &d.Title, &d.Name, &d.Library, &d.Problem, &d.CheckedAt, &d.RequestedAt); err != nil {
			return err
		}
		d.Name = path.Base(d.Name)
		out.Damaged = append(out.Damaged, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	out.Total = max(out.Total, out.Checked)
	return httpx.JSON(w, out)
}

func (s *service) handleReplace(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	q := ReplaceRequest{FileID: id}
	var kind string
	err = s.DB.QueryRowContext(r.Context(), `SELECT i.id, i.type, f.library_id, h.problem`+healthFrom+` JOIN item_files x ON x.file_id = f.id JOIN items i ON i.id = x.item_id
		WHERE f.id = ? AND h.problem <> '' ORDER BY i.id LIMIT 1`, id).Scan(&q.ItemID, &kind, &q.LibraryID, &q.Reason)
	if err != nil {
		return err
	}
	if kind != "movie" && kind != "episode" {
		return httpx.BadRequest("Only movies and episodes can be replaced automatically.")
	}
	if _, err := s.DB.ExecContext(r.Context(), `UPDATE convert_health SET requested_at = ? WHERE file_id = ?`, db.Now(), id); err != nil {
		return err
	}
	s.Hub.Publish(events.Event{Type: "library.replace", Data: q})
	return httpx.NoContent(w)
}

func (s *service) handleTdarr(w http.ResponseWriter, r *http.Request) error {
	t, err := s.tdarr(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, t)
}

func (s *service) handleSaveTdarr(w http.ResponseWriter, r *http.Request) error {
	var in TdarrInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	set := TdarrSettings{strings.TrimRight(strings.TrimSpace(in.URL), "/"), strings.TrimSpace(in.Key), strings.TrimSpace(in.PathFrom), strings.TrimSpace(in.PathTo)}
	if set.URL != "" {
		if u, err := url.Parse(set.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil {
			return httpx.BadRequest("Enter an address such as http://192.168.1.10:8265.")
		}
	}
	old, err := s.tdarrSettings(r.Context())
	if err != nil {
		return err
	}
	if set.Key == "" && set.URL == old.URL {
		set.Key = old.Key
	}
	if err := settings.Set(r.Context(), s.DB, tdarrKey, set); err != nil {
		return err
	}
	return s.handleTdarr(w, r)
}
