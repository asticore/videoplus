package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"

	"golang.org/x/crypto/argon2"
)

// A two-step secret travels between a person's servers locked with their
// password, so a server can only read it while they sign in there.

const saltLength = 16

func (s *Service) locker(ctx context.Context, password string, salt []byte) (cipher.AEAD, error) {
	select {
	case s.hashSlots <- struct{}{}:
		defer func() { <-s.hashSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	block, err := aes.NewCipher(argon2.IDKey([]byte("totp:"+password), salt, 2, 19*1024, 1, 32))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *Service) seal(ctx context.Context, password, secret string) ([]byte, error) {
	salt := make([]byte, saltLength)
	rand.Read(salt)
	gcm, err := s.locker(ctx, password, salt)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	rand.Read(nonce)
	return gcm.Seal(append(salt, nonce...), nonce, []byte(secret), nil), nil
}

func (s *Service) unseal(ctx context.Context, password string, sealed []byte) (string, error) {
	if len(sealed) < saltLength {
		return "", errors.New("the two-step secret is damaged")
	}
	gcm, err := s.locker(ctx, password, sealed[:saltLength])
	if err != nil {
		return "", err
	}
	rest := sealed[saltLength:]
	if len(rest) < gcm.NonceSize() {
		return "", errors.New("the two-step secret is damaged")
	}
	secret, err := gcm.Open(nil, rest[:gcm.NonceSize()], rest[gcm.NonceSize():], nil)
	return string(secret), err
}

// Reseal locks a secret with a new password.
func (s *Service) Reseal(ctx context.Context, sealed []byte, old, new string) ([]byte, error) {
	secret, err := s.unseal(ctx, old, sealed)
	if err != nil {
		return nil, err
	}
	return s.seal(ctx, new, secret)
}

// TwoStep is an account's two-step secret, locked with its password, or nil
// when two-step sign-in is off.
func (s *Service) TwoStep(ctx context.Context, id int64, password string) ([]byte, error) {
	var secret string
	var sealed []byte
	err := s.db.QueryRowContext(ctx, `SELECT secret, sealed FROM totp WHERE user_id = ? AND enabled = 1`, id).Scan(&secret, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || secret == "" {
		return sealed, err
	}
	return s.seal(ctx, password, secret)
}

// SetTwoStep applies two-step sign-in from another server. nil turns it off.
// Recovery codes stay on the server that made them.
func (s *Service) SetTwoStep(ctx context.Context, id int64, sealed []byte) error {
	if len(sealed) == 0 {
		_, err := s.db.ExecContext(ctx, `DELETE FROM totp WHERE user_id = ?`, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO totp (user_id, secret, sealed, enabled) VALUES (?, '', ?, 1)
		ON CONFLICT (user_id) DO UPDATE SET secret = '', sealed = excluded.sealed, enabled = 1`, id, sealed)
	return err
}
