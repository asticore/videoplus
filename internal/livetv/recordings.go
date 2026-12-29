package livetv

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/settings"
)

// Recording is a planned, running or finished recording.
type Recording struct {
	ID          int64  `json:"id"`
	RuleID      int64  `json:"ruleId"` // the series it belongs to, or 0
	ChannelID   int64  `json:"channelId"`
	Channel     string `json:"channel"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle"`
	Description string `json:"description"`
	Season      int    `json:"season"`
	Episode     int    `json:"episode"`
	Start       int64  `json:"start"`
	Stop        int64  `json:"stop"`
	PadBefore   int    `json:"padBefore"` // extra minutes
	PadAfter    int    `json:"padAfter"`
	Status      string `json:"status"` // scheduled, recording, saving, done, failed, cancelled or trashed
	Error       string `json:"error"`
	ItemID      int64  `json:"itemId"` // the finished recording in your library, or 0
	// Conflict means that more channels are planned than the provider allows.
	Conflict bool `json:"conflict"`
}

// Recordings is what the recordings page shows.
type Recordings struct {
	Ready      bool        `json:"ready"` // a folder has been chosen
	Recordings []Recording `json:"recordings"`
	Rules      []Rule      `json:"rules"`
}

// Rule records every episode of a series.
type Rule struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	ChannelID int64  `json:"channelId"` // 0 is any channel
	Channel   string `json:"channel"`
	NewOnly   bool   `json:"newOnly"` // skips programmes the guide calls repeats

	user int64
}

// RecordInput plans one recording, either of a programme or between two times.
type RecordInput struct {
	ChannelID   int64  `json:"channelId"`
	ProgrammeID int64  `json:"programmeId"`
	Title       string `json:"title"`
	Start       int64  `json:"start"`
	Stop        int64  `json:"stop"`
}

// RuleInput records a series.
type RuleInput struct {
	Title     string `json:"title"`
	ChannelID int64  `json:"channelId"` // 0 is any channel
	NewOnly   bool   `json:"newOnly"`
}

func (s *service) recordingRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/livetv/recordings", Access: httpx.User, Summary: "Planned and finished recordings. Admins see everyone's", Resp: Recordings{}, Handle: s.handleRecordings},
		{Method: "POST", Path: "/api/livetv/recordings", Access: httpx.User, Summary: "Record a programme, or a channel between two times", Req: RecordInput{}, Resp: Recording{}, Handle: s.handleRecord},
		{Method: "DELETE", Path: "/api/livetv/recordings/{id}", Access: httpx.User, Summary: "Cancel or stop a recording, or remove a finished one so it can be restored until you delete it for good", Handle: s.handleUnrecord},
		{Method: "POST", Path: "/api/livetv/recordings/{id}/restore", Access: httpx.User, Summary: "Restore a removed or cancelled recording", Handle: s.handleRestore},
		{Method: "POST", Path: "/api/livetv/rules", Access: httpx.User, Summary: "Record a series", Req: RuleInput{}, Resp: Rule{}, Handle: s.handleAddRule},
		{Method: "DELETE", Path: "/api/livetv/rules/{id}", Access: httpx.User, Summary: "Stop recording a series. What was recorded stays", Handle: s.handleRemoveRule},
		{Method: "GET", Path: "/api/livetv/settings", Access: httpx.Admin, Summary: "Live TV settings", Resp: Settings{}, Handle: s.handleSettings},
		{Method: "PUT", Path: "/api/livetv/settings", Access: httpx.Admin, Summary: "Change live TV settings", Req: Settings{}, Resp: Settings{}, Handle: s.handleSaveSettings},
	}
}

func (s *service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	set, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	// The library is the truth: someone may have changed or removed it.
	if set.Folder, _, err = s.folder(r.Context(), set); err != nil {
		set.Folder = ""
	}
	return httpx.JSON(w, set)
}

