package watching

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
)

// Copy is a smaller version of a title, made to take offline.
type Copy struct {
	ID       int64   `json:"id"`
	ItemID   int64   `json:"itemId"`
	Title    string  `json:"title"`
	Height   int     `json:"height"`
	Status   string  `json:"status"` // queued, working, ready, failed
	Progress float64 `json:"progress"`
	Size     int64   `json:"size"`
	Error    string  `json:"error"`
}

type CopyInput struct {
	ItemID int64 `json:"itemId"`
	Height int   `json:"height"` // 1080, 720 or 480
}

const (
	copiesEach = 20
	copyLife   = 14 * 24 * time.Hour
)

var copyRates = map[int]string{1080: "6M", 720: "3M", 480: "1500k"}

func (s *service) copyRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/watching/copies", Access: httpx.User, Summary: "Your offline copies", Resp: []Copy{}, Handle: s.handleCopies},
		{Method: "POST", Path: "/api/watching/copies", Access: httpx.User, Summary: "Make a smaller copy to take offline", Req: CopyInput{}, Resp: Copy{}, Handle: s.handleNewCopy},
		{Method: "GET", Path: "/api/watching/copies/{id}/file", Access: httpx.User, Summary: "Download a finished copy", Handle: s.handleCopyFile},
		{Method: "DELETE", Path: "/api/watching/copies/{id}", Access: httpx.User, Summary: "Delete a copy. The original is not touched", Handle: s.handleDeleteCopy},
	}
}

func (s *service) copyPath(id int64) string {
	return filepath.Join(s.copies, strconv.FormatInt(id, 10)+".mp4")
}

func (s *service) listCopies(ctx context.Context, u auth.User, where string, args ...any) ([]Copy, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, item_id, height, status, progress, size, error FROM watching_copies
		WHERE user_id = ? AND `+where+` ORDER BY id DESC`, append([]any{u.ID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Copy{}
	for rows.Next() {
		var c Copy
		if err := rows.Scan(&c.ID, &c.ItemID, &c.Height, &c.Status, &c.Progress, &c.Size, &c.Error); err != nil {
			return nil, err
		}
		all = append(all, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	out := []Copy{}
	for _, c := range all {
		it, err := s.Library.Item(ctx, u, c.ItemID)
		if errors.Is(err, sql.ErrNoRows) {
			continue // no longer shared with them
		}
		if err != nil {
			return nil, err
		}
		c.Title = it.Title
		if it.Type == "episode" && it.Season != nil && it.Number != nil {
			c.Title = fmt.Sprintf("%s S%dE%d %s", it.ParentTitle, *it.Season, *it.Number, it.Title)
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *service) handleCopies(w http.ResponseWriter, r *http.Request) error {
	out, err := s.listCopies(r.Context(), auth.From(r.Context()), "1")
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleNewCopy(w http.ResponseWriter, r *http.Request) error {
	var in CopyInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if u.Limits.NoDownloads {
		return httpx.Forbidden("Downloads are off for your account.")
	}
	if u.Limits.MaxHeight > 0 && in.Height > u.Limits.MaxHeight {
		return httpx.Forbidden("Your account plays video up to %dp.", u.Limits.MaxHeight)
	}
	if copyRates[in.Height] == "" {
		return httpx.BadRequest("Choose 1080, 720 or 480.")
	}
	if _, err := s.Library.Item(ctx, u, in.ItemID); err != nil {
		return err
	}
	files, err := s.Library.Files(ctx, u, in.ItemID)
	if err != nil {
		return err
	}
	if len(files) == 0 || files[0].Probe.Video == nil {
		return httpx.BadRequest("There is no video to copy.")
	}
	if _, err := s.Media.FFmpeg(); err != nil {
		return httpx.Unavailable("Making a smaller copy needs FFmpeg, which is not installed on the server.")
	}
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM watching_copies WHERE user_id = ?`, u.ID).Scan(&n); err != nil {
		return err
	}
	if n >= copiesEach {
		return httpx.TooMany("You have %d copies already. Delete one first.", n)
	}
	var id int64
	// Asking again retries a copy that failed, and otherwise changes nothing.
	err = s.DB.QueryRowContext(ctx, `INSERT INTO watching_copies (user_id, item_id, file_id, height, status, created_at) VALUES (?, ?, ?, ?, 'queued', ?)
		ON CONFLICT (user_id, file_id, height) DO UPDATE SET status = CASE WHEN status = 'failed' THEN 'queued' ELSE status END
		RETURNING id`, u.ID, in.ItemID, files[0].ID, in.Height, db.Now()).Scan(&id)
	if err != nil {
		return err
	}
	s.poke()
	out, err := s.listCopies(ctx, u, "id = ?", id)
	if err != nil || len(out) == 0 {
		return errors.Join(err, sql.ErrNoRows)
	}
	return httpx.Created(w, out[0])
}

