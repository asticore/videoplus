// Package auth owns accounts, sessions, API keys and library access.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/mail"
)

const (
	cookieName    = "videoplus_session"
	keyPrefix     = "vp_"
	sessionLength = 60 * 24 * time.Hour
	minPassword   = 8
)

// Role is what kind of account this is.
type Role string

const (
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
	RoleChild  Role = "child"
	RoleGuest  Role = "guest"
)

func (r Role) valid() bool {
	return r == RoleAdmin || r == RoleMember || r == RoleChild || r == RoleGuest
}

// User is a signed-in account.
type User struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Role Role   `json:"role"`
	// Email is what the account signs in with. Older accounts may have none.
	Email         string `json:"email"`
	EmailVerified bool   `json:"emailVerified"`
	// AllLibraries is always true for admins.
	AllLibraries bool    `json:"allLibraries"`
	Libraries    []int64 `json:"libraries"`
	// TwoFactor means that signing in also needs a code.
	TwoFactor bool   `json:"twoFactor"`
	Limits    Limits `json:"limits"`

	sessionID int64
}

// SessionID is the signed-in session behind the request, or 0 for an API key.
func (u User) SessionID() int64 { return u.sessionID }

// Admin reports whether the user may change the server.
func (u User) Admin() bool { return u.Role == RoleAdmin }

// LibraryFilter returns SQL and arguments that limit a query to the libraries
// this user may see. Private libraries of other people are left out for admins
// too. A closed library is left out unless user_libraries lists the account.
// Use it in every query that returns library content:
//
//	where, args := user.LibraryFilter("i.library_id")
func (u User) LibraryFilter(column string) (string, []any) {
	open := ""
	if u.Admin() || u.AllLibraries {
		open = "owner_id IS NULL AND closed = 0 OR "
	}
	where, args := column+" IN (SELECT id FROM libraries WHERE "+open+"owner_id = ? AND closed = 0 OR id IN (SELECT library_id FROM user_libraries WHERE user_id = ?))", []any{u.ID, u.ID}
	if !u.Restricted() {
		return where, args
	}
	// "i" is the items table and "f" the files table in every query.
	switch column {
	case "i.library_id":
		items, more := u.ItemFilter("i")
		return where + " AND " + items, append(args, more...)
	case "f.library_id":
		items, more := u.ItemFilter("i")
		return where + " AND EXISTS (SELECT 1 FROM item_files x JOIN items i ON i.id = x.item_id WHERE x.file_id = f.id AND " + items + ")", append(args, more...)
	}
	return where, args
}

type ctxKey struct{}

// From returns the signed-in user. Routes with User or Admin access always have one.
func From(ctx context.Context) User {
	u, _ := ctx.Value(ctxKey{}).(User)
	return u
}

// WithUser is for tests and background work done on behalf of a user.
func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

// Service is the only code that touches the account tables.
type Service struct {
	db    *sql.DB
	Hooks Hooks
	// Mail sends account mail. Without it no mail goes out.
	Mail *mail.Sender

	// hashing uses about 19 MB each time, so only two run at once.
	hashSlots chan struct{}

	mu       sync.Mutex
	failures map[string][]time.Time
	turns    [64]sync.Mutex // orders sign-in attempts

	setupMu   sync.Mutex
	setupCode string
}

func New(conn *sql.DB) *Service {
	code := make([]byte, 5)
	rand.Read(code)
	return &Service{db: conn, hashSlots: make(chan struct{}, 2), failures: map[string][]time.Time{}, setupCode: hex.EncodeToString(code)}
}

// SetupCode lets someone who can read the server log create the first admin
// from outside the local network.
func (s *Service) SetupCode() string { return s.setupCode }

// NeedsSetup reports whether no account exists yet.
func (s *Service) NeedsSetup(ctx context.Context) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n == 0, err
}

// Authenticate finds the user behind a request, from a cookie or a token.
func (s *Service) Authenticate(r *http.Request) (User, bool, error) {
	token := r.Header.Get("X-Api-Key")
	if token == "" {
		if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
			token = h[7:]
		}
	}
	if token == "" {
		if c, err := r.Cookie(cookieName); err == nil {
			token = c.Value
		}
	}
	if token == "" {
		return User{}, false, nil
	}
	ctx, now := r.Context(), db.Now()
	var id, session int64
	var err error
	if strings.HasPrefix(token, keyPrefix) {
		var used sql.NullInt64
		err = s.db.QueryRowContext(ctx, `SELECT user_id, last_used_at FROM api_keys WHERE key_hash = ?`, hashToken(token)).Scan(&id, &used)
		if err == nil && now-used.Int64 > time.Minute.Milliseconds() {
			_, err = s.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE key_hash = ?`, now, hashToken(token))
		}
	} else {
		var seen int64
		err = s.db.QueryRowContext(ctx, `SELECT id, user_id, last_seen_at FROM sessions WHERE token_hash = ? AND expires_at > ?`, hashToken(token), now).Scan(&session, &id, &seen)
		if err == nil && now-seen > time.Hour.Milliseconds() {
			_, err = s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ?, expires_at = ? WHERE id = ?`, now, now+sessionLength.Milliseconds(), session)
			s.seen(id)
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	u, err := s.user(ctx, id)
	u.sessionID = session
	return u, err == nil, err
}

