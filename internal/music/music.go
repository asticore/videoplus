// Package music adds music libraries: artists, albums and songs, matched with
// MusicBrainz, and played without gaps.
package music

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module is the music area.
var Module = module.Module{
	ID: "music", Name: "Music", Description: "Your albums and songs, with covers, lyrics and playback without gaps.",
	Migrations: sub(), Init: initModule,
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

// Settings are what an admin can change.
type Settings struct {
	Online bool `json:"online"` // look up albums and covers
	Lyrics bool `json:"lyrics"` // look up lyrics that are not in the files
	// Types says which of an artist's records to follow: album, ep, single,
	// live, compilation, soundtrack, remix and so on.
	Types []string `json:"types"`
}

const settingsKey = "music.config"

var defaults = Settings{Online: true, Lyrics: true, Types: []string{"album", "ep"}}

type service struct {
	db     *sql.DB
	log    *slog.Logger
	hub    *events.Hub
	lib    *library.Service
	nodes  *nodes.Registry
	media  *media.Tools
	auth   *auth.Service
	http   *http.Client
	brainz *brainz
	covers string // covers that are not next to the music
	cache  string // files prepared for playing

	poke chan struct{} // look for what is missing now

	making [16]sync.Mutex // shared out between cache files
}

// current is the running service, for the download engine, whose kinds are
// registered before there is one.
var current atomic.Pointer[service]

func initModule(d module.Deps) (module.Parts, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	s := &service{db: d.DB, log: d.Log, hub: d.Hub, lib: d.Library, nodes: d.Nodes, media: d.Media, auth: d.Auth, http: client, brainz: &brainz{http: client},
		covers: filepath.Join(d.Config.DataDir, "music", "covers"), cache: filepath.Join(d.Config.CacheDir(), "music"), poke: make(chan struct{}, 1)}
	current.Store(s)
	d.Library.OnRefresh("music", s.again)
	return module.Parts{
		Kinds:  []library.Kind{{ID: "music", Name: "Music", Extensions: extensions, Probe: true, Identify: s.identify, Page: "/music", NoSearch: true}},
		Routes: append(s.routes(), s.appRoutes()...),
		Run:    s.run,
	}, nil
}

func (s *service) settings(ctx context.Context) (Settings, error) {
	return settings.Get(ctx, s.db, settingsKey, defaults)
}

// run looks up what is new after every scan, and again now and then for what
// failed.
func (s *service) run(ctx context.Context) error {
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	wait := time.NewTimer(5 * time.Second)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-ch:
			if e.Type != "library.scanned" {
				continue
			}
			wait.Reset(200 * time.Millisecond)
		case <-s.poke:
			wait.Reset(0)
		case <-wait.C:
			next := 24 * time.Hour
			if err := s.enrich(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("could not finish looking up albums", "error", err)
				next = time.Hour
			}
			wait.Reset(next)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func ext(name string) string { return path.Ext(name) }
