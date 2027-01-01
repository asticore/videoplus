package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
)

// Copy is one file of a group of duplicates.
type Copy struct {
	FileID    int64  `json:"fileId"`
	ItemID    int64  `json:"itemId"`
	Title     string `json:"title"`
	Library   string `json:"library"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Height    int    `json:"height"`
	Codec     string `json:"codec"`
	mediaKind string
	at        nodes.Location
}

// Duplicates is a set of files that look like the same thing. Reason is
// identical, versions (one title, several files) or titles (listed twice).
type Duplicates struct {
	Reason string `json:"reason"`
	Title  string `json:"title"`
	Copies []Copy `json:"copies"`
}

type RemoveInput struct {
	Keep   int64   `json:"keep"`
	Remove []int64 `json:"remove"`
}

type MergeInput struct {
	Into int64   `json:"into"` // item that stays
	From []int64 `json:"from"` // items whose files move to it
}

// Removed is a file set aside, which can still be put back.
type Removed struct {
	FileID int64  `json:"fileId"`
	Title  string `json:"title"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	At     int64  `json:"at"`
}

type mover interface {
	Rename(ctx context.Context, root, from, to string) error
	Remove(ctx context.Context, root, rel string) error
}

const (
	smallest  = 1 << 20 // smaller files are samples and extras
	sample    = 256 << 10
	maxHashed = 4000
)

// copies lists every present file the user may see, with its items. Photos have
// their own page for similar pictures.
func (s *Service) copies(ctx context.Context, u auth.User) ([]Copy, error) {
	where, args := s.visible(u)
	rows, err := s.db.QueryContext(ctx, `SELECT f.id, i.id, i.title, l.name, l.kind, f.node_id, f.root, f.rel, f.size,
			coalesce(json_extract(f.probe, '$.video.height'), 0), coalesce(json_extract(f.probe, '$.video.codec'), ''), coalesce(p.title || ' · ', '')
		FROM items i JOIN libraries l ON l.id = i.library_id JOIN item_files x ON x.item_id = i.id JOIN files f ON f.id = x.file_id
		LEFT JOIN items s ON s.id = i.parent_id LEFT JOIN items p ON p.id = coalesce(s.parent_id, s.id)
		WHERE f.missing_at IS NULL AND l.kind <> 'photos' AND `+where+` ORDER BY i.sort_title, i.id, f.size DESC, f.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Copy
	for rows.Next() {
		var c Copy
		var parent string
		if err := rows.Scan(&c.FileID, &c.ItemID, &c.Title, &c.Library, &c.mediaKind, &c.at.Node, &c.at.Root, &c.at.Rel, &c.Size, &c.Height, &c.Codec, &parent); err != nil {
			return nil, err
		}
		c.Title, c.Path = parent+c.Title, c.at.Rel
		out = append(out, c)
	}
	return out, rows.Err()
}

// sameTitles lists sets of items that are the same film or clip listed twice.
func (s *Service) sameTitles(ctx context.Context) ([][]int64, error) {
	rows, err := s.db.QueryContext(ctx, `WITH t AS (SELECT i.id, l.kind, i.sort_title, i.year FROM items i JOIN libraries l ON l.id = i.library_id
			WHERE i.parent_id IS NULL AND i.playable = 1 AND i.available = 1 AND l.kind <> 'photos')
		SELECT group_concat(t.id) FROM t JOIN item_external_ids e ON e.item_id = t.id GROUP BY t.kind, e.source, e.value HAVING count(*) > 1
		UNION SELECT group_concat(id) FROM t WHERE year > 0 GROUP BY kind, sort_title, year HAVING count(*) > 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]int64
	for rows.Next() {
		var list string
		if err := rows.Scan(&list); err != nil {
			return nil, err
		}
		var ids []int64
		for _, v := range strings.Split(list, ",") {
			var id int64
			fmt.Sscan(v, &id)
			ids = append(ids, id)
		}
		slices.Sort(ids)
		if !slices.ContainsFunc(out, func(o []int64) bool { return slices.Equal(o, ids) }) {
			out = append(out, ids)
		}
	}
	return out, rows.Err()
}

