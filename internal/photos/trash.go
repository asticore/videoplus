package photos

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/bits"
	"net/http"
	"path"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
)

// The bin gives files a hidden name in their own folder, so nothing is copied
// and putting them back is instant. Only emptying the bin deletes files.

// mover is a computer that lets its files be set aside.
type mover interface {
	Rename(ctx context.Context, root, from, to string) error
	Remove(ctx context.Context, root, rel string) error
}

func (s *service) mover(id int64) (mover, error) {
	n, err := s.nodes.Get(id)
	if err != nil {
		return nil, problem(err)
	}
	m, ok := n.(mover)
	if !ok {
		return nil, httpx.Conflict("The files on that computer can only be looked at.")
	}
	return m, nil
}

type binned struct {
	id, library int64
	loc         nodes.Location
	hidden      string
}

func (s *service) handleTrash(w http.ResponseWriter, r *http.Request) error {
	var in IDs
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	list, err := s.changeable(r.Context(), auth.From(r.Context()), in.IDs)
	if err != nil {
		return err
	}
	defer s.changed()
	for _, p := range list {
		if err := s.setAside(r.Context(), p.ID); err != nil {
			return err
		}
	}
	return httpx.NoContent(w)
}

func (s *service) filesOf(ctx context.Context, item int64, binnedOnly bool) ([]binned, error) {
	q := `SELECT f.id, f.library_id, f.node_id, f.root, f.rel, '' FROM item_files x JOIN files f ON f.id = x.file_id WHERE x.item_id = ? AND f.missing_at IS NULL`
	if binnedOnly {
		q = `SELECT f.id, f.library_id, f.node_id, f.root, f.rel, t.hidden FROM photos_trash t JOIN files f ON f.id = t.file_id WHERE t.item_id = ?`
	}
	rows, err := s.db.QueryContext(ctx, q, item)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []binned
	for rows.Next() {
		var b binned
		if err := rows.Scan(&b.id, &b.library, &b.loc.Node, &b.loc.Root, &b.loc.Rel, &b.hidden); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func moveProblem(err error, name string) error {
	if offline(err) {
		return problem(err)
	}
	return httpx.Conflict("Could not move %s: %v. Nothing was deleted.", path.Base(name), err)
}

func (s *service) setAside(ctx context.Context, item int64) error {
	files, err := s.filesOf(ctx, item, false)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return httpx.NotFound("The file of this photo is not there right now.")
	}
	var moved []func() error
	undo := func(err error) error {
		for _, fn := range moved {
			err = errors.Join(err, fn())
		}
		return err
	}
	ctx = context.WithoutCancel(ctx) // closing the page must not stop this halfway
	for i := range files {
		f := &files[i]
		m, err := s.mover(f.loc.Node)
		if err != nil {
			return undo(err)
		}
		f.hidden = path.Join(path.Dir(f.loc.Rel), fmt.Sprintf(".videoplus-bin-%d-%s", f.id, path.Base(f.loc.Rel)))
		if err := m.Rename(ctx, f.loc.Root, f.loc.Rel, f.hidden); err != nil {
			return undo(moveProblem(err, f.loc.Rel))
		}
		moved = append(moved, func() error { return m.Rename(ctx, f.loc.Root, f.hidden, f.loc.Rel) })
	}
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, f := range files {
			for _, q := range []struct {
				sql  string
				args []any
			}{
				{`INSERT OR REPLACE INTO photos_trash (file_id, item_id, hidden) VALUES (?, ?, ?)`, []any{f.id, item, f.hidden}},
				{`UPDATE files SET missing_at = ? WHERE id = ?`, []any{db.Now(), f.id}},
				{`UPDATE photos_uploads SET deleted = 1 WHERE library_id = ? AND rel = ?`, []any{f.library, f.loc.Rel}},
			} {
				if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE items SET available = 0 WHERE id = ?`, item); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE photos_items SET trashed_at = ? WHERE item_id = ?`, db.Now(), item)
		return err
	}); err != nil {
		return undo(err)
	}
	return nil
}

