package auth

import (
	"context"
	"net/http"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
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

// StartSession signs a user in after a module has checked who they are, and sets
// the cookie. device names what is signing in.
func (s *Service) StartSession(w http.ResponseWriter, r *http.Request, id int64, device string) (Login, error) {
	u, err := s.user(r.Context(), id)
	if err != nil {
		return Login{}, err
	}
	if device == "" {
		device = r.UserAgent()
	}
	token, err := s.newSession(r.Context(), id, device)
	if err != nil {
		return Login{}, err
	}
	http.SetCookie(w, s.cookie(r, token, int(sessionLength/time.Second)))
	s.Audit(r, u.Name, "Signed in", device)
	return Login{Token: token, User: u}, nil
}

// EndSession signs out the session behind the request.
func (s *Service) EndSession(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, From(ctx).sessionID)
	return err
}

// FreeEmail checks that a new account can use an address.
func (s *Service) FreeEmail(ctx context.Context, email string) (string, error) {
	if email == "" {
		return "", httpx.BadRequest(emailNeeded)
	}
	return s.freeEmail(ctx, 0, email)
}
