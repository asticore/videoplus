// Package module defines the boundary between the core and a feature area.
//
// A feature area lives in its own package, internal/<id>, and exports one
// Module value. A one-line file in internal/all switches it into the build.
// Nothing in the core changes when a module is added.
package module

import (
	"context"
	"database/sql"
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

// Module describes a feature area.
type Module struct {
	ID          string // short, lower case, never changes
	Name        string
	Description string
	Default     bool // on after a fresh install

	// Migrations holds *.sql files at its root. Prefix table names with the ID.
	Migrations fs.FS

	// Init runs once at start, even when the module is off, so it must be cheap.
	Init func(Deps) (Parts, error)
}

// Deps is everything the core offers a module.
type Deps struct {
	DB      *sql.DB
	Log     *slog.Logger
	Config  config.Config
	Hub     *events.Hub
	Jobs    *jobs.Queue
	Library *library.Service
	Nodes   *nodes.Registry
	Media   *media.Tools
	Auth    *auth.Service
	// Handler serves the whole app, for a module that opens another way in, such
	// as HTTPS on the owner's domain. Call it only after start.
	Handler func() http.Handler
}

// Parts is what a module adds to the server. Every field is optional.
type Parts struct {
	Kinds []library.Kind
	// Jobs are named "<module id>.<something>".
	Jobs map[string]jobs.Handler
	// Routes start with /api/<module id>/. They are a 404 while the module is off.
	Routes []httpx.Route
	// Run does background work while the module is on. It must return soon after
	// ctx ends. It is called again if the module is switched back on.
	Run func(ctx context.Context) error
}

var registered []Module

// Register adds a module to the build. Call it from an init function in
// internal/all.
func Register(m Module) { registered = append(registered, m) }

// All returns the registered modules.
func All() []Module { return registered }
