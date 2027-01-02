package network

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/disk"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// This file is the side that takes: titles this server copies from linked ones.

// Titles is one page of what a linked server offers.
type Titles struct {
	Titles []Title `json:"titles"`
	Total  int     `json:"total"`
}

// Copies is what the page about copies shows.
type Copies struct {
	Allowed bool     `json:"allowed"` // this account may ask for copies
	Auto    bool     `json:"auto"`    // see CopySettings
	Servers []Linked `json:"servers"`
	Copies  []Copy   `json:"copies"`
}

// Linked is a linked server without its addresses.
type Linked struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Copy is a title that comes, or came, from a linked server.
type Copy struct {
	ID        int64  `json:"id"`
	Server    string `json:"server"`
	Title     string `json:"title"`
	Library   string `json:"library"`
	Person    string `json:"person"`
	Status    string `json:"status"` // asked, queued, copying, ready, failed
	Size      int64  `json:"size"`
	Done      int64  `json:"done"`
	Error     string `json:"error"`
	RetryAt   int64  `json:"retryAt"`
	CreatedAt int64  `json:"createdAt"`
}

type CopyInput struct {
	ServerID string `json:"serverId"`
	ItemID   int64  `json:"itemId"`
	// Route leads on from ServerID to a server further away. See Reach.
	Route []string `json:"route"`
	// LibraryID is where it goes. 0 picks the first library of the same kind.
	LibraryID int64 `json:"libraryId"`
}

// CopySettings decides whether a member's copy waits for an admin. Without
// asking, it counts as their download.
type CopySettings struct {
	Auto bool `json:"auto"`
}

const (
	copyKey  = "network.copies"
	openAsks = 20
	spare    = 1 << 30 // left free on the disk
)

// mayCopy leaves out accounts that see less than everything, because another
// server does not know their limits.
func mayCopy(u auth.User) bool {
	return u.Admin() || u.Role == auth.RoleMember && !u.Restricted()
}

func copier(r *http.Request) (auth.User, error) {
	u := auth.From(r.Context())
	if !mayCopy(u) {
		return u, httpx.Forbidden("Your account cannot copy from other servers. Ask the owner of this server.")
	}
	return u, nil
}

