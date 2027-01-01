package library

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// Rule is one condition on a title, such as genre is Comedy.
type Rule struct {
	Field string `json:"field"`
	Op    string `json:"op"` // see ops; not_ in front of one turns it round
	Value string `json:"value"`
}

// Rules are conditions that must all match, or with Any at least one.
type Rules struct {
	Any   bool   `json:"any,omitempty"`
	Rules []Rule `json:"rules"`
}

// Query chooses and orders titles. A list that fills itself is a stored Query.
type Query struct {
	Library int    `json:"library,omitempty"` // 0 looks in all of them
	Kind    string `json:"kind,omitempty"`    // or in those of one kind, such as music
	Type    string `json:"type,omitempty"`    // season, episode and so on, empty for the top level
	Rules
	Sort  string `json:"sort,omitempty"`
	Order string `json:"order,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// Field is something titles can be filtered by.
type Field struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Type is text, tag (one of a set of values), number, date or yesno.
	Type string `json:"type"`
	Unit string `json:"unit,omitempty"`
	// Values are the only choices, when they are fixed. Otherwise a tag's values
	// come from /api/items/values.
	Values []string `json:"values,omitempty"`

	// Kinds of library it is for, or empty for every kind.
	Kinds []string `json:"-"`
	// SQL is an expression on the items table i and libraries table l. {user}
	// stands for the id of the person. For yesno it is a condition.
	SQL string `json:"-"`

	// For values that an item has many of: source is what to look through, on is
	// the condition that ties it to i, and SQL then reads from source.
	source, on string
	// list finds the values faster than going through every item.
	list  string
	admin bool
	day   bool // the date is text, YYYY-MM-DD
	build func(u auth.User) (string, []any)
}

var ops = map[string][]string{
	"text":   {"contains", "not_contains", "is", "not_is", "begins", "ends"},
	"tag":    {"is", "not_is"},
	"number": {"is", "not_is", "more", "less"},
	"date":   {"after", "before", "last", "not_last"}, // last is a number of days
	"yesno":  {"is"},
}

// family is an item with those above it and its children, for what is stored on
// a show or an album but asked about an episode, a song or an artist.
const family = `(SELECT i.id UNION ALL SELECT i.parent_id UNION ALL SELECT up.parent_id FROM items up WHERE up.id = i.parent_id UNION ALL SELECT dn.id FROM items dn WHERE dn.parent_id = i.id)`

func tagged(id, name, kind string, kinds ...string) Field {
	return Field{ID: id, Name: name, Type: "tag", Kinds: kinds, SQL: "g.value", source: "item_tags g", on: "g.kind = '" + kind + "' AND g.item_id IN " + family}
}

func played(id, name, role string) Field {
	return Field{ID: id, Name: name, Type: "tag", Kinds: watched, SQL: "n.name", source: "item_people g JOIN people n ON n.id = g.person_id", on: "g.role = '" + role + "' AND g.item_id IN " + family}
}

const ofFile = "item_files x JOIN files f ON f.id = x.file_id"

func inFile(f Field) Field {
	f.source, f.on = ofFile, "x.item_id IN ("+below+") AND f.missing_at IS NULL"
	if f.Type == "tag" && f.Values == nil {
		f.list = "SELECT DISTINCT " + f.SQL + " FROM files f WHERE f.missing_at IS NULL"
	}
	return f
}

// inTrack is for the sound and subtitle tracks of a file.
func inTrack(f Field, tracks string) Field {
	each := " JOIN json_each(f.probe, '$." + tracks + "') a"
	f.source, f.on = ofFile+each, "x.item_id IN ("+below+") AND f.missing_at IS NULL"
	f.list = "SELECT DISTINCT " + f.SQL + " FROM files f" + each + " WHERE f.missing_at IS NULL"
	return f
}

// Kinds of library by what is in them.
var (
	watched = []string{"movies", "tv", "anime", "adult"}
	seenOr  = append([]string{"music"}, watched...)
)

const (
	sizes    = "(SELECT sum(f.size) FROM " + ofFile + " WHERE x.item_id IN (" + below + ") AND f.missing_at IS NULL)"
	rates    = "(SELECT max(json_extract(f.probe, '$.bitrate')) FROM " + ofFile + " WHERE x.item_id IN (" + below + ") AND f.missing_at IS NULL)"
	widths   = "(SELECT max(max(json_extract(f.probe, '$.video.width'), json_extract(f.probe, '$.video.height') * 16 / 9)) FROM " + ofFile + " WHERE x.item_id IN (" + below + ") AND f.missing_at IS NULL)"
	plays    = "coalesce((SELECT sum(w.plays) FROM progress w WHERE w.user_id = {user} AND w.item_id IN (" + below + ")), 0)"
	lastPlay = "(SELECT max(w.updated_at) FROM progress w WHERE w.user_id = {user} AND w.item_id IN (" + below + "))"
	ownScore = "coalesce((SELECT w.rating FROM watching_ratings w WHERE w.user_id = {user} AND w.item_id = i.id), 0)"
	started  = `(EXISTS (SELECT 1 FROM progress w WHERE w.user_id = {user} AND w.position > 0 AND w.completed = 0 AND w.item_id IN (` + below + `))
		OR i.playable = 0 AND EXISTS (SELECT 1 FROM progress w WHERE w.user_id = {user} AND w.completed = 1 AND w.item_id IN (` + below + `)) AND ` + unwatched + `)`
	hasPoster = "(EXISTS (SELECT 1 FROM item_images p WHERE p.item_id = i.id AND p.kind = 'poster') OR EXISTS (SELECT 1 FROM item_pictures p WHERE p.item_id = i.id AND p.kind = 'poster'))"
	// Episodes and songs are matched when their show or album is.
	matchedTo = `EXISTS (SELECT 1 FROM item_external_ids e WHERE e.item_id = CASE WHEN i.type IN ('season','track') THEN i.parent_id
		WHEN i.type = 'episode' THEN (SELECT up.parent_id FROM items up WHERE up.id = i.parent_id) ELSE i.id END)`
)

var fields = []Field{
	{ID: "title", Name: "Title", Type: "text", SQL: "i.title"},
	{ID: "letter", Name: "First letter", Type: "tag", SQL: "CASE WHEN upper(substr(i.sort_title, 1, 1)) BETWEEN 'A' AND 'Z' THEN upper(substr(i.sort_title, 1, 1)) ELSE '#' END"},
	tagged("genre", "Genre", "genre"),
	{ID: "year", Name: "Year", Type: "number", SQL: "nullif(i.year, 0)"},
	{ID: "decade", Name: "Decade", Type: "tag", SQL: "CASE WHEN i.year > 0 THEN (i.year / 10 * 10) || 's' END"},
	{ID: "unwatched", Name: "Unwatched", Type: "yesno", Kinds: watched, SQL: unwatched},
	{ID: "unplayed", Name: "Never played", Type: "yesno", Kinds: []string{"music"}, SQL: plays + " = 0"},
	{ID: "started", Name: "In progress", Type: "yesno", Kinds: watched, SQL: started},
	{ID: "unmatched", Name: "Not matched", Type: "yesno", Kinds: append([]string{"games"}, seenOr...), SQL: "NOT " + matchedTo},
	{ID: "duplicate", Name: "Duplicate", Type: "yesno", build: duplicated},
	{ID: "rating", Name: "Content rating", Type: "tag", Kinds: watched, SQL: "nullif(i.rating, '')"},
	tagged("studio", "Studio or network", "studio", watched...),
	played("actor", "Actor", "actor"),
	played("director", "Director", "director"),
	played("writer", "Writer", "writer"),
	played("producer", "Producer", "producer"),
	tagged("country", "Country", "country", watched...),
	{ID: "collection", Name: "Series or collection", Type: "tag", SQL: "c.name", source: "collection_items g JOIN collections c ON c.id = g.collection_id",
		on: "c.kind = 'collection' AND c.owner_id IS NULL AND g.item_id IN " + family},
	tagged("tag", "Your tag", "tag"),
	{ID: "myrating", Name: "Your rating", Type: "number", Unit: "of 10", SQL: ownScore},
	{ID: "released", Name: "Release date", Type: "date", SQL: "nullif(i.released, '')", day: true},
	{ID: "added", Name: "Date added", Type: "date", SQL: "i.added_at"},
	{ID: "played", Name: "Last played", Type: "date", Kinds: seenOr, SQL: lastPlay},
	{ID: "plays", Name: "Times played", Type: "number", Kinds: seenOr, SQL: plays},
	{ID: "duration", Name: "Length", Type: "number", Unit: "minutes", Kinds: seenOr, SQL: "i.duration_ms / 60000"},
	inFile(Field{ID: "resolution", Name: "Resolution", Type: "tag", Kinds: watched, Values: []string{"4K", "1080p", "720p", "SD"},
		SQL: "CASE WHEN " + qualities["4k"] + " THEN '4K' WHEN " + qualities["1080"] + " THEN '1080p' WHEN " + qualities["720"] + " THEN '720p' WHEN " + qualities["sd"] + " THEN 'SD' END"}),
	inFile(Field{ID: "hdr", Name: "HDR", Type: "yesno", Kinds: watched, SQL: "json_extract(f.probe, '$.video.hdr') = 1"}),
	inFile(Field{ID: "video", Name: "Video format", Type: "tag", Kinds: watched, SQL: "json_extract(f.probe, '$.video.codec')"}),
	inTrack(Field{ID: "audio", Name: "Audio format", Type: "tag", Kinds: seenOr, SQL: "json_extract(a.value, '$.codec')"}, "audio"),
	inTrack(Field{ID: "channels", Name: "Audio channels", Type: "number", Kinds: seenOr, SQL: "json_extract(a.value, '$.channels')"}, "audio"),
	inTrack(Field{ID: "language", Name: "Audio language", Type: "tag", Kinds: watched, SQL: "nullif(json_extract(a.value, '$.language'), '')"}, "audio"),
	inTrack(Field{ID: "subtitles", Name: "Subtitle language", Type: "tag", Kinds: watched, SQL: "nullif(json_extract(a.value, '$.language'), '')"}, "subtitles"),
	{ID: "size", Name: "File size", Type: "number", Unit: "MB", SQL: sizes + " / 1000000"},
	{ID: "bitrate", Name: "Bitrate", Type: "number", Unit: "kbps", Kinds: seenOr, SQL: rates + " / 1000"},
	inFile(Field{ID: "file", Name: "File or folder name", Type: "text", SQL: "f.rel", admin: true}),
	{ID: "noposter", Name: "No picture", Type: "yesno", SQL: "NOT " + hasPoster},
	{ID: "nooverview", Name: "No description", Type: "yesno", Kinds: append([]string{"games", "books", "audiobooks"}, watched...), SQL: "i.overview = ''"},
}

// duplicated finds titles with several versions, and those listed twice.
func duplicated(u auth.User) (string, []any) {
	see, args := u.LibraryFilter("d.library_id")
	from := " FROM items d JOIN libraries dl ON dl.id = d.library_id"
	where := " WHERE d.available = 1 AND d.type NOT IN ('season','photo') AND " + see
	// Songs and episodes are only compared inside their album or season, games on
	// one platform, and books by one author.
	group := ` GROUP BY dl.kind, d.type, d.sort_title, d.year, coalesce(d.parent_id, 0), coalesce(json_extract(d.extra, '$.platform'), ''),
		coalesce((SELECT m.author FROM books_meta m WHERE m.item_id = d.id), '') HAVING count(*) > 1`
	return `(i.playable = 1 AND l.kind NOT IN ('audiobooks','games','photos') AND (SELECT count(*) FROM item_files x JOIN files f ON f.id = x.file_id WHERE x.item_id = i.id AND f.missing_at IS NULL) > 1
		OR i.id IN (SELECT j.value FROM (SELECT json_group_array(d.id) AS list` + from + where + group + `) t, json_each(t.list) j)
		OR i.parent_id IS NULL AND i.id IN (SELECT j.value FROM (SELECT json_group_array(d.id) AS list` + from + ` JOIN item_external_ids e ON e.item_id = d.id` + where + ` AND d.parent_id IS NULL
			GROUP BY dl.kind, d.type, e.source, e.value HAVING count(*) > 1) t, json_each(t.list) j))`, append(slices.Clone(args), args...)
}

// AddFields lets a module offer more to filter by. Call it while setting up.
func (s *Service) AddFields(more ...Field) { s.fields = append(s.fields, more...) }

func (s *Service) allFields() []Field { return append(slices.Clone(fields), s.fields...) }

func (f Field) suits(kind string) bool {
	return kind == "" || len(f.Kinds) == 0 || slices.Contains(f.Kinds, kind)
}

func (s *Service) field(u auth.User, id string) (Field, error) {
	all := s.allFields()
	i := slices.IndexFunc(all, func(f Field) bool { return f.ID == id && (!f.admin || u.Admin()) })
	if i < 0 {
		return Field{}, httpx.BadRequest("There is no filter called %q.", id)
	}
	return all[i], nil
}

func forUser(sql string, u auth.User) string {
	return strings.ReplaceAll(sql, "{user}", strconv.FormatInt(u.ID, 10))
}

func escape(t string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(t)
}

// compare turns one rule into SQL on the field's value.
func (f Field) compare(op, value string) (string, any, error) {
	switch f.Type {
	case "text":
		switch op {
		case "contains":
			return f.SQL + ` LIKE ? ESCAPE '\'`, "%" + escape(value) + "%", nil
		case "begins":
			return f.SQL + ` LIKE ? ESCAPE '\'`, escape(value) + "%", nil
		case "ends":
			return f.SQL + ` LIKE ? ESCAPE '\'`, "%" + escape(value), nil
		}
		return f.SQL + " = ? COLLATE NOCASE", value, nil
	case "tag":
		return f.SQL + " = ? COLLATE NOCASE", value, nil
	case "number":
		n, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return "", nil, httpx.BadRequest("%s needs a number.", f.Name)
		}
		return f.SQL + map[string]string{"is": " = ?", "more": " > ?", "less": " < ?"}[op], n, nil
	}
	// A date.
	var at time.Time
	if op == "last" {
		days, err := strconv.Atoi(value)
		if err != nil || days < 1 || days > 36500 {
			return "", nil, httpx.BadRequest("%s needs a number of days.", f.Name)
		}
		at = time.Now().AddDate(0, 0, -days)
	} else {
		var err error
		if at, err = time.Parse(time.DateOnly, value); err != nil {
			return "", nil, httpx.BadRequest("%s needs a date such as 2024-05-31.", f.Name)
		}
		if op == "after" {
			at = at.AddDate(0, 0, 1)
		}
	}
	sign := " >= ?"
	if op == "before" {
		sign = " < ?"
	}
	if f.day {
		return f.SQL + sign, at.Format(time.DateOnly), nil
	}
	return f.SQL + sign, at.UnixMilli(), nil
}

