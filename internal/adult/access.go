package adult

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

const (
	unlockedFor = time.Hour
	tries       = 5
	lockedOut   = 15 * time.Minute
	settingsKey = "adult.config"
)

var pinShape = regexp.MustCompile(`^[0-9]{4,12}$`)

// barred mirrors the adult_barred view for the signed-in account.
func barred(u auth.User) bool {
	return u.Role == auth.RoleChild || !u.Admin() && (u.Limits.MaxAge > 0 || slices.Contains(u.Limits.BlockedModules, kindID))
}

// Status is what one account may know about the area.
type Status struct {
	Allowed  bool  `json:"allowed"`
	Unlocked bool  `json:"unlocked"`
	Until    int64 `json:"until"` // when it locks again
}

// PIN unlocks the area.
type PIN struct {
	PIN string `json:"pin"`
}

// PINChange replaces the signed-in account's PIN.
type PINChange struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// Account is one account on the admin's list.
type Account struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Allowed bool   `json:"allowed"`
}

// Access allows or stops one account. A PIN is needed the first time, and
// replaces the old one when given later.
type Access struct {
	ID      int64  `json:"id"`
	Allowed bool   `json:"allowed"`
	PIN     string `json:"pin"`
}

// Settings say where scene details come from: StashDB, or another service that
// speaks the same language.
type Settings struct {
	Endpoint string `json:"endpoint"`
	APIKey   string `json:"apiKey"`
}

const masked = "********"

var defaults = Settings{Endpoint: "https://stashdb.org/graphql"}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/adult/status", Access: httpx.User, Summary: "Whether you may open the private area", Resp: Status{}, Handle: s.handleStatus},
		{Method: "POST", Path: "/api/adult/unlock", Access: httpx.User, Summary: "Type your PIN to open the private area", Req: PIN{}, Resp: Status{}, Handle: s.handleUnlock},
		{Method: "POST", Path: "/api/adult/lock", Access: httpx.User, Summary: "Lock the private area again", Handle: s.handleLock},
		{Method: "PUT", Path: "/api/adult/pin", Access: httpx.User, Summary: "Change your PIN", Req: PINChange{}, Handle: s.handlePIN},
		{Method: "GET", Path: "/api/adult/accounts", Access: httpx.Admin, Summary: "Who may open the private area", Resp: []Account{}, Handle: s.handleAccounts},
		{Method: "PUT", Path: "/api/adult/accounts", Access: httpx.Admin, Summary: "Allow or stop an account", Req: Access{}, Handle: s.handleAccess},
		{Method: "GET", Path: "/api/adult/settings", Access: httpx.Admin, Summary: "Where scene details come from", Resp: Settings{}, Handle: s.handleSettings},
		{Method: "PUT", Path: "/api/adult/settings", Access: httpx.Admin, Summary: "Change where scene details come from", Req: Settings{}, Resp: Settings{}, Handle: s.handleSaveSettings},
	}
}

// lock closes the area for the accounts that match a condition on
// adult_unlocked.
func (s *service) lock(ctx context.Context, where string, args ...any) error {
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_libraries WHERE library_id IN (SELECT id FROM libraries WHERE kind = 'adult')
			AND user_id IN (SELECT user_id FROM adult_unlocked WHERE `+where+`)`, args...); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM adult_unlocked WHERE `+where, args...)
		return err
	})
}

// open gives every unlocked account every adult library, new ones too.
func (s *service) open(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO user_libraries (user_id, library_id)
		SELECT u.user_id, l.id FROM adult_unlocked u, libraries l WHERE l.kind = 'adult' AND u.expires_at > ?`, time.Now().UnixMilli())
	return err
}

func (s *service) status(ctx context.Context, u auth.User) (Status, error) {
	var st Status
	var until sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT u.expires_at FROM adult_allowed a LEFT JOIN adult_unlocked u ON u.user_id = a.user_id WHERE a.user_id = ?`, u.ID).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) || barred(u) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.Allowed = true
	if until.Int64 > time.Now().UnixMilli() {
		st.Unlocked, st.Until = true, until.Int64
	}
	return st, nil
}

func (s *service) handleStatus(w http.ResponseWriter, r *http.Request) error {
	st, err := s.status(r.Context(), auth.From(r.Context()))
	if err != nil {
		return err
	}
	if st.Unlocked {
		if err := s.open(r.Context()); err != nil { // a library added since
			return err
		}
	}
	return httpx.JSON(w, st)
}

