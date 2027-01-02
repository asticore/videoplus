package auth

import (
	"context"
	"database/sql"
	"strings"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/mail"
)

// Hooks let a module follow what happens to accounts. Set them in Init.
type Hooks struct {
	// PasswordChanged runs after people change their own password.
	PasswordChanged func(ctx context.Context, id int64, old, new string)
	// CheckPassword can refuse a new password before it is saved.
	CheckPassword func(ctx context.Context, id int64, password string) error
	// EmailChanged runs after people change their own email address.
	EmailChanged func(ctx context.Context, id int64, password string)
	// TwoStepChanged runs after people turn their two-step sign-in on or off.
	TwoStepChanged func(ctx context.Context, id int64, password string)
	// Removing runs before an admin deletes an account.
	Removing func(ctx context.Context, id int64)
	// Seen runs at sign-in and then at most hourly while a session is used. It
	// must not block.
	Seen func(id int64)
}

func (s *Service) seen(id int64) {
	if s.Hooks.Seen != nil {
		s.Hooks.Seen(id)
	}
}

// ValidPassword reports why p cannot be a password.
func ValidPassword(p string) error { return checkPassword(p) }

// AddAccount adds an account whose password is already hashed, as when it comes
// from another server. A taken name gets a number after it.
func (s *Service) AddAccount(ctx context.Context, in UserInput, hash string) (int64, error) {
	var id int64
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		name, err := freeName(ctx, tx, strings.TrimSpace(in.Name), 0)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO users (name, password_hash, role, all_libraries, created_at) VALUES (?, ?, ?, ?, ?) RETURNING id`,
			name, hash, in.Role, in.AllLibraries, db.Now()).Scan(&id); err != nil {
			return err
		}
		if err := takeEmail(ctx, tx, id, in.Email); err != nil {
			return err
		}
		return addLibraries(ctx, tx, id, in.Libraries)
	})
	return id, err
}

// takeEmail applies an address from another server, unless another account here
// has it. Accounts are never matched by address, so it gives nobody access.
func takeEmail(ctx context.Context, tx *sql.Tx, id int64, text string) error {
	email, err := mail.Address(text)
	if err != nil {
		return nil
	}
	var taken int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE email = ? AND id <> ?`, email, id).Scan(&taken); err != nil || taken > 0 {
		return err
	}
	return setEmail(ctx, tx, id, email)
}

// AddLibraries gives an account more shared libraries, and takes none away.
func (s *Service) AddLibraries(ctx context.Context, id int64, all bool, libs []int64) error {
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if all {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET all_libraries = 1 WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return addLibraries(ctx, tx, id, libs)
	})
}

func addLibraries(ctx context.Context, tx *sql.Tx, id int64, libs []int64) error {
	for _, l := range libs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO user_libraries (user_id, library_id) SELECT ?, id FROM libraries WHERE id = ? AND owner_id IS NULL`, id, l); err != nil {
			return err
		}
	}
	return nil
}

func freeName(ctx context.Context, tx *sql.Tx, want string, id int64) (string, error) {
	if want == "" || len(want) > 256 {
		return "", httpx.BadRequest("Enter a name of up to 64 characters.")
	}
	name := want
	for i := 2; ; i++ {
		var taken int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE name = ? AND id <> ?`, name, id).Scan(&taken); err != nil {
			return "", err
		}
		if taken == 0 {
			return name, nil
		}
		name = want + " " + itoa(i)
	}
}

// SyncAccount applies a name, email address and password changed on another server. A taken
// name is left as it was. A new password signs every device out.
func (s *Service) SyncAccount(ctx context.Context, id int64, name, email, hash string) error {
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE OR IGNORE users SET name = ? WHERE id = ?`, name, id); err != nil {
			return err
		}
		if err := takeEmail(ctx, tx, id, email); err != nil {
			return err
		}
		var old string
		if err := tx.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, id).Scan(&old); err != nil || old == hash {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, id, From(ctx).sessionID)
		return err
	})
}

// Remove deletes an account, unless it is the only admin.
func (s *Service) Remove(ctx context.Context, id int64) error {
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
			return err
		}
		return needAdmin(ctx, tx)
	})
}
