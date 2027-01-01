package games

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

// Game is one game in a library.
type Game struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Year     int    `json:"year"`
	Platform string `json:"platform"`
}

// Platform is a platform with games in it.
type Platform struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// List is one page of games.
type List struct {
	Games     []Game     `json:"games"`
	Total     int        `json:"total"`
	Platforms []Platform `json:"platforms"`
}

// Detail is what a game's page needs.
type Detail struct {
	Game
	PlatformName string   `json:"platformName"`
	Overview     string   `json:"overview"`
	Released     string   `json:"released"`
	Genres       []string `json:"genres"`
	Files        []string `json:"files"`
	Playable     bool     `json:"playable"` // in the browser
	// Why says why not.
	Why   string `json:"why"`
	Saved bool   `json:"saved"` // this user has a save
}

// Settings says what is set up. The secret is never sent back.
type Settings struct {
	IGDB       bool   `json:"igdb"`
	ClientID   string `json:"clientId"`
	Thumbnails bool   `json:"thumbnails"`
}

// SettingsInput changes what it names. An empty client ID removes IGDB.
type SettingsInput struct {
	ClientID     *string `json:"clientId"`
	ClientSecret *string `json:"clientSecret"`
	Thumbnails   *bool   `json:"thumbnails"`
}

// Match is an IGDB search result.
type Match struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Year    int    `json:"year"`
	Summary string `json:"summary"`
}

// Choice picks a search result for a game.
type Choice struct {
	ID int64 `json:"id"`
}

const maxSave = 64 << 20

func (s *service) routes() []httpx.Route {
	get := func(p, summary string, access httpx.Access, resp any, h func(http.ResponseWriter, *http.Request) error) httpx.Route {
		return httpx.Route{Method: "GET", Path: p, Access: access, Summary: summary, Resp: resp, Handle: h}
	}
	return []httpx.Route{
		get("/api/games/list", "Games you can see. Query: search, platform, rules, sort, order, seed, offset, limit, only=ids", httpx.User, List{}, s.handleList),
		get("/api/games/item/{id}", "One game", httpx.User, Detail{}, s.handleGame),
		get("/api/games/item/{id}/play", "The page that plays a retro game", httpx.User, nil, s.handlePlay),
		get("/api/games/item/{id}/rom/{name}", "The game file, for the emulator", httpx.User, nil, s.handleROM),
		get("/api/games/item/{id}/bios/{name}", "A BIOS file from the library's bios folder", httpx.User, nil, s.handleBIOS),
		get("/api/games/item/{id}/save/{kind}", "Your save. kind is state or sram", httpx.User, nil, s.handleSave),
		{Method: "PUT", Path: "/api/games/item/{id}/save/{kind}", Access: httpx.User, Summary: "Keep your save. The body is the raw file", Handle: s.handleStore},
		get("/api/games/emulator/{path...}", "The emulator, downloaded on first use", httpx.User, nil, s.handleEmulator),
		get("/api/games/settings", "Where artwork and details come from", httpx.Admin, Settings{}, s.handleSettings),
		{Method: "PUT", Path: "/api/games/settings", Access: httpx.Admin, Summary: "Change artwork sources", Req: SettingsInput{}, Resp: Settings{}, Handle: s.handleConfigure},
		get("/api/games/item/{id}/matches", "Search IGDB for a game. Query: title", httpx.Admin, []Match{}, s.handleMatches),
		{Method: "PUT", Path: "/api/games/item/{id}/match", Access: httpx.Admin, Summary: "Use a search result", Req: Choice{}, Handle: s.handleMatch},
		get("/api/games/owned", "Games you own in stores", httpx.User, Owned{}, s.handleOwned),
		{Method: "POST", Path: "/api/games/owned", Access: httpx.User, Summary: "Replace your imported list: a Playnite CSV or JSON export, or one title per line", Req: Import{}, Resp: Owned{}, Handle: s.handleImport},
		{Method: "PUT", Path: "/api/games/steam", Access: httpx.User, Summary: "Link your Steam account and fetch its games. An empty key unlinks it", Req: SteamInput{}, Resp: Owned{}, Handle: s.handleSteam},
		{Method: "POST", Path: "/api/games/steam/sync", Access: httpx.User, Summary: "Fetch your Steam games again", Resp: Owned{}, Handle: s.handleSync},
	}
}

// visible limits a query on items i to the games this user may see.
func visible(u auth.User) (string, []any) {
	where, args := u.LibraryFilter("i.library_id")
	return `i.type = 'game' AND i.available = 1 AND ` + where, args
}

func like(text string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
}