func (s *service) handleSaveSettings(w http.ResponseWriter, r *http.Request) error {
	var in Settings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.RewindMinutes < 1 || in.RewindMinutes > 240 {
		return httpx.BadRequest("Rewind must be between 1 and 240 minutes.")
	}
	if in.PadBefore < 0 || in.PadBefore > 60 || in.PadAfter < 0 || in.PadAfter > 180 {
		return httpx.BadRequest("Start at most 60 minutes early and stop at most 180 minutes late.")
	}
	ctx := r.Context()
	old, err := s.settings(ctx)
	if err != nil {
		return err
	}
	in.LibraryID = old.LibraryID
	was, _, err := s.folder(ctx, old)
	if err != nil {
		was = ""
	}
	if in.Folder != "" && in.Folder != was {
		l, err := s.lib.Create(ctx, library.LibraryInput{Name: "TV recordings", Kind: kindID, Folders: []library.Folder{{NodeID: 1, Path: in.Folder}}}, nil)
		if err != nil {
			return err
		}
		in.LibraryID = l.ID
	}
	in.Folder = "" // read from the library
	if err := settings.Set(ctx, s.db, settingsKey, in); err != nil {
		return err
	}
	return s.handleSettings(w, r)
}

func (s *service) recordings(ctx context.Context, u auth.User, where string, args ...any) ([]Recording, error) {
	if !u.Admin() {
		where, args = where+` AND r.user_id = ?`, append(args, u.ID)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, coalesce(r.rule_id, 0), coalesce(r.channel_id, 0), r.channel_name, r.title, r.subtitle, r.description, r.season, r.episode, r.start, r.stop, r.pad_before, r.pad_after, r.status, r.error,
		coalesce((SELECT x.item_id FROM files f JOIN item_files x ON x.file_id = f.id WHERE r.status = 'done' AND f.library_id = r.library_id AND f.node_id = 1 AND f.root = r.root AND f.rel = r.rel), 0)
		FROM livetv_recordings r WHERE `+where+` ORDER BY r.start, r.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Recording{}
	for rows.Next() {
		var x Recording
		if err := rows.Scan(&x.ID, &x.RuleID, &x.ChannelID, &x.Channel, &x.Title, &x.Subtitle, &x.Description, &x.Season, &x.Episode, &x.Start, &x.Stop, &x.PadBefore, &x.PadAfter, &x.Status, &x.Error, &x.ItemID); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].ItemID == 0 {
			continue
		}
		// Only link it when the person may open that library.
		if _, err := s.lib.Item(ctx, u, out[i].ItemID); err != nil {
			out[i].ItemID = 0
		}
	}
	return out, nil
}

