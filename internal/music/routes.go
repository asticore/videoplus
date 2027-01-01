package music

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/settings"
)

// Artist is one artist of the library.
type Artist struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Albums int    `json:"albums"`
	Image  bool   `json:"image"`
}

// Album is one album of the library.
type Album struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	ArtistID int64  `json:"artistId"`
	Artist   string `json:"artist"`
	Year     int    `json:"year"`
	Kind     string `json:"kind"` // album, ep, single, live and so on, or "" when not known
	Image    bool   `json:"image"`
	Matched  bool   `json:"matched"` // with MusicBrainz
}

// Song is one track.
type Song struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	ArtistID   int64  `json:"artistId"` // of the album
	Album      string `json:"album"`
	AlbumID    int64  `json:"albumId"`
	Disc       int    `json:"disc"`
	Number     int    `json:"number"`
	DurationMs int64  `json:"durationMs"`
	FileID     int64  `json:"fileId"`
	Codec      string `json:"codec"`
	Bitrate    int64  `json:"bitrate"`
	Plays      int    `json:"plays"` // by you
	Image      bool   `json:"image"` // the album has a cover
}

type ArtistPage struct {
	Artists []Artist `json:"artists"`
	Total   int      `json:"total"`
}

type AlbumPage struct {
	Albums []Album `json:"albums"`
	Total  int     `json:"total"`
}

type SongPage struct {
	Songs []Song `json:"songs"`
	Total int    `json:"total"`
}

// ArtistDetail is an artist's own page.
type ArtistDetail struct {
	Artist
	List []Album `json:"list"`
}

// AlbumDetail is an album's own page.
type AlbumDetail struct {
	Album
	Released string   `json:"released"`
	Genres   []string `json:"genres"`
	Songs    []Song   `json:"songs"`
}

// Candidate is an album on MusicBrainz that may be the right one.
type Candidate struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Released string `json:"released"`
	Kind     string `json:"kind"`
	About    string `json:"about"`
}

type MatchInput struct {
	ID string `json:"id"` // empty when it is not on MusicBrainz
}

// kindsOfRecord are the choices for Settings.Types.
var kindsOfRecord = []string{"album", "ep", "single", "live", "compilation", "soundtrack", "remix", "dj-mix", "mixtape/street", "demo", "spokenword", "audiobook", "interview", "audio drama", "field recording", "broadcast", "other"}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/music/artists", Access: httpx.User, Summary: "Artists. Query: search, rules, sort, order, seed, offset, limit, only=ids", Resp: ArtistPage{}, Handle: s.handleArtists},
		{Method: "GET", Path: "/api/music/artists/{id}", Access: httpx.User, Summary: "An artist with their albums", Resp: ArtistDetail{}, Handle: s.handleArtist},
		{Method: "GET", Path: "/api/music/albums", Access: httpx.User, Summary: "Albums. Query: search, rules, sort (also artist), order, seed, offset, limit, only=ids", Resp: AlbumPage{}, Handle: s.handleAlbums},
		{Method: "GET", Path: "/api/music/albums/{id}", Access: httpx.User, Summary: "An album with its songs", Resp: AlbumDetail{}, Handle: s.handleAlbum},
		{Method: "GET", Path: "/api/music/albums/{id}/candidates", Access: httpx.Admin, Summary: "What an album may be on MusicBrainz. Query: term", Resp: []Candidate{}, Handle: s.handleCandidates},
		{Method: "PUT", Path: "/api/music/albums/{id}/match", Access: httpx.Admin, Summary: "Say which album on MusicBrainz it is", Req: MatchInput{}, Handle: s.handleMatch},
		{Method: "GET", Path: "/api/music/songs", Access: httpx.User, Summary: "Songs. Query: search, artist, ids (such as 1,2), rules, sort (also artist and album), order, seed, offset, limit, only=ids", Resp: SongPage{}, Handle: s.handleSongs},
		{Method: "GET", Path: "/api/music/songs/{id}/lyrics", Access: httpx.User, Summary: "The text of a song, with times when known", Resp: Lyrics{}, Handle: s.handleLyrics},
		{Method: "POST", Path: "/api/music/songs/{id}/played", Access: httpx.User, Summary: "Count one play", Handle: s.handlePlayed},
		{Method: "GET", Path: "/api/music/files/{id}/parts", Access: httpx.User, Summary: "Where the pieces of a song are, to play songs without gaps", Resp: Parts{}, Handle: s.handleParts},
		{Method: "GET", Path: "/api/music/files/{id}/audio", Access: httpx.User, Summary: "A song as FLAC in MP4. Supports ranges", Handle: s.handleAudio},
		{Method: "POST", Path: "/api/music/tags/preview", Access: httpx.Admin, Summary: "What changes when files get the tags that the library shows", Req: RetagInput{}, Resp: Retags{}, Handle: s.handlePreviewTags},
		{Method: "POST", Path: "/api/music/tags", Access: httpx.Admin, Summary: "Write those tags into files", Req: RetagFiles{}, Resp: []Retag{}, Handle: s.handleWriteTags},
		{Method: "POST", Path: "/api/music/tags/undo", Access: httpx.Admin, Summary: "Put back the tags files had before Video Plus first changed them", Req: RetagFiles{}, Resp: []Retag{}, Handle: s.handleUndoTags},
		{Method: "GET", Path: "/api/music/settings", Access: httpx.Admin, Summary: "Music settings", Resp: Settings{}, Handle: s.handleSettings},
		{Method: "PUT", Path: "/api/music/settings", Access: httpx.Admin, Summary: "Change music settings", Req: Settings{}, Resp: Settings{}, Handle: s.handleSaveSettings},
	}
}