func (s *Service) condition(u auth.User, r Rule) (string, []any, error) {
	f, err := s.field(u, r.Field)
	if err != nil {
		return "", nil, err
	}
	if !slices.Contains(ops[f.Type], r.Op) {
		return "", nil, httpx.BadRequest("%s cannot be compared that way.", f.Name)
	}
	op, not := strings.CutPrefix(r.Op, "not_")
	var sql string
	var args []any
	if f.Type == "yesno" {
		sql, not = f.SQL, r.Value == "no"
		if f.build != nil {
			sql, args = f.build(u)
		}
	} else {
		var arg any
		if sql, arg, err = f.compare(op, strings.TrimSpace(r.Value)); err != nil {
			return "", nil, err
		}
		args = []any{arg}
	}
	if f.source != "" {
		sql = "EXISTS (SELECT 1 FROM " + f.source + " WHERE " + f.on + " AND " + sql + ")"
	}
	if not {
		sql = "NOT coalesce((" + sql + "), 0)"
	}
	return forUser(sql, u), args, nil
}

const mostRules = 30

// Where returns SQL for the rules, on the items table i and libraries table l.
// It does not check what the person may see.
func (s *Service) Where(u auth.User, r Rules) (string, []any, error) {
	if len(r.Rules) == 0 {
		return "1", nil, nil
	}
	if len(r.Rules) > mostRules {
		return "", nil, httpx.BadRequest("Use at most %d filters at once.", mostRules)
	}
	var parts []string
	var args []any
	for _, rule := range r.Rules {
		sql, more, err := s.condition(u, rule)
		if err != nil {
			return "", nil, err
		}
		parts, args = append(parts, "("+sql+")"), append(args, more...)
	}
	join := " AND "
	if r.Any {
		join = " OR "
	}
	return "(" + strings.Join(parts, join) + ")", args, nil
}