func (s *service) handleList(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	where, args := visible(auth.From(ctx))
	if text := strings.TrimSpace(r.URL.Query().Get("search")); text != "" {
		where += ` AND i.title LIKE ? ESCAPE '\'`
		args = append(args, like(text))
	}
	rules, err := library.ParseRules(r)
	if err != nil {
		return err
	}
	u, q := auth.From(ctx), r.URL.Query()
	sql, more, err := s.lib.Where(u, rules)
	if err != nil {
		return err
	}
	where, args = where+" AND "+sql, append(args, more...)
	out := List{Games: []Game{}, Platforms: []Platform{}}
	rows, err := s.db.QueryContext(ctx, `SELECT coalesce(json_extract(i.extra, '$.platform'), ''), count(*) FROM items i JOIN libraries l ON l.id = i.library_id WHERE `+where+` GROUP BY 1`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	want := r.URL.Query().Get("platform")
	for rows.Next() {
		var p Platform
		if err := rows.Scan(&p.ID, &p.Count); err != nil {
			return err
		}
		known, _ := byID(p.ID)
		p.Name = known.name
		out.Platforms = append(out.Platforms, p)
		if want == "" || want == p.ID {
			out.Total += p.Count
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	slices.SortFunc(out.Platforms, func(a, b Platform) int { return strings.Compare(a.Name, b.Name) })
	if want != "" {
		where += ` AND json_extract(i.extra, '$.platform') = ?`
		args = append(args, want)
	}
	if q.Get("only") == "ids" {
		return s.lib.OnlyIDs(w, r, `FROM items i JOIN libraries l ON l.id = i.library_id WHERE `+where, args)
	}
	args = append(args, httpx.QueryInt(r, "limit", 60, 1, 500), httpx.QueryInt(r, "offset", 0, 0, 1<<31-1))
	games, err := s.db.QueryContext(ctx, `SELECT i.id, i.title, i.year, coalesce(json_extract(i.extra, '$.platform'), '') FROM items i
		JOIN libraries l ON l.id = i.library_id WHERE `+where+` ORDER BY `+library.SortFrom(r)+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return err
	}
	defer games.Close()
	for games.Next() {
		var g Game
		if err := games.Scan(&g.ID, &g.Title, &g.Year, &g.Platform); err != nil {
			return err
		}
		out.Games = append(out.Games, g)
	}
	if err := games.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

type game struct {
	library.Item
	extra extra
	files []library.MediaFile
}

// game loads a game the user may see.
func (s *service) game(r *http.Request) (game, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return game{}, err
	}
	ctx := r.Context()
	u := auth.From(ctx)
	item, err := s.lib.Item(ctx, u, id)
	if err != nil {
		return game{}, err
	}
	if item.Type != "game" {
		return game{}, httpx.NotFound("That game was not found.")
	}
	g := game{Item: item}
	if err := json.Unmarshal(item.Extra, &g.extra); err != nil {
		return g, err
	}
	g.files, err = s.lib.Files(ctx, u, id)
	return g, err
}

// playFile picks the file the emulator can load on its own. A cue sheet or a
// playlist needs other files beside it, which the browser does not have.
func (g game) playFile() (library.MediaFile, string) {
	p, _ := byID(g.extra.Platform)
	if p.core == "" {
		return library.MediaFile{}, p.name + " games cannot play in a browser yet."
	}
	for _, f := range g.files {
		if e := strings.ToLower(path.Ext(f.Name)); e != ".cue" && e != ".m3u" {
			return f, ""
		}
	}
	return library.MediaFile{}, "Playing in the browser needs one file. Convert this disc to CHD."
}

func (s *service) handleGame(w http.ResponseWriter, r *http.Request) error {
	g, err := s.game(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p, _ := byID(g.extra.Platform)
	out := Detail{Game: Game{g.ID, g.Title, g.Year, p.id}, PlatformName: p.name, Overview: g.Overview, Released: g.Released, Genres: []string{}, Files: []string{}}
	for _, f := range g.files {
		out.Files = append(out.Files, f.Name)
	}
	_, out.Why = g.playFile()
	out.Playable = out.Why == ""
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM games_saves WHERE user_id = ? AND item_id = ?)`, auth.From(ctx).ID, g.ID).Scan(&out.Saved); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT value FROM item_tags WHERE item_id = ? AND kind = 'genre' ORDER BY value`, g.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return err
		}
		out.Genres = append(out.Genres, v)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) send(w http.ResponseWriter, r *http.Request, l nodes.Location) error {
	body, info, err := s.nodes.Open(r.Context(), l)
	if err != nil {
		return httpx.Unavailable("The file cannot be read. Its computer may be offline.")
	}
	defer body.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", modified(info.Modified), body)
	return nil
}

func (s *service) handleROM(w http.ResponseWriter, r *http.Request) error {
	g, err := s.game(r)
	if err != nil {
		return err
	}
	f, why := g.playFile()
	if why != "" {
		return httpx.NotFound("%s", why)
	}
	return s.send(w, r, *f.Location)
}

// biosFiles lists bios/<platform>/ in the library folder that holds the game.
func (s *service) biosFiles(ctx context.Context, g game) (nodes.Location, []string) {
	for _, f := range g.files {
		node, err := s.nodes.Get(f.Location.Node)
		if err != nil {
			continue
		}
		dir := nodes.Location{Node: f.Location.Node, Root: f.Location.Root, Rel: "bios/" + g.extra.Platform}
		names, err := node.ReadDir(ctx, dir.Root, dir.Rel)
		if err != nil {
			continue
		}
		names = slices.DeleteFunc(names, func(n string) bool { return strings.HasPrefix(n, ".") })
		if len(names) > 0 {
			slices.Sort(names)
			return dir, names
		}
	}
	return nodes.Location{}, nil
}

func (s *service) handleBIOS(w http.ResponseWriter, r *http.Request) error {
	g, err := s.game(r)
	if err != nil {
		return err
	}
	dir, names := s.biosFiles(r.Context(), g)
	name := r.PathValue("name")
	if !slices.Contains(names, name) {
		return httpx.NotFound("There is no such BIOS file.")
	}
	dir.Rel += "/" + name
	return s.send(w, r, dir)
}

func saveKind(r *http.Request) (string, error) {
	if k := r.PathValue("kind"); k == "state" || k == "sram" {
		return k, nil
	}
	return "", httpx.NotFound("That was not found.")
}

func (s *service) handleSave(w http.ResponseWriter, r *http.Request) error {
	g, err := s.game(r)
	if err != nil {
		return err
	}
	kind, err := saveKind(r)
	if err != nil {
		return err
	}
	var data []byte
	err = s.db.QueryRowContext(r.Context(), `SELECT data FROM games_saves WHERE user_id = ? AND item_id = ? AND kind = ?`, auth.From(r.Context()).ID, g.ID, kind).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NoContent(w)
	}
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, err = w.Write(data)
	return err
}

func (s *service) handleStore(w http.ResponseWriter, r *http.Request) error {
	g, err := s.game(r)
	if err != nil {
		return err
	}
	kind, err := saveKind(r)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSave))
	if err != nil {
		return httpx.BadRequest("That save is too large or did not arrive whole.")
	}
	if len(data) == 0 {
		return httpx.BadRequest("That save is empty.")
	}
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO games_saves (user_id, item_id, kind, data, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at`, auth.From(r.Context()).ID, g.ID, kind, data, db.Now()); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	c, err := s.config(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, Settings{c.ClientID != "" && c.ClientSecret != "", c.ClientID, !c.NoThumbnails})
}

func (s *service) handleConfigure(w http.ResponseWriter, r *http.Request) error {
	var in SettingsInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	c, err := s.config(ctx)
	if err != nil {
		return err
	}
	if in.ClientID != nil {
		c.ClientID = strings.TrimSpace(*in.ClientID)
		if c.ClientID == "" {
			c.ClientSecret = ""
		}
	}
	if in.ClientSecret != nil && c.ClientID != "" {
		c.ClientSecret = strings.TrimSpace(*in.ClientSecret)
	}
	if in.Thumbnails != nil {
		c.NoThumbnails = !*in.Thumbnails
	}
	if c.ClientID != "" {
		if _, err := s.igdbAccess(ctx, c); err != nil {
			return httpx.BadRequest("IGDB did not accept that: %v.", err)
		}
	}
	if err := settings.Set(ctx, s.db, configKey, c); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM games_state WHERE status = 'unmatched'`); err != nil {
		return err
	}
	if err := s.queueAll(ctx); err != nil {
		return err
	}
	return s.handleSettings(w, r)
}

