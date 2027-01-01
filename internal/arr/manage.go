package arr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
)

// This file has what an owner does to many titles at once, and the numbers that
// the list of titles is sorted and filtered by.

// TitleRow is a title with what the list is sorted and filtered by.
type TitleRow struct {
	Title
	Seasons   int      `json:"seasons"`
	Files     int      `json:"files"`
	Next      string   `json:"next"`      // when its next unit comes out, YYYY-MM-DD or ""
	Previous  string   `json:"previous"`  // when its newest unit came out
	Below     int      `json:"below"`     // followed units with a file below the profile's goal
	Copies    int      `json:"copies"`    // files more than one for each unit
	Twin      bool     `json:"twin"`      // another title has its name and year
	Qualities []string `json:"qualities"` // of its files
	Groups    []string `json:"groups"`    // release groups of its files
}

// titleRows adds the numbers of the list to titles.
func (s *Service) titleRows(ctx context.Context, titles []Title) ([]TitleRow, error) {
	out := make([]TitleRow, len(titles))
	at := map[int64]*TitleRow{}
	twins := map[string][]int{}
	for i, t := range titles {
		out[i] = TitleRow{Title: t, Qualities: []string{}, Groups: []string{}}
		at[t.ID] = &out[i]
		key := fmt.Sprint(t.Kind, " ", release.Key(t.Title), " ", t.Year, " ", t.By)
		twins[key] = append(twins[key], i)
	}
	for _, l := range twins {
		for _, i := range l {
			out[i].Twin = len(l) > 1
		}
	}
	e, err := s.env(ctx)
	if err != nil {
		return nil, err
	}
	read := func(query string, scan func(*sql.Rows) error) error {
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	if err := read(`SELECT title_id, count(DISTINCT season) FILTER (WHERE season > 0), coalesce(min(released) FILTER (WHERE released > date('now')), ''), coalesce(max(released) FILTER (WHERE released <= date('now')), '')
		FROM arr_units GROUP BY title_id`, func(r *sql.Rows) error {
		var id int64
		var seasons int
		var next, previous string
		if err := r.Scan(&id, &seasons, &next, &previous); err != nil {
			return err
		}
		if x := at[id]; x != nil {
			x.Seasons, x.Next, x.Previous = seasons, next, previous
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := read(`SELECT f.title_id, f.quality, f.grp, count(DISTINCT f.id), count(u.id) FILTER (WHERE u.monitored = 1) FROM arr_files f LEFT JOIN arr_units u ON u.file_id = f.id GROUP BY f.title_id, f.quality, f.grp`, func(r *sql.Rows) error {
		var id int64
		var quality, group string
		var files, units int
		if err := r.Scan(&id, &quality, &group, &files, &units); err != nil {
			return err
		}
		x := at[id]
		if x == nil {
			return nil
		}
		x.Files += files
		if !slices.Contains(x.Qualities, quality) {
			x.Qualities = append(x.Qualities, quality)
		}
		if group != "" && !slices.Contains(x.Groups, group) {
			x.Groups = append(x.Groups, group)
		}
		if p := e.profile(x.Title); x.Monitored && p.Upgrades && p.step(quality) < p.step(p.Cutoff) {
			x.Below += units
		}
		return nil
	}); err != nil {
		return nil, err
	}
	// A library item with more than one file has versions, and the title it
	// belongs to follows one of them.
	err = read(`WITH many AS MATERIALIZED (SELECT x.item_id, count(*) AS n FROM item_files x JOIN files c ON c.id = x.file_id AND c.missing_at IS NULL GROUP BY x.item_id HAVING n > 1)
		SELECT DISTINCT f.title_id, m.item_id, m.n FROM many m JOIN item_files x ON x.item_id = m.item_id JOIN files c ON c.id = x.file_id
		JOIN arr_files f ON f.node_id = c.node_id AND f.root = c.root AND f.rel = c.rel`, func(r *sql.Rows) error {
		var id, item int64
		var n int
		if err := r.Scan(&id, &item, &n); err != nil {
			return err
		}
		if x := at[id]; x != nil {
			x.Copies += n - 1
		}
		return nil
	})
	return out, err
}

// Filter is a saved way to narrow the list of titles. The web app applies it.
type Filter struct {
	ID    int64        `json:"id"`
	Name  string       `json:"name"`
	Any   bool         `json:"any"` // one rule is enough
	Rules []FilterRule `json:"rules"`
}

// FilterRule compares one field of a title.
type FilterRule struct {
	Field string `json:"field"`
	Is    string `json:"is"` // is, not, has, hasnot, more or less
	Value string `json:"value"`
}

var filters = document[Filter]{kind: "filter", id: func(f *Filter) *int64 { return &f.ID }, check: func(_ context.Context, _ *Service, f *Filter) error {
	if f.Name = strings.TrimSpace(f.Name); f.Name == "" {
		return httpx.BadRequest("Give the filter a name.")
	}
	return checkRules(f.Rules)
}}

func checkRules(l []FilterRule) error {
	if len(l) == 0 {
		return httpx.BadRequest("Add at least one rule.")
	}
	for _, r := range l {
		if r.Field == "" || !slices.Contains([]string{"is", "not", "has", "hasnot", "more", "less"}, r.Is) {
			return httpx.BadRequest("Choose what each rule compares.")
		}
	}
	return nil
}

// AutoTag gives a tag to titles that meet its rules, when their details are read.
type AutoTag struct {
	ID     int64        `json:"id"`
	Tag    string       `json:"tag"`
	Any    bool         `json:"any"`    // one rule is enough
	Remove bool         `json:"remove"` // take the tag away when the rules no longer hold
	Rules  []FilterRule `json:"rules"`
}

var autoTags = document[AutoTag]{kind: "autotag", id: func(a *AutoTag) *int64 { return &a.ID }, check: func(_ context.Context, _ *Service, a *AutoTag) error {
	if a.Tag = strings.ToLower(strings.TrimSpace(a.Tag)); a.Tag == "" || strings.Contains(a.Tag, ",") {
		return httpx.BadRequest("Give one tag, without a comma.")
	}
	for _, r := range a.Rules {
		if _, ok := tagFields[r.Field]; !ok {
			return httpx.BadRequest("A tag can't be given by %q.", r.Field)
		}
	}
	return checkRules(a.Rules)
}}

// tagFields are what automatic tags can look at.
var tagFields = map[string]func(t Title) []string{
	"kind":     func(t Title) []string { return []string{t.Kind} },
	"title":    func(t Title) []string { return []string{t.Info.Title} },
	"genre":    func(t Title) []string { return t.Genres },
	"network":  func(t Title) []string { return []string{t.Network} },
	"language": func(t Title) []string { return []string{t.Language} },
	"status":   func(t Title) []string { return []string{t.Status} },
	"rating":   func(t Title) []string { return []string{t.Rating} },
	"year":     func(t Title) []string { return []string{strconv.Itoa(t.Year)} },
	"score":    func(t Title) []string { return []string{strconv.FormatFloat(t.Score, 'f', 1, 64)} },
	"series":   func(t Title) []string { return []string{t.Series} },
	"root":     func(t Title) []string { return []string{t.Root} },
	"set":      func(t Title) []string { return []string{t.Set} },
}

func (r FilterRule) holds(t Title) bool {
	get := tagFields[r.Field]
	if get == nil {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(r.Value))
	have := get(t)
	some := func(f func(string) bool) bool {
		return slices.ContainsFunc(have, func(x string) bool { return f(strings.ToLower(x)) })
	}
	switch r.Is {
	case "is":
		return some(func(x string) bool { return x == want })
	case "not":
		return !some(func(x string) bool { return x == want })
	case "has":
		return some(func(x string) bool { return strings.Contains(x, want) })
	case "hasnot":
		return !some(func(x string) bool { return strings.Contains(x, want) })
	}
	n, err := strconv.ParseFloat(want, 64)
	return err == nil && some(func(x string) bool {
		v, err := strconv.ParseFloat(x, 64)
		return err == nil && (r.Is == "more" && v > n || r.Is == "less" && v < n)
	})
}

func (a AutoTag) holds(t Title) bool {
	for _, r := range a.Rules {
		if r.holds(t) == a.Any {
			return a.Any
		}
	}
	return !a.Any
}

// autoTag returns the tags a title has after the automatic ones.
func autoTag(all []AutoTag, t Title) []string {
	tags := slices.Clone(t.Tags)
	for _, a := range all {
		has := slices.Contains(tags, a.Tag)
		switch on := a.holds(t); {
		case on && !has:
			tags = append(tags, a.Tag)
		case !on && has && a.Remove:
			tags = slices.DeleteFunc(tags, func(x string) bool { return x == a.Tag })
		}
	}
	return tags
}

// tagAll runs the automatic tags over titles.
func (s *Service) tagAll(ctx context.Context, titles []Title) error {
	all, err := autoTags.list(ctx, s.db)
	if err != nil || len(all) == 0 {
		return err
	}
	for _, t := range titles {
		if tags := autoTag(all, t); !slices.Equal(tags, t.Tags) {
			if _, err := s.db.ExecContext(ctx, `UPDATE arr_titles SET tags = ? WHERE id = ?`, toJSON(list(tags)), t.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// TagUse says where a tag is used.
type TagUse struct {
	Tag    string `json:"tag"`
	Titles int    `json:"titles"`
	Other  int    `json:"other"` // sources, delays, rules, lists and so on
}

// TagEdit renames a tag everywhere. An empty name takes it away.
type TagEdit struct {
	Tag string `json:"tag"`
	To  string `json:"to"`
}

func (s *Service) tagUses(ctx context.Context) ([]TagUse, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tag, sum(title), sum(1 - title) FROM (
		SELECT j.value AS tag, 1 AS title FROM arr_titles t, json_each(t.tags) j UNION ALL SELECT j.value, 0 FROM arr_config c, json_each(c.data, '$.tags') j)
		GROUP BY tag ORDER BY tag`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TagUse{}
	for rows.Next() {
		var x TagUse
		if err := rows.Scan(&x.Tag, &x.Titles, &x.Other); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Service) renameTag(ctx context.Context, in TagEdit) error {
	to := strings.ToLower(strings.TrimSpace(in.To))
	if strings.Contains(to, ",") {
		return httpx.BadRequest("Give one tag, without a comma.")
	}
	if to == "" { // a source or a rule without tags would apply to everything
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_config c WHERE json_array_length(c.data, '$.tags') = 1 AND json_extract(c.data, '$.tags[0]') = ?`, in.Tag).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return httpx.Conflict("%d sources, delays or rules only work for this tag, and would work for everything without it. Change those first.", n)
		}
	}
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		const swap = `(SELECT json_group_array(v) FROM (SELECT DISTINCT CASE WHEN value = ?1 THEN ?2 ELSE value END AS v FROM json_each(%s) WHERE value <> ?1 OR ?2 <> ''))`
		if _, err := tx.ExecContext(ctx, `UPDATE arr_titles SET tags = `+fmt.Sprintf(swap, `tags`)+` WHERE EXISTS (SELECT 1 FROM json_each(tags) WHERE value = ?1)`, in.Tag, to); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE arr_config SET data = json_set(data, '$.tags', json(`+fmt.Sprintf(swap, `data, '$.tags'`)+`)) WHERE EXISTS (SELECT 1 FROM json_each(data, '$.tags') WHERE value = ?1)`, in.Tag, to)
		return err
	})
}

// Bulk does one thing to many titles.
type Bulk struct {
	IDs []int64 `json:"ids"`
	// Do is refresh, search, follow or delete.
	Do string `json:"do"`
	// Monitor picks the units to follow, as for a new title, or have for those with a file.
	Monitor string `json:"monitor"`
	Files   bool   `json:"files"` // also move the files to the recycle bin
	Again   bool   `json:"again"` // lists may add deleted titles again
}

func (s *Service) bulk(ctx context.Context, u auth.User, in Bulk) error {
	titles, err := s.titles(ctx, u, `t.id IN (SELECT value FROM json_each(?))`, toJSON(list(in.IDs)))
	if err != nil {
		return err
	}
	if len(titles) == 0 {
		return httpx.BadRequest("Choose at least one title.")
	}
	switch in.Do {
	case "refresh":
		for _, t := range titles {
			if err := s.jobs.Add(ctx, "arr.refresh", fmt.Sprint(t.ID, " scan"), refreshPayload{t.ID, true}); err != nil {
				return err
			}
		}
		return nil
	case "search":
		for _, t := range titles {
			if err := s.QueueSearch(ctx, t.ID, nil); err != nil {
				return err
			}
		}
		return nil
	case "follow":
		if !slices.Contains([]string{"all", "missing", "have", "future", "first", "latest", "pilot", "none"}, in.Monitor) {
			return httpx.BadRequest("Choose what to follow.")
		}
		if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
			for _, t := range titles {
				units, err := s.unitsBare(ctx, tx, t.ID)
				if err != nil {
					return err
				}
				follow(units, in.Monitor)
				for _, x := range units {
					if _, err := tx.ExecContext(ctx, `UPDATE arr_units SET monitored = ? WHERE id = ?`, x.Monitored, x.ID); err != nil {
						return err
					}
				}
				if _, err := tx.ExecContext(ctx, `UPDATE arr_titles SET monitored = ? WHERE id = ?`, in.Monitor != "none", t.ID); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		s.changed("arr.titles")
		return nil
	case "delete":
		for _, t := range titles {
			if err := s.deleteTitle(ctx, t, in.Files, "You deleted it."); err != nil {
				return err
			}
			if in.Again {
				if err := s.include(ctx, t); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return httpx.BadRequest("Choose what to do with the titles.")
}

// include lets lists add a deleted title again.
func (s *Service) include(ctx context.Context, t Title) error {
	for source, value := range t.IDs {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_excluded WHERE kind = ? AND source = ? AND value = ?`, t.Kind, source, value); err != nil {
			return err
		}
	}
	return nil
}

// MatchInput says what a title really is.
type MatchInput struct {
	IDs map[string]string `json:"ids"`
}

// match makes a title another one, for when the wrong one was picked. Its files
// stay where they are and keep their seasons and numbers.
func (s *Service) match(ctx context.Context, t Title, ids map[string]string) error {
	k, ok := kindOf(t.Kind)
	if !ok {
		return httpx.BadRequest("That kind of title is switched off.")
	}
	info, units, err := k.Fetch(ctx, s, ids)
	if err != nil {
		return err
	}
	s.adding.Lock()
	defer s.adding.Unlock()
	if other, err := s.byID(ctx, k.ID, info.IDs); err == nil && other.ID != t.ID {
		return httpx.Conflict("%s is already on the list.", other.Title)
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	old := t.Title
	t.Info, t.RefreshedAt = info, db.Now()
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM arr_title_ids WHERE title_id = ?`, t.ID); err != nil {
			return err
		}
		// Units of a studio or artist are not the same ones with the same number.
		keep := map[string]bool{}
		for _, u := range units {
			keep[fmt.Sprint(u.Season, " ", u.Number)] = !k.ByName
		}
		have, err := s.unitsBare(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		for _, u := range have {
			if !keep[fmt.Sprint(u.Season, " ", u.Number)] {
				if _, err := tx.ExecContext(ctx, `DELETE FROM arr_units WHERE id = ?`, u.ID); err != nil {
					return err
				}
			}
		}
		// The files of those are still on the disk, and are linked again below.
		if _, err := tx.ExecContext(ctx, `DELETE FROM arr_files WHERE title_id = ?1 AND NOT EXISTS (SELECT 1 FROM arr_units u WHERE u.file_id = arr_files.id)`, t.ID); err != nil {
			return err
		}
		if err := s.saveTitle(ctx, tx, &t); err != nil {
			return err
		}
		if err := s.saveUnits(ctx, tx, k, t, units, false); err != nil {
			return err
		}
		return s.note(ctx, tx, "matched", t, nil, t.Title, map[string]any{"reason": "It was " + old + " before."})
	}); err != nil {
		return err
	}
	if err := s.adopt(ctx, t.LibraryID, t.ID); err != nil {
		return err
	}
	s.changed("arr.titles")
	return nil
}

// FileEdit corrects what is known about files. What is left out stays.
type FileEdit struct {
	IDs       []int64   `json:"ids"`
	Quality   *string   `json:"quality"`
	Proper    *bool     `json:"proper"`
	Languages *[]string `json:"languages"`
	Group     *string   `json:"group"`
	Edition   *string   `json:"edition"`
}

// FileUnits says which units each file holds.
type FileUnits struct {
	Files []FilePlace `json:"files"`
}

// FilePlace is the units of one file.
type FilePlace struct {
	ID    int64   `json:"id"`
	Units []int64 `json:"units"`
}

// FileIDs names files.
type FileIDs struct {
	IDs []int64 `json:"ids"`
}

// fileList reads files the user may change, with their titles.
func (s *Service) fileList(ctx context.Context, u auth.User, ids []int64) ([]File, map[int64]Title, error) {
	titles, err := s.titles(ctx, u, `t.id IN (SELECT title_id FROM arr_files WHERE id IN (SELECT value FROM json_each(?)))`, toJSON(list(ids)))
	if err != nil {
		return nil, nil, err
	}
	by := map[int64]Title{}
	out := []File{}
	for _, t := range titles {
		by[t.ID] = t
		l, err := s.files(ctx, t)
		if err != nil {
			return nil, nil, err
		}
		for _, f := range l {
			if slices.Contains(ids, f.ID) {
				out = append(out, f)
			}
		}
	}
	if len(out) == 0 {
		return nil, nil, httpx.NotFound("Those files were not found.")
	}
	return out, by, nil
}

func (s *Service) editFiles(ctx context.Context, u auth.User, in FileEdit) error {
	files, titles, err := s.fileList(ctx, u, in.IDs)
	if err != nil {
		return err
	}
	for i := range files {
		f := &files[i]
		k, _ := kindOf(titles[f.TitleID].Kind)
		if in.Quality != nil {
			if !slices.ContainsFunc(k.Qualities, func(q release.Quality) bool { return q.Name == *in.Quality }) {
				return httpx.BadRequest("%q is not a quality.", *in.Quality)
			}
			f.Quality = *in.Quality
		}
		if in.Proper != nil {
			f.Revision = 1
			if *in.Proper {
				f.Revision = 2
			}
		}
		if in.Languages != nil {
			f.Languages = list(*in.Languages)
		}
		if in.Group != nil {
			f.Group = strings.TrimSpace(*in.Group)
		}
		if in.Edition != nil {
			f.Edition = strings.TrimSpace(*in.Edition)
		}
	}
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, f := range files {
			if _, err := tx.ExecContext(ctx, `UPDATE arr_files SET quality = ?, revision = ?, languages = ?, grp = ?, edition = ? WHERE id = ?`, f.Quality, f.Revision, toJSON(f.Languages), f.Group, f.Edition, f.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.changed("arr.titles")
	return nil
}

// placeFiles links files to other units of their title. Several can change
// places at once.
func (s *Service) placeFiles(ctx context.Context, u auth.User, in FileUnits) error {
	ids := []int64{}
	for _, p := range in.Files {
		ids = append(ids, p.ID)
	}
	files, _, err := s.fileList(ctx, u, ids)
	if err != nil {
		return err
	}
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, f := range files {
			if _, err := tx.ExecContext(ctx, `UPDATE arr_units SET file_id = NULL WHERE file_id = ?`, f.ID); err != nil {
				return err
			}
		}
		for _, p := range in.Files {
			i := slices.IndexFunc(files, func(f File) bool { return f.ID == p.ID })
			if i < 0 {
				return httpx.NotFound("That file was not found.")
			}
			if len(p.Units) == 0 {
				return httpx.BadRequest("Choose what %s is.", filepath.Base(files[i].Rel))
			}
			for _, id := range p.Units {
				res, err := tx.ExecContext(ctx, `UPDATE arr_units SET file_id = ? WHERE id = ? AND title_id = ? AND file_id IS NULL`, p.ID, id, files[i].TitleID)
				if err != nil {
					return err
				}
				if n, err := res.RowsAffected(); err != nil || n == 0 {
					return errors.Join(err, httpx.Conflict("Another file is already there. Change that one too, or delete it first."))
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.changed("arr.titles")
	return nil
}

// deleteFiles moves files to the recycle bin and stops following their units.
func (s *Service) deleteFiles(ctx context.Context, u auth.User, ids []int64) error {
	files, titles, err := s.fileList(ctx, u, ids)
	if err != nil {
		return err
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	libs := map[int64]bool{}
	for _, f := range files {
		t := titles[f.TitleID]
		units, err := s.Units(ctx, t)
		if err != nil {
			return err
		}
		if err := s.discard(ctx, conf, t, f, units, "You deleted it"); err != nil {
			return httpx.BadRequest("%s", sentence(err))
		}
		mine := slices.DeleteFunc(units, func(u Unit) bool { return u.FileID == nil || *u.FileID != f.ID })
		if _, err := s.db.ExecContext(ctx, `UPDATE arr_units SET monitored = 0 WHERE id IN (SELECT value FROM json_each(?))`, toJSON(unitIDs(mine))); err != nil {
			return err
		}
		if err := s.note(ctx, s.db, "deleted", t, mine, filepath.Base(f.Rel), map[string]any{"reason": "You deleted it."}); err != nil {
			return err
		}
		libs[t.LibraryID] = true
	}
	s.changed("arr.titles")
	for id := range libs {
		if err := s.scan(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// Loose is a title in a library that is not followed.
type Loose struct {
	ID        int64             `json:"id"` // library item
	Kind      string            `json:"kind"`
	LibraryID int64             `json:"libraryId"`
	Title     string            `json:"title"`
	Year      int               `json:"year"`
	IDs       map[string]string `json:"ids"`
	Matched   bool              `json:"matched"` // its ids say what it is
	Files     int               `json:"files"`
	Size      int64             `json:"size"`
	Root      string            `json:"root"`
	Path      string            `json:"path"`    // of one file, below the root
	TitleID   int64             `json:"titleId"` // a followed title that is the same. This is then a copy of it
	AddedAt   int64             `json:"addedAt"`
}

// sources are the ids that tell what a title of a kind is, best first.
func sources(kind string) []string {
	switch kind {
	case "movies":
		return []string{"tmdb", "imdb"}
	case "tv":
		return []string{"tmdb", "tvdb", "tvmaze", "imdb"}
	case "anime":
		return []string{"anilist", "mal"}
	}
	return nil // only a person can tell
}

func identified(kind string, ids map[string]string) bool {
	return slices.ContainsFunc(sources(kind), func(x string) bool { return ids[x] != "" })
}

// loose lists what is in the libraries and not followed.
func (s *Service) loose(ctx context.Context, u auth.User, kind string, only []int64) ([]Loose, error) {
	var ids []string
	for _, k := range kinds {
		if (kind == "" || k.ID == kind) && s.shows(ctx, k) {
			ids = append(ids, k.ID)
		}
	}
	filter, args := u.LibraryFilter("c.library_id")
	rows, err := s.db.QueryContext(ctx, `WITH `+adoptedFiles+`, found AS (
		SELECT coalesce(g.id, p.id, i.id) AS top, c.size, c.root, c.rel, EXISTS (SELECT 1 FROM taken a WHERE a.node_id = c.node_id AND a.root = c.root AND a.rel = c.rel) AS used
		FROM files c JOIN libraries l ON l.id = c.library_id JOIN item_files x ON x.file_id = c.id JOIN items i ON i.id = x.item_id LEFT JOIN items p ON p.id = i.parent_id LEFT JOIN items g ON g.id = p.parent_id
		WHERE c.missing_at IS NULL AND l.kind IN (SELECT value FROM json_each(?)) AND `+filter+`)
		SELECT t.id, l.kind, t.library_id, t.title, t.year, t.added_at, count(*), sum(f.size), min(f.root), min(f.rel),
			coalesce((SELECT json_group_object(e.source, e.value) FROM item_external_ids e WHERE e.item_id = t.id), '{}'),
			coalesce((SELECT a.title_id FROM item_external_ids e JOIN arr_title_ids a ON a.kind = l.kind AND a.source = e.source AND a.value = e.value WHERE e.item_id = t.id LIMIT 1), 0)
		FROM found f JOIN items t ON t.id = f.top JOIN libraries l ON l.id = t.library_id
		WHERE ? = 0 OR t.id IN (SELECT value FROM json_each(?))
		GROUP BY t.id HAVING max(f.used) = 0 ORDER BY t.sort_title, t.year LIMIT 20000`, append(append([]any{toJSON(list(ids))}, args...), len(only), toJSON(list(only)))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Loose{}
	for rows.Next() {
		var x Loose
		var raw string
		if err := rows.Scan(&x.ID, &x.Kind, &x.LibraryID, &x.Title, &x.Year, &x.AddedAt, &x.Files, &x.Size, &x.Root, &x.Path, &raw, &x.TitleID); err != nil {
			return nil, err
		}
		if x.IDs, err = decode[map[string]string](raw); err != nil {
			return nil, err
		}
		x.Matched = identified(x.Kind, x.IDs)
		out = append(out, x)
	}
	return out, rows.Err()
}

// FollowItems starts following things that are already in a library.
type FollowItems struct {
	Items     []FollowItem `json:"items"`
	ProfileID int64        `json:"profileId"` // 0 takes the first one
	Monitor   string       `json:"monitor"`
	Tags      []string     `json:"tags"`
	Search    bool         `json:"search"`
}

// FollowItem is a library item, and what it is when a person picked that.
type FollowItem struct {
	ID  int64             `json:"id"`
	IDs map[string]string `json:"ids"`
}

type followPayload struct {
	Titles []NewTitle `json:"titles"`
}

// followItems queues the follow of library items.
func (s *Service) followItems(ctx context.Context, u auth.User, in FollowItems) error {
	ids, picked := []int64{}, map[int64]map[string]string{}
	for _, x := range in.Items {
		ids = append(ids, x.ID)
		picked[x.ID] = x.IDs
	}
	if len(ids) == 0 {
		return httpx.BadRequest("Choose at least one title.")
	}
	all, err := s.loose(ctx, u, "", ids)
	if err != nil {
		return err
	}
	p := followPayload{}
	for _, x := range all {
		n := NewTitle{Kind: x.Kind, IDs: picked[x.ID], LibraryID: x.LibraryID, Root: x.Root, Monitor: in.Monitor, Tags: in.Tags, Search: in.Search}
		if len(n.IDs) == 0 {
			if n.IDs = x.IDs; !x.Matched {
				return httpx.BadRequest("Choose what %s is first.", x.Title)
			}
		}
		if in.ProfileID != 0 {
			if prof, err := profiles.get(ctx, s.db, in.ProfileID); err != nil {
				return missing(err, "profile")
			} else if prof.Kind == x.Kind {
				n.ProfileID = prof.ID
			}
		}
		p.Titles = append(p.Titles, n)
	}
	if len(p.Titles) == 0 {
		return httpx.NotFound("Those are followed already.")
	}
	return s.jobs.Add(ctx, "arr.follow", fmt.Sprint(time.Now().UnixNano()), p)
}

func (s *Service) runFollow(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p followPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	done, bad := 0, 0
	var last error
	for i, n := range p.Titles {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		report(float64(i)/float64(len(p.Titles)), fmt.Sprintf("Following %d of %d", i+1, len(p.Titles)))
		if _, _, err := s.target(ctx, everyone, n.Kind, n.LibraryID, n.Root); err != nil {
			n.Root = "" // it is on another computer, so new files go to the first folder here
		}
		_, err := s.Add(ctx, everyone, n)
		var known *httpx.Error
		if errors.As(err, &known) && known.Status == http.StatusConflict {
			continue // the same title twice
		}
		if err != nil {
			if private(n.Kind) { // admins who are not allowed see the job list
				err = errors.New("the details could not be read")
			}
			bad, last = bad+1, err
			continue
		}
		done++
	}
	report(1, fmt.Sprintf("Following %d titles", done))
	if bad > 0 {
		return fmt.Errorf("%d of %d titles could not be followed. The last problem was: %w", bad, len(p.Titles), last)
	}
	return nil
}

// Collection is a movie collection with at least one followed movie.
type Collection struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Titles []int64 `json:"titles"` // followed ones
	Have   int     `json:"have"`   // of those, how many are on disk
	Poster string  `json:"poster"`
	ListID int64   `json:"listId"` // the list that adds its new movies, or 0
}

// CollectionPart is one movie of a collection.
type CollectionPart struct {
	Info
	TitleID int64 `json:"titleId"` // 0 when it is not followed
	Have    bool  `json:"have"`
}

func (s *Service) collections(ctx context.Context, u auth.User) ([]Collection, error) {
	titles, err := s.titles(ctx, u, `t.kind = 'movies' AND json_extract(t.info, '$.setId') <> ''`)
	if err != nil {
		return nil, err
	}
	watch, err := lists.list(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := []Collection{}
	for _, t := range titles {
		i := slices.IndexFunc(out, func(c Collection) bool { return c.ID == t.SetID })
		if i < 0 {
			c := Collection{ID: t.SetID, Name: t.Set, Poster: t.Poster}
			for _, l := range watch {
				if l.Source == "tmdb" && l.Enabled && strings.HasSuffix(l.Address, "collection/"+t.SetID) {
					c.ListID = l.ID
				}
			}
			out, i = append(out, c), len(out)
		}
		out[i].Titles = append(out[i].Titles, t.ID)
		if t.Have > 0 {
			out[i].Have++
		}
	}
	slices.SortFunc(out, func(a, b Collection) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

func (s *Service) collection(ctx context.Context, u auth.User, id string) ([]CollectionPart, error) {
	t, err := s.needTMDB(ctx)
	if err != nil {
		return nil, err
	}
	l, _, err := t.List(ctx, "/collection/"+id, nil, false)
	if err != nil {
		return nil, err
	}
	mine, err := s.titles(ctx, u, `t.kind = 'movies'`)
	if err != nil {
		return nil, err
	}
	out := []CollectionPart{}
	for _, x := range l {
		p := CollectionPart{Info: toInfo(x)}
		if i := slices.IndexFunc(mine, func(f Title) bool { return f.IDs["tmdb"] == p.IDs["tmdb"] }); i >= 0 {
			p.TitleID, p.Have = mine[i].ID, mine[i].Have > 0
		}
		out = append(out, p)
	}
	slices.SortStableFunc(out, func(a, b CollectionPart) int { return a.Year - b.Year })
	return out, nil
}

// FormatImport holds custom formats exported by Sonarr or Radarr, or by us.
type FormatImport struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// importFormats reads exported custom formats and adds them.
func (s *Service) importFormats(ctx context.Context, in FormatImport) ([]string, error) {
	k, ok := kindOf(in.Kind)
	if !ok {
		return nil, httpx.BadRequest("Choose what the formats are for.")
	}
	text := strings.TrimSpace(in.Text)
	if !strings.HasPrefix(text, "[") {
		text = "[" + text + "]"
	}
	var raws []json.RawMessage
	if err := json.Unmarshal([]byte(text), &raws); err != nil || len(raws) == 0 {
		return nil, httpx.BadRequest("That is not an exported custom format.")
	}
	from := theirs[k.ID]
	if from == "" {
		from = "radarr"
	}
	names := []string{}
	for _, raw := range raws {
		var f Format
		if err := json.Unmarshal(raw, &f); err != nil || len(f.Conditions) == 0 {
			var x theirFormat
			if err := json.Unmarshal(raw, &x); err != nil || x.Name == "" {
				return nil, httpx.BadRequest("That is not an exported custom format.")
			}
			if f, ok = x.format(from); !ok {
				return nil, httpx.BadRequest("%s uses a condition that is not supported here.", x.Name)
			}
		}
		f.ID, f.Guide = 0, ""
		name, err := s.saveFormat(ctx, k, f)
		if err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, nil
}
