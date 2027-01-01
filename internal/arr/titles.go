package arr

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/media"
)

// NewTitle asks to follow something. Only Kind and IDs have to be set.
type NewTitle struct {
	Kind      string            `json:"kind"`
	IDs       map[string]string `json:"ids"`
	LibraryID int64             `json:"libraryId"`
	Root      string            `json:"root"`
	ProfileID int64             `json:"profileId"`
	Series    string            `json:"series"`
	// Monitor picks the units to follow: all, missing, future, first, latest,
	// pilot or none.
	Monitor   string   `json:"monitor"`
	Tags      []string `json:"tags"`
	Search    bool     `json:"search"` // look for it right away
	Flat      bool     `json:"flat"`   // no folder per season
	Available string   `json:"available"`
}

// Add starts following a title. When it is already followed, that one is
// returned together with a conflict.
func (s *Service) Add(ctx context.Context, u auth.User, in NewTitle) (Title, error) {
	k, ok := kindOf(in.Kind)
	if !ok {
		return Title{}, httpx.BadRequest("Choose what kind of title it is.")
	}
	if !slices.Contains(availability, in.Available) {
		return Title{}, httpx.BadRequest("Choose released, in cinemas or announced.")
	}
	if t, err := s.byID(ctx, k.ID, in.IDs); err == nil {
		return t, httpx.Conflict("%s is already on the list.", t.Title)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return t, err
	}
	lib, root, err := s.target(ctx, u, k.ID, in.LibraryID, in.Root)
	if err != nil {
		return Title{}, err
	}
	if in.ProfileID != 0 {
		p, err := profiles.get(ctx, s.db, in.ProfileID)
		if err != nil {
			return Title{}, missing(err, "profile")
		}
		if p.Kind != k.ID {
			return Title{}, httpx.BadRequest("That profile is for something else.")
		}
	} else {
		all, err := profiles.list(ctx, s.db)
		if err != nil {
			return Title{}, err
		}
		if i := slices.IndexFunc(all, func(p Profile) bool { return p.Kind == k.ID }); i >= 0 {
			in.ProfileID = all[i].ID
		}
	}
	info, units, err := k.Fetch(ctx, s, in.IDs)
	if err != nil {
		return Title{}, err
	}
	// Two adds at once, such as a list and a person, must not both get past
	// the check, so it and the save are done one at a time.
	s.adding.Lock()
	defer s.adding.Unlock()
	if t, err := s.byID(ctx, k.ID, info.IDs); err == nil {
		return t, httpx.Conflict("%s is already on the list.", t.Title)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return t, err
	}
	t := Title{Info: info, Kind: k.ID, LibraryID: lib, Root: root, Monitored: in.Monitor != "none", MonitorNew: in.Monitor != "none" && in.Monitor != "first", ProfileID: in.ProfileID, Tags: in.Tags, RefreshedAt: db.Now(), AddedAt: db.Now(), Flat: in.Flat, Available: in.Available}
	if in.Series != "" {
		t.Series = in.Series
	}
	follow(units, in.Monitor)
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.saveTitle(ctx, tx, &t); err != nil {
			return err
		}
		return s.saveUnits(ctx, tx, k, t, units, true)
	}); err != nil {
		return t, err
	}
	if err := s.adopt(ctx, t.LibraryID, t.ID); err != nil {
		return t, err
	}
	if t, err = s.Title(ctx, t.ID); err != nil {
		return t, err
	}
	if t.Path == "" && t.Have == 0 {
		conf, err := s.Settings(ctx)
		if err != nil {
			return t, err
		}
		t.Path = conf.Naming[k.ID].folder(k, t)
		if err := s.saveTitle(ctx, s.db, &t); err != nil {
			return t, err
		}
	}
	if err := s.tagAll(ctx, []Title{t}); err != nil {
		return t, err
	}
	if in.Monitor == "missing" {
		if _, err := s.db.ExecContext(ctx, `UPDATE arr_units SET monitored = 0 WHERE title_id = ? AND file_id IS NOT NULL`, t.ID); err != nil {
			return t, err
		}
	}
	s.changed("arr.titles")
	if in.Search && in.Monitor != "none" {
		if err := s.QueueSearch(ctx, t.ID, nil); err != nil {
			return t, err
		}
	}
	return t, nil
}

