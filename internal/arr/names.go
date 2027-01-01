package arr

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
)

// shelved is one library item that a file holds, with those above it.
type shelved struct {
	typ, title, released, extra           string
	year, season, number, discs, files    int
	upTitle, upReleased, upExtra, topType string
	upYear, topYear                       int
	top                                   int64
	topTitle, topRating, topOriginal      string
	author                                string
}

// names suggests a name for each library file by the naming patterns, also for
// titles that nobody follows. Files that already have it are left out.
func (s *Service) names(ctx context.Context, files []int64, p library.NamePattern) ([]library.RenameRow, error) {
	conf, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	checked := map[string]Naming{}
	ids := map[int64]map[string]string{}
	out := []library.RenameRow{}
	for _, id := range files {
		var kind, root, rel, raw string
		var node, size int64
		err := s.db.QueryRowContext(ctx, `SELECT l.kind, f.node_id, f.root, f.rel, f.size, f.probe FROM files f JOIN libraries l ON l.id = f.library_id WHERE f.id = ?`, id).Scan(&kind, &node, &root, &rel, &size, &raw)
		if err != nil {
			return nil, err
		}
		k, ok := kindOf(kind)
		if !ok {
			return nil, httpx.BadRequest("Files of this kind of library have no naming pattern.")
		}
		if kind == "games" {
			return nil, httpx.BadRequest("Games keep their file names, because disc files name each other and covers are found by file name.")
		}
		naming, ok := checked[kind]
		if !ok {
			naming = conf.Naming[kind]
			for to, from := range map[*string]string{&naming.Folder: p.Folder, &naming.Season: p.Season, &naming.File: p.File} {
				if from = strings.TrimSpace(from); from != "" {
					*to = from
				}
			}
			if strings.TrimSpace(p.File) != "" { // one pattern for every kind of episode
				naming.Daily, naming.Anime = "", ""
			}
			if err := naming.check(k); err != nil {
				return nil, httpx.BadRequest("%s.", sentence(err))
			}
			checked[kind] = naming
		}
		items, err := s.shelved(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			continue
		}
		first := items[0]
		if first.typ == "book" && first.files > 1 {
			continue // the parts of an audiobook keep their names
		}
		if ids[first.top] == nil {
			if ids[first.top], err = s.itemIDs(ctx, first.top); err != nil {
				return nil, err
			}
		}
		t, units := titleOf(k, items, ids[first.top])
		var probe media.Probe
		if err := json.Unmarshal([]byte(raw), &probe); err != nil {
			return nil, err
		}
		f, err := s.fileOf(ctx, k, t, node, root, rel, size, probe)
		if err != nil {
			return nil, err
		}
		f.tokens = tokensOf(rel, first)
		to := path.Join(naming.folder(k, t), naming.target(k, t, units, f)) + path.Ext(rel)
		if to != rel {
			out = append(out, library.RenameRow{ID: id, To: to})
		}
	}
	return out, nil
}