// check compares a PIN with the account's own. Accounts that are not allowed get
// the same answer as for a page that does not exist.
func (s *service) check(ctx context.Context, u auth.User, pin string) error {
	var stored []byte
	err := s.db.QueryRowContext(ctx, `SELECT pin_hash FROM adult_allowed WHERE user_id = ?`, u.ID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (barred(u) || u.SessionID() == 0) {
		return httpx.NotFound("There is nothing here.")
	}
	if err != nil {
		return err
	}
	// One at a time, so that guesses cannot run side by side.
	s.mu.Lock()
	defer s.mu.Unlock()
	recent := s.wrong[u.ID][:0]
	for _, t := range s.wrong[u.ID] {
		if time.Since(t) < lockedOut {
			recent = append(recent, t)
		}
	}
	s.wrong[u.ID] = recent
	if len(recent) >= tries {
		return httpx.TooMany("Too many wrong PINs. Try again in 15 minutes.")
	}
	if !pinMatches(stored, pin) {
		s.wrong[u.ID] = append(recent, time.Now())
		return httpx.Forbidden("That PIN is not right.")
	}
	delete(s.wrong, u.ID)
	return nil
}

// hashPIN returns a salt followed by the hash, as text.
func hashPIN(pin string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	return string(encode(append(salt, argon2.IDKey([]byte(pin), salt, 2, 19*1024, 1, 32)...))), nil
}

func pinMatches(stored []byte, pin string) bool {
	raw, err := decode(stored)
	if err != nil || len(raw) != 48 {
		return false
	}
	return subtle.ConstantTimeCompare(raw[16:], argon2.IDKey([]byte(pin), raw[:16], 2, 19*1024, 1, 32)) == 1
}

func (s *service) handleUnlock(w http.ResponseWriter, r *http.Request) error {
	var in PIN
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if err := s.check(ctx, u, in.PIN); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO adult_unlocked (user_id, expires_at) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET expires_at = excluded.expires_at`, u.ID, time.Now().Add(unlockedFor).UnixMilli()); err != nil {
		return err
	}
	if err := s.open(ctx); err != nil {
		return err
	}
	st, err := s.status(ctx, u)
	if err != nil {
		return err
	}
	return httpx.JSON(w, st)
}

func (s *service) handleLock(w http.ResponseWriter, r *http.Request) error {
	if err := s.lock(r.Context(), "user_id = ?", auth.From(r.Context()).ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handlePIN(w http.ResponseWriter, r *http.Request) error {
	var in PINChange
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if err := s.check(ctx, u, in.Old); err != nil {
		return err
	}
	if !pinShape.MatchString(in.New) {
		return httpx.BadRequest("Use 4 to 12 digits for the PIN.")
	}
	hash, err := hashPIN(in.New)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE adult_allowed SET pin_hash = ? WHERE user_id = ?`, hash, u.ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleAccounts(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.db.QueryContext(r.Context(), `SELECT u.id, u.name, a.user_id IS NOT NULL FROM users u LEFT JOIN adult_allowed a ON a.user_id = u.id WHERE u.id NOT IN (SELECT id FROM adult_barred) ORDER BY u.name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Name, &a.Allowed); err != nil {
			return err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleAccess(w http.ResponseWriter, r *http.Request) error {
	var in Access
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var no, has bool
	err := s.db.QueryRowContext(ctx, `SELECT id IN (SELECT id FROM adult_barred), EXISTS (SELECT 1 FROM adult_allowed WHERE user_id = users.id) FROM users WHERE id = ?`, in.ID).Scan(&no, &has)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound("That account no longer exists.")
	}
	if err != nil {
		return err
	}
	// Stopping or changing a PIN locks the account at once.
	if err := s.lock(ctx, "user_id = ?", in.ID); err != nil {
		return err
	}
	switch {
	case !in.Allowed:
		_, err = s.db.ExecContext(ctx, `DELETE FROM adult_allowed WHERE user_id = ?`, in.ID)
	case no:
		return httpx.BadRequest("This account cannot be allowed: it is a child account, or has an age limit or this area switched off.")
	case in.PIN == "" && has:
	case !pinShape.MatchString(in.PIN):
		return httpx.BadRequest("Give the account a PIN of 4 to 12 digits.")
	default:
		var hash string
		if hash, err = hashPIN(in.PIN); err != nil {
			return err
		}
		_, err = s.db.ExecContext(ctx, `INSERT INTO adult_allowed (user_id, pin_hash) VALUES (?, ?)
			ON CONFLICT (user_id) DO UPDATE SET pin_hash = excluded.pin_hash`, in.ID, hash)
	}
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) settings(ctx context.Context) (Settings, error) {
	return settings.Get(ctx, s.db, settingsKey, defaults)
}

func (s *service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	c, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	if c.APIKey != "" {
		c.APIKey = masked
	}
	return httpx.JSON(w, c)
}

func (s *service) handleSaveSettings(w http.ResponseWriter, r *http.Request) error {
	var in Settings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	old, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	if in.Endpoint == "" {
		in.Endpoint = defaults.Endpoint
	}
	if !regexp.MustCompile(`^https?://\S+$`).MatchString(in.Endpoint) {
		return httpx.BadRequest("Give the full web address of the service.")
	}
	if in.APIKey == masked {
		// A saved key is never sent to a different address.
		if in.Endpoint != old.Endpoint {
			return httpx.BadRequest("Type the API key again for the new address.")
		}
		in.APIKey = old.APIKey
	}
	if err := settings.Set(r.Context(), s.db, settingsKey, in); err != nil {
		return err
	}
	return s.handleSettings(w, r)
}

func encode(b []byte) []byte { return []byte(base64.RawStdEncoding.EncodeToString(b)) }

func decode(b []byte) ([]byte, error) { return base64.RawStdEncoding.DecodeString(string(b)) }
