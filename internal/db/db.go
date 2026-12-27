// Package db opens the SQLite database and applies migrations.
package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure Go driver, so every platform cross-compiles
)

//go:embed migrations/*.sql
var coreMigrations embed.FS

// Source is a named set of migrations. Modules bring their own, so two modules
// can add migrations at the same time without agreeing on numbers.
type Source struct {
	Name string
	FS   fs.FS // *.sql files at the root, applied in name order
}

// Querier is satisfied by *sql.DB and *sql.Tx.
type Querier interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// Open opens the database at path and applies the core migrations followed by
// each module's. An existing database is backed up before it is changed.
func Open(path string, modules ...Source) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create data folder: %w", err)
	}
	_, statErr := os.Stat(path)
	existed := statErr == nil

	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // C:/x becomes file:///C:/x
	}
	u := url.URL{Scheme: "file", Path: p}
	q := url.Values{"_txlock": {"immediate"}, "_pragma": {
		"busy_timeout(10000)", "journal_mode(WAL)", "foreign_keys(1)", "synchronous(NORMAL)", "cache_size(-4000)",
	}}
	conn, err := sql.Open("sqlite", u.String()+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(4)
	conn.SetMaxIdleConns(2)

	core, err := fs.Sub(coreMigrations, "migrations")
	if err != nil {
		return nil, err
	}
	sources := append([]Source{{Name: "core", FS: core}}, modules...)
	if err := migrate(conn, path, existed, sources); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

type migration struct{ id, body string }

func migrate(conn *sql.DB, path string, existed bool, sources []Source) error {
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		id TEXT PRIMARY KEY, applied_at INTEGER NOT NULL) STRICT`); err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	done := map[string]bool{}
	rows, err := conn.QueryContext(ctx, `SELECT id FROM schema_migrations`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		done[id] = true
	}
	if err := rows.Close(); err != nil {
		return err
	}

	var pending []migration
	known := map[string]bool{}
	for _, s := range sources {
		names, err := fs.Glob(s.FS, "*.sql")
		if err != nil {
			return err
		}
		sort.Strings(names)
		for _, n := range names {
			id := s.Name + "/" + n
			known[id] = true
			if done[id] {
				continue
			}
			body, err := fs.ReadFile(s.FS, n)
			if err != nil {
				return err
			}
			pending = append(pending, migration{id, string(body)})
		}
	}
	for id := range done {
		if !known[id] {
			return fmt.Errorf("this database was used by a newer version of Video Plus (it has %s); install that version or restore a backup", id)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	if existed && len(done) > 0 {
		backup := fmt.Sprintf("%s.backup-%s", path, time.Now().UTC().Format("20060102-150405"))
		if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, backup); err != nil {
			return fmt.Errorf("back up database before upgrade: %w", err)
		}
	}
	for _, m := range pending {
		if err := apply(ctx, conn, m); err != nil {
			return fmt.Errorf("migration %s: %w", m.id, err)
		}
	}
	return nil
}

func apply(ctx context.Context, conn *sql.DB, m migration) error {
	return Tx(ctx, conn, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, m.body); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (id, applied_at) VALUES (?, ?)`, m.id, Now())
		return err
	})
}

// Tx runs fn in a transaction and rolls back when it returns an error.
func Tx(ctx context.Context, conn *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Now is the time format used by every table: Unix milliseconds.
func Now() int64 { return time.Now().UnixMilli() }
