// Package settings stores small JSON values that admins change in the web app.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// PublicURL is the address of the main host on the owner's domain, such as
// https://media.example.com, or "" when it is only used on the local network.
// Invites and join codes are built from it.
const PublicURL = "server.publicUrl"

// Get reads key into a T, or returns def when it was never set.
func Get[T any](ctx context.Context, db *sql.DB, key string, def T) (T, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return def, err
	}
	var v T
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return def, err
	}
	return v, nil
}

// Set stores v under key.
func Set(ctx context.Context, db *sql.DB, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, string(raw))
	return err
}
