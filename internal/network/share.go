package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/playback"
)

// This file is the side that gives: what a linked server may copy from here.

// ShareInput is what an owner lets a linked server copy.
type ShareInput struct {
	Libraries []int64 `json:"libraries"`
	WeekGB    int     `json:"weekGb"` // in any 7 days, 0 is no limit
	Mbps      int     `json:"mbps"`   // 0 is no limit
	Relay     bool    `json:"relay"`  // also pass it what other linked servers allow
	Onward    bool    `json:"onward"` // it may pass these libraries to servers further away
}

// Share adds what was copied.
type Share struct {
	ShareInput
	Week   int64  `json:"week"` // bytes sent in the last 7 days
	Recent []Sent `json:"recent"`
}

// Sent is a file that a linked server fetched.
type Sent struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	At    int64  `json:"at"`
}

// Title is something a linked server can copy. Folder means it holds others,
// such as a show.
type Title struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	Full     string `json:"full"` // with the titles it belongs to
	Year     int    `json:"year"`
	Season   *int   `json:"season"`
	Number   *int   `json:"number"`
	Overview string `json:"overview"`
	Folder   bool   `json:"folder"`
	Files    int    `json:"files"`
	Size     int64  `json:"size"`
	Here     bool   `json:"here"` // filled in by the server that asks
}

// PeerFile is a file to copy. One with Sub set is a subtitle file beside File.
type PeerFile struct {
	File     int64  `json:"file"`
	Sub      string `json:"sub,omitempty"`
	Rel      string `json:"rel"`
	Size     int64  `json:"size"` // 0 for a subtitle file
	Modified int64  `json:"modified"`
}

const (
	week     = 7 * 24 * 60 * 60 * 1000
	pageSize = 60
	maxFiles = 5000
	maxSub   = 20 << 20
	chunk    = 256 << 10
)

// personal kinds never leave, whatever an owner picks.
var personal = []string{"photos", "adult"}

// share returns what a linked server may copy now. Private and closed libraries,
// and those of modules that are off, are left out.
func (s *service) share(ctx context.Context, id string) (ShareInput, error) {
	in := ShareInput{Libraries: []int64{}}
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT h.libraries, h.week_gb, h.mbps, h.relay, h.onward FROM network_shares h JOIN network_servers n ON n.id = h.server_id
		WHERE h.server_id = ? AND n.linked = 1`, id).Scan(&raw, &in.WeekGB, &in.Mbps, &in.Relay, &in.Onward)
	if noRows(err) {
		return in, nil
	}
	if err != nil {
		return in, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, kind FROM libraries WHERE id IN (SELECT value FROM json_each(?)) AND closed = 0 AND owner_id IS NULL ORDER BY id`, raw)
	if err != nil {
		return in, err
	}
	defer rows.Close()
	for rows.Next() {
		var lib int64
		var kind string
		if err := rows.Scan(&lib, &kind); err != nil {
			return in, err
		}
		if s.Library.Extensions(kind) != nil && !slices.Contains(personal, kind) {
			in.Libraries = append(in.Libraries, lib)
		}
	}
	return in, rows.Err()
}