func (s *service) igdbConfig(ctx context.Context) (options, error) {
	c, err := s.config(ctx)
	if err == nil && c.ClientID == "" {
		err = httpx.BadRequest("Add an IGDB client ID and secret in Settings first.")
	}
	return c, err
}

func (s *service) handleMatches(w http.ResponseWriter, r *http.Request) error {
	g, err := s.game(r)
	if err != nil {
		return err
	}
	c, err := s.igdbConfig(r.Context())
	if err != nil {
		return err
	}
	text := strings.TrimSpace(r.URL.Query().Get("title"))
	if text == "" {
		text = g.Title
	}
	found, err := s.search(r.Context(), c, g.extra.Platform, text)
	if err != nil {
		return httpx.Unavailable("Could not search IGDB: %v.", err)
	}
	out := []Match{}
	for _, f := range found {
		m := Match{ID: f.ID, Title: f.Name, Summary: f.Summary}
		if f.Date != 0 {
			m.Year = modified(f.Date * 1000).UTC().Year()
		}
		out = append(out, m)
	}
	return httpx.JSON(w, out)
}

func (s *service) handleMatch(w http.ResponseWriter, r *http.Request) error {
	g, err := s.game(r)
	if err != nil {
		return err
	}
	var in Choice
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	c, err := s.igdbConfig(ctx)
	if err != nil {
		return err
	}
	found, err := s.igdb(ctx, c, igdbFields+" where id = "+strconv.FormatInt(in.ID, 10)+";")
	if err != nil {
		return httpx.Unavailable("Could not reach IGDB: %v.", err)
	}
	if len(found) == 0 {
		return httpx.NotFound("IGDB has no game with that number.")
	}
	if err := s.apply(ctx, g.ID, found[0]); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO games_state (item_id, status, checked_at) VALUES (?, 'manual', ?)
		ON CONFLICT DO UPDATE SET status = 'manual'`, g.ID, db.Now()); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
