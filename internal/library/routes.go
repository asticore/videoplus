package library

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
)

type KindInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type LibraryInput struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"` // cannot be changed later
	Folders []Folder `json:"folders"`
}

type ProgressInput struct {
	Position int64 `json:"position"`
	Length   int64 `json:"length"`
}

type WatchedInput struct {
	Completed bool `json:"completed"`
}

// Home is the start page.
type Home struct {
	Continue []Item `json:"continue"`
	NextUp   []Item `json:"nextUp"`
	Recent   []Item `json:"recent"`
	// Libraries has the newest titles of each library, Genres a few genre rows.
	Libraries []Row `json:"libraries"`
	Genres    []Row `json:"genres"`
}

// Row is a named strip of titles on the start page.
type Row struct {
	Title     string `json:"title"`
	LibraryID int64  `json:"libraryId,omitempty"`
	Genre     string `json:"genre,omitempty"`
	Items     []Item `json:"items"`
}

// Count is a value that can be filtered on and how many titles have it.
type Count struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// IDs are titles without their details.
type IDs struct {
	IDs []int64 `json:"ids"`
}

// Filters are the values a list of titles can be narrowed by.
type Filters struct {
	Genres  []Count `json:"genres"`
	Years   []Count `json:"years"`
	Ratings []Count `json:"ratings"`
}

// Routes returns the library endpoints.
func (s *Service) Routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/kinds", Access: httpx.User, Summary: "Library types that can be added", Resp: []KindInfo{}, Handle: s.handleKinds},
		{Method: "GET", Path: "/api/libraries", Access: httpx.User, Summary: "Libraries you can see", Resp: []Library{}, Handle: s.handleLibraries},
		{Method: "POST", Path: "/api/libraries", Access: httpx.Admin, Summary: "Add a library and scan it", Req: LibraryInput{}, Resp: Library{}, Handle: s.handleCreate},
		{Method: "PUT", Path: "/api/libraries/{id}", Access: httpx.Admin, Summary: "Change a library's name or folders", Req: LibraryInput{}, Resp: Library{}, Handle: s.handleUpdate},
		{Method: "DELETE", Path: "/api/libraries/{id}", Access: httpx.Admin, Summary: "Remove a library. Files on disk are not touched", Handle: s.handleDelete},
		{Method: "POST", Path: "/api/libraries/{id}/scan", Access: httpx.Admin, Summary: "Scan now. Add ?full=1 to read every file again", Handle: s.handleScan},
		{Method: "GET", Path: "/api/browse", Access: httpx.Admin, Summary: "Folder picker. Query: node, path", Resp: nodes.Listing{}, Handle: s.handleBrowse},
		{Method: "GET", Path: "/api/home", Access: httpx.User, Summary: "Continue watching, next up and recently added", Resp: Home{}, Handle: s.handleHome},
		{Method: "GET", Path: "/api/items", Access: httpx.User, Summary: "Browse or search. Query: library, search, tag, collection, genre, year, decade, rating, watched (yes, no), title, quality (4k, 1080, 720, sd), codec (h264, hevc, av1, other), hdr (yes), missing (poster, match, overview), type (season, episode, for lists of those), rules (Rules as JSON, see /api/items/fields), sort (title, added, latest, year, released, rating, myrating, duration, plays, played, unwatched, size, bitrate, resolution, random), seed (for random), order (asc, desc), offset, limit, only (ids, to get every id and no details)", Resp: Page{}, Handle: s.handleItems},
		{Method: "GET", Path: "/api/items/filters", Access: httpx.User, Summary: "Genres, years and ratings to filter by. Query: library", Resp: Filters{}, Handle: s.handleFilters},
		{Method: "GET", Path: "/api/items/fields", Access: httpx.User, Summary: "What titles can be filtered by. Query: library or kind", Resp: []Field{}, Handle: s.handleFields},
		{Method: "GET", Path: "/api/items/values", Access: httpx.User, Summary: "The values of one filter and how many titles have each. Query: field, library or kind, type, search", Resp: []Count{}, Handle: s.handleValues},
		{Method: "POST", Path: "/api/items/watched", Access: httpx.User, Summary: "Mark many items as watched or not", Req: ManyWatched{}, Handle: s.handleManyWatched},
		{Method: "POST", Path: "/api/items/edit", Access: httpx.Admin, Summary: "Change the details of many items at once", Req: ManyEdits{}, Resp: Changed{}, Handle: s.handleManyEdits},
		{Method: "POST", Path: "/api/items/refresh", Access: httpx.Admin, Summary: "Fetch the details of items again, or with again look for a new match", Req: RefreshInput{}, Resp: Changed{}, Handle: s.handleRefresh},
		{Method: "POST", Path: "/api/items/remove", Access: httpx.Admin, Summary: "List, or with apply set aside, the files of items. They can be restored under Duplicates", Req: TakeAway{}, Resp: Removal{}, Handle: s.handleTakeAway},
		{Method: "GET", Path: "/api/files/names", Access: httpx.Admin, Summary: "The naming patterns set for a kind of library. Query: kind", Resp: NamePattern{}, Handle: s.handlePattern},
		{Method: "POST", Path: "/api/files/names", Access: httpx.Admin, Summary: "Suggest names for the files of items by a pattern. Nothing is changed", Req: NamesInput{}, Resp: Names{}, Handle: s.handleNames},
		{Method: "GET", Path: "/api/items/{id}", Access: httpx.User, Summary: "One item with its children and files", Resp: ItemDetail{}, Handle: s.handleItem},
		{Method: "PUT", Path: "/api/items/{id}/details", Access: httpx.Admin, Summary: "Change an item's details by hand. Changed fields are kept", Req: DetailsInput{}, Handle: s.handleDetails},
		{Method: "GET", Path: "/api/items/{id}/files", Access: httpx.Admin, Summary: "Files of an item and everything below it", Resp: []TitleFile{}, Handle: s.handleTitleFiles},
		{Method: "POST", Path: "/api/files/rename", Access: httpx.Admin, Summary: "Preview, or with apply carry out, new names for files on the main server", Req: RenameInput{}, Resp: []RenamePlan{}, Handle: s.handleRename},
		{Method: "GET", Path: "/api/duplicates", Access: httpx.Admin, Summary: "Files that look like the same thing. ?identical=1 also reads files to find exact copies", Resp: []Duplicates{}, Handle: s.handleDuplicates},
		{Method: "POST", Path: "/api/duplicates/remove", Access: httpx.Admin, Summary: "Set copies aside, keeping one. They can be restored", Req: RemoveInput{}, Handle: s.handleRemoveCopies},
		{Method: "POST", Path: "/api/duplicates/merge", Access: httpx.Admin, Summary: "Make titles one, with each file as a version", Req: MergeInput{}, Handle: s.handleMerge},
		{Method: "GET", Path: "/api/duplicates/removed", Access: httpx.Admin, Summary: "Copies set aside", Resp: []Removed{}, Handle: s.handleRemoved},
		{Method: "POST", Path: "/api/duplicates/removed/{id}/restore", Access: httpx.Admin, Summary: "Put a copy back", Handle: func(w http.ResponseWriter, r *http.Request) error { return s.finishRemoved(w, r, true) }},
		{Method: "DELETE", Path: "/api/duplicates/removed/{id}", Access: httpx.Admin, Summary: "Delete a copy set aside, for good", Handle: func(w http.ResponseWriter, r *http.Request) error { return s.finishRemoved(w, r, false) }},
		{Method: "GET", Path: "/api/cleanup/files", Access: httpx.Admin, Summary: "Files with who watched them, for freeing space. Query: library, show (all, never, watched), idle (days not played), sort (size, added, played)", Resp: CleanupList{}, Handle: s.handleCleanupList},
		{Method: "POST", Path: "/api/cleanup/remove", Access: httpx.Admin, Summary: "Set files aside. They can be restored", Req: CleanupInput{}, Handle: s.handleCleanupRemove},
		{Method: "PUT", Path: "/api/items/{id}/progress", Access: httpx.User, Summary: "Save where you are", Req: ProgressInput{}, Handle: s.handleProgress},
		{Method: "DELETE", Path: "/api/items/{id}/progress", Access: httpx.User, Summary: "Take an item out of Continue watching", Handle: s.handleForgetPlace},
		{Method: "PUT", Path: "/api/items/{id}/watched", Access: httpx.User, Summary: "Mark an item, or everything below it, as watched or not", Req: WatchedInput{}, Handle: s.handleWatched},
	}
}