var availability = []string{"", "cinema", "announced"}

// follow sets which units of a title are monitored.
func follow(units []Unit, how string) {
	today, last := time.Now().Format(time.DateOnly), 0
	for _, u := range units {
		last = max(last, u.Season)
	}
	for i := range units {
		u := &units[i]
		switch how {
		case "none":
			u.Monitored = false
		case "future":
			u.Monitored = u.Released == "" || u.Released > today
		case "first":
			u.Monitored = u.Season == 1
		case "latest":
			u.Monitored = u.Season == last
		case "pilot":
			u.Monitored = u.Season == 1 && u.Number == 1
		case "have":
			u.Monitored = u.FileID != nil
		case "missing":
			u.Monitored = u.FileID == nil && (u.Season > 0 || last == 0)
		default:
			u.Monitored = u.Season > 0 || last == 0 // specials only when asked
		}
	}
}

func (s *Service) saveUnits(ctx context.Context, q db.Querier, k Kind, t Title, units []Unit, fresh bool) error {
	have, err := s.unitsBare(ctx, q, t.ID)
	if err != nil {
		return err
	}
	keep := map[[2]int]bool{}
	for _, u := range units {
		keep[[2]int{u.Season, u.Number}] = true
		if u.Extra == nil {
			u.Extra = map[string]string{}
		}
		if k.Single && k.video() && t.Available != "" {
			u.Released = t.from()
		}
		monitored := u.Monitored
		if !fresh { // a new episode follows its season
			monitored = t.MonitorNew && u.Season > 0 || k.Single
			for _, h := range have {
				if h.Season == u.Season && u.Season > 0 {
					monitored = t.MonitorNew && (h.Monitored || monitored)
				}
			}
		}
		if _, err := q.ExecContext(ctx, `INSERT INTO arr_units (title_id, season, number, absolute, title, released, runtime, overview, extra, monitored) VALUES (?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT (title_id, season, number) DO UPDATE SET absolute=excluded.absolute, title=excluded.title, released=excluded.released, runtime=excluded.runtime, overview=excluded.overview, extra=excluded.extra`,
			t.ID, u.Season, u.Number, u.Absolute, u.Title, u.Released, u.Runtime, u.Overview, toJSON(u.Extra), monitored); err != nil {
			return err
		}
	}
	for _, h := range have {
		if !keep[[2]int{h.Season, h.Number}] && h.FileID == nil {
			if _, err := q.ExecContext(ctx, `DELETE FROM arr_units WHERE id = ?`, h.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// Refresh reads a title's details again.
func (s *Service) Refresh(ctx context.Context, id int64) error {
	t, err := s.Title(ctx, id)
	if err != nil {
		return err
	}
	k, ok := kindOf(t.Kind)
	if !ok {
		return nil
	}
	info, units, err := k.Fetch(ctx, s, t.IDs)
	if err != nil {
		return err
	}
	for src, v := range t.IDs {
		if info.IDs[src] == "" {
			info.IDs[src] = v
		}
	}
	if t.Series != "" { // the owner may have changed it
		info.Series = t.Series
	}
	t.Info, t.RefreshedAt = info, db.Now()
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.saveTitle(ctx, tx, &t); err != nil {
			return err
		}
		return s.saveUnits(ctx, tx, k, t, units, false)
	})
}

type refreshPayload struct {
	Title int64 `json:"title"`
	Scan  bool  `json:"scan"` // also look for files that are new on the disk
}

func (s *Service) runRefresh(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p refreshPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	err := s.Refresh(ctx, p.Title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil { // try again tomorrow rather than every hour
		if _, e := s.db.ExecContext(ctx, `UPDATE arr_titles SET refreshed_at = max(refreshed_at, ?) WHERE id = ?`, db.Now()-int64(24*time.Hour/time.Millisecond)*6, p.Title); e != nil {
			return e
		}
		return err
	}
	if t, err := s.Title(ctx, p.Title); err == nil {
		if err := s.tagAll(ctx, []Title{t}); err != nil {
			return err
		}
		if p.Scan {
			if err := s.scan(ctx, t.LibraryID); err != nil {
				return err
			}
		}
	}
	s.changed("arr.titles")
	return nil
}

// refreshDue queues titles whose details are old. What is still coming out
// changes more often.
func (s *Service) refreshDue(ctx context.Context) error {
	day := int64(24 * time.Hour / time.Millisecond)
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM arr_titles WHERE refreshed_at < CASE WHEN json_extract(info, '$.status') IN ('ended', 'released') THEN ?1 ELSE ?2 END ORDER BY refreshed_at LIMIT 40`,
		db.Now()-7*day, db.Now()-day)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.jobs.Add(ctx, "arr.refresh", fmt.Sprint(id), refreshPayload{id, false}); err != nil {
			return err
		}
	}
	return nil
}

// adopt links files that the library scan found to the titles they belong to.
// title 0 means every title of the library.
func (s *Service) adopt(ctx context.Context, lib, title int64) error {
	s.adopting.Lock()
	defer s.adopting.Unlock()
	var kind string
	err := s.db.QueryRowContext(ctx, `SELECT kind FROM arr_titles WHERE library_id = ? LIMIT 1`, lib).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	k, ok := kindOf(kind)
	if !ok {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `WITH `+adoptedFiles+`, parts AS (
		SELECT c.node_id, c.root, c.rel, c.size, c.probe, i.id AS item, i.type, i.title, i.year, coalesce(i.season, 0) AS season, coalesce(i.number, 0) AS number, coalesce(p.title, '') AS parent, coalesce(p.year, 0) AS parent_year, coalesce(p.id, 0) AS parent_id, coalesce(g.id, p.id, i.id) AS top, i.extra
		FROM files c JOIN item_files x ON x.file_id = c.id JOIN items i ON i.id = x.item_id LEFT JOIN items p ON p.id = i.parent_id LEFT JOIN items g ON g.id = p.parent_id
		WHERE c.library_id = ?1 AND c.missing_at IS NULL AND NOT EXISTS (SELECT 1 FROM taken a WHERE a.node_id = c.node_id AND a.root = c.root AND a.rel = c.rel))
		SELECT t.id, parts.node_id, parts.root, parts.rel, parts.size, parts.probe, parts.item, parts.type, parts.title, parts.year, parts.season, parts.number, parts.parent, parts.parent_year, parts.parent_id, top.title, parts.extra
		FROM parts JOIN items top ON top.id = parts.top JOIN arr_titles t ON t.library_id = ?1 AND (?2 = 0 OR t.id = ?2)
			AND (t.path <> '' AND parts.root = t.root AND substr(parts.rel, 1, length(t.path) + 1) = t.path || '/'
				OR EXISTS (SELECT 1 FROM item_external_ids e JOIN arr_title_ids a ON a.source = e.source AND a.value = e.value WHERE e.item_id = top.id AND a.title_id = t.id)
				OR NOT ?3 AND top.sort_title = t.sort_title AND (top.year = t.year OR top.year = 0))
		ORDER BY t.id, parts.rel`, lib, title, k.ByName)
	if err != nil {
		return err
	}
	var parts []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.title, &c.node, &c.root, &c.rel, &c.size, &c.probe, &c.item, &c.Type, &c.Item.Title, &c.Year, &c.Season, &c.Number, &c.Parent, &c.ParentYear, &c.parent, &c.Top, &c.Item.Extra); err != nil {
			rows.Close()
			return err
		}
		parts = append(parts, c)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if k.ByName {
		type at struct {
			node      int64
			root, rel string
		}
		have := map[at]bool{}
		for _, c := range parts {
			have[at{c.node, c.root, c.rel}] = true
		}
		more, err := s.byName(ctx, k, lib, title, func(c candidate) bool { return have[at{c.node, c.root, c.rel}] })
		if err != nil {
			return err
		}
		parts = append(parts, more...)
		slices.SortStableFunc(parts, func(a, b candidate) int { return cmp.Compare(a.title, b.title) })
	}
	if len(parts) == 0 {
		return nil
	}
	for len(parts) > 0 {
		n := 1
		for n < len(parts) && parts[n].title == parts[0].title {
			n++
		}
		mine := parts[:n]
		parts = parts[n:]
		t, err := s.Title(ctx, mine[0].title)
		if err != nil {
			return err
		}
		units, err := s.unitsBare(ctx, s.db, t.ID)
		if err != nil {
			return err
		}
		files, err := s.files(ctx, t)
		if err != nil {
			return err
		}
		moved := false
		touched := map[int64]bool{} // sets that grew
		ids := map[int64]map[string]string{}
		for _, p := range mine {
			for _, id := range []int64{p.item, p.parent} {
				if _, ok := ids[id]; !ok {
					if ids[id], err = s.itemIDs(ctx, id); err != nil {
						return err
					}
				}
			}
			p.IDs, p.ParentIDs = ids[p.item], ids[p.parent]
			u := k.Adopt(units, p.Item)
			if u == nil || p.node == 1 && !exists(filepath.Join(p.root, filepath.FromSlash(p.rel))) {
				continue // the next scan will notice that it is gone
			}
			if u.FileID != nil {
				i := slices.IndexFunc(files, func(f File) bool { return f.ID == *u.FileID })
				if !k.Many || i < 0 || files[i].Node != p.node || files[i].Root != p.root || setFolder(files[i].Rel) != setFolder(p.rel) {
					continue // a second version. The first one counts
				}
				files[i].setParts(append(files[i].Parts, Part{p.rel, p.size}))
				touched[files[i].ID] = true
				continue
			}
			var probe media.Probe
			if err := json.Unmarshal([]byte(p.probe), &probe); err != nil {
				return err
			}
			f := s.known(ctx, k, t, p.node, p.root, p.rel, p.size, probe)
			if k.Many {
				f.setParts([]Part{{p.rel, p.size}})
			}
			if err := s.saveFile(ctx, s.db, &f); err != nil {
				return err
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE arr_units SET file_id = ? WHERE id = ?`, f.ID, u.ID); err != nil {
				return err
			}
			u.FileID = &f.ID
			files = append(files, f)
			// Keep using the folder it already has.
			if dir, _, ok := strings.Cut(p.rel, "/"); ok && p.node == 1 && !moved && !p.Named && (t.Path == "" || !exists(filepath.Join(t.Root, filepath.FromSlash(t.Path)))) {
				if k.Single {
					dir = path.Dir(p.rel)
				}
				t.Root, t.Path, moved = p.root, dir, true
			}
		}
		for _, f := range files {
			if touched[f.ID] {
				if _, err := s.db.ExecContext(ctx, `UPDATE arr_files SET rel = ?, size = ?, parts = ? WHERE id = ?`, f.Rel, f.Size, toJSON(f.Parts), f.ID); err != nil {
					return err
				}
			}
		}
		if moved {
			if err := s.saveTitle(ctx, s.db, &t); err != nil {
				return err
			}
		}
	}
	s.changed("arr.titles")
	return nil
}

