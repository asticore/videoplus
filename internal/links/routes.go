package links

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// both decodes one JSON answer into two values.
type both struct{ a, b any }

func (x *both) UnmarshalJSON(raw []byte) error {
	if x.a != nil {
		if err := json.Unmarshal(raw, x.a); err != nil {
			return err
		}
	}
	return json.Unmarshal(raw, x.b)
}

// Saved is the settings as the page gets them: secrets are left out.
type Saved struct {
	Settings
	HasTraktSecret  bool `json:"hasTraktSecret"`
	HasLastfmSecret bool `json:"hasLastfmSecret"`
	HasDiscord      bool `json:"hasDiscord"`
}

// Account is one platform as a person sees it.
type Account struct {
	Service   string `json:"service"`
	Name      string `json:"name"`
	Ready     bool   `json:"ready"` // the admin has set it up
	Connected bool   `json:"connected"`
	Error     string `json:"error"`
}

// ServiceInput names a platform.
type ServiceInput struct {
	Service string `json:"service"`
}

// Waiting says whether a sign-in has finished.
type Waiting struct {
	Connected bool `json:"connected"`
}

// Status is what Home Assistant reads.
type Status struct {
	Playing []string `json:"playing"`
	Movies  int      `json:"movies"`
	Shows   int      `json:"shows"`
	Albums  int      `json:"albums"`
	Recent  []string `json:"recent"`
}

func webAddress(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// Routes are the module's endpoints.
func (s *Service) Routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/links/settings", Access: httpx.Admin, Summary: "Links to other platforms", Resp: Saved{}, Handle: s.handleSettings},
		{Method: "PUT", Path: "/api/links/settings", Access: httpx.Admin, Summary: "Change the links", Req: Settings{}, Resp: Saved{}, Handle: s.handleSave},
		{Method: "POST", Path: "/api/links/refresh", Access: httpx.Admin, Summary: "Ask the other servers to rescan now", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if err := s.Refresh(r.Context()); err != nil {
				return httpx.Unavailable("%s", err)
			}
			return httpx.NoContent(w)
		}},
		{Method: "GET", Path: "/api/links/accounts", Access: httpx.User, Summary: "Your linked accounts", Resp: []Account{}, Handle: s.handleAccounts},
		{Method: "POST", Path: "/api/links/accounts", Access: httpx.User, Summary: "Start linking an account", Req: ServiceInput{}, Resp: Link{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			c, service, err := s.ask(w, r)
			if err != nil {
				return err
			}
			l, err := s.start(r.Context(), c, auth.From(r.Context()).ID, service)
			if err != nil {
				return httpx.Unavailable("%s", err)
			}
			return httpx.JSON(w, l)
		}},
		{Method: "POST", Path: "/api/links/accounts/finish", Access: httpx.User, Summary: "Check whether you have allowed the link", Req: ServiceInput{}, Resp: Waiting{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			c, service, err := s.ask(w, r)
			if err != nil {
				return err
			}
			err = s.finish(r.Context(), c, auth.From(r.Context()).ID, service)
			if errors.Is(err, errNotYet) {
				return httpx.JSON(w, Waiting{})
			}
			if err != nil {
				return httpx.Unavailable("%s", err)
			}
			return httpx.JSON(w, Waiting{Connected: true})
		}},
		{Method: "DELETE", Path: "/api/links/accounts/{service}", Access: httpx.User, Summary: "Unlink an account", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if _, err := s.db.ExecContext(r.Context(), `DELETE FROM links_accounts WHERE user_id = ? AND service = ?`, auth.From(r.Context()).ID, r.PathValue("service")); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
		{Method: "GET", Path: "/api/links/status", Access: httpx.User, Summary: "What is playing and how much there is, for Home Assistant", Resp: Status{}, Handle: s.handleStatus},
	}
}

func (s *Service) ask(w http.ResponseWriter, r *http.Request) (Settings, string, error) {
	var in ServiceInput
	if err := httpx.Body(w, r, &in); err != nil {
		return Settings{}, "", err
	}
	c, err := s.settings(r.Context())
	if err != nil {
		return c, "", err
	}
	if !ready(c, in.Service) {
		return c, "", httpx.BadRequest("An admin has to set that up first, under Links.")
	}
	return c, in.Service, nil
}

func ready(c Settings, service string) bool {
	switch service {
	case "trakt":
		return c.TraktID != "" && c.TraktSecret != ""
	case "lastfm":
		return c.LastfmKey != "" && c.LastfmSecret != ""
	}
	return false
}

