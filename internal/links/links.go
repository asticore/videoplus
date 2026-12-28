// Package links connects Video Plus to other platforms: it sends what people
// watch to Trakt and what they listen to to Last.fm, tells a Discord channel
// about new titles, gives Home Assistant a status to read, and asks an existing
// Plex, Jellyfin or Emby server to rescan. Nothing from a private library ever
// leaves the server.
package links

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module registers the links.
var Module = module.Module{
	ID:          "links",
	Name:        "Links to other platforms",
	Description: "Trakt, Last.fm, Discord, Home Assistant, and keeping a Plex, Jellyfin or Emby server up to date.",
	Default:     true,
	Migrations:  sub(),
	Init: func(d module.Deps) (module.Parts, error) {
		s := New(d.DB, d.Log, d.Hub)
		return module.Parts{Routes: s.Routes(), Run: s.Run}, nil
	},
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

// Service does the linking.
type Service struct {
	db  *sql.DB
	log *slog.Logger
	hub *events.Hub

	// The addresses of the platforms, which tests change.
	Trakt, Lastfm string

	mu      sync.Mutex
	pending map[int64]pending // sign-ins that wait for the person
}

// New makes the service.
func New(d *sql.DB, log *slog.Logger, hub *events.Hub) *Service {
	return &Service{db: d, log: log, hub: hub, Trakt: "https://api.trakt.tv", Lastfm: "https://ws.audioscrobbler.com/2.0/", pending: map[int64]pending{}}
}

// Run sends what is new every minute, and asks the other servers to rescan
// after a library here was scanned.
func (s *Service) Run(ctx context.Context) error {
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	dirty := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-ch:
			dirty = dirty || e.Type == "library.scanned"
		case <-tick.C:
			if dirty {
				dirty = false
				s.note(ctx, "could not ask another server to rescan", s.Refresh(ctx))
			}
			s.note(ctx, "could not send what was played", s.Send(ctx))
			s.note(ctx, "could not post to Discord", s.Announce(ctx))
		}
	}
}

func (s *Service) note(ctx context.Context, what string, err error) {
	if err != nil && ctx.Err() == nil {
		s.log.Warn(what, "error", err)
	}
}

// Server is a Plex, Jellyfin or Emby server that is kept up to date.
type Server struct {
	Kind  string `json:"kind"` // plex, jellyfin or emby
	URL   string `json:"url"`
	Token string `json:"token"` // never sent back; empty keeps the saved one
}

// Settings is what an admin sets up.
type Settings struct {
	TraktID      string   `json:"traktId"`
	TraktSecret  string   `json:"traktSecret"`
	LastfmKey    string   `json:"lastfmKey"`
	LastfmSecret string   `json:"lastfmSecret"`
	Discord      string   `json:"discord"` // a channel's webhook address
	Servers      []Server `json:"servers"`
	// Announced is the newest item Discord was told about.
	Announced int64 `json:"announced,omitempty"`
}

func (s *Service) settings(ctx context.Context) (Settings, error) {
	c := Settings{Servers: []Server{}}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT data FROM links_settings WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	err = json.Unmarshal([]byte(raw), &c)
	if c.Servers == nil {
		c.Servers = []Server{}
	}
	return c, err
}

func (s *Service) save(ctx context.Context, c Settings) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO links_settings (id, data) VALUES (1, ?) ON CONFLICT DO UPDATE SET data = excluded.data`, string(raw))
	return err
}

var client = &http.Client{Timeout: 20 * time.Second}

// call sends in as JSON, or as a form when it is url.Values, and reads JSON into
// out. The status comes back so that callers can tell refusals apart.
func call(ctx context.Context, method, at string, in, out any, headers ...string) (int, error) {
	var body io.Reader
	kind := "application/json"
	switch v := in.(type) {
	case nil:
	case url.Values:
		body, kind = strings.NewReader(v.Encode()), "application/x-www-form-urlencoded"
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, at, body)
	if err != nil {
		return 0, errors.New("that is not a web address")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "VideoPlus")
	if body != nil {
		req.Header.Set("Content-Type", kind)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := client.Do(req)
	if err != nil {
		// The address can hold a token or a webhook secret, so leave it out.
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return 0, fmt.Errorf("could not connect to %s: %w", req.URL.Host, err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return res.StatusCode, fmt.Errorf("%s answered %s", req.URL.Host, res.Status)
	}
	if out != nil && res.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out); err != nil {
			return res.StatusCode, fmt.Errorf("%s sent an answer that can't be read", req.URL.Host)
		}
	}
	return res.StatusCode, nil
}

// Refresh asks every server to rescan its libraries.
func (s *Service) Refresh(ctx context.Context) error {
	c, err := s.settings(ctx)
	if err != nil {
		return err
	}
	var all []error
	for _, x := range c.Servers {
		all = append(all, refresh(ctx, x))
	}
	return errors.Join(all...)
}

func refresh(ctx context.Context, x Server) error {
	base := strings.TrimRight(x.URL, "/")
	var err error
	if x.Kind == "plex" {
		_, err = call(ctx, "GET", base+"/library/sections/all/refresh", nil, nil, "X-Plex-Token", x.Token)
	} else {
		_, err = call(ctx, "POST", base+"/Library/Refresh", nil, nil, "X-Emby-Token", x.Token)
	}
	return err
}

// Announce tells the Discord channel about movies and shows added since last
// time.
func (s *Service) Announce(ctx context.Context) error {
	c, err := s.settings(ctx)
	if err != nil || c.Discord == "" {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.title, i.year FROM items i JOIN libraries l ON l.id = i.library_id
		WHERE i.id > ? AND i.type IN ('movie', 'show', 'album') AND i.available = 1 AND l.owner_id IS NULL ORDER BY i.id LIMIT 500`, c.Announced)
	if err != nil {
		return err
	}
	defer rows.Close()
	var names []string
	last, n := c.Announced, 0
	for rows.Next() {
		var id int64
		var title string
		var year int
		if err := rows.Scan(&id, &title, &year); err != nil {
			return err
		}
		if year > 0 {
			title = fmt.Sprintf("%s (%d)", title, year)
		}
		last, n = id, n+1
		if len(names) < 15 {
			names = append(names, title)
		}
	}
	if err := rows.Err(); err != nil || n == 0 {
		return err
	}
	text := "New in the library: " + strings.Join(names, ", ")
	if n > len(names) {
		text += fmt.Sprintf(" and %d more", n-len(names))
	}
	if r := []rune(text); len(r) > 1900 {
		text = string(r[:1900])
	}
	// No mentions, so that a title can't ping the channel.
	if _, err := call(ctx, "POST", c.Discord, map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}}, nil); err != nil {
		return err
	}
	c.Announced = last
	return s.save(ctx, c)
}

// newest is where Discord starts, so that a whole library is not posted.
func (s *Service) newest(ctx context.Context) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM items`).Scan(&id)
	return id, err
}

func now() int64 { return db.Now() }