// fingerprint reads the start and end of a file.
func (s *Service) fingerprint(ctx context.Context, l nodes.Location) (string, error) {
	node, err := s.nodes.Get(l.Node)
	if err != nil {
		return "", err
	}
	f, e, err := node.Open(ctx, l.Root, l.Rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyN(h, f, sample); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if e.Size > 2*sample {
		if _, err := f.Seek(-sample, io.SeekEnd); err != nil {
			return "", err
		}
		if _, err := io.CopyN(h, f, sample); err != nil {
			return "", err
		}
	}
	return string(h.Sum(nil)), nil
}

// duplicates finds the groups. Reading files to find identical ones takes
// longer, so it happens only when asked.
func (s *Service) duplicates(ctx context.Context, u auth.User, identical bool) ([]Duplicates, error) {
	all, err := s.copies(ctx, u)
	if err != nil {
		return nil, err
	}
	out := []Duplicates{}
	add := func(reason string, copies []Copy) {
		files := map[int64]bool{}
		for _, c := range copies {
			files[c.FileID] = true
		}
		if len(files) > 1 {
			out = append(out, Duplicates{reason, copies[0].Title, copies})
		}
	}
	byItem := map[int64][]Copy{}
	var order []int64
	for _, c := range all {
		if byItem[c.ItemID] == nil {
			order = append(order, c.ItemID)
		}
		byItem[c.ItemID] = append(byItem[c.ItemID], c)
	}
	for _, id := range order {
		add("versions", byItem[id])
	}
	sets, err := s.sameTitles(ctx)
	if err != nil {
		return nil, err
	}
	for _, ids := range sets {
		var copies []Copy
		items := 0
		for _, id := range ids {
			if len(byItem[id]) > 0 { // not hidden from this user
				items++
				copies = append(copies, byItem[id]...)
			}
		}
		if items > 1 {
			add("titles", copies)
		}
	}
	if !identical {
		return out, nil
	}
	bySize := map[int64][]Copy{}
	seen := map[int64]bool{}
	for _, c := range all {
		if c.Size >= smallest && !seen[c.FileID] {
			seen[c.FileID] = true
			bySize[c.Size] = append(bySize[c.Size], c)
		}
	}
	read := 0
	for _, same := range bySize {
		if len(same) < 2 {
			continue
		}
		byPrint := map[string][]Copy{}
		for _, c := range same {
			if read >= maxHashed {
				break
			}
			read++
			p, err := s.fingerprint(ctx, c.at)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil { // offline or unreadable files are left out
				byPrint[p] = append(byPrint[p], c)
			}
		}
		for _, copies := range byPrint {
			// The same file listed in two libraries is one file, not two.
			if len(copies) > 1 && slices.ContainsFunc(copies, func(c Copy) bool { return c.at != copies[0].at }) {
				add("identical", copies)
			}
		}
	}
	return out, nil
}

func (s *Service) handleDuplicates(w http.ResponseWriter, r *http.Request) error {
	out, err := s.duplicates(r.Context(), auth.From(r.Context()), r.URL.Query().Get("identical") == "1")
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) mover(node int64) (mover, error) {
	n, err := s.nodes.Get(node)
	if err != nil {
		return nil, httpx.Unavailable("The computer that has this file is offline.")
	}
	m, ok := n.(mover)
	if !ok {
		return nil, httpx.Conflict("Files on that computer cannot be changed.")
	}
	return m, nil
}

// handleRemoveCopies sets files aside. One named copy always stays.
func (s *Service) handleRemoveCopies(w http.ResponseWriter, r *http.Request) error {
	var in RemoveInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if len(in.Remove) == 0 || slices.Contains(in.Remove, in.Keep) {
		return httpx.BadRequest("Choose one copy to keep and at least one other to remove.")
	}
	if !s.scanning.TryLock() {
		return httpx.Conflict("A library is being scanned. Try again when it has finished.")
	}
	defer s.scanning.Unlock()
	all, err := s.copies(ctx, auth.From(ctx))
	if err != nil {
		return err
	}
	files, holds := map[int64]Copy{}, map[int64]map[int64]bool{}
	for _, c := range all {
		files[c.FileID] = c
		if holds[c.FileID] == nil {
			holds[c.FileID] = map[int64]bool{}
		}
		holds[c.FileID][c.ItemID] = true
	}
	keep, ok := files[in.Keep]
	if !ok {
		return httpx.Conflict("The copy to keep is no longer there. Look for duplicates again.")
	}
	node, err := s.nodes.Get(keep.at.Node)
	if err != nil {
		return httpx.Unavailable("The computer that has the copy to keep is offline.")
	}
	if f, _, err := node.Open(ctx, keep.at.Root, keep.at.Rel); err != nil {
		return httpx.Conflict("The copy to keep cannot be read, so nothing was removed.")
	} else {
		f.Close()
	}
	for _, id := range in.Remove {
		c, ok := files[id]
		if !ok || c.at == keep.at {
			return httpx.Conflict("The list has changed. Look for duplicates again.")
		}
		if len(holds[id]) > len(holds[in.Keep]) {
			return httpx.Conflict("%s holds more episodes than the copy you keep, so it was not removed.", path.Base(c.at.Rel))
		}
	}
	for _, id := range in.Remove {
		if err := s.setAside(ctx, files[id]); err != nil {
			return err
		}
	}
	return httpx.NoContent(w)
}

// setAside renames a file to a hidden name beside where it is, so it can be put
// back. The caller holds the scanning lock.
func (s *Service) setAside(ctx context.Context, c Copy) error {
	m, err := s.mover(c.at.Node)
	if err != nil {
		return err
	}
	id := c.FileID
	hidden := path.Join(path.Dir(c.at.Rel), fmt.Sprintf(".videoplus-bin-%d%s", id, path.Ext(c.at.Rel)))
	if err := m.Rename(ctx, c.at.Root, c.at.Rel, hidden); err != nil {
		return httpx.Conflict("%s could not be removed: %s.", path.Base(c.at.Rel), err)
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE files SET missing_at = ? WHERE id = ?`, db.Now(), id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO removed_files (file_id, hidden, title, at) VALUES (?, ?, ?, ?)`, id, hidden, c.Title, db.Now())
		return err
	})
	if err != nil {
		return errors.Join(err, m.Rename(ctx, c.at.Root, hidden, c.at.Rel))
	}
	return s.refreshFile(ctx, id)
}

