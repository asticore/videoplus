// Package photos adds photo libraries: a timeline, a map, albums, sharing,
// backup from phones, and optional AI that runs on the owner's own computers.
package photos

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"github.com/asticore/videoplus/internal/settings"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
)

//go:embed migrations/*.sql
var migrations embed.FS

const kindID = "photos"

// Module is on from the start. AI is a separate choice inside it.
var Module = module.Module{
	ID: "photos", Name: "Photos", Description: "Your photos and videos by date, place, person and album. Back up phones and share with family.", Default: true,
	Migrations: sub(),
	Init:       initModule,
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
	jobs  *jobs.Queue
	nodes *nodes.Registry
	media *media.Tools
	auth  authenticator
	data  string // kept
	cache string // can be made again

	making   [32]sync.Mutex
	decoding chan struct{}
	wake     chan struct{}
	touched  chan int64 // libraries that got a new file

	mu       sync.Mutex
	progress Progress

	ai    *brain
	tiles *tileSource
}

func initModule(d module.Deps) (module.Parts, error) {
	s := &service{db: d.DB, log: d.Log, hub: d.Hub, lib: d.Library, jobs: d.Jobs, nodes: d.Nodes, media: d.Media, auth: d.Auth,
		data: filepath.Join(d.Config.DataDir, "photos"), cache: filepath.Join(d.Config.CacheDir(), "photos"),
		decoding: make(chan struct{}, min(4, max(1, runtime.NumCPU()/2))), wake: make(chan struct{}, 1), touched: make(chan int64, 64)}
	if err := os.MkdirAll(s.cache, 0o750); err != nil {
		return module.Parts{}, err
	}
	s.ai = newBrain(s)
	s.tiles = newTileSource(s)
	return module.Parts{
		Kinds: []library.Kind{{ID: kindID, Name: "Photos", Extensions: allExts, Identify: identify, Page: "/photos", NoSearch: true}},
		Jobs: map[string]jobs.Handler{
			"photos.import": {Run: s.runImport},
			"photos.ai":     {Run: s.ai.runInstall},
		},
		Routes: s.routes(),
		Run:    s.run,
	}, nil
}

// identify gives each photo its own item. The files of one shot, such as a raw
// file with its JPEG, or a Live Photo with its video, share an item.
func identify(f library.File) (library.Placement, bool) {
	dir, name := path.Split(f.Rel)
	main := name
	if isRaw(name) || isVideo(name) {
		for _, e := range []string{".heic", ".heif", ".hif", ".jpg", ".jpeg"} {
			if other, ok := f.Find(strings.TrimSuffix(dir, "/"), stem(name)+e); ok {
				main = other
				break
			}
		}
	}
	key, err := json.Marshal([]any{f.Node, f.Root, dir + main})
	if err != nil {
		return library.Placement{}, false
	}
	return library.Placement{Items: []library.Spec{{Type: "photo", Key: string(key), Title: main}}}, true
}

// run reads new photos whenever a scan has found some.
func (s *service) run(ctx context.Context) error {
	if left, err := filepath.Glob(filepath.Join(s.cache, "make-*")); err == nil {
		for _, p := range left { // left over from a crash
			os.RemoveAll(p)
		}
	}
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { s.scanTouched(ctx) })
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-ch:
				if e.Type == "library.scanned" {
					s.poke()
				}
			}
		}
	})
	defer s.ai.stop()
	asked := false
	for {
		if b := settings.GetBackground(ctx, s.db); !b.ScanPaused && (asked || b.Auto) {
			if err := s.work(ctx); err != nil && ctx.Err() == nil {
				s.log.Error("could not read new photos", "error", err)
			}
			debug.FreeOSMemory() // pictures take a lot of room while they are read
		}
		asked = false
		select {
		case <-ctx.Done():
			return nil
		case <-s.wake:
			asked = true
		case <-time.After(time.Hour): // a computer that was offline may be back
		}
	}
}

func (s *service) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// scanTouched scans a library once files have stopped arriving in it.
func (s *service) scanTouched(ctx context.Context) {
	var waiting []int64
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-s.touched:
			if !slices.Contains(waiting, id) {
				waiting = append(waiting, id)
			}
			timer.Reset(2 * time.Second)
		case <-timer.C:
			for _, id := range waiting {
				if err := s.lib.QueueScan(ctx, id, false); err != nil && ctx.Err() == nil {
					s.log.Error("could not scan new photos", "error", err)
				}
			}
			waiting = nil
			timer.Reset(time.Hour)
		}
	}
}

func (s *service) touch(ctx context.Context, lib int64) {
	select {
	case s.touched <- lib:
	case <-ctx.Done():
	}
}

func offline(err error) bool { return errors.Is(err, nodes.ErrOffline) }