func (s *Service) user(ctx context.Context, id int64) (User, error) {
	u, err := Load(ctx, s.db, id)
	if err != nil {
		return u, err
	}
	u.TwoFactor, err = s.hasTOTP(ctx, id)
	return u, err
}

func (s *Service) login(ctx context.Context, name, password string) (User, error) {
	id, hash, err := s.userID(ctx, name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return User{}, err
	}
	// An unknown name takes as long as a wrong password, so names can't be guessed.
	if ok, verr := s.verify(ctx, hash, password); verr != nil {
		return User{}, verr
	} else if !ok || err != nil {
		return User{}, httpx.Unauthorized("That email and password do not match.")
	}
	return s.user(ctx, id)
}

func (s *Service) newSession(ctx context.Context, userID int64, device string) (string, error) {
	token := newToken()
	if utf8.RuneCountInString(device) > 200 {
		device = string([]rune(device)[:200])
	}
	now := db.Now()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now); err != nil {
		return "", err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, device, created_at, last_seen_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		hashToken(token), userID, device, now, now, now+sessionLength.Milliseconds())
	if err == nil {
		s.seen(userID)
	}
	return token, err
}

// blocked reports whether key has failed too often in the last 15 minutes.
func (s *Service) blocked(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	recent := s.failures[key][:0]
	for _, t := range s.failures[key] {
		if time.Since(t) < 15*time.Minute {
			recent = append(recent, t)
		}
	}
	if len(recent) == 0 {
		delete(s.failures, key)
		return false
	}
	s.failures[key] = recent
	return len(recent) >= 10
}

func (s *Service) fail(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.failures) > 10000 {
		clear(s.failures) // bounded memory matters more than perfect counting
	}
	s.failures[key] = append(s.failures[key], time.Now())
}

func (s *Service) hash(ctx context.Context, password string) (string, error) {
	select {
	case s.hashSlots <- struct{}{}:
		defer func() { <-s.hashSlots }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	sum := argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, 32)
	b := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=19$m=19456,t=2,p=1$%s$%s", b.EncodeToString(salt), b.EncodeToString(sum)), nil
}

func (s *Service) verify(ctx context.Context, encoded, password string) (bool, error) {
	select {
	case s.hashSlots <- struct{}{}:
		defer func() { <-s.hashSlots }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	var m, t uint32 = 19456, 2
	var p uint8 = 1
	salt, want := make([]byte, 16), make([]byte, 32)
	known := false
	if parts := strings.Split(encoded, "$"); len(parts) == 6 {
		b := base64.RawStdEncoding
		if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
			return false, fmt.Errorf("stored password is damaged: %w", err)
		}
		var err1, err2 error
		salt, err1 = b.DecodeString(parts[4])
		want, err2 = b.DecodeString(parts[5])
		if err := errors.Join(err1, err2); err != nil {
			return false, fmt.Errorf("stored password is damaged: %w", err)
		}
		known = true
	}
	got := argon2.IDKey([]byte(password), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1 && known, nil
}

func itoa(i int) string { return strconv.Itoa(i) }

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// clientIP is who to count failed attempts against. A proxy or tunnel on this
// computer passes on the visitor's address. Only the last one in the list was
// added by that proxy. Visitors can make up the ones before it.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if all := r.Header.Values("X-Forwarded-For"); len(all) > 0 {
			list := strings.Split(all[len(all)-1], ",")
			if last := net.ParseIP(strings.TrimSpace(list[len(list)-1])); last != nil {
				return last.String()
			}
		}
	}
	return host
}

// limitIP is clientIP for counting failures. A home or a server usually holds a
// whole IPv6 /64, so that counts as one caller.
func limitIP(r *http.Request) string {
	host := clientIP(r)
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil && ip.IsGlobalUnicast() {
		return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
	}
	return host
}

// local reports whether the request came straight from this network.
func local(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" {
		return false
	}
	ip := net.ParseIP(clientIP(r))
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast())
}
