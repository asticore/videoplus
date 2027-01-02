// Package server puts the core and the modules together.
package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/backup"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/mail"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/playback"
	"github.com/asticore/videoplus/internal/settings"
	"github.com/asticore/videoplus/internal/update"
	"github.com/asticore/videoplus/internal/web"
)

// Version is set when a release is built.
var Version = "dev"

const scanEvery = 6 * time.Hour

// Server is one running Video Plus.
type Server struct {
	cfg     config.Config
	log     *slog.Logger
	db      *sql.DB
	hub     *events.Hub
	jobs    *jobs.Queue
	auth    *auth.Service
	library *library.Service
	media   *media.Tools
	play    *playback.Service
	modules *module.Manager
	routes  []httpx.Route
	handler http.Handler
	sources []db.Source
	joined  chan struct{} // closed when this computer joined another server
	again   chan error    // gets ErrRestart or ErrUpdate when a restart is needed
	updates updates
	tried   time.Time // the last automatic backup that was started
}

// Status is what the web app needs before anyone signs in.
type Status struct {
	Version    string `json:"version"`
	NeedsSetup bool   `json:"needsSetup"`
	SignedIn   bool   `json:"signedIn"`
	// Joined means that this computer belongs to another main server.
	Joined bool `json:"joined"`
}

// Health lists problems an admin can fix.
type Health struct {
	Version  string    `json:"version"`
	FFmpeg   string    `json:"ffmpeg"`   // "" when missing
	Converts string    `json:"converts"` // the hardware that converts video
	DataDir  string    `json:"dataDir"`
	Problems []Problem `json:"problems"`
}

// Problem is something to fix. Explain says what it means and what to do, in plain words.
type Problem struct {
	Title   string `json:"title"`
	Explain string `json:"explain"`
	// Button, when set, labels a button that fixes the problem by calling Method and Route.
	Button string `json:"button,omitempty"`
	Method string `json:"method,omitempty"`
	Route  string `json:"route,omitempty"`
	// Link is a page of the web app where it is fixed.
	Link string `json:"link,omitempty"`
	// Detail is the error as the server recorded it.
	Detail string `json:"detail,omitempty"`
}

type ModuleInput struct {
	Enabled bool `json:"enabled"`
}

type ServerSettings struct {
	PublicURL string `json:"publicUrl"`
}

// New opens the database and prepares every module.
func New(ctx context.Context, cfg config.Config, log *slog.Logger, modules []module.Module) (*Server, error) {
	var sources []db.Source
	for _, m := range modules {
		if m.Migrations != nil {
			sources = append(sources, db.Source{Name: m.ID, FS: m.Migrations})
		}
	}
	if err := os.MkdirAll(cfg.CacheDir(), 0o750); err != nil {
		return nil, fmt.Errorf("create cache folder: %w", err)
	}
	undo, err := backup.Apply(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("restore a backup: %w", err)
	}
	conn, err := db.Open(cfg.DBPath(), sources...)
	if err != nil && undo != nil {
		log.Error("the backup could not be used, so the old data is back", "error", err)
		if err := undo(); err != nil {
			return nil, err
		}
		conn, err = db.Open(cfg.DBPath(), sources...)
	}
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, log: log, db: conn, hub: events.NewHub(), media: media.New(cfg.FFmpeg, cfg.FFprobe), auth: auth.New(conn), sources: sources, joined: make(chan struct{}), again: make(chan error, 1)}
	s.updates.work, s.updates.stop = context.WithCancel(context.Background())
	s.updates.source = update.Source
	// For releases that are published somewhere else, such as a mirror.
	if v := os.Getenv("VIDEOPLUS_UPDATE_SOURCE"); v != "" {
		s.updates.source = strings.TrimSuffix(v, "/")
	}
	s.jobs = jobs.New(conn, log, s.hub)
	registry := nodes.NewRegistry(s.media)
	s.library = library.New(conn, log, s.hub, s.jobs, registry)
	s.library.Pictures = filepath.Join(cfg.DataDir, "pictures")
	s.jobs.Handle("core.webhook", jobs.Handler{MaxAttempts: 5, Run: s.deliverWebhook})
	s.jobs.Handle("core.backup", jobs.Handler{Run: s.runBackup})
	fail := func(err error) (*Server, error) { conn.Close(); return nil, err }
	if s.modules, err = module.NewManager(ctx, conn, log, modules); err != nil {
		return fail(err)
	}
	s.library.Enabled = s.modules.Enabled
	if s.play, err = playback.New(log, cfg.CacheDir(), s.library, registry, s.media); err != nil {
		return fail(err)
	}
	s.play.Download = s.auth.Download
	s.auth.Mail = mail.New(conn, log)
	extra, err := s.modules.Init(module.Deps{DB: conn, Log: log, Config: cfg, Hub: s.hub, Jobs: s.jobs, Library: s.library, Nodes: registry,
		Media: s.media, Auth: s.auth, Handler: s.Handler})
	if err != nil {
		return fail(err)
	}
	s.routes = append(s.routes, s.coreRoutes()...)
	s.routes = append(s.routes, s.auth.Routes()...)
	s.routes = append(s.routes,
		httpx.Route{Method: "GET", Path: "/api/mail", Access: httpx.Admin, Summary: "The mail server", Resp: mail.View{}, Handle: s.auth.Mail.HandleGet},
		httpx.Route{Method: "PUT", Path: "/api/mail", Access: httpx.Admin, Summary: "Change the mail server", Req: mail.Input{}, Resp: mail.View{}, Handle: s.auth.Mail.HandleSet})
	s.routes = append(s.routes, s.library.Routes()...)
	s.routes = append(s.routes, s.play.Routes()...)
	s.routes = append(s.routes, s.play.UseSettings(conn)...)
	s.routes = append(s.routes, extra...)
	s.handler = s.build()
	return s, nil
}