func (s *Service) handleKinds(w http.ResponseWriter, r *http.Request) error {
	out := []KindInfo{}
	for _, k := range s.kinds {
		if s.Enabled(k.Module) {
			out = append(out, KindInfo{k.ID, k.Name})
		}
	}
	slices.SortFunc(out, func(a, b KindInfo) int { return strings.Compare(a.Name, b.Name) })
	return httpx.JSON(w, out)
}

// enabledKinds returns SQL that hides libraries of modules that are off.
func (s *Service) enabledKinds(u auth.User, column string) (string, []any) {
	args := []any{}
	for id := range s.kinds {
		if s.kindEnabled(id) && !u.Blocked(s.kinds[id].Module) {
			args = append(args, id)
		}
	}
	return column + " IN (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + ")", args
}

// visible returns SQL for the items a user may see. The query must call the
// items table i and the libraries table l.
func (s *Service) visible(u auth.User) (string, []any) {
	a, aArgs := u.LibraryFilter("i.library_id")
	b, bArgs := s.enabledKinds(u, "l.kind")
	return "i.available = 1 AND " + a + " AND " + b, append(aArgs, bArgs...)
}

// without returns SQL that leaves out kinds, for lists that mix libraries. It
// names the libraries to keep, so SQLite never visits the items of the others,
// which matters when one of them holds half a million photos.
func (s *Service) without(hide func(Kind) bool) (string, []any) {
	args := []any{}
	for id, k := range s.kinds {
		if hide(k) {
			args = append(args, id)
		}
	}
	return "i.library_id IN (SELECT id FROM libraries WHERE kind NOT IN (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + "))", args
}

func ownPage(k Kind) bool { return k.Page != "" }

