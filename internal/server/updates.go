package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/asticore/videoplus/internal/backup"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
	"github.com/asticore/videoplus/internal/update"
)

// ErrUpdate ends Run when another version of the program has to take over.
var ErrUpdate = errors.New("another version is ready to start")

const updateKey = "server.update"

type updateSettings struct {
	Token       string `json:"token"` // never sent to the web app
	Prereleases *bool  `json:"prereleases"`
}

func (c updateSettings) prereleases() bool {
	if c.Prereleases != nil {
		return *c.Prereleases
	}
	return strings.Contains(Version, "-") // someone on a test version wants the next one
}

type updates struct {
	work    context.Context
	stop    context.CancelFunc
	running sync.WaitGroup
	source  string

	mu       sync.Mutex
	busy     bool
	step     string // what an install is doing now
	failure  string // why the last install stopped
	checked  bool
	latest   *update.Release
	checkErr string
}

// Updates is the updates page.
type Updates struct {
	Version     string `json:"version"`
	Supported   bool   `json:"supported"` // false for a development build
	HasToken    bool   `json:"hasToken"`
	Prereleases bool   `json:"prereleases"`

	Checked    bool   `json:"checked"`
	CheckError string `json:"checkError"`
	Latest     string `json:"latest"` // the newest release, "" when unknown
	Notes      string `json:"notes"`
	Available  bool   `json:"available"` // Latest can be installed here

	Installing  bool   `json:"installing"`
	Step        string `json:"step"`
	Failure     string `json:"failure"`
	Problem     string `json:"problem"` // why an update was undone
	CanRollBack bool   `json:"canRollBack"`
	RollBackTo  string `json:"rollBackTo"` // "" for the installed version
	LosesData   bool   `json:"losesData"`  // rolling back restores the backup
}

// UpdateInput changes how updates are found.
type UpdateInput struct {
	Token       *string `json:"token"` // null keeps it, "" removes it
	Prereleases bool    `json:"prereleases"`
}

func (s *Server) updateRoutes() []httpx.Route {
	admin := func(method, path, summary string, req any, do func(http.ResponseWriter, *http.Request) error) httpx.Route {
		return httpx.Route{Method: method, Path: path, Access: httpx.Admin, Summary: summary, Req: req, Resp: Updates{}, Handle: do}
	}
	return []httpx.Route{
		admin("GET", "/api/updates", "The running version and any newer one", nil, s.handleUpdates),
		admin("POST", "/api/updates/check", "Look for a newer version now", nil, s.handleUpdateCheck),
		admin("PUT", "/api/updates/settings", "Change how updates are found", UpdateInput{}, s.handleUpdateSettings),
		admin("POST", "/api/updates/install", "Back up, install the newest version and start again", nil, s.handleInstall),
		admin("POST", "/api/updates/rollback", "Go back to the version before the last update and start again", nil, s.handleRollBack),
	}
}

func (s *Server) client(ctx context.Context) (update.Client, updateSettings, error) {
	c, err := settings.Get(ctx, s.db, updateKey, updateSettings{})
	return update.Client{Base: s.updates.source, Token: c.Token}, c, err
}

func (s *Server) schema(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM schema_migrations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Server) handleUpdates(w http.ResponseWriter, r *http.Request) error {
	_, c, err := s.client(r.Context())
	if err != nil {
		return err
	}
	schema, err := s.schema(r.Context())
	if err != nil {
		return err
	}
	state := update.Load(s.cfg.DataDir)
	out := Updates{Version: Version, Supported: update.Released(Version), HasToken: c.Token != "", Prereleases: c.prereleases(),
		Problem: state.Problem, CanRollBack: state.CanRollBack(Version), RollBackTo: state.Previous}
	out.LosesData = out.CanRollBack && !slices.Equal(schema, state.Schema)
	u := &s.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	out.Checked, out.CheckError, out.Installing, out.Step, out.Failure = u.checked, u.checkErr, u.busy, u.step, u.failure
	if l := u.latest; l != nil {
		out.Latest, out.Notes = l.Version, l.Notes
		out.Available = out.Supported && update.Newer(l.Version, Version) && l.Has()
	}
	w.Header().Set("Cache-Control", "no-store")
	return httpx.JSON(w, out)
}

