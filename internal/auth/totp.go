package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"rsc.io/qr"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// Two-step sign-in with the codes of any authenticator app (RFC 6238).

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

const (
	totpPeriod    = 30
	recoveryCount = 8
)

type PasswordConfirm struct {
	Password string `json:"password"`
}

type CodeInput struct {
	Code string `json:"code"`
	// Password lets two-step sign-in reach your other servers.
	Password string `json:"password,omitempty"`
}

// TOTPSetup is what an authenticator app needs.
type TOTPSetup struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
	QR     string `json:"qr"` // a PNG data URL of URI
}

// Recovery codes work once each, for when the phone is lost.
type Recovery struct {
	Codes []string `json:"codes"`
}

// totpCode is the 6 digits for one 30 second step.
func totpCode(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	h := hmac.New(sha1.New, secret)
	h.Write(msg[:])
	sum := h.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:off+4])&0x7fffffff)%1000000)
}

// matchStep finds the step the code belongs to, allowing a clock that is one
// step off. Steps up to after are refused, so a code cannot be used twice.
func matchStep(secret []byte, code string, after int64, now time.Time) (int64, bool) {
	current := now.Unix() / totpPeriod
	for step := current - 1; step <= current+1; step++ {
		if step > after && subtle.ConstantTimeCompare([]byte(totpCode(secret, step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

func (s *Service) hasTOTP(ctx context.Context, userID int64) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM totp WHERE user_id = ? AND enabled = 1`, userID).Scan(&n)
	return n > 0, err
}

// useCode spends an authenticator or recovery code.
func (s *Service) useCode(ctx context.Context, userID int64, code, password string) (bool, error) {
	// Opened before the transaction, because unlocking takes a while.
	var sealed []byte
	var opened string
	err := s.db.QueryRowContext(ctx, `SELECT sealed FROM totp WHERE user_id = ? AND secret = ''`, userID).Scan(&sealed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if sealed != nil {
		opened, _ = s.unseal(ctx, password, sealed) // a locally reset password cannot open it
	}
	code = strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(code))
	ok := false
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var secret, recovery string
		var last int64
		err := tx.QueryRowContext(ctx, `SELECT secret, last_step, recovery FROM totp WHERE user_id = ? AND enabled = 1`, userID).Scan(&secret, &last, &recovery)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if secret == "" {
			secret = opened
		}
		key, err := b32.DecodeString(secret)
		if err != nil {
			return err
		}
		if step, found := matchStep(key, code, last, time.Now()); len(key) > 0 && found {
			ok = true
			_, err = tx.ExecContext(ctx, `UPDATE totp SET last_step = ? WHERE user_id = ?`, step, userID)
			return err
		}
		var hashes []string
		if err := json.Unmarshal([]byte(recovery), &hashes); err != nil {
			return err
		}
		i := slices.Index(hashes, hashToken(code))
		if i < 0 {
			return nil
		}
		ok = true
		left, err := json.Marshal(slices.Delete(hashes, i, i+1))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE totp SET recovery = ? WHERE user_id = ?`, string(left), userID)
		return err
	})
	return ok, err
}

// confirmPassword guards changes to how an account signs in.
func (s *Service) confirmPassword(w http.ResponseWriter, r *http.Request) (User, string, error) {
	var in PasswordConfirm
	if err := httpx.Body(w, r, &in); err != nil {
		return User{}, "", err
	}
	u := From(r.Context())
	key := "password:" + u.Name
	if s.blocked(key) {
		return u, "", httpx.TooMany("Too many failed attempts. Wait 15 minutes and try again.")
	}
	if _, err := s.login(r.Context(), u.Name, in.Password); err != nil {
		var e *httpx.Error
		if !errors.As(err, &e) {
			return u, "", err
		}
		s.fail(key)
		return u, "", httpx.BadRequest("Your password is not right.")
	}
	return u, in.Password, nil
}

func (s *Service) handleStartTOTP(w http.ResponseWriter, r *http.Request) error {
	u, _, err := s.confirmPassword(w, r)
	if err != nil {
		return err
	}
	on, err := s.hasTOTP(r.Context(), u.ID)
	if err != nil {
		return err
	}
	if on {
		return httpx.Conflict("Two-step sign-in is already on.")
	}
	key := make([]byte, 20)
	rand.Read(key)
	out := TOTPSetup{Secret: b32.EncodeToString(key)}
	out.URI = "otpauth://totp/" + url.PathEscape("Video Plus:"+u.Name) + "?secret=" + out.Secret + "&issuer=Video%20Plus"
	code, err := qr.Encode(out.URI, qr.M)
	if err != nil {
		return err
	}
	out.QR = "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG())
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO totp (user_id, secret) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET secret = excluded.secret, last_step = 0 WHERE enabled = 0`, u.ID, out.Secret); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleConfirmTOTP(w http.ResponseWriter, r *http.Request) error {
	var in CodeInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u, ctx := From(r.Context()), r.Context()
	if in.Password != "" {
		key := "password:" + u.Name
		if s.blocked(key) {
			return httpx.TooMany("Too many failed attempts. Wait 15 minutes and try again.")
		}
		if _, err := s.login(ctx, u.Name, in.Password); err != nil {
			s.fail(key)
			return httpx.BadRequest("Your password is not right.")
		}
	}
	var secret string
	err := s.db.QueryRowContext(ctx, `SELECT secret FROM totp WHERE user_id = ? AND enabled = 0`, u.ID).Scan(&secret)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.BadRequest("Start two-step sign-in again.")
	}
	if err != nil {
		return err
	}
	key, err := b32.DecodeString(secret)
	if err != nil {
		return err
	}
	step, ok := matchStep(key, strings.TrimSpace(in.Code), 0, time.Now())
	if !ok {
		return httpx.BadRequest("That code is not right. Check that the clock on your phone and server are correct.")
	}
	out := Recovery{}
	hashes := []string{}
	for range recoveryCount {
		b := make([]byte, 5)
		rand.Read(b)
		code := hex.EncodeToString(b)
		out.Codes = append(out.Codes, code[:5]+"-"+code[5:])
		hashes = append(hashes, hashToken(code))
	}
	list, err := json.Marshal(hashes)
	if err != nil {
		return err
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE totp SET enabled = 1, last_step = ?, recovery = ? WHERE user_id = ?`, step, string(list), u.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, u.ID, u.sessionID)
		return err
	})
	if err != nil {
		return err
	}
	s.Audit(r, u.Name, "Turned on two-step sign-in", "")
	if s.Hooks.TwoStepChanged != nil && in.Password != "" {
		s.Hooks.TwoStepChanged(ctx, u.ID, in.Password)
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleStopTOTP(w http.ResponseWriter, r *http.Request) error {
	u, password, err := s.confirmPassword(w, r)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM totp WHERE user_id = ?`, u.ID); err != nil {
		return err
	}
	s.Audit(r, u.Name, "Turned off two-step sign-in", "")
	if s.Hooks.TwoStepChanged != nil {
		s.Hooks.TwoStepChanged(r.Context(), u.ID, password)
	}
	return httpx.NoContent(w)
}

// handleResetTOTP lets an admin help someone who lost their phone.
func (s *Service) handleResetTOTP(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	u, err := s.user(r.Context(), id)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM totp WHERE user_id = ?`, id); err != nil {
		return err
	}
	s.Audit(r, From(r.Context()).Name, "Turned off two-step sign-in", u.Name)
	return httpx.NoContent(w)
}
