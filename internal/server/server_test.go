package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "github.com/asticore/videoplus/internal/all"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
	"github.com/asticore/videoplus/internal/settings"
)

type app struct {
	t   *testing.T
	url string
	dir string // its data folder
}

// start runs a whole server on a free port and signs in the first admin.
func start(t *testing.T) (*app, string) {
	t.Helper()
	cfg := config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}
	s, err := server.New(t.Context(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), module.All())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	web := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		web.Close()
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		s.Close()
	})
	a := &app{t, web.URL, cfg.DataDir}
	var in auth.Login
	a.do("POST", "/api/setup", "", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	return a, in.Token
}

func (a *app) do(method, path, token string, body any, want int, out any) {
	a.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		a.t.Fatal(err)
	}
	req, err := http.NewRequest(method, a.url+path, bytes.NewReader(raw))
	if err != nil {
		a.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		a.t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, want, got)
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			a.t.Fatalf("%s %s: %v: %s", method, path, err, got)
		}
	}
}

func touch(t *testing.T, parts ...string) {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("not really a video"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// addLibrary creates a library and waits for its scan.
func (a *app) addLibrary(token, kind, dir string) library.Library {
	a.t.Helper()
	var l library.Library
	a.do("POST", "/api/libraries", token, library.LibraryInput{Name: kind, Kind: kind, Folders: []library.Folder{{Path: dir}}}, 201, &l)
	return a.waitScan(token, l)
}

func (a *app) waitScan(token string, before library.Library) library.Library {
	a.t.Helper()
	for range 2400 { // a minute: a loaded CI runner under -race can pass ten seconds
		var all []library.Library
		a.do("GET", "/api/libraries", token, nil, 200, &all)
		for _, l := range all {
			if l.ID == before.ID && l.LastScannedAt != nil && (before.LastScannedAt == nil || *l.LastScannedAt > *before.LastScannedAt) {
				return l
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	a.t.Fatal("the scan did not finish")
	return before
}

func TestSetupRunsOnce(t *testing.T) {
	a, token := start(t)
	a.do("POST", "/api/setup", "", auth.Credentials{Name: "Other", Email: "other@example.com", Password: "password1"}, 409, nil)
	a.do("POST", "/api/setup/join", "", server.JoinInput{Link: "http://127.0.0.1/join/x"}, 409, nil)
	a.do("GET", "/api/me", "", nil, 401, nil)
	a.do("GET", "/api/me", token, nil, 200, nil)
	a.do("GET", "/api/me", "wrong", nil, 401, nil)
}

func TestSetupFromOutsideNeedsCode(t *testing.T) {
	s, err := server.New(t.Context(), config.Config{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, path := range []string{"/api/setup", "/api/setup/join"} {
		r := httptest.NewRequest("POST", path, strings.NewReader(`{}`))
		r.RemoteAddr = "8.8.8.8:1234"
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("%s gave %d, want 403", path, w.Code)
		}
	}
}

func TestOtherSitesAreBlocked(t *testing.T) {
	a, _ := start(t)
	req, _ := http.NewRequest("POST", a.url+"/api/auth/login", strings.NewReader(`{}`))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("got %d, want 403", res.StatusCode)
	}
}

func TestLoginIsLimited(t *testing.T) {
	a, _ := start(t)
	bad := auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "nope"}
	for range 10 {
		a.do("POST", "/api/auth/login", "", bad, 401, nil)
	}
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 429, nil)
}

func TestLastAdminStays(t *testing.T) {
	a, token := start(t)
	a.do("DELETE", "/api/users/1", token, nil, 409, nil)
	a.do("PUT", "/api/users/1", token, auth.UserInput{Name: "Admin", Email: "admin@example.com", Role: auth.RoleMember}, 409, nil)
}

func TestLibraryAccess(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995)", "Heat.mkv")
	lib := a.addLibrary(admin, "movies", dir)
	if lib.Items != 1 {
		t.Fatalf("items = %d, want 1", lib.Items)
	}
	var kid auth.User
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Kid", Email: "kid@example.com", Password: "password2", Role: auth.RoleChild}, 201, &kid)
	var in auth.Login
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "kid", Password: "password2"}, 200, &in)

	var page library.Page
	a.do("GET", "/api/items", in.Token, nil, 200, &page)
	if page.Total != 0 {
		t.Fatalf("a child without access sees %d items", page.Total)
	}
	a.do("GET", "/api/items/1", in.Token, nil, 404, nil)
	a.do("GET", "/api/users", in.Token, nil, 403, nil)

	a.do("PUT", "/api/users/2", admin, auth.UserInput{Name: "Kid", Email: "kid@example.com", Role: auth.RoleChild, Libraries: []int64{lib.ID}}, 200, nil)
	var d library.ItemDetail
	a.do("GET", "/api/items/1", in.Token, nil, 200, &d)
	if d.Title != "Heat" || d.Year != 1995 || len(d.Files) != 1 {
		t.Fatalf("item = %+v", d)
	}
	if d.Files[0].Location != nil {
		t.Error("a child can see where the file is on disk")
	}
}

