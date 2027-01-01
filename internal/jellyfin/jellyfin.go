// Package jellyfin answers the Jellyfin API, so apps made for Jellyfin can sign
// in, browse and play from Video Plus.
//
// It is a translation layer. Accounts, library access, streams, artwork and
// progress stay with the core, which this package calls through its public API.
package jellyfin

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/settings"
)

// Apps refuse servers that are too old, and check the product name.
const (
	apiVersion  = "12.4.0"
	productName = "Jellyfin Server"
	serverName  = "Video Plus"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module is on from the start, because phone and TV apps are how most people watch.
var Module = module.Module{
	ID: "jellyfin", Name: "Phone and TV apps", Description: "Lets apps made for Jellyfin, such as Swiftfin, Findroid and Infuse, sign in and play.", Default: true,
	Migrations: func() fs.FS { sub, _ := fs.Sub(migrations, "migrations"); return sub }(),
	Init:       initModule,
}

type service struct {
	module.Deps
	ids      cipher.Block
	serverID string
	routes   []route

	mu      sync.Mutex
	recent  map[string][]string // address to tokens used from it, newest last
	codes   map[string]*code    // by secret
	streams map[string]*stream  // by user and play session
}

func initModule(d module.Deps) (module.Parts, error) {
	ctx := context.Background()
	key, err := settings.Get(ctx, d.DB, "jellyfin.key", []byte(nil))
	if err != nil {
		return module.Parts{}, err
	}
	if len(key) != 16 {
		key = make([]byte, 16)
		rand.Read(key)
		if err := settings.Set(ctx, d.DB, "jellyfin.key", key); err != nil {
			return module.Parts{}, err
		}
	}
	s := &service{Deps: d, recent: map[string][]string{}, codes: map[string]*code{}, streams: map[string]*stream{}}
	if s.ids, err = aes.NewCipher(key); err != nil {
		return module.Parts{}, err
	}
	s.serverID = s.id(idServer, 1)
	s.routes = s.table()
	return module.Parts{Run: s.discover, Routes: append(s.mounts(), s.webRoutes()...)}, nil
}

// Ids are encrypted row numbers. Apps load pictures without signing in, so an id
// must not be guessable.
const (
	idServer = iota + 1
	idItem
	idFile
	idLibrary
	idUser
	idPerson
	idRoot
)

func (s *service) id(kind byte, n int64) string {
	var b [16]byte
	copy(b[:], "vplus")
	b[7] = kind
	binary.BigEndian.PutUint64(b[8:], uint64(n))
	s.ids.Encrypt(b[:], b[:])
	return hex.EncodeToString(b[:])
}

// parse returns kind 0 for anything that is not one of our ids.
func (s *service) parse(id string) (byte, int64) {
	raw, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	if err != nil || len(raw) != 16 {
		return 0, 0
	}
	s.ids.Decrypt(raw, raw)
	if string(raw[:7]) != "vplus\x00\x00" {
		return 0, 0
	}
	return raw[7], int64(binary.BigEndian.Uint64(raw[8:]))
}

// nameID is for genres and studios, which have no row of their own.
func (s *service) nameID(kind, name string) string {
	sum := sha256.Sum256([]byte(s.serverID + kind + strings.ToLower(name)))
	return hex.EncodeToString(sum[:16])
}

func short(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

type access int

const (
	signedIn access = iota
	open            // before sign-in
	viewing         // apps often leave the token out, see viewer
)

type route struct {
	method string
	path   []string // lower case, * matches one part
	access access
	handle func(*call) error
}

// call is one request from an app.
type call struct {
	w     http.ResponseWriter
	r     *http.Request
	q     map[string][]string // names in lower case, because apps differ
	path  []string            // what each * matched
	user  auth.User
	token string
}

func (c *call) get(name string) string {
	if v := c.q[strings.ToLower(name)]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func (c *call) int(name string, def int) int {
	if n, err := strconv.Atoi(c.get(name)); err == nil && n >= 0 {
		return n
	}
	return def
}

// list reads a value sent as name=a,b or as name=a&name=b.
func (c *call) list(name, sep string) []string {
	var out []string
	for _, v := range c.q[strings.ToLower(name)] {
		for p := range strings.SplitSeq(v, sep) {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// body decodes JSON and, unlike httpx.Body, accepts fields we do not know.
func (c *call) body(v any) error {
	err := json.NewDecoder(http.MaxBytesReader(c.w, c.r.Body, 1<<20)).Decode(v)
	if err != nil && !errors.Is(err, io.EOF) {
		return httpx.BadRequest("The request body is not valid: %v", err)
	}
	return nil
}

// tops are the first parts of the paths we answer. They all start with a capital
// letter, so they never hide a page of the web app.
var tops = map[string]string{
	"System": "GET POST", "Branding": "GET", "Users": "GET POST DELETE", "QuickConnect": "GET POST", "UserViews": "GET", "UserItems": "GET POST",
	"UserPlayedItems": "POST DELETE", "UserFavoriteItems": "POST DELETE", "UserImage": "GET", "Items": "GET POST", "Shows": "GET", "Movies": "GET",
	"Genres": "GET", "Studios": "GET", "Persons": "GET", "Search": "GET", "Sessions": "GET POST", "Videos": "GET DELETE", "DisplayPreferences": "GET POST",
	"MediaSegments": "GET", "Playback": "GET", "Library": "GET", "Localization": "GET", "LiveTv": "GET", "Channels": "GET", "Artists": "GET",
	"MusicGenres": "GET", "Playlists": "GET", "Plugins": "GET", "ClientLog": "POST",
}

func (s *service) mounts() []httpx.Route {
	var out []httpx.Route
	names := []string{}
	for name := range tops {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for _, m := range strings.Fields(tops[name]) {
			for _, p := range []string{"/" + name, "/" + name + "/{rest...}"} {
				out = append(out, httpx.Route{Method: m, Path: p, Summary: "Jellyfin API for phone and TV apps: " + name, Handle: s.serve})
			}
		}
	}
	return out
}

func (s *service) serve(w http.ResponseWriter, r *http.Request) error {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	for _, rt := range s.routes {
		if rt.method != method || len(rt.path) != len(parts) {
			continue
		}
		c := &call{w: w, r: r, q: map[string][]string{}}
		match := true
		for i, p := range rt.path {
			if p == "*" {
				c.path = append(c.path, parts[i])
			} else if !strings.EqualFold(p, parts[i]) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		for k, v := range r.URL.Query() {
			k = strings.ToLower(k)
			c.q[k] = append(c.q[k], v...)
		}
		if err := s.identify(c); err != nil {
			return err
		}
		if c.token == "" && rt.access == signedIn {
			return httpx.Unauthorized("Sign in first.")
		}
		return rt.handle(c)
	}
	s.Log.Debug("a Jellyfin app asked for something we do not have", "method", r.Method, "path", r.URL.Path)
	return httpx.NotFound("Video Plus does not have this part of the Jellyfin API.")
}

// header reads the app's description of itself:
// MediaBrowser Client="Swiftfin", Device="iPhone", DeviceId="1", Version="1", Token="x"
func header(r *http.Request) map[string]string {
	out := map[string]string{}
	for _, name := range []string{"Authorization", "X-Emby-Authorization"} {
		scheme, rest, _ := strings.Cut(r.Header.Get(name), " ")
		if !strings.EqualFold(scheme, "MediaBrowser") && !strings.EqualFold(scheme, "Emby") {
			continue
		}
		for rest != "" {
			key, after, ok := strings.Cut(rest, "=")
			if !ok {
				break
			}
			var value string
			if quoted, isQuoted := strings.CutPrefix(after, `"`); isQuoted {
				value, rest, _ = strings.Cut(quoted, `"`)
				_, rest, _ = strings.Cut(rest, ",")
			} else {
				value, rest, _ = strings.Cut(after, ",")
			}
			if plain, err := url.PathUnescape(value); err == nil {
				value = plain
			}
			out[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func (s *service) identify(c *call) error {
	token := header(c.r)["token"]
	for _, v := range []string{c.r.Header.Get("X-Emby-Token"), c.r.Header.Get("X-MediaBrowser-Token"), c.get("ApiKey"), c.get("api_key")} {
		if token == "" {
			token = v
		}
	}
	if token == "" {
		return nil
	}
	u, ok, err := s.check(c.r.Context(), token)
	if err != nil || !ok {
		return err
	}
	c.user, c.token = u, token
	s.remember(address(c.r), token)
	return nil
}

func (s *service) check(ctx context.Context, token string) (auth.User, bool, error) {
	r := (&http.Request{Header: http.Header{"Authorization": {"Bearer " + token}}}).WithContext(ctx)
	u, ok, err := s.Auth.Authenticate(r)
	// These apps send the token in ways the module guard does not see.
	return u, ok && !u.Blocked("jellyfin"), err
}

// address is who is calling. A proxy or tunnel on this computer adds the
// visitor's address last, as the core's sign-in limit also expects.
func address(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if all := r.Header.Values("X-Forwarded-For"); len(all) > 0 {
			list := strings.Split(all[len(all)-1], ",")
			if last := net.ParseIP(strings.TrimSpace(list[len(list)-1])); last != nil {
				return last.String()
			}
		}
	}
	return host
}

func (s *service) remember(addr, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.recent[addr]
	if len(list) > 0 && list[len(list)-1] == token {
		return
	}
	if len(s.recent) > 2000 {
		clear(s.recent) // bounded memory matters more than a missing picture
	}
	list = slices.DeleteFunc(list, func(t string) bool { return t == token })
	s.recent[addr] = append(list[max(0, len(list)-31):], token)
}

// viewer checks that the caller may see an item. Many apps load pictures and
// video without their token. Such a request is accepted when someone signed in
// from the same address may see the item, whose id cannot be guessed.
func (s *service) viewer(c *call, id string) (library.Item, error) {
	missing := httpx.NotFound("That was not found.")
	kind, n := s.parse(id)
	if kind != idItem {
		return library.Item{}, missing
	}
	ctx := c.r.Context()
	if c.token != "" {
		return s.Library.Item(ctx, c.user, n)
	}
	s.mu.Lock()
	tokens := slices.Clone(s.recent[address(c.r)])
	s.mu.Unlock()
	for _, t := range slices.Backward(tokens) {
		u, ok, err := s.check(ctx, t)
		if err != nil {
			return library.Item{}, err
		}
		if !ok {
			continue
		}
		if item, err := s.Library.Item(ctx, u, n); err == nil {
			c.user, c.token = u, t
			return item, nil
		}
	}
	return library.Item{}, missing
}

// answer keeps a response from the core in memory.
type answer struct {
	head   http.Header
	status int
	bytes.Buffer
}

func (a *answer) Header() http.Header { return a.head }
func (a *answer) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
}
func (a *answer) Write(p []byte) (int, error) { a.WriteHeader(200); return a.Buffer.Write(p) }

// core calls Video Plus's own API as the caller. from supplies the address, which
// the sign-in limit counts by.
func (s *service) core(ctx context.Context, from *http.Request, token, method, path string, in, out any) error {
	a, err := s.raw(ctx, from, token, method, path, in)
	if err != nil {
		return err
	}
	if a.status >= 400 {
		e := &httpx.Error{Status: a.status}
		if err := json.Unmarshal(a.Bytes(), e); err != nil {
			return httpx.NotFound("That was not found.")
		}
		return e
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(a.Bytes(), out)
}

func (s *service) raw(ctx context.Context, from *http.Request, token, method, path string, in any) (*answer, error) {
	var body io.Reader = http.NoBody
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	r, err := http.NewRequestWithContext(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if from != nil {
		r.RemoteAddr = from.RemoteAddr
		if v := from.Header.Values("X-Forwarded-For"); len(v) > 0 {
			r.Header["X-Forwarded-For"] = v
		}
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	a := &answer{head: http.Header{}}
	s.Handler().ServeHTTP(a, r)
	if a.status == 0 {
		// Nothing is written when the request was given up.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a.status = 200
	}
	return a, nil
}

// pass lets the core answer a request for a file, with ranges and caching.
func (s *service) pass(c *call, path string) error {
	r := c.r.Clone(c.r.Context())
	path, query, _ := strings.Cut(path, "?")
	r.URL.Path, r.URL.RawPath, r.URL.RawQuery = path, "", query
	for _, h := range []string{"Cookie", "X-Api-Key"} {
		r.Header.Del(h)
	}
	r.Header.Set("Authorization", "Bearer "+c.token)
	s.Handler().ServeHTTP(c.w, r)
	return nil
}

type object = map[string]any

func empty(c *call) error {
	return httpx.JSON(c.w, object{"Items": []any{}, "TotalRecordCount": 0, "StartIndex": 0})
}
func emptyList(c *call) error { return httpx.JSON(c.w, []any{}) }
func done(c *call) error      { return httpx.NoContent(c.w) }

func (s *service) table() []route {
	var out []route
	add := func(a access, method string, h func(*call) error, paths ...string) {
		for _, p := range paths {
			out = append(out, route{method, strings.Split(strings.ToLower(p), "/"), a, h})
		}
	}
	// Server and accounts
	add(open, "GET", s.publicInfo, "System/Info/Public")
	add(open, "GET", ping, "System/Ping")
	add(open, "POST", ping, "System/Ping")
	add(open, "GET", func(c *call) error {
		return httpx.JSON(c.w, object{"LoginDisclaimer": nil, "CustomCss": nil, "SplashscreenEnabled": false})
	}, "Branding/Configuration")
	add(open, "GET", func(c *call) error { c.w.Header().Set("Content-Type", "text/css"); return nil }, "Branding/Css", "Branding/Css.css")
	add(open, "GET", emptyList, "Users/Public")
	add(open, "POST", s.login, "Users/AuthenticateByName")
	add(open, "POST", s.loginWithCode, "Users/AuthenticateWithQuickConnect")
	add(open, "GET", func(c *call) error { return httpx.JSON(c.w, true) }, "QuickConnect/Enabled")
	add(open, "POST", s.newCode, "QuickConnect/Initiate")
	add(open, "GET", s.newCode, "QuickConnect/Initiate")
	add(open, "GET", s.codeState, "QuickConnect/Connect")
	add(signedIn, "POST", s.approveCode, "QuickConnect/Authorize")
	add(signedIn, "GET", s.info, "System/Info")
	add(signedIn, "GET", func(c *call) error { return httpx.JSON(c.w, object{"IsLocal": false, "IsInNetwork": true}) }, "System/Endpoint")
	add(signedIn, "GET", func(c *call) error { return httpx.JSON(c.w, s.userDto(c.user)) }, "Users/Me", "Users/*")
	add(signedIn, "GET", func(c *call) error { return httpx.JSON(c.w, []object{s.userDto(c.user)}) }, "Users")
	add(signedIn, "GET", s.prefs, "DisplayPreferences/*")
	add(signedIn, "POST", s.savePrefs, "DisplayPreferences/*")
	add(signedIn, "POST", s.logout, "Sessions/Logout")
	add(signedIn, "POST", done, "Sessions/Capabilities", "Sessions/Capabilities/Full", "Sessions/Viewing")
	add(signedIn, "GET", emptyList, "Sessions", "Plugins", "Localization/Cultures", "Localization/Countries", "Localization/Options", "Localization/ParentalRatings")
	add(signedIn, "POST", func(c *call) error { return httpx.Forbidden("This server does not collect app logs.") }, "ClientLog/Document")
	add(signedIn, "GET", bitrateTest, "Playback/BitrateTest")

	// Browsing. The Users/* paths are the older form of the same requests.
	add(signedIn, "GET", s.views, "UserViews", "Users/*/Views", "Library/MediaFolders")
	add(signedIn, "GET", emptyList, "UserViews/GroupingOptions", "Users/*/GroupingOptions")
	add(signedIn, "GET", s.folders, "Library/VirtualFolders")
	add(signedIn, "GET", s.resume, "UserItems/Resume")
	add(signedIn, "GET", func(c *call) error { c.path = c.path[1:]; return s.resume(c) }, "Users/*/Items/Resume")
	add(signedIn, "GET", s.latest, "Items/Latest", "Users/*/Items/Latest")
	add(signedIn, "GET", s.suggestions, "Items/Suggestions", "Users/*/Suggestions")
	add(signedIn, "GET", s.counts, "Items/Counts")
	add(signedIn, "GET", s.filters, "Items/Filters", "Items/Filters2")
	add(signedIn, "GET", s.root, "Items/Root", "Users/*/Items/Root")
	add(signedIn, "GET", s.items, "Items", "Users/*/Items")
	add(signedIn, "GET", s.item, "Items/*")
	add(signedIn, "GET", func(c *call) error { c.path = c.path[1:]; return s.item(c) }, "Users/*/Items/*")
	add(signedIn, "GET", s.similar, "Items/*/Similar", "Movies/*/Similar", "Shows/*/Similar")
	add(signedIn, "GET", s.ancestors, "Items/*/Ancestors")
	add(signedIn, "GET", s.nextUp, "Shows/NextUp")
	add(signedIn, "GET", s.seasons, "Shows/*/Seasons")
	add(signedIn, "GET", s.episodes, "Shows/*/Episodes")
	add(signedIn, "GET", s.names("genre", "Genre"), "Genres")
	add(signedIn, "GET", s.names("studio", "Studio"), "Studios")
	add(signedIn, "GET", s.people, "Persons")
	add(signedIn, "GET", s.hints, "Search/Hints")
	add(signedIn, "GET", empty, "Items/*/Intros", "Users/*/Items/*/Intros", "Videos/*/AdditionalParts", "MediaSegments/*", "Shows/Upcoming", "Artists",
		"Artists/AlbumArtists", "MusicGenres", "Channels", "LiveTv/Channels", "LiveTv/Programs", "LiveTv/Programs/Recommended", "LiveTv/Recordings", "LiveTv/Timers", "LiveTv/SeriesTimers")
	add(signedIn, "GET", func(c *call) error {
		return httpx.JSON(c.w, object{"Services": []any{}, "IsEnabled": false, "EnabledUsers": []any{}})
	}, "LiveTv/Info")
	add(signedIn, "GET", emptyList, "Items/*/SpecialFeatures", "Users/*/Items/*/SpecialFeatures", "Items/*/LocalTrailers", "Users/*/Items/*/LocalTrailers", "Movies/Recommendations")
	add(signedIn, "GET", s.themes, "Items/*/ThemeMedia")

	// Watched, favourites and progress
	for _, f := range []struct {
		method, now, old string
		set              func(*call, int64) error
	}{
		{"POST", "UserPlayedItems/*", "Users/*/PlayedItems/*", s.setWatched(true)},
		{"DELETE", "UserPlayedItems/*", "Users/*/PlayedItems/*", s.setWatched(false)},
		{"POST", "UserFavoriteItems/*", "Users/*/FavoriteItems/*", s.setFavorite(true)},
		{"DELETE", "UserFavoriteItems/*", "Users/*/FavoriteItems/*", s.setFavorite(false)},
		{"GET", "UserItems/*/UserData", "Users/*/Items/*/UserData", func(*call, int64) error { return nil }},
		{"POST", "UserItems/*/UserData", "Users/*/Items/*/UserData", s.setUserData},
	} {
		add(signedIn, f.method, s.userData(f.set), f.now, f.old)
	}
	add(signedIn, "POST", s.report(false), "Sessions/Playing", "Sessions/Playing/Progress")
	add(signedIn, "POST", s.report(true), "Sessions/Playing/Stopped")
	add(signedIn, "POST", s.keepAlive, "Sessions/Playing/Ping")

	// Playing
	add(signedIn, "POST", s.playbackInfo, "Items/*/PlaybackInfo")
	add(signedIn, "GET", s.playbackInfo, "Items/*/PlaybackInfo")
	add(signedIn, "DELETE", s.stopEncoding, "Videos/ActiveEncodings")
	add(viewing, "GET", s.file, "Videos/*/*", "Items/*/Download", "Items/*/File")
	add(viewing, "GET", s.segment, "Videos/*/hls1/*/*")
	add(viewing, "GET", s.subtitle, "Videos/*/*/Subtitles/*/*", "Videos/*/*/Subtitles/*/*/*")
	add(viewing, "GET", s.image, "Items/*/Images/*", "Items/*/Images/*/*")
	return out
}

func ping(c *call) error { return httpx.JSON(c.w, productName) }

func bitrateTest(c *call) error {
	n := int64(min(max(c.int("size", 102400), 1), 20<<20))
	c.w.Header().Set("Content-Type", "application/octet-stream")
	c.w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
	c.w.Header().Set("Cache-Control", "no-store")
	// An app that has seen enough hangs up early, which is not a problem.
	_, _ = io.CopyN(c.w, rand.Reader, n)
	return nil
}
