package links

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
)

func TestLinks(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(filepath.Join(t.TempDir(), "x.db"), db.Source{Name: "links", FS: sub()})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	seen := map[string]string{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen[r.URL.Path] += string(b)
		switch r.URL.Path {
		case "/oauth/device/code":
			io.WriteString(w, `{"device_code":"dev","user_code":"AB12","verification_url":"https://trakt.tv/activate"}`)
		case "/oauth/device/token":
			io.WriteString(w, `{"access_token":"tok","refresh_token":"ref","expires_in":600000}`)
		case "/fm":
			io.WriteString(w, `{"token":"t","session":{"key":"sk"}}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer fake.Close()
	s := New(d, slog.New(slog.DiscardHandler), events.NewHub())
	s.Trakt, s.Lastfm = fake.URL, fake.URL+"/fm"

	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := d.ExecContext(ctx, q, a...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (id, name, password_hash, role, all_libraries, created_at) VALUES (1, 'a', 'x', 'admin', 1, 0)`)
	exec(`INSERT INTO libraries (id, name, kind, created_at, owner_id) VALUES (1, 'Films', 'movies', 0, NULL), (2, 'Mine', 'movies', 0, 1)`)
	item := func(id, lib int, parent any, kind, title string) {
		exec(`INSERT INTO items (id, library_id, parent_id, type, key, title, sort_title, available, playable, added_at) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 1, ?)`, id, lib, parent, kind, title, title, title, id)
	}

	do := func(method, path, body string) (int, string) {
		t.Helper()
		mux := http.NewServeMux()
		for _, x := range s.Routes() {
			mux.HandleFunc(x.Method+" "+x.Path, func(w http.ResponseWriter, r *http.Request) {
				if err := x.Handle(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: 1, Role: "admin"}))); err != nil {
					http.Error(w, err.Error(), 400)
				}
			})
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	in, _ := json.Marshal(Settings{TraktID: "id", TraktSecret: "shh", LastfmKey: "k", LastfmSecret: "s", Discord: fake.URL + "/discord",
		Servers: []Server{{Kind: "plex", URL: fake.URL, Token: "p"}, {Kind: "jellyfin", URL: fake.URL, Token: "j"}}})
	code, body := do("PUT", "/api/links/settings", string(in))
	if code != 200 || strings.Contains(body, "shh") || strings.Contains(body, "/discord") || strings.Contains(body, `"p"`) {
		t.Fatal(code, body)
	}
	// A saved token is not sent to another address.
	if code, _ := do("PUT", "/api/links/settings", `{"servers":[{"kind":"plex","url":"http://elsewhere.example"}]}`); code != 400 {
		t.Error("kept a token for another address")
	}

	for _, service := range []string{"trakt", "lastfm"} {
		body := `{"service":"` + service + `"}`
		if code, res := do("POST", "/api/links/accounts", body); code != 200 {
			t.Fatal(res)
		}
		if _, res := do("POST", "/api/links/accounts/finish", body); !strings.Contains(res, "true") {
			t.Fatal(res)
		}
	}
	exec(`UPDATE links_accounts SET cursor = 0`)

	item(1, 1, nil, "movie", "Public Film")
	item(2, 2, nil, "movie", "Secret Film")
	item(3, 1, nil, "artist", "Band")
	item(4, 1, 3, "album", "Record")
	item(5, 1, 4, "track", "Song")
	exec(`INSERT INTO item_external_ids (item_id, source, value) VALUES (1, 'tmdb', '603'), (2, 'tmdb', '999')`)
	for _, id := range []int{1, 2, 5} {
		exec(`INSERT INTO progress (user_id, item_id, completed, updated_at) VALUES (1, ?, 1, ?)`, id, now())
	}
	if err := s.Send(ctx); err != nil {
		t.Fatal(err)
	}
	if h := seen["/sync/history"]; !strings.Contains(h, "603") || strings.Contains(h, "999") {
		t.Error("trakt got", h)
	}
	if f := seen["/fm"]; !strings.Contains(f, "artist%5B0%5D=Band") || !strings.Contains(f, "track%5B0%5D=Song") {
		t.Error("last.fm got", f)
	}
	if err := s.Announce(ctx); err != nil {
		t.Fatal(err)
	}
	if m := seen["/discord"]; !strings.Contains(m, "Public Film") || strings.Contains(m, "Secret") {
		t.Error("discord got", m)
	}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/library/sections/all/refresh", "/Library/Refresh"} {
		if _, ok := seen[p]; !ok {
			t.Error("not asked:", p)
		}
	}
	code, body = do("GET", "/api/links/status", "")
	if code != 200 || !strings.Contains(body, `"movies":2`) { // the private one is the asker's own
		t.Error(code, body)
	}
}