func TestTVProgressAndNextUp(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "The Wire", "Season 1", "The.Wire.S01E01.mkv")
	touch(t, dir, "The Wire", "Season 1", "The.Wire.S01E02E03.mkv")
	touch(t, dir, "The Wire", "Season 2", "The.Wire.S02E01.mkv")
	a.addLibrary(token, "tv", dir)

	var p library.Page
	a.do("GET", "/api/items?search=episode+1", token, nil, 200, &p)
	if p.Total != 2 || p.Items[0].ParentTitle != "The Wire" {
		t.Fatalf("search = %+v", p)
	}
	path := func(season, number int) string {
		t.Helper()
		var all library.Page
		a.do("GET", "/api/items?search=episode", token, nil, 200, &all)
		for _, i := range all.Items {
			if *i.Season == season && *i.Number == number {
				b, _ := json.Marshal(i.ID)
				return "/api/items/" + string(b)
			}
		}
		t.Fatalf("no s%de%d in %+v", season, number, all)
		return ""
	}
	next := func() (int, int) {
		t.Helper()
		var h library.Home
		a.do("GET", "/api/home", token, nil, 200, &h)
		if len(h.NextUp) != 1 {
			t.Fatalf("next up = %+v", h.NextUp)
		}
		return *h.NextUp[0].Season, *h.NextUp[0].Number
	}
	a.do("PUT", path(1, 1)+"/progress", token, library.ProgressInput{Position: 95, Length: 100}, 204, nil)
	if s, n := next(); s != 1 || n != 2 {
		t.Fatalf("next = s%de%d, want s1e2", s, n)
	}
	a.do("PUT", path(1, 3)+"/watched", token, library.WatchedInput{Completed: true}, 204, nil)
	if s, n := next(); s != 2 || n != 1 {
		t.Fatalf("next = s%de%d, want s2e1", s, n)
	}
	a.do("PUT", path(2, 1)+"/progress", token, library.ProgressInput{Position: 30, Length: 100}, 204, nil)
	var h library.Home
	a.do("GET", "/api/home", token, nil, 200, &h)
	if len(h.Continue) != 1 || h.Continue[0].Position != 30 || len(h.NextUp) != 0 {
		t.Fatalf("home = %+v", h)
	}
}

// A drive that is not connected must never empty the library.
func TestMissingDriveKeepsItems(t *testing.T) {
	a, token := start(t)
	dir := filepath.Join(t.TempDir(), "movies")
	touch(t, dir, "Heat (1995).mkv")
	touch(t, dir, "Up (2009).mkv")
	lib := a.addLibrary(token, "movies", dir)

	rescan := func() library.Library {
		a.do("POST", "/api/libraries/1/scan", token, nil, 204, nil)
		lib = a.waitScan(token, lib)
		return lib
	}
	if err := os.Rename(dir, dir+"-away"); err != nil {
		t.Fatal(err)
	}
	// A scan that began before the rename may finish first, so look at the second.
	rescan()
	if l := rescan(); l.Items != 2 || l.LastError == "" {
		t.Fatalf("folder gone: %+v", l)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if l := rescan(); l.Items != 2 || l.LastError == "" {
		t.Fatalf("folder empty: %+v", l)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+"-away", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "Up (2009).mkv")); err != nil {
		t.Fatal(err)
	}
	if l := rescan(); l.Items != 1 {
		t.Fatalf("one file deleted: %+v", l)
	}
	touch(t, dir, "Up (2009).mkv")
	if l := rescan(); l.Items != 2 {
		t.Fatalf("file back: %+v", l)
	}
}