// known describes a file that was there before, from its name and streams.
func (s *Service) known(ctx context.Context, k Kind, t Title, node int64, root, rel string, size int64, probe media.Probe) File {
	m := mediaOf(probe)
	r := k.ParseFile(release.Base(rel))
	if r.Quality.Name == "" || r.Quality.Name == release.Unknown { // the folder may say more
		if up := k.Parse(path.Base(path.Dir(rel))); up.Quality.Name != "" {
			r.Quality = up.Quality
		}
	}
	q := r.Quality
	if k.video() {
		q = seen(q, m)
	}
	if q.Name == "" {
		q.Name = release.Unknown
	}
	if k.Seen != nil {
		if name := k.Seen(rel, probe); name != "" {
			q = release.Find(k.Qualities, name)
		}
	} else if k.Read != nil && node == 1 {
		if l, err := k.Read(ctx, s, filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			m = l.Media
			if l.Quality != "" {
				q = release.Find(k.Qualities, l.Quality)
			}
		}
	}
	langs := m.Languages
	if len(langs) == 0 {
		langs = r.Languages
	}
	if len(m.HDR) > 0 && len(r.HDR) > 0 {
		m.HDR = r.HDR
	}
	return File{TitleID: t.ID, Node: node, Root: root, Rel: rel, Size: size, Quality: q.Name, Revision: max(1, r.Revision), Languages: list(langs), Group: r.Group, Edition: r.Edition, Media: m}
}

