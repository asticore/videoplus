package arr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
)

var everyone = auth.User{Role: "admin", AllLibraries: true}

const titleColumns = `t.id, t.kind, t.library_id, t.root, t.path, t.title, t.year, t.series, t.monitored, t.monitor_new, t.profile_id, t.tags, t.info, t.added_at, t.refreshed_at, t.flat, t.available,
	(SELECT count(*) FROM arr_units u WHERE u.title_id = t.id AND (u.file_id IS NOT NULL OR u.monitored = 1 AND u.released <> '' AND u.released <= date('now'))),
	(SELECT count(*) FROM arr_units u WHERE u.title_id = t.id AND u.file_id IS NOT NULL),
	(SELECT count(*) FROM arr_units u WHERE u.title_id = t.id),
	(SELECT coalesce(sum(size), 0) FROM arr_files f WHERE f.title_id = t.id),
	coalesce((SELECT max(coalesce(g.id, p.id, i.id)) FROM arr_files f JOIN files c ON c.library_id = t.library_id AND c.node_id = f.node_id AND c.root = f.root AND c.rel = f.rel
		JOIN item_files x ON x.file_id = c.id JOIN items i ON i.id = x.item_id LEFT JOIN items p ON p.id = i.parent_id LEFT JOIN items g ON g.id = p.parent_id WHERE f.title_id = t.id), 0)`

func scanTitle(row interface{ Scan(...any) error }) (Title, error) {
	var t Title
	var tags, info string
	var title, series string
	var year int
	if err := row.Scan(&t.ID, &t.Kind, &t.LibraryID, &t.Root, &t.Path, &title, &year, &series, &t.Monitored, &t.MonitorNew, &t.ProfileID, &tags, &info, &t.AddedAt, &t.RefreshedAt, &t.Flat, &t.Available,
		&t.Units, &t.Have, &t.Total, &t.Size, &t.ItemID); err != nil {
		return t, err
	}
	if err := json.Unmarshal([]byte(info), &t.Info); err != nil {
		return t, err
	}
	t.Title, t.Year, t.Series = title, year, series
	return t, json.Unmarshal([]byte(tags), &t.Tags)
}