// seen is library for one that this user may see.
func (s *Service) seen(ctx context.Context, u auth.User, id int64) (Library, error) {
	where, args := u.LibraryFilter("id")
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM libraries WHERE id = ? AND `+where, append([]any{id}, args...)...).Scan(&id); err != nil {
		return Library{}, err
	}
	return s.library(ctx, id)
}

func (s *Service) library(ctx context.Context, id int64) (Library, error) {
	l := Library{ID: id, Folders: []Folder{}}
	err := s.db.QueryRowContext(ctx, `SELECT name, kind, owner_id IS NOT NULL, last_scanned_at, last_error,
		(SELECT count(*) FROM items WHERE library_id = libraries.id AND parent_id IS NULL AND available = 1)
		FROM libraries WHERE id = ?`, id).Scan(&l.Name, &l.Kind, &l.Private, &l.LastScannedAt, &l.LastError, &l.Items)
	if err != nil {
		return l, err
	}
	if k := s.kinds[l.Kind]; k.Page != "" {
		l.Page, l.PageName = k.Page, cmp.Or(k.PageName, k.Name)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, path FROM library_paths WHERE library_id = ? ORDER BY node_id, path`, id)
	if err != nil {
		return l, err
	}
	defer rows.Close()
	for rows.Next() {
		var f Folder
		if err := rows.Scan(&f.NodeID, &f.Path); err != nil {
			return l, err
		}
		l.Folders = append(l.Folders, f)
	}
	return l, rows.Err()
}

func (s *Service) handleLibraries(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	a, args := u.LibraryFilter("id")
	b, bArgs := s.enabledKinds(u, "kind")
	ids, err := queryIDs(r.Context(), s.db, `SELECT id FROM libraries WHERE `+a+` AND `+b+` ORDER BY name`, append(args, bArgs...)...)
	if err != nil {
		return err
	}
	out := []Library{}
	for _, id := range ids {
		l, err := s.library(r.Context(), id)
		if err != nil {
			return err
		}
		if !u.Admin() {
			l.Folders, l.LastError = []Folder{}, ""
		}
		out = append(out, l)
	}
	return httpx.JSON(w, out)
}

func queryIDs(ctx context.Context, q db.Querier, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// check tidies the input. Folders already in the library are not opened again,
// so a library can be renamed while one of its computers is offline.
func (s *Service) check(ctx context.Context, in *LibraryInput, existing []Folder) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return httpx.BadRequest("Give the library a name.")
	}
	if len(in.Folders) == 0 {
		return httpx.BadRequest("Choose at least one folder.")
	}
	for i, f := range in.Folders {
		if f.NodeID == 0 {
			f.NodeID = nodes.LocalID
		}
		if slices.Contains(existing, f) {
			in.Folders[i] = f
			continue
		}
		node, err := s.nodes.Get(f.NodeID)
		if err != nil {
			return httpx.BadRequest("Could not check %s: %v.", f.Path, err)
		}
		if f.Path == "" {
			return httpx.BadRequest("Choose a folder.")
		}
		l, err := node.Browse(ctx, f.Path)
		if err != nil {
			return httpx.BadRequest("Could not open %s: %v.", f.Path, err)
		}
		f.Path = l.Path // the node's tidy version
		in.Folders[i] = f
	}
	return nil
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) error {
	var in LibraryInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	l, err := s.Create(r.Context(), in, nil)
	if err != nil {
		return err
	}
	return httpx.Created(w, l)
}

// Create adds a library and queues its first scan. With an owner it is private.
func (s *Service) Create(ctx context.Context, in LibraryInput, owner *int64) (Library, error) {
	if !s.kindEnabled(in.Kind) {
		return Library{}, httpx.BadRequest("Choose what kind of library this is.")
	}
	if err := s.check(ctx, &in, nil); err != nil {
		return Library{}, err
	}
	var id int64
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO libraries (name, kind, owner_id, created_at) VALUES (?, ?, ?, ?) RETURNING id`, in.Name, in.Kind, owner, db.Now()).Scan(&id); err != nil {
			return err
		}
		return setFolders(ctx, tx, id, in.Folders)
	})
	if err != nil {
		return Library{}, err
	}
	if err := s.QueueScan(ctx, id, false); err != nil {
		return Library{}, err
	}
	return s.library(ctx, id)
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in LibraryInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	old, err := s.seen(ctx, auth.From(ctx), id)
	if err != nil {
		return err
	}
	if err := s.check(ctx, &in, old.Folders); err != nil {
		return err
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE libraries SET name = ? WHERE id = ?`, in.Name, id); err != nil {
			return err
		}
		return setFolders(ctx, tx, id, in.Folders)
	})
	if err != nil {
		return err
	}
	if err := s.refreshAvailable(ctx, id); err != nil {
		return err
	}
	if err := s.QueueScan(ctx, id, false); err != nil {
		return err
	}
	l, err := s.library(ctx, id)
	if err != nil {
		return err
	}
	return httpx.JSON(w, l)
}

