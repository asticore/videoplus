package auth

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/mail"
	"github.com/asticore/videoplus/internal/settings"
)

const (
	verifyLength = 7 * 24 * time.Hour
	verifyAgain  = 5 * time.Minute // at most one new link in this time
	placeLength  = time.Hour
)

const emailNeeded = "Enter your email address. It is what you sign in with."

// EmailChange is a new sign-in address for your own account.
type EmailChange struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// ServerName is what mail calls this server.
func ServerName() string {
	if name, _ := os.Hostname(); name != "" {
		return "Video Plus on " + name
	}
	return "Video Plus"
}

// LinkBase is the address to put in mail, or "" when none is safe. A visitor
// chooses the Host header, so without a public address only an admin's request
// or a home network name is believed. Anything else could send someone else's
// confirmation link to a stranger's site.
func (s *Service) LinkBase(r *http.Request) string {
	public, err := settings.Get(r.Context(), s.db, settings.PublicURL, "")
	if err == nil && public != "" {
		return strings.TrimSuffix(public, "/")
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	home := ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) ||
		ip == nil && (!strings.Contains(host, ".") || strings.HasSuffix(host, ".local"))
	if !home && !From(r.Context()).Admin() {
		return ""
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// Notify mails an account, if it has an address and a mail server is set up.
func (s *Service) Notify(ctx context.Context, id int64, subject, text string) {
	if s.Mail == nil {
		return
	}
	var email sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, id).Scan(&email); err == nil && email.String != "" {
		s.Mail.Send(ctx, email.String, subject, text)
	}
}

// Invite mails the link that confirms an account's address, with intro before
// it. With hold the account cannot sign in until the link is used. Without a
// mail server nothing happens, so that nobody is locked out.
func (s *Service) Invite(r *http.Request, id int64, intro string, hold bool) error {
	ctx, base := r.Context(), s.LinkBase(r)
	if s.Mail == nil || !s.Mail.Ready(ctx) || base == "" {
		return nil
	}
	var email sql.NullString
	var verified bool
	if err := s.db.QueryRowContext(ctx, `SELECT email, email_verified FROM users WHERE id = ?`, id).Scan(&email, &verified); err != nil {
		return err
	}
	if email.String == "" || verified {
		return nil
	}
	token, now := newToken(), db.Now()
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM email_tokens WHERE user_id = ? AND ip = '' OR expires_at <= ?`, id, now); err != nil {
			return err
		}
		if hold {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET email_held = 1 WHERE id = ?`, id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO email_tokens (token_hash, user_id, email, expires_at) VALUES (?, ?, ?, ?)`,
			hashToken(token), id, email.String, now+verifyLength.Milliseconds())
		return err
	})
	if err != nil {
		return err
	}
	s.Mail.Send(ctx, email.String, "Confirm your email for Video Plus",
		intro+"\n\nOpen this link to confirm your email address:\n"+base+"/api/auth/verify?token="+token+
			"\n\nIt works for 7 days. If you did not expect this, ignore it.")
	return nil
}

// held refuses an account that has not confirmed its address yet, and sends the
// link again if the last one is not new.
func (s *Service) held(r *http.Request, id int64) error {
	ctx := r.Context()
	var held bool
	if err := s.db.QueryRowContext(ctx, `SELECT email_held FROM users WHERE id = ?`, id).Scan(&held); err != nil {
		return err
	}
	if !held || s.Mail == nil || !s.Mail.Ready(ctx) {
		return nil
	}
	var sent int64
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(expires_at), 0) FROM email_tokens WHERE user_id = ? AND ip = ''`, id).Scan(&sent); err != nil {
		return err
	}
	if sent-verifyLength.Milliseconds() < db.Now()-verifyAgain.Milliseconds() {
		if err := s.Invite(r, id, "Here is your new confirmation link for "+ServerName()+".", true); err != nil {
			return err
		}
	}
	return &httpx.Error{Status: http.StatusForbidden, Code: "email_unverified", Message: "Confirm your email address first. Check your inbox for the link."}
}

// newPlace asks for approval by email before a sign-in from an address that the
// account has not used on this server. The first address and the home network
// are trusted, and so is everything while mail cannot be sent, so that nobody
// is locked out.
func (s *Service) newPlace(r *http.Request, u User) error {
	ctx, ip, now := r.Context(), limitIP(r), db.Now()
	var known, any int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE ip = ?), count(*) FROM known_ips WHERE user_id = ?`, ip, u.ID).Scan(&known, &any); err != nil {
		return err
	}
	base := s.LinkBase(r)
	if known > 0 || any == 0 || local(r) || !u.EmailVerified || base == "" || s.Mail == nil || !s.Mail.Ready(ctx) {
		_, err := s.db.ExecContext(ctx, `INSERT INTO known_ips (user_id, ip, at) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET at = excluded.at`, u.ID, ip, now)
		return err
	}
	var sent int64
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(expires_at), 0) FROM email_tokens WHERE user_id = ? AND ip = ?`, u.ID, ip).Scan(&sent); err != nil {
		return err
	}
	if sent-placeLength.Milliseconds() < now-verifyAgain.Milliseconds() {
		token := newToken()
		if _, err := s.db.ExecContext(ctx, `INSERT INTO email_tokens (token_hash, user_id, email, expires_at, ip) VALUES (?, ?, ?, ?, ?)`,
			hashToken(token), u.ID, u.Email, now+placeLength.Milliseconds(), ip); err != nil {
			return err
		}
		s.Mail.Send(ctx, u.Email, "Approve a new sign-in to Video Plus",
			"Your password was used on "+ServerName()+" from a new address, "+clientIP(r)+
				".\n\nIf this was you, open this link and then sign in again:\n"+base+"/api/auth/verify?token="+token+
				"\n\nIt works for 1 hour. If this was not you, change your password now.")
		s.Audit(r, u.Name, "Sign-in from a new address waits for approval", "")
	}
	return &httpx.Error{Status: http.StatusForbidden, Code: "new_place", Message: "This is a new place. Approve it with the link we sent to your email, then sign in again."}
}