func (s *service) sent(ctx context.Context, id string) (n int64, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT coalesce(sum(bytes), 0) FROM network_sent WHERE server_id = ? AND at > ?`, id, db.Now()-week).Scan(&n)
	return n, err
}

func (s *service) handleShare(w http.ResponseWriter, r *http.Request) error {
	to, err := s.linkedServer(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	out := Share{Recent: []Sent{}}
	if out.ShareInput, err = s.share(ctx, to.ID); err != nil {
		return err
	}
	if out.Week, err = s.sent(ctx, to.ID); err != nil {
		return err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT name, bytes, at FROM network_sent WHERE server_id = ? ORDER BY id DESC LIMIT 20`, to.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var x Sent
		if err := rows.Scan(&x.Name, &x.Bytes, &x.At); err != nil {
			return err
		}
		out.Recent = append(out.Recent, x)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleSaveShare(w http.ResponseWriter, r *http.Request) error {
	to, err := s.linkedServer(r)
	if err != nil {
		return err
	}
	var in ShareInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.WeekGB < 0 || in.WeekGB > 1_000_000 || in.Mbps < 0 || in.Mbps > 100_000 {
		return httpx.BadRequest("That limit is not valid.")
	}
	ctx := r.Context()
	raw, err := json.Marshal(append([]int64{}, in.Libraries...))
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO network_shares (server_id, libraries, week_gb, mbps, relay, onward) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET libraries = excluded.libraries, week_gb = excluded.week_gb, mbps = excluded.mbps,
		relay = excluded.relay, onward = excluded.onward`, to.ID, string(raw), in.WeekGB, in.Mbps, in.Relay, in.Onward); err != nil {
		return err
	}
	now, err := s.share(ctx, to.ID)
	if err != nil {
		return err
	}
	s.Auth.Audit(r, auth.From(ctx).Name, "Changed what a linked server may copy", fmt.Sprintf("%s: %d libraries, passes on others: %t, may pass these on: %t", to.Name, len(now.Libraries), now.Relay, now.Onward))
	return httpx.NoContent(w)
}

// giving checks a request from a linked server. One that came through other
// servers arrives on a peer/passed path and says which.
func (s *service) giving(w http.ResponseWriter, r *http.Request, what string) (Server, ask, ShareInput, error) {
	path, through := "peer/"+what, strings.Contains(r.URL.Path, "/"+passed)
	if through {
		path = passed + what
	}
	from, _, a, err := s.receive(w, r, path)
	if err == nil && through != (len(a.Via) > 0) {
		err = httpx.Forbidden("That request could not be checked.")
	}
	if err == nil {
		err = s.linked(r, from.ID)
	}
	if err != nil {
		return from, a, ShareInput{}, err
	}
	in, err := s.share(r.Context(), from.ID)
	return from, a, in, err
}

// own checks that this server's libraries may go to whoever asks.
func own(a ask, in ShareInput) error {
	if len(in.Libraries) == 0 {
		return httpx.Forbidden("The owner has not allowed copies to your server.")
	}
	if len(a.Via) > 0 && !in.Onward {
		return httpx.Forbidden("The owner does not allow these to be passed on.")
	}
	return nil
}

func (s *service) titles(ctx context.Context, libraries []int64, where, tail string, args ...any) ([]Title, error) {
	libs, err := json.Marshal(libraries)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT i.id, l.kind, i.type, i.title, i.year, i.season, i.number, i.overview,
		trim(coalesce((SELECT coalesce((SELECT title || ' · ' FROM items WHERE id = p.parent_id), '') || p.title || ' · ' FROM items p WHERE p.id = i.parent_id), '') || i.title),
		EXISTS (SELECT 1 FROM items c WHERE c.parent_id = i.id AND c.available = 1)`+shared+`
		WHERE i.available = 1 AND i.library_id IN (SELECT value FROM json_each(?)) AND `+where+tail, append([]any{string(libs)}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Title{}
	for rows.Next() {
		var t Title
		if err := rows.Scan(&t.ID, &t.Kind, &t.Type, &t.Title, &t.Year, &t.Season, &t.Number, &t.Overview, &t.Full, &t.Folder); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if err := s.DB.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(f.size), 0) FROM files f WHERE `+below, out[i].ID).Scan(&out[i].Files, &out[i].Size); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// below finds the files of an item and of everything in it.
const below = `f.missing_at IS NULL AND f.id IN (WITH RECURSIVE t(id) AS (SELECT ? UNION SELECT c.id FROM items c JOIN t ON c.parent_id = t.id)
	SELECT x.file_id FROM item_files x JOIN t ON t.id = x.item_id)`

func (s *service) handlePeerTitles(w http.ResponseWriter, r *http.Request) error {
	from, a, in, err := s.giving(w, r, "titles")
	if err != nil {
		return err
	}
	if len(a.Route) > 0 {
		return s.passOn(w, r, "titles", from, a, in)
	}
	if err := own(a, in); err != nil {
		return err
	}
	ctx := r.Context()
	where, args := "i.parent_id IS NULL", []any{}
	switch search := strings.TrimSpace(a.Search); {
	case a.Item != 0:
		where, args = "i.id = ?", []any{a.Item}
	case a.Parent != 0:
		where, args = "i.parent_id = ?", []any{a.Parent}
	case search != "":
		where, args = `i.parent_id IS NULL AND i.title LIKE ? ESCAPE '\'`, []any{"%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search) + "%"}
	}
	var out answer
	if out.Titles, err = s.titles(ctx, in.Libraries, where, ` ORDER BY i.season, i.number, i.sort_title, i.id LIMIT `+strconv.Itoa(pageSize)+` OFFSET ?`, append(args, max(0, a.Offset))...); err != nil {
		return err
	}
	libs, err := json.Marshal(in.Libraries)
	if err != nil {
		return err
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*)`+shared+` WHERE i.available = 1 AND i.library_id IN (SELECT value FROM json_each(?)) AND `+where,
		append([]any{string(libs)}, args...)...).Scan(&out.Total); err != nil {
		return err
	}
	return s.reply(w, r, out)
}

func (s *service) handlePeerFiles(w http.ResponseWriter, r *http.Request) error {
	from, a, in, err := s.giving(w, r, "files")
	if err != nil {
		return err
	}
	if len(a.Route) > 0 {
		return s.passOn(w, r, "files", from, a, in)
	}
	if err := own(a, in); err != nil {
		return err
	}
	ctx := r.Context()
	found, err := s.titles(ctx, in.Libraries, "i.id = ?", "", a.Item)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return httpx.NotFound("That title is no longer there.")
	}
	if found[0].Files > maxFiles {
		return httpx.BadRequest("That is more than %d files. Copy a part of it, such as one season.", maxFiles)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT f.id, f.node_id, f.root, f.rel, f.size, f.modified_at FROM files f WHERE `+below+` ORDER BY f.rel, f.id`, a.Item)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := answer{Titles: found}
	var at []nodes.Location
	for rows.Next() {
		var f PeerFile
		var l nodes.Location
		if err := rows.Scan(&f.File, &l.Node, &l.Root, &l.Rel, &f.Size, &f.Modified); err != nil {
			return err
		}
		f.Rel = l.Rel
		out.Files, at = append(out.Files, f), append(at, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	type folder struct {
		node      int64
		root, dir string
	}
	names := map[folder][]string{}
	for i, l := range at {
		dir := folder{l.Node, l.Root, folderOf(l.Rel)}
		if _, ok := names[dir]; !ok {
			if names[dir], err = s.names(ctx, l); err != nil {
				return httpx.Unavailable("The computer that has those files is offline.")
			}
		}
		for _, n := range playback.Sidecars(names[dir], path.Base(l.Rel)) {
			out.Files = append(out.Files, PeerFile{File: out.Files[i].File, Sub: n, Rel: path.Join(path.Dir(l.Rel), n)})
		}
	}
	return s.reply(w, r, out)
}

func folderOf(rel string) string {
	if d := path.Dir(rel); d != "." {
		return d
	}
	return ""
}

func (s *service) names(ctx context.Context, l nodes.Location) ([]string, error) {
	node, err := s.Nodes.Get(l.Node)
	if err != nil {
		return nil, err
	}
	names, err := node.ReadDir(ctx, l.Root, folderOf(l.Rel))
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return names, err
}

// handlePeerFile sends one file within the owner's limits.
func (s *service) handlePeerFile(w http.ResponseWriter, r *http.Request) error {
	from, a, in, err := s.giving(w, r, "file")
	if err != nil {
		return err
	}
	if len(a.Route) > 0 {
		return s.passFile(w, r, from, a, in)
	}
	if err := own(a, in); err != nil {
		return err
	}
	ctx := r.Context()
	gone := httpx.NotFound("That file is no longer there.")
	if a.File == nil || a.Offset < 0 {
		return gone
	}
	libs, err := json.Marshal(in.Libraries)
	if err != nil {
		return err
	}
	var l nodes.Location
	if err := s.DB.QueryRowContext(ctx, `SELECT node_id, root, rel FROM files WHERE id = ? AND missing_at IS NULL AND library_id IN (SELECT value FROM json_each(?))`,
		a.File.File, string(libs)).Scan(&l.Node, &l.Root, &l.Rel); noRows(err) {
		return gone
	} else if err != nil {
		return err
	}
	if a.File.Sub != "" {
		names, err := s.names(ctx, l)
		if err != nil {
			return httpx.Unavailable("The computer that has that file is offline.")
		}
		if !slices.Contains(playback.Sidecars(names, path.Base(l.Rel)), a.File.Sub) {
			return gone
		}
		l.Rel = path.Join(path.Dir(l.Rel), a.File.Sub)
	}

	done, err := s.one(from.ID)
	if err != nil {
		return err
	}
	defer done()

	body, info, err := s.Nodes.Open(ctx, l)
	if errors.Is(err, os.ErrNotExist) {
		return gone
	}
	if err != nil {
		return httpx.Unavailable("The computer that has that file is offline.")
	}
	defer body.Close()
	if a.File.Sub == "" && (info.Size != a.File.Size || info.Modified != a.File.Modified) || a.File.Sub != "" && info.Size > maxSub || a.Offset > info.Size {
		return httpx.Conflict("That file has changed. Start the copy again.")
	}
	if _, err := body.Seek(a.Offset, io.SeekStart); err != nil {
		return err
	}
	return s.give(ctx, w, body, path.Base(l.Rel), info.Size, info.Size-a.Offset, in, from.ID,
		func(now ShareInput) bool { return own(a, now) == nil })
}

// startSent starts the count of a file that is being sent.
func (s *service) startSent(ctx context.Context, to, name string) (row int64, err error) {
	now := db.Now()
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM network_sent WHERE at < ?`, now-30*24*60*60*1000); err != nil {
		return 0, err
	}
	err = s.DB.QueryRowContext(ctx, `INSERT INTO network_sent (server_id, name, bytes, at) VALUES (?, ?, 0, ?) RETURNING id`, to, name, now).Scan(&row)
	return row, err
}

// pour sends left bytes at the allowed speed and counts them. It stops when the
// owner no longer allows it.
func (s *service) pour(ctx context.Context, w http.ResponseWriter, body io.Reader, left int64, mbps int, row int64, to string, allowed func(ShareInput) bool) error {
	conn := http.NewResponseController(w)
	defer conn.SetWriteDeadline(time.Time{})
	var sent int64
	count := func() error {
		_, err := s.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE network_sent SET bytes = ? WHERE id = ?`, sent, row)
		return err
	}
	defer count()
	start, saved := time.Now(), time.Now()
	buf := make([]byte, chunk)
	for sent < left {
		n, err := io.ReadFull(body, buf[:min(int64(len(buf)), left-sent)])
		if err != nil {
			return err
		}
		_ = conn.SetWriteDeadline(time.Now().Add(time.Minute))
		n, err = w.Write(buf[:n])
		sent += int64(n)
		if err != nil {
			return err
		}
		if mbps > 0 {
			due := start.Add(time.Duration(float64(sent) * 8000 / float64(mbps))) // nanoseconds
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Until(due)):
			}
		}
		if time.Since(saved) > 5*time.Second {
			saved = time.Now()
			if err := count(); err != nil {
				return err
			}
			if in, err := s.share(ctx, to); err != nil || !allowed(in) {
				return errors.Join(err, errors.New("the owner stopped it"))
			}
		}
	}
	return nil
}
