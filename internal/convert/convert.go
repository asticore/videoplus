// Package convert makes files smaller or easier to play, checks them for
// damage, and keeps every original until its replacement has proved itself.
package convert

import (
	"context"
	"embed"
	"io/fs"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module starts on, but converts nothing until an admin sets up a library.
var Module = module.Module{
	ID: "convert", Name: "Convert and compress", Default: true,
	Description: "Save space, make files play everywhere, and find damaged videos.",
	Migrations:  sub(),
	Init: func(d module.Deps) (module.Parts, error) {
		s := &service{Deps: d, running: map[int64]*running{}, wake: make(chan struct{}, 1)}
		return module.Parts{Routes: s.routes(), Run: s.run}, nil
	},
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err)
	}
	return f
}

// Settings apply to all converting.
type Settings struct {
	Paused bool `json:"paused"`
	// Hours limits work to a part of the day, in the server's own time.
	Hours bool   `json:"hours"`
	From  string `json:"from"` // 23:00
	To    string `json:"to"`   // 07:00
	// Streaming says which computers wait while someone is watching: none, main, all.
	Streaming string `json:"streaming"`
	// StopNow stops a running file when work must wait. It starts again later.
	StopNow bool `json:"stopNow"`
	// KeepDays is how long an original can be put back.
	KeepDays int `json:"keepDays"`
	// CheckNew looks for damage in new files: "", quick, thorough.
	CheckNew string `json:"checkNew"`
}

const (
	settingsKey = "convert.settings"
	workersKey  = "convert.workers"
	tdarrKey    = "convert.tdarr"
)

var defaults = Settings{From: "23:00", To: "07:00", Streaming: "main", KeepDays: 14}

type service struct {
	module.Deps

	mu      sync.Mutex
	on      bool
	running map[int64]*running // by task

	// swapping makes sure that only one goroutine moves files around.
	swapping sync.Mutex
	// workerMu protects the read and write of the worker settings.
	workerMu sync.Mutex

	wake chan struct{}
}

type running struct {
	worker int64
	check  bool
	cancel context.CancelCauseFunc
}

func (s *service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *service) changed() { s.Hub.Publish(events.Event{Type: "convert.changed"}) }

func (s *service) settings(ctx context.Context) (Settings, error) {
	return settings.Get(ctx, s.DB, settingsKey, defaults)
}

func (s *service) workerSettings(ctx context.Context) (map[int64]WorkerSettings, error) {
	return settings.Get(ctx, s.DB, workersKey, map[int64]WorkerSettings{})
}

func (s *service) limits(all map[int64]WorkerSettings, id int64) WorkerSettings {
	if w, ok := all[id]; ok {
		return w
	}
	return WorkerSettings{Limit: 1}
}

// waiting says why a computer may not work right now, or "".
func (s *service) waiting(ctx context.Context, set Settings, worker int64) (string, error) {
	if set.Paused {
		return "Paused", nil
	}
	if set.Hours && !within(time.Now().Format("15:04"), set.From, set.To) {
		return "Waiting until " + set.From, nil
	}
	if set.Streaming == "all" || set.Streaming == "main" && worker == nodes.LocalID {
		// Every player saves where it is while it plays, also when it reads the
		// file directly.
		var n int
		err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM progress WHERE updated_at > ? AND position > 0 AND completed = 0`, db.Now()-90_000).Scan(&n)
		if err != nil || n > 0 {
			return "Waiting while someone is watching", err
		}
	}
	return "", nil
}

func within(now, from, to string) bool {
	if from <= to {
		return now >= from && now < to
	}
	return now >= from || now < to
}

func (s *service) run(ctx context.Context) error {
	// A restart cut these off. The half-made file is removed when they start again.
	if _, err := s.DB.ExecContext(ctx, `UPDATE convert_tasks SET status = 'queued', progress = 0, worker_id = NULL WHERE status = 'running'`); err != nil {
		return err
	}
	updates, stop := s.Hub.Subscribe()
	defer stop()
	s.mu.Lock()
	s.on = true
	s.mu.Unlock()
	var wg sync.WaitGroup
	defer func() {
		s.mu.Lock()
		s.on = false
		s.mu.Unlock()
		wg.Wait()
	}()
	// Planning reads whole libraries, so it must not hold up the queue.
	plan := make(chan struct{}, 1)
	plan <- struct{}{}
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-plan:
			case <-time.After(time.Hour):
			}
			s.log(ctx, "could not plan conversions", s.planAll(ctx))
			s.log(ctx, "could not delete old originals", s.purge(ctx))
		}
	})
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		s.log(ctx, "could not start conversions", s.dispatch(ctx, &wg))
		select {
		case <-ctx.Done():
			return nil
		case <-s.wake:
		case <-tick.C:
		case e := <-updates:
			if e.Type == "library.scanned" {
				select {
				case plan <- struct{}{}:
				default:
				}
			}
		}
	}
}

func (s *service) log(ctx context.Context, what string, err error) {
	if err != nil && ctx.Err() == nil {
		s.Log.Error(what, "error", err)
	}
}
