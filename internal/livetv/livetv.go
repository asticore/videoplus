// Package livetv plays, records and shares live channels from IPTV lists,
// Xtream accounts and HDHomeRun tuners.
package livetv

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module does nothing until an admin adds a source.
var Module = module.Module{
	ID: "livetv", Name: "Live TV", Description: "Watch, record and share live channels from IPTV lists and aerial tuners.", Default: true,
	Migrations: sub(),
	Init: func(d module.Deps) (module.Parts, error) {
		s, err := newService(d)
		if err != nil {
			return module.Parts{}, err
		}
		d.Library.OnMove(func(ctx context.Context, tx *sql.Tx, root, from, to string) error {
			_, err := tx.ExecContext(ctx, `UPDATE livetv_recordings SET rel = ? WHERE root = ? AND rel = ?`, to, root, from)
			return err
		})
		return s.parts(), nil
	},
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

const (
	refreshEvery = 12 * time.Hour
	retryEvery   = time.Hour
	settingsKey  = "livetv"
)

type service struct {
	db    *sql.DB
	log   *slog.Logger
	hub   *events.Hub
	jobs  *jobs.Queue
	lib   *library.Service
	nodes *nodes.Registry
	media *media.Tools
	web   *http.Client // lists and guides
	pics  *http.Client // logos, never from a private address

	catalog string      // where the built-in channels are listed
	loaded  atomic.Bool // the built-in channels were asked for

	data     string // uploaded lists
	cache    string // guides, logos and running streams
	maxHeavy int

	// Shortened by tests.
	linger, giveUp time.Duration

	mu       sync.Mutex
	closing  bool
	feeds    map[string]*feed
	sessions map[string]*session
	relays   map[int64]int                // running streams by link
	probes   map[int64]context.CancelFunc // channel checks by source
	checking map[int64]*Checking
	running  map[int64]context.CancelFunc // recordings
	wg       sync.WaitGroup               // recordings and channel checks
	ctx      context.Context              // ends when the module is switched off

	wake    chan struct{} // looks at the recording schedule now
	checks  chan int64    // sources to check
	matchMu sync.Mutex
	logos   chan struct{} // limits how many are fetched at once
}

// Settings apply to the whole of live TV.
type Settings struct {
	RewindMinutes int    `json:"rewindMinutes"` // how far back live TV can go
	Folder        string `json:"folder"`        // for recordings, "" until chosen
	PadBefore     int    `json:"padBefore"`     // minutes
	PadAfter      int    `json:"padAfter"`
	MarkAds       bool   `json:"markAds"` // look for adverts in recordings
	NightlyCheck  bool   `json:"nightlyCheck"`
	// AutoUpdate downloads lists and guides twice a day.
	AutoUpdate bool  `json:"autoUpdate"`
	LibraryID  int64 `json:"libraryId"`
}

func (s *service) settings(ctx context.Context) (Settings, error) {
	return settings.Get(ctx, s.db, settingsKey, Settings{RewindMinutes: 30, PadBefore: 1, PadAfter: 3})
}

func newService(d module.Deps) (*service, error) {
	s := &service{
		catalog: catalogAPI, db: d.DB, log: d.Log, hub: d.Hub, jobs: d.Jobs, lib: d.Library, nodes: d.Nodes, media: d.Media,
		web: webClient(), pics: publicClient(),
		data: filepath.Join(d.Config.DataDir, "livetv"), cache: filepath.Join(d.Config.CacheDir(), "livetv"),
		maxHeavy: max(2, runtime.NumCPU()/2), linger: 20 * time.Second, giveUp: 40 * time.Second,
		feeds: map[string]*feed{}, sessions: map[string]*session{}, relays: map[int64]int{}, probes: map[int64]context.CancelFunc{},
		checking: map[int64]*Checking{}, running: map[int64]context.CancelFunc{},
		wake: make(chan struct{}, 1), checks: make(chan int64, 64), logos: make(chan struct{}, 4),
	}
	// Streams left over from a crash.
	return s, os.RemoveAll(s.streamDir())
}

func (s *service) streamDir() string { return filepath.Join(s.cache, "streams") }

func (s *service) parts() module.Parts {
	return module.Parts{
		Kinds: []library.Kind{{ID: kindID, Name: "TV recordings", Extensions: []string{".mkv", ".ts"}, Probe: true, Identify: identify}},
		// One attempt, because a waiting second one would hold up "Refresh". What
		// failed is due again after an hour.
		Jobs: map[string]jobs.Handler{
			"livetv.refresh": {MaxAttempts: 1, Run: s.refreshJob},
			"livetv.guide":   {MaxAttempts: 1, Run: s.guideJob},
		},
		Routes: s.routes(),
		Run:    s.run,
	}
}

func (s *service) run(ctx context.Context) error {
	s.mu.Lock()
	s.ctx, s.closing = ctx, false
	s.mu.Unlock()
	var wg sync.WaitGroup
	wg.Go(func() { every(ctx, 5*time.Minute, nil, s.queueDue) })
	wg.Go(func() { every(ctx, 5*time.Second, nil, s.tidy) })
	wg.Go(func() { s.runChecks(ctx) })
	wg.Go(func() { s.schedule(ctx) })
	wg.Wait()
	s.wg.Wait()
	s.stopAll()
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

func (s *service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// changed tells open pages to load again.
func (s *service) changed(what string) {
	s.hub.Publish(events.Event{Type: "livetv." + what, Audience: events.Everyone})
}

func adult(u auth.User) bool { return u.Admin() || u.Role == auth.RoleMember }

// visible limits a query on livetv_channels c and livetv_groups g to what the
// person may watch.
func visible(u auth.User) string {
	q := `c.hidden = 0 AND g.hidden = 0 AND EXISTS (SELECT 1 FROM livetv_streams v WHERE v.channel_id = c.id AND v.missing_at = 0)`
	if !adult(u) {
		q += ` AND g.kids = 1`
	}
	return q
}

var addressRe = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s'"]+`)

// redact hides addresses in an error, because they often contain a login.
func redact(msg string) string { return addressRe.ReplaceAllString(msg, "(address)") }
