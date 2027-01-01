// Package games adds game libraries: artwork and details, retro games that play
// in the browser with saves that sync, and lists of games owned in stores.
package games

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module starts switched off.
var Module = module.Module{
	ID:          "games",
	Name:        "Games",
	Description: "Your game files with artwork, retro games in the browser, and the games you own in Steam and other stores.",
	Migrations:  sub(),
	Init:        initModule,
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

type service struct {
	db     *sql.DB
	log    *slog.Logger
	hub    *events.Hub
	jobs   *jobs.Queue
	lib    *library.Service
	nodes  *nodes.Registry
	client *http.Client

	images   string // folder for downloaded pictures
	emulator string // folder for the downloaded emulator
	install  sync.Mutex

	igdbToken   string
	igdbExpires time.Time
	igdbKeyUsed string
	token       sync.Mutex

	// Addresses, replaced in tests.
	igdbAPI, igdbAuth, igdbImages, thumbs, steamAPI, registry string
}

func newService(d module.Deps) (*service, error) {
	data, err := filepath.Abs(filepath.Join(d.Config.DataDir, "games"))
	if err != nil {
		return nil, err
	}
	return &service{db: d.DB, log: d.Log, hub: d.Hub, jobs: d.Jobs, lib: d.Library, nodes: d.Nodes,
		images: filepath.Join(data, "images"), emulator: filepath.Join(data, "emulator", emulatorVersion),
		client:  &http.Client{Timeout: 5 * time.Minute},
		igdbAPI: "https://api.igdb.com/v4", igdbAuth: "https://id.twitch.tv/oauth2/token",
		igdbImages: "https://images.igdb.com/igdb/image/upload", thumbs: "https://thumbnails.libretro.com",
		steamAPI: "https://api.steampowered.com", registry: "https://registry.npmjs.org"}, nil
}

func initModule(d module.Deps) (module.Parts, error) {
	s, err := newService(d)
	if err != nil {
		return module.Parts{}, err
	}
	current.Store(s)
	d.Library.OnRefresh("games", s.again)
	d.Library.AddFields(library.Field{ID: "platform", Name: "Platform", Type: "tag", Kinds: []string{"games"}, SQL: platformName()},
		library.Field{ID: "region", Name: "Region or version in its file name", Type: "text", Kinds: []string{"games"}, SQL: "json_extract(i.extra, '$.file')"},
		library.Field{ID: "saved", Name: "You have a save", Type: "yesno", Kinds: []string{"games"}, SQL: "EXISTS (SELECT 1 FROM games_saves w WHERE w.user_id = {user} AND w.item_id = i.id)"})
	return module.Parts{
		Kinds:  []library.Kind{{ID: "games", Name: "Games", Extensions: extensions(), Identify: identify, Page: "/games", NoSearch: true}},
		Jobs:   map[string]jobs.Handler{"games.match": {MaxAttempts: 3, Run: s.runMatch}},
		Routes: s.routes(),
		Run:    s.run,
	}, nil
}

// run looks up new games after each scan.
func (s *service) run(ctx context.Context) error {
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	// A restored or moved data folder keeps its pictures.
	if _, err := s.db.ExecContext(ctx, `UPDATE item_images SET root = ?1 WHERE node_id = 1 AND root <> ?1 AND root LIKE ?2`,
		s.images, "%"+filepath.Join("games", "images")); err != nil {
		return err
	}
	if err := s.queueAll(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("could not queue lookups", "error", err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-ch:
			data, ok := e.Data.(map[string]int64)
			if !ok || e.Type != "library.scanned" {
				continue
			}
			if err := s.queue(ctx, data["libraryId"]); err != nil && ctx.Err() == nil {
				s.log.Error("could not queue lookups", "error", err)
			}
		}
	}
}