// filter collects the conditions of a query on the items table i.
type filter struct {
	where string
	args  []any
}

// see limits a query to what the user may see.
func see(u auth.User, kind string) *filter {
	w, args := u.LibraryFilter("i.library_id")
	return &filter{`i.type = ? AND i.available = 1 AND l.kind = 'music' AND ` + w, append([]any{kind}, args...)}
}

func (f *filter) and(sql string, args ...any) *filter {
	f.where, f.args = f.where+" AND "+sql, append(f.args, args...)
	return f
}

// search looks for every word in any of the columns.
func (f *filter) search(text string, columns ...string) *filter {
	for _, w := range strings.Fields(text) {
		w = "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(w) + "%"
		var or []string
		var args []any
		for _, c := range columns {
			or, args = append(or, c+` LIKE ? ESCAPE '\'`), append(args, w)
		}
		f.and("("+strings.Join(or, " OR ")+")", args...)
	}
	return f
}

const hasImage = `EXISTS (SELECT 1 FROM item_images p WHERE p.kind = 'poster' AND p.item_id = `

const (
	artistTables = ` FROM items i JOIN libraries l ON l.id = i.library_id WHERE `
	albumTables  = ` FROM items i JOIN libraries l ON l.id = i.library_id JOIN items a ON a.id = i.parent_id WHERE `
	songTables   = ` FROM items i JOIN libraries l ON l.id = i.library_id JOIN items b ON b.id = i.parent_id JOIN items a ON a.id = b.parent_id WHERE `
)

// page runs a list and counts all there is.
func page[T any](ctx context.Context, s *service, columns, tables string, f *filter, order string, limit, offset int, scan func(*sql.Rows, *T) error, more ...any) ([]T, int, error) {
	total := 0
	if err := s.db.QueryRowContext(ctx, `SELECT count(*)`+tables+f.where, f.args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+tables+f.where+` ORDER BY `+order+` LIMIT ? OFFSET ?`, slices.Concat(more, f.args, []any{limit, offset})...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var v T
		if err := scan(rows, &v); err != nil {
			return nil, 0, err
		}
		out = append(out, v)
	}
	return out, total, rows.Err()
}

// chosen adds the filters a person chose.
func (s *service) chosen(r *http.Request, f *filter) error {
	rules, err := library.ParseRules(r)
	if err != nil {
		return err
	}
	sql, args, err := s.lib.Where(auth.From(r.Context()), rules)
	if err != nil {
		return err
	}
	f.and(sql, args...)
	return nil
}

