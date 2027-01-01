package music

// Subsonic music apps use <server>/api/music as the server address. They add
// /rest/<method> themselves. See https://opensubsonic.netlify.app.

import (
	"cmp"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// Apps is what a person needs to set up a music app.
type Apps struct {
	Set      bool   `json:"set"`
	Password string `json:"password"` // only right after it is made
}

func (s *service) appRoutes() []httpx.Route {
	routes := []httpx.Route{
		{Method: "GET", Path: "/api/music/apps", Access: httpx.User, Summary: "Whether you have a password for music apps", Resp: Apps{}, Handle: s.handleApps},
		{Method: "POST", Path: "/api/music/apps", Access: httpx.User, Summary: "Make a new password for music apps", Resp: Apps{}, Handle: s.handleNewApps},
		{Method: "DELETE", Path: "/api/music/apps", Access: httpx.User, Summary: "Sign out all music apps", Handle: s.handleRemoveApps},
	}
	for _, m := range []string{"GET", "POST"} {
		routes = append(routes, httpx.Route{Method: m, Path: "/api/music/rest/{method}", Access: httpx.Public, Summary: "The Subsonic protocol, for music apps", Handle: s.handleSubsonic})
	}
	return routes
}

func (s *service) handleApps(w http.ResponseWriter, r *http.Request) error {
	var out Apps
	err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM music_apps WHERE user_id = ?)`, auth.From(r.Context()).ID).Scan(&out.Set)
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleNewApps(w http.ResponseWriter, r *http.Request) error {
	password := strings.ToLower(rand.Text()[:20])
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO music_apps (user_id, password) VALUES (?, ?)
		ON CONFLICT DO UPDATE SET password = excluded.password`, auth.From(r.Context()).ID, password); err != nil {
		return err
	}
	return httpx.JSON(w, Apps{Set: true, Password: password})
}

