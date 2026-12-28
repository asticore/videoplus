// Package adult adds libraries that are off by default, seen only by accounts an
// admin allowed, and only after that account typed its PIN.
package adult

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
)

const kindID = "adult"

//go:embed migrations/*.sql
var migrations embed.FS

// Module is the adult area. It starts switched off.
var Module = module.Module{
	ID: "adult", Name: "Adult", Description: "A separate library behind a PIN, for accounts you allow.",
	Migrations: sub(), Init: initModule,
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

type service struct {
	db   *sql.DB
	log  *slog.Logger
	hub  *events.Hub
	jobs *jobs.Queue
	http *http.Client

	mu    sync.Mutex
	wrong map[int64][]time.Time // recent wrong PINs, by account
}

// current is the running service, for the download engine, whose kinds are
// registered before there is one.
var current atomic.Pointer[service]

func initModule(d module.Deps) (module.Parts, error) {
	s := &service{db: d.DB, log: d.Log, hub: d.Hub, jobs: d.Jobs, http: &http.Client{Timeout: 30 * time.Second}, wrong: map[int64][]time.Time{}}
	current.Store(s)
	return module.Parts{
		Kinds: []library.Kind{{
			ID: kindID, Name: "Adult", Extensions: extensions, Probe: true, Identify: identify,
			Page: "/adult", PageName: "Private", NoSearch: true,
		}},
		Jobs:   map[string]jobs.Handler{"adult.match": {Run: s.runMatch}},
		Routes: s.routes(),
		Run:    s.run,
	}, nil
}

// run locks accounts again when their time is up, and matches new scenes. A
// restart, or switching the module off, locks everyone.
func (s *service) run(ctx context.Context) error {
	if err := s.lock(ctx, "1"); err != nil {
		return err
	}
	updates, stop := s.hub.Subscribe()
	go func() {
		defer stop()
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				if err := s.lock(context.WithoutCancel(ctx), "1"); err != nil {
					s.log.Warn("could not lock the adult area", "error", err)
				}
				return
			case <-tick.C:
				if err := s.lock(ctx, "expires_at <= ?", time.Now().UnixMilli()); err != nil && ctx.Err() == nil {
					s.log.Warn("could not lock the adult area", "error", err)
				}
			case e := <-updates:
				if e.Type != "library.scanned" {
					continue
				}
				if err := s.jobs.Add(ctx, "adult.match", "all", struct{}{}); err != nil && ctx.Err() == nil {
					s.log.Warn("could not queue scene matching", "error", err)
				}
			}
		}
	}()
	return nil
}