func (s *service) handleTitles(w http.ResponseWriter, r *http.Request) error {
	u, err := copier(r)
	if err != nil {
		return err
	}
	to, err := s.linkedServer(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	got, err := s.send(ctx, to, "peer/titles", ask{Search: r.URL.Query().Get("search"),
		Route:  route(r.URL.Query().Get("route")),
		Parent: int64(httpx.QueryInt(r, "parent", 0, 0, 1<<31-1)), Offset: int64(httpx.QueryInt(r, "offset", 0, 0, 1<<31-1))})
	if err != nil {
		return err
	}
	if err := arrived(to, route(r.URL.Query().Get("route")), got); err != nil {
		return err
	}
	out := Titles{Titles: append([]Title{}, got.Titles...), Total: got.Total}
	where, args := u.LibraryFilter("i.library_id")
	for i := range out.Titles {
		t := &out.Titles[i]
		if t.Type != "movie" && t.Type != "show" {
			continue // the names of others say too little
		}
		if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM items i WHERE i.type = ? AND i.available = 1 AND i.title = ? COLLATE NOCASE AND i.year = ? AND `+where+`)`,
			append([]any{t.Type, t.Title, t.Year}, args...)...).Scan(&t.Here); err != nil {
			return err
		}
	}
	return httpx.JSON(w, out)
}

// route reads a list of server ids from a query.
func route(raw string) []string {
	if raw == "" {
		return nil
	}
	return strings.Split(raw, ",")
}

// arrived makes sure an answer for a server further away came from there, and
// not from the linked one itself.
func arrived(to Server, route []string, got answer) error {
	if len(route) > 0 && got.Source == "" {
		return httpx.BadRequest("%s cannot pass that on. It may need an update.", to.Name)
	}
	return nil
}

func (s *service) handleCopies(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	conf, err := settings.Get(ctx, s.DB, copyKey, CopySettings{})
	if err != nil {
		return err
	}
	out := Copies{Allowed: mayCopy(u), Auto: conf.Auto, Servers: []Linked{}, Copies: []Copy{}}
	if !out.Allowed {
		return httpx.JSON(w, out)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT c.id, c.server_id, c.title, l.name, coalesce(p.name, ''), c.status, c.size, c.done, c.error, c.retry_at, c.created_at, c.source
		FROM network_copies c JOIN libraries l ON l.id = c.library_id LEFT JOIN users p ON p.id = c.user_id
		WHERE ? OR c.user_id = ? ORDER BY c.status = 'ready', c.id DESC LIMIT 200`, u.Admin(), u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var sources []string
	for rows.Next() {
		var c Copy
		var source string
		if err := rows.Scan(&c.ID, &c.Server, &c.Title, &c.Library, &c.Person, &c.Status, &c.Size, &c.Done, &c.Error, &c.RetryAt, &c.CreatedAt, &source); err != nil {
			return err
		}
		out.Copies, sources = append(out.Copies, c), append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	all, err := s.links(ctx)
	if err != nil {
		return err
	}
	for _, v := range all {
		out.Servers = append(out.Servers, Linked{v.ID, v.Name})
	}
	for i, c := range out.Copies {
		v, _, err := s.known(ctx, c.Server)
		if err != nil {
			return err
		}
		out.Copies[i].Server = v.Name
		if sources[i] != "" {
			out.Copies[i].Server = sources[i] + " through " + v.Name
		}
	}
	return httpx.JSON(w, out)
}

func (s *service) handleCopySettings(w http.ResponseWriter, r *http.Request) error {
	var in CopySettings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if err := settings.Set(r.Context(), s.DB, copyKey, in); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// room finds the library a title goes to. It needs a folder on this computer.
func (s *service) room(ctx context.Context, u auth.User, kind string, id int64) (int64, error) {
	if s.Library.Extensions(kind) == nil {
		return 0, httpx.BadRequest("The feature for that kind of title is switched off here.")
	}
	where, args := u.LibraryFilter("id")
	var lib int64
	err := s.DB.QueryRowContext(ctx, `SELECT id FROM libraries WHERE kind = ? AND ? IN (0, id) AND closed = 0 AND owner_id IS NULL
		AND id IN (SELECT library_id FROM library_paths WHERE node_id = 1) AND `+where+` ORDER BY id LIMIT 1`, append([]any{kind, id}, args...)...).Scan(&lib)
	if noRows(err) {
		return 0, httpx.BadRequest("There is no library for that kind of title with a folder on this server's own disks.")
	}
	return lib, err
}

func (s *service) handleCopy(w http.ResponseWriter, r *http.Request) error {
	u, err := copier(r)
	if err != nil {
		return err
	}
	var in CopyInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	to, linked, err := s.known(ctx, in.ServerID)
	if noRows(err) || err == nil && !linked {
		return httpx.NotFound("That server is not linked.")
	}
	if err != nil {
		return err
	}
	got, err := s.send(ctx, to, "peer/titles", ask{Item: in.ItemID, Route: in.Route})
	if err != nil {
		return err
	}
	if err := arrived(to, in.Route, got); err != nil {
		return err
	}
	path, err := json.Marshal(append([]string{}, in.Route...))
	if err != nil {
		return err
	}
	if len(got.Titles) != 1 || in.ItemID == 0 {
		return httpx.NotFound("That title is no longer there.")
	}
	t := got.Titles[0]
	lib, err := s.room(ctx, u, t.Kind, in.LibraryID)
	if err != nil {
		return err
	}
	var same, mine int
	if err := s.DB.QueryRowContext(ctx, `SELECT coalesce(sum(server_id = ? AND item_id = ? AND route = ?), 0), coalesce(sum(user_id = ?), 0) FROM network_copies
		WHERE status IN ('asked', 'queued', 'copying')`, to.ID, t.ID, string(path), u.ID).Scan(&same, &mine); err != nil {
		return err
	}
	if same > 0 {
		return httpx.Conflict("That is already on its way, or waiting for an admin.")
	}
	status := "queued"
	if !u.Admin() {
		if mine >= openAsks {
			return httpx.TooMany("You have asked for %d titles that are not here yet. Wait for those first.", mine)
		}
		conf, err := settings.Get(ctx, s.DB, copyKey, CopySettings{})
		if err != nil {
			return err
		}
		// Over their own limit, an admin decides.
		var known *httpx.Error
		if !conf.Auto {
			status = "asked"
		} else if err := s.Auth.Download(ctx, u, fmt.Sprintf("link:%s:%d", strings.Join(append([]string{to.ID}, in.Route...), "/"), t.ID), t.Size); errors.As(err, &known) {
			status = "asked"
		} else if err != nil {
			return err
		}
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO network_copies (server_id, item_id, title, library_id, user_id, status, size, created_at, route, source) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		to.ID, t.ID, cmp.Or(t.Full, t.Title), lib, u.ID, status, t.Size, db.Now(), string(path), got.Source); err != nil {
		return err
	}
	if status == "asked" {
		s.Hub.Publish(events.Event{Type: "network.asked", Audience: events.Admins, Data: events.Notice{
			Title: u.Name + " asks for a copy", Body: t.Full + " from " + cmp.Or(got.Source, to.Name), URL: "/servers/copies"}})
	}
	s.nudge()
	return httpx.NoContent(w)
}

func (s *service) nudge() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *service) handleStartCopy(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(r.Context(), `UPDATE network_copies SET files = CASE WHEN status = 'failed' THEN '[]' ELSE files END, status = 'queued', error = '', retry_at = 0
		WHERE id = ? AND status IN ('asked', 'failed', 'queued')`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.NotFound("That copy is not waiting.")
	}
	s.nudge()
	return httpx.NoContent(w)
}

func (s *service) handleDropCopy(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	u := auth.From(r.Context())
	var root, files string
	err = s.DB.QueryRowContext(r.Context(), `DELETE FROM network_copies WHERE id = ? AND (? OR user_id = ?) RETURNING root, files`, id, u.Admin(), u.ID).Scan(&root, &files)
	if noRows(err) {
		return httpx.NotFound("That copy was not found.")
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.copying == id {
		s.cancel() // it clears up after itself
		return httpx.NoContent(w)
	}
	var list []PeerFile
	if json.Unmarshal([]byte(files), &list) == nil {
		clearParts(root, id, list)
	}
	return httpx.NoContent(w)
}

// copyAll fetches copies one after another until ctx ends.
func (s *service) copyAll(ctx context.Context) {
	if _, err := s.DB.ExecContext(ctx, `UPDATE network_copies SET status = 'queued' WHERE status = 'copying'`); err != nil && ctx.Err() == nil {
		s.Log.Error("could not continue copies", "error", err)
	}
	for ctx.Err() == nil {
		var id, at int64
		var wait <-chan time.Time
		err := s.DB.QueryRowContext(ctx, `SELECT id, retry_at FROM network_copies WHERE status = 'queued' ORDER BY retry_at > ?1, CASE WHEN retry_at > ?1 THEN retry_at END, id LIMIT 1`, db.Now()).Scan(&id, &at)
		switch {
		case err == nil && at <= db.Now():
			s.copyOne(ctx, id)
			continue
		case err == nil:
			wait = time.After(time.Duration(at-db.Now()) * time.Millisecond)
		case !noRows(err) && ctx.Err() == nil:
			s.Log.Error("could not read the copies", "error", err)
			wait = time.After(time.Minute)
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-wait:
		}
	}
}

// copyOne fetches one title and records how it went.
func (s *service) copyOne(parent context.Context, id int64) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s.mu.Lock()
	s.copying, s.cancel = id, cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.copying, s.cancel = 0, nil
		s.mu.Unlock()
	}()
	// These must be saved when the copy was cut off too.
	save := context.WithoutCancel(parent)
	set := func(query string, args ...any) bool {
		res, err := s.DB.ExecContext(save, `UPDATE network_copies SET `+query+` WHERE id = ?`, append(args, id)...)
		if err != nil {
			s.Log.Error("could not save how a copy went", "error", err)
			return false
		}
		n, _ := res.RowsAffected()
		return n > 0
	}
	if !set(`status = 'copying', error = ''`) {
		// Without a pause, a full database disk would make this spin.
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
		return
	}
	root, list, lib, err := s.fetchAll(ctx, id, set)
	if parent.Err() != nil {
		set(`status = 'queued'`)
		return
	}
	var known *httpx.Error
	var kept bool
	switch {
	case err == nil:
		kept = set(`status = 'ready', done = size, error = ''`)
		if err := s.Library.QueueScan(save, lib, false); err != nil {
			s.Log.Error("could not scan after a copy", "error", err)
		}
		return
	case errors.As(err, &known) && known.Status == http.StatusTooManyRequests:
		kept = set(`status = 'queued', error = ?, retry_at = ?`, known.Message, db.Now()+time.Hour.Milliseconds())
	case errors.As(err, &known) && known.Status == http.StatusServiceUnavailable:
		kept = set(`status = 'queued', error = ?, retry_at = ?`, known.Message, db.Now()+(10*time.Minute).Milliseconds())
	default:
		text := "This could not be saved. The server log has the details."
		if known != nil {
			text = known.Message
		}
		s.Log.Warn("a copy from a linked server failed", "error", err)
		set(`status = 'failed', error = ?`, text)
	}
	if !kept { // failed, or cancelled by a person
		clearParts(root, id, list)
	}
}

func partName(f PeerFile, id int64, n int) string {
	return path.Join(path.Dir(f.Rel), fmt.Sprintf(".videoplus-copy-%d-%d", id, n))
}

// clearParts removes unfinished files. Only this package makes files with
// these names.
func clearParts(root string, id int64, list []PeerFile) {
	if root == "" {
		return
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return
	}
	defer dir.Close()
	for n, f := range list {
		_ = dir.Remove(filepath.FromSlash(partName(f, id, n)))
	}
}

// fetchAll brings every file of a copy in, and continues where it stopped.
func (s *service) fetchAll(ctx context.Context, id int64, set func(string, ...any) bool) (root string, list []PeerFile, lib int64, err error) {
	var from, raw, kind, via string
	var onward []string
	var item int64
	if err = s.DB.QueryRowContext(ctx, `SELECT c.server_id, c.item_id, c.library_id, c.root, c.files, l.kind, c.route FROM network_copies c JOIN libraries l ON l.id = c.library_id WHERE c.id = ?`, id).
		Scan(&from, &item, &lib, &root, &raw, &kind, &via); err != nil {
		return
	}
	if err = json.Unmarshal([]byte(via), &onward); err != nil {
		return
	}
	if err = json.Unmarshal([]byte(raw), &list); err != nil {
		return
	}
	to, linked, err := s.known(ctx, from)
	if err != nil {
		return
	}
	if !linked {
		err = httpx.BadRequest("That server is no longer linked.")
		return
	}
	if len(list) == 0 {
		if list, err = s.plan(ctx, to, onward, item, kind); err != nil {
			return
		}
		var size int64
		for _, f := range list {
			size += f.Size
		}
		if root, err = s.folder(ctx, lib, size); err != nil {
			return
		}
		var b []byte
		if b, err = json.Marshal(list); err != nil {
			return
		}
		set(`files = ?, root = ?, size = ?, done = 0`, string(b), root, size)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		err = errors.Join(httpx.BadRequest("The folder %s cannot be opened.", root), err)
		return
	}
	defer dir.Close()
	var done int64
	for n, f := range list {
		var saved time.Time
		err = s.fetch(ctx, to, onward, dir, f, partName(f, id, n), func(have int64) {
			if time.Since(saved) > time.Second {
				saved = time.Now()
				set(`done = ?`, done+have)
			}
		})
		if err != nil {
			return
		}
		done += f.Size
	}
	return
}

// plan asks for the files of a title and checks their names, because another
// server must never decide where else, or what else, is written here.
func (s *service) plan(ctx context.Context, to Server, onward []string, item int64, kind string) ([]PeerFile, error) {
	got, err := s.send(ctx, to, "peer/files", ask{Item: item, Route: onward})
	if err != nil {
		return nil, err
	}
	if err := arrived(to, onward, got); err != nil {
		return nil, err
	}
	allowed := s.Library.Extensions(kind)
	seen := map[string]bool{}
	var out []PeerFile
	for _, f := range got.Files {
		rel, ok := safeRel(f.Rel, runtime.GOOS == "windows")
		ext := strings.ToLower(path.Ext(rel))
		if !ok || f.Size < 0 || f.Sub == "" && !slices.Contains(allowed, ext) || f.Sub != "" && !slices.Contains([]string{".srt", ".vtt", ".ass", ".ssa"}, ext) {
			return nil, httpx.BadRequest("%s sent a file name that cannot be used here.", to.Name)
		}
		if f.Rel = rel; !seen[strings.ToLower(rel)] {
			seen[strings.ToLower(rel)] = true
			out = append(out, f)
		}
	}
	if len(out) == 0 || len(got.Files) > 20*maxFiles {
		return nil, httpx.BadRequest("There are no files to copy.")
	}
	return out, nil
}

// safeRel checks a path from another server. Names that Windows does not take
// are changed when this is Windows.
func safeRel(rel string, windows bool) (string, bool) {
	if windows {
		rel = strings.Map(func(r rune) rune {
			if strings.ContainsRune(`\:*?"<>|`, r) {
				return '_'
			}
			return r
		}, rel)
	}
	if len(rel) > 1000 || rel != path.Clean(rel) || !filepath.IsLocal(filepath.FromSlash(rel)) || strings.ContainsFunc(rel, func(r rune) bool { return r < ' ' }) {
		return "", false
	}
	for _, part := range strings.Split(rel, "/") {
		if strings.HasPrefix(part, ".") {
			return "", false
		}
	}
	return rel, true
}

// folder picks the library folder with the most room.
func (s *service) folder(ctx context.Context, lib, size int64) (string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT path FROM library_paths WHERE library_id = ? AND node_id = 1 ORDER BY path`, lib)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	best, most := "", int64(-1)
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return "", err
		}
		if free, ok := disk.Free(p); ok && free > most {
			best, most = p, free
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if best == "" {
		return "", httpx.BadRequest("The library has no folder on this server's own disks that can be opened.")
	}
	if most < size+spare {
		return "", httpx.BadRequest("There is not enough room: this needs %.1f GB and %.1f GB is free.", float64(size+spare)/auth.GB, float64(most)/auth.GB)
	}
	return best, nil
}

// fetch brings one file in under a hidden name and then gives it its own. A
// file that is already there is never replaced.
func (s *service) fetch(ctx context.Context, to Server, onward []string, dir *os.Root, f PeerFile, part string, report func(int64)) error {
	rel, part := filepath.FromSlash(f.Rel), filepath.FromSlash(part)
	if there, err := dir.Lstat(rel); err == nil {
		if f.Sub != "" || there.Mode().IsRegular() && there.Size() == f.Size {
			return nil
		}
		return httpx.Conflict("A different file named %s is already in the library.", path.Base(f.Rel))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := dir.MkdirAll(filepath.Dir(rel), 0o777); err != nil {
		return err
	}
	out, err := dir.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o666)
	if err != nil {
		return err
	}
	err = s.fill(ctx, to, onward, out, f, report)
	if e := out.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	// A hard link fails when the name is taken, which a rename would not.
	if err := dir.Link(part, rel); err == nil {
		return dir.Remove(part)
	}
	if _, err := dir.Lstat(rel); err == nil {
		return httpx.Conflict("A different file named %s is already in the library.", path.Base(f.Rel))
	}
	return dir.Rename(part, rel) // a disk without hard links
}

func (s *service) fill(ctx context.Context, to Server, onward []string, out *os.File, f PeerFile, report func(int64)) error {
	at, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if at > f.Size || f.Sub != "" {
		if at, err = 0, out.Truncate(0); err != nil {
			return err
		}
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	if at == f.Size && f.Sub == "" {
		return nil
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	in, err := s.envelope(ctx, to, "peer/file", ask{File: &f, Offset: at, Route: onward})
	if err != nil {
		return err
	}
	res, err := s.open(ctx, s.files, to, "peer/file", in)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	want := f.Size - at
	if f.Sub != "" {
		want = res.ContentLength
	}
	if res.ContentLength != want || want < 0 || f.Sub != "" && want > maxSub {
		return httpx.BadRequest("%s sent something else than that file.", to.Name)
	}
	quiet := time.AfterFunc(time.Minute, cancel)
	defer quiet.Stop()
	buf := make([]byte, chunk)
	for left := want; left > 0; {
		n, err := res.Body.Read(buf[:min(int64(len(buf)), left)])
		if n > 0 {
			quiet.Reset(time.Minute)
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			left -= int64(n)
			at += int64(n)
			report(at)
		}
		if err != nil && left > 0 {
			if parent.Err() != nil {
				return parent.Err()
			}
			return httpx.Unavailable("The connection to %s broke. It continues where it stopped.", to.Name)
		}
	}
	return nil
}