func (s *service) handleRemoveApps(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM music_apps WHERE user_id = ?`, auth.From(r.Context()).ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// node is one element of an answer. In XML its plain values are attributes and
// its maps and lists are child elements. "value" is the text of the element.
type node = map[string]any

func writeXMLNode(e *xml.Encoder, name string, v any) error {
	n, ok := v.(node)
	if !ok {
		return e.EncodeElement(v, xml.StartElement{Name: xml.Name{Local: name}})
	}
	start := xml.StartElement{Name: xml.Name{Local: name}}
	var children []string
	for _, k := range slices.Sorted(maps.Keys(n)) {
		switch n[k].(type) {
		case node, []node, []int:
			children = append(children, k)
		default:
			if k != "value" {
				start.Attr = append(start.Attr, xml.Attr{Name: xml.Name{Local: k}, Value: fmt.Sprint(n[k])})
			}
		}
	}
	if err := e.EncodeToken(start); err != nil {
		return err
	}
	if t, ok := n["value"]; ok {
		if err := e.EncodeToken(xml.CharData(fmt.Sprint(t))); err != nil {
			return err
		}
	}
	for _, k := range children {
		var err error
		switch c := n[k].(type) {
		case node:
			err = writeXMLNode(e, k, c)
		case []node:
			for _, x := range c {
				err = errors.Join(err, writeXMLNode(e, k, x))
			}
		case []int:
			for _, x := range c {
				err = errors.Join(err, writeXMLNode(e, k, x))
			}
		}
		if err != nil {
			return err
		}
	}
	return e.EncodeToken(start.End())
}

// answer sends a Subsonic response in the form the app asked for.
func answer(w http.ResponseWriter, r *http.Request, status string, body node) error {
	out := node{"status": status, "version": "1.16.1", "type": "videoplus", "serverVersion": "1", "openSubsonic": true}
	maps.Copy(out, body)
	w.Header().Set("Cache-Control", "no-store")
	switch f := r.Form.Get("f"); f {
	case "json", "jsonp":
		raw, err := json.Marshal(node{"subsonic-response": out})
		if err != nil {
			return err
		}
		if call := r.Form.Get("callback"); f == "jsonp" && call != "" && strings.IndexFunc(call, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '_' }) < 0 {
			w.Header().Set("Content-Type", "application/javascript")
			_, err = fmt.Fprintf(w, "%s(%s);", call, raw)
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		_, err = w.Write(raw)
		return err
	}
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	out["xmlns"] = "http://subsonic.org/restapi"
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	e := xml.NewEncoder(w)
	if err := writeXMLNode(e, "subsonic-response", out); err != nil {
		return err
	}
	return e.Flush()
}

// subError is a failure an app understands, with Subsonic's code for it.
type subError struct {
	code    int
	message string
}

func (e subError) Error() string { return e.message }

var (
	errMissing  = subError{10, "Something is missing from the request."}
	errSignIn   = subError{40, "Wrong user name or password. Get the password in Video Plus under Music, then Music apps."}
	errNotFound = subError{70, "That was not found."}
)

// subsonicUser checks the sign-in that comes with every request.
func (s *service) subsonicUser(r *http.Request) (auth.User, error) {
	var u auth.User
	key := "subsonic:" + auth.ClientIP(r)
	if s.auth.Blocked(key) {
		return u, subError{40, "Too many wrong passwords. Try again in 15 minutes."}
	}
	name, plain, token, salt := r.Form.Get("u"), r.Form.Get("p"), r.Form.Get("t"), r.Form.Get("s")
	if name == "" || plain == "" && token == "" {
		return u, errMissing
	}
	if h, ok := strings.CutPrefix(plain, "enc:"); ok {
		b, err := hex.DecodeString(h)
		if err != nil {
			return u, errSignIn
		}
		plain = string(b)
	}
	var id int64
	var want string
	err := s.db.QueryRowContext(r.Context(), `SELECT u.id, a.password FROM users u JOIN music_apps a ON a.user_id = u.id WHERE u.name = ?`, name).Scan(&id, &want)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return u, err
	}
	got, expect := plain, want
	if token != "" {
		sum := md5.Sum([]byte(want + salt))
		got, expect = strings.ToLower(token), hex.EncodeToString(sum[:])
	}
	if ok := subtle.ConstantTimeCompare([]byte(got), []byte(expect)) == 1; !ok || err != nil {
		s.auth.Failed(key)
		return u, errSignIn
	}
	if u, err = auth.Load(r.Context(), s.db, id); err != nil {
		return u, err
	}
	if u.Blocked("music") {
		return u, subError{50, "Music is switched off for your account."}
	}
	return u, nil
}

func (s *service) handleSubsonic(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		return httpx.BadRequest("That request could not be read.")
	}
	method := strings.TrimSuffix(r.PathValue("method"), ".view")
	var body node
	var err error
	if method == "getOpenSubsonicExtensions" { // answered without signing in
		body = node{"openSubsonicExtensions": []node{{"name": "formPost", "versions": []int{1}}}}
	} else {
		var u auth.User
		if u, err = s.subsonicUser(r); err == nil {
			r = r.WithContext(auth.WithUser(r.Context(), u))
			switch method {
			case "stream", "download":
				err = s.subStream(w, r, u, method == "download")
				if err == nil {
					return nil
				}
			case "getCoverArt":
				err = s.subCover(w, r, u)
				if err == nil {
					return nil
				}
			default:
				body, err = s.subsonic(r, u, method)
			}
		}
	}
	var sub subError
	switch {
	case err == nil:
		return answer(w, r, "ok", body)
	case errors.Is(err, sql.ErrNoRows):
		sub = errNotFound
	case !errors.As(err, &sub):
		var known *httpx.Error
		if !errors.As(err, &known) {
			return err
		}
		sub = subError{0, known.Message}
	}
	// Apps expect status 200 with the failure inside.
	return answer(w, r, "failed", node{"error": node{"code": sub.code, "message": sub.message}})
}

func formInt(r *http.Request, name string, def, hi int) int {
	n, err := strconv.Atoi(r.Form.Get(name))
	if err != nil {
		n = def
	}
	return max(0, min(n, hi))
}

func subID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.Form.Get(name), 10, 64)
	if err != nil || id < 1 {
		return 0, errNotFound
	}
	return id, nil
}

// folder narrows a query to the music folder the app chose.
func (f *filter) folder(r *http.Request) *filter {
	if id := formInt(r, "musicFolderId", 0, 1<<31-1); id > 0 {
		f.and("i.library_id = ?", id)
	}
	return f
}

func created(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339) }

func artistNodes(list []Artist) []node {
	out := []node{}
	for _, a := range list {
		n := node{"id": itoa(a.ID), "name": a.Name, "albumCount": a.Albums}
		if a.Image {
			n["coverArt"] = itoa(a.ID)
		}
		out = append(out, n)
	}
	return out
}

func inList[T any](list []T, id func(T) int64) (string, []any) {
	args := make([]any, len(list))
	for i, v := range list {
		args[i] = id(v)
	}
	return "(" + strings.TrimSuffix(strings.Repeat("?,", len(list)), ",") + ")", args
}

func (s *service) albumNodes(ctx context.Context, u auth.User, list []Album) ([]node, error) {
	out := []node{}
	if len(list) == 0 {
		return out, nil
	}
	in, args := inList(list, func(a Album) int64 { return a.ID })
	where, more := u.LibraryFilter("i.library_id")
	rows, err := s.db.QueryContext(ctx, `SELECT b.id, b.added_at, count(i.id), coalesce(sum(i.duration_ms), 0) FROM items b
		LEFT JOIN items i ON i.parent_id = b.id AND i.available = 1 AND `+where+` WHERE b.id IN `+in+` GROUP BY b.id`, append(more, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type sum struct{ added, songs, ms int64 }
	sums := map[int64]sum{}
	for rows.Next() {
		var id int64
		var v sum
		if err := rows.Scan(&id, &v.added, &v.songs, &v.ms); err != nil {
			return nil, err
		}
		sums[id] = v
	}
	for _, a := range list {
		v := sums[a.ID]
		n := node{"id": itoa(a.ID), "name": a.Title, "title": a.Title, "album": a.Title, "artist": a.Artist, "artistId": itoa(a.ArtistID),
			"parent": itoa(a.ArtistID), "isDir": true, "songCount": v.songs, "duration": v.ms / 1000, "created": created(v.added)}
		if a.Year > 0 {
			n["year"] = a.Year
		}
		if a.Image {
			n["coverArt"] = itoa(a.ID)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

var audioContent = map[string]string{".mp3": "audio/mpeg", ".flac": "audio/flac", ".m4a": "audio/mp4", ".m4b": "audio/mp4", ".aac": "audio/aac",
	".ogg": "audio/ogg", ".opus": "audio/ogg", ".wav": "audio/wav", ".wma": "audio/x-ms-wma", ".aiff": "audio/aiff", ".aif": "audio/aiff"}

func contentType(name string) string {
	return cmp.Or(audioContent[strings.ToLower(ext(name))], "application/octet-stream")
}

func (s *service) songNodes(ctx context.Context, list []Song) ([]node, error) {
	out := []node{}
	if len(list) == 0 {
		return out, nil
	}
	in, args := inList(list, func(t Song) int64 { return t.FileID })
	rows, err := s.db.QueryContext(ctx, `SELECT id, size, rel FROM files WHERE id IN `+in, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type file struct {
		size int64
		rel  string
	}
	files := map[int64]file{}
	for rows.Next() {
		var id int64
		var f file
		if err := rows.Scan(&id, &f.size, &f.rel); err != nil {
			return nil, err
		}
		files[id] = f
	}
	for _, t := range list {
		f := files[t.FileID]
		n := node{"id": itoa(t.ID), "parent": itoa(t.AlbumID), "isDir": false, "title": t.Title, "album": t.Album, "artist": t.Artist,
			"albumId": itoa(t.AlbumID), "artistId": itoa(t.ArtistID), "duration": t.DurationMs / 1000, "bitRate": t.Bitrate / 1000,
			"size": f.size, "suffix": strings.TrimPrefix(strings.ToLower(ext(f.rel)), "."), "contentType": contentType(f.rel),
			"path": t.Artist + "/" + t.Album + "/" + path.Base(f.rel), "type": "music", "isVideo": false, "discNumber": t.Disc, "playCount": t.Plays}
		if t.Number > 0 {
			n["track"] = t.Number
		}
		if t.Image {
			n["coverArt"] = itoa(t.AlbumID)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// subArtists, subAlbums and subSongs run a query and describe what it found.
func (s *service) subArtists(ctx context.Context, f *filter, limit, offset int) ([]node, error) {
	l, _, err := s.artists(ctx, f, `i.sort_title, i.id`, limit, offset)
	return artistNodes(l), err
}

func (s *service) subAlbums(ctx context.Context, u auth.User, f *filter, order string, limit, offset int) ([]node, error) {
	l, _, err := s.albums(ctx, f, order, limit, offset)
	if err != nil {
		return nil, err
	}
	return s.albumNodes(ctx, u, l)
}

func (s *service) subSongs(ctx context.Context, u auth.User, f *filter, order string, limit, offset int) ([]node, error) {
	l, _, err := s.songs(ctx, u, f, order, limit, offset)
	if err != nil {
		return nil, err
	}
	return s.songNodes(ctx, l)
}

const trackOrder = `i.season, i.number, i.sort_title, i.id`

// oneArtist and oneAlbum describe one with what is in it, under the given name.
func (s *service) oneArtist(ctx context.Context, u auth.User, id int64, child string) (node, error) {
	l, err := s.subArtists(ctx, see(u, "artist").and("i.id = ?", id), 1, 0)
	if err != nil || len(l) == 0 {
		return nil, cmp.Or(err, error(errNotFound))
	}
	albums, err := s.subAlbums(ctx, u, see(u, "album").and("i.parent_id = ?", id), `i.year, i.released, i.sort_title`, 2000, 0)
	l[0][child] = albums
	return l[0], err
}

func (s *service) oneAlbum(ctx context.Context, u auth.User, id int64, child string) (node, error) {
	l, err := s.subAlbums(ctx, u, see(u, "album").and("i.id = ?", id), "i.id", 1, 0)
	if err != nil || len(l) == 0 {
		return nil, cmp.Or(err, error(errNotFound))
	}
	songs, err := s.subSongs(ctx, u, see(u, "track").and("i.parent_id = ?", id), trackOrder, 2000, 0)
	l[0][child] = songs
	return l[0], err
}

// indexed groups artists by their first letter.
func (s *service) indexed(ctx context.Context, f *filter) ([]node, error) {
	l, _, err := s.artists(ctx, f, `i.sort_title, i.id`, 100000, 0)
	if err != nil {
		return nil, err
	}
	groups := map[string][]Artist{}
	for _, a := range l {
		letter := "#"
		for _, c := range strings.TrimPrefix(strings.ToUpper(a.Name), "THE ") {
			if unicode.IsLetter(c) {
				letter = string(c)
			}
			break
		}
		groups[letter] = append(groups[letter], a)
	}
	out := []node{}
	for _, k := range slices.Sorted(maps.Keys(groups)) {
		out = append(out, node{"name": k, "artist": artistNodes(groups[k])})
	}
	return out, nil
}

func (s *service) albumList(r *http.Request, u auth.User) ([]node, error) {
	f := see(u, "album").folder(r)
	order := `i.sort_title, i.id`
	mine := func(what string) string { // about what this person played
		return `(SELECT ` + what + ` FROM progress p JOIN items t ON t.id = p.item_id WHERE t.parent_id = i.id AND p.plays > 0 AND p.user_id = ` + itoa(u.ID) + `)`
	}
	switch r.Form.Get("type") {
	case "newest":
		order = `i.added_at DESC, i.id DESC`
	case "random":
		order = `random()`
	case "alphabeticalByArtist":
		order = `a.sort_title, i.sort_title, i.id`
	case "alphabeticalByName":
	case "recent":
		f.and(mine("max(p.updated_at)") + ` IS NOT NULL`)
		order = mine("max(p.updated_at)") + ` DESC, i.id`
	case "frequent":
		f.and(mine("sum(p.plays)") + ` IS NOT NULL`)
		order = mine("sum(p.plays)") + ` DESC, i.id`
	case "byYear":
		from, to := formInt(r, "fromYear", 0, 9999), formInt(r, "toYear", 9999, 9999)
		order = `i.year, i.sort_title, i.id`
		if from > to {
			from, to, order = to, from, `i.year DESC, i.sort_title, i.id`
		}
		f.and(`i.year BETWEEN ? AND ?`, from, to)
	case "byGenre":
		f.and(`EXISTS (SELECT 1 FROM item_tags g WHERE g.item_id = i.id AND g.kind = 'genre' AND g.value = ?)`, r.Form.Get("genre"))
	case "starred", "highest": // there are no stars or ratings for music
		f.and("0")
	default:
		return nil, errMissing
	}
	return s.subAlbums(r.Context(), u, f, order, formInt(r, "size", 10, 500), formInt(r, "offset", 0, 1<<31-1))
}

func (s *service) genreList(ctx context.Context, u auth.User) ([]node, error) {
	f := see(u, "album")
	rows, err := s.db.QueryContext(ctx, `SELECT g.value, count(*), sum((SELECT count(*) FROM items t WHERE t.parent_id = i.id AND t.available = 1))`+
		albumTables[:strings.Index(albumTables, " WHERE ")]+` JOIN item_tags g ON g.item_id = i.id AND g.kind = 'genre' WHERE `+f.where+` GROUP BY g.value ORDER BY g.value`, f.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []node{}
	for rows.Next() {
		var name string
		var albums, songs int
		if err := rows.Scan(&name, &albums, &songs); err != nil {
			return nil, err
		}
		out = append(out, node{"value": name, "albumCount": albums, "songCount": songs})
	}
	return out, rows.Err()
}

func (s *service) folders(ctx context.Context, u auth.User) ([]node, error) {
	where, args := u.LibraryFilter("id")
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM libraries WHERE kind = 'music' AND `+where+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []node{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out = append(out, node{"id": id, "name": name})
	}
	return out, rows.Err()
}

