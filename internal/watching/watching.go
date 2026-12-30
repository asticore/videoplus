// Package watching adds what people do around watching: collections, playlists,
// the watchlist and ratings, extras, skipping intros, offline copies, watching
// together, casting and history.
package watching

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/asticore/videoplus/internal/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module starts switched on, because it is part of what people expect.
var Module = module.Module{
	ID: "watching", Name: "Lists, skipping and history", Default: true,
	Description: "Collections, playlists, ratings, skip intro, offline copies, watch together, casting and statistics.",
	Migrations:  sub(),
	Init:        start,
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err)
	}
	return f
}

type service struct {
	module.Deps
	copies  string        // where offline copies are kept
	wake    chan struct{} // there may be background work
	rooms   *rooms
	invites invites
	casts   *casts
}

func start(d module.Deps) (module.Parts, error) {
	s := &service{Deps: d, copies: filepath.Join(d.Config.CacheDir(), "copies"), wake: make(chan struct{}, 1), rooms: newRooms(), casts: newCasts()}
	p := module.Parts{Run: s.run}
	p.Routes = append(p.Routes, s.listRoutes()...)
	p.Routes = append(p.Routes, s.extraRoutes()...)
	p.Routes = append(p.Routes, s.markerRoutes()...)
	p.Routes = append(p.Routes, s.copyRoutes()...)
	p.Routes = append(append(p.Routes, s.togetherRoutes()...), s.peopleRoutes()...)
	p.Routes = append(p.Routes, s.castRoutes()...)
	p.Routes = append(p.Routes, s.statsRoutes()...)
	return p, nil
}

func (s *service) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// run does the slow work one piece at a time, apart from the job queue, so a
// long conversion never holds up a scan.
func (s *service) run(ctx context.Context) error {
	updates, stop := s.Hub.Subscribe()
	defer stop()
	if _, err := s.DB.ExecContext(ctx, `UPDATE watching_copies SET status = 'queued', progress = 0 WHERE status = 'working'`); err != nil {
		return err
	}
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for ctx.Err() == nil {
		s.tidyCopies(ctx)
		worked, err := s.nextCopy(ctx)
		if err == nil && !worked {
			worked, err = s.nextSeason(ctx)
		}
		if err != nil && ctx.Err() == nil {
			s.Log.Warn("background work failed", "module", "watching", "error", err)
		}
		if worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-tick.C:
		case e := <-updates:
			if e.Type != "library.scanned" {
				continue
			}
		}
	}
	return nil
}

// ids reads every row before returning, so the connection is free again.
func ids(ctx context.Context, db *sql.DB, query string, args ...any) ([]int64, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
