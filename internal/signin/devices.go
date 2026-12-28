package signin

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// Letters and digits that are not easy to confuse on a TV across the room.
const codeLetters = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

type CodeStart struct {
	Code   string `json:"code"`   // shown on the new device
	Secret string `json:"secret"` // kept by the new device
}

type CodePoll struct {
	Secret string `json:"secret"`
}

type CodeApprove struct {
	Code string `json:"code"`
}

func (s *service) handleCodeStart(w http.ResponseWriter, r *http.Request) error {
	b := make([]byte, 6)
	rand.Read(b)
	for i := range b {
		b[i] = codeLetters[int(b[i])%len(codeLetters)]
	}
	out := CodeStart{Code: string(b), Secret: random(24)}
	// The code leads to the secret's entry, and only the secret collects it.
	if err := s.put("tv:"+out.Secret, pending{value: r.UserAgent()}); err != nil {
		return err
	}
	if err := s.put("code:"+out.Code, pending{value: out.Secret}); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleCodeApprove(w http.ResponseWriter, r *http.Request) error {
	var in CodeApprove
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u := auth.From(r.Context())
	// An API key must not be able to make sessions.
	if u.SessionID() == 0 {
		return httpx.Forbidden("Sign in with your own account to approve a device.")
	}
	key := "tvcode:" + u.Name
	if s.Auth.Blocked(key) {
		return httpx.TooMany("Too many wrong codes. Wait 15 minutes and try again.")
	}
	code, ok := s.take("code:" + strings.ToUpper(strings.TrimSpace(in.Code)))
	var device pending
	if ok {
		device, ok = s.peek("tv:" + code.value)
	}
	if !ok {
		s.Auth.Failed(key)
		return httpx.BadRequest("That code is not right, or it has expired.")
	}
	device.user = u.ID
	if err := s.put("tv:"+code.value, device); err != nil {
		return err
	}
	s.Auth.Audit(r, u.Name, "Approved a device by code", device.value)
	return httpx.NoContent(w)
}

// handleCodePoll answers 204 while waiting, then signs the device in.
func (s *service) handleCodePoll(w http.ResponseWriter, r *http.Request) error {
	var in CodePoll
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	p, ok := s.peek("tv:" + in.Secret)
	if !ok {
		return httpx.NotFound("That code has expired. Get a new one.")
	}
	if p.user == 0 {
		return httpx.NoContent(w)
	}
	if p, ok = s.take("tv:" + in.Secret); !ok {
		return httpx.NotFound("That code has expired. Get a new one.")
	}
	login, err := s.Auth.StartSession(w, r, p.user, p.value)
	if err != nil {
		return err
	}
	return httpx.JSON(w, login)
}

type PINInput struct {
	PIN      string `json:"pin"`
	Password string `json:"password"`
}

type Profile struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type SwitchInput struct {
	UserID int64  `json:"userId"`
	PIN    string `json:"pin"`
}

// A PIN is short, so it never opens an account that can change the server or
// that asked for two-step sign-in.
const pinAllowed = `u.role <> 'admin' AND NOT EXISTS (SELECT 1 FROM totp t WHERE t.user_id = u.id AND t.enabled = 1)`

func (s *service) handleSetPIN(w http.ResponseWriter, r *http.Request) error {
	var in PINInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if err := s.checkPassword(r, u, in.Password); err != nil {
		return err
	}
	if in.PIN == "" {
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM signin_pins WHERE user_id = ?`, u.ID); err != nil {
			return err
		}
		return httpx.NoContent(w)
	}
	if len(in.PIN) < 4 || len(in.PIN) > 8 || strings.Trim(in.PIN, "0123456789") != "" {
		return httpx.BadRequest("Use 4 to 8 digits.")
	}
	if u.Admin() || u.TwoFactor {
		return httpx.BadRequest("Admins and accounts with two-step sign-in cannot use a PIN.")
	}
	hash, err := s.Auth.HashPassword(ctx, in.PIN)
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO signin_pins (user_id, hash) VALUES (?, ?) ON CONFLICT (user_id) DO UPDATE SET hash = excluded.hash`, u.ID, hash); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// checkPassword guards changes to how an account signs in.
func (s *service) checkPassword(r *http.Request, u auth.User, password string) error {
	key := "password:" + u.Name
	if s.Auth.Blocked(key) {
		return httpx.TooMany("Too many failed attempts. Wait 15 minutes and try again.")
	}
	var hash string
	if err := s.DB.QueryRowContext(r.Context(), `SELECT password_hash FROM users WHERE id = ?`, u.ID).Scan(&hash); err != nil {
		return err
	}
	ok, err := s.Auth.CheckPassword(r.Context(), hash, password)
	if err != nil {
		return err
	}
	if !ok {
		s.Auth.Failed(key)
		return httpx.BadRequest("Your password is not right.")
	}
	return nil
}

func (s *service) handleProfiles(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.DB.QueryContext(r.Context(), `SELECT u.id, u.name FROM signin_pins p JOIN users u ON u.id = p.user_id
		WHERE u.id <> ? AND `+pinAllowed+` ORDER BY u.name`, auth.From(r.Context()).ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Profile{}
	for rows.Next() {
		var p Profile
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			return err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleSwitch(w http.ResponseWriter, r *http.Request) error {
	var in SwitchInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if u.SessionID() == 0 {
		return httpx.Forbidden("Only a signed-in device can switch profiles.")
	}
	// Counted per profile, so guessing from many devices does not help.
	key := "pin:" + strconvID(in.UserID)
	if s.Auth.Blocked(key) {
		return httpx.TooMany("Too many wrong PINs. Wait 15 minutes, or sign in with the password.")
	}
	var hash string
	err := s.DB.QueryRowContext(ctx, `SELECT p.hash FROM signin_pins p JOIN users u ON u.id = p.user_id WHERE u.id = ? AND `+pinAllowed, in.UserID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound("That profile has no PIN.")
	}
	if err != nil {
		return err
	}
	ok, err := s.Auth.CheckPassword(ctx, hash, in.PIN)
	if err != nil {
		return err
	}
	if !ok {
		s.Auth.Failed(key)
		return httpx.BadRequest("That PIN is not right.")
	}
	if err := s.Auth.EndSession(ctx); err != nil {
		return err
	}
	login, err := s.Auth.StartSession(w, r, in.UserID, "")
	if err != nil {
		return err
	}
	return httpx.JSON(w, login)
}
