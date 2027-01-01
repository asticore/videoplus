package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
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

// TitleFile is a file of an item or of anything below it.
type TitleFile struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Rel   string `json:"rel"`
	Local bool   `json:"local"` // only files on the main server can be renamed
}

// RenameRow asks for a new path below the library folder, with forward slashes.
type RenameRow struct {
	ID int64  `json:"id"`
	To string `json:"to"`
}

// RenameInput renames files. Without Apply nothing is touched.
type RenameInput struct {
	Files []RenameRow `json:"files"`
	Apply bool        `json:"apply"`
}

// Move is one path that changes, below the library folder.
type Move struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// RenamePlan is what happens to one file and the files that go with it.
type RenamePlan struct {
	ID int64 `json:"id"`
	Move
	Sidecars []Move `json:"sidecars"`
	Problem  string `json:"problem"`
	Done     bool   `json:"done"`

	root string
}

// OnMove lets a module that stores paths follow a renamed file. Register it
// before the server starts.
func (s *Service) OnMove(fn func(ctx context.Context, tx *sql.Tx, root, from, to string) error) {
	s.moved = append(s.moved, fn)
}

func (s *Service) handleTitleFiles(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx := r.Context()
	if _, err := s.Item(ctx, auth.From(ctx), id); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE t(id) AS (SELECT ?1 UNION ALL SELECT i.id FROM items i JOIN t ON i.parent_id = t.id)
		SELECT f.id, i.title, f.rel, f.node_id FROM t JOIN items i ON i.id = t.id JOIN item_files x ON x.item_id = i.id JOIN files f ON f.id = x.file_id
		WHERE f.missing_at IS NULL GROUP BY f.id ORDER BY f.rel`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []TitleFile{}
	for rows.Next() {
		var f TitleFile
		var node int64
		if err := rows.Scan(&f.ID, &f.Title, &f.Rel, &node); err != nil {
			return err
		}
		f.Local = node == nodes.LocalID
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleRename(w http.ResponseWriter, r *http.Request) error {
	var in RenameInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if len(in.Files) == 0 {
		return httpx.BadRequest("Change at least one name.")
	}
	ctx := r.Context()
	// A scan under way would take the file for a new one.
	if !s.scanning.TryLock() {
		return httpx.Conflict("A library is being scanned. Try again when it has finished.")
	}
	defer s.scanning.Unlock()

	plans, libs, bad, err := s.plan(ctx, auth.From(ctx), in.Files)
	if err != nil {
		return err
	}
	// All or nothing, as far as can be told before starting.
	if in.Apply && !bad {
		for i := range plans {
			if err := s.move(ctx, plans[i]); err != nil {
				s.log.Warn("could not rename a file", "file", plans[i].From, "error", err)
				plans[i].Problem = "Could not rename it: " + err.Error()
				break
			}
			plans[i].Done = true
		}
		tidy(plans)
		for id := range libs {
			s.hub.Publish(events.Event{Type: "library.scanned", Audience: events.Everyone, Data: map[string]int64{"libraryId": id}})
		}
	}
	return httpx.JSON(w, plans)
}

// plan works out every move of a rename. bad means that something stands in the
// way of at least one.
func (s *Service) plan(ctx context.Context, u auth.User, rows []RenameRow) (plans []RenamePlan, libs map[int64]bool, bad bool, err error) {
	plans, libs = make([]RenamePlan, 0, len(rows)), map[int64]bool{}
	taken := map[string]bool{}
	for _, row := range rows {
		p, lib, err := s.planRename(ctx, u, row)
		if err != nil {
			return nil, nil, false, err
		}
		libs[lib] = true
		if p.Problem == "" {
			for _, m := range append([]Move{p.Move}, p.Sidecars...) {
				key := strings.ToLower(filepath.Join(p.root, m.To))
				if taken[key] {
					p.Problem = "Two files would get the same name."
				}
				taken[key] = true
			}
		}
		bad = bad || p.Problem != ""
		plans = append(plans, p)
	}
	return plans, libs, bad, s.along(ctx, plans)
}

func (s *Service) planRename(ctx context.Context, u auth.User, row RenameRow) (RenamePlan, int64, error) {
	p := RenamePlan{ID: row.ID, Sidecars: []Move{}}
	filter, args := u.LibraryFilter("f.library_id")
	var node, lib int64
	var kind string
	err := s.db.QueryRowContext(ctx, `SELECT f.node_id, f.root, f.rel, f.library_id, l.kind FROM files f JOIN libraries l ON l.id = f.library_id
		WHERE f.id = ? AND f.missing_at IS NULL AND `+filter, append([]any{row.ID}, args...)...).Scan(&node, &p.root, &p.From, &lib, &kind)
	if err != nil {
		return p, 0, err
	}
	p.To = row.To
	p.Problem, err = s.check1(ctx, &p, node, s.kinds[kind].Extensions)
	return p, lib, err
}

// check1 fills in the sidecars and says what stands in the way.
func (s *Service) check1(ctx context.Context, p *RenamePlan, node int64, media []string) (string, error) {
	if node != nodes.LocalID {
		return "Only files on the main server can be renamed.", nil
	}
	to := p.To
	if to == p.From {
		return "The name has not changed.", nil
	}
	if strings.Contains(to, `\`) || path.Clean(to) != to || !filepath.IsLocal(filepath.FromSlash(to)) || to == "." {
		return "The new name must stay inside the library folder.", nil
	}
	parts := strings.Split(to, "/")
	for i, part := range parts {
		if strings.HasPrefix(part, ".") || i < len(parts)-1 && nodes.Skipped(part) {
			return fmt.Sprintf("Scans leave out “%s”, so use another name.", part), nil
		}
	}
	if !strings.EqualFold(path.Ext(to), path.Ext(p.From)) {
		return "Keep the " + path.Ext(p.From) + " ending.", nil
	}
	src := filepath.Join(p.root, filepath.FromSlash(p.From))
	info, err := os.Lstat(src)
	if err != nil {
		return "The file is no longer there.", nil
	}
	sameDir := path.Dir(to) == path.Dir(p.From)
	if info.Mode()&fs.ModeSymlink != 0 && !sameDir {
		return "This is a link to another file, so it cannot change folders.", nil
	}
	if !sameDir && !inside(p.root, filepath.Dir(filepath.Join(p.root, filepath.FromSlash(to)))) {
		return "The new name must stay inside the library folder.", nil
	}
	stem, newStem := strings.TrimSuffix(p.From, path.Ext(p.From)), strings.TrimSuffix(to, path.Ext(to))
	for _, name := range sidecars(src, media) {
		rel := path.Join(path.Dir(p.From), name)
		p.Sidecars = append(p.Sidecars, Move{rel, newStem + strings.TrimPrefix(rel, stem)})
	}
	for _, m := range append([]Move{p.Move}, p.Sidecars...) {
		from, dst := filepath.Join(p.root, filepath.FromSlash(m.From)), filepath.Join(p.root, filepath.FromSlash(m.To))
		if there, err := os.Lstat(dst); err == nil {
			// Changing only capitals finds itself on a disk that ignores them.
			old, err := os.Lstat(from)
			if err != nil || !strings.EqualFold(from, dst) || !os.SameFile(old, there) {
				return m.To + " already exists.", nil
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "Could not use " + m.To + ".", nil
		}
	}
	var known int
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM files WHERE node_id = ? AND root = ? AND rel = ? AND id <> ?`, node, p.root, to, p.ID).Scan(&known)
	if err != nil || known == 0 {
		return "", err
	}
	return "The library already knows another file by that name.", nil
}