func setFolders(ctx context.Context, tx *sql.Tx, lib int64, folders []Folder) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM library_paths WHERE library_id = ?`, lib); err != nil {
		return err
	}
	for _, f := range folders {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO library_paths (library_id, node_id, path) VALUES (?, ?, ?)`, lib, f.NodeID, f.Path); err != nil {
			return err
		}
	}
	// Files in a removed folder are hidden, and return if the folder is added back.
	_, err := tx.ExecContext(ctx, `UPDATE files SET missing_at = ? WHERE library_id = ? AND missing_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM library_paths p WHERE p.library_id = files.library_id AND p.node_id = files.node_id AND p.path = files.root)`, db.Now(), lib)
	return err
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.seen(r.Context(), auth.From(r.Context()), id); err != nil {
		return err
	}
	res, err := s.db.ExecContext(r.Context(), `DELETE FROM libraries WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.NotFound("That library was not found.")
	}
	s.hub.Publish(events.Event{Type: "library.deleted", Audience: events.Everyone, Data: map[string]int64{"libraryId": id}})
	return httpx.NoContent(w)
}

func (s *Service) handleScan(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.seen(r.Context(), auth.From(r.Context()), id); err != nil {
		return err
	}
	if err := s.QueueScan(r.Context(), id, r.URL.Query().Get("full") == "1"); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *Service) handleBrowse(w http.ResponseWriter, r *http.Request) error {
	node, err := s.nodes.Get(int64(httpx.QueryInt(r, "node", int(nodes.LocalID), 1, 1<<31-1)))
	if err != nil {
		return httpx.Unavailable("That computer is offline.")
	}
	l, err := node.Browse(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		return httpx.BadRequest("Could not open that folder: %v.", err)
	}
	return httpx.JSON(w, l)
}

const itemColumns = `i.id, i.library_id, i.parent_id, i.type, i.title, i.year, i.season, i.number, i.released, i.overview, i.rating,
	i.duration_ms, i.playable, i.extra, i.added_at,
	coalesce((SELECT coalesce(g.title, p.title) FROM items p LEFT JOIN items g ON g.id = p.parent_id WHERE p.id = i.parent_id), ''),
	coalesce(pr.position, 0), coalesce(pr.length, 0), coalesce(pr.completed, 0)`

const itemFrom = ` FROM items i JOIN libraries l ON l.id = i.library_id LEFT JOIN progress pr ON pr.item_id = i.id AND pr.user_id = ? `

// query runs SELECT itemColumns with the given tail. args follow the user id.
func (s *Service) query(ctx context.Context, u auth.User, tail string, args ...any) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemColumns+itemFrom+tail, append([]any{u.ID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var i Item
		var extra string
		if err := rows.Scan(&i.ID, &i.LibraryID, &i.ParentID, &i.Type, &i.Title, &i.Year, &i.Season, &i.Number, &i.Released, &i.Overview, &i.Rating,
			&i.DurationMs, &i.Playable, &extra, &i.AddedAt, &i.ParentTitle, &i.Position, &i.Length, &i.Completed); err != nil {
			return nil, err
		}
		i.Extra = json.RawMessage(extra)
		out = append(out, i)
	}
	return out, rows.Err()
}

// Item returns one item the user may see.
func (s *Service) Item(ctx context.Context, u auth.User, id int64) (Item, error) {
	where, args := s.visible(u)
	items, err := s.query(ctx, u, `WHERE i.id = ? AND `+where, append([]any{id}, args...)...)
	if err != nil {
		return Item{}, err
	}
	if len(items) == 0 {
		return Item{}, sql.ErrNoRows
	}
	return items[0], nil
}

// Files returns the versions of an item that are present.
func (s *Service) Files(ctx context.Context, u auth.User, itemID int64) ([]MediaFile, error) {
	ids, err := queryIDs(ctx, s.db, `SELECT f.id FROM item_files x JOIN files f ON f.id = x.file_id
		WHERE x.item_id = ? AND f.missing_at IS NULL ORDER BY f.size DESC, f.id`, itemID)
	if err != nil {
		return nil, err
	}
	out := []MediaFile{}
	for _, id := range ids {
		f, err := s.File(ctx, u, id)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *Service) handleItems(w http.ResponseWriter, r *http.Request) error {
	ctx, u, q := r.Context(), auth.From(r.Context()), r.URL.Query()
	where, args := s.visible(u)
	and := func(sql string, more ...any) { where, args = where+" AND "+sql, append(args, more...) }
	lib, text := httpx.QueryInt(r, "library", 0, 0, 1<<31-1), strings.TrimSpace(q.Get("search"))
	switch {
	case q.Get("tag") != "":
		and("EXISTS (SELECT 1 FROM item_tags t WHERE t.item_id = i.id AND t.kind = 'tag' AND t.value = ?)", q.Get("tag"))
	case q.Get("collection") != "":
		and(`EXISTS (SELECT 1 FROM collection_items x JOIN collections c ON c.id = x.collection_id
			WHERE x.item_id = i.id AND c.kind = 'collection' AND c.owner_id IS NULL AND c.name = ? COLLATE NOCASE)`, q.Get("collection"))
	case lib > 0:
		and("i.library_id = ?", lib)
	case text != "":
		hide, kinds := s.without(func(k Kind) bool { return k.NoSearch })
		and(hide, kinds...)
	default:
		hide, kinds := s.without(ownPage)
		and(hide, kinds...)
	}
	contains := func(t string) string {
		return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(t) + "%"
	}
	if text != "" {
		and(`i.type <> 'season' AND i.title LIKE ? ESCAPE '\'`, contains(text))
	} else if t := q.Get("type"); t != "" {
		and("i.type = ?", t)
	} else if q.Get("tag") == "" && q.Get("collection") == "" {
		and("+i.parent_id IS NULL") // the + keeps SQLite to one library's items
	}
	if t := strings.TrimSpace(q.Get("title")); t != "" {
		and(`i.title LIKE ? ESCAPE '\'`, contains(t))
	}
	if g := q.Get("genre"); g != "" {
		and(hasGenre, g)
	}
	if y := httpx.QueryInt(r, "year", 0, 0, 9999); y > 0 {
		and("i.year = ?", y)
	}
	if d := httpx.QueryInt(r, "decade", 0, 0, 9999); d > 0 {
		and("i.year BETWEEN ? AND ?", d, d+9)
	}
	if v := q.Get("rating"); v != "" {
		and("i.rating = ?", v)
	}
	switch q.Get("watched") {
	case "yes":
		and("NOT " + forUser(unwatched, u))
	case "no":
		and(forUser(unwatched, u))
	}
	if c, ok := qualities[q.Get("quality")]; ok {
		and(hasFile(c))
	}
	if c, ok := codecs[q.Get("codec")]; ok {
		and(hasFile(c))
	}
	if q.Get("hdr") == "yes" {
		and(hasFile(`json_extract(f.probe, '$.video.hdr') = 1`))
	}
	switch q.Get("missing") {
	case "poster":
		and("NOT EXISTS (SELECT 1 FROM item_images p WHERE p.item_id = i.id AND p.kind = 'poster') AND NOT EXISTS (SELECT 1 FROM item_pictures p WHERE p.item_id = i.id AND p.kind = 'poster')")
	case "match":
		and("NOT EXISTS (SELECT 1 FROM item_external_ids e WHERE e.item_id = i.id)")
	case "overview":
		and("i.overview = ''")
	}
	rules, err := ParseRules(r)
	if err != nil {
		return err
	}
	sql, more, err := s.Where(u, rules)
	if err != nil {
		return err
	}
	and(sql, more...)
	order := SortFrom(r)
	if q.Get("only") == "ids" { // for choosing every title at once
		return s.OnlyIDs(w, r, `FROM items i JOIN libraries l ON l.id = i.library_id WHERE `+where, args)
	}
	var p Page
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM items i JOIN libraries l ON l.id = i.library_id WHERE `+where, args...).Scan(&p.Total); err != nil {
		return err
	}
	p.Items, err = s.query(ctx, u, "WHERE "+where+" ORDER BY "+order+" LIMIT ? OFFSET ?",
		append(args, httpx.QueryInt(r, "limit", 100, 1, 500), httpx.QueryInt(r, "offset", 0, 0, 1<<31-1))...)
	if err != nil {
		return err
	}
	return httpx.JSON(w, p)
}

func (s *Service) handleItem(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	d := ItemDetail{Ancestors: []Item{}}
	if d.Item, err = s.Item(ctx, u, id); err != nil {
		return err
	}
	where, args := s.visible(u)
	if d.Children, err = s.query(ctx, u, "WHERE i.parent_id = ? AND "+where+" ORDER BY i.season, i.number, i.released, i.sort_title, i.id", append([]any{id}, args...)...); err != nil {
		return err
	}
	for p := d.ParentID; p != nil; {
		up, err := s.Item(ctx, u, *p)
		if err != nil {
			return err
		}
		d.Ancestors = append([]Item{up}, d.Ancestors...)
		p = up.ParentID
	}
	if d.Files, err = s.Files(ctx, u, id); err != nil {
		return err
	}
	for i := range d.Files {
		d.Files[i].Name = path.Base(d.Files[i].Location.Rel)
		if !u.Admin() {
			d.Files[i].Location = nil
		}
	}
	if d.Genres, err = strs(ctx, s.db, tagsQuery, id, "genre"); err != nil {
		return err
	}
	if d.Tags, err = strs(ctx, s.db, tagsQuery, id, "tag"); err != nil {
		return err
	}
	if d.Collections, err = strs(ctx, s.db, collectionsQuery, id); err != nil {
		return err
	}
	if d.Studios, err = strs(ctx, s.db, tagsQuery, id, "studio"); err != nil {
		return err
	}
	if d.People, err = s.people(ctx, id); err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT CASE WHEN edited & ? THEN sort_title ELSE '' END, original_title, tagline FROM items WHERE id = ?`, lockSort, id).Scan(&d.SortTitle, &d.OriginalTitle, &d.Tagline); err != nil {
		return err
	}
	return httpx.JSON(w, d)
}