// sorted is the ORDER BY of a list. own holds the orders that only music has.
func sorted(r *http.Request, own map[string]string) string {
	q := r.URL.Query()
	if o, ok := own[q.Get("sort")]; ok {
		if q.Get("order") == "desc" {
			o = strings.Replace(o, ",", " DESC,", 1)
		}
		return o
	}
	return library.SortFrom(r)
}

func (s *service) artists(ctx context.Context, f *filter, order string, limit, offset int) ([]Artist, int, error) {
	return page(ctx, s, `i.id, i.title, (SELECT count(*) FROM items b WHERE b.parent_id = i.id AND b.available = 1), `+hasImage+`i.id)`, artistTables, f, order, limit, offset,
		func(r *sql.Rows, a *Artist) error { return r.Scan(&a.ID, &a.Name, &a.Albums, &a.Image) })
}

func (s *service) albums(ctx context.Context, f *filter, order string, limit, offset int, more ...any) ([]Album, int, error) {
	return page(ctx, s, `i.id, i.title, a.id, a.title, i.year, coalesce(json_extract(i.extra, '$.kind'), ''), `+hasImage+`i.id), EXISTS (SELECT 1 FROM item_external_ids e WHERE e.item_id = i.id AND e.source = '`+source+`')`,
		albumTables, f, order, limit, offset, func(r *sql.Rows, a *Album) error {
			return r.Scan(&a.ID, &a.Title, &a.ArtistID, &a.Artist, &a.Year, &a.Kind, &a.Image, &a.Matched)
		}, more...)
}

func (s *service) songs(ctx context.Context, u auth.User, f *filter, order string, limit, offset int) ([]Song, int, error) {
	// The best version of a song is the largest file.
	file := func(what string) string {
		return `coalesce((SELECT ` + what + ` FROM item_files x JOIN files c ON c.id = x.file_id WHERE x.item_id = i.id AND c.missing_at IS NULL ORDER BY c.size DESC, c.id LIMIT 1), `
	}
	return page(ctx, s, `i.id, i.title, coalesce(nullif(json_extract(i.extra, '$.artist'), ''), a.title), a.id, b.title, b.id, coalesce(i.season, 1), coalesce(i.number, 0), i.duration_ms, `+
		file("c.id")+`0), `+file("json_extract(c.probe, '$.audio[0].codec')")+`''), `+file("json_extract(c.probe, '$.bitrate')")+`0),
		coalesce((SELECT plays FROM progress p WHERE p.item_id = i.id AND p.user_id = ?), 0), `+hasImage+`b.id)`,
		songTables, f, order, limit, offset, func(r *sql.Rows, t *Song) error {
			return r.Scan(&t.ID, &t.Title, &t.Artist, &t.ArtistID, &t.Album, &t.AlbumID, &t.Disc, &t.Number, &t.DurationMs, &t.FileID, &t.Codec, &t.Bitrate, &t.Plays, &t.Image)
		}, u.ID)
}

func span(r *http.Request, def int) (limit, offset int) {
	return httpx.QueryInt(r, "limit", def, 1, 500), httpx.QueryInt(r, "offset", 0, 0, 1<<31-1)
}

func (s *service) handleArtists(w http.ResponseWriter, r *http.Request) error {
	limit, offset := span(r, 100)
	f := see(auth.From(r.Context()), "artist").search(r.URL.Query().Get("search"), "i.title")
	if err := s.chosen(r, f); err != nil {
		return err
	}
	if r.URL.Query().Get("only") == "ids" {
		return s.lib.OnlyIDs(w, r, artistTables+f.where, f.args)
	}
	l, n, err := s.artists(r.Context(), f, sorted(r, nil), limit, offset)
	if err != nil {
		return err
	}
	return httpx.JSON(w, ArtistPage{l, n})
}

func (s *service) handleArtist(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	l, _, err := s.artists(ctx, see(u, "artist").and("i.id = ?", id), "i.id", 1, 0)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return httpx.NotFound("That artist was not found.")
	}
	d := ArtistDetail{Artist: l[0]}
	if d.List, _, err = s.albums(ctx, see(u, "album").and("i.parent_id = ?", id), `i.year DESC, i.released DESC, i.sort_title`, 2000, 0); err != nil {
		return err
	}
	return httpx.JSON(w, d)
}

