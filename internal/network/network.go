// Package network lets one account work on many servers without a central
// service: profiles that follow a person, access files, linked servers and
// watch history.
//
// Nothing here runs on a timer, except to try a copy again that someone asked
// for. Servers talk when a person does something, so an idle server stays idle.
package network

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/settings"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module is the accounts that follow people between servers.
var Module = module.Module{
	ID:          "network",
	Name:        "Accounts across servers",
	Description: "One account on every server you use, access files, linked servers and shared watch history.",
	Default:     true,
	Migrations:  sub(),
	Init: func(d module.Deps) (module.Parts, error) {
		stay := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		// Files take long, but the first byte does not.
		patient := http.DefaultTransport.(*http.Transport).Clone()
		patient.ResponseHeaderTimeout = time.Minute
		s := &service{Deps: d, codes: map[string]restore{}, pulled: map[int64]time.Time{}, work: make(chan int64, 64),
			client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: stay}, files: &http.Client{Transport: patient, CheckRedirect: stay},
			sending: map[string]bool{}, wake: make(chan struct{}, 1), retry: make(chan struct{}, 1)}
		s.watched = make(chan struct{}, 1)
		d.Auth.Hooks.Removing = s.removing
		d.Library.OnProgress = s.played
		d.Auth.Hooks.PasswordChanged = s.passwordChanged
		d.Auth.Hooks.CheckPassword = s.checkNew
		d.Auth.Hooks.EmailChanged = s.emailChanged
		d.Auth.Hooks.TwoStepChanged = s.twoStepChanged
		d.Auth.Hooks.Seen = func(id int64) {
			select {
			case s.work <- id:
			default: // it will be seen again
			}
		}
		return module.Parts{Routes: s.routes(), Run: s.run}, nil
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
	files  *http.Client // has no time limit
	work   chan int64   // accounts in use, or 0 when the address may have changed

	mu     sync.Mutex // guards codes, pulled and identity
	codes  map[string]restore
	pulled map[int64]time.Time
	key    ed25519.PrivateKey

	wake    chan struct{}   // there may be something to copy
	retry   chan struct{}   // an account change is waiting
	watched chan struct{}   // a place changed
	sending map[string]bool // linked servers that are fetching a file, guarded by mu
	copying int64           // the copy being fetched, guarded by mu
	cancel  func()          // stops it

	write sync.Mutex // one change to profiles or the server record at a time
}

// run waits for something to happen. It does no work on its own.
func (s *service) run(ctx context.Context) error {
	changes, stop := s.Hub.Subscribe()
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { s.copyAll(ctx) })
	var again, soon <-chan time.Time
	// flush sends whatever waits for another server.
	flush := func() error {
		changes, err1 := s.resend(ctx)
		history, err2 := s.push(ctx)
		if changes || history {
			again = time.After(RetryEvery)
		}
		return errors.Join(err1, err2)
	}
	if err := flush(); err != nil {
		s.Log.Debug("could not send waiting changes", "error", err)
	}
	for {
		var err error
		select {
		case <-ctx.Done():
			return nil
		case <-s.retry:
			if again == nil {
				again = time.After(RetryEvery)
			}
		case <-again:
			again = nil
			err = flush()
		case <-s.watched:
			if soon == nil {
				soon = time.After(PushAfter)
			}
		case <-soon:
			soon = nil
			err = flush()
		case e := <-changes:
			if e.Type == "computers.changed" {
				err = s.announce(ctx)
			}
		case id := <-s.work:
			if s.due(id) {
				err = errors.Join(s.announce(ctx), s.pull(ctx, id))
				s.played() // for places changed by something that does not say so
			}
		}
		if err != nil && ctx.Err() == nil {
			s.Log.Debug("could not reach another server", "error", err)
		}
	}
}

func (s *service) due(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.pulled[id]) < 10*time.Minute {
		return false
	}
	s.pulled[id] = time.Now()
	return true
}

// identity is this server's key pair, made the first time it is needed.
func (s *service) identity(ctx context.Context) (ed25519.PrivateKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != nil {
		return s.key, nil
	}
	seed, err := settings.Get(ctx, s.DB, "network.key", []byte(nil))
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		seed = make([]byte, ed25519.SeedSize)
		rand.Read(seed)
		if err := settings.Set(ctx, s.DB, "network.key", seed); err != nil {
			return nil, err
		}
	}
	s.key = ed25519.NewKeyFromSeed(seed)
	return s.key, nil
}

