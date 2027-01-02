// Package voice lets a smart speaker or a home automation system play, pause
// and stop what is on a screen that has Video Plus open.
//
// A screen listens on a stream of commands. A command arrives with the voice
// key of one account, from an Alexa skill or from anything that can send a web
// request, and goes to that account's screens only.
package voice

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module registers voice control.
var Module = module.Module{
	ID:          "voice",
	Name:        "Voice control",
	Description: "Play, pause and stop with Alexa, home automation or your own shortcuts.",
	Default:     true,
	Migrations:  sub(),
	Init: func(d module.Deps) (module.Parts, error) {
		s := &service{Deps: d, screens: map[int64][]*screen{}, certs: map[string]*x509.Certificate{}, fetch: fetchCerts}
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

// keyPrefix tells a voice key apart from other keys.
const keyPrefix = "vpv_"

type service struct {
	module.Deps

	mu      sync.Mutex
	screens map[int64][]*screen // per account, the latest last
	certs   map[string]*x509.Certificate

	// Tests change these.
	fetch func(url string) ([]byte, error)
	roots *x509.CertPool
}

// Key is a new voice key. It is shown once.
type Key struct {
	Key string `json:"key"`
}

// State is what the voice settings page shows.
type State struct {
	HasKey  bool     `json:"hasKey"`
	Screens []string `json:"screens"` // names of the screens that are listening
}

// CommandInput is one thing to do.
type CommandInput struct {
	Action string `json:"action"` // play, pause, resume or stop
	Title  string `json:"title"`  // what to play
	Screen string `json:"screen"` // empty for the one that started listening last
}

// Result says what happened, in words a speaker can read out.
type Result struct {
	Spoken string `json:"spoken"`
	ItemID int64  `json:"itemId"`
}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/voice/state", Access: httpx.User, Summary: "Your voice key and the screens that are listening", Resp: State{}, Handle: s.handleState},
		{Method: "POST", Path: "/api/voice/key", Access: httpx.User, Summary: "Make a new voice key, replacing the old one", Resp: Key{}, Handle: s.handleNewKey},
		{Method: "DELETE", Path: "/api/voice/key", Access: httpx.User, Summary: "Remove your voice key", Handle: s.handleDeleteKey},
		{Method: "GET", Path: "/api/voice/listen", Access: httpx.User, Summary: "Voice commands for this screen, as server-sent events", Handle: s.handleListen},
		{Method: "GET", Path: "/api/voice/find", Access: httpx.User, Summary: "What a spoken title would play", Resp: Result{}, Handle: s.handleFind},
		{Method: "POST", Path: "/api/voice/command", Summary: "Play, pause, resume or stop, with a voice key as the bearer token", Req: CommandInput{}, Resp: Result{}, Handle: s.handleCommand},
		{Method: "POST", Path: "/api/voice/alexa/{key}", Summary: "The address of your Alexa skill", Handle: s.handleAlexa},
	}
}

func hash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

// owner finds the account of a voice key.
func (s *service) owner(r *http.Request, key string) (auth.User, error) {
	bad := httpx.Unauthorized("That voice key is not valid.")
	if !strings.HasPrefix(key, keyPrefix) {
		return auth.User{}, bad
	}
	var id int64
	err := s.DB.QueryRowContext(r.Context(), `SELECT user_id FROM voice_keys WHERE key_hash = ?`, hash(key)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.User{}, bad
	}
	if err != nil {
		return auth.User{}, err
	}
	u, err := auth.Load(r.Context(), s.DB, id)
	if err == nil && u.Blocked("voice") {
		err = httpx.Forbidden("Voice control is switched off for your account.")
	}
	return u, err
}

func (s *service) handleState(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	st := State{Screens: []string{}}
	if err := s.DB.QueryRowContext(r.Context(), `SELECT count(*) > 0 FROM voice_keys WHERE user_id = ?`, u.ID).Scan(&st.HasKey); err != nil {
		return err
	}
	s.mu.Lock()
	for _, c := range s.screens[u.ID] {
		st.Screens = append(st.Screens, c.name)
	}
	s.mu.Unlock()
	return httpx.JSON(w, st)
}

func (s *service) handleNewKey(w http.ResponseWriter, r *http.Request) error {
	raw := make([]byte, 24)
	rand.Read(raw)
	key := keyPrefix + hex.EncodeToString(raw)
	if _, err := s.DB.ExecContext(r.Context(), `INSERT INTO voice_keys (user_id, key_hash) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET key_hash = excluded.key_hash`, auth.From(r.Context()).ID, hash(key)); err != nil {
		return err
	}
	return httpx.JSON(w, Key{key})
}

func (s *service) handleDeleteKey(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM voice_keys WHERE user_id = ?`, auth.From(r.Context()).ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleCommand(w http.ResponseWriter, r *http.Request) error {
	key := r.Header.Get("X-Api-Key")
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		key = h[7:]
	}
	u, err := s.owner(r, key)
	if err != nil {
		return err
	}
	var in CommandInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	res, err := s.run(r.Context(), u, in)
	if err != nil {
		return err
	}
	return httpx.JSON(w, res)
}

func (s *service) handleFind(w http.ResponseWriter, r *http.Request) error {
	item, _, err := s.find(r.Context(), auth.From(r.Context()), r.URL.Query().Get("title"))
	if err != nil {
		return err
	}
	if item == 0 {
		return httpx.NotFound("Nothing in your libraries has that title.")
	}
	return httpx.JSON(w, Result{ItemID: item})
}

// notify tells the account's own phones and browsers what to tap.
func (s *service) notify(u auth.User, name string, item int64) {
	s.Hub.Publish(events.Event{Type: "voice.asked", Audience: events.Private,
		Data: events.Notice{Title: "Tap to play", Body: name, URL: watchPath(item), User: u.ID}})
}

const ping = 25 * time.Second
