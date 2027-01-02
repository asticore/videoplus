package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"hash/crc32"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

type Credentials struct {
	// Name is the email address at sign-in. The name of an account works too.
	Name string `json:"name"`
	// Email is only used at first-time setup.
	Email    string `json:"email"`
	Password string `json:"password"`
	Device   string `json:"device"`
	// Code is the two-step sign-in code, for accounts that have it on.
	Code string `json:"code"`
	// SetupCode is only needed for first-time setup from outside the local network.
	SetupCode string `json:"setupCode"`
}

// Login is returned once. Browsers can ignore Token because they get a cookie.
type Login struct {
	Token string `json:"token"`
	User  User   `json:"user"`
}

type Session struct {
	ID         int64  `json:"id"`
	Device     string `json:"device"`
	CreatedAt  int64  `json:"createdAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
	Current    bool   `json:"current"`
}

type APIKey struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt *int64 `json:"lastUsedAt"`
	// Key is only present in the response that creates it.
	Key string `json:"key,omitempty"`
}

type UserInput struct {
	Name         string  `json:"name"`
	Email        string  `json:"email"`    // empty keeps the current one
	Password     string  `json:"password"` // empty keeps the current one
	Role         Role    `json:"role"`
	AllLibraries bool    `json:"allLibraries"`
	Libraries    []int64 `json:"libraries"`
	// Limits left out keeps the current ones.
	Limits *Limits `json:"limits,omitempty"`
}

type PasswordChange struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

type KeyInput struct {
	Name string `json:"name"`
}

// Routes returns the account endpoints.
func (s *Service) Routes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/setup", Summary: "Create the first admin account", Req: Credentials{}, Resp: Login{}, Handle: s.handleSetup},
		{Method: "POST", Path: "/api/auth/login", Summary: "Sign in", Req: Credentials{}, Resp: Login{}, Handle: s.handleLogin},
		{Method: "POST", Path: "/api/auth/logout", Access: httpx.User, Summary: "Sign out this device", Handle: s.handleLogout},
		{Method: "GET", Path: "/api/me", Access: httpx.User, Summary: "The signed-in user", Resp: User{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			return httpx.JSON(w, From(r.Context()))
		}},
		{Method: "PUT", Path: "/api/me/password", Access: httpx.User, Summary: "Change your password and sign out other devices", Req: PasswordChange{}, Handle: s.handlePassword},
		{Method: "PUT", Path: "/api/me/email", Access: httpx.User, Summary: "Change the email address you sign in with", Req: EmailChange{}, Handle: s.handleEmail},
		{Method: "POST", Path: "/api/me/email/send", Access: httpx.User, Summary: "Send your confirmation email again", Handle: s.handleSendVerify},
		{Method: "POST", Path: "/api/users/{id}/email/send", Access: httpx.Admin, Summary: "Send someone's confirmation email again", Handle: s.handleSendVerify},
		{Method: "GET", Path: "/api/auth/verify", Summary: "The page a confirmation email links to. Query: token", Handle: s.handleVerifyPage},
		{Method: "POST", Path: "/api/auth/verify", Summary: "Confirm an email address, as a form with token", Handle: s.handleVerify},
		{Method: "GET", Path: "/api/me/sessions", Access: httpx.User, Summary: "Devices signed in to your account", Resp: []Session{}, Handle: s.handleSessions},
		{Method: "DELETE", Path: "/api/me/sessions/{id}", Access: httpx.User, Summary: "Sign out one of your devices", Handle: s.handleDeleteSession},
		{Method: "DELETE", Path: "/api/me/sessions", Access: httpx.User, Summary: "Sign out all your other devices", Handle: s.handleDeleteOtherSessions},
		{Method: "POST", Path: "/api/me/totp", Access: httpx.User, Summary: "Start setting up two-step sign-in", Req: PasswordConfirm{}, Resp: TOTPSetup{}, Handle: s.handleStartTOTP},
		{Method: "POST", Path: "/api/me/totp/confirm", Access: httpx.User, Summary: "Turn on two-step sign-in with a first code", Req: CodeInput{}, Resp: Recovery{}, Handle: s.handleConfirmTOTP},
		{Method: "POST", Path: "/api/me/totp/off", Access: httpx.User, Summary: "Turn off two-step sign-in", Req: PasswordConfirm{}, Handle: s.handleStopTOTP},
		{Method: "DELETE", Path: "/api/users/{id}/totp", Access: httpx.Admin, Summary: "Turn off someone's two-step sign-in", Handle: s.handleResetTOTP},
		{Method: "GET", Path: "/api/audit", Access: httpx.Admin, Summary: "Sign-ins and account changes, newest first. Query: before", Resp: []AuditEntry{}, Handle: s.handleAudit},
		{Method: "GET", Path: "/api/me/keys", Access: httpx.User, Summary: "Your API keys", Resp: []APIKey{}, Handle: s.handleKeys},
		{Method: "POST", Path: "/api/me/keys", Access: httpx.User, Summary: "Create an API key", Req: KeyInput{}, Resp: APIKey{}, Handle: s.handleCreateKey},
		{Method: "DELETE", Path: "/api/me/keys/{id}", Access: httpx.User, Summary: "Delete an API key", Handle: s.handleDeleteKey},
		{Method: "GET", Path: "/api/users", Access: httpx.Admin, Summary: "All accounts", Resp: []User{}, Handle: s.handleUsers},
		{Method: "GET", Path: "/api/users/downloads", Access: httpx.Admin, Summary: "How much each account downloaded in the last 7 days", Resp: []Downloaded{}, Handle: s.handleDownloads},
		{Method: "POST", Path: "/api/users", Access: httpx.Admin, Summary: "Add an account", Req: UserInput{}, Resp: User{}, Handle: s.handleCreateUser},
		{Method: "PUT", Path: "/api/users/{id}", Access: httpx.Admin, Summary: "Change an account", Req: UserInput{}, Resp: User{}, Handle: s.handleUpdateUser},
		{Method: "DELETE", Path: "/api/users/{id}", Access: httpx.Admin, Summary: "Delete an account", Handle: s.handleDeleteUser},
	}
}

func (s *Service) handleSetup(w http.ResponseWriter, r *http.Request) error {
	var in Credentials
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	return s.FirstRun(r, in.SetupCode, func() error {
		if in.Email == "" {
			return httpx.BadRequest(emailNeeded)
		}
		u, err := s.Create(r.Context(), UserInput{Name: in.Name, Email: in.Email, Password: in.Password, Role: RoleAdmin, AllLibraries: true})
		if err != nil {
			return err
		}
		s.Audit(r, u.Name, "Set up Video Plus", "")
		return s.signIn(w, r, u, in.Device)
	})
}

// FirstRun runs do while no account exists. The visitor must be on the local
// network or know the setup code.
func (s *Service) FirstRun(r *http.Request, code string, do func() error) error {
	if !local(r) {
		ip := "setup:" + clientIP(r)
		if s.blocked(ip) {
			return httpx.TooMany("Too many attempts. Wait 15 minutes and try again.")
		}
		if subtle.ConstantTimeCompare([]byte(code), []byte(s.setupCode)) != 1 {
			s.fail(ip)
			return httpx.Forbidden("Enter the setup code from the server log. It is needed because you are not on the same network as the server.")
		}
	}
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	first, err := s.NeedsSetup(r.Context())
	if err != nil {
		return err
	}
	if !first {
		return httpx.Conflict("Video Plus is already set up. Sign in instead.")
	}
	return do()
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) error {
	var in Credentials
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	from := limitIP(r)
	// One attempt at a time from each address, so that a burst of requests
	// cannot all pass the check before any of them is counted.
	turn := &s.turns[crc32.ChecksumIEEE([]byte(from))%uint32(len(s.turns))]
	turn.Lock()
	defer turn.Unlock()
	byIP, byName := "ip:"+from, "name:"+from+":"+strings.ToLower(strings.TrimSpace(in.Name))
	if s.blocked(byIP) || s.blocked(byName) {
		return httpx.TooMany("Too many failed attempts. Wait 15 minutes and try again.")
	}
	u, err := s.signInUser(r.Context(), in.Name, in.Password, in.Code)
	if err == nil {
		if err := s.held(r, u.ID); err != nil {
			return err
		}
		if err := s.newPlace(r, u); err != nil {
			return err
		}
	}
	if err != nil {
		var e *httpx.Error
		if errors.As(err, &e) && e.Code != codeRequired {
			s.fail(byIP)
			s.fail(byName)
			s.Audit(r, strings.TrimSpace(in.Name), "Failed to sign in", "")
		}
		return err
	}
	s.Audit(r, u.Name, "Signed in", in.Device)
	return s.signIn(w, r, u, in.Device)
}

const codeRequired = "code_required"

// signInUser checks the password and, when two-step sign-in is on, the code.
// Apps that only have a password box can put the code right after the password.
func (s *Service) signInUser(ctx context.Context, name, password, code string) (User, error) {
	u, err := s.login(ctx, name, password)
	if err != nil && code == "" && len(password) > 6 && allDigits(password[len(password)-6:]) {
		var id int64
		if uid, _, e := s.userID(ctx, name); e == nil && s.db.QueryRowContext(ctx, `SELECT user_id FROM totp WHERE user_id = ? AND enabled = 1`, uid).Scan(&id) == nil {
			code, password = password[len(password)-6:], password[:len(password)-6]
			u, err = s.login(ctx, name, password)
		}
	}
	if err != nil || !u.TwoFactor {
		return u, err
	}
	if code == "" {
		return User{}, &httpx.Error{Status: http.StatusUnauthorized, Code: codeRequired, Message: "Enter the code from your authenticator app."}
	}
	ok, err := s.useCode(ctx, u.ID, code, password)
	if err == nil && !ok {
		err = httpx.Unauthorized("That code is not right.")
	}
	return u, err
}

func allDigits(v string) bool { return strings.Trim(v, "0123456789") == "" }

func (s *Service) signIn(w http.ResponseWriter, r *http.Request, u User, device string) error {
	if device == "" {
		device = r.UserAgent()
	}
	token, err := s.newSession(r.Context(), u.ID, device)
	if err != nil {
		return err
	}
	http.SetCookie(w, s.cookie(r, token, int(sessionLength/time.Second)))
	return httpx.JSON(w, Login{Token: token, User: u})
}

func (s *Service) cookie(r *http.Request, value string, maxAge int) *http.Cookie {
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	return &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode}
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE id = ?`, From(r.Context()).sessionID); err != nil {
		return err
	}
	http.SetCookie(w, s.cookie(r, "", -1))
	return httpx.NoContent(w)
}