func (s *service) handleAlbums(w http.ResponseWriter, r *http.Request) error {
	limit, offset := span(r, 100)
	ctx, u, q := r.Context(), auth.From(r.Context()), r.URL.Query()
	f := see(u, "album").search(q.Get("search"), "i.title", "a.title")
	if err := s.chosen(r, f); err != nil {
		return err
	}
	if q.Get("only") == "ids" {
		return s.lib.OnlyIDs(w, r, albumTables+f.where, f.args)
	}
	if q.Get("sort") == "played" {
		f.and(`EXISTS (SELECT 1 FROM progress p JOIN items t ON t.id = p.item_id WHERE t.parent_id = i.id AND p.plays > 0 AND p.user_id = ?)`, u.ID)
	}
	order := sorted(r, map[string]string{"artist": `a.sort_title, i.year, i.sort_title, i.id`})
	l, n, err := s.albums(ctx, f, order, limit, offset)
	if err != nil {
		return err
	}
	return httpx.JSON(w, AlbumPage{l, n})
}

func (s *service) handleAlbum(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	l, _, err := s.albums(ctx, see(u, "album").and("i.id = ?", id), "i.id", 1, 0)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return httpx.NotFound("That album was not found.")
	}
	d := AlbumDetail{Album: l[0], Genres: []string{}}
	if d.Songs, _, err = s.songs(ctx, u, see(u, "track").and("i.parent_id = ?", id), `i.season, i.number, i.sort_title, i.id`, 2000, 0); err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT released FROM items WHERE id = ?`, id).Scan(&d.Released); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT value FROM item_tags WHERE item_id = ? AND kind = 'genre' ORDER BY value LIMIT 5`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			return err
		}
		d.Genres = append(d.Genres, g)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, d)
}

func (s *service) handleSongs(w http.ResponseWriter, r *http.Request) error {
	limit, offset := span(r, 100)
	ctx, u, q := r.Context(), auth.From(r.Context()), r.URL.Query()
	f := see(u, "track").search(q.Get("search"), "i.title", "a.title", "b.title", "coalesce(json_extract(i.extra, '$.artist'), '')")
	if id := httpx.QueryInt(r, "artist", 0, 0, 1<<31-1); id > 0 {
		f.and("a.id = ?", id)
	}
	if ids := q.Get("ids"); ids != "" {
		f.and("i.id IN (SELECT value FROM json_each(?))", "["+ids+"]")
		if !json.Valid([]byte("[" + ids + "]")) {
			return httpx.BadRequest("Name the songs by their numbers, such as 1,2.")
		}
	}
	if err := s.chosen(r, f); err != nil {
		return err
	}
	if q.Get("only") == "ids" {
		return s.lib.OnlyIDs(w, r, songTables+f.where, f.args)
	}
	own := map[string]string{"artist": `a.sort_title, b.year, b.sort_title, b.id, i.season, i.number, i.id`, "album": `b.sort_title, b.id, i.season, i.number, i.id`}
	if httpx.QueryInt(r, "artist", 0, 0, 1<<31-1) > 0 {
		own["album"] = `b.year, b.sort_title, b.id, i.season, i.number, i.id` // one artist's albums in order
	}
	if q.Get("sort") == "played" { // the songs played most, as the apps show them
		f.and(`EXISTS (SELECT 1 FROM progress p WHERE p.item_id = i.id AND p.user_id = ? AND p.plays > 0)`, u.ID)
		own["played"] = `(SELECT p.plays FROM progress p WHERE p.item_id = i.id AND p.user_id = ` + itoa(u.ID) + `) DESC, i.sort_title, i.id`
	}
	order := sorted(r, own)
	l, n, err := s.songs(ctx, u, f, order, limit, offset)
	if err != nil {
		return err
	}
	return httpx.JSON(w, SongPage{l, n})
}