func TestModuleOff(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	a.addLibrary(token, "movies", dir)
	a.do("PUT", "/api/modules/video", token, server.ModuleInput{Enabled: false}, 200, nil)
	var p library.Page
	a.do("GET", "/api/items", token, nil, 200, &p)
	if p.Total != 0 {
		t.Fatalf("a module that is off still shows %d items", p.Total)
	}
}

func TestAPIReference(t *testing.T) {
	a, token := start(t)
	var doc struct {
		Paths map[string]map[string]struct{ Summary string }
	}
	a.do("GET", "/api/openapi.json", token, nil, 200, &doc)
	if doc.Paths["/api/items/{id}"]["get"].Summary == "" {
		t.Fatal("the item endpoint is not documented")
	}
	for path, ops := range doc.Paths {
		for method, op := range ops {
			if op.Summary == "" {
				t.Errorf("%s %s has no summary", method, path)
			}
		}
	}
}

// A private library is hidden from admins and from people who see every library.
func TestPrivateLibrary(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	touch(t, dir, "Diary (2020).mkv")
	lib := a.addLibrary(admin, "movies", dir)
	var owner, friend auth.User
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Owner", Email: "owner@example.com", Password: "password2", Role: auth.RoleMember}, 201, &owner)
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Friend", Email: "friend@example.com", Password: "password3", Role: auth.RoleMember, AllLibraries: true}, 201, &friend)
	signIn := func(name, password string) string {
		var in auth.Login
		a.do("POST", "/api/auth/login", "", auth.Credentials{Name: name, Password: password}, 200, &in)
		return in.Token
	}
	mine, theirs := signIn("Owner", "password2"), signIn("Friend", "password3")
	conn, err := sql.Open("sqlite", filepath.Join(a.dir, "videoplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	run := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec("PRAGMA busy_timeout = 5000; "+query, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("UPDATE libraries SET owner_id = ? WHERE id = ?", owner.ID, lib.ID)

	sees := func(token string, want int) {
		t.Helper()
		var libs []library.Library
		var home library.Home
		var found library.Page
		a.do("GET", "/api/libraries", token, nil, 200, &libs)
		a.do("GET", "/api/home", token, nil, 200, &home)
		a.do("GET", "/api/items?search=diary", token, nil, 200, &found)
		if len(libs) != want || len(home.Recent) != want || found.Total != want {
			t.Errorf("sees %d libraries, %d on home, %d in search; want %d of each", len(libs), len(home.Recent), found.Total, want)
		}
	}
	path := fmt.Sprintf("/api/libraries/%d", lib.ID)
	sees(mine, 1)
	sees(theirs, 0)
	sees(admin, 0)
	a.do("PUT", path, admin, library.LibraryInput{Name: "x", Folders: lib.Folders}, 404, nil)
	a.do("POST", path+"/scan", admin, nil, 404, nil)
	a.do("DELETE", path, admin, nil, 404, nil)

	// An admin cannot let themselves in, or undo what the owner shared.
	edit := auth.UserInput{Name: "Friend", Email: "friend@example.com", Role: auth.RoleMember, AllLibraries: true, Libraries: []int64{lib.ID}}
	a.do("PUT", fmt.Sprintf("/api/users/%d", friend.ID), admin, edit, 200, nil)
	sees(theirs, 0)
	run("INSERT INTO user_libraries (user_id, library_id) VALUES (?, ?)", friend.ID, lib.ID)
	edit.Libraries = nil
	a.do("PUT", fmt.Sprintf("/api/users/%d", friend.ID), admin, edit, 200, nil)
	sees(theirs, 1)
	sees(admin, 0)
}

// A file copied into a library folder shows up without anyone asking.
func TestWatchedFolderPicksUpNewFile(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("folders are not watched on macOS; the regular scan finds new files")
	}
	a, token := start(t)
	a.do("PUT", "/api/background", token, settings.Background{Auto: true}, 200, nil)
	dir := filepath.Join(t.TempDir(), "movies")
	touch(t, dir, "Heat (1995).mkv")
	lib := a.addLibrary(token, "movies", dir)
	time.Sleep(11 * time.Second) // the watcher learns about new libraries every 10 seconds
	touch(t, dir, "Up (2009).mkv")

	for range 240 {
		var all []library.Library
		a.do("GET", "/api/libraries", token, nil, 200, &all)
		for _, l := range all {
			if l.ID == lib.ID && l.Items == 2 {
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("the new file never appeared")
}