func (s *service) myCopy(r *http.Request) (Copy, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return Copy{}, err
	}
	out, err := s.listCopies(r.Context(), auth.From(r.Context()), "id = ?", id)
	if err == nil && len(out) == 0 {
		err = httpx.NotFound("That copy was not found.")
	}
	if err != nil {
		return Copy{}, err
	}
	return out[0], nil
}

func (s *service) handleCopyFile(w http.ResponseWriter, r *http.Request) error {
	c, err := s.myCopy(r)
	if err != nil {
		return err
	}
	f, err := os.Open(s.copyPath(c.ID))
	if c.Status != "ready" || err != nil {
		return httpx.NotFound("That copy is not ready.")
	}
	defer f.Close()
	if r.Method == http.MethodGet {
		if err := s.Auth.Download(r.Context(), auth.From(r.Context()), fmt.Sprintf("copy:%d", c.ID), c.Size); err != nil {
			return err
		}
	}
	name := strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`"\/:*?<>|`, r) {
			return ' '
		}
		return r
	}, c.Title)
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("%s (%dp).mp4", name, c.Height)))
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

func (s *service) handleDeleteCopy(w http.ResponseWriter, r *http.Request) error {
	c, err := s.myCopy(r)
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM watching_copies WHERE id = ?`, c.ID); err != nil {
		return err
	}
	if err := os.Remove(s.copyPath(c.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return httpx.NoContent(w)
}

// tidyCopies frees the space of old copies and of files left by deleted rows.
// These are only ever files that Video Plus made in its own cache.
func (s *service) tidyCopies(ctx context.Context) {
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM watching_copies WHERE created_at < ? AND status <> 'working'`, db.Now()-copyLife.Milliseconds()); err != nil {
		return
	}
	have, err := ids(ctx, s.DB, `SELECT id FROM watching_copies`)
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, id := range have {
		keep[filepath.Base(s.copyPath(id))] = true
	}
	entries, err := os.ReadDir(s.copies)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !keep[e.Name()] {
			os.Remove(filepath.Join(s.copies, e.Name()))
		}
	}
}

// nextCopy makes the oldest waiting copy.
func (s *service) nextCopy(ctx context.Context) (bool, error) {
	var id, file, duration int64
	var height int
	var at nodes.Location
	err := s.DB.QueryRowContext(ctx, `SELECT c.id, c.file_id, c.height, f.node_id, f.root, f.rel, coalesce(json_extract(f.probe, '$.durationMs'), 0)
		FROM watching_copies c JOIN files f ON f.id = c.file_id WHERE c.status = 'queued' ORDER BY c.id LIMIT 1`).
		Scan(&id, &file, &height, &at.Node, &at.Root, &at.Rel, &duration)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	set := func(query string, args ...any) error {
		_, err := s.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE watching_copies SET `+query+` WHERE id = ?`, append(args, id)...)
		return err
	}
	if err := set(`status = 'working', error = ''`); err != nil {
		return false, err
	}
	var last time.Time
	size, err := s.convert(ctx, at, height, s.copyPath(id), func(done time.Duration) {
		if duration > 0 && time.Since(last) > time.Second {
			last = time.Now()
			_ = set(`progress = ?`, min(0.99, float64(done.Milliseconds())/float64(duration)))
		}
	})
	switch {
	case ctx.Err() != nil:
		return false, set(`status = 'queued', progress = 0`)
	case err != nil:
		s.Log.Warn("could not make an offline copy", "file", at.Rel, "error", err)
		return true, set(`status = 'failed', error = 'This file could not be converted. The server log has the details.'`)
	}
	return true, set(`status = 'ready', progress = 1, size = ?`, size)
}

// convert writes an H.264 and AAC file that any phone plays.
func (s *service) convert(ctx context.Context, at nodes.Location, height int, out string, report func(time.Duration)) (int64, error) {
	bin, err := s.Media.FFmpeg()
	if err != nil {
		return 0, err
	}
	input, err := s.Nodes.Input(ctx, at)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(s.copies, 0o750); err != nil {
		return 0, err
	}
	part := out + ".part"
	defer os.Remove(part)
	cmd := exec.CommandContext(ctx, bin, "-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-progress", "pipe:1", "-i", input,
		"-map", "0:V:0", "-map", "0:a:0?", "-sn", "-dn", "-vf", fmt.Sprintf("scale=-2:'trunc(min(ih,%d)/2)*2',format=yuv420p", height),
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-maxrate", copyRates[height], "-bufsize", "12M",
		"-c:a", "aac", "-ac", "2", "-b:a", "160k", "-movflags", "+faststart", "-f", "mp4", "file:"+part)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		if v, ok := strings.CutPrefix(sc.Text(), "out_time_us="); ok {
			if us, err := strconv.ParseInt(v, 10, 64); err == nil {
				report(time.Duration(us) * time.Microsecond)
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		return 0, fmt.Errorf("ffmpeg: %w: %s", err, msg[max(0, len(msg)-500):])
	}
	info, err := os.Stat(part)
	if err != nil {
		return 0, err
	}
	return info.Size(), os.Rename(part, out)
}
