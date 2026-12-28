package jellyfin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
)

// view is a library as an app shows it.
type view struct {
	id         int64
	name, kind string
}

// libraries returns what the caller may see and an app can show.
func (s *service) libraries(c *call) ([]view, error) {
	ctx := c.r.Context()
	var all []library.Library
	if err := s.core(ctx, c.r, c.token, "GET", "/api/libraries", nil, &all); err != nil {
		return nil, err
	}
	// Going by what is inside also covers kinds that modules add later.
	kind := map[int64]string{}
	if err := s.each(ctx, `SELECT library_id, type FROM items WHERE parent_id IS NULL AND available = 1 AND type IN ('movie', 'show') GROUP BY library_id, type ORDER BY type DESC`, nil, func(scan func(...any) error) error {
		var id int64
		var t string
		if err := scan(&id, &t); err != nil {
			return err
		}
		kind[id] = map[string]string{"movie": "movies", "show": "tvshows"}[t]
		return nil
	}); err != nil {
		return nil, err
	}
	out := []view{}
	for _, l := range all {
		if k := kind[l.ID]; k != "" {
			out = append(out, view{l.ID, l.Name, k})
		}
	}
	return out, nil
}

func (s *service) viewDto(v view) Item {
	id := s.id(idLibrary, v.id)
	return Item{Name: v.name, ServerId: s.serverID, Id: id, Etag: short(id, v.name), SortName: strings.ToLower(v.name), IsFolder: true, ParentId: s.id(idRoot, 1), Type: "CollectionFolder",
		CollectionType: v.kind, UserData: &UserData{Key: id, ItemId: id}, ImageTags: map[string]string{}, BackdropImageTags: []string{}, LocationType: "FileSystem",
		MediaType: "Unknown", DisplayPreferencesId: id}
}

func result(c *call, items []Item, total, start int) error {
	return httpx.JSON(c.w, object{"Items": items, "TotalRecordCount": total, "StartIndex": start})
}

func (s *service) views(c *call) error {
	libs, err := s.libraries(c)
	if err != nil {
		return err
	}
	out := []Item{}
	for _, v := range libs {
		out = append(out, s.viewDto(v))
	}
	return result(c, out, len(out), 0)
}

func (s *service) folders(c *call) error {
	libs, err := s.libraries(c)
	if err != nil {
		return err
	}
	out := []object{}
	for _, v := range libs {
		out = append(out, object{"Name": v.name, "Locations": []any{}, "CollectionType": v.kind, "ItemId": s.id(idLibrary, v.id)})
	}
	return httpx.JSON(c.w, out)
}

func (s *service) root(c *call) error {
	id := s.id(idRoot, 1)
	return httpx.JSON(c.w, Item{Name: "Media Folders", ServerId: s.serverID, Id: id, IsFolder: true, Type: "UserRootFolder", UserData: &UserData{Key: id, ItemId: id},
		ImageTags: map[string]string{}, BackdropImageTags: []string{}, LocationType: "FileSystem", MediaType: "Unknown"})
}

// query collects the conditions of one search. Every one starts with the
// libraries the caller may see.
type query struct {
	where []string
	args  []any
	order string
	limit int // 0 for all
	start int
}

func (q *query) and(where string, args ...any) {
	q.where, q.args = append(q.where, where), append(q.args, args...)
}

// in adds a condition on a list of values. It is always false for an empty list.
func (q *query) in(column string, values any) {
	raw, _ := json.Marshal(values) // strings and numbers cannot fail
	q.and(column+" IN (SELECT value FROM json_each(?))", string(raw))
}

func (s *service) search(c *call) (*query, error) {
	libs, err := s.libraries(c)
	if err != nil {
		return nil, err
	}
	ids := []int64{}
	for _, v := range libs {
		ids = append(ids, v.id)
	}
	q := &query{args: []any{c.user.ID}, order: "i.sort_title, i.year, i.id", limit: c.int("limit", 0), start: c.int("startIndex", 0)}
	q.and("i.available = 1 AND i.type IN ('movie', 'show', 'season', 'episode')")
	q.in("i.library_id", ids)
	if c.user.Restricted() {
		where, args := c.user.ItemFilter("i")
		q.and(where, args...)
	}
	return q, nil
}

