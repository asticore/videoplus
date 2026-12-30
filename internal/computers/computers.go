// Package computers connects other computers to the main host, and the main host
// to the owner's domain.
package computers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

//go:embed migrations/*.sql
var migrations embed.FS

var Module = module.Module{
	ID: "computers", Name: "Computers and domain", Default: true,
	Description: "Add files from other computers, convert on a separate machine and use your own domain.",
	Migrations:  sub(migrations),
	Init: func(d module.Deps) (module.Parts, error) {
		s := &service{db: d.DB, log: d.Log, cfg: d.Config, hub: d.Hub, library: d.Library, nodes: d.Nodes, handler: d.Handler,
			host: nodes.NewHost(d.Nodes, d.Media, filepath.Join(d.Config.CacheDir(), "convert")), online: map[int64]*link{}, wake: make(chan struct{}, 1), recordWake: make(chan struct{}, 1)}
		s.address.id = nodes.NewCode()
		return module.Parts{Routes: s.routes(), Run: s.run}, nil
	},
}

func sub(f embed.FS) fs.FS {
	out, err := fs.Sub(f, "migrations")
	if err != nil {
		panic(err)
	}
	return out
}

type service struct {
	db      *sql.DB
	log     *slog.Logger
	cfg     config.Config
	hub     *events.Hub
	library *library.Service
	nodes   *nodes.Registry
	host    *nodes.Host
	handler func() http.Handler

	idMu     sync.Mutex
	identity *nodes.Identity

	mu     sync.Mutex
	ctx    context.Context // while the module is on
	online map[int64]*link // by node id

	wake       chan struct{} // the address settings changed
	recordWake chan struct{} // the domain record settings changed
	address    address
}

// link is one connected computer.
type link struct {
	in     *nodes.Incoming
	remote *nodes.Remote
}

func (s *service) changed() { s.hub.Publish(events.Event{Type: "computers.changed"}) }

// key returns the main host's key pair, made the first time it is needed.
func (s *service) key(ctx context.Context) (nodes.Identity, error) {
	s.idMu.Lock()
	defer s.idMu.Unlock()
	if s.identity != nil {
		return *s.identity, nil
	}
	const name = "computers.key"
	seed, err := settings.Get(ctx, s.db, name, "")
	if err != nil {
		return nodes.Identity{}, err
	}
	if seed == "" {
		seed = nodes.NewSeed()
		if err := settings.Set(ctx, s.db, name, seed); err != nil {
			return nodes.Identity{}, err
		}
	}
	id, err := nodes.ParseIdentity(seed)
	if err == nil {
		s.identity = &id
	}
	return id, err
}

func (s *service) run(ctx context.Context) error {
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()
	var wg sync.WaitGroup
	wg.Go(func() { s.serveAddress(ctx) })
	wg.Go(func() { s.stamp(ctx) })
	wg.Go(func() { s.keepRecord(ctx) })
	<-ctx.Done()
	s.mu.Lock()
	s.ctx = nil
	s.mu.Unlock()
	wg.Wait()
	return nil
}

// stamp keeps "last seen" fresh, for when the main host stops suddenly.
func (s *service) stamp(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Minute):
		}
		s.mu.Lock()
		ids := []int64{nodes.LocalID}
		for id := range s.online {
			ids = append(ids, id)
		}
		s.mu.Unlock()
		for _, id := range ids {
			s.seen(ctx, id)
		}
	}
}

func (s *service) seen(ctx context.Context, id int64) {
	if _, err := s.db.ExecContext(ctx, `UPDATE nodes SET last_seen_at = ? WHERE id = ?`, db.Now(), id); err != nil && ctx.Err() == nil {
		s.log.Error("could not save when a computer was last seen", "error", err)
	}
}

