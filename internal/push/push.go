// Package push sends notifications to the browsers and installed web apps that
// asked for them.
package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/settings"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module sends notifications.
var Module = module.Module{
	ID:          "push",
	Name:        "Notifications",
	Description: "Tell phones and computers about new titles and problems.",
	Default:     true,
	Migrations:  sub(),
	Init:        initModule,
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

type service struct {
	db     *sql.DB
	log    *slog.Logger
	hub    *events.Hub
	jobs   *jobs.Queue
	client *http.Client
	key    *ecdsa.PrivateKey
}

// Key is the server's public key, which a browser needs to subscribe.
type Key struct {
	Key string `json:"key"`
}

// Subscription is what a browser's push manager hands out.
type Subscription struct {
	Endpoint  string `json:"endpoint"`
	P256dh    string `json:"p256dh"`
	Auth      string `json:"auth"`
	NewTitles bool   `json:"newTitles"`
	Problems  bool   `json:"problems"` // only sent to admins
}

// Device says what the signed-in device receives.
type Device struct {
	Subscribed bool   `json:"subscribed"`
	Endpoint   string `json:"endpoint"`
	NewTitles  bool   `json:"newTitles"`
	Problems   bool   `json:"problems"`
}

type message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
}

type send struct {
	Session int64   `json:"session"`
	Message message `json:"message"`
}

func initModule(d module.Deps) (module.Parts, error) {
	s := &service{db: d.DB, log: d.Log, hub: d.Hub, jobs: d.Jobs, client: newClient()}
	var err error
	if s.key, err = loadKey(context.Background(), d.DB); err != nil {
		return module.Parts{}, err
	}
	return module.Parts{
		Jobs:   map[string]jobs.Handler{"push.send": {MaxAttempts: 3, Run: s.send}},
		Routes: s.routes(),
		Run:    s.run,
	}, nil
}

// loadKey makes the server's key pair the first time.
func loadKey(ctx context.Context, conn *sql.DB) (*ecdsa.PrivateKey, error) {
	var raw []byte
	err := conn.QueryRowContext(ctx, `SELECT private FROM push_keys WHERE id = 1`).Scan(&raw)
	if err == nil {
		return ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	if raw, err = key.Bytes(); err != nil {
		return nil, err
	}
	_, err = conn.ExecContext(ctx, `INSERT INTO push_keys (id, private) VALUES (1, ?)`, raw)
	return key, err
}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/push/key", Access: httpx.User, Summary: "Public key for subscribing to notifications", Resp: Key{}, Handle: s.handleKey},
		{Method: "GET", Path: "/api/push/device", Access: httpx.User, Summary: "What this device is told about", Resp: Device{}, Handle: s.handleDevice},
		{Method: "PUT", Path: "/api/push/device", Access: httpx.User, Summary: "Send notifications to this device", Req: Subscription{}, Handle: s.handleSubscribe},
		{Method: "DELETE", Path: "/api/push/device", Access: httpx.User, Summary: "Stop notifications on this device", Handle: s.handleUnsubscribe},
		{Method: "POST", Path: "/api/push/test", Access: httpx.User, Summary: "Send this device a test notification", Handle: s.handleTest},
	}
}

func session(r *http.Request) (int64, error) {
	if id := auth.From(r.Context()).SessionID(); id != 0 {
		return id, nil
	}
	return 0, httpx.BadRequest("Sign in on the device that should get notifications.")
}

func (s *service) handleKey(w http.ResponseWriter, _ *http.Request) error {
	pub, err := s.key.PublicKey.Bytes()
	if err != nil {
		return err
	}
	return httpx.JSON(w, Key{b64.EncodeToString(pub)})
}

func (s *service) handleDevice(w http.ResponseWriter, r *http.Request) error {
	id, err := session(r)
	if err != nil {
		return err
	}
	d := Device{Subscribed: true}
	err = s.db.QueryRowContext(r.Context(), `SELECT endpoint, new_titles, problems FROM push_subscriptions WHERE session_id = ?`, id).
		Scan(&d.Endpoint, &d.NewTitles, &d.Problems)
	if errors.Is(err, sql.ErrNoRows) {
		d, err = Device{}, nil
	}
	if err != nil {
		return err
	}
	return httpx.JSON(w, d)
}