func (s *Service) refreshFile(ctx context.Context, file int64) error {
	var lib int64
	if err := s.db.QueryRowContext(ctx, `SELECT library_id FROM files WHERE id = ?`, file).Scan(&lib); err != nil {
		return err
	}
	return s.refreshAvailable(ctx, lib)
}

// removed lists files set aside in libraries the user may see.
func (s *Service) removed(ctx context.Context, u auth.User, where string, args ...any) ([]Removed, []nodes.Location, []string, error) {
	filter, filterArgs := u.LibraryFilter("f.library_id")
	rows, err := s.db.QueryContext(ctx, `SELECT r.file_id, r.title, r.hidden, r.at, f.node_id, f.root, f.rel, f.size
		FROM removed_files r JOIN files f ON f.id = r.file_id WHERE `+filter+` AND `+where+` ORDER BY r.at DESC LIMIT 500`, append(filterArgs, args...)...)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	out, at, hidden := []Removed{}, []nodes.Location{}, []string{}
	for rows.Next() {
		var x Removed
		var l nodes.Location
		var h string
		if err := rows.Scan(&x.FileID, &x.Title, &h, &x.At, &l.Node, &l.Root, &l.Rel, &x.Size); err != nil {
			return nil, nil, nil, err
		}
		x.Path = l.Rel
		out, at, hidden = append(out, x), append(at, l), append(hidden, h)
	}
	return out, at, hidden, rows.Err()
}

func (s *Service) handleRemoved(w http.ResponseWriter, r *http.Request) error {
	out, _, _, err := s.removed(r.Context(), auth.From(r.Context()), "1")
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// finishRemoved restores a set-aside file, or deletes it for good.
func (s *Service) finishRemoved(w http.ResponseWriter, r *http.Request, restore bool) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx := r.Context()
	if !s.scanning.TryLock() {
		return httpx.Conflict("A library is being scanned. Try again when it has finished.")
	}
	defer s.scanning.Unlock()
	_, at, hidden, err := s.removed(ctx, auth.From(ctx), "r.file_id = ?", id)
	if err != nil {
		return err
	}
	if len(at) == 0 {
		return httpx.NotFound("That file is no longer in the list.")
	}
	m, err := s.mover(at[0].Node)
	if err != nil {
		return err
	}
	if restore {
		err = m.Rename(ctx, at[0].Root, hidden[0], at[0].Rel)
	} else {
		err = m.Remove(ctx, at[0].Root, hidden[0])
	}
	if err != nil {
		return httpx.Conflict("That did not work: %s.", err)
	}
	if restore {
		if _, err := s.db.ExecContext(ctx, `UPDATE files SET missing_at = NULL WHERE id = ?`, id); err != nil {
			return err
		}
		if err := s.refreshFile(ctx, id); err != nil {
			return err
		}
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM removed_files WHERE file_id = ?`, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// handleMerge makes several titles one, with each file as a version. The files
// are pinned, so scans leave them where they were put.
func (s *Service) handleMerge(w http.ResponseWriter, r *http.Request) error {
	var in MergeInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if len(in.From) == 0 || slices.Contains(in.From, in.Into) {
		return httpx.BadRequest("Choose one title to keep and at least one to merge into it.")
	}
	into, err := s.Item(ctx, u, in.Into)
	if err != nil {
		return err
	}
	for _, id := range in.From {
		it, err := s.Item(ctx, u, id)
		if err != nil {
			return err
		}
		if !it.Playable || !into.Playable || it.Type != into.Type {
			return httpx.BadRequest("Only films and single videos of the same kind can be merged.")
		}
	}
	if !s.scanning.TryLock() {
		return httpx.Conflict("A library is being scanned. Try again when it has finished.")
	}
	defer s.scanning.Unlock()
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, id := range in.From {
			var lib int64
			if err := tx.QueryRowContext(ctx, `SELECT library_id FROM items WHERE id = ?`, id).Scan(&lib); err != nil {
				return err
			}
			// A scan only looks at its own library's files.
			if lib != into.LibraryID {
				return httpx.BadRequest("Both titles must be in the same library. Remove one copy instead.")
			}
			if _, err := tx.ExecContext(ctx, `UPDATE files SET pinned = 1 WHERE id IN (SELECT file_id FROM item_files WHERE item_id = ?)`, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO item_files (item_id, file_id) SELECT ?, file_id FROM item_files WHERE item_id = ?`, in.Into, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM item_files WHERE item_id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.refreshAvailable(ctx, into.LibraryID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
