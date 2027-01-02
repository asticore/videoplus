package signin_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	_ "github.com/asticore/videoplus/internal/all"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
	"github.com/asticore/videoplus/internal/signin"
)

type browser struct {
	t    *testing.T
	url  string
	http *http.Client
}

func (b *browser) do(method, path string, body any, want int, out any) {
	b.t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(method, b.url+path, bytes.NewReader(raw))
	if err != nil {
		b.t.Fatal(err)
	}
	res, err := b.http.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		b.t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, want, got)
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			b.t.Fatalf("%s %s: %v: %s", method, path, err, got)
		}
	}
}

func visitor(t *testing.T, address string) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t, address, &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func start(t *testing.T) (*browser, string) {
	t.Helper()
	s, err := server.New(t.Context(), config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(io.Discard, nil)), module.All())
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(s.Handler())
	t.Cleanup(func() { web.Close(); s.Close() })
	admin := visitor(t, web.URL)
	admin.do("POST", "/api/setup", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, nil)
	admin.do("POST", "/api/users", auth.UserInput{Name: "Kid", Email: "kid@example.com", Password: "password2", Role: auth.RoleChild}, 201, nil)
	return admin, web.URL
}

func TestCodeAndPIN(t *testing.T) {
	admin, address := start(t)
	tv := visitor(t, address)
	var code signin.CodeStart
	tv.do("POST", "/api/signin/code", nil, 200, &code)
	tv.do("POST", "/api/signin/code/poll", signin.CodePoll{Secret: code.Secret}, 204, nil)
	admin.do("POST", "/api/signin/code/approve", signin.CodeApprove{Code: strings.ToLower(code.Code)}, 204, nil)
	tv.do("POST", "/api/signin/code/poll", signin.CodePoll{Secret: code.Secret}, 200, nil)
	tv.do("GET", "/api/me", nil, 200, nil)
	tv.do("POST", "/api/signin/code/poll", signin.CodePoll{Secret: code.Secret}, 404, nil)

	admin.do("PUT", "/api/signin/pin", signin.PINInput{PIN: "1234", Password: "password1"}, 400, nil) // admins cannot
	kid := visitor(t, address)
	kid.do("POST", "/api/auth/login", auth.Credentials{Name: "Kid", Password: "password2"}, 200, nil)
	kid.do("PUT", "/api/signin/pin", signin.PINInput{PIN: "4321", Password: "password2"}, 204, nil)
	tv.do("POST", "/api/signin/switch", signin.SwitchInput{UserID: 2, PIN: "0000"}, 400, nil)
	tv.do("POST", "/api/signin/switch", signin.SwitchInput{UserID: 2, PIN: "4321"}, 200, nil)
	var me auth.User
	tv.do("GET", "/api/me", nil, 200, &me)
	if me.Name != "Kid" {
		t.Fatalf("switched to %q", me.Name)
	}
}

// A passkey made the way a browser and authenticator would.
func TestPasskey(t *testing.T) {
	admin, address := start(t)
	u, _ := url.Parse(address)
	b64 := base64.RawURLEncoding.EncodeToString
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	answer := func(kind, challenge, origin string, counter byte) signin.Credential {
		client, _ := json.Marshal(map[string]string{"type": kind, "challenge": challenge, "origin": origin})
		rp := sha256.Sum256([]byte(u.Hostname()))
		data := append(rp[:], 5, 0, 0, 0, counter)
		ch := sha256.Sum256(client)
		sum := sha256.Sum256(append(append([]byte{}, data...), ch[:]...))
		sig, _ := ecdsa.SignASN1(rand.Reader, key, sum[:])
		return signin.Credential{ID: "abc", ClientDataJSON: b64(client), AuthenticatorData: b64(data), PublicKey: b64(der), Signature: b64(sig)}
	}
	var c signin.Challenge
	admin.do("POST", "/api/signin/passkeys/new", nil, 200, &c)
	admin.do("POST", "/api/signin/passkeys", answer("webauthn.create", c.Challenge, address, 1), 204, nil)

	v := visitor(t, address)
	v.do("POST", "/api/signin/passkeys/challenge", nil, 200, &c)
	v.do("POST", "/api/signin/passkeys/login", answer("webauthn.get", c.Challenge, "http://evil.example", 2), 401, nil)
	good := answer("webauthn.get", c.Challenge, address, 2)
	v.do("POST", "/api/signin/passkeys/login", good, 200, nil)
	v.do("POST", "/api/signin/passkeys/login", good, 401, nil) // a challenge works once
	v.do("GET", "/api/me", nil, 200, nil)
}

// A pretend OpenID provider.
func TestOpenID(t *testing.T) {
	admin, address := start(t)
	var issuer, nonce string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "authorization_endpoint": issuer + "/auth", "token_endpoint": issuer + "/token"})
		case "/token":
			claims, _ := json.Marshal(map[string]any{"iss": issuer, "sub": "42", "aud": "vp", "exp": time.Now().Add(time.Hour).Unix(), "nonce": nonce, "preferred_username": "Kid"})
			json.NewEncoder(w).Encode(map[string]string{"id_token": "x." + base64.RawURLEncoding.EncodeToString(claims) + ".y"})
		}
	}))
	defer provider.Close()
	issuer = provider.URL
	admin.do("PUT", "/api/signin/config", signin.Config{Issuer: issuer, ClientID: "vp", Create: true}, 204, nil)

	v := visitor(t, address)
	follow := func(path string) *http.Response {
		res, err := v.http.Get(address + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	to, err := follow("/api/signin/openid/start").Location()
	if err != nil {
		t.Fatal(err)
	}
	state := to.Query().Get("state")
	nonce = to.Query().Get("nonce")
	if got := follow("/api/signin/openid/callback?code=1&state=" + state).Header.Get("Location"); got != "/" {
		t.Fatalf("sent to %q", got)
	}
	var me auth.User
	v.do("GET", "/api/me", nil, 200, &me)
	// The name is taken by a local account, which must not be handed over.
	if me.Name != "Kid 2" || me.Role != auth.RoleMember {
		t.Fatalf("signed in as %+v", me)
	}
}
