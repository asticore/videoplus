package module

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/asticore/videoplus/internal/httpx"
)

// Status is a module as the web app sees it.
type Status struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

// Manager switches modules on and off while the server runs.
type Manager struct {
	db  *sql.DB
	log *slog.Logger

	mu      sync.Mutex
	ctx     context.Context
	modules []Module
	parts   map[string]Parts
	enabled map[string]bool
	stop    map[string]func()
}

func NewManager(ctx context.Context, conn *sql.DB, log *slog.Logger, modules []Module) (*Manager, error) {
	m := &Manager{db: conn, log: log, modules: modules, parts: map[string]Parts{}, enabled: map[string]bool{}, stop: map[string]func(){}}
	for _, mod := range modules {
		on := mod.Default
		err := conn.QueryRowContext(ctx, `SELECT enabled FROM modules WHERE id = ?`, mod.ID).Scan(&on)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		m.enabled[mod.ID] = on
	}
	return m, nil
}

// Init sets every module up and hands its parts to the core.
func (m *Manager) Init(d Deps) ([]httpx.Route, error) {
	var routes []httpx.Route
	for _, mod := range m.modules {
		if mod.Init == nil {
			continue
		}
		p, err := mod.Init(d)
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", mod.ID, err)
		}
		m.parts[mod.ID] = p
		for _, k := range p.Kinds {
			k.Module = mod.ID
			d.Library.Register(k)
		}
		for name, h := range p.Jobs {
			d.Jobs.Handle(name, h)
		}
		for _, r := range p.Routes {
			r.Module = mod.ID
			routes = append(routes, r)
		}
	}
	return routes, nil
}

// Start runs the background work of every enabled module.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ctx = ctx
	for _, mod := range m.modules {
		if m.enabled[mod.ID] {
			m.start(mod.ID)
		}
	}
}

// Stop ends all background work and waits for it.
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, stop := range m.stop {
		stop()
		delete(m.stop, id)
	}
	m.ctx = nil
}

func (m *Manager) start(id string) {
	run := m.parts[id].Run
	if run == nil || m.ctx == nil || m.stop[id] != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(ctx); err != nil && ctx.Err() == nil {
			m.log.Error("module stopped", "module", id, "error", err)
		}
	}()
	m.stop[id] = func() { cancel(); <-done }
}

// Enabled reports whether a module is on. The core, with id "", always is.
func (m *Manager) Enabled(id string) bool {
	if id == "" {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabled[id]
}

// Set switches a module on or off.
func (m *Manager) Set(ctx context.Context, id string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.enabled[id]; !ok {
		return httpx.NotFound("There is no module called %s.", id)
	}
	if _, err := m.db.ExecContext(ctx, `INSERT INTO modules (id, enabled) VALUES (?, ?) ON CONFLICT DO UPDATE SET enabled = excluded.enabled`, id, on); err != nil {
		return err
	}
	m.enabled[id] = on
	if on {
		m.start(id)
	} else if stop := m.stop[id]; stop != nil {
		stop()
		delete(m.stop, id)
	}
	return nil
}

// List returns every module in the build.
func (m *Manager) List() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Status{}
	for _, mod := range m.modules {
		out = append(out, Status{mod.ID, mod.Name, mod.Description, m.enabled[mod.ID]})
	}
	return out
}