// lost notices files that are gone from the main server.
func (s *Service) lost(ctx context.Context, lib int64) error {
	rows, err := s.db.QueryContext(ctx, `SELECT `+fileColumns+` FROM arr_files f JOIN arr_titles t ON t.id = f.title_id WHERE t.library_id = ? AND f.node_id = 1`, lib)
	if err != nil {
		return err
	}
	var gone, fewer []File
	roots := map[string]bool{}
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			rows.Close()
			return err
		}
		up, ok := roots[f.Root]
		if !ok { // an empty folder is often a disk that is not mounted
			entries, err := os.ReadDir(f.Root)
			up = err == nil && len(entries) > 0
			roots[f.Root] = up
		}
		if !up {
			continue
		}
		left := slices.DeleteFunc(slices.Clone(f.all()), func(rel string) bool { return !exists(f.full(rel)) })
		if len(left) == 0 {
			gone = append(gone, f)
		} else if len(left) < len(f.Parts) {
			f.setParts(slices.DeleteFunc(f.Parts, func(p Part) bool { return !slices.Contains(left, p.Rel) }))
			fewer = append(fewer, f)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, f := range fewer {
		if _, err := s.db.ExecContext(ctx, `UPDATE arr_files SET rel = ?, size = ?, parts = ? WHERE id = ?`, f.Rel, f.Size, toJSON(f.Parts), f.ID); err != nil {
			return err
		}
	}
	if len(gone) == 0 {
		return nil
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	for _, f := range gone {
		t, err := s.Title(ctx, f.TitleID)
		if err != nil {
			return err
		}
		units, err := s.unitsBare(ctx, s.db, t.ID)
		if err != nil {
			return err
		}
		units = slices.DeleteFunc(units, func(u Unit) bool { return u.FileID == nil || *u.FileID != f.ID })
		// A file that was renamed by hand is still there under another name.
		var again int
		size := f.Size
		if len(f.Parts) > 0 {
			size = f.Parts[0].Size
		}
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM files WHERE library_id = ? AND node_id = 1 AND missing_at IS NULL AND size = ? AND rel <> ?`, lib, size, f.Rel).Scan(&again); err != nil {
			return err
		}
		if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
			// An import or a restore may have dealt with this file meanwhile,
			// and the database then gives its number to the next one.
			var same int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM arr_files WHERE id = ? AND rel = ?`, f.ID, f.Rel).Scan(&same); err != nil || same == 0 {
				return err
			}
			if conf.Unmonitor && again == 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE arr_units SET monitored = 0 WHERE file_id = ?`, f.ID); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM arr_files WHERE id = ?`, f.ID); err != nil {
				return err
			}
			if again > 0 {
				return nil
			}
			return s.note(ctx, tx, "deleted", t, units, path.Base(f.Rel), map[string]any{"reason": "It is no longer on the disk."})
		}); err != nil {
			return err
		}
	}
	s.changed("arr.titles")
	return nil
}

// deleteTitle stops following a title, and recycles its files when asked.
func (s *Service) deleteTitle(ctx context.Context, t Title, files bool, why string) error {
	if files {
		conf, err := s.Settings(ctx)
		if err != nil {
			return err
		}
		units, err := s.Units(ctx, t)
		if err != nil {
			return err
		}
		all, err := s.files(ctx, t)
		if err != nil {
			return err
		}
		for _, f := range all {
			if f.Node != 1 {
				continue
			}
			if err := s.discard(ctx, conf, t, f, units, why); err != nil {
				return err
			}
		}
		if t.Path != "" {
			s.clearDetails(t)
		}
		if err := s.note(ctx, s.db, "deleted", t, nil, t.Title, map[string]any{"reason": why, "files": len(all)}); err != nil {
			return err
		}
	}
	if err := s.exclude(ctx, t); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_titles WHERE id = ?`, t.ID); err != nil {
		return err
	}
	s.changed("arr.titles")
	if files {
		return s.scan(ctx, t.LibraryID)
	}
	return nil
}