// subsonic answers the methods that return a description.
func (s *service) subsonic(r *http.Request, u auth.User, method string) (node, error) {
	ctx := r.Context()
	switch method {
	case "ping":
		return nil, nil
	case "getLicense":
		return node{"license": node{"valid": true}}, nil
	case "getUser":
		return node{"user": node{"username": r.Form.Get("u"), "streamRole": true, "downloadRole": !u.Limits.NoDownloads, "coverArtRole": true,
			"scrobblingEnabled": true, "adminRole": false, "settingsRole": false, "playlistRole": false}}, nil
	case "getMusicFolders":
		l, err := s.folders(ctx, u)
		return node{"musicFolders": node{"musicFolder": l}}, err
	case "getArtists":
		l, err := s.indexed(ctx, see(u, "artist").folder(r))
		return node{"artists": node{"ignoredArticles": "The", "index": l}}, err
	case "getIndexes":
		l, err := s.indexed(ctx, see(u, "artist").folder(r))
		return node{"indexes": node{"ignoredArticles": "The", "lastModified": 0, "index": l}}, err
	case "getArtist":
		id, err := subID(r, "id")
		if err != nil {
			return nil, err
		}
		a, err := s.oneArtist(ctx, u, id, "album")
		return node{"artist": a}, err
	case "getAlbum":
		id, err := subID(r, "id")
		if err != nil {
			return nil, err
		}
		a, err := s.oneAlbum(ctx, u, id, "song")
		return node{"album": a}, err
	case "getMusicDirectory":
		id, err := subID(r, "id")
		if err != nil {
			return nil, err
		}
		d, err := s.oneArtist(ctx, u, id, "child")
		if errors.Is(err, errNotFound) {
			d, err = s.oneAlbum(ctx, u, id, "child")
		}
		return node{"directory": d}, err
	case "getSong":
		id, err := subID(r, "id")
		if err != nil {
			return nil, err
		}
		l, err := s.subSongs(ctx, u, see(u, "track").and("i.id = ?", id), "i.id", 1, 0)
		if err != nil || len(l) == 0 {
			return nil, cmp.Or(err, error(errNotFound))
		}
		return node{"song": l[0]}, nil
	case "getAlbumList", "getAlbumList2":
		l, err := s.albumList(r, u)
		return node{"albumList" + strings.TrimPrefix(method, "getAlbumList"): node{"album": l}}, err
	case "getRandomSongs":
		f := see(u, "track").folder(r)
		if g := r.Form.Get("genre"); g != "" {
			f.and(`EXISTS (SELECT 1 FROM item_tags g WHERE g.item_id = i.parent_id AND g.kind = 'genre' AND g.value = ?)`, g)
		}
		l, err := s.subSongs(ctx, u, f, "random()", formInt(r, "size", 10, 500), 0)
		return node{"randomSongs": node{"song": l}}, err
	case "getSongsByGenre":
		f := see(u, "track").folder(r).and(`EXISTS (SELECT 1 FROM item_tags g WHERE g.item_id = i.parent_id AND g.kind = 'genre' AND g.value = ?)`, r.Form.Get("genre"))
		l, err := s.subSongs(ctx, u, f, "i.sort_title, i.id", formInt(r, "count", 10, 500), formInt(r, "offset", 0, 1<<31-1))
		return node{"songsByGenre": node{"song": l}}, err
	case "getGenres":
		l, err := s.genreList(ctx, u)
		return node{"genres": node{"genre": l}}, err
	case "search2", "search3":
		// Apps ask for "" in quotes to copy the whole library.
		text := strings.Trim(r.Form.Get("query"), `"*`)
		most := func(name string) (int, int) {
			return formInt(r, name+"Count", 20, 500), formInt(r, name+"Offset", 0, 1<<31-1)
		}
		limit, offset := most("artist")
		artists, err := s.subArtists(ctx, see(u, "artist").folder(r).search(text, "i.title"), limit, offset)
		if err != nil {
			return nil, err
		}
		limit, offset = most("album")
		albums, err := s.subAlbums(ctx, u, see(u, "album").folder(r).search(text, "i.title", "a.title"), "i.sort_title, i.id", limit, offset)
		if err != nil {
			return nil, err
		}
		limit, offset = most("song")
		songs, err := s.subSongs(ctx, u, see(u, "track").folder(r).search(text, "i.title", "a.title", "b.title"), "i.sort_title, i.id", limit, offset)
		return node{"searchResult" + strings.TrimPrefix(method, "search"): node{"artist": artists, "album": albums, "song": songs}}, err
	case "scrobble":
		if r.Form.Get("submission") == "false" {
			return nil, nil // only says what is playing now
		}
		for _, v := range r.Form["id"] {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, errNotFound
			}
			t, err := s.lib.Item(ctx, u, id)
			if err != nil {
				return nil, err
			}
			if t.Type != "track" {
				return nil, errNotFound
			}
			if _, err := s.db.ExecContext(ctx, `INSERT INTO progress (user_id, item_id, length, completed, plays, updated_at) VALUES (?, ?, ?, 1, 1, ?)
				ON CONFLICT DO UPDATE SET plays = progress.plays + 1, completed = 1, position = 0, updated_at = excluded.updated_at`, u.ID, t.ID, t.DurationMs, db.Now()); err != nil {
				return nil, err
			}
		}
		return nil, nil
	// Apps ask for these when they start. There is nothing in them yet.
	case "getPlaylists":
		return node{"playlists": node{}}, nil
	case "getStarred":
		return node{"starred": node{}}, nil
	case "getStarred2":
		return node{"starred2": node{}}, nil
	case "getArtistInfo":
		return node{"artistInfo": node{}}, nil
	case "getArtistInfo2":
		return node{"artistInfo2": node{}}, nil
	case "getAlbumInfo", "getAlbumInfo2":
		return node{"albumInfo": node{}}, nil
	}
	return nil, subError{0, "Video Plus does not do that yet."}
}