// inside reports whether dir, which may not exist yet, is below root after
// following links.
func inside(root, dir string) bool {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	for {
		at, err := filepath.EvalSymlinks(dir)
		if err == nil {
			rel, err := filepath.Rel(real, at)
			return err == nil && filepath.IsLocal(rel)
		}
		up := filepath.Dir(dir)
		if !errors.Is(err, fs.ErrNotExist) || up == dir {
			return false
		}
		dir = up
	}
}

// sidecars names the files beside a media file that belong to it by name, such
// as subtitles and NFO files. Those of a media file with a longer name, or with
// the same name and another ending, stay where they are.
func sidecars(full string, media []string) []string {
	base := filepath.Base(full)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	isMedia := func(n string) bool { return slices.Contains(media, strings.ToLower(filepath.Ext(n))) }
	mine := func(n, stem string) bool { return strings.HasPrefix(n, stem+".") || strings.HasPrefix(n, stem+"-") }
	list, err := os.ReadDir(filepath.Dir(full))
	if err != nil {
		return nil
	}
	var others []string
	for _, e := range list {
		if n := e.Name(); n != base && isMedia(n) && mine(n, stem) {
			others = append(others, strings.TrimSuffix(n, filepath.Ext(n)))
		}
	}
	var out []string
	for _, e := range list {
		n := e.Name()
		if !e.IsDir() && !isMedia(n) && mine(n, stem) && !slices.ContainsFunc(others, func(o string) bool { return mine(n, o) }) {
			out = append(out, n)
		}
	}
	return out
}

