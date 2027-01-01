package library

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
)

const (
	mostAtOnce = 20000 // titles one change can take
	mostNames  = 2000  // files one rename can show
)

type ManyWatched struct {
	IDs       []int64 `json:"ids"`
	Completed bool    `json:"completed"`
}

// ManyEdits changes only what it names. Lists are added to or taken from what
// each item has.
type ManyEdits struct {
	IDs    []int64   `json:"ids"`
	Add    TagChange `json:"add"`
	Remove TagChange `json:"remove"`
	Rating *string   `json:"rating"` // content rating
	Year   *int      `json:"year"`
}

type TagChange struct {
	Genres      []string `json:"genres"`
	Tags        []string `json:"tags"`
	Studios     []string `json:"studios"`
	Collections []string `json:"collections"`
}

// Changed says how many items were changed.
type Changed struct {
	Count int `json:"count"`
}

type RefreshInput struct {
	IDs []int64 `json:"ids"`
	// Again forgets which title each one was matched with and looks for it anew.
	Again bool `json:"again"`
}

// TakeAway sets the files of items aside. Without Apply it only lists them.
type TakeAway struct {
	IDs   []int64 `json:"ids"`
	Apply bool    `json:"apply"`
}

type Removal struct {
	Files []Removed `json:"files"`
	Size  int64     `json:"size"`
	Done  bool      `json:"done"`
}

// NamePattern holds naming patterns to use in place of those in Settings. Empty
// ones keep what is set there.
type NamePattern struct {
	Folder string `json:"folder"`
	Season string `json:"season"`
	File   string `json:"file"`
}

type NamesInput struct {
	IDs     []int64     `json:"ids"`
	Pattern NamePattern `json:"pattern"`
}

// Names are suggested names, ready for /api/files/rename.
type Names struct {
	Files []RenamePlan `json:"files"`
	Same  int          `json:"same"` // files that already have their name
	More  bool         `json:"more"` // there are more files than fit in one go
}

// OnRefresh lets the module that fetches details for a kind of library do it
// again for some items. forget also drops what they were matched with. Register
// it before the server starts.
func (s *Service) OnRefresh(kind string, fn func(ctx context.Context, ids []int64, forget bool) error) {
	s.again[kind] = fn
}

// mine keeps the items the person may see, in the order given.
func (s *Service) mine(ctx context.Context, u auth.User, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, httpx.BadRequest("Choose at least one title.")
	}
	if len(ids) > mostAtOnce {
		return nil, httpx.BadRequest("Choose at most %d titles at once.", mostAtOnce)
	}
	where, args := s.visible(u)
	var out []int64
	for part := range slices.Chunk(ids, 500) {
		ok, err := queryIDs(ctx, s.db, `SELECT i.id FROM items i JOIN libraries l ON l.id = i.library_id WHERE i.id IN (`+marks(len(part))+`) AND `+where, append(list(part), args...)...)
		if err != nil {
			return nil, err
		}
		for _, id := range part {
			if slices.Contains(ok, id) {
				out = append(out, id)
			}
		}
	}
	if len(out) == 0 {
		return nil, httpx.NotFound("Those titles were not found.")
	}
	return out, nil
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func list(ids []int64) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

func (s *Service) handleManyWatched(w http.ResponseWriter, r *http.Request) error {
	var in ManyWatched
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	ids, err := s.mine(ctx, u, in.IDs)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.setWatched(ctx, u, id, in.Completed); err != nil {
			return err
		}
	}
	return httpx.NoContent(w)
}

// merged adds and removes values, and says whether that changed anything.
func merged(have, add, remove []string) ([]string, bool) {
	in := func(l []string, v string) bool {
		return slices.ContainsFunc(l, func(o string) bool { return strings.EqualFold(o, v) })
	}
	out := clean(append(slices.Clone(have), add...))
	out = slices.DeleteFunc(out, func(v string) bool { return in(remove, v) })
	return out, !slices.Equal(slices.Sorted(slices.Values(out)), slices.Sorted(slices.Values(have)))
}