func (s *Service) handlePassword(w http.ResponseWriter, r *http.Request) error {
	var in PasswordChange
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u := From(r.Context())
	key := "password:" + u.Name
	if s.blocked(key) {
		return httpx.TooMany("Too many failed attempts. Wait 15 minutes and try again.")
	}
	if _, err := s.login(r.Context(), u.Name, in.Current); err != nil {
		s.fail(key)
		return httpx.BadRequest("Your current password is not right.")
	}
	if err := checkPassword(in.New); err != nil {
		return err
	}
	if s.Hooks.CheckPassword != nil {
		if err := s.Hooks.CheckPassword(r.Context(), u.ID, in.New); err != nil {
			return err
		}
	}
	hash, err := s.hash(r.Context(), in.New)
	if err != nil {
		return err
	}
	// A two-step secret from another server is locked with the password.
	var sealed []byte
	if err := s.db.QueryRowContext(r.Context(), `SELECT sealed FROM totp WHERE user_id = ? AND secret = ''`, u.ID).Scan(&sealed); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if sealed != nil {
		if sealed, err = s.Reseal(r.Context(), sealed, in.Current, in.New); err != nil {
			return err
		}
	}
	err = db.Tx(r.Context(), s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `UPDATE users SET password_hash = ? WHERE id = ?`, hash, u.ID); err != nil {
			return err
		}
		if sealed != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE totp SET sealed = ? WHERE user_id = ?`, sealed, u.ID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, u.ID, u.sessionID)
		return err
	})
	if err != nil {
		return err
	}
	s.Audit(r, u.Name, "Changed their password", "")
	if s.Hooks.PasswordChanged != nil {
		s.Hooks.PasswordChanged(r.Context(), u.ID, in.Current, in.New)
	}
	return httpx.NoContent(w)
}

func (s *Service) handleDeleteOtherSessions(w http.ResponseWriter, r *http.Request) error {
	u := From(r.Context())
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, u.ID, u.sessionID); err != nil {
		return err
	}
	s.Audit(r, u.Name, "Signed out their other devices", "")
	return httpx.NoContent(w)
}

func (s *Service) handleSessions(w http.ResponseWriter, r *http.Request) error {
	u := From(r.Context())
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, device, created_at, last_seen_at FROM sessions WHERE user_id = ? AND expires_at > ? ORDER BY last_seen_at DESC`, u.ID, db.Now())
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		var x Session
		if err := rows.Scan(&x.ID, &x.Device, &x.CreatedAt, &x.LastSeenAt); err != nil {
			return err
		}
		x.Current = x.ID == u.sessionID
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleDeleteSession(w http.ResponseWriter, r *http.Request) error {
	return s.deleteOwn(w, r, `DELETE FROM sessions WHERE id = ? AND user_id = ?`)
}