func (s *service) handleRestore(w http.ResponseWriter, r *http.Request) error {
	var in IDs
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	list, err := s.changeable(r.Context(), auth.From(r.Context()), in.IDs)
	if err != nil {
		return err
	}
	defer s.changed()
	ctx := context.WithoutCancel(r.Context())
	for _, p := range list {
		files, err := s.filesOf(ctx, p.ID, true)
		if err != nil {
			return err
		}
		for _, f := range files {
			m, err := s.mover(f.loc.Node)
			if err != nil {
				return err
			}
			if err := m.Rename(ctx, f.loc.Root, f.hidden, f.loc.Rel); err != nil {
				return moveProblem(err, f.loc.Rel)
			}
			// One file at a time, so what is recorded always matches the disk.
			if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
				for _, q := range []string{`DELETE FROM photos_trash WHERE file_id = ?1`, `UPDATE files SET missing_at = NULL WHERE id = ?1`,
					`UPDATE photos_uploads SET deleted = 0 WHERE library_id = (SELECT library_id FROM files WHERE id = ?1) AND rel = (SELECT rel FROM files WHERE id = ?1)`,
					`UPDATE items SET available = 1 WHERE id IN (SELECT item_id FROM item_files WHERE file_id = ?1)`,
					`UPDATE photos_items SET trashed_at = NULL WHERE item_id IN (SELECT item_id FROM item_files WHERE file_id = ?1)`} {
					if _, err := tx.ExecContext(ctx, q, f.id); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
	return httpx.NoContent(w)
}

// handleEmpty deletes the chosen photos in the bin for good.
func (s *service) handleEmpty(w http.ResponseWriter, r *http.Request) error {
	var in IDs
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	list, err := s.changeable(r.Context(), auth.From(r.Context()), in.IDs)
	if err != nil {
		return err
	}
	defer s.changed()
	ctx := context.WithoutCancel(r.Context())
	for _, p := range list {
		files, err := s.filesOf(ctx, p.ID, true)
		if err != nil {
			return err
		}
		if len(files) == 0 {
			return httpx.BadRequest("Only photos in the bin can be deleted.")
		}
		for _, f := range files {
			m, err := s.mover(f.loc.Node)
			if err != nil {
				return err
			}
			if err := m.Remove(ctx, f.loc.Root, f.hidden); err != nil {
				return moveProblem(err, f.loc.Rel)
			}
			if _, err := s.db.ExecContext(ctx, `DELETE FROM files WHERE id = ?`, f.id); err != nil {
				return err
			}
		}
		if err := s.forget(p.ID); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM items WHERE id = ?`, p.ID); err != nil {
			return err
		}
	}
	return httpx.NoContent(w)
}

// Similar is a group of photos that look alike.
type Similar struct {
	Exact bool   `json:"exact"` // the files are the same
	Items []Copy `json:"items"` // the best one first
}

type Copy struct {
	Photo
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Library string `json:"library"`
}

type looks struct {
	id, taken int64
	hash      uint64
	hashed    bool
	sha       string
	pixels    int
	size      int64
	favorite  bool
}

func (s *service) handleSimilar(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	reviewed := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT photos FROM photos_reviewed WHERE user_id = ?`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return err
		}
		reviewed[k] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Only photos that this person may delete.
	rows, err = s.db.QueryContext(ctx, `SELECT p.item_id, p.taken_at, p.dhash, p.sha256, p.width * p.height, f.size, p.item_id IN (SELECT item_id FROM photos_favorites)`+from+
		`WHERE l.kind = ? AND i.available = 1 AND p.trashed_at IS NULL AND (p.dhash IS NOT NULL OR p.sha256 <> '') AND (l.owner_id = ? OR l.owner_id IS NULL AND ?) ORDER BY p.taken_at DESC, p.item_id`, kindID, u.ID, u.Admin())
	if err != nil {
		return err
	}
	defer rows.Close()
	var all []looks
	for rows.Next() {
		var l looks
		var hash *int64
		if err := rows.Scan(&l.id, &l.taken, &hash, &l.sha, &l.pixels, &l.size, &l.favorite); err != nil {
			return err
		}
		if hash != nil {
			l.hash, l.hashed = uint64(*hash), true
		}
		all = append(all, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	defer debug.FreeOSMemory() // comparing a large library takes a lot of room for a moment
	out := []Similar{}
	for _, g := range groups(all) {
		if reviewed[groupKey(g)] {
			continue
		}
		slices.SortStableFunc(g, func(a, b looks) int {
			if a.favorite != b.favorite {
				if a.favorite {
					return -1
				}
				return 1
			}
			if a.pixels != b.pixels {
				return b.pixels - a.pixels
			}
			return int(b.size - a.size)
		})
		sim := Similar{Exact: true}
		for _, l := range g {
			sim.Exact = sim.Exact && l.sha != "" && l.sha == g[0].sha
			list, err := s.query(ctx, u, `WHERE p.item_id = ?`, l.id)
			if err != nil {
				return err
			}
			if len(list) == 0 {
				continue
			}
			c := Copy{Photo: list[0].Photo, Name: path.Base(list[0].file.Rel), Size: l.size}
			if err := s.db.QueryRowContext(ctx, `SELECT name FROM libraries WHERE id = ?`, list[0].library).Scan(&c.Library); err != nil {
				return err
			}
			sim.Items = append(sim.Items, c)
		}
		if len(sim.Items) > 1 {
			out = append(out, sim)
		}
		if len(out) == 200 {
			break // plenty for one sitting
		}
	}
	return httpx.JSON(w, out)
}

func groupKey(g []looks) string {
	ids := make([]int64, len(g))
	for i, l := range g {
		ids[i] = l.id
	}
	slices.Sort(ids)
	return strings.Trim(strings.ReplaceAll(fmt.Sprint(ids), " ", ","), "[]")
}

// groups puts photos together that are the same file, look nearly identical, or
// look alike and were taken within a minute.
func groups(all []looks) [][]looks {
	parent := make([]int, len(all))
	for i := range parent {
		parent[i] = i
	}
	var root func(int) int
	root = func(i int) int {
		if parent[i] != i {
			parent[i] = root(parent[i])
		}
		return parent[i]
	}
	join := func(a, b int) { parent[max(root(a), root(b))] = min(root(a), root(b)) }
	same := map[string]int{}
	for i, l := range all {
		if l.sha == "" {
			continue
		}
		if j, ok := same[l.sha]; ok {
			join(i, j)
		} else {
			same[l.sha] = i
		}
	}
	const near, burst, minute, mostAtOnce = 3, 7, 60_000, 1000
	// The same hash is the same picture, so only the first photo with each one
	// is compared further. Many black pictures would otherwise take for ever.
	first := map[uint64]int{}
	var one, hashed []int
	for i, l := range all {
		if !l.hashed {
			continue
		}
		hashed = append(hashed, i)
		if j, ok := first[l.hash]; ok {
			join(i, j)
		} else {
			first[l.hash] = i
			one = append(one, i)
		}
	}
	// Two hashes that differ in at most 3 of 64 bits share at least one of
	// their four 16-bit parts, so only photos that share one are compared.
	for band := range 4 {
		buckets := map[uint16][]int{}
		for _, i := range one {
			b := uint16(all[i].hash >> (16 * band))
			for _, j := range buckets[b] {
				if bits.OnesCount64(all[i].hash^all[j].hash) <= near {
					join(i, j)
				}
			}
			buckets[b] = append(buckets[b], i)
		}
	}
	// Photos taken within a minute of each other may differ more.
	slices.SortStableFunc(hashed, func(a, b int) int { return cmp.Compare(all[a].taken, all[b].taken) })
	for at, i := range hashed {
		for k := at - 1; k >= 0 && at-k <= mostAtOnce && all[i].taken-all[hashed[k]].taken < minute; k-- {
			if bits.OnesCount64(all[i].hash^all[hashed[k]].hash) <= burst {
				join(i, hashed[k])
			}
		}
	}
	byRoot := map[int][]looks{}
	var order []int
	for i, l := range all {
		k := root(i)
		if byRoot[k] == nil {
			order = append(order, k)
		}
		byRoot[k] = append(byRoot[k], l)
	}
	var out [][]looks
	for _, k := range order {
		if len(byRoot[k]) > 1 {
			out = append(out, byRoot[k])
		}
	}
	return out
}

// handleReviewed remembers that a group was looked at and stays as it is.
func (s *service) handleReviewed(w http.ResponseWriter, r *http.Request) error {
	var in IDs
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u := auth.From(r.Context())
	list, err := s.changeable(r.Context(), u, in.IDs)
	if err != nil {
		return err
	}
	g := make([]looks, len(list))
	for i, p := range list {
		g[i].id = p.ID
	}
	if _, err := s.db.ExecContext(r.Context(), `INSERT OR IGNORE INTO photos_reviewed (user_id, photos) VALUES (?, ?)`, u.ID, groupKey(g)); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