// shift renames a file and never replaces another one.
func shift(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
		return err
	}
	// A hard link fails when the name is taken, which a rename would not.
	err := os.Link(from, to)
	if err == nil {
		return os.Remove(from)
	}
	if there, e := os.Lstat(to); e == nil {
		old, e := os.Lstat(from)
		if e != nil || !strings.EqualFold(from, to) || !os.SameFile(old, there) {
			return fmt.Errorf("%s already exists", filepath.Base(to))
		}
	}
	return os.Rename(from, to) // a disk without hard links, or only capitals change
}

// move renames a file with its sidecars and points the database at them. When
// either fails, the files are put back.
func (s *Service) move(ctx context.Context, p RenamePlan) (err error) {
	all := append([]Move{p.Move}, p.Sidecars...)
	full := func(rel string) string { return filepath.Join(p.root, filepath.FromSlash(rel)) }
	done := 0
	defer func() {
		for i := done - 1; err != nil && i >= 0; i-- {
			if back := shift(full(all[i].To), full(all[i].From)); back != nil {
				s.log.Error("could not put a file back", "file", all[i].To, "error", back)
			}
		}
	}()
	for _, m := range all {
		if err := shift(full(m.From), full(m.To)); err != nil {
			return err
		}
		done++
	}
	// The files have moved, so the database follows even if the person leaves.
	ctx = context.WithoutCancel(ctx)
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		// Another library may share the folder.
		if _, err := tx.ExecContext(ctx, `UPDATE files SET rel = ?, pinned = 1 WHERE node_id = ? AND root = ? AND rel = ?`, p.To, nodes.LocalID, p.root, p.From); err != nil {
			return err
		}
		for _, m := range all {
			if _, err := tx.ExecContext(ctx, `UPDATE item_images SET rel = ? WHERE node_id = ? AND root = ? AND rel = ?`, m.To, nodes.LocalID, p.root, m.From); err != nil {
				return err
			}
			// The same for what is in a folder that moved.
			if _, err := tx.ExecContext(ctx, `UPDATE item_images SET rel = ?1 || substr(rel, length(?4) + 1) WHERE node_id = ?2 AND root = ?3 AND substr(rel, 1, length(?4) + 1) = ?4 || '/'`, m.To, nodes.LocalID, p.root, m.From); err != nil {
				return err
			}
			for _, fn := range s.moved {
				if err := fn(ctx, tx, p.root, m.From, m.To); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
