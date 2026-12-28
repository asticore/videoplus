// Package signin adds easier and outside ways to sign in: a code for TVs, PINs
// to switch profiles, passkeys, OpenID Connect and Plex.
package signin

import (
	"crypto/rand"
	"embed"
	"encoding/base64"
	"io/fs"
	"net/http"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module adds ways to sign in besides a name and password.
var Module = module.Module{
	ID:          "signin",
	Name:        "Easier sign-in",
	Description: "Passkeys, TV codes, profile PINs, and signing in with Plex or another service.",
	Default:     true,
	Migrations:  sub(),
	Init: func(d module.Deps) (module.Parts, error) {
		s := &service{Deps: d, waiting: map[string]pending{}, client: &http.Client{Timeout: 20 * time.Second}, plex: "https://plex.tv"}
		return module.Parts{Routes: s.routes()}, nil
	},
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

type service struct {
	module.Deps
	client *http.Client
	plex   string

	mu      sync.Mutex
	waiting map[string]pending // sign-ins that are half done
}

// pending is something started that must be finished within a few minutes.
type pending struct {
	until time.Time
	user  int64  // who approved it, or who is linking
	value string // depends on the kind
	nonce string
}

const (
	waitFor    = 10 * time.Minute
	maxWaiting = 1000 // anyone can start a sign-in, so memory is bounded
)

func (s *service) put(key string, p pending) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.waiting {
		if time.Now().After(v.until) {
			delete(s.waiting, k)
		}
	}
	if _, ok := s.waiting[key]; !ok && len(s.waiting) >= maxWaiting {
		return httpx.TooMany("Too many sign-ins are waiting. Try again in a few minutes.")
	}
	if p.until.IsZero() {
		p.until = time.Now().Add(waitFor)
	}
	s.waiting[key] = p
	return nil
}

func (s *service) peek(key string) (pending, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.waiting[key]
	return p, ok && time.Now().Before(p.until)
}

// take returns an entry once.
func (s *service) take(key string) (pending, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.waiting[key]
	delete(s.waiting, key)
	return p, ok && time.Now().Before(p.until)
}

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *service) routes() []httpx.Route {
	r := []httpx.Route{
		{Method: "GET", Path: "/api/signin/options", Summary: "Ways to sign in that this server offers", Resp: Options{}, Handle: s.handleOptions},
		{Method: "GET", Path: "/api/signin/me", Access: httpx.User, Summary: "Your PIN, passkeys and linked accounts", Resp: Mine{}, Handle: s.handleMine},

		{Method: "POST", Path: "/api/signin/code", Summary: "Ask for a code to sign this device in", Resp: CodeStart{}, Handle: s.handleCodeStart},
		{Method: "POST", Path: "/api/signin/code/poll", Summary: "Whether the code was approved yet", Req: CodePoll{}, Handle: s.handleCodePoll},
		{Method: "POST", Path: "/api/signin/code/approve", Access: httpx.User, Summary: "Sign a device in as you with the code it shows", Req: CodeApprove{}, Handle: s.handleCodeApprove},

		{Method: "PUT", Path: "/api/signin/pin", Access: httpx.User, Summary: "Set or, with an empty PIN, remove your profile PIN", Req: PINInput{}, Handle: s.handleSetPIN},
		{Method: "GET", Path: "/api/signin/profiles", Access: httpx.User, Summary: "Profiles you can switch to with a PIN", Resp: []Profile{}, Handle: s.handleProfiles},
		{Method: "POST", Path: "/api/signin/switch", Access: httpx.User, Summary: "Switch this device to another profile", Req: SwitchInput{}, Handle: s.handleSwitch},
	}
	return append(append(r, s.passkeyRoutes()...), s.outsideRoutes()...)
}
