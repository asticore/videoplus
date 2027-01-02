package server_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
)

// boot runs a server until stop. It returns what Run returned.
func boot(t *testing.T, dir string) (*app, func() error) {
	t.Helper()
	s, err := server.New(t.Context(), config.Config{DataDir: dir, Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(io.Discard, nil)), module.All())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	web := httptest.NewServer(s.Handler())
	stop := func() error {
		web.Close()
		time.AfterFunc(5*time.Second, cancel)
		err := <-done
		cancel()
		return errors.Join(err, s.Close())
	}
	return &app{t, web.URL, dir}, stop
}

func (a *app) send(path, token string, body []byte, want int) {
	a.t.Helper()
	req, err := http.NewRequest("POST", a.url+path, bytes.NewReader(body))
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
	if got, _ := io.ReadAll(res.Body); res.StatusCode != want {
		a.t.Fatalf("%s = %d, want %d: %s", path, res.StatusCode, want, got)
	}
}

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, text string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(rel string) string {
		raw, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		return string(raw)
	}
	a, stop := boot(t, dir)
	var in auth.Login
	a.do("POST", "/api/setup", "", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	write("metadata/images/a.jpg", "old picture")
	write("youtube/yt-dlp", "program")
	var page server.Backups
	// An automatic backup may run at any moment, even before the files above were
	// written, so wait for the one asked for here.
	name := ""
	for i := 0; name == ""; i++ {
		if i > 100 {
			t.Fatal("no backup was made")
		}
		if i%10 == 0 { // asking is ignored while another one waits to run
			a.do("POST", "/api/backups", in.Token, nil, 204, nil)
		}
		time.Sleep(50 * time.Millisecond)
		a.do("GET", "/api/backups", in.Token, nil, 200, &page)
		for _, f := range page.Files {
			if !f.Automatic {
				name = f.Name
			}
		}
	}
	raw := []byte(read("backups/" + name))
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, " "); !strings.Contains(got, "metadata/images/a.jpg") || strings.Contains(got, "yt-dlp") || strings.Contains(got, "cache") {
		t.Error(got)
	}

	// Things change, and then the backup comes back.
	write("metadata/images/a.jpg", "new picture")
	write("metadata/images/b.jpg", "later")
	a.do("POST", "/api/users", in.Token, auth.UserInput{Name: "Later", Email: "later@example.com", Password: "password2", Role: auth.RoleMember}, 201, nil)
	a.do("GET", "/api/backups/..%2Fvideoplus.db", in.Token, nil, 404, nil)
	a.send("/api/backups/upload", in.Token, []byte("not a zip"), 400)
	a.do("POST", "/api/backups/"+name+"/restore", in.Token, nil, 200, nil)
	if err := stop(); !errors.Is(err, server.ErrRestart) {
		t.Fatal(err)
	}
	a, stop = boot(t, dir)
	var users []auth.User
	a.do("GET", "/api/users", in.Token, nil, 200, &users)
	if len(users) != 1 || read("metadata/images/a.jpg") != "old picture" || read("metadata/images/b.jpg") != "" || read("youtube/yt-dlp") != "program" {
		t.Error(users, read("metadata/images/a.jpg"), read("metadata/images/b.jpg"), read("youtube/yt-dlp"))
	}

	// The restore can be undone.
	a.do("POST", "/api/backups/undo", in.Token, nil, 200, nil)
	if err := stop(); !errors.Is(err, server.ErrRestart) {
		t.Fatal(err)
	}
	a, stop = boot(t, dir)
	a.do("GET", "/api/users", in.Token, nil, 200, &users)
	if len(users) != 2 || read("metadata/images/b.jpg") != "later" {
		t.Error(users)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	// A new computer takes the file instead of making an account.
	dir = t.TempDir()
	a, stop = boot(t, dir)
	a.send("/api/setup/restore", "", raw, 200)
	if err := stop(); !errors.Is(err, server.ErrRestart) {
		t.Fatal(err)
	}
	a, stop = boot(t, dir)
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, nil)
	a.send("/api/setup/restore", "", raw, 409)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