// people lists who worked on a title, cast last.
func (s *Service) people(ctx context.Context, id int64) ([]Person, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.name, x.role, x.character FROM item_people x JOIN people p ON p.id = x.person_id WHERE x.item_id = ? ORDER BY x.role = 'actor', x.position`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Person{}
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.Name, &p.Role, &p.Character); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) handleHome(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	where, args := s.visible(u)
	var h Home
	var err error
	// Starting from the few items in progress, rather than from every item.
	if h.Continue, err = s.query(ctx, u, "WHERE i.id IN (SELECT item_id FROM progress WHERE user_id = ? AND completed = 0 AND position > 0) AND "+where+" ORDER BY pr.updated_at DESC LIMIT 20",
		append([]any{u.ID}, args...)...); err != nil {
		return err
	}
	if h.NextUp, err = s.nextUp(ctx, u); err != nil {
		return err
	}
	// A whole season arriving at once counts as one new thing: its show.
	hide, kinds := s.without(ownPage)
	if h.Recent, err = s.query(ctx, u, `WHERE +i.parent_id IS NULL AND `+where+` AND `+hide+` ORDER BY i.added_at DESC, i.id DESC LIMIT 30`, append(args, kinds...)...); err != nil {
		return err
	}
	if err := s.rows(ctx, u, &h); err != nil {
		return err
	}
	return httpx.JSON(w, h)
}

const hasGenre = "EXISTS (SELECT 1 FROM item_tags g WHERE g.item_id = i.id AND g.kind = 'genre' AND g.value = ?)"

// unwatched is true when the item, or anything below it, has not been watched.
// forUser fills in {user}. A show is two levels above its episodes.
const unwatched = `(CASE WHEN i.playable = 1
	THEN NOT EXISTS (SELECT 1 FROM progress w WHERE w.user_id = {user} AND w.item_id = i.id AND w.completed = 1)
	ELSE EXISTS (SELECT 1 FROM items c LEFT JOIN items e ON e.parent_id = c.id JOIN items x ON x.id = coalesce(e.id, c.id)
		WHERE c.parent_id = i.id AND x.playable = 1 AND x.available = 1
		AND NOT EXISTS (SELECT 1 FROM progress w WHERE w.user_id = {user} AND w.item_id = x.id AND w.completed = 1)) END)`

// Black bars are often cut from films, so the width counts as much as the height.
var qualities = map[string]string{
	"4k":   "(json_extract(f.probe, '$.video.width') >= 3200 OR json_extract(f.probe, '$.video.height') >= 1800)",
	"1080": "(json_extract(f.probe, '$.video.width') BETWEEN 1800 AND 3199 OR json_extract(f.probe, '$.video.height') BETWEEN 900 AND 1799) AND json_extract(f.probe, '$.video.width') < 3200",
	"720":  "json_extract(f.probe, '$.video.width') BETWEEN 1100 AND 1799 AND json_extract(f.probe, '$.video.height') < 900",
	"sd":   "json_extract(f.probe, '$.video.width') < 1100 AND json_extract(f.probe, '$.video.height') < 700",
}

var codecs = map[string]string{
	"h264":  "json_extract(f.probe, '$.video.codec') = 'h264'",
	"hevc":  "json_extract(f.probe, '$.video.codec') = 'hevc'",
	"av1":   "json_extract(f.probe, '$.video.codec') = 'av1'",
	"other": "json_extract(f.probe, '$.video.codec') NOT IN ('h264','hevc','av1')",
}

// below lists an item and everything under it, up to a show's episodes.
const below = `SELECT i.id UNION ALL SELECT c.id FROM items c WHERE c.parent_id = i.id
	UNION ALL SELECT e.id FROM items c JOIN items e ON e.parent_id = c.id WHERE c.parent_id = i.id`

// hasFile is true when any file of the item matches.
func hasFile(condition string) string {
	return "EXISTS (SELECT 1 FROM item_files x JOIN files f ON f.id = x.file_id WHERE x.item_id IN (" + below + ") AND f.missing_at IS NULL AND " + condition + ")"
}

// sorts are the orders a list of titles can have: what to sort by, which way is
// usual, and whether titles without a value come last.
var sorts = map[string]struct{ sql, usual, none string }{
	"added":      {"i.added_at", "desc", ""},
	"year":       {"i.year", "desc", "i.year = 0"},
	"released":   {"i.released", "desc", "i.released = ''"},
	"rating":     {"age_of(i.rating)", "asc", "age_of(i.rating) < 0"}, // the age a title is rated for
	"size":       {sizes, "desc", ""},
	"bitrate":    {rates, "desc", ""},
	"resolution": {widths, "desc", ""},
	"duration":   {"i.duration_ms", "desc", "i.duration_ms = 0"},
	"myrating":   {ownScore, "desc", ownScore + " = 0"},
	"plays":      {plays, "desc", ""},
	"played":     {lastPlay, "desc", ""},
	"unwatched": {`(SELECT count(*) FROM items e WHERE e.id IN (` + below + `) AND e.playable = 1 AND e.available = 1
		AND NOT EXISTS (SELECT 1 FROM progress w WHERE w.user_id = {user} AND w.item_id = e.id AND w.completed = 1))`, "desc", ""},
	"latest": {"(SELECT max(e.added_at) FROM items e WHERE e.id IN (" + below + ") AND e.playable = 1 AND e.available = 1)", "desc", ""},
}

// sortOrder returns the ORDER BY for a sort. Each has its usual direction,
// which order can turn round. seed keeps a random order the same between pages.
func sortOrder(u auth.User, sort, order string, seed int) string {
	if order != "asc" && order != "desc" {
		order = "asc"
		if v, ok := sorts[sort]; ok {
			order = v.usual
		}
	}
	if sort == "random" {
		return "(i.id * " + strconv.Itoa(seed%100000*2+7919) + " + " + strconv.Itoa(seed) + ") % 1000003, i.id"
	}
	v, ok := sorts[sort]
	if !ok {
		return "i.sort_title " + order + ", i.year " + order + ", i.id " + order
	}
	out := v.sql + " " + order + " NULLS LAST, "
	if v.none != "" {
		out = v.none + ", " + out
	}
	if sort == "added" {
		return forUser(out, u) + "i.id " + order
	}
	return forUser(out, u) + "i.sort_title, i.season, i.number, i.id"
}

// SortFrom is the ORDER BY that a request asks for, for a module's own list.
func SortFrom(r *http.Request) string {
	q := r.URL.Query()
	return sortOrder(auth.From(r.Context()), q.Get("sort"), q.Get("order"), httpx.QueryInt(r, "seed", int(time.Now().Unix()), 0, 1<<31-1))
}

// OnlyIDs answers with the ids of a list, to choose every title at once. from
// is the rest of the query, on the items table i.
func (s *Service) OnlyIDs(w http.ResponseWriter, r *http.Request, from string, args []any) error {
	ids, err := queryIDs(r.Context(), s.db, `SELECT i.id `+from+` ORDER BY i.sort_title, i.id LIMIT ?`, append(slices.Clone(args), mostAtOnce)...)
	if err != nil {
		return err
	}
	if ids == nil {
		ids = []int64{}
	}
	return httpx.JSON(w, IDs{ids})
}

// topLevel returns SQL for the titles of one library, or of every library that
// uses the normal poster pages.
func (s *Service) topLevel(u auth.User, lib int) (string, []any) {
	where, args := s.visible(u)
	if lib > 0 {
		return where + " AND i.library_id = ? AND +i.parent_id IS NULL", append(args, lib)
	}
	hide, kinds := s.without(ownPage)
	return where + " AND " + hide + " AND +i.parent_id IS NULL", append(args, kinds...)
}

func (s *Service) filters(ctx context.Context, u auth.User, lib int) (Filters, error) {
	where, args := s.topLevel(u, lib)
	const from = " FROM items i JOIN libraries l ON l.id = i.library_id "
	count := func(sql string) ([]Count, error) {
		rows, err := s.db.QueryContext(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []Count{}
		for rows.Next() {
			var c Count
			if err := rows.Scan(&c.Value, &c.Count); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	}
	var f Filters
	var err error
	if f.Genres, err = count("SELECT t.value, count(*)" + from + "JOIN item_tags t ON t.item_id = i.id AND t.kind = 'genre' WHERE " + where + " GROUP BY t.value ORDER BY t.value"); err != nil {
		return f, err
	}
	if f.Years, err = count("SELECT i.year, count(*)" + from + "WHERE i.year > 0 AND " + where + " GROUP BY i.year ORDER BY i.year DESC"); err != nil {
		return f, err
	}
	f.Ratings, err = count("SELECT i.rating, count(*)" + from + "WHERE i.rating <> '' AND " + where + " GROUP BY i.rating ORDER BY age_of(i.rating), i.rating")
	return f, err
}

func (s *Service) handleFilters(w http.ResponseWriter, r *http.Request) error {
	f, err := s.filters(r.Context(), auth.From(r.Context()), httpx.QueryInt(r, "library", 0, 0, 1<<31-1))
	if err != nil {
		return err
	}
	return httpx.JSON(w, f)
}

// rows fills the start page's library and genre strips. Kinds with their own
// page, or kept out of search, stay off it.
func (s *Service) rows(ctx context.Context, u auth.User, h *Home) error {
	h.Libraries, h.Genres = []Row{}, []Row{}
	newest := func(row Row, where string, args []any) (Row, error) {
		var err error
		row.Items, err = s.query(ctx, u, "WHERE "+where+" ORDER BY i.added_at DESC, i.id DESC LIMIT 20", args...)
		return row, err
	}
	a, args := u.LibraryFilter("id")
	rows, err := s.db.QueryContext(ctx, "SELECT id, name, kind FROM libraries WHERE "+a+" ORDER BY name", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var libs []Row
	for rows.Next() {
		var row Row
		var kind string
		if err := rows.Scan(&row.LibraryID, &row.Title, &kind); err != nil {
			return err
		}
		if k := s.kinds[kind]; s.kindEnabled(kind) && !u.Blocked(k.Module) && k.Page == "" && !k.NoSearch {
			libs = append(libs, row)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, row := range libs {
		where, args := s.topLevel(u, int(row.LibraryID))
		row, err := newest(row, where, args)
		if err != nil {
			return err
		}
		if len(row.Items) > 0 {
			h.Libraries = append(h.Libraries, row)
		}
	}
	f, err := s.filters(ctx, u, 0)
	if err != nil {
		return err
	}
	slices.SortStableFunc(f.Genres, func(a, b Count) int { return b.Count - a.Count })
	for _, g := range f.Genres {
		if len(h.Genres) == 4 || g.Count < 2 {
			break
		}
		where, args := s.topLevel(u, 0)
		row, err := newest(Row{Title: g.Value, Genre: g.Value}, where+" AND "+hasGenre, append(args, g.Value))
		if err != nil {
			return err
		}
		h.Genres = append(h.Genres, row)
	}
	return nil
}

// nextUp finds the first unwatched episode after the last one finished in each
// show, most recently watched show first. Specials (season 0) are left out.
func (s *Service) nextUp(ctx context.Context, u auth.User) ([]Item, error) {
	where, args := s.visible(u)
	all := append([]any{u.ID}, args...)
	return s.query(ctx, u, `JOIN items sn ON sn.id = i.parent_id
		JOIN (SELECT sn.parent_id AS show_id, max(e.season * 100000 + e.number) AS last, max(p.updated_at) AS at
			FROM progress p JOIN items e ON e.id = p.item_id JOIN items sn ON sn.id = e.parent_id
			WHERE p.user_id = ? AND p.completed = 1 AND e.type = 'episode' AND e.season > 0 GROUP BY sn.parent_id) w ON w.show_id = sn.parent_id
		WHERE i.type = 'episode' AND i.season > 0 AND coalesce(pr.completed, 0) = 0 AND coalesce(pr.position, 0) = 0 AND `+where+`
			AND i.season * 100000 + i.number = (SELECT min(n.season * 100000 + n.number) FROM items n JOIN items ns ON ns.id = n.parent_id
				WHERE ns.parent_id = w.show_id AND n.type = 'episode' AND n.available = 1 AND n.season * 100000 + n.number > w.last)
		GROUP BY i.id ORDER BY w.at DESC LIMIT 20`, all...)
}

func (s *Service) handleProgress(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in ProgressInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.Position < 0 || in.Length <= 0 {
		return httpx.BadRequest("Send a position and a length.")
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if item, err := s.Item(ctx, u, id); err != nil {
		return err
	} else if !item.Playable {
		return httpx.BadRequest("That item cannot be played.")
	}
	in.Position = min(in.Position, in.Length)
	done := in.Position*100 >= in.Length*92 // the last 8% is usually credits
	position := in.Position
	if done {
		position = 0
	}
	// Nothing is remembered about what is watched in a closed (adult) library.
	// Reaching the end counts as one play, however often the end is reported.
	_, err = s.db.ExecContext(ctx, `INSERT INTO progress (user_id, item_id, position, length, completed, plays, updated_at) SELECT ?1, ?2, ?3, ?4, ?5, ?5, ?6
		WHERE NOT EXISTS (SELECT 1 FROM items i JOIN libraries l ON l.id = i.library_id WHERE i.id = ?2 AND l.closed = 1)
		ON CONFLICT DO UPDATE SET position = excluded.position, length = excluded.length, updated_at = excluded.updated_at,
			plays = progress.plays + (excluded.completed = 1 AND progress.position > 0),
			completed = max(excluded.completed, progress.completed AND excluded.position * 20 < excluded.length)`,
		u.ID, id, position, in.Length, done, db.Now())
	if err != nil {
		return err
	}
	s.progressed()
	return httpx.NoContent(w)
}

func (s *Service) handleWatched(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in WatchedInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if _, err := s.Item(ctx, u, id); err != nil {
		return err
	}
	if err := s.setWatched(ctx, u, id, in.Completed); err != nil {
		return err
	}
	s.progressed()
	return httpx.NoContent(w)
}

func (s *Service) progressed() {
	if s.OnProgress != nil {
		s.OnProgress()
	}
}

// setWatched marks an item and everything below it.
func (s *Service) setWatched(ctx context.Context, u auth.User, id int64, completed bool) error {
	const below = `WITH RECURSIVE t(id) AS (SELECT ?1 UNION ALL SELECT i.id FROM items i JOIN t ON i.parent_id = t.id) `
	if !completed {
		_, err := s.db.ExecContext(ctx, below+`DELETE FROM progress WHERE user_id = ?2 AND item_id IN (SELECT id FROM t)`, id, u.ID)
		return err
	}
	_, err := s.db.ExecContext(ctx, below+`INSERT INTO progress (user_id, item_id, length, completed, plays, updated_at)
		SELECT ?2, i.id, i.duration_ms, 1, 1, ?3 FROM items i JOIN t ON t.id = i.id JOIN libraries l ON l.id = i.library_id AND l.closed = 0 WHERE i.playable = 1
		ON CONFLICT DO UPDATE SET completed = 1, position = 0, plays = max(progress.plays, 1), updated_at = excluded.updated_at`, id, u.ID, db.Now())
	return err
}

// handleForgetPlace drops where you were. Whether you watched it, and how often,
// is kept.
func (s *Service) handleForgetPlace(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if _, err := s.Item(ctx, u, id); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE progress SET position = 0 WHERE user_id = ? AND item_id = ?`, u.ID, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