// conflicts marks plans that need more connections than a provider allows.
func (s *service) conflicts(ctx context.Context, list []Recording) error {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.channel_id, r.start, r.stop, t.source_id, CASE x.max_streams WHEN 0 THEN x.found_max ELSE x.max_streams END
		FROM livetv_recordings r JOIN livetv_streams t ON t.id = (SELECT id FROM livetv_streams WHERE channel_id = r.channel_id ORDER BY missing_at > 0, fails >= 2, position, id LIMIT 1)
		JOIN livetv_sources x ON x.id = t.source_id WHERE r.status IN ('scheduled', 'recording')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type plan struct {
		id, channel, start, stop, source int64
		limit                            int
	}
	var all []plan
	for rows.Next() {
		var p plan
		if err := rows.Scan(&p.id, &p.channel, &p.start, &p.stop, &p.source, &p.limit); err != nil {
			return err
		}
		all = append(all, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	bad := map[int64]bool{}
	for _, p := range all {
		// The most is always reached at the start of one of them.
		on := map[int64]bool{}
		for _, o := range all {
			if o.source == p.source && o.start <= p.start && o.stop > p.start {
				on[o.channel] = true
			}
		}
		if p.limit > 0 && len(on) > p.limit {
			bad[p.id] = true
		}
	}
	for i := range list {
		list[i].Conflict = bad[list[i].ID]
	}
	return nil
}

func (s *service) handleRecordings(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	set, err := s.settings(ctx)
	if err != nil {
		return err
	}
	out := Recordings{Rules: []Rule{}}
	if _, _, err := s.folder(ctx, set); err == nil {
		out.Ready = true
	}
	if out.Recordings, err = s.recordings(ctx, u, `r.status <> 'removed'`); err != nil {
		return err
	}
	if err := s.conflicts(ctx, out.Recordings); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT x.id, x.title, coalesce(x.channel_id, 0), coalesce(c.name, ''), x.new_only FROM livetv_rules x LEFT JOIN livetv_channels c ON c.id = x.channel_id
		WHERE ? OR x.user_id = ? ORDER BY x.title`, u.Admin(), u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var x Rule
		if err := rows.Scan(&x.ID, &x.Title, &x.ChannelID, &x.Channel, &x.NewOnly); err != nil {
			return err
		}
		out.Rules = append(out.Rules, x)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// mayRecord checks the person and that there is somewhere to record to.
func (s *service) mayRecord(ctx context.Context, u auth.User) (Settings, error) {
	if !adult(u) {
		return Settings{}, httpx.Forbidden("Ask an adult to record this.")
	}
	set, err := s.settings(ctx)
	if err != nil {
		return set, err
	}
	if _, _, err := s.folder(ctx, set); err != nil {
		return set, httpx.Conflict("An admin has to choose a folder for recordings in Settings, Live TV first.")
	}
	return set, nil
}

func (s *service) handleRecord(w http.ResponseWriter, r *http.Request) error {
	var in RecordInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	set, err := s.mayRecord(ctx, u)
	if err != nil {
		return err
	}
	c, err := s.channel(ctx, u, in.ChannelID)
	if err != nil {
		return err
	}
	p := Programme{Title: strings.TrimSpace(clean(in.Title)), Start: in.Start, Stop: in.Stop}
	if in.ProgrammeID != 0 {
		if p, err = s.programme(ctx, c, in.ProgrammeID); err != nil {
			return err
		}
	} else {
		set.PadBefore, set.PadAfter = 0, 0
		if p.Title == "" {
			p.Title = c.Name
		}
	}
	if p.Stop <= db.Now() || p.Stop <= p.Start || p.Stop-p.Start > 24*3600_000 {
		return httpx.BadRequest("Choose an end that is in the future and at most 24 hours after the start.")
	}
	var id int64
	err = s.db.QueryRowContext(ctx, `SELECT id FROM livetv_recordings WHERE channel_id = ? AND start = ? AND status IN ('scheduled', 'recording')`, c.ID, p.Start).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.QueryRowContext(ctx, `INSERT INTO livetv_recordings (user_id, channel_id, channel_name, title, subtitle, description, season, episode, start, stop, pad_before, pad_after, status, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'scheduled', ?) RETURNING id`, u.ID, c.ID, c.Name, p.Title, p.Subtitle, p.Description, p.Season, p.Episode, p.Start, p.Stop, set.PadBefore, set.PadAfter, db.Now()).Scan(&id)
	} else if err == nil {
		return httpx.Conflict("%s is already going to be recorded.", p.Title)
	}
	if err != nil {
		return err
	}
	s.signal()
	s.changed("recordings")
	list, err := s.recordings(ctx, u, `r.id = ?`, id)
	if err != nil || len(list) == 0 {
		return errors.Join(err, errors.New("the new recording is gone"))
	}
	if err := s.conflicts(ctx, list); err != nil {
		return err
	}
	return httpx.Created(w, list[0])
}

func (s *service) one(r *http.Request) (Recording, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return Recording{}, err
	}
	list, err := s.recordings(r.Context(), auth.From(r.Context()), `r.id = ?`, id)
	if err != nil {
		return Recording{}, err
	}
	if len(list) == 0 {
		return Recording{}, httpx.NotFound("That recording was not found.")
	}
	return list[0], nil
}

func (s *service) handleUnrecord(w http.ResponseWriter, r *http.Request) error {
	x, err := s.one(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	switch x.Status {
	case "scheduled":
		// Remembered, so the series does not plan it again.
		if x.RuleID != 0 {
			_, err = s.db.ExecContext(ctx, `UPDATE livetv_recordings SET status = 'cancelled' WHERE id = ?`, x.ID)
			break
		}
		fallthrough
	case "failed", "cancelled":
		_, err = s.db.ExecContext(ctx, `DELETE FROM livetv_recordings WHERE id = ?`, x.ID)
	case "recording":
		// What was recorded so far is kept.
		s.mu.Lock()
		if stop := s.running[x.ID]; stop != nil {
			stop()
		}
		s.mu.Unlock()
	case "done":
		err = s.trash(ctx, x.ID)
	case "trashed":
		err = s.purge(ctx, `id = ?`, x.ID)
	default:
		err = httpx.Conflict("This recording is being saved. Try again in a moment.")
	}
	if err != nil {
		return err
	}
	s.changed("recordings")
	return httpx.NoContent(w)
}

func (s *service) place(ctx context.Context, id int64) (root, rel string, lib int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT root, rel, library_id FROM livetv_recordings WHERE id = ?`, id).Scan(&root, &rel, &lib)
	return root, rel, lib, err
}

func (s *service) trash(ctx context.Context, id int64) error {
	root, rel, lib, err := s.place(ctx, id)
	if err != nil {
		return err
	}
	f, err := s.files()
	if err != nil {
		return err
	}
	status := "trashed"
	if err := f.Rename(ctx, root, rel, hiddenName(rel)); err != nil {
		if !gone(root, rel) {
			return err
		}
		status = "removed" // someone already deleted it
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE livetv_recordings SET status = ?, trashed_at = ? WHERE id = ?`, status, db.Now(), id); err != nil {
		return err
	}
	return s.lib.QueueScan(ctx, lib, false)
}

func (s *service) handleRestore(w http.ResponseWriter, r *http.Request) error {
	x, err := s.one(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	switch x.Status {
	case "cancelled":
		if x.Stop <= db.Now() {
			return httpx.BadRequest("%s is already over.", x.Title)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE livetv_recordings SET status = 'scheduled' WHERE id = ?`, x.ID); err != nil {
			return err
		}
		s.signal()
	case "trashed":
		root, rel, lib, err := s.place(ctx, x.ID)
		if err != nil {
			return err
		}
		f, err := s.files()
		if err != nil {
			return err
		}
		if err := f.Rename(ctx, root, hiddenName(rel), rel); err != nil {
			return httpx.Conflict("The file could not be restored: %v", err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE livetv_recordings SET status = 'done', trashed_at = 0 WHERE id = ?`, x.ID); err != nil {
			return err
		}
		if err := s.lib.QueueScan(ctx, lib, false); err != nil {
			return err
		}
	default:
		return httpx.Conflict("There is nothing to restore.")
	}
	s.changed("recordings")
	return httpx.NoContent(w)
}

func (s *service) handleAddRule(w http.ResponseWriter, r *http.Request) error {
	var in RuleInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if _, err := s.mayRecord(ctx, u); err != nil {
		return err
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return httpx.BadRequest("Choose a series to record.")
	}
	out := Rule{Title: in.Title, ChannelID: in.ChannelID, NewOnly: in.NewOnly}
	if in.ChannelID != 0 {
		c, err := s.channel(ctx, u, in.ChannelID)
		if err != nil {
			return err
		}
		out.Channel = c.Name
	}
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM livetv_rules WHERE title = ? AND coalesce(channel_id, 0) IN (0, ?)`, in.Title, in.ChannelID).Scan(&out.ID); err == nil {
		return httpx.Conflict("%s is already being recorded.", in.Title)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := s.db.QueryRowContext(ctx, `INSERT INTO livetv_rules (user_id, title, channel_id, new_only, created_at) VALUES (?, ?, nullif(?, 0), ?, ?) RETURNING id`, u.ID, in.Title, in.ChannelID, in.NewOnly, db.Now()).Scan(&out.ID); err != nil {
		return err
	}
	if err := s.applyRules(ctx); err != nil {
		return err
	}
	s.changed("recordings")
	return httpx.Created(w, out)
}

func (s *service) handleRemoveRule(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT id FROM livetv_rules WHERE id = ? AND (? OR user_id = ?)`, id, u.Admin(), u.ID).Scan(new(int64)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM livetv_recordings WHERE rule_id = ? AND status IN ('scheduled', 'cancelled')`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM livetv_rules WHERE id = ?`, id)
		return err
	}); err != nil {
		return err
	}
	s.changed("recordings")
	return httpx.NoContent(w)
}