// subStream sends a song, as it is or as a smaller MP3 when the app asks.
func (s *service) subStream(w http.ResponseWriter, r *http.Request, u auth.User, download bool) error {
	ctx := r.Context()
	if download && u.Limits.NoDownloads {
		return subError{50, "Downloads are switched off for your account."}
	}
	id, err := subID(r, "id")
	if err != nil {
		return err
	}
	t, err := s.lib.Item(ctx, u, id)
	if err != nil {
		return err
	}
	files, err := s.lib.Files(ctx, u, id)
	if err != nil {
		return err
	}
	if t.Type != "track" || len(files) == 0 {
		return errNotFound
	}
	f := files[0]
	rate, format := formInt(r, "maxBitRate", 0, 320), r.Form.Get("format")
	smaller := !download && format != "raw" && (format == "mp3" && !strings.EqualFold(ext(f.Name), ".mp3") || rate > 0 && f.Probe.Bitrate/1000 > int64(rate))
	if !smaller {
		body, info, err := s.nodes.Open(ctx, *f.Location)
		if err != nil {
			return offline(err, f.Name)
		}
		defer body.Close()
		if download && r.Method != http.MethodHead {
			if err := s.auth.Download(ctx, u, fmt.Sprintf("file:%d", f.ID), info.Size); err != nil {
				return err
			}
		}
		w.Header().Set("Content-Type", contentType(f.Name))
		w.Header().Set("Cache-Control", "private, no-cache")
		http.ServeContent(w, r, "", time.UnixMilli(info.Modified), body)
		return nil
	}
	ffmpeg, err := s.media.FFmpeg()
	if err != nil {
		return httpx.Unavailable("FFmpeg is needed to make this smaller.")
	}
	in, err := s.nodes.Input(ctx, *f.Location)
	if err != nil {
		return offline(err, f.Name)
	}
	if rate == 0 {
		rate = 192
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-v", "error", "-ss", strconv.Itoa(formInt(r, "timeOffset", 0, 1<<31-1)), "-i", in,
		"-map", "0:a:0", "-c:a", "libmp3lame", "-b:a", strconv.Itoa(max(rate, 32))+"k", "-f", "mp3", "pipe:1")
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "private, no-cache")
	cmd.Stdout = w
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		s.log.Warn("could not convert a song", "file", f.Location.Rel, "error", err)
	}
	return nil
}

// subCover sends the picture of an artist or album.
func (s *service) subCover(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	id, err := subID(r, "id")
	if err != nil {
		return err
	}
	item, err := s.lib.Item(ctx, u, id)
	if err != nil {
		return err
	}
	if item.Type == "track" && item.ParentID != nil {
		id = *item.ParentID
	}
	loc, ok, err := s.lib.Image(ctx, id, "poster")
	if err != nil {
		return err
	}
	if !ok {
		return errNotFound
	}
	body, info, err := s.nodes.Open(ctx, loc)
	if err != nil {
		return errNotFound
	}
	defer body.Close()
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, path.Base(loc.Rel), time.UnixMilli(info.Modified), body)
	return nil
}