func (s *service) run(ctx context.Context, q *query, count bool) ([]row, int, error) {
	where := " WHERE " + strings.Join(q.where, " AND ")
	total := 0
	if count {
		// ?1 has to appear for the other arguments to line up.
		if err := s.DB.QueryRowContext(ctx, `SELECT count(*)`+from+where, q.args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	limit := q.limit
	if limit == 0 {
		limit = -1
	}
	out := []row{}
	err := s.each(ctx, `SELECT `+columns+from+where+` ORDER BY `+q.order+` LIMIT ? OFFSET ?`, append(slices.Clone(q.args), limit, q.start), func(scan func(...any) error) error {
		var r row
		if err := r.scan(scan); err != nil {
			return err
		}
		out = append(out, r)
		return nil
	})
	return out, total, err
}

func (s *service) send(c *call, q *query) error {
	rows, total, err := s.run(c.r.Context(), q, true)
	if err != nil {
		return err
	}
	items, err := s.dtos(c.r.Context(), rows, wanted(c))
	if err != nil {
		return err
	}
	return result(c, items, total, q.start)
}

func wanted(c *call) want {
	w := want{}
	for _, f := range c.list("fields", ",") {
		switch strings.ToLower(f) {
		case "genres", "studios", "tags", "providerids":
			w.tags = true
		case "people":
			w.people = true
		case "mediasources", "mediastreams", "chapters", "mediasourcecount", "width", "height":
			w.sources = true
		}
	}
	return w
}

func (s *service) items(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	if ids := c.list("ids", ","); len(ids) > 0 {
		return s.byID(c, q, ids)
	}
	kind, parent := s.parse(c.get("parentId"))
	types := c.list("includeItemTypes", ",")
	recursive := strings.EqualFold(c.get("recursive"), "true") || c.get("searchTerm") != "" || len(types) > 0
	if kind == 0 && c.get("parentId") != "" {
		return empty(c)
	}
	if (kind == 0 || kind == idRoot) && !recursive && c.get("filters") == "" && c.get("isFavorite") == "" {
		return s.views(c)
	}
	switch kind {
	case idLibrary:
		q.and("i.library_id = ?", parent)
		if !recursive {
			q.and("i.parent_id IS NULL")
		}
	case idItem:
		if recursive {
			q.and("(p.id = ? OR g.id = ?)", parent, parent)
		} else {
			q.and("i.parent_id = ?", parent)
			q.order = "i.season, i.number, i.sort_title, i.id"
		}
	case idPerson:
		q.and("EXISTS (SELECT 1 FROM item_people x WHERE x.item_id = i.id AND x.person_id = ?)", parent)
	}
	if len(types) > 0 {
		q.in("i.type", ours(types))
	}
	if ex := c.list("excludeItemTypes", ","); len(ex) > 0 {
		q.in("NOT i.type", ours(ex))
	}
	if err := s.narrow(c, q); err != nil {
		return err
	}
	if by := sorting(c); by != "" {
		q.order = by
	}
	return s.send(c, q)
}

func ours(types []string) []string {
	out := []string{}
	for mine, theirs := range kinds {
		if slices.ContainsFunc(types, func(t string) bool { return strings.EqualFold(t, theirs) }) {
			out = append(out, mine)
		}
	}
	return out
}

func (s *service) byID(c *call, q *query, ids []string) error {
	place := map[int64]int{}
	list := []int64{}
	for _, id := range ids {
		if kind, n := s.parse(id); kind == idItem {
			place[n] = len(list)
			list = append(list, n)
		}
	}
	q.in("i.id", list)
	q.limit, q.start = 0, 0
	rows, _, err := s.run(c.r.Context(), q, false)
	if err != nil {
		return err
	}
	slices.SortFunc(rows, func(a, b row) int { return place[a.id] - place[b.id] })
	items, err := s.dtos(c.r.Context(), rows, wanted(c))
	if err != nil {
		return err
	}
	return result(c, items, len(items), 0)
}

func like(text string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text)
}

// narrow applies the filters that apps offer.
func (s *service) narrow(c *call, q *query) error {
	if t := strings.TrimSpace(c.get("searchTerm")); t != "" {
		q.and(`i.type <> 'season' AND i.title LIKE ? ESCAPE '\'`, "%"+like(t)+"%")
	}
	if t := c.get("nameStartsWith"); t != "" {
		q.and(`i.sort_title LIKE ? ESCAPE '\'`, like(library.SortTitle(t))+"%")
	}
	if t := c.get("nameStartsWithOrGreater"); t != "" {
		q.and(`i.sort_title >= ?`, library.SortTitle(t))
	}
	if t := c.get("nameLessThan"); t != "" {
		q.and(`i.sort_title < ?`, library.SortTitle(t))
	}
	flag := func(name string, yes, no string) {
		switch strings.ToLower(c.get(name)) {
		case "true":
			q.and(yes)
		case "false":
			q.and(no)
		}
	}
	const favorite, unfinished = "fav.item_id IS NOT NULL", "coalesce(pr.position, 0) > 0 AND pr.completed = 0"
	flag("isPlayed", watched+" = 1", watched+" = 0")
	flag("isFavorite", favorite, "fav.item_id IS NULL")
	flag("isMissing", "0", "1")
	flag("isFolder", "i.playable = 0", "i.playable = 1")
	for _, f := range c.list("filters", ",") {
		switch strings.ToLower(f) {
		case "isplayed":
			q.and(watched + " = 1")
		case "isunplayed":
			q.and(watched + " = 0")
		case "isfavorite", "isfavoriteorlikes", "likes":
			q.and(favorite)
		case "isresumable":
			q.and(unfinished)
		case "isfolder":
			q.and("i.playable = 0")
		case "isnotfolder":
			q.and("i.playable = 1")
		}
	}
	if m := c.list("mediaTypes", ","); len(m) > 0 {
		if slices.ContainsFunc(m, func(t string) bool { return strings.EqualFold(t, "Video") }) {
			q.and("i.playable = 1")
		} else {
			q.and("0")
		}
	}
	if y := c.list("years", ","); len(y) > 0 {
		years := []int{}
		for _, v := range y {
			if n, err := strconv.Atoi(v); err == nil {
				years = append(years, n)
			}
		}
		q.in("i.year", years)
	}
	if r := c.list("officialRatings", "|"); len(r) > 0 {
		q.in("i.rating", r)
	}
	if ids := c.list("excludeItemIds", ","); len(ids) > 0 {
		q.in("NOT i.id", s.numbers(ids, idItem))
	}
	if ids := c.list("personIds", ","); len(ids) > 0 {
		sub := query{}
		sub.in("x.person_id", s.numbers(ids, idPerson))
		q.and("EXISTS (SELECT 1 FROM item_people x WHERE x.item_id = i.id AND "+sub.where[0]+")", sub.args...)
	}
	for _, t := range []struct{ kind, names, ids string }{{"genre", "genres", "genreIds"}, {"studio", "studios", "studioIds"}, {"tag", "tags", ""}} {
		names := c.list(t.names, "|")
		ids := c.list(t.ids, ",")
		if t.ids == "" {
			ids = nil
		}
		if len(names)+len(ids) == 0 {
			continue
		}
		if len(ids) > 0 {
			for i := range ids {
				ids[i] = strings.ToLower(strings.ReplaceAll(ids[i], "-", ""))
			}
			if err := s.each(c.r.Context(), `SELECT DISTINCT value FROM item_tags WHERE kind = ?`, []any{t.kind}, func(scan func(...any) error) error {
				var name string
				if err := scan(&name); err != nil {
					return err
				}
				if slices.Contains(ids, s.nameID(t.kind, name)) {
					names = append(names, name)
				}
				return nil
			}); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(append([]string{}, names...))
		if err != nil {
			return err
		}
		q.and("EXISTS (SELECT 1 FROM item_tags x JOIN json_each(?) v ON x.value = v.value COLLATE NOCASE WHERE x.item_id = i.id AND x.kind = ?)", string(raw), t.kind)
	}
	return nil
}

func (s *service) numbers(ids []string, kind byte) []int64 {
	out := []int64{}
	for _, id := range ids {
		if k, n := s.parse(id); k == kind {
			out = append(out, n)
		}
	}
	return out
}

// newest is when something was last added to an item, so a show moves up when it
// gets an episode.
const newest = `max(i.added_at, coalesce((SELECT max(e.added_at) FROM items s CROSS JOIN items e ON e.parent_id = s.id WHERE s.parent_id = i.id AND +e.available = 1), 0))`

func sorting(c *call) string {
	columns := map[string]string{
		"sortname": "i.sort_title", "name": "i.sort_title", "default": "i.sort_title", "datecreated": "i.added_at", "datelastcontentadded": newest,
		"premieredate": "coalesce(nullif(i.released, ''), i.year)", "productionyear": "i.year", "dateplayed": "coalesce(pr.updated_at, 0)", "seriesdateplayed": "coalesce(pr.updated_at, 0)",
		"playcount": "coalesce(pr.plays, 0)", "runtime": "i.duration_ms", "indexnumber": "i.number", "parentindexnumber": "i.season", "officialrating": "i.rating",
		"seriessortname": "coalesce(g.sort_title, p.sort_title, i.sort_title)", "isfavoriteorliked": "(fav.item_id IS NOT NULL)", "isplayed": watched, "isunplayed": "NOT " + watched,
		"isfolder": "i.playable", "airedepisodeorder": "i.season * 100000 + i.number", "random": "random()",
	}
	orders := c.list("sortOrder", ",")
	var out []string
	for n, by := range c.list("sortBy", ",") {
		col := columns[strings.ToLower(by)]
		if col == "" {
			continue
		}
		if len(orders) > 0 && strings.HasPrefix(strings.ToLower(orders[min(n, len(orders)-1)]), "desc") {
			col += " DESC"
		}
		out = append(out, col)
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(append(out, "i.sort_title", "i.id"), ", ")
}

// one loads a single item the caller may see.
func (s *service) one(c *call, n int64) (row, error) {
	q, err := s.search(c)
	if err != nil {
		return row{}, err
	}
	q.and("i.id = ?", n)
	q.limit, q.start = 1, 0
	rows, _, err := s.run(c.r.Context(), q, false)
	if err != nil {
		return row{}, err
	}
	if len(rows) == 0 {
		return row{}, sql.ErrNoRows
	}
	return rows[0], nil
}

func (s *service) item(c *call) error {
	kind, n := s.parse(c.path[0])
	switch kind {
	case idRoot:
		return s.root(c)
	case idLibrary:
		libs, err := s.libraries(c)
		if err != nil {
			return err
		}
		for _, v := range libs {
			if v.id == n {
				return httpx.JSON(c.w, s.viewDto(v))
			}
		}
	case idPerson:
		var name string
		if err := s.DB.QueryRowContext(c.r.Context(), `SELECT name FROM people WHERE id = ?`, n).Scan(&name); err != nil {
			return err
		}
		return httpx.JSON(c.w, s.simple(name, c.path[0], "Person"))
	case idItem:
		r, err := s.one(c, n)
		if err != nil {
			return err
		}
		out, err := s.dtos(c.r.Context(), []row{r}, want{true, true, true})
		if err != nil {
			return err
		}
		return httpx.JSON(c.w, out[0])
	}
	return httpx.NotFound("That was not found.")
}

func (s *service) simple(name, id, kind string) Item {
	return Item{Name: name, ServerId: s.serverID, Id: id, Type: kind, UserData: &UserData{Key: id, ItemId: id}, ImageTags: map[string]string{}, BackdropImageTags: []string{},
		LocationType: "FileSystem", MediaType: "Unknown"}
}

func (s *service) resume(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	q.and("pr.position > 0 AND pr.completed = 0 AND i.playable = 1")
	if kind, n := s.parse(c.get("parentId")); kind == idLibrary {
		q.and("i.library_id = ?", n)
	}
	if types := c.list("includeItemTypes", ","); len(types) > 0 {
		q.in("i.type", ours(types))
	}
	if err := s.narrow(c, q); err != nil {
		return err
	}
	q.order = "pr.updated_at DESC"
	return s.send(c, q)
}

func (s *service) latest(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	q.and("i.parent_id IS NULL")
	if kind, n := s.parse(c.get("parentId")); kind == idLibrary {
		q.and("i.library_id = ?", n)
	}
	if types := c.list("includeItemTypes", ","); len(types) > 0 {
		mine := ours(types)
		if slices.Contains(mine, "episode") { // new episodes are grouped by show
			mine = append(mine, "show")
		}
		q.in("i.type", mine)
	}
	if strings.EqualFold(c.get("isPlayed"), "false") {
		q.and(watched + " = 0")
	}
	q.order, q.limit = newest+" DESC, i.id DESC", c.int("limit", 20)
	return s.sendList(c, q)
}

// sendList is for the few requests that expect a plain list.
func (s *service) sendList(c *call, q *query) error {
	rows, _, err := s.run(c.r.Context(), q, false)
	if err != nil {
		return err
	}
	items, err := s.dtos(c.r.Context(), rows, wanted(c))
	if err != nil {
		return err
	}
	return httpx.JSON(c.w, items)
}

func (s *service) suggestions(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	q.and("i.parent_id IS NULL")
	if types := append(c.list("type", ","), c.list("includeItemTypes", ",")...); len(types) > 0 {
		q.in("i.type", ours(types))
	}
	q.order, q.limit = "random()", c.int("limit", 20)
	return s.send(c, q)
}

func (s *service) similar(c *call) error {
	kind, n := s.parse(c.path[0])
	if kind != idItem {
		return empty(c)
	}
	q, err := s.search(c)
	if err != nil {
		return err
	}
	const shared = `(SELECT count(*) FROM item_tags a JOIN item_tags b ON b.kind = a.kind AND b.value = a.value WHERE a.item_id = i.id AND b.item_id = ?)`
	q.and("i.id <> ? AND i.type = (SELECT type FROM items WHERE id = ?) AND i.parent_id IS NULL AND "+shared+" > 0", n, n, n)
	q.order, q.limit = fmt.Sprintf("%s DESC, i.sort_title", strings.Replace(shared, "?", strconv.FormatInt(n, 10), 1)), c.int("limit", 12)
	return s.send(c, q)
}

func (s *service) ancestors(c *call) error {
	kind, n := s.parse(c.path[0])
	out := []Item{}
	for kind == idItem {
		r, err := s.one(c, n)
		if err != nil {
			return err
		}
		if len(out) > 0 || s.id(idItem, n) != strings.ToLower(strings.ReplaceAll(c.path[0], "-", "")) {
			out = append(out, s.dto(r))
		}
		if r.parent.Valid {
			n = r.parent.Int64
			continue
		}
		libs, err := s.libraries(c)
		if err != nil {
			return err
		}
		for _, v := range libs {
			if v.id == r.lib {
				out = append(out, s.viewDto(v))
			}
		}
		break
	}
	return httpx.JSON(c.w, out)
}

func (s *service) nextUp(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	kind, show := s.parse(c.get("seriesId"))
	if kind == idItem {
		// The one after the last that was finished, or the first.
		q.and(`g.id = ? AND i.type = 'episode' AND i.season > 0 AND coalesce(pr.completed, 0) = 0 AND i.season * 100000 + i.number > coalesce(
			(SELECT max(e.season * 100000 + e.number) FROM items e JOIN items sn ON sn.id = e.parent_id JOIN progress x ON x.item_id = e.id AND x.user_id = ?1
				WHERE sn.parent_id = g.id AND x.completed = 1), 0)`, show)
		q.order, q.limit = "i.season, i.number", 1
		return s.send(c, q)
	}
	var home library.Home
	if err := s.core(c.r.Context(), c.r, c.token, "GET", "/api/home", nil, &home); err != nil {
		return err
	}
	lib := int64(0)
	if kind, n := s.parse(c.get("parentId")); kind == idLibrary {
		lib = n
	}
	ids := []string{}
	for _, i := range home.NextUp {
		if lib == 0 || i.LibraryID == lib {
			ids = append(ids, s.id(idItem, i.ID))
		}
	}
	ids = ids[min(q.start, len(ids)):]
	if q.limit > 0 {
		ids = ids[:min(q.limit, len(ids))]
	}
	return s.byID(c, q, ids)
}

func (s *service) seasons(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	_, show := s.parse(c.path[0])
	q.and("i.type = 'season' AND i.parent_id = ?", show)
	switch strings.ToLower(c.get("isSpecialSeason")) {
	case "true":
		q.and("i.season = 0")
	case "false":
		q.and("i.season > 0")
	}
	q.order = "i.season = 0, i.season"
	return s.send(c, q)
}

func (s *service) episodes(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	_, show := s.parse(c.path[0])
	q.and("i.type = 'episode' AND (g.id = ? OR p.id = ?)", show, show) // some apps send a season here
	if kind, n := s.parse(c.get("seasonId")); kind == idItem {
		q.and("i.parent_id = ?", n)
	} else if v := c.get("season"); v != "" {
		q.and("i.season = ?", c.int("season", -1))
	}
	if strings.EqualFold(c.get("isMissing"), "true") {
		return empty(c)
	}
	const position = "(i.season * 100000 + i.number)"
	for name, op := range map[string]string{"adjacentTo": "", "startItemId": ">="} {
		kind, n := s.parse(c.get(name))
		if kind != idItem {
			continue
		}
		const at = "(SELECT season * 100000 + number FROM items WHERE id = ?)"
		if op != "" {
			q.and(position+" >= "+at, n)
			continue
		}
		// The one before, the item itself and the one after.
		const near = `SELECT %s(e.season * 100000 + e.number) FROM items e JOIN items sn ON sn.id = e.parent_id WHERE sn.parent_id = g.id AND e.available = 1 AND e.season * 100000 + e.number %s ` + at
		q.and(position+" IN ("+at+", ("+fmt.Sprintf(near, "max", "<")+"), ("+fmt.Sprintf(near, "min", ">")+"))", n, n, n)
	}
	q.order = "i.season = 0, i.season, i.number, i.id"
	if strings.EqualFold(c.get("sortBy"), "Random") {
		q.order = "random()"
	}
	return s.send(c, q)
}

func (s *service) counts(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	out := object{"MovieCount": 0, "SeriesCount": 0, "EpisodeCount": 0, "ArtistCount": 0, "ProgramCount": 0, "TrailerCount": 0, "SongCount": 0, "AlbumCount": 0, "MusicVideoCount": 0, "BoxSetCount": 0, "BookCount": 0}
	total := 0
	err = s.each(c.r.Context(), `SELECT i.type, count(*)`+from+` WHERE `+strings.Join(q.where, " AND ")+` GROUP BY i.type`, q.args, func(scan func(...any) error) error {
		var kind string
		var n int
		if err := scan(&kind, &n); err != nil {
			return err
		}
		if kind != "season" {
			out[kinds[kind]+"Count"] = n
			total += n
		}
		return nil
	})
	if err != nil {
		return err
	}
	out["ItemCount"] = total
	return httpx.JSON(c.w, out)
}

// distinct lists the values an app can filter a library by.
func (s *service) distinct(c *call, sel, join string, args ...any) ([]string, error) {
	q, err := s.search(c)
	if err != nil {
		return nil, err
	}
	if kind, n := s.parse(c.get("parentId")); kind == idLibrary {
		q.and("i.library_id = ?", n)
	}
	if types := c.list("includeItemTypes", ","); len(types) > 0 {
		q.in("i.type", ours(types))
	}
	q.and(join, args...)
	out := []string{}
	err = s.each(c.r.Context(), `SELECT DISTINCT `+sel+` AS v`+from+`LEFT JOIN item_tags t ON t.item_id = i.id WHERE `+strings.Join(q.where, " AND ")+` ORDER BY v COLLATE NOCASE`, q.args, func(scan func(...any) error) error {
		var v string
		if err := scan(&v); err != nil {
			return err
		}
		out = append(out, v)
		return nil
	})
	return out, err
}

func (s *service) names(kind, theirs string) func(*call) error {
	return func(c *call) error {
		names, err := s.distinct(c, "t.value", "t.kind = ?", kind)
		if err != nil {
			return err
		}
		out := []Item{}
		for _, n := range names {
			out = append(out, s.simple(n, s.nameID(kind, n), theirs))
		}
		total, start := len(out), min(c.int("startIndex", 0), len(out))
		out = out[start:]
		if n := c.int("limit", 0); n > 0 {
			out = out[:min(n, len(out))]
		}
		return result(c, out, total, start)
	}
}

func (s *service) filters(c *call) error {
	genres, err := s.distinct(c, "t.value", "t.kind = 'genre'")
	if err != nil {
		return err
	}
	tags, err := s.distinct(c, "t.value", "t.kind = 'tag'")
	if err != nil {
		return err
	}
	ratings, err := s.distinct(c, "i.rating", "i.rating <> ''")
	if err != nil {
		return err
	}
	raw, err := s.distinct(c, "i.year", "i.year > 0")
	if err != nil {
		return err
	}
	years := []int{}
	for _, y := range raw {
		n, err := strconv.Atoi(y)
		if err != nil {
			return err
		}
		years = append(years, n)
	}
	out := object{"Genres": genres, "Tags": tags, "OfficialRatings": ratings, "Years": years}
	if strings.HasSuffix(strings.ToLower(c.r.URL.Path), "2") {
		named := []Named{}
		for _, g := range genres {
			named = append(named, Named{g, s.nameID("genre", g)})
		}
		out = object{"Genres": named, "Tags": tags}
	}
	return httpx.JSON(c.w, out)
}

func (s *service) people(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	q.and(`n.name LIKE ? ESCAPE '\'`, "%"+like(c.get("searchTerm"))+"%")
	if kind, n := s.parse(c.get("appearsInItemId")); kind == idItem {
		q.and("i.id = ?", n)
	}
	limit := c.int("limit", 100)
	out := []Item{}
	err = s.each(c.r.Context(), `SELECT DISTINCT n.id, n.name`+from+`JOIN item_people x ON x.item_id = i.id JOIN people n ON n.id = x.person_id WHERE `+strings.Join(q.where, " AND ")+` ORDER BY n.name LIMIT ?`,
		append(q.args, limit), func(scan func(...any) error) error {
			var id int64
			var name string
			if err := scan(&id, &name); err != nil {
				return err
			}
			out = append(out, s.simple(name, s.id(idPerson, id), "Person"))
			return nil
		})
	if err != nil {
		return err
	}
	return result(c, out, len(out), 0)
}

func (s *service) hints(c *call) error {
	q, err := s.search(c)
	if err != nil {
		return err
	}
	if types := c.list("includeItemTypes", ","); len(types) > 0 {
		q.in("i.type", ours(types))
	}
	if err := s.narrow(c, q); err != nil {
		return err
	}
	if q.limit == 0 {
		q.limit = 100
	}
	rows, total, err := s.run(c.r.Context(), q, true)
	if err != nil {
		return err
	}
	out := []object{}
	for _, r := range rows {
		i := s.dto(r)
		out = append(out, object{"ItemId": i.Id, "Id": i.Id, "Name": i.Name, "IndexNumber": i.IndexNumber, "ParentIndexNumber": i.ParentIndexNumber, "ProductionYear": i.ProductionYear,
			"PrimaryImageTag": i.ImageTags["Primary"], "Type": i.Type, "IsFolder": i.IsFolder, "RunTimeTicks": i.RunTimeTicks, "MediaType": i.MediaType, "Series": i.SeriesName, "Artists": []any{}})
	}
	return httpx.JSON(c.w, object{"SearchHints": out, "TotalRecordCount": total})
}

func (s *service) themes(c *call) error {
	none := object{"Items": []any{}, "TotalRecordCount": 0, "StartIndex": 0, "OwnerId": c.path[0]}
	return httpx.JSON(c.w, object{"ThemeVideosResult": none, "ThemeSongsResult": none, "SoundtrackSongsResult": none})
}

// userData runs a change and answers with how the item now stands.
func (s *service) userData(change func(*call, int64) error) func(*call) error {
	return func(c *call) error {
		id := c.path[len(c.path)-1]
		kind, n := s.parse(id)
		if kind == idLibrary {
			return httpx.JSON(c.w, UserData{Key: id, ItemId: id})
		}
		if kind != idItem {
			return httpx.NotFound("That was not found.")
		}
		if _, err := s.Library.Item(c.r.Context(), c.user, n); err != nil {
			return err
		}
		if err := change(c, n); err != nil {
			return err
		}
		r, err := s.one(c, n)
		if err != nil {
			return err
		}
		return httpx.JSON(c.w, s.userItem(r))
	}
}

func (s *service) setWatched(on bool) func(*call, int64) error {
	return func(c *call, id int64) error {
		return s.core(c.r.Context(), c.r, c.token, "PUT", fmt.Sprintf("/api/items/%d/watched", id), library.WatchedInput{Completed: on}, nil)
	}
}

func (s *service) setFavorite(on bool) func(*call, int64) error {
	return func(c *call, id int64) error {
		stmt := `DELETE FROM jellyfin_favorites WHERE user_id = ? AND item_id = ?`
		if on {
			stmt = `INSERT OR IGNORE INTO jellyfin_favorites (user_id, item_id) VALUES (?, ?)`
		}
		_, err := s.DB.ExecContext(c.r.Context(), stmt, c.user.ID, id)
		return err
	}
}

func (s *service) setUserData(c *call, id int64) error {
	var in struct {
		PlaybackPositionTicks *int64
		Played, IsFavorite    *bool
	}
	if err := c.body(&in); err != nil {
		return err
	}
	if in.IsFavorite != nil {
		if err := s.setFavorite(*in.IsFavorite)(c, id); err != nil {
			return err
		}
	}
	if in.Played != nil {
		if err := s.setWatched(*in.Played)(c, id); err != nil {
			return err
		}
	}
	if in.PlaybackPositionTicks != nil && *in.PlaybackPositionTicks > 0 {
		return s.saveProgress(c, id, *in.PlaybackPositionTicks/ticks)
	}
	return nil
}

func (s *service) saveProgress(c *call, id, position int64) error {
	i, err := s.Library.Item(c.r.Context(), c.user, id)
	if err != nil {
		return err
	}
	if !i.Playable || i.DurationMs <= 0 {
		return nil // the length is unknown until FFmpeg has read the file
	}
	return s.core(c.r.Context(), c.r, c.token, "PUT", fmt.Sprintf("/api/items/%d/progress", id), library.ProgressInput{Position: position, Length: i.DurationMs}, nil)
}