// ParseRules reads the query parameter rules, which is Rules as JSON.
func ParseRules(r *http.Request) (Rules, error) {
	var out Rules
	raw := r.URL.Query().Get("rules")
	if raw == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, httpx.BadRequest("The filters could not be read. Clear them and choose again.")
	}
	return out, nil
}

// Find returns the titles a query chooses, of those the person may see.
func (s *Service) Find(ctx context.Context, u auth.User, q Query, limit int) ([]Item, error) {
	where, args, err := s.scope(u, q)
	if err != nil {
		return nil, err
	}
	if q.Limit > 0 {
		limit = min(limit, q.Limit)
	}
	return s.query(ctx, u, "WHERE "+where+" ORDER BY "+sortOrder(u, q.Sort, q.Order, int(time.Now().Unix()/86400))+" LIMIT ?", append(args, limit)...)
}

// Check reports what is wrong with a query before it is stored.
func (s *Service) Check(u auth.User, q Query) error {
	_, _, err := s.scope(u, q)
	return err
}

func (s *Service) scope(u auth.User, q Query) (string, []any, error) {
	where, args := s.visible(u)
	if q.Library > 0 {
		where, args = where+" AND i.library_id = ?", append(args, q.Library)
	} else if q.Kind != "" {
		where, args = where+" AND l.kind = ?", append(args, q.Kind)
	} else {
		hide, kinds := s.without(ownPage)
		where, args = where+" AND "+hide, append(args, kinds...)
	}
	if q.Type != "" {
		where, args = where+" AND i.type = ?", append(args, q.Type)
	} else {
		where += " AND +i.parent_id IS NULL"
	}
	sql, more, err := s.Where(u, q.Rules)
	return where + " AND " + sql, append(args, more...), err
}