func (s *Service) handleDeleteKey(w http.ResponseWriter, r *http.Request) error {
	return s.deleteOwn(w, r, `DELETE FROM api_keys WHERE id = ? AND user_id = ?`)
}

func (s *Service) deleteOwn(w http.ResponseWriter, r *http.Request, query string) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(r.Context(), query, id, From(r.Context()).ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.NotFound("That was not found.")
	}
	return httpx.NoContent(w)
}

func (s *Service) handleKeys(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, created_at, last_used_at FROM api_keys WHERE user_id = ? ORDER BY id`, From(r.Context()).ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		var k APIKey
		if err := rows.Scan(&k.ID, &k.Name, &k.CreatedAt, &k.LastUsedAt); err != nil {
			return err
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleCreateKey(w http.ResponseWriter, r *http.Request) error {
	var in KeyInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	k := APIKey{Name: strings.TrimSpace(in.Name), CreatedAt: db.Now(), Key: keyPrefix + newToken()}
	if k.Name == "" {
		return httpx.BadRequest("Give the key a name.")
	}
	err := s.db.QueryRowContext(r.Context(), `INSERT INTO api_keys (key_hash, user_id, name, created_at) VALUES (?, ?, ?, ?) RETURNING id`,
		hashToken(k.Key), From(r.Context()).ID, k.Name, k.CreatedAt).Scan(&k.ID)
	if err != nil {
		return err
	}
	s.Audit(r, From(r.Context()).Name, "Created an API key", k.Name)
	return httpx.Created(w, k)
}

func (s *Service) handleUsers(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id FROM users ORDER BY name`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	out := []User{}
	for _, id := range ids {
		u, err := s.user(r.Context(), id)
		if err != nil {
			return err
		}
		out = append(out, u)
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleCreateUser(w http.ResponseWriter, r *http.Request) error {
	var in UserInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	// A child may be too young for an address of their own.
	if in.Email == "" && in.Role != RoleChild {
		return httpx.BadRequest("Enter their email address. It is what they sign in with.")
	}
	u, err := s.Create(r.Context(), in)
	if err != nil {
		return err
	}
	if err := s.Invite(r, u.ID, "An account was made for you on "+ServerName()+".", true); err != nil {
		return err
	}
	s.Audit(r, From(r.Context()).Name, "Added an account", u.Name)
	return httpx.Created(w, u)
}

// Create adds an account.
func (s *Service) Create(ctx context.Context, in UserInput) (User, error) {
	if err := s.checkUser(ctx, 0, &in); err != nil {
		return User{}, err
	}
	if err := checkPassword(in.Password); err != nil {
		return User{}, err
	}
	hash, err := s.hash(ctx, in.Password)
	if err != nil {
		return User{}, err
	}
	var id int64
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO users (name, password_hash, role, all_libraries, created_at) VALUES (?, ?, ?, ?, ?) RETURNING id`,
			in.Name, hash, in.Role, in.AllLibraries, db.Now()).Scan(&id); err != nil {
			return err
		}
		if in.Email != "" {
			if err := setEmail(ctx, tx, id, in.Email); err != nil {
				return err
			}
		}
		if err := setLimits(ctx, tx, id, in.Limits); err != nil {
			return err
		}
		return setLibraries(ctx, tx, id, in.Libraries)
	})
	if err != nil {
		return User{}, err
	}
	return s.user(ctx, id)
}

func (s *Service) handleUpdateUser(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in UserInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if _, err := s.user(ctx, id); err != nil {
		return err
	}
	if err := s.checkUser(ctx, id, &in); err != nil {
		return err
	}
	hash := ""
	if in.Password != "" {
		if err := checkPassword(in.Password); err != nil {
			return err
		}
		if hash, err = s.hash(ctx, in.Password); err != nil {
			return err
		}
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET name = ?, role = ?, all_libraries = ? WHERE id = ?`, in.Name, in.Role, in.AllLibraries, id); err != nil {
			return err
		}
		if in.Email != "" {
			if err := setEmail(ctx, tx, id, in.Email); err != nil {
				return err
			}
		}
		if hash != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, id, From(ctx).sessionID); err != nil {
				return err
			}
		}
		if err := needAdmin(ctx, tx); err != nil {
			return err
		}
		if err := setLimits(ctx, tx, id, in.Limits); err != nil {
			return err
		}
		return setLibraries(ctx, tx, id, in.Libraries)
	})
	if err != nil {
		return err
	}
	u, err := s.user(ctx, id)
	if err != nil {
		return err
	}
	if in.Email != "" {
		if err := s.Invite(r, id, "This address was set for your account on "+ServerName()+".", false); err != nil {
			return err
		}
	}
	s.Audit(r, From(ctx).Name, "Changed an account", u.Name+" ("+string(u.Role)+")")
	return httpx.JSON(w, u)
}

