package adult_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	_ "github.com/asticore/videoplus/internal/all"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
)

type app struct {
	t   *testing.T
	url string
}

func (a app) do(token, method, path string, in any, want int, out any) string {
	a.t.Helper()
	var body io.Reader
	if in != nil {
		raw, _ := json.Marshal(in)
		body = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, a.url+path, body)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		a.t.Fatalf("%s %s: %d, want %d: %s", method, path, res.StatusCode, want, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			a.t.Fatal(err)
		}
	}
	return string(raw)
}

// A library is closed to everyone, admins included, until an allowed account
// types its PIN, and is never open to a child.
func TestPrivate(t *testing.T) {
	s, err := server.New(t.Context(), config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(io.Discard, nil)), module.All())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	web := httptest.NewServer(s.Handler())
	t.Cleanup(func() { web.Close(); cancel(); <-done; s.Close() })
	a := app{t, web.URL}

	var admin auth.Login
	a.do("", "POST", "/api/setup", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &admin)
	boss := admin.Token
	a.do(boss, "GET", "/api/adult/status", nil, 404, nil) // off by default
	a.do(boss, "PUT", "/api/modules/adult", server.ModuleInput{Enabled: true}, 200, nil)
	a.do(boss, "PUT", "/api/modules/arr", server.ModuleInput{Enabled: true}, 200, nil)

	var kid auth.User
	a.do(boss, "POST", "/api/users", auth.UserInput{Name: "Kid", Email: "kid@example.com", Password: "password1", Role: auth.RoleChild, AllLibraries: true}, 201, &kid)
	var child auth.Login
	a.do("", "POST", "/api/auth/login", auth.Credentials{Name: "Kid", Password: "password1"}, 200, &child)

	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch q := string(raw); {
		case strings.Contains(q, "findStudio"):
			io.WriteString(w, `{"data":{"findStudio":{"id":"s1","name":"Sample Studio","images":[]}}}`)
		case strings.Contains(q, "queryStudios"):
			io.WriteString(w, `{"data":{"queryStudios":{"studios":[]}}}`)
		case strings.Contains(q, "queryPerformers"):
			io.WriteString(w, `{"data":{"queryPerformers":{"performers":[{"id":"p1","name":"Sample Person","images":[]}]}}}`)
		case strings.Contains(q, "findPerformer"):
			io.WriteString(w, `{"data":{"findPerformer":{"id":"p1","name":"Sample Person","images":[]}}}`)
		case strings.Contains(q, `"performers":{`):
			io.WriteString(w, `{"data":{"queryScenes":{"scenes":[{"id":"c2","title":"Other Title","release_date":"2024-04-16","studio":{"id":"s2","name":"Second Studio"},"performers":[{"performer":{"name":"Sample Person"}}]}]}}}`)
		default:
			io.WriteString(w, `{"data":{"queryScenes":{"scenes":[{"id":"c1","title":"Some Title","release_date":"2024-03-15","performers":[]}]}}}`)
		}
	}))
	t.Cleanup(fake.Close)
	a.do(boss, "PUT", "/api/adult/settings", map[string]string{"endpoint": fake.URL, "apiKey": "k"}, 200, nil)

	var lib library.Library
	a.do(boss, "POST", "/api/libraries", library.LibraryInput{Name: "Placeholder", Kind: "adult", Folders: []library.Folder{{NodeID: 1, Path: t.TempDir()}}}, 201, &lib)
	hidden := func(token, who string) {
		t.Helper()
		for _, path := range []string{"/api/libraries", "/api/home", "/api/arr/overview"} {
			if token == child.Token && strings.HasPrefix(path, "/api/arr") {
				continue
			}
			if got := a.do(token, "GET", path, nil, 200, nil); strings.Contains(got, "Placeholder") || strings.Contains(got, `"adult","name":"Adult"`) {
				t.Errorf("%s sees it in %s: %s", who, path, got)
			}
		}
	}
	hidden(boss, "a locked admin")
	hidden(child.Token, "a child")

	a.do(boss, "POST", "/api/adult/unlock", map[string]string{"pin": "1234"}, 404, nil) // not allowed yet
	a.do(boss, "PUT", "/api/adult/accounts", map[string]any{"id": kid.ID, "allowed": true, "pin": "1234"}, 400, nil)
	a.do(boss, "PUT", "/api/adult/accounts", map[string]any{"id": admin.User.ID, "allowed": true, "pin": "1234"}, 204, nil)
	a.do(child.Token, "POST", "/api/adult/unlock", map[string]string{"pin": "1234"}, 404, nil)
	a.do(boss, "POST", "/api/adult/unlock", map[string]string{"pin": "9999"}, 403, nil)
	a.do(boss, "POST", "/api/adult/unlock", map[string]string{"pin": "1234"}, 200, nil)
	if got := a.do(boss, "GET", "/api/libraries", nil, 200, nil); !strings.Contains(got, "Placeholder") {
		t.Fatalf("unlocked admin does not see it: %s", got)
	}
	var profiles []struct {
		ID   int64  `json:"id"`
		Kind string `json:"kind"`
	}
	a.do(boss, "GET", "/api/arr/profiles", nil, 200, &profiles)
	var profile int64
	for _, p := range profiles {
		if p.Kind == "adult" {
			profile = p.ID
		}
	}
	a.do(boss, "POST", "/api/arr/titles", map[string]any{"kind": "adult", "ids": map[string]string{"stash": "s1"}, "libraryId": lib.ID, "profileId": profile, "monitor": "all"}, 201, nil)
	if got := a.do(boss, "GET", "/api/arr/titles?kind=adult", nil, 200, nil); !strings.Contains(got, "Sample Studio") {
		t.Fatalf("the studio is not followed: %s", got)
	}
	// A performer is followed like a studio, across the studios.
	if got := a.do(boss, "GET", "/api/arr/lookup?kind=adult&term=sample", nil, 200, nil); !strings.Contains(got, "stash-performer") {
		t.Fatalf("the performer is not found: %s", got)
	}
	a.do(boss, "POST", "/api/arr/titles", map[string]any{"kind": "adult", "ids": map[string]string{"stash-performer": "p1"}, "libraryId": lib.ID, "profileId": profile, "monitor": "all"}, 201, nil)
	var seen struct {
		TitleID int64 `json:"titleId"`
	}
	a.do(boss, "POST", "/api/arr/parse", map[string]string{"name": "SecondStudio.24.04.16.Sample.Person.Other.Title.XXX.1080p.WEB.x264-GRP"}, 200, &seen)
	if seen.TitleID == 0 {
		t.Error("a release of the performer is not recognised")
	}
	// Editing an account through the core leaves the access alone, both ways.
	a.do(boss, "PUT", "/api/users/"+strconv.FormatInt(kid.ID, 10), auth.UserInput{Name: "Kid", Email: "kid@example.com", Role: auth.RoleChild, AllLibraries: true, Libraries: []int64{lib.ID}}, 200, nil)
	hidden(child.Token, "a child given it by hand")

	a.do(boss, "POST", "/api/adult/lock", nil, 204, nil)
	hidden(boss, "an admin who locked it")
	for _, path := range []string{"/api/arr/titles?kind=adult", "/api/arr/wanted", "/api/arr/history", "/api/arr/loose", "/api/arr/roots", "/api/arr/collections"} {
		if got := a.do(boss, "GET", path, nil, 200, nil); strings.Contains(got, "Sample") || strings.Contains(got, "Some Title") || strings.Contains(got, "Placeholder") {
			t.Errorf("a locked admin sees it in %s: %s", path, got)
		}
	}
	for range 4 { // one wrong PIN was before the right one, which cleared it
		a.do(boss, "POST", "/api/adult/unlock", map[string]string{"pin": "0000"}, 403, nil)
	}
	a.do(boss, "POST", "/api/adult/unlock", map[string]string{"pin": "0000"}, 403, nil)
	a.do(boss, "POST", "/api/adult/unlock", map[string]string{"pin": "1234"}, 429, nil)
}