func (s *service) handleSubscribe(w http.ResponseWriter, r *http.Request) error {
	id, err := session(r)
	if err != nil {
		return err
	}
	var in Subscription
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u, err := url.Parse(in.Endpoint)
	key, keyErr := decode(in.P256dh)
	secret, secretErr := decode(in.Auth)
	if err != nil || u.Scheme != "https" || u.Host == "" || len(in.Endpoint) > 2000 ||
		keyErr != nil || len(key) != 65 || secretErr != nil || len(secret) != 16 {
		return httpx.BadRequest("That is not a push subscription.")
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The same browser signing in again keeps its endpoint under a new session.
	if _, err := tx.ExecContext(r.Context(), `DELETE FROM push_subscriptions WHERE endpoint = ? AND session_id <> ?`, in.Endpoint, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(r.Context(), `INSERT INTO push_subscriptions (session_id, endpoint, p256dh, auth, new_titles, problems, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (session_id) DO UPDATE SET endpoint = excluded.endpoint, p256dh = excluded.p256dh,
		auth = excluded.auth, new_titles = excluded.new_titles, problems = excluded.problems`,
		id, in.Endpoint, in.P256dh, in.Auth, in.NewTitles, in.Problems, db.Now()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleUnsubscribe(w http.ResponseWriter, r *http.Request) error {
	id, err := session(r)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM push_subscriptions WHERE session_id = ?`, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleTest(w http.ResponseWriter, r *http.Request) error {
	id, err := session(r)
	if err != nil {
		return err
	}
	if err := s.queue(r.Context(), id, message{"Video Plus", "Notifications work on this device.", "/push"}); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// run turns events into notifications.
func (s *service) run(ctx context.Context) error {
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-ch:
			if err := s.handle(ctx, e); err != nil && ctx.Err() == nil {
				s.log.Error("could not queue notifications", "error", err)
			}
		}
	}
}

func (s *service) handle(ctx context.Context, e events.Event) error {
	switch data := e.Data.(type) {
	case map[string]int64:
		if e.Type == "library.scanned" {
			return s.newTitles(ctx, data["libraryId"])
		}
	case jobs.Job:
		// A failed notification must not cause another one.
		if data.Status == "failed" && !strings.HasPrefix(data.Kind, "push.") {
			return s.problem(ctx, data)
		}
	case events.Notice:
		return s.notice(ctx, data, e.Audience)
	}
	return nil
}

// notice passes on something new that a module found.
func (s *service) notice(ctx context.Context, n events.Notice, to events.Audience) error {
	subs, err := s.subscribers(ctx, "new_titles")
	if err != nil {
		return err
	}
	for _, b := range subs {
		if to == events.Admins && !b.user.Admin() || to == events.Private && b.user.ID != n.User {
			continue
		}
		if err := s.queue(ctx, b.session, message{n.Title, n.Body, n.URL}); err != nil {
			return err
		}
	}
	return nil
}

type subscriber struct {
	session int64
	since   int64
	user    auth.User
}

// subscribers lists signed-in devices that have the given option on.
func (s *service) subscribers(ctx context.Context, option string) ([]subscriber, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.session_id, p.created_at, u.id FROM push_subscriptions p
		JOIN sessions se ON se.id = p.session_id JOIN users u ON u.id = se.user_id
		WHERE se.expires_at > ? AND p.`+option+` = 1`, db.Now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []subscriber
	for rows.Next() {
		var b subscriber
		if err := rows.Scan(&b.session, &b.since, &b.user.ID); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].user, err = auth.Load(ctx, s.db, out[i].user.ID); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}

// newTitles announces what the last scan of a library added. A device is only
// told about titles added after it subscribed.
func (s *service) newTitles(ctx context.Context, library int64) error {
	var seen, newest int64
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT l.name,
		coalesce((SELECT item_id FROM push_seen WHERE library_id = l.id), 0),
		coalesce((SELECT max(id) FROM items WHERE library_id = l.id), 0)
		FROM libraries l WHERE l.id = ? AND l.closed = 0`, library).Scan(&name, &seen, &newest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || newest <= seen {
		return err
	}
	subs, err := s.subscribers(ctx, "new_titles")
	if err != nil {
		return err
	}
	for _, b := range subs {
		where, args := b.user.LibraryFilter("i.library_id")
		var count, first int64
		if err := s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(min(i.id), 0) FROM items i
			WHERE i.library_id = ? AND i.id > ? AND i.id <= ? AND i.added_at > ? AND i.playable = 1 AND i.available = 1 AND `+where,
			append([]any{library, seen, newest, b.since}, args...)...).Scan(&count, &first); err != nil {
			return err
		}
		if count == 0 {
			continue
		}
		var title string
		if err := s.db.QueryRowContext(ctx, `SELECT CASE WHEN p.title IS NULL THEN i.title ELSE p.title || ': ' || i.title END
			FROM items i LEFT JOIN items p ON p.id = i.parent_id WHERE i.id = ?`, first).Scan(&title); err != nil {
			return err
		}
		m := message{"New in " + name, title, fmt.Sprintf("/item/%d", first)}
		if count > 1 {
			m.Body, m.URL = fmt.Sprintf("%d new titles, including %s", count, title), fmt.Sprintf("/library/%d", library)
		}
		if err := s.queue(ctx, b.session, m); err != nil {
			return err
		}
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO push_seen (library_id, item_id) VALUES (?, ?)
		ON CONFLICT DO UPDATE SET item_id = excluded.item_id`, library, newest)
	return err
}

func (s *service) problem(ctx context.Context, j jobs.Job) error {
	subs, err := s.subscribers(ctx, "problems")
	if err != nil {
		return err
	}
	for _, b := range subs {
		if !b.user.Admin() {
			continue
		}
		if err := s.queue(ctx, b.session, message{"Something went wrong", "A background job failed: " + j.Kind, "/settings/health"}); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) queue(ctx context.Context, session int64, m message) error {
	return s.jobs.Add(ctx, "push.send", "", send{session, m})
}

func (s *service) send(ctx context.Context, raw json.RawMessage, _ jobs.Report) error {
	var in send
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	var to target
	err := s.db.QueryRowContext(ctx, `SELECT p.endpoint, p.p256dh, p.auth FROM push_subscriptions p
		JOIN sessions se ON se.id = p.session_id WHERE p.session_id = ? AND se.expires_at > ?`, in.Session, db.Now()).
		Scan(&to.endpoint, &to.p256dh, &to.auth)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	body, err := json.Marshal(in.Message)
	if err != nil {
		return err
	}
	// Push services want a way to reach whoever runs the server.
	subject, err := settings.Get(ctx, s.db, settings.PublicURL, "")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(subject, "https://") {
		subject = "https://github.com/asticore/videoplus"
	}
	err = deliver(ctx, s.client, to, body, subject, s.key)
	if errors.Is(err, errGone) {
		_, err = s.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE session_id = ?`, in.Session)
	}
	return err
}