func (s *Service) handleFields(w http.ResponseWriter, r *http.Request) error {
	u, kind := auth.From(r.Context()), r.URL.Query().Get("kind")
	if lib := httpx.QueryInt(r, "library", 0, 0, 1<<31-1); lib > 0 {
		l, err := s.seen(r.Context(), u, int64(lib))
		if err != nil {
			return err
		}
		kind = l.Kind
	}
	out := []Field{}
	for _, f := range s.allFields() {
		if f.suits(kind) && (!f.admin || u.Admin()) {
			out = append(out, f)
		}
	}
	return httpx.JSON(w, out)
}

// handleValues lists what a tag field can be, with how many titles have it.
func (s *Service) handleValues(w http.ResponseWriter, r *http.Request) error {
	ctx, q := r.Context(), r.URL.Query()
	u := auth.From(ctx)
	f, err := s.field(u, q.Get("field"))
	if err != nil {
		return err
	}
	if f.Type != "tag" {
		return httpx.BadRequest("%s has no list of values.", f.Name)
	}
	out := []Count{}
	if f.Values != nil {
		for _, v := range f.Values {
			out = append(out, Count{Value: v})
		}
		return httpx.JSON(w, out)
	}
	lib, kind, search := httpx.QueryInt(r, "library", 0, 0, 1<<31-1), q.Get("kind"), strings.TrimSpace(q.Get("search"))
	var sql string
	var args []any
	if f.list != "" {
		filter, more := u.LibraryFilter("f.library_id")
		sql, args = "SELECT v, 0 AS n FROM (SELECT * FROM ("+strings.Replace(f.list, "DISTINCT "+f.SQL, "DISTINCT "+f.SQL+" AS v", 1)+" AND "+filter+" AND (? = 0 OR f.library_id = ?) AND (? = '' OR f.library_id IN (SELECT id FROM libraries WHERE kind = ?)))) WHERE v IS NOT NULL", append(more, lib, lib, kind, kind)
	} else {
		where, more := s.visible(u)
		switch {
		case lib > 0:
			where, more = where+" AND i.library_id = ?", append(more, lib)
		case kind != "":
			where, more = where+" AND l.kind = ?", append(more, kind)
		default:
			hide, kinds := s.without(ownPage)
			where, more = where+" AND "+hide, append(more, kinds...)
		}
		// Only the level that is shown, or a show would count once for each episode.
		if t := q.Get("type"); t != "" {
			where, more = where+" AND i.type = ?", append(more, t)
		} else {
			where += " AND +i.parent_id IS NULL"
		}
		join := ""
		if f.source != "" {
			join = " JOIN " + f.source + " ON " + f.on
			if at := strings.Index(f.source, " ON "); at > 0 { // it is a join itself
				join = " JOIN " + f.source + " AND " + f.on
			}
		}
		sql, args = "SELECT "+f.SQL+" AS v, count(DISTINCT i.id) AS n FROM items i JOIN libraries l ON l.id = i.library_id"+join+" WHERE "+where+" GROUP BY v HAVING v IS NOT NULL AND v <> ''", more
	}
	rows, err := s.db.QueryContext(ctx, `SELECT v, n FROM (`+forUser(sql, u)+`) WHERE v LIKE ? ESCAPE '\' ORDER BY v COLLATE NOCASE LIMIT 500`, append(args, "%"+escape(search)+"%")...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c Count
		if err := rows.Scan(&c.Value, &c.Count); err != nil {
			return err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}