// freeEmail checks an address for account id (0 for a new one).
func (s *Service) freeEmail(ctx context.Context, id int64, text string) (string, error) {
	email, err := mail.Address(text)
	if err != nil {
		return "", err
	}
	var taken int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE email = ? AND id <> ?`, email, id).Scan(&taken); err != nil {
		return "", err
	}
	if taken > 0 {
		return "", httpx.Conflict("An account already uses that email address.")
	}
	return email, nil
}

// setEmail gives an account a new, unconfirmed address. Old links stop working.
func setEmail(ctx context.Context, tx *sql.Tx, id int64, email string) error {
	res, err := tx.ExecContext(ctx, `UPDATE users SET email = ?1, email_verified = 0 WHERE id = ?2 AND email IS NOT ?1 COLLATE BINARY`, email, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM email_tokens WHERE user_id = ?`, id)
	return err
}

// userID finds who is signing in, by email first and else by name.
func (s *Service) userID(ctx context.Context, login string) (id int64, hash string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT id, password_hash FROM users WHERE email = ?1 OR name = ?1 ORDER BY email IS NOT ?1 LIMIT 1`,
		strings.TrimSpace(login)).Scan(&id, &hash)
	return id, hash, err
}

func (s *Service) handleEmail(w http.ResponseWriter, r *http.Request) error {
	var in EmailChange
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), From(r.Context())
	if u.SessionID() == 0 {
		return httpx.Forbidden("Sign in with your own account to do that.")
	}
	key := "password:" + u.Name
	if s.blocked(key) {
		return httpx.TooMany("Too many failed attempts. Wait 15 minutes and try again.")
	}
	if _, err := s.login(ctx, u.Name, in.Password); err != nil {
		var e *httpx.Error
		if !errors.As(err, &e) {
			return err
		}
		s.fail(key)
		return httpx.BadRequest("Your password is not right.")
	}
	email, err := s.freeEmail(ctx, u.ID, in.Email)
	if err != nil {
		return err
	}
	old := u.Email
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error { return setEmail(ctx, tx, u.ID, email) }); err != nil {
		return err
	}
	if old != "" && !strings.EqualFold(old, email) && s.Mail != nil {
		s.Mail.Send(ctx, old, "Your Video Plus email address changed", "The sign-in address of your account on "+ServerName()+" was changed to "+email+".")
	}
	s.Audit(r, u.Name, "Changed their email address", "")
	if s.Hooks.EmailChanged != nil {
		s.Hooks.EmailChanged(ctx, u.ID, in.Password)
	}
	if err := s.Invite(r, u.ID, "This address was added to your account on "+ServerName()+".", false); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *Service) handleSendVerify(w http.ResponseWriter, r *http.Request) error {
	id := From(r.Context()).ID
	if r.PathValue("id") != "" {
		var err error
		if id, err = httpx.ID(r, "id"); err != nil {
			return err
		}
	}
	if s.Mail == nil || !s.Mail.Ready(r.Context()) {
		return httpx.BadRequest("An admin needs to set up a mail server in Settings first.")
	}
	key := "verify:" + itoa(int(id))
	if s.blocked(key) {
		return httpx.TooMany("Too many emails. Wait 15 minutes and try again.")
	}
	s.fail(key)
	if err := s.Invite(r, id, "Here is your confirmation link for "+ServerName()+".", false); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return httpx.NotFound("That account was not found.")
		}
		return err
	}
	return httpx.NoContent(w)
}

// The link asks for a click, because mail scanners open links by themselves.
var verifyPage = template.Must(template.New("verify").Parse(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Video Plus</title>
<body style="font-family:system-ui;max-width:24rem;margin:20vh auto;padding:0 1rem;text-align:center">
{{if .Token}}<h1>Confirm it was you</h1><form method="post"><input type="hidden" name="token" value="{{.Token}}"><button style="font-size:1rem;padding:.6rem 1.4rem">Confirm</button></form>
{{else if .Done}}<h1>Confirmed</h1><p><a href="/">Sign in to Video Plus</a></p>
{{else}}<h1>That link no longer works</h1><p><a href="/">Sign in to get a new one</a></p>{{end}}`))

func (s *Service) handleVerifyPage(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Referrer-Policy", "no-referrer")
	return verifyPage.Execute(w, map[string]any{"Token": r.URL.Query().Get("token")})
}

func (s *Service) handleVerify(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	token := r.PostFormValue("token")
	done := false
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var id int64
		var email, ip string
		err := tx.QueryRowContext(ctx, `DELETE FROM email_tokens WHERE token_hash = ? AND expires_at > ? RETURNING user_id, email, ip`, hashToken(token), db.Now()).Scan(&id, &email, &ip)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE users SET email_verified = 1, email_held = 0 WHERE id = ? AND email = ?`, id, email)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		done = n > 0
		if done && ip != "" {
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO known_ips (user_id, ip, at) VALUES (?, ?, ?)`, id, ip, db.Now())
		}
		return err
	})
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return verifyPage.Execute(w, map[string]any{"Done": done})
}
