package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"

	adultarea "github.com/asticore/videoplus/internal/adult"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
)

func TestCheckLink(t *testing.T) {
	for in, want := range map[string]bool{
		"https://www.tiktok.com/@a/video/1": true, "instagram.com/reel/x": true, "https://FB.watch/x/": true,
		"https://pornhub.com/view_video.php?viewkey=1": false, "https://tiktok.com.evil.example/v": false, "https://nottiktok.com/v": false,
	} {
		if _, got, err := checkLink(in); err != nil || got != want {
			t.Errorf("checkLink(%q) = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "--exec rm", "file:///etc/passwd", "http://127.0.0.1/a.mp4", "http://localhost/a", "http://[::1]/a", "https://u:p@tiktok.com/x", "ftp://example.com/a"} {
		if _, _, err := checkLink(in); err == nil {
			t.Errorf("checkLink(%q) was accepted", in)
		}
	}
	if a := linkArgs(false, "d", "f", "c", "r", "u"); !slices.Contains(a, "age_limit<?18") || !slices.Contains(a, "default,-generic") {
		t.Error("an open download has no guard:", a)
	}
}

// Writes a file below the folder its arguments name.
const fakeLinkYtDlp = `#!/bin/sh
[ "$1" = "--version" ] && { echo 2026.01.01; exit; }
while [ "$1" != "--" ]; do case "$1" in home:*) d=${1#home:};; esac; shift; done
mkdir -p "$d/Site"
echo video > "$d/Site/Clip [1].mp4"
echo "VPFILE $d/Site/Clip [1].mp4"
`

func TestLinkDownloads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script in place of yt-dlp")
	}
	adultOn := adultarea.Module
	adultOn.Default = true
	var s *service
	m := Module
	m.Default = true
	first := m.Init
	m.Init = func(d module.Deps) (module.Parts, error) {
		parts, err := first(d)
		s = newService(d)
		// Nothing is installed from the internet, and the test drives the work.
		parts.Routes, parts.Run = s.routes(), nil
		return parts, err
	}
	data := t.TempDir()
	srv, err := server.New(t.Context(), config.Config{DataDir: data, Addr: "127.0.0.1:0", FFmpeg: "/bin/true"}, slog.New(slog.NewTextHandler(io.Discard, nil)), []module.Module{m, adultOn})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	web := httptest.NewServer(srv.Handler())
	defer func() {
		web.Close()
		cancel()
		<-done
		srv.Close()
	}()

	token := ""
	call := func(method, path string, body any, want int, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, web.URL+path, bytes.NewReader(raw))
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
				t.Fatal(err)
			}
		}
	}
	var in auth.Login
	call("POST", "/api/setup", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	token = in.Token

	for path, content := range map[string]string{s.tools.ytdlp(): fakeLinkYtDlp, s.tools.deno(): "#!/bin/sh\necho deno 2.0.0\n", filepath.Join(s.tools.dir, "checked"): ""} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	open, hidden := t.TempDir(), t.TempDir()
	call("PUT", "/api/youtube/settings", SettingsInput{Enabled: true, Folder: open, Accept: true}, 200, nil)
	var lib library.Library
	call("POST", "/api/libraries", library.LibraryInput{Name: "Placeholder", Kind: "adult", Folders: []library.Folder{{NodeID: 1, Path: hidden}}}, 201, &lib)

	// Locked: the private area does not exist, and other sites have nowhere to go.
	secret := DownloadInput{URL: "https://adult.example.com/v/1", Private: true}
	call("POST", "/api/youtube/links", secret, 404, nil)
	call("GET", "/api/youtube/links?private=1", nil, 404, nil)
	call("POST", "/api/youtube/links", DownloadInput{URL: secret.URL}, 400, nil)

	call("PUT", "/api/adult/accounts", adultarea.Access{ID: in.User.ID, Allowed: true, PIN: "1234"}, 204, nil)
	call("POST", "/api/adult/unlock", adultarea.PIN{PIN: "1234"}, 200, nil)
	call("POST", "/api/youtube/links", secret, 204, nil)
	call("POST", "/api/youtube/links", DownloadInput{URL: "https://www.tiktok.com/@a/video/1"}, 204, nil)
	s.work(t.Context())
	for dir, query := range map[string]string{open: "", hidden: "?private=1"} {
		var list []Download
		if call("GET", "/api/youtube/links"+query, nil, 200, &list); len(list) != 1 || list[0].Status != "done" || list[0].Title != "Clip [1]" {
			t.Fatalf("%s: %+v", query, list)
		}
		if _, err := os.Stat(filepath.Join(dir, "Site", "Clip [1].mp4")); err != nil {
			t.Fatal(err)
		}
	}
	var private []Download
	call("GET", "/api/youtube/links?private=1", nil, 200, &private)
	one := "/api/youtube/links/" + strconv.FormatInt(private[0].ID, 10)
	call("POST", "/api/adult/lock", nil, 204, nil)
	call("GET", "/api/youtube/links?private=1", nil, 404, nil)
	call("DELETE", one, nil, 404, nil)
	var shown []Download
	if call("GET", "/api/youtube/links", nil, 200, &shown); len(shown) != 1 || shown[0].URL == secret.URL {
		t.Fatalf("a private link is listed in the open: %+v", shown)
	}
}
