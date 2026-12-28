package signin

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// Signing in with an account from elsewhere: OpenID Connect or Plex.

const (
	configKey  = "signin.config"
	stateName  = "videoplus_signin"
	plexSource = "plex"
)

type Config struct {
	Name         string `json:"name"`   // shown on the button
	Issuer       string `json:"issuer"` // empty switches OpenID Connect off
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"` // empty keeps the saved one
	// Create makes a member account for anyone the service lets in.
	Create bool `json:"create"`
	// Plex switches "Sign in with Plex" on for accounts that linked it.
	Plex bool `json:"plex"`
}

type Options struct {
	OpenID string `json:"openid"` // the button's name, or "" when off
	Plex   bool   `json:"plex"`
}

type Mine struct {
	PIN      bool      `json:"pin"`
	Passkeys []Passkey `json:"passkeys"`
	Linked   []Linked  `json:"linked"`
}

type Linked struct {
	Provider string `json:"provider"`
	Subject  string `json:"subject"`
	Label    string `json:"label"`
}

type Start struct {
	URL string `json:"url"`
}

func (s *service) outsideRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/signin/config", Access: httpx.Admin, Summary: "Outside sign-in settings", Resp: Config{}, Handle: s.handleConfig},
		{Method: "PUT", Path: "/api/signin/config", Access: httpx.Admin, Summary: "Change outside sign-in settings", Req: Config{}, Handle: s.handleSaveConfig},
		{Method: "GET", Path: "/api/signin/{source}/start", Summary: "Go to Plex or the OpenID service. source is plex or openid", Handle: s.handleStart},
		{Method: "POST", Path: "/api/signin/{source}/link", Access: httpx.User, Summary: "Link your account to Plex or the OpenID service", Resp: Start{}, Handle: s.handleLink},
		{Method: "GET", Path: "/api/signin/{source}/callback", Summary: "Where the service sends the browser back", Handle: s.handleCallback},
		{Method: "POST", Path: "/api/signin/unlink", Access: httpx.User, Summary: "Remove a linked account", Req: Linked{}, Handle: s.handleUnlink},
	}
}

func (s *service) config(ctx context.Context) (Config, error) {
	return settings.Get(ctx, s.DB, configKey, Config{})
}

func (s *service) handleOptions(w http.ResponseWriter, r *http.Request) error {
	c, err := s.config(r.Context())
	if err != nil {
		return err
	}
	out := Options{Plex: c.Plex}
	if c.Issuer != "" {
		if out.OpenID = c.Name; out.OpenID == "" {
			out.OpenID = "single sign-on"
		}
	}
	return httpx.JSON(w, out)
}

func (s *service) handleMine(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	out := Mine{Passkeys: []Passkey{}, Linked: []Linked{}}
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) > 0 FROM signin_pins WHERE user_id = ?`, u.ID).Scan(&out.PIN); err != nil {
		return err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, created_at FROM signin_passkeys WHERE user_id = ? ORDER BY id`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p Passkey
		if err := rows.Scan(&p.ID, &p.Name, &p.CreatedAt); err != nil {
			return err
		}
		out.Passkeys = append(out.Passkeys, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	links, err := s.DB.QueryContext(ctx, `SELECT provider, subject, label FROM signin_identities WHERE user_id = ?`, u.ID)
	if err != nil {
		return err
	}
	defer links.Close()
	for links.Next() {
		var l Linked
		if err := links.Scan(&l.Provider, &l.Subject, &l.Label); err != nil {
			return err
		}
		out.Linked = append(out.Linked, l)
	}
	if err := links.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleConfig(w http.ResponseWriter, r *http.Request) error {
	c, err := s.config(r.Context())
	if err != nil {
		return err
	}
	c.ClientSecret = ""
	return httpx.JSON(w, c)
}

func (s *service) handleSaveConfig(w http.ResponseWriter, r *http.Request) error {
	var in Config
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	old, err := s.config(r.Context())
	if err != nil {
		return err
	}
	in.Issuer = strings.TrimRight(strings.TrimSpace(in.Issuer), "/")
	if in.ClientSecret == "" && in.Issuer == old.Issuer {
		in.ClientSecret = old.ClientSecret
	}
	if in.Issuer != "" {
		if in.ClientID == "" {
			return httpx.BadRequest("Enter the client ID.")
		}
		if _, err := s.discover(r.Context(), in.Issuer); err != nil {
			return httpx.BadRequest("Could not reach that sign-in service: %v.", err)
		}
	}
	if err := settings.Set(r.Context(), s.DB, configKey, in); err != nil {
		return err
	}
	s.Auth.Audit(r, auth.From(r.Context()).Name, "Changed outside sign-in", in.Issuer)
	return httpx.NoContent(w)
}

type endpoints struct {
	Issuer        string `json:"issuer"`
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
}

// secure reports whether secrets may be sent to an address.
func secure(address string) bool {
	u, err := url.Parse(address)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))
}