// record is this server's signed description. seen is the address a person is
// using now, for a server that has no public address. The number goes up
// whenever the addresses change.
func (s *service) record(ctx context.Context, seen string) (Signed, bool, error) {
	key, err := s.identity(ctx)
	if err != nil {
		return Signed{}, false, err
	}
	s.write.Lock()
	defer s.write.Unlock()
	type kept struct {
		Public, Local, Name string
		Seq                 int64
	}
	old, err := settings.Get(ctx, s.DB, "network.record", kept{})
	if err != nil {
		return Signed{}, false, err
	}
	now := old
	if now.Public, err = settings.Get(ctx, s.DB, settings.PublicURL, ""); err != nil {
		return Signed{}, false, err
	}
	if seen != "" && seen != now.Public && safeURL(seen) && !strings.Contains(seen, "//localhost") {
		now.Local = seen
	}
	if now.Name == "" {
		if now.Name, _ = os.Hostname(); now.Name == "" {
			now.Name = "Video Plus"
		}
	}
	changed := now != old
	if changed {
		now.Seq = max(old.Seq+1, db.Now())
		if err := settings.Set(ctx, s.DB, "network.record", now); err != nil {
			return Signed{}, false, err
		}
	}
	pub := key.Public().(ed25519.PublicKey)
	urls := slices.DeleteFunc([]string{now.Public, now.Local}, func(u string) bool { return u == "" })
	return sign(key, "server", Server{ID: idOf(pub), Key: pub, Name: now.Name, URLs: urls, Seq: now.Seq}), changed, nil
}

func (s *service) me(ctx context.Context) (string, error) {
	key, err := s.identity(ctx)
	if err != nil {
		return "", err
	}
	return idOf(key.Public().(ed25519.PublicKey)), nil
}

// remember keeps the newest record of another server.
func (s *service) remember(ctx context.Context, m Signed, linked bool) (Server, error) {
	v, err := server(m)
	if err != nil {
		return v, err
	}
	if me, err := s.me(ctx); err != nil || v.ID == me {
		return v, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return v, err
	}
	s.write.Lock()
	defer s.write.Unlock()
	if old, _, err := s.known(ctx, v.ID); err == nil && old.Seq > v.Seq {
		raw = nil
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO network_servers (id, record, linked) VALUES (?1, coalesce(?2, ''), ?3)
		ON CONFLICT (id) DO UPDATE SET record = coalesce(?2, record), linked = max(linked, ?3)`, v.ID, nullable(raw), linked)
	return v, err
}

func nullable(b []byte) any {
	if b == nil {
		return nil
	}
	return string(b)
}

func (s *service) known(ctx context.Context, id string) (Server, bool, error) {
	var raw string
	var linked bool
	if err := s.DB.QueryRowContext(ctx, `SELECT record, linked FROM network_servers WHERE id = ?`, id).Scan(&raw, &linked); err != nil {
		return Server{}, false, err
	}
	var m Signed
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return Server{}, false, err
	}
	v, err := server(m)
	return v, linked, err
}

// call posts to the first address of a server that answers.
func (s *service) call(ctx context.Context, to Server, path string, in, out any) error {
	res, err := s.open(ctx, s.client, to, path, in)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil || out == nil || len(data) == 0 {
		return err
	}
	return json.Unmarshal(data, out)
}

// open is call for an answer that the caller reads and closes.
func (s *service) open(ctx context.Context, client *http.Client, to Server, path string, in any) (*http.Response, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	last := error(httpx.Unavailable("That server has no address that can be used."))
	for _, base := range to.URLs {
		if !safeURL(base) {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(base, "/")+"/api/network/"+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			var op *net.OpError
			last = httpx.Unavailable("%s cannot be reached. Check that it is on, and try again.", to.Name)
			if errors.As(err, &op) || ctx.Err() == nil {
				continue
			}
			return nil, last
		}
		if res.StatusCode < 300 {
			return res, nil
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		var e struct{ Error string }
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			e.Error = res.Status
		}
		switch {
		case res.StatusCode == http.StatusTooManyRequests:
			return nil, httpx.TooMany("%s said: %.300s", to.Name, e.Error)
		case res.StatusCode >= 502 && res.StatusCode <= 504:
			return nil, httpx.Unavailable("%s said: %.300s", to.Name, e.Error)
		}
		return nil, httpx.BadRequest("%s said: %.300s", to.Name, e.Error)
	}
	return nil, last
}

// announce tells every known server when this one's address changed.
func (s *service) announce(ctx context.Context) error {
	m, changed, err := s.record(ctx, "")
	if err != nil || !changed {
		return err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM network_servers`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		to, _, err := s.known(ctx, id)
		if err == nil {
			err = s.call(ctx, to, "peer/record", m, nil)
		}
		if err != nil {
			// It learns the address the next time this server asks it something.
			s.Log.Debug("could not tell a server the new address", "error", err)
		}
	}
	return nil
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// profileOf finds the profile of an account here.
func (s *service) profileOf(ctx context.Context, user int64) (Profile, Signed, error) {
	return s.read(ctx, `SELECT doc FROM network_profiles WHERE user_id = ?`, user)
}

func (s *service) read(ctx context.Context, query string, arg any) (Profile, Signed, error) {
	var raw string
	var m Signed
	if err := s.DB.QueryRowContext(ctx, query, arg).Scan(&raw); err != nil {
		return Profile{}, m, err
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return Profile{}, m, err
	}
	p, err := profile(m)
	return p, m, err
}

func noRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