// check looks for the newest release and remembers the answer.
func (s *Server) check(ctx context.Context) (*update.Release, error) {
	client, c, err := s.client(ctx)
	if err != nil {
		return nil, err
	}
	latest, err := client.Latest(ctx, c.prereleases())
	u := &s.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	u.checked, u.latest, u.checkErr = true, latest, ""
	if err != nil {
		u.checkErr = sentence(err)
	}
	return latest, err
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) error {
	_, _ = s.check(r.Context()) // the page shows what went wrong
	return s.handleUpdates(w, r)
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) error {
	var in UpdateInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	_, c, err := s.client(r.Context())
	if err != nil {
		return err
	}
	if in.Token != nil {
		c.Token = strings.TrimSpace(*in.Token)
		if strings.ContainsAny(c.Token, " \r\n\t") || len(c.Token) > 500 {
			return httpx.BadRequest("That does not look like an access token.")
		}
	}
	c.Prereleases = &in.Prereleases
	if err := settings.Set(r.Context(), s.db, updateKey, c); err != nil {
		return err
	}
	return s.handleUpdateCheck(w, r)
}

// claim lets one install or rollback run at a time.
func (s *Server) claim(step string) bool {
	u := &s.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.busy {
		return false
	}
	u.busy, u.step, u.failure = true, step, ""
	return true
}

func (s *Server) progress(step string) {
	s.updates.mu.Lock()
	defer s.updates.mu.Unlock()
	s.updates.step = step
}

func (s *Server) release(failure string) {
	u := &s.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	u.busy, u.step, u.failure = false, "", failure
}

func (s *Server) handleInstall(w http.ResponseWriter, r *http.Request) error {
	if !update.Released(Version) {
		return httpx.Conflict("This is a development build, which does not update itself.")
	}
	if !s.claim("Looking for the newest version") {
		return httpx.Conflict("An update is already running.")
	}
	s.updates.running.Add(1)
	go func() {
		defer s.updates.running.Done()
		if err := s.install(s.updates.work); err != nil {
			s.log.Error("the update failed", "error", err)
			s.release(sentence(err))
			return
		}
		s.end(ErrUpdate)
	}()
	return s.handleUpdates(w, r)
}

func (s *Server) install(ctx context.Context) error {
	latest, err := s.check(ctx)
	if err != nil {
		return err
	}
	if latest == nil || !update.Newer(latest.Version, Version) {
		return errors.New("there is no newer version")
	}
	client, _, err := s.client(ctx)
	if err != nil {
		return err
	}
	s.progress("Downloading version " + latest.Version)
	if err := client.Download(ctx, latest, s.cfg.DataDir); err != nil {
		return err
	}
	s.progress("Backing up")
	_, to, err := s.backupSettings(ctx)
	if err != nil {
		return err
	}
	name, err := backup.Create(ctx, s.db, s.cfg.DataDir, to, Version, false, func(float64, string) {})
	if err != nil {
		return err
	}
	schema, err := s.schema(ctx)
	if err != nil {
		return err
	}
	s.progress("Starting version " + latest.Version)
	return update.Ready(s.cfg.DataDir, latest.Version, Version, filepath.Join(to, name), schema)
}

func (s *Server) handleRollBack(w http.ResponseWriter, r *http.Request) error {
	state := update.Load(s.cfg.DataDir)
	if !state.CanRollBack(Version) {
		return httpx.Conflict("There is no earlier version to go back to.")
	}
	schema, err := s.schema(r.Context())
	if err != nil {
		return err
	}
	if !s.claim("Going back") {
		return httpx.Conflict("An update is already running.")
	}
	// The older program cannot read a database that the newer one changed.
	if !slices.Equal(schema, state.Schema) {
		err = backup.Stage(r.Context(), state.Backup, s.cfg.DataDir, func(file string) error { return db.Verify(file, s.sources...) })
		if err != nil {
			s.release("")
			return httpx.Conflict("The backup from before the update cannot be used: %v.", err)
		}
	}
	if err := update.RollBack(s.cfg.DataDir, Version); err != nil {
		s.release("")
		return err
	}
	if err := s.handleUpdates(w, r); err != nil {
		return err
	}
	s.end(ErrUpdate)
	return nil
}