func (s *service) discover(ctx context.Context, issuer string) (endpoints, error) {
	var e endpoints
	if !secure(issuer) {
		return e, errors.New("its address has to start with https://")
	}
	if err := s.fetch(ctx, "GET", issuer+"/.well-known/openid-configuration", nil, nil, &e); err != nil {
		return e, err
	}
	if strings.TrimRight(e.Issuer, "/") != issuer || !secure(e.Authorization) || !secure(e.Token) {
		return e, errors.New("its settings do not match its address")
	}
	return e, nil
}

func (s *service) fetch(ctx context.Context, method, address string, header http.Header, form url.Values, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("it answered %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}

func baseURL(r *http.Request) string {
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

// plexClient identifies this server to Plex.
func (s *service) plexClient(ctx context.Context) (string, http.Header, error) {
	id, err := settings.Get(ctx, s.DB, "signin.plexClient", "")
	if err != nil {
		return "", nil, err
	}
	if id == "" {
		id = random(18)
		if err := settings.Set(ctx, s.DB, "signin.plexClient", id); err != nil {
			return "", nil, err
		}
	}
	h := http.Header{}
	h.Set("X-Plex-Client-Identifier", id)
	h.Set("X-Plex-Product", "Video Plus")
	return id, h, nil
}

// begin remembers who is signing in and returns where to send the browser. user
// is set when a signed-in person links an account.
func (s *service) begin(w http.ResponseWriter, r *http.Request, user int64) (string, error) {
	c, err := s.config(r.Context())
	if err != nil {
		return "", err
	}
	source, state := r.PathValue("source"), random(24)
	back := baseURL(r) + "/api/signin/" + source + "/callback"
	p := pending{user: user}
	var to string
	switch {
	case source == "openid" && c.Issuer != "":
		e, err := s.discover(r.Context(), c.Issuer)
		if err != nil {
			return "", httpx.Unavailable("The sign-in service cannot be reached: %v.", err)
		}
		p.value, p.nonce = random(32), random(24) // PKCE verifier and nonce
		sum := sha256.Sum256([]byte(p.value))
		q := url.Values{"response_type": {"code"}, "client_id": {c.ClientID}, "redirect_uri": {back}, "scope": {"openid profile email"},
			"state": {state}, "nonce": {p.nonce}, "code_challenge": {b64.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
		sep := "?"
		if strings.Contains(e.Authorization, "?") {
			sep = "&"
		}
		to = e.Authorization + sep + q.Encode()
	case source == plexSource && c.Plex:
		id, header, err := s.plexClient(r.Context())
		if err != nil {
			return "", err
		}
		var pin struct {
			ID   int64  `json:"id"`
			Code string `json:"code"`
		}
		if err := s.fetch(r.Context(), "POST", s.plex+"/api/v2/pins?strong=true", header, nil, &pin); err != nil {
			return "", httpx.Unavailable("Plex cannot be reached: %v.", err)
		}
		p.value = strconv.FormatInt(pin.ID, 10)
		to = "https://app.plex.tv/auth#?" + url.Values{"clientID": {id}, "code": {pin.Code}, "forwardUrl": {back + "?state=" + state}, "context[device][product]": {"Video Plus"}}.Encode()
	default:
		return "", httpx.NotFound("That way of signing in is off.")
	}
	if err := s.put(source+":"+state, p); err != nil {
		return "", err
	}
	// Ties the answer to the browser that asked.
	http.SetCookie(w, &http.Cookie{Name: stateName, Value: state, Path: "/api/signin/", MaxAge: int(waitFor / time.Second), HttpOnly: true,
		Secure: strings.HasPrefix(back, "https:"), SameSite: http.SameSiteLaxMode})
	return to, nil
}

func (s *service) handleStart(w http.ResponseWriter, r *http.Request) error {
	to, err := s.begin(w, r, 0)
	if err != nil {
		return err
	}
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}

func (s *service) handleLink(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	if u.SessionID() == 0 {
		return httpx.Forbidden("Sign in with your own account to link another.")
	}
	to, err := s.begin(w, r, u.ID)
	if err != nil {
		return err
	}
	return httpx.JSON(w, Start{URL: to})
}

// handleCallback finishes in the browser, so problems go back to a page.
func (s *service) handleCallback(w http.ResponseWriter, r *http.Request) error {
	to := "/"
	if err := s.finish(w, r, &to); err != nil {
		var e *httpx.Error
		if !errors.As(err, &e) {
			s.Log.Error("outside sign-in failed", "error", err)
			e = &httpx.Error{Message: "Signing in did not work. Try again."}
		}
		to = "/?signin=" + url.QueryEscape(e.Message)
	}
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}

func (s *service) finish(w http.ResponseWriter, r *http.Request, to *string) error {
	ctx, source, state := r.Context(), r.PathValue("source"), r.URL.Query().Get("state")
	c, err := s.config(ctx)
	if err != nil {
		return err
	}
	cookie, err := r.Cookie(stateName)
	if err != nil || state == "" || cookie.Value != state {
		return httpx.BadRequest("That sign-in was started in another browser, or took too long.")
	}
	p, ok := s.take(source + ":" + state)
	if !ok {
		return httpx.BadRequest("That took too long. Try again.")
	}
	var provider, subject, label string
	switch source {
	case "openid":
		provider = c.Issuer
		subject, label, err = s.openID(r, c, p)
	case plexSource:
		if !c.Plex {
			return httpx.NotFound("That way of signing in is off.")
		}
		provider = plexSource
		subject, label, err = s.plexUser(ctx, p.value)
	default:
		return httpx.NotFound("That way of signing in is off.")
	}
	if err != nil {
		return err
	}
	if p.user != 0 {
		res, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO signin_identities (provider, subject, user_id, label) VALUES (?, ?, ?, ?)`, provider, subject, p.user, label)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return httpx.Conflict("That account is already linked to someone.")
		}
		*to = "/signin"
		return nil
	}
	var user int64
	err = s.DB.QueryRowContext(ctx, `SELECT user_id FROM signin_identities WHERE provider = ? AND subject = ?`, provider, subject).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) {
		if source != "openid" || !c.Create {
			return httpx.Forbidden("No account is linked to %s. Sign in with your password, then link it.", label)
		}
		user, err = s.create(ctx, provider, subject, label)
	}
	if err != nil {
		return err
	}
	_, err = s.Auth.StartSession(w, r, user, "")
	return err
}

// create makes a member account for someone new. It never takes over an account
// that has the same name.
func (s *service) create(ctx context.Context, provider, subject, label string) (int64, error) {
	name := []rune(label)
	name = name[:min(len(name), 60)]
	for i := 1; i < 20; i++ {
		try := string(name)
		if i > 1 {
			try += " " + strconv.Itoa(i)
		}
		u, err := s.Auth.Create(ctx, auth.UserInput{Name: try, Password: random(32), Role: auth.RoleMember, AllLibraries: true})
		var e *httpx.Error
		if errors.As(err, &e) && e.Status == http.StatusConflict {
			continue
		}
		if err != nil {
			return 0, err
		}
		_, err = s.DB.ExecContext(ctx, `INSERT INTO signin_identities (provider, subject, user_id, label) VALUES (?, ?, ?, ?)`, provider, subject, u.ID, label)
		return u.ID, err
	}
	return 0, httpx.Conflict("Too many accounts are already called %s.", label)
}

type claims struct {
	Issuer   string          `json:"iss"`
	Subject  string          `json:"sub"`
	Audience json.RawMessage `json:"aud"`
	Expires  int64           `json:"exp"`
	Nonce    string          `json:"nonce"`
	Name     string          `json:"preferred_username"`
	Full     string          `json:"name"`
	Email    string          `json:"email"`
}

// openID trades the code for an ID token. The token comes straight from the
// service over TLS, which OpenID Connect accepts in place of its signature
// (Core 3.1.3.7), so its claims are what is checked.
func (s *service) openID(r *http.Request, c Config, p pending) (string, string, error) {
	code := r.URL.Query().Get("code")
	if code == "" {
		return "", "", httpx.BadRequest("The sign-in service did not let you in.")
	}
	e, err := s.discover(r.Context(), c.Issuer)
	if err != nil {
		return "", "", err
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {baseURL(r) + "/api/signin/openid/callback"},
		"client_id": {c.ClientID}, "code_verifier": {p.value}}
	if c.ClientSecret != "" {
		form.Set("client_secret", c.ClientSecret)
	}
	if err := s.fetch(r.Context(), "POST", e.Token, nil, form, &tok); err != nil {
		return "", "", err
	}
	parts := strings.Split(tok.IDToken, ".")
	if len(parts) != 3 {
		return "", "", errors.New("the service sent no ID token")
	}
	raw, err := b64.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", "", err
	}
	var id claims
	if err := json.Unmarshal(raw, &id); err != nil {
		return "", "", err
	}
	var audience []string
	if json.Unmarshal(id.Audience, &audience) != nil {
		var one string
		if err := json.Unmarshal(id.Audience, &one); err != nil {
			return "", "", err
		}
		audience = []string{one}
	}
	if strings.TrimRight(id.Issuer, "/") != c.Issuer || !slices.Contains(audience, c.ClientID) || id.Expires < time.Now().Unix() || id.Nonce != p.nonce || id.Subject == "" {
		return "", "", errors.New("the ID token is not meant for this sign-in")
	}
	for _, label := range []string{id.Name, id.Full, id.Email, id.Subject} {
		if label = strings.TrimSpace(label); label != "" {
			return id.Subject, label, nil
		}
	}
	return id.Subject, "account", nil
}

func (s *service) plexUser(ctx context.Context, pin string) (string, string, error) {
	_, header, err := s.plexClient(ctx)
	if err != nil {
		return "", "", err
	}
	var got struct {
		Token string `json:"authToken"`
	}
	if err := s.fetch(ctx, "GET", s.plex+"/api/v2/pins/"+url.PathEscape(pin), header, nil, &got); err != nil {
		return "", "", err
	}
	if got.Token == "" {
		return "", "", httpx.BadRequest("Plex did not let you in.")
	}
	header.Set("X-Plex-Token", got.Token)
	var user struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	if err := s.fetch(ctx, "GET", s.plex+"/api/v2/user", header, nil, &user); err != nil {
		return "", "", err
	}
	if user.ID == 0 {
		return "", "", errors.New("plex sent no account")
	}
	return strconv.FormatInt(user.ID, 10), user.Username, nil
}

func (s *service) handleUnlink(w http.ResponseWriter, r *http.Request) error {
	var in Linked
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM signin_identities WHERE provider = ? AND subject = ? AND user_id = ?`, in.Provider, in.Subject, auth.From(r.Context()).ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func strconvID(id int64) string { return strconv.FormatInt(id, 10) }
