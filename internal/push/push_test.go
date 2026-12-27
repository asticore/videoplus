package push

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
)

// The worked example in RFC 8291, appendix A.
func TestEncryptMatchesRFC8291(t *testing.T) {
	must := func(s string) []byte {
		b, err := decode(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	sender, err := ecdh.P256().NewPrivateKey(must("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := encrypt([]byte("When I grow up, I want to be a watermelon"),
		"BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
		"BTBZMqHH6r4Tts7J_aSIgg", sender, must("DGv6ra1nlYgDCS1FRnbzlw"))
	if err != nil {
		t.Fatal(err)
	}
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if b64.EncodeToString(got) != want {
		t.Fatalf("got %s", b64.EncodeToString(got))
	}
}

// A notice reaches only the people its event is meant for.
func TestNotice(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"), db.Source{Name: "push", FS: sub()})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range []string{
		`INSERT INTO users (id, name, password_hash, role, all_libraries, created_at) VALUES (1,'a','','admin',0,0), (2,'m','','member',0,0)`,
		`INSERT INTO sessions (id, token_hash, user_id, device, created_at, last_seen_at, expires_at) VALUES (1,'a',1,'',0,0,9e15), (2,'b',2,'',0,0,9e15)`,
		`INSERT INTO push_subscriptions VALUES (1,'https://x/1','','',1,1,10), (2,'https://x/2','','',1,0,10)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s := &service{db: conn, jobs: jobs.New(conn, slog.Default(), events.NewHub())}
	s.jobs.Handle("push.send", jobs.Handler{Run: s.send})
	for want, to := range map[int]events.Audience{1: events.Admins, 2: events.Everyone} {
		if _, err := conn.ExecContext(ctx, `DELETE FROM jobs`); err != nil {
			t.Fatal(err)
		}
		if err := s.handle(ctx, events.Event{Type: "youtube.new", Audience: to, Data: events.Notice{Title: "Channel", Body: "Video", URL: "/youtube"}}); err != nil {
			t.Fatal(err)
		}
		if got, err := s.jobs.Recent(ctx, 10); err != nil || len(got) != want {
			t.Errorf("audience %d: %d notifications, want %d: %v", to, len(got), want, err)
		}
	}
}

func TestPublicOnly(t *testing.T) {
	for _, a := range []string{"127.0.0.1:443", "10.0.0.5:443", "[::1]:443", "169.254.169.254:80", "[::ffff:192.168.1.1]:443"} {
		if publicOnly("tcp", a, nil) == nil {
			t.Errorf("%s was allowed", a)
		}
	}
	if err := publicOnly("tcp", "142.250.1.1:443", nil); err != nil {
		t.Error(err)
	}
}

// A scan announces each title once, only to people who may see the library,
// and a subscription the browser dropped is forgotten.
func TestNewTitles(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"), db.Source{Name: "push", FS: sub()})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range []string{
		`INSERT INTO users (id, name, password_hash, role, all_libraries, created_at) VALUES (1,'a','','admin',0,0), (2,'m','','member',0,0)`,
		`INSERT INTO sessions (id, token_hash, user_id, device, created_at, last_seen_at, expires_at) VALUES (1,'a',1,'',0,0,9e15), (2,'b',2,'',0,0,9e15)`,
		`INSERT INTO push_subscriptions VALUES (1,'https://x/1','','',1,1,10), (2,'https://x/2','','',1,0,10)`,
		`INSERT INTO libraries (id, name, kind, created_at) VALUES (1,'Movies','movies',0)`,
		`INSERT INTO items (library_id, type, key, title, sort_title, playable, available, added_at)
			VALUES (1,'movie','old','Old','old',1,1,5), (1,'movie','heat','Heat','heat',1,1,20)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	s := &service{db: conn, log: slog.New(slog.NewTextHandler(io.Discard, nil)), jobs: jobs.New(conn, slog.Default(), events.NewHub())}
	s.jobs.Handle("push.send", jobs.Handler{Run: s.send})
	queued := func() []send {
		list, err := s.jobs.Recent(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		var out []send
		for _, j := range list {
			var v send
			if err := json.Unmarshal(j.Payload, &v); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		return out
	}
	for range 2 {
		if err := s.handle(ctx, events.Event{Type: "library.scanned", Data: map[string]int64{"libraryId": 1}}); err != nil {
			t.Fatal(err)
		}
	}
	// The member has no access to the library.
	if got := queued(); len(got) != 1 || got[0].Session != 1 || got[0].Message.Body != "Heat" || got[0].Message.URL != "/item/2" {
		t.Fatalf("queued %+v", got)
	}

	gone := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGone) }))
	defer gone.Close()
	browser, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE push_subscriptions SET endpoint = ?, p256dh = ?, auth = ? WHERE session_id = 1`,
		gone.URL, b64.EncodeToString(browser.PublicKey().Bytes()), b64.EncodeToString(make([]byte, 16))); err != nil {
		t.Fatal(err)
	}
	s.client = gone.Client()
	if s.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(send{Session: 1})
	if err := s.send(context.Background(), raw, nil); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM push_subscriptions WHERE session_id = 1`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("subscription kept: %d %v", n, err)
	}
}