func (s *Service) handleManyEdits(w http.ResponseWriter, r *http.Request) error {
	var in ManyEdits
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.Year != nil && (*in.Year < 0 || *in.Year > 3000) {
		return httpx.BadRequest("That year does not look right.")
	}
	ctx := r.Context()
	ids, err := s.mine(ctx, auth.From(ctx), in.IDs)
	if err != nil {
		return err
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, id := range ids {
			if err := edit(ctx, tx, id, in); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.changed(ctx, ids, "metadata.updated"); err != nil {
		return err
	}
	return httpx.JSON(w, Changed{len(ids)})
}

func edit(ctx context.Context, tx *sql.Tx, id int64, in ManyEdits) error {
	var lock int
	if err := tx.QueryRowContext(ctx, `SELECT edited FROM items WHERE id = ?`, id).Scan(&lock); err != nil {
		return err
	}
	// Open the locks, write, then lock: see the triggers in the migration.
	if _, err := tx.ExecContext(ctx, `UPDATE items SET edited = 0 WHERE id = ?`, id); err != nil {
		return err
	}
	for _, f := range []struct {
		kind        string
		add, remove []string
		bit         int
	}{{"genre", in.Add.Genres, in.Remove.Genres, lockGenres}, {"tag", in.Add.Tags, in.Remove.Tags, 0}, {"studio", in.Add.Studios, in.Remove.Studios, lockStudios}} {
		have, err := strs(ctx, tx, tagsQuery, id, f.kind)
		if err != nil {
			return err
		}
		if now, differs := merged(have, f.add, clean(f.remove)); differs {
			lock |= f.bit
			if err := setTags(ctx, tx, id, f.kind, now); err != nil {
				return err
			}
		}
	}
	have, err := strs(ctx, tx, collectionsQuery, id)
	if err != nil {
		return err
	}
	if now, differs := merged(have, in.Add.Collections, clean(in.Remove.Collections)); differs {
		if err := setCollections(ctx, tx, id, now); err != nil {
			return err
		}
	}
	if in.Rating != nil {
		lock |= lockRating
		if _, err := tx.ExecContext(ctx, `UPDATE items SET rating = ? WHERE id = ?`, strings.TrimSpace(*in.Rating), id); err != nil {
			return err
		}
	}
	if in.Year != nil {
		lock |= lockYear
		if _, err := tx.ExecContext(ctx, `UPDATE items SET year = ? WHERE id = ?`, *in.Year, id); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE items SET edited = ? WHERE id = ?`, lock, id)
	return err
}

// changed tells open pages about the libraries of these items.
func (s *Service) changed(ctx context.Context, ids []int64, event string) error {
	told := map[int64]bool{}
	for part := range slices.Chunk(ids, 500) {
		libs, err := queryIDs(ctx, s.db, `SELECT DISTINCT library_id FROM items WHERE id IN (`+marks(len(part))+`)`, list(part)...)
		if err != nil {
			return err
		}
		for _, lib := range libs {
			if !told[lib] {
				told[lib] = true
				s.hub.Publish(events.Event{Type: event, Audience: events.Everyone, Data: map[string]int64{"libraryId": lib}})
			}
		}
	}
	return nil
}

func (s *Service) handleRefresh(w http.ResponseWriter, r *http.Request) error {
	var in RefreshInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	ids, err := s.mine(ctx, auth.From(ctx), in.IDs)
	if err != nil {
		return err
	}
	byKind := map[string][]int64{}
	for _, id := range ids {
		var kind string
		if err := s.db.QueryRowContext(ctx, `SELECT l.kind FROM items i JOIN libraries l ON l.id = i.library_id WHERE i.id = ?`, id).Scan(&kind); err != nil {
			return err
		}
		byKind[kind] = append(byKind[kind], id)
	}
	n := 0
	for kind, ids := range byKind {
		if fn := s.again[kind]; fn != nil {
			if err := fn(ctx, ids, in.Again); err != nil {
				return err
			}
			n += len(ids)
		}
	}
	if n == 0 {
		return httpx.BadRequest("Details for this kind of library are not looked up online.")
	}
	return httpx.JSON(w, Changed{n})
}

// filesOf lists the present files of items and everything below them.
func (s *Service) filesOf(ctx context.Context, ids []int64) ([]Copy, error) {
	var out []Copy
	seen := map[int64]bool{}
	for part := range slices.Chunk(ids, 500) {
		rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE t(id) AS (SELECT id FROM items WHERE id IN (`+marks(len(part))+`) UNION SELECT i.id FROM items i JOIN t ON i.parent_id = t.id)
			SELECT f.id, i.id, i.title, f.node_id, f.root, f.rel, f.size, coalesce(p.title || ' · ', '') FROM t JOIN items i ON i.id = t.id
			JOIN item_files x ON x.item_id = i.id JOIN files f ON f.id = x.file_id LEFT JOIN items s ON s.id = i.parent_id LEFT JOIN items p ON p.id = coalesce(s.parent_id, s.id)
			WHERE f.missing_at IS NULL ORDER BY f.rel`, list(part)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var c Copy
			var parent string
			if err := rows.Scan(&c.FileID, &c.ItemID, &c.Title, &c.at.Node, &c.at.Root, &c.at.Rel, &c.Size, &parent); err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[c.FileID] {
				seen[c.FileID] = true
				c.Title, c.Path = parent+c.Title, c.at.Rel
				out = append(out, c)
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// handleTakeAway sets files aside. They stay on the disk under a hidden name
// until someone deletes them for good on the Duplicates page.
func (s *Service) handleTakeAway(w http.ResponseWriter, r *http.Request) error {
	var in TakeAway
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	ids, err := s.mine(ctx, auth.From(ctx), in.IDs)
	if err != nil {
		return err
	}
	files, err := s.filesOf(ctx, ids)
	if err != nil {
		return err
	}
	out := Removal{Files: []Removed{}}
	for _, c := range files {
		out.Files, out.Size = append(out.Files, Removed{FileID: c.FileID, Title: c.Title, Path: c.Path, Size: c.Size}), out.Size+c.Size
	}
	if !in.Apply || len(files) == 0 {
		return httpx.JSON(w, out)
	}
	if !s.scanning.TryLock() {
		return httpx.Conflict("A library is being scanned. Try again when it has finished.")
	}
	defer s.scanning.Unlock()
	libs := map[int64]bool{}
	for _, c := range files {
		if err := s.setAside(ctx, c); err != nil {
			return err
		}
		var lib int64
		if err := s.db.QueryRowContext(ctx, `SELECT library_id FROM files WHERE id = ?`, c.FileID).Scan(&lib); err != nil {
			return err
		}
		libs[lib] = true
	}
	for lib := range libs {
		if err := s.refreshAvailable(ctx, lib); err != nil {
			return err
		}
		s.hub.Publish(events.Event{Type: "library.scanned", Audience: events.Everyone, Data: map[string]int64{"libraryId": lib}})
	}
	out.Done = true
	return httpx.JSON(w, out)
}

func (s *Service) handlePattern(w http.ResponseWriter, r *http.Request) error {
	if s.Pattern == nil {
		return httpx.Unavailable("This build has no naming patterns.")
	}
	p, err := s.Pattern(r.Context(), r.URL.Query().Get("kind"))
	if err != nil {
		return err
	}
	return httpx.JSON(w, p)
}

func (s *Service) handleNames(w http.ResponseWriter, r *http.Request) error {
	var in NamesInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if s.Namer == nil {
		return httpx.Unavailable("This build has no naming patterns.")
	}
	ctx, u := r.Context(), auth.From(r.Context())
	ids, err := s.mine(ctx, u, in.IDs)
	if err != nil {
		return err
	}
	files, err := s.filesOf(ctx, ids)
	if err != nil {
		return err
	}
	out := Names{Files: []RenamePlan{}, More: len(files) > mostNames}
	var want []int64
	for _, f := range files[:min(len(files), mostNames)] {
		want = append(want, f.FileID)
	}
	rows, err := s.Namer(ctx, want, in.Pattern)
	if err != nil {
		return err
	}
	out.Same = len(want) - len(rows)
	if out.Files, _, _, err = s.plan(ctx, u, rows); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// along finds what else has to move when a whole folder gets a new name, such
// as its posters and details, and adds it to the first file of that folder.
func (s *Service) along(ctx context.Context, plans []RenamePlan) error {
	type folder struct{ root, dir string }
	to := map[folder]string{} // "" when its files go to different places
	first := map[folder]int{}
	count := map[folder]int{}
	taken := map[string]bool{}
	var order []folder
	for i, p := range plans {
		if p.Problem != "" {
			return nil
		}
		for _, m := range append([]Move{p.Move}, p.Sidecars...) {
			taken[filepath.Join(p.root, m.From)] = true
		}
		target := strings.Split(path.Dir(p.To), "/")
		for dir := path.Dir(p.From); dir != "."; dir = path.Dir(dir) {
			f := folder{p.root, dir}
			at := path.Join(target[:min(len(target), strings.Count(dir, "/")+1)]...)
			if _, ok := to[f]; !ok {
				to[f], first[f] = at, i
				order = append(order, f)
			} else if to[f] != at {
				to[f] = ""
			}
			count[f]++
		}
	}
	for _, f := range order {
		at := to[f]
		if at == "" || at == "." || at == f.dir {
			continue
		}
		var all int
		if err := s.db.QueryRowContext(ctx, `SELECT count(DISTINCT rel) FROM files WHERE node_id = ? AND root = ? AND substr(rel, 1, length(?3)) = ?3 AND missing_at IS NULL`, nodes.LocalID, f.root, f.dir+"/").Scan(&all); err != nil {
			return err
		}
		if all != count[f] {
			continue // something stays behind, and so does what belongs to it
		}
		entries, err := os.ReadDir(filepath.Join(f.root, filepath.FromSlash(f.dir)))
		if err != nil {
			continue
		}
		for _, e := range entries {
			from := path.Join(f.dir, e.Name())
			if strings.HasPrefix(e.Name(), ".") || taken[filepath.Join(f.root, from)] || e.IsDir() && count[folder{f.root, from}] > 0 {
				continue
			}
			dst := path.Join(at, e.Name())
			if _, err := os.Lstat(filepath.Join(f.root, filepath.FromSlash(dst))); err == nil {
				continue // never over something else
			}
			p := &plans[first[f]]
			p.Sidecars = append(p.Sidecars, Move{from, dst})
		}
	}
	return nil
}

// tidy removes folders that a rename left empty. One with anything in it stays.
func tidy(plans []RenamePlan) {
	for _, p := range plans {
		for dir := path.Dir(p.From); p.Done && dir != "."; dir = path.Dir(dir) {
			if os.Remove(filepath.Join(p.root, filepath.FromSlash(dir))) != nil {
				break
			}
		}
	}
}