func (s *Service) handleDeleteUser(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx := r.Context()
	gone, err := s.user(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.NotFound("That account was not found.")
	} else if err != nil {
		return err
	}
	if s.Hooks.Removing != nil {
		s.Hooks.Removing(ctx, id)
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return httpx.NotFound("That account was not found.")
		}
		return needAdmin(ctx, tx)
	})
	if err != nil {
		return err
	}
	s.Audit(r, From(ctx).Name, "Deleted an account", gone.Name)
	return httpx.NoContent(w)
}

func (s *Service) checkUser(ctx context.Context, id int64, in *UserInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 64 {
		return httpx.BadRequest("Enter a name of up to 64 characters.")
	}
	if !in.Role.valid() {
		return httpx.BadRequest("Choose admin, member, child or guest.")
	}
	if in.Limits != nil {
		if err := checkLimits(in.Limits); err != nil {
			return err
		}
	}
	var taken int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE name = ? AND id <> ?`, in.Name, id).Scan(&taken); err != nil {
		return err
	}
	if taken > 0 {
		return httpx.Conflict("Someone already uses the name %s.", in.Name)
	}
	if in.Email != "" {
		var err error
		if in.Email, err = s.freeEmail(ctx, id, in.Email); err != nil {
			return err
		}
	}
	return nil
}

func checkPassword(p string) error {
	if utf8.RuneCountInString(p) < minPassword {
		return httpx.BadRequest("Use a password of at least %d characters.", minPassword)
	}
	if len(p) > 1024 {
		return httpx.BadRequest("That password is too long.")
	}
	return nil
}

func needAdmin(ctx context.Context, tx *sql.Tx) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE role = 'admin'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return httpx.Conflict("There has to be at least one admin.")
	}
	return nil
}

func setLimits(ctx context.Context, tx *sql.Tx, user int64, l *Limits) error {
	if l == nil {
		return nil
	}
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE users SET limits = ? WHERE id = ?`, string(raw), user)
	return err
}

// setLibraries leaves private libraries alone, because only their owner may
// share them.
func setLibraries(ctx context.Context, tx *sql.Tx, user int64, libs []int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_libraries WHERE user_id = ? AND library_id IN (SELECT id FROM libraries WHERE owner_id IS NULL)`, user); err != nil {
		return err
	}
	for _, l := range libs {
		// A library that was deleted a moment ago is skipped.
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO user_libraries (user_id, library_id) SELECT ?, id FROM libraries WHERE id = ? AND owner_id IS NULL`, user, l); err != nil {
			return err
		}
	}
	return nil
}
