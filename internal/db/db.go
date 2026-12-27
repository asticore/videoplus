// Package db opens the SQLite database and applies migrations.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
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

	q := url.Values{"_txlock": {"immediate"}, "_pragma": {
		"busy_timeout(10000)", "journal_mode(WAL)", "foreign_keys(1)", "synchronous(NORMAL)", "cache_size(-4000)",
	}}
	conn, err := sql.Open("sqlite", dsn(path, q))
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(4)
	conn.SetMaxIdleConns(2)

	if err := migrate(conn, path, existed, withCore(modules)); err != nil {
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

// Verify checks a database file that this version should be able to open.
func Verify(path string, modules ...Source) error {
	if _, err := os.Stat(path); err != nil {
		return errors.New("there is no database in it")
	}
	conn, err := sql.Open("sqlite", dsn(path, url.Values{"mode": {"ro"}}))
	if err != nil {
		return err
	}
	defer conn.Close()
	var state string
	if err := conn.QueryRow(`PRAGMA quick_check(1)`).Scan(&state); err != nil || state != "ok" {
		return errors.New("its database is damaged")
	}
	known := map[string]bool{}
	for _, s := range withCore(modules) {
		names, err := fs.Glob(s.FS, "*.sql")
		if err != nil {
			return err
		}
		for _, n := range names {
			known[s.Name+"/"+n] = true
		}
	}
	rows, err := conn.Query(`SELECT id FROM schema_migrations`)
	if err != nil {
		return errors.New("its database is not from Video Plus")
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		if !known[id] {
			return errors.New("it was made by a newer version of Video Plus. Update this one first")
		}
	}
	return rows.Err()
}

func withCore(modules []Source) []Source {
	core, err := fs.Sub(coreMigrations, "migrations")
	if err != nil {
		panic(err) // the name is fixed
	}
	return append([]Source{{Name: "core", FS: core}}, modules...)
}

func dsn(path string, q url.Values) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // C:/x becomes file:///C:/x
	}
	u := url.URL{Scheme: "file", Path: p}
	return u.String() + "?" + q.Encode()
}