// song returns a track the user may see, with its best file.
func (s *service) song(r *http.Request) (library.Item, library.MediaFile, error) {
	var f library.MediaFile
	id, err := httpx.ID(r, "id")
	if err != nil {
		return library.Item{}, f, err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	t, err := s.lib.Item(ctx, u, id)
	if err != nil {
		return t, f, err
	}
	files, err := s.lib.Files(ctx, u, id)
	if err != nil {
		return t, f, err
	}
	if t.Type != "track" || len(files) == 0 {
		return t, f, httpx.NotFound("That song was not found.")
	}
	return t, files[0], nil
}

func (s *service) handleLyrics(w http.ResponseWriter, r *http.Request) error {
	t, f, err := s.song(r)
	if err != nil {
		return err
	}
	l, err := s.lyrics(r.Context(), t, f)
	if err != nil {
		var known *httpx.Error
		if errors.As(err, &known) || r.Context().Err() != nil {
			return err
		}
		s.log.Warn("could not look up lyrics", "error", err)
		return httpx.Unavailable("The lyrics service can't be reached right now.")
	}
	return httpx.JSON(w, l)
}

func (s *service) handlePlayed(w http.ResponseWriter, r *http.Request) error {
	t, _, err := s.song(r)
	if err != nil {
		return err
	}
	// A position of 0 keeps songs out of Continue watching.
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO progress (user_id, item_id, length, completed, plays, updated_at) VALUES (?, ?, ?, 1, 1, ?)
		ON CONFLICT DO UPDATE SET plays = progress.plays + 1, completed = 1, position = 0, updated_at = excluded.updated_at`, auth.From(r.Context()).ID, t.ID, t.DurationMs, db.Now()); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) file(r *http.Request) (string, int64, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return "", 0, err
	}
	f, err := s.lib.File(r.Context(), auth.From(r.Context()), id)
	if err != nil {
		return "", 0, err
	}
	if !slices.Contains(extensions, strings.ToLower(ext(f.Name))) {
		return "", 0, httpx.NotFound("That song was not found.")
	}
	p, err := s.prepared(r.Context(), f)
	return p, id, err
}

func (s *service) handleParts(w http.ResponseWriter, r *http.Request) error {
	file, id, err := s.file(r)
	if err != nil {
		return err
	}
	p, err := parts(file)
	if err != nil {
		return err
	}
	p.URL = "/api/music/files/" + itoa(id) + "/audio"
	return httpx.JSON(w, p)
}

func (s *service) handleAudio(w http.ResponseWriter, r *http.Request) error {
	file, _, err := s.file(r)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "audio/mp4")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeFile(w, r, file)
	return nil
}

func (s *service) handleCandidates(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	item, err := s.lib.Item(r.Context(), auth.From(r.Context()), id)
	if err != nil {
		return err
	}
	title, artist := withoutEdition(item.Title), item.ParentTitle
	if t := strings.TrimSpace(r.URL.Query().Get("term")); t != "" {
		title, artist = t, ""
	}
	l, err := s.brainz.findAlbums(r.Context(), title, artist)
	if err != nil && !errors.Is(err, errUnknown) {
		return httpx.Unavailable("MusicBrainz can't be reached right now.")
	}
	out := []Candidate{}
	for _, a := range l {
		out = append(out, Candidate{a.ID, a.Title, a.artist(), a.Released, a.kind(), a.About})
	}
	return httpx.JSON(w, out)
}

func (s *service) handleMatch(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in MatchInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.ID != "" && !uuid.MatchString(in.ID) {
		return httpx.BadRequest("That is not a MusicBrainz id.")
	}
	if err := s.rematch(r.Context(), auth.From(r.Context()), id, in.ID); err != nil {
		if errors.Is(err, errUnknown) {
			return httpx.BadRequest("MusicBrainz does not know that album.")
		}
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	c, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, c)
}

func (s *service) handleSaveSettings(w http.ResponseWriter, r *http.Request) error {
	c, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	if err := httpx.Body(w, r, &c); err != nil {
		return err
	}
	for _, t := range c.Types {
		if !slices.Contains(kindsOfRecord, t) {
			return httpx.BadRequest("%q is not a kind of record.", t)
		}
	}
	if len(c.Types) == 0 {
		return httpx.BadRequest("Choose at least one kind of record to follow.")
	}
	if err := settings.Set(r.Context(), s.db, settingsKey, c); err != nil {
		return err
	}
	return httpx.JSON(w, c)
}