// Close closes the database. Call it after Run returns.
func (s *Server) Close() error { return s.db.Close() }

// Handler serves the API and the web app.
func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) build() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range s.routes {
		mux.Handle(rt.Method+" "+rt.Path, httpx.Adapt(s.log, s.guard(rt)))
	}
	mux.Handle("/api/", httpx.Adapt(s.log, func(http.ResponseWriter, *http.Request) error {
		return httpx.NotFound("There is no such API endpoint.")
	}))
	mux.Handle("/", web.Handler())
	// Stops other websites from acting as a signed-in visitor.
	safe := http.NewCrossOriginProtection().Handler(mux)
	return s.watchUse(httpx.Compress(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
		safe.ServeHTTP(w, r)
	})))
}

func (s *Server) guard(rt httpx.Route) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		if !s.modules.Enabled(rt.Module) {
			return httpx.NotFound("That feature is switched off.")
		}
		u, ok, err := s.auth.Authenticate(r)
		if err != nil {
			return err
		}
		if ok {
			r = r.WithContext(auth.WithUser(r.Context(), u))
		} else if rt.Access != httpx.Public {
			return httpx.Unauthorized("Sign in first.")
		}
		if rt.Access == httpx.Admin && !u.Admin() {
			return httpx.Forbidden("Only an admin can do that.")
		}
		if u.Blocked(rt.Module) {
			return httpx.NotFound("That feature is switched off for your account.")
		}
		return rt.Handle(w, r)
	}
}