// titles returns the titles that match a condition on t.
func (s *Service) titles(ctx context.Context, u auth.User, where string, args ...any) ([]Title, error) {
	filter, more := u.LibraryFilter("t.library_id")
	if u.ID == 0 { // everyone: background work also looks after closed libraries
		filter = "(" + filter + " OR t.library_id IN (SELECT id FROM libraries WHERE closed = 1))"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+titleColumns+` FROM arr_titles t WHERE (`+where+`) AND `+filter+` ORDER BY t.sort_title, t.year`, append(args, more...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Title{}
	for rows.Next() {
		t, err := scanTitle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Title returns one title, or sql.ErrNoRows.
func (s *Service) Title(ctx context.Context, id int64) (Title, error) {
	return scanTitle(s.db.QueryRowContext(ctx, `SELECT `+titleColumns+` FROM arr_titles t WHERE t.id = ?`, id))
}

// byID finds the title of a kind that has any of these ids.
func (s *Service) byID(ctx context.Context, kind string, ids map[string]string) (Title, error) {
	for source, value := range ids {
		var id int64
		err := s.db.QueryRowContext(ctx, `SELECT title_id FROM arr_title_ids WHERE kind = ? AND source = ? AND value = ?`, kind, source, value).Scan(&id)
		if err == nil {
			return s.Title(ctx, id)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Title{}, err
		}
	}
	return Title{}, sql.ErrNoRows
}

func (s *Service) saveTitle(ctx context.Context, q db.Querier, t *Title) error {
	if t.Tags == nil {
		t.Tags = []string{}
	}
	if t.Series == "" {
		t.Series = "standard"
	}
	args := []any{t.Kind, t.LibraryID, t.Root, t.Path, t.Title, library.SortTitle(t.Title), t.Year, t.Series, t.Monitored, t.MonitorNew, t.ProfileID, toJSON(t.Tags), toJSON(t.Info), t.RefreshedAt, t.Flat, t.Available}
	if t.ID == 0 {
		t.AddedAt = db.Now()
		if err := q.QueryRowContext(ctx, `INSERT INTO arr_titles (kind, library_id, root, path, title, sort_title, year, series, monitored, monitor_new, profile_id, tags, info, refreshed_at, flat, available, added_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, append(args, t.AddedAt)...).Scan(&t.ID); err != nil {
			return err
		}
	} else if _, err := q.ExecContext(ctx, `UPDATE arr_titles SET kind=?, library_id=?, root=?, path=?, title=?, sort_title=?, year=?, series=?, monitored=?, monitor_new=?, profile_id=?, tags=?, info=?, refreshed_at=?, flat=?, available=? WHERE id = ?`,
		append(args, t.ID)...); err != nil {
		return err
	}
	for source, value := range t.IDs {
		if value == "" {
			continue
		}
		// Two titles can claim the same id at a source with mistakes. The first keeps it.
		if _, err := q.ExecContext(ctx, `INSERT INTO arr_title_ids (title_id, kind, source, value) VALUES (?,?,?,?)
			ON CONFLICT (title_id, source) DO UPDATE SET value = excluded.value ON CONFLICT DO NOTHING`, t.ID, t.Kind, source, value); err != nil {
			return err
		}
	}
	return nil
}

const fileColumns = `f.id, f.title_id, f.node_id, f.root, f.rel, f.size, f.quality, f.revision, f.languages, f.grp, f.edition, f.scene, f.hash, f.media, f.parts, f.added_at`

func scanFile(row interface{ Scan(...any) error }) (File, error) {
	var f File
	var langs, media, parts string
	if err := row.Scan(&f.ID, &f.TitleID, &f.Node, &f.Root, &f.Rel, &f.Size, &f.Quality, &f.Revision, &langs, &f.Group, &f.Edition, &f.Scene, &f.Hash, &media, &parts, &f.AddedAt); err != nil {
		return f, err
	}
	f.Formats = []string{}
	if err := json.Unmarshal([]byte(parts), &f.Parts); err != nil {
		return f, err
	}
	if err := json.Unmarshal([]byte(langs), &f.Languages); err != nil {
		return f, err
	}
	return f, json.Unmarshal([]byte(media), &f.Media)
}

// files returns the files of a title, scored with its profile.
func (s *Service) files(ctx context.Context, t Title) ([]File, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+fileColumns+` FROM arr_files f WHERE f.title_id = ? ORDER BY f.rel`, t.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []File{}
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Service) saveFile(ctx context.Context, q db.Querier, f *File) error {
	if f.Languages == nil {
		f.Languages = []string{}
	}
	if f.Node == 0 {
		f.Node = 1
	}
	if f.AddedAt == 0 {
		f.AddedAt = db.Now()
	}
	return q.QueryRowContext(ctx, `INSERT INTO arr_files (title_id, node_id, root, rel, size, quality, revision, languages, grp, edition, scene, hash, media, parts, added_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (node_id, root, rel) DO UPDATE SET title_id=excluded.title_id, size=excluded.size, quality=excluded.quality, revision=excluded.revision, languages=excluded.languages,
		grp=excluded.grp, edition=excluded.edition, scene=excluded.scene, hash=excluded.hash, media=excluded.media, parts=excluded.parts, added_at=excluded.added_at RETURNING id`,
		f.TitleID, f.Node, f.Root, f.Rel, f.Size, f.Quality, max(1, f.Revision), toJSON(f.Languages), f.Group, f.Edition, f.Scene, f.Hash, toJSON(f.Media), toJSON(list(f.Parts)), f.AddedAt).Scan(&f.ID)
}

// Units returns the units of a title with their files, in order.
func (s *Service) Units(ctx context.Context, t Title) ([]Unit, error) {
	files, err := s.files(ctx, t)
	if err != nil {
		return nil, err
	}
	if len(files) > 0 {
		env, err := s.env(ctx)
		if err != nil {
			return nil, err
		}
		for i := range files {
			env.scoreFile(t, &files[i])
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, title_id, season, number, absolute, title, released, runtime, overview, extra, monitored, file_id, searched_at
		FROM arr_units WHERE title_id = ? ORDER BY season, number`, t.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Unit{}
	for rows.Next() {
		var u Unit
		var extra string
		if err := rows.Scan(&u.ID, &u.TitleID, &u.Season, &u.Number, &u.Absolute, &u.Title, &u.Released, &u.Runtime, &u.Overview, &extra, &u.Monitored, &u.FileID, &u.searchedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(extra), &u.Extra); err != nil {
			return nil, err
		}
		if u.FileID != nil {
			if i := slices.IndexFunc(files, func(f File) bool { return f.ID == *u.FileID }); i >= 0 {
				u.File = &files[i]
			}
		}
		out = append(out, u)
	}
	if k, _ := kindOf(t.Kind); k.Unit != "episode" { // newest first, and what has no date last
		slices.SortStableFunc(out, func(a, b Unit) int { return strings.Compare(b.Released, a.Released) })
	}
	return out, rows.Err()
}

// pickUnits keeps the units with these ids. No ids means all of them.
func pickUnits(units []Unit, ids []int64) []Unit {
	if len(ids) == 0 {
		return units
	}
	return slices.DeleteFunc(slices.Clone(units), func(u Unit) bool { return !slices.Contains(ids, u.ID) })
}

func unitIDs(units []Unit) []int64 {
	out := make([]int64, len(units))
	for i, u := range units {
		out[i] = u.ID
	}
	return out
}

// Label names units for people: S01E02, S01E02-E05 or a year.
func (t Title) Label(units []Unit) string {
	k, _ := kindOf(t.Kind)
	if k.Single || len(units) == 0 {
		if t.Year > 0 {
			return t.Title + " (" + strconv.Itoa(t.Year) + ")"
		}
		return t.Title
	}
	if len(units) == 1 && units[0].Title != "" && k.Unit != "episode" {
		return t.Title + ": " + units[0].Title
	}
	var parts []string
	for i := 0; i < len(units); {
		j := i
		for j+1 < len(units) && units[j+1].Season == units[i].Season && units[j+1].Number == units[j].Number+1 {
			j++
		}
		p := "S" + pad(units[i].Season, 2) + "E" + pad(units[i].Number, 2)
		if j > i {
			p += "-E" + pad(units[j].Number, 2)
		}
		parts = append(parts, p)
		i = j + 1
	}
	if len(parts) > 3 {
		parts = append(parts[:3], "and more")
	}
	return t.Title + " " + strings.Join(parts, ", ")
}

func pad(n, width int) string {
	s := strconv.Itoa(n)
	for len(s) < width {
		s = "0" + s
	}
	return s
}

// note adds a line to the history.
func (s *Service) note(ctx context.Context, q db.Querier, event string, t Title, units []Unit, name string, data map[string]any) error {
	if data == nil {
		data = map[string]any{}
	}
	var id any
	if t.ID != 0 {
		id = t.ID
	}
	_, err := q.ExecContext(ctx, `INSERT INTO arr_history (at, event, title_id, units, title, name, data) VALUES (?,?,?,?,?,?,?)`,
		db.Now(), event, id, toJSON(unitIDs(units)), t.Label(units), name, toJSON(data))
	return err
}

// Libraries that titles can be added to: ones with a folder on the main server.
type target struct {
	ID    int64    `json:"id"`
	Name  string   `json:"name"`
	Kind  string   `json:"kind"`
	Roots []string `json:"roots"`
}

func (s *Service) targets(ctx context.Context, u auth.User) ([]target, error) {
	filter, args := u.LibraryFilter("l.id")
	rows, err := s.db.QueryContext(ctx, `SELECT l.id, l.name, l.kind, p.path FROM libraries l JOIN library_paths p ON p.library_id = l.id AND p.node_id = 1 WHERE `+filter+` ORDER BY l.id, p.path`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []target{}
	for rows.Next() {
		var x target
		var p string
		if err := rows.Scan(&x.ID, &x.Name, &x.Kind, &p); err != nil {
			return nil, err
		}
		if _, ok := kindOf(x.Kind); !ok {
			continue
		}
		if n := len(out); n > 0 && out[n-1].ID == x.ID {
			out[n-1].Roots = append(out[n-1].Roots, p)
			continue
		}
		x.Roots = []string{p}
		out = append(out, x)
	}
	return out, rows.Err()
}

// target picks the library and folder for a new title. Zero values mean the first.
func (s *Service) target(ctx context.Context, u auth.User, kind string, lib int64, root string) (int64, string, error) {
	all, err := s.targets(ctx, u)
	if err != nil {
		return 0, "", err
	}
	k, _ := kindOf(kind)
	for _, t := range all {
		if t.Kind != kind || lib != 0 && t.ID != lib {
			continue
		}
		if root == "" {
			return t.ID, t.Roots[0], nil
		}
		if slices.Contains(t.Roots, root) {
			return t.ID, root, nil
		}
	}
	return 0, "", httpx.BadRequest("Add a %s library with a folder on the main server first.", strings.ToLower(k.Name))
}
