package games_test

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/asticore/videoplus/internal/all"
	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/games"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
)

const release = "Super Mario World (USA)"

type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

// A game is followed, downloaded and filed, and a messy folder is sorted.
func TestFollowAndSort(t *testing.T) {
	roms, dl := t.TempDir(), t.TempDir()
	sum := sha1.Sum([]byte(fmt.Sprintf("d4:name%d:%se", len(release), release)))
	hash := hex.EncodeToString(sum[:])
	var mu sync.Mutex
	var torrent map[string]any
	var web *httptest.Server
	web = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch p := r.URL.Path; {
		case p == "/token":
			fmt.Fprint(rw, `{"access_token":"t","expires_in":3600}`)
		case p == "/igdb/games":
			q, _ := io.ReadAll(r.Body)
			if strings.Contains(string(q), "Tetris") || strings.Contains(string(q), "id = 2;") {
				fmt.Fprint(rw, `[{"id":2,"name":"Tetris","platforms":[33],"first_release_date":617760000}]`)
				return
			}
			fmt.Fprint(rw, `[{"id":1,"name":"Super Mario World","platforms":[19,9999],"first_release_date":658972800,"summary":"Jumping."}]`)
		case p == "/ix/api" && r.URL.Query().Get("t") == "caps":
			fmt.Fprint(rw, `<caps><limits max="100" default="100"/><searching><search available="yes" supportedParams="q"/></searching><categories/></caps>`)
		case p == "/ix/api":
			fmt.Fprintf(rw, `<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><item><title>%s</title><guid>g</guid><link>%s/dl?name=%s</link><size>1000000</size><pubDate>Sat, 26 Dec 2026 10:00:00 +0000</pubDate><torznab:attr name="seeders" value="20"/></item></channel></rss>`, release, web.URL, url.QueryEscape(release))
		case p == "/dl":
			fmt.Fprintf(rw, "d4:infod4:name%d:%see", len(release), release)
		case p == "/qb/api/v2/app/version":
			fmt.Fprint(rw, "v5.0.0")
		case p == "/qb/api/v2/torrents/add":
			torrent = map[string]any{"hash": hash, "name": release, "state": "downloading", "size": 1000, "amount_left": 1000, "content_path": "/remote/" + release, "category": r.FormValue("category")}
			fmt.Fprint(rw, "Ok.")
		case p == "/qb/api/v2/torrents/info":
			l := []any{}
			if torrent != nil {
				l = append(l, torrent)
			}
			json.NewEncoder(rw).Encode(l)
		case strings.HasPrefix(p, "/qb/"):
		default:
			rw.WriteHeader(404)
		}
	}))
	defer web.Close()

	s, err := server.New(t.Context(), config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(testLog{t}, &slog.HandlerOptions{Level: slog.LevelWarn})), module.All())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	app := httptest.NewServer(s.Handler())
	defer func() {
		app.Close()
		cancel()
		<-done
		s.Close()
	}()
	token := ""
	do := func(method, path string, body any, want int, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, app.URL+path, bytes.NewReader(raw))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		got, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, want, got)
		}
		if out != nil {
			if err := json.Unmarshal(got, out); err != nil {
				t.Fatalf("%s %s: %v: %s", method, path, err, got)
			}
		}
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for range 800 {
			if ok() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		var q, h any
		do("GET", "/api/arr/queue", nil, 200, &q)
		do("GET", "/api/arr/history", nil, 200, &h)
		t.Fatalf("still waiting until %s\nqueue %v\nhistory %v", what, q, h)
	}
	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(roms, filepath.FromSlash(rel)))
		return err == nil
	}
	put := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("rom\x00data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var in auth.Login
	do("POST", "/api/setup", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	token = in.Token
	for _, m := range []string{"arr", "games"} {
		do("PUT", "/api/modules/"+m, server.ModuleInput{Enabled: true}, 200, nil)
	}
	games.Point(web.URL)
	do("PUT", "/api/games/settings", map[string]any{"clientId": "id", "clientSecret": "secret", "thumbnails": false}, 200, nil)
	var lib library.Library
	do("POST", "/api/libraries", library.LibraryInput{Name: "Games", Kind: "games", Folders: []library.Folder{{Path: roms}}}, 201, &lib)
	do("POST", "/api/arr/indexers", indexer.Config{Name: "Tracker", Protocol: indexer.Torrent, URL: web.URL + "/ix", APIKey: "key", Enabled: true, Search: true}, 201, nil)
	do("POST", "/api/arr/clients", download.Config{Kind: "qbittorrent", URL: web.URL + "/qb", Enabled: true, Paths: []download.PathMap{{From: "/remote", To: dl}}}, 201, nil)

	var found []struct {
		Title string            `json:"title"`
		By    string            `json:"by"`
		IDs   map[string]string `json:"ids"`
	}
	do("GET", "/api/arr/lookup?kind=games&term=mario", nil, 200, &found)
	if len(found) != 1 || found[0].By != "Super Nintendo" {
		t.Fatalf("found %+v", found)
	}
	var added arr.Title
	do("POST", "/api/arr/titles", map[string]any{"kind": "games", "ids": found[0].IDs, "libraryId": lib.ID, "root": roms, "monitor": "all", "search": true}, 201, &added)
	until("the game is downloading", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return torrent != nil
	})
	put(filepath.Join(dl, release, release+".sfc"))
	mu.Lock()
	torrent["state"], torrent["amount_left"] = "stalledUP", 0
	mu.Unlock()
	filed := "Super Nintendo/Super Mario World/" + release + ".sfc"
	until("the game is filed", func() bool { return exists(filed) })

	// A folder of loose files is sorted by console, under the names they have.
	mess := t.TempDir()
	put(filepath.Join(mess, "Tetris (World).gb"))
	put(filepath.Join(mess, "mystery.zip"))
	var plan arr.SortPlan
	do("POST", "/api/arr/sort/preview", arr.SortInput{Path: mess, How: "move"}, 200, &plan)
	var use []string
	for _, r := range plan.Rows {
		if r.Problem == "" {
			use = append(use, r.Source)
		}
	}
	if len(plan.Rows) != 2 || !slices.Equal(use, []string{filepath.Join(mess, "Tetris (World).gb")}) {
		t.Fatalf("plan %+v", plan.Rows)
	}
	do("POST", "/api/arr/sort", arr.SortRun{ID: plan.ID, Sources: use}, 204, nil)
	until("the folder is sorted", func() bool { return exists("Game Boy/Tetris/Tetris (World).gb") })

	// Following the sorted game links the file that is already there.
	do("GET", "/api/arr/lookup?kind=games&term=Tetris", nil, 200, &found)
	do("POST", "/api/arr/titles", map[string]any{"kind": "games", "ids": found[0].IDs, "libraryId": lib.ID, "root": roms, "monitor": "all"}, 201, &added)
	until("the file is linked", func() bool {
		var d arr.TitleDetail
		do("GET", fmt.Sprintf("/api/arr/titles/%d", added.ID), nil, 200, &d)
		return d.Have == 1
	})
}