func hide(c Settings) Saved {
	out := Saved{HasTraktSecret: c.TraktSecret != "", HasLastfmSecret: c.LastfmSecret != "", HasDiscord: c.Discord != ""}
	c.TraktSecret, c.LastfmSecret, c.Discord, c.Announced = "", "", "", 0
	c.Servers = slices.Clone(c.Servers)
	for i := range c.Servers {
		c.Servers[i].Token = ""
	}
	out.Settings = c
	return out
}

func (s *Service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	c, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, hide(c))
}

// handleSave keeps a saved secret when its field comes back empty. "-" for the
// Discord address removes it.
func (s *Service) handleSave(w http.ResponseWriter, r *http.Request) error {
	var in Settings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	old, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	in.TraktID, in.LastfmKey = strings.TrimSpace(in.TraktID), strings.TrimSpace(in.LastfmKey)
	if in.TraktSecret == "" && in.TraktID != "" {
		in.TraktSecret = old.TraktSecret
	}
	if in.LastfmSecret == "" && in.LastfmKey != "" {
		in.LastfmSecret = old.LastfmSecret
	}
	switch in.Discord {
	case "":
		in.Discord = old.Discord
	case "-":
		in.Discord = ""
	}
	if in.Discord != "" && !webAddress(in.Discord) {
		return httpx.BadRequest("Enter the full webhook address from Discord.")
	}
	in.Announced = old.Announced
	if in.Discord != "" && old.Discord == "" {
		if in.Announced, err = s.newest(r.Context()); err != nil {
			return err
		}
	}
	if in.Servers == nil {
		in.Servers = []Server{}
	}
	for i := range in.Servers {
		x := &in.Servers[i]
		x.URL = strings.TrimRight(strings.TrimSpace(x.URL), "/")
		if !slices.Contains([]string{"plex", "jellyfin", "emby"}, x.Kind) || !webAddress(x.URL) {
			return httpx.BadRequest("Each server needs its kind and its full address.")
		}
		if x.Token == "" { // only for the same address, so a token is never sent elsewhere
			if j := slices.IndexFunc(old.Servers, func(o Server) bool { return o.URL == x.URL && o.Kind == x.Kind }); j >= 0 {
				x.Token = old.Servers[j].Token
			}
		}
		if x.Token == "" {
			return httpx.BadRequest("Enter the token for %s.", x.URL)
		}
	}
	if err := s.save(r.Context(), in); err != nil {
		return err
	}
	return httpx.JSON(w, hide(in))
}

func (s *Service) handleAccounts(w http.ResponseWriter, r *http.Request) error {
	c, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	out := []Account{{Service: "trakt", Name: "Trakt"}, {Service: "lastfm", Name: "Last.fm"}}
	for i := range out {
		a := &out[i]
		a.Ready = ready(c, a.Service)
		var n int
		if err := s.db.QueryRowContext(r.Context(), `SELECT count(*), coalesce(max(error), '') FROM links_accounts WHERE user_id = ? AND service = ?`, auth.From(r.Context()).ID, a.Service).Scan(&n, &a.Error); err != nil {
			return err
		}
		a.Connected = n > 0
	}
	return httpx.JSON(w, out)
}

// handleStatus shows only what the asking person may see.
func (s *Service) handleStatus(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	where, args := u.LibraryFilter("i.library_id")
	out := Status{Playing: []string{}, Recent: []string{}}
	rows, err := s.db.QueryContext(r.Context(), `SELECT i.type, count(*) FROM items i WHERE i.available = 1 AND i.type IN ('movie', 'show', 'album') AND `+where+` GROUP BY i.type`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			return err
		}
		switch kind {
		case "movie":
			out.Movies = n
		case "show":
			out.Shows = n
		case "album":
			out.Albums = n
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	list := func(into *[]string, query string, a ...any) error {
		rows, err := s.db.QueryContext(r.Context(), query, a...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return err
			}
			*into = append(*into, v)
		}
		return rows.Err()
	}
	// Someone who is watching reports the position every few seconds.
	if err := list(&out.Playing, `SELECT i.title FROM progress p JOIN items i ON i.id = p.item_id WHERE p.user_id = ? AND p.position > 0 AND p.updated_at > ? AND `+where+` ORDER BY p.updated_at DESC`,
		append([]any{u.ID, now() - time.Minute.Milliseconds()}, args...)...); err != nil {
		return err
	}
	if err := list(&out.Recent, `SELECT i.title FROM items i WHERE i.available = 1 AND i.type IN ('movie', 'show', 'album') AND `+where+` ORDER BY i.added_at DESC, i.id DESC LIMIT 5`, args...); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}
