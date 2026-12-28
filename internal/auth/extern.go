package auth

import (
	"context"
	"net/http"
)

// These let a module guard a password of its own the way sign-in is guarded.

// Blocked reports whether key has failed too often lately.
func (s *Service) Blocked(key string) bool { return s.blocked(key) }

// Failed counts one wrong attempt against key.
func (s *Service) Failed(key string) { s.fail(key) }

// ClientIP is who to count the request against.
func ClientIP(r *http.Request) string { return clientIP(r) }

// HashPassword returns what to store for a password.
func (s *Service) HashPassword(ctx context.Context, password string) (string, error) {
	return s.hash(ctx, password)
}

// CheckPassword reports whether password matches a stored hash.
func (s *Service) CheckPassword(ctx context.Context, hash, password string) (bool, error) {
	return s.verify(ctx, hash, password)
}