// Run serves until ctx ends.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("could not listen on %s: %w", s.cfg.Addr, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Requests see ctx end, so live update streams close at shutdown.
	srv := &http.Server{Handler: s.handler, ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 2 * time.Minute, BaseContext: func(net.Listener) context.Context { return ctx }}

	s.holdScans(settings.GetBackground(ctx, s.db).ScanPaused)
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := s.jobs.Run(ctx, 2); err != nil && ctx.Err() == nil {
			s.log.Error("background jobs stopped", "error", err)
		}
	})
	wg.Go(func() { s.play.Run(ctx) })
	wg.Go(func() { s.schedule(ctx) })
	wg.Go(func() { s.autoUpdate(ctx) })
	wg.Go(func() { s.library.Watch(ctx) })
	wg.Go(func() { s.library.RunSidecars(ctx) })
	wg.Go(func() { s.watchWebhooks(ctx) })
	s.modules.Start(ctx)

	if first, err := s.auth.NeedsSetup(ctx); err == nil && first {
		s.log.Info("open the web page to finish setup", "setup code for other networks", s.auth.SetupCode())
	}
	s.log.Info("Video Plus is running", "version", Version, "address", ln.Addr().String(), "data", s.cfg.DataDir)

	// A new version that got this far works.
	if err := update.Started(s.cfg.DataDir, Version); err != nil {
		s.log.Error("could not record the update", "error", err)
	}

	var restart error
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err = <-served:
	case <-s.joined:
		err = shutdown(srv)
	case restart = <-s.again:
		err = shutdown(srv)
	case <-ctx.Done():
		err = shutdown(srv)
	}
	cancel()
	s.updates.stop()
	s.updates.running.Wait()
	s.modules.Stop()
	wg.Wait()
	select {
	case <-s.joined:
		return ErrJoined
	default:
	}
	if restart != nil {
		return restart
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func shutdown(srv *http.Server) error {
	stop, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	if srv.Shutdown(stop) != nil {
		return srv.Close()
	}
	return nil
}

func (s *Server) schedule(ctx context.Context) {
	for {
		if settings.GetBackground(ctx, s.db).MayRun() {
			if err := s.library.QueueDue(ctx, scanEvery.Milliseconds()); err != nil && ctx.Err() == nil {
				s.log.Error("could not schedule scans", "error", err)
			}
		}
		if err := s.backupDue(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("could not schedule a backup", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Minute):
		}
	}
}

func (s *Server) coreRoutes() []httpx.Route {
	return append([]httpx.Route{
		{Method: "GET", Path: "/api/status", Summary: "Version, and whether setup or sign-in is needed", Resp: Status{}, Handle: s.handleStatus},
		{Method: "POST", Path: "/api/setup/join", Summary: "Instead of creating an account, add this computer to another server", Req: JoinInput{}, Resp: Joined{}, Handle: s.handleJoin},
		{Method: "GET", Path: "/api/openapi.json", Access: httpx.User, Summary: "This API described in OpenAPI format", Handle: func(w http.ResponseWriter, _ *http.Request) error {
			return httpx.JSON(w, httpx.OpenAPI(Version, s.routes))
		}},
		{Method: "GET", Path: "/api/events", Access: httpx.User, Summary: "Live updates as server-sent events", Handle: s.handleEvents},
		{Method: "GET", Path: "/api/health", Access: httpx.Admin, Summary: "Problems that need fixing", Resp: Health{}, Handle: s.handleHealth},
		s.monitorRoute(),
		{Method: "GET", Path: "/api/jobs", Access: httpx.Admin, Summary: "Recent background jobs", Resp: []jobs.Job{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			list, err := s.jobs.Recent(r.Context(), 50)
			if err != nil {
				return err
			}
			return httpx.JSON(w, list)
		}},
		{Method: "GET", Path: "/api/modules", Access: httpx.User, Summary: "Feature areas and whether they are on", Resp: []module.Status{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			list, u := s.modules.List(), auth.From(r.Context())
			for i := range list {
				list[i].Enabled = list[i].Enabled && !u.Blocked(list[i].ID)
			}
			return httpx.JSON(w, list)
		}},
		{Method: "PUT", Path: "/api/modules/{id}", Access: httpx.Admin, Summary: "Switch a feature area on or off", Req: ModuleInput{}, Resp: []module.Status{}, Handle: s.handleModule},
		{Method: "GET", Path: "/api/settings", Access: httpx.Admin, Summary: "Server settings", Resp: ServerSettings{}, Handle: s.handleSettings},
		{Method: "GET", Path: "/api/background", Access: httpx.Admin, Summary: "Whether the server works on its own, and whether scanning is paused", Resp: settings.Background{}, Handle: s.handleBackground},
		{Method: "PUT", Path: "/api/background", Access: httpx.Admin, Summary: "Turn background work on or off, or pause scanning", Req: settings.Background{}, Resp: settings.Background{}, Handle: s.handleSaveBackground},
		{Method: "PUT", Path: "/api/settings", Access: httpx.Admin, Summary: "Change server settings", Req: ServerSettings{}, Resp: ServerSettings{}, Handle: s.handleSaveSettings},
	}, slices.Concat(s.webhookRoutes(), s.backupRoutes(), s.updateRoutes())...)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) error {
	first, err := s.auth.NeedsSetup(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, Status{Version: Version, NeedsSetup: first, SignedIn: auth.From(r.Context()).ID != 0})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) error {
	h := Health{Version: Version, FFmpeg: s.media.Version(r.Context()), Converts: s.media.Encoder(r.Context()).Label, DataDir: s.cfg.DataDir, Problems: []Problem{}}
	if h.FFmpeg == "" {
		explain := "Video Plus uses FFmpeg to change video into a form your browser can play. Without it, only files your browser already plays will work. Install FFmpeg with your system's package manager, or put ffmpeg and ffprobe next to the Video Plus program. No restart is needed."
		if os.Getenv("SYNOPKG_PKGNAME") != "" {
			explain = "FFmpeg comes inside the Video Plus package, but it is missing. Install the latest Video Plus package over this one, from Package Center, Manual Install. Your settings are kept. Then scan your libraries again."
		}
		h.Problems = append(h.Problems, Problem{Title: "FFmpeg is not installed", Explain: explain})
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, last_error FROM libraries WHERE last_error <> '' AND owner_id IS NULL ORDER BY name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name, problem string
		if err := rows.Scan(&id, &name, &problem); err != nil {
			return err
		}
		h.Problems = append(h.Problems, Problem{Title: "The last scan of " + name + " had problems", Explain: "Video Plus could not read everything in this library, so some titles may be missing or out of date. The message below says what went wrong. Fix that first, for example by reconnecting the drive or the folder's permissions, then scan again.", Button: "Scan again", Method: "POST", Route: fmt.Sprintf("/api/libraries/%d/scan", id), Detail: problem})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var problem string
	err = s.db.QueryRowContext(r.Context(), `SELECT error FROM jobs WHERE kind = 'core.backup' AND status IN ('done', 'failed') ORDER BY id DESC LIMIT 1`).Scan(&problem)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if problem != "" {
		h.Problems = append(h.Problems, Problem{Title: "The last backup failed", Explain: "A backup is a copy of your server data. Until a new one works, a lost or broken disk could lose recent changes. The message below says what went wrong. Make sure the backup folder exists and has free space, then back up again.", Button: "Back up now", Method: "POST", Route: "/api/backups", Detail: problem})
	}
	return httpx.JSON(w, h)
}

func (s *Server) handleModule(w http.ResponseWriter, r *http.Request) error {
	var in ModuleInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if err := s.modules.Set(r.Context(), r.PathValue("id"), in.Enabled); err != nil {
		return err
	}
	s.hub.Publish(events.Event{Type: "modules.changed", Audience: events.Everyone})
	return httpx.JSON(w, s.modules.List())
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) error {
	u, err := settings.Get(r.Context(), s.db, settings.PublicURL, "")
	if err != nil {
		return err
	}
	return httpx.JSON(w, ServerSettings{PublicURL: u})
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) error {
	var in ServerSettings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	in.PublicURL = strings.TrimSuffix(strings.TrimSpace(in.PublicURL), "/")
	if in.PublicURL != "" {
		u, err := url.Parse(in.PublicURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
			return httpx.BadRequest("Enter an address such as https://media.example.com.")
		}
	}
	if err := settings.Set(r.Context(), s.db, settings.PublicURL, in.PublicURL); err != nil {
		return err
	}
	return httpx.JSON(w, in)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) error {
	admin := auth.From(r.Context()).Admin()
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	flush := http.NewResponseController(w)
	fmt.Fprint(w, ": connected\n\n")
	if err := flush.Flush(); err != nil {
		return err
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-ping.C:
			// The account may have been removed or changed since the stream opened.
			u, ok, err := s.auth.Authenticate(r)
			if err != nil || !ok {
				return nil
			}
			admin = u.Admin()
			fmt.Fprint(w, ": ping\n\n")
		case e := <-ch:
			if e.Audience == events.Private || e.Audience == events.Admins && !admin {
				continue
			}
			raw, err := json.Marshal(e)
			if err != nil {
				s.log.Error("could not send a live update", "type", e.Type, "error", err)
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if flush.Flush() != nil {
			return nil
		}
	}
}
