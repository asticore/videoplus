package games

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// OwnedGame is a game the person owns in a store.
type OwnedGame struct {
	Store   string `json:"store"`
	StoreID string `json:"storeId"` // empty when the list did not give one
	Title   string `json:"title"`
	Minutes int    `json:"minutes"`
	ItemID  *int64 `json:"itemId"` // the same title in a library
}

// Owned is every store game of one person.
type Owned struct {
	Games       []OwnedGame `json:"games"`
	Steam       bool        `json:"steam"` // the account is linked
	SteamSynced *int64      `json:"steamSynced"`
}

// Import is a list of games from Playnite or typed by hand.
type Import struct {
	Text  string `json:"text"`
	Store string `json:"store"` // for lines that do not say: gog, epic, steam or other
}

// SteamInput links an account. SteamID is the number or the custom profile name.
type SteamInput struct {
	Key     string `json:"key"`
	SteamID string `json:"steamId"`
}

func store(name string) string {
	n := strings.ToLower(name)
	for _, s := range []string{"steam", "gog", "epic"} {
		if strings.Contains(n, s) {
			return s
		}
	}
	return "other"
}

// parseList reads a Playnite export (CSV with a Name column, or JSON) or plain
// lines of titles.
func parseList(text, fallback string) ([]OwnedGame, error) {
	text = strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
	out := []OwnedGame{}
	add := func(title, source string) {
		if title = strings.TrimSpace(title); title != "" {
			s := store(fallback)
			if source != "" {
				s = store(source)
			}
			out = append(out, OwnedGame{Store: s, Title: title})
		}
	}
	if strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{") {
		type named struct{ Name string }
		var list []struct {
			Name   string
			Source json.RawMessage
		}
		if err := json.Unmarshal([]byte(text), &list); err != nil {
			return nil, errors.New("that JSON is not a list of games")
		}
		for _, g := range list {
			var n named
			var source string
			if json.Unmarshal(g.Source, &n) == nil {
				source = n.Name
			} else {
				_ = json.Unmarshal(g.Source, &source) // a source that is neither is left empty
			}
			add(g.Name, source)
		}
		return out, nil
	}
	first, _, _ := strings.Cut(text, "\n")
	sep := ','
	if strings.Count(first, ";") > strings.Count(first, ",") {
		sep = ';'
	}
	head := csv.NewReader(strings.NewReader(first))
	head.Comma, head.LazyQuotes = sep, true
	columns, _ := head.Read()
	name, source := -1, -1
	for i, c := range columns {
		switch strings.ToLower(strings.TrimSpace(c)) {
		case "name":
			name = i
		case "source", "library":
			source = i
		}
	}
	if name < 0 {
		for line := range strings.Lines(text) {
			add(line, "")
		}
		return out, nil
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma, r.LazyQuotes, r.FieldsPerRecord = sep, true, -1
	for row := 0; ; row++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, errors.New("that CSV could not be read")
		}
		if row == 0 || name >= len(rec) {
			continue
		}
		from := ""
		if source >= 0 && source < len(rec) {
			from = rec[source]
		}
		add(rec[name], from)
	}
}