func (s *Service) shelved(ctx context.Context, file int64) ([]shelved, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.type, i.title, i.released, i.extra, i.year, coalesce(i.season, 0), coalesce(i.number, 0),
			coalesce((SELECT max(d.season) FROM items d WHERE d.parent_id = i.parent_id AND i.type = 'track'), 0),
			(SELECT count(*) FROM item_files y WHERE y.item_id = i.id),
			coalesce(u.title, ''), coalesce(u.released, ''), coalesce(u.extra, '{}'), coalesce(u.year, 0),
			t.id, t.type, t.title, t.year, t.rating, t.original_title, coalesce(m.author, '')
		FROM item_files x JOIN items i ON i.id = x.item_id LEFT JOIN items u ON u.id = i.parent_id LEFT JOIN items g ON g.id = u.parent_id
		JOIN items t ON t.id = coalesce(g.id, u.id, i.id) LEFT JOIN books_meta m ON m.item_id = i.id
		WHERE x.file_id = ? ORDER BY i.season, i.number, i.id`, file)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shelved
	for rows.Next() {
		var x shelved
		if err := rows.Scan(&x.typ, &x.title, &x.released, &x.extra, &x.year, &x.season, &x.number, &x.discs, &x.files, &x.upTitle, &x.upReleased, &x.upExtra, &x.upYear,
			&x.top, &x.topType, &x.topTitle, &x.topYear, &x.topRating, &x.topOriginal, &x.author); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// titleOf describes library items the way the engine describes what it follows.
func titleOf(k Kind, items []shelved, ids map[string]string) (Title, []Unit) {
	x := items[0]
	t := Title{Kind: k.ID, Info: Info{Title: x.topTitle, Original: x.topOriginal, Year: x.topYear, Rating: x.topRating, IDs: ids, Series: "standard", Extra: texts(x.extra)}}
	if k.ID == "anime" {
		t.Series = "anime"
	} else if x.typ == "episode" && x.season >= 1900 {
		t.Series = "daily"
	}
	when := func(released string, year int) string {
		if released == "" && year > 0 {
			return strconv.Itoa(year) + "-01-01"
		}
		return released
	}
	switch x.typ {
	case "track": // an artist, whose units are albums
		return t, []Unit{{Season: 1, Title: x.upTitle, Released: when(x.upReleased, x.upYear), Extra: texts(x.upExtra)}}
	case "book": // an author, whose units are books
		t.Title, t.Year = cmp.Or(x.author, "Unknown author"), 0
		return t, []Unit{{Title: x.title, Released: when(x.released, x.year), Extra: map[string]string{}}}
	}
	var units []Unit
	for _, i := range items {
		u := Unit{Season: i.season, Number: i.number, Title: i.title, Released: i.released, Extra: texts(i.extra)}
		if i.typ == "scene" && u.Season == 0 && len(i.released) >= 4 {
			u.Season, _ = strconv.Atoi(i.released[:4])
		}
		if i.season <= 1 {
			u.Absolute = i.number
		}
		units = append(units, u)
	}
	return t, units
}

// texts keeps the text fields of an item's extra JSON.
func texts(raw string) map[string]string {
	all, out := map[string]any{}, map[string]string{}
	if json.Unmarshal([]byte(raw), &all) == nil {
		for k, v := range all {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
	}
	return out
}

func tokensOf(rel string, x shelved) map[string]any {
	out := map[string]any{"part": release.Base(filepath.ToSlash(rel))}
	if x.typ == "track" {
		disc := x.season
		if x.discs <= 1 {
			disc = 0 // the only one, so it is left out of the name
		}
		out["medium"], out["track"], out["tracktitle"] = disc, x.number, x.title
		out["trackartist"] = cmp.Or(texts(x.extra)["artist"], x.topTitle)
	}
	return out
}

// fileOf prefers what was noted when the file was downloaded to what its name
// says now.
func (s *Service) fileOf(ctx context.Context, k Kind, t Title, node int64, root, rel string, size int64, probe media.Probe) (File, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+fileColumns+` FROM arr_files f WHERE f.node_id = ? AND f.root = ? AND f.rel = ?`, node, root, rel)
	if err != nil {
		return File{}, err
	}
	defer rows.Close()
	if rows.Next() {
		f, err := scanFile(rows)
		if f.Quality == release.Unknown {
			f.Quality = ""
		}
		return f, err
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return File{}, err
	}
	f := s.known(ctx, k, t, node, root, rel, size, probe)
	if f.Quality == release.Unknown {
		f.Quality = "" // better no quality in the name than a wrong one
	}
	return f, nil
}

func (s *Service) pattern(ctx context.Context, kind string) (library.NamePattern, error) {
	conf, err := s.Settings(ctx)
	n := conf.Naming[kind]
	return library.NamePattern{Folder: n.Folder, Season: n.Season, File: n.File}, err
}