func hash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// handleConnect holds a joined computer's connection for as long as it lasts.
func (s *service) handleConnect(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	ctx := s.ctx
	s.mu.Unlock()
	if ctx == nil {
		http.Error(w, "starting", http.StatusServiceUnavailable)
		return nil
	}
	key, err := s.key(ctx)
	if err != nil {
		return err
	}
	in, err := nodes.Accept(w, r, key)
	if err != nil {
		s.log.Debug("a computer could not connect", "from", r.RemoteAddr, "reason", err)
		return nil // the connection is no longer HTTP, so there is nobody to tell
	}
	defer in.Close()
	id, paused, err := s.admit(ctx, in)
	if errors.Is(err, errUnknown) {
		in.Refuse(err.Error(), true)
		return nil
	}
	if err != nil {
		s.log.Error("could not let a computer in", "error", err)
		in.Refuse("The main server has a problem. Its log has the details.", false)
		return nil
	}
	if in.Welcome() != nil {
		return nil
	}
	if in.Files() {
		s.host.ServeFiles(ctx, id, in)
		return nil
	}
	remote, err := s.host.Connected(ctx, id, in)
	if err != nil {
		return nil
	}
	l := &link{in, remote}
	s.mu.Lock()
	if old := s.online[id]; old != nil {
		old.in.Close() // a new connection means that the old one is dead
	}
	s.online[id] = l
	if !paused {
		s.use(id, l)
	}
	s.mu.Unlock()
	// It may have been removed or paused while it was connecting.
	if _, now, err := s.admit(ctx, in); err != nil {
		in.Close()
	} else if now && !paused {
		paused = true
		s.nodes.Disconnect(id)
	}
	s.log.Info("a computer connected", "computer", in.Name, "id", id)
	s.changed()
	if in.Storage && !paused {
		s.rescan(ctx, id)
	}

	select {
	case <-in.Done():
	case <-ctx.Done():
		in.Close()
	}
	s.mu.Lock()
	if s.online[id] == l {
		delete(s.online, id)
		s.nodes.Disconnect(id)
	}
	s.mu.Unlock()
	s.log.Info("a computer disconnected", "computer", in.Name, "id", id)
	s.seen(context.WithoutCancel(ctx), id)
	s.changed()
	return nil
}

// use makes a computer's files and worker available. It needs s.mu.
func (s *service) use(id int64, l *link) {
	s.nodes.Disconnect(id)
	var n nodes.Node
	var w nodes.Worker
	if l.in.Storage {
		n = l.remote
	}
	if l.in.Worker {
		w = l.remote
	}
	s.nodes.Connect(id, n, w)
}

var errUnknown = errors.New("The main server does not know this computer. The join link was used already or is out of date, or the computer was removed. Ask for a new join link.")

// admit finds the computer by its key, or adds it when it has a valid code.
func (s *service) admit(ctx context.Context, in *nodes.Incoming) (id int64, paused bool, err error) {
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT n.id, coalesce(c.paused, 0) FROM nodes n LEFT JOIN computers_state c ON c.node_id = n.id WHERE n.token_hash = ?`, in.Fingerprint).Scan(&id, &paused)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if in.Files() {
			if err != nil {
				return errUnknown
			}
			return nil
		}
		now := db.Now()
		if err != nil {
			var owner int64
			err := tx.QueryRowContext(ctx, `DELETE FROM computers_links WHERE code_hash = ? AND expires_at > ? RETURNING created_by`, hash(in.Code), now).Scan(&owner)
			if errors.Is(err, sql.ErrNoRows) {
				return errUnknown
			}
			if err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `INSERT INTO nodes (name, owner_id, token_hash, created_at) VALUES (?, ?, ?, ?) RETURNING id`,
				short(in.Name, 64), owner, in.Fingerprint, now).Scan(&id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET storage = ?, worker = ?, platform = ?, version = ?, last_seen_at = ? WHERE id = ?`,
			in.Storage, in.Worker, short(in.Platform, 64), short(in.Version, 64), now, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO computers_state (node_id, changes) VALUES (?, ?) ON CONFLICT DO UPDATE SET changes = excluded.changes`, id, in.Changes)
		return err
	})
	return id, paused, err
}

func short(s string, n int) string {
	r := []rune(s)
	return string(r[:min(n, len(r))])
}

// rescan looks for changes in libraries that missed this computer's files, or
// have not been scanned for an hour. A connection that keeps dropping must not
// cause endless scans.
func (s *service) rescan(ctx context.Context, node int64) {
	ids, err := s.librariesOn(ctx, node, `(l.last_error <> '' OR coalesce(l.last_scanned_at, 0) < ?)`, db.Now()-time.Hour.Milliseconds())
	for _, id := range ids {
		err = errors.Join(err, s.library.QueueScan(ctx, id, false))
	}
	if err != nil && ctx.Err() == nil {
		s.log.Error("could not queue a scan", "error", err)
	}
}

func (s *service) librariesOn(ctx context.Context, node int64, where string, args ...any) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT l.id FROM libraries l JOIN library_paths p ON p.library_id = l.id WHERE p.node_id = ? AND `+where, append([]any{node}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