func (s *service) owned(ctx context.Context, u auth.User) (Owned, error) {
	out := Owned{Games: []OwnedGame{}}
	err := s.db.QueryRowContext(ctx, `SELECT synced_at FROM games_steam WHERE user_id = ?`, u.ID).Scan(&out.SteamSynced)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.Steam = err == nil

	where, args := visible(u)
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.title FROM items i WHERE `+where, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	local := map[string]int64{}
	for rows.Next() {
		var id int64
		var t string
		if err := rows.Scan(&id, &t); err != nil {
			return out, err
		}
		local[normal(t)] = id
	}
	if err := rows.Close(); err != nil {
		return out, err
	}

	// A linked account is better than an imported copy of the same game.
	list, err := s.db.QueryContext(ctx, `SELECT source, store, store_id, title, minutes FROM games_owned WHERE user_id = ?
		ORDER BY source = 'import', title COLLATE NOCASE`, u.ID)
	if err != nil {
		return out, err
	}
	defer list.Close()
	seen := map[string]bool{}
	for list.Next() {
		var source string
		var g OwnedGame
		if err := list.Scan(&source, &g.Store, &g.StoreID, &g.Title, &g.Minutes); err != nil {
			return out, err
		}
		key := g.Store + "/" + normal(g.Title)
		if source == "import" {
			if seen[key] {
				continue
			}
			g.StoreID = ""
		}
		seen[key] = true
		if id, ok := local[normal(g.Title)]; ok {
			g.ItemID = &id
		}
		out.Games = append(out.Games, g)
	}
	slices.SortFunc(out.Games, func(a, b OwnedGame) int { return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) })
	return out, list.Err()
}

func (s *service) sendOwned(w http.ResponseWriter, r *http.Request) error {
	out, err := s.owned(r.Context(), auth.From(r.Context()))
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleOwned(w http.ResponseWriter, r *http.Request) error { return s.sendOwned(w, r) }

func (s *service) replace(ctx context.Context, user int64, source string, games []OwnedGame) error {
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM games_owned WHERE user_id = ? AND source = ?`, user, source); err != nil {
			return err
		}
		for _, g := range games {
			id := g.StoreID
			if id == "" {
				id = normal(g.Title)
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO games_owned (user_id, source, store, store_id, title, minutes) VALUES (?, ?, ?, ?, ?, ?)`,
				user, source, g.Store, id, g.Title, g.Minutes); err != nil {
				return err
			}
		}
		return nil
	})
}

// handleImport reads up to 1 MB, which is some ten thousand titles.
func (s *service) handleImport(w http.ResponseWriter, r *http.Request) error {
	var in Import
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	games, err := parseList(in.Text, in.Store)
	if err != nil {
		return httpx.BadRequest("Could not import: %v.", err)
	}
	if err := s.replace(r.Context(), auth.From(r.Context()).ID, "import", games); err != nil {
		return err
	}
	return s.sendOwned(w, r)
}

var steamNumber = regexp.MustCompile(`^\d{17}$`)

func (s *service) steam(ctx context.Context, call string, q url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", s.steamAPI+"/"+call+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	err = s.ask(req, out)
	if errors.Is(err, errKey) {
		return httpx.BadRequest("Steam did not accept the key or account number.")
	}
	if err != nil {
		return httpx.Unavailable("Could not ask Steam: %v.", err)
	}
	return nil
}

func (s *service) syncSteam(ctx context.Context, user int64, key, id string) error {
	var res struct {
		Response struct {
			Count *int `json:"game_count"`
			Games []struct {
				ID      int64  `json:"appid"`
				Name    string `json:"name"`
				Minutes int    `json:"playtime_forever"`
			} `json:"games"`
		} `json:"response"`
	}
	q := url.Values{"key": {key}, "steamid": {id}, "include_appinfo": {"1"}, "include_played_free_games": {"1"}, "format": {"json"}}
	if err := s.steam(ctx, "IPlayerService/GetOwnedGames/v1/", q, &res); err != nil {
		return err
	}
	if res.Response.Count == nil {
		return httpx.BadRequest("Steam shows no games. Set Game details to Public in your Steam privacy settings.")
	}
	games := []OwnedGame{}
	for _, g := range res.Response.Games {
		games = append(games, OwnedGame{Store: "steam", StoreID: strconv.FormatInt(g.ID, 10), Title: g.Name, Minutes: g.Minutes})
	}
	if err := s.replace(ctx, user, "steam", games); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE games_steam SET synced_at = ? WHERE user_id = ?`, db.Now(), user)
	return err
}

func (s *service) handleSteam(w http.ResponseWriter, r *http.Request) error {
	var in SteamInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	user := auth.From(ctx).ID
	in.Key, in.SteamID = strings.TrimSpace(in.Key), strings.Trim(strings.TrimSpace(in.SteamID), "/")
	if in.Key == "" {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM games_steam WHERE user_id = ?`, user); err != nil {
			return err
		}
		if err := s.replace(ctx, user, "steam", nil); err != nil {
			return err
		}
		return s.sendOwned(w, r)
	}
	// A pasted profile address ends in the number or the custom name.
	in.SteamID = in.SteamID[strings.LastIndex(in.SteamID, "/")+1:]
	if in.SteamID == "" {
		return httpx.BadRequest("Type your Steam ID or profile name.")
	}
	if !steamNumber.MatchString(in.SteamID) {
		var res struct {
			Response struct {
				ID string `json:"steamid"`
			} `json:"response"`
		}
		if err := s.steam(ctx, "ISteamUser/ResolveVanityURL/v1/", url.Values{"key": {in.Key}, "vanityurl": {in.SteamID}}, &res); err != nil {
			return err
		}
		if res.Response.ID == "" {
			return httpx.BadRequest("Steam knows no profile called %s.", in.SteamID)
		}
		in.SteamID = res.Response.ID
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO games_steam (user_id, api_key, steam_id) VALUES (?, ?, ?)
		ON CONFLICT DO UPDATE SET api_key = excluded.api_key, steam_id = excluded.steam_id`, user, in.Key, in.SteamID); err != nil {
		return err
	}
	if err := s.syncSteam(ctx, user, in.Key, in.SteamID); err != nil {
		return err
	}
	return s.sendOwned(w, r)
}

func (s *service) handleSync(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	user := auth.From(ctx).ID
	var key, id string
	err := s.db.QueryRowContext(ctx, `SELECT api_key, steam_id FROM games_steam WHERE user_id = ?`, user).Scan(&key, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.BadRequest("Link your Steam account first.")
	}
	if err != nil {
		return err
	}
	if err := s.syncSteam(ctx, user, key, id); err != nil {
		return err
	}
	return s.sendOwned(w, r)
}
