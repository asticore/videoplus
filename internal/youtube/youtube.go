// Package youtube follows channels and playlists, plays them with YouTube's own
// player and, when an admin turns it on, downloads them with yt-dlp.
package youtube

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
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
)

//go:embed migrations/*.sql
var migrations embed.FS

const checkEvery = time.Hour

// Module is off until an admin wants it, because it talks to YouTube.
var Module = module.Module{
	ID:          "youtube",
	Name:        "YouTube",
	Description: "Follow channels and playlists, watch them, and optionally download them.",
	Migrations:  sub(),
	Init: func(d module.Deps) (module.Parts, error) {
		s := newService(d)
		d.Library.OnMove(func(ctx context.Context, tx *sql.Tx, root, from, to string) error {
			_, err := tx.ExecContext(ctx, `UPDATE youtube_videos SET rel = ? WHERE root = ? AND rel = ?`, to, root, from)
			return err
		})
		return module.Parts{
			Kinds:  []library.Kind{{ID: kindID, Name: "YouTube downloads", Extensions: extensions, Probe: true, Identify: identify}},
			Routes: s.routes(),
			Run:    s.run,
		}, nil
	},
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

type service struct {
	db    *sql.DB
	log   *slog.Logger
	hub   *events.Hub
	lib   *library.Service
	nodes *nodes.Registry
	media *media.Tools
	tools *tools
	web   *http.Client
	base  string // YouTube's address, changed by tests

	wake chan struct{}

	mu      sync.Mutex
	current int64 // video being downloaded
	percent float64
	cancel  context.CancelFunc
	problem string // why downloads cannot run
}

func newService(d module.Deps) *service {
	return &service{
		db: d.DB, log: d.Log, hub: d.Hub, lib: d.Library, nodes: d.Nodes, media: d.Media,
		tools: newTools(filepath.Join(d.Config.DataDir, "youtube")),
		web:   webClient(),
		base:  "https://www.youtube.com",
		wake:  make(chan struct{}, 1),
	}
}

func (s *service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// run checks for new videos in one goroutine and downloads in another, so a long
// download does not delay the checks.
func (s *service) run(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Go(func() { every(ctx, 5*time.Minute, nil, s.checkDue) })
	wg.Go(func() { every(ctx, time.Minute, s.wake, s.work) })
	wg.Wait()
	return nil
}

func every(ctx context.Context, d time.Duration, wake <-chan struct{}, fn func(context.Context)) {
	t := time.NewTicker(d)
	defer t.Stop()
	for ctx.Err() == nil {
		fn(ctx)
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-wake:
		}
	}
}
