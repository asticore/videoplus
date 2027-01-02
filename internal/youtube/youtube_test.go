package youtube

import (
	"bytes"
	"context"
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

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
)

func TestParseLink(t *testing.T) {
	for in, want := range map[string]link{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=x":         {"video", "dQw4w9WgXcQ"},
		"youtu.be/dQw4w9WgXcQ?t=3":                                   {"video", "dQw4w9WgXcQ"},
		"https://m.youtube.com/shorts/dQw4w9WgXcQ":                   {"video", "dQw4w9WgXcQ"},
		"https://www.youtube.com/playlist?list=PL0123456789abcdef":   {"playlist", "PL0123456789abcdef"},
		"https://youtube.com/channel/UC_x5XG1OV2P6uZZ5FSM9Ttw/about": {"channel", "UC_x5XG1OV2P6uZZ5FSM9Ttw"},
		"@GoogleDevelopers":                                          {"page", "/@GoogleDevelopers"},
	} {
		if got, err := parseLink(in); err != nil || got != want {
			t.Errorf("parseLink(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "https://evil.example/watch?v=dQw4w9WgXcQ", "https://youtube.com.evil.example/@a", "file:///etc/passwd", "youtube.com/watch?v=--exec"} {
		if _, err := parseLink(in); err == nil {
			t.Errorf("parseLink(%q) was accepted", in)
		}
	}
}

func TestChecksum(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("B", 64)
	if got, err := checksum(a+"  yt-dlp.exe\n"+strings.ToLower(b)+"  yt-dlp\n", "yt-dlp"); err != nil || got != strings.ToLower(b) {
		t.Errorf("list: %q %v", got, err)
	}
	if got, err := checksum("\nAlgorithm : SHA256\nHash      : "+b+"\nPath      : C:\\a\\deno.zip\n", "deno.zip"); err != nil || got != strings.ToLower(b) {
		t.Errorf("windows: %q %v", got, err)
	}
	if _, err := checksum(a+"  other\n", "yt-dlp"); err == nil {
		t.Error("a missing file was accepted")
	}
}

func TestRulesWant(t *testing.T) {
	short := entry{Title: "Quick tip", Published: 100, Short: true}
	long := entry{Title: "Full Review: a camera", Published: 200}
	for _, c := range []struct {
		rules       Rules
		short, long bool
	}{
		{Rules{}, true, true},
		{Rules{NoShorts: true}, false, true},
		{Rules{OnlyWords: "review, vlog"}, false, true},
		{Rules{NotWords: "camera,"}, true, false},
		{Rules{Since: 150}, false, true},
		{Rules{OnlyWords: "tip", NotWords: "quick"}, false, false},
	} {
		if s, l := c.rules.wants(short), c.rules.wants(long); s != c.short || l != c.long {
			t.Errorf("%+v: %v %v", c.rules, s, l)
		}
	}
	f, err := parseFeed([]byte(`<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom"><title>A</title><entry><yt:videoId>oldoldold01</yt:videoId><title>x</title><link rel="alternate" href="https://www.youtube.com/shorts/oldoldold01"/><published>2026-01-01T00:00:00+00:00</published></entry></feed>`))
	if err != nil || len(f.Entries) != 1 || !f.Entries[0].Short {
		t.Errorf("feed = %+v, %v", f, err)
	}
}

// Writes the file that yt-dlp would, where its arguments say.
const fakeYtDlp = `#!/bin/sh
[ "$1" = "--version" ] && { echo 2026.01.01; exit; }
while [ "$1" != "--" ]; do case "$1" in home:*) d=${1#home:};; esac; shift; done
id=${2##*=}
echo "VP  50.0%"
echo video > "$d/Title [$id].mp4"
echo "VPFILE $d/Title [$id].mp4"
`

func TestFollowDownloadAndRemove(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script in place of yt-dlp")
	}
	var videos []string
	yt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom"><title>A: Channel</title>`)
		for _, v := range videos {
			fmt.Fprintf(w, `<entry><yt:videoId>%s</yt:videoId><title>%s</title><published>2026-01-%02dT00:00:00+00:00</published></entry>`, v, v, map[string]int{"oldoldold01": 1, "newnewnew01": 2, "newnewnew02": 3}[v])
		}
		fmt.Fprint(w, `</feed>`)
	}))
	defer yt.Close()
	videos = []string{"oldoldold01"}

	var s *service
	m := Module
	m.Default = true
	first := m.Init
	m.Init = func(d module.Deps) (module.Parts, error) {
		parts, err := first(d)
		s = newService(d)
		s.base = yt.URL
		// Nothing is installed from the internet, and the test drives the work.
		parts.Routes, parts.Run = s.routes(), nil
		return parts, err
	}
	data, folder := t.TempDir(), t.TempDir()
	srv, err := server.New(t.Context(), config.Config{DataDir: data, Addr: "127.0.0.1:0", FFmpeg: "/bin/true"}, slog.New(slog.NewTextHandler(io.Discard, nil)), []module.Module{m})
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

	for path, content := range map[string]string{s.tools.ytdlp(): fakeYtDlp, s.tools.deno(): "#!/bin/sh\necho deno 2.0.0\n", filepath.Join(s.tools.dir, "checked"): ""} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var src Source
	call("POST", "/api/youtube/sources", AddInput{URL: "https://www.youtube.com/channel/UC_x5XG1OV2P6uZZ5FSM9Ttw"}, 201, &src)
	call("PUT", "/api/youtube/settings", SettingsInput{Enabled: true, Folder: folder}, 400, nil) // notice not accepted
	call("PUT", "/api/youtube/settings", SettingsInput{Enabled: true, Folder: folder, Accept: true}, 200, nil)
	source := fmt.Sprintf("/api/youtube/sources/%d", src.ID)
	call("PUT", source, SourceInput{Rules: Rules{AutoDownload: true}}, 204, nil)

	videos = []string{"newnewnew02", "newnewnew01", "oldoldold01"}
	if err := s.check(t.Context(), time.Now().UnixMilli()+1000); err != nil {
		t.Fatal(err)
	}
	s.work(t.Context())

	var list []Video
	call("GET", "/api/youtube/videos", nil, 200, &list)
	if len(list) != 3 || list[0].Status != "done" || list[1].Status != "done" || list[2].Status != "" || !list[0].New || list[2].New {
		t.Fatalf("after download: %+v", list)
	}
	for query, want := range map[string]int{"search=NEW": 2, "status=done": 2, "status=none": 1, "watched=no": 3, "sort=oldest&shorts=no": 3, "sort=title&search=old": 1, "sort=found": 3} {
		var some []Video
		if call("GET", "/api/youtube/videos?"+query, nil, 200, &some); len(some) != want {
			t.Errorf("%s gave %d videos, want %d", query, len(some), want)
		}
	}
	yes := true
	call("POST", "/api/youtube/videos/many", ManyInput{IDs: []int64{list[2].ID}, Watched: &yes}, 204, nil)
	var seen []Video
	if call("GET", "/api/youtube/videos?watched=yes", nil, 200, &seen); len(seen) != 1 || !seen[0].Watched {
		t.Errorf("watched = %+v", seen)
	}
	newest := filepath.Join(folder, "A Channel", "Title [newnewnew02].mp4")
	older := filepath.Join(folder, "A Channel", "Title [newnewnew01].mp4")
	if _, err := os.Stat(newest); err != nil {
		t.Fatal(err)
	}

	var preview []Video
	call("POST", source+"/preview", Rules{KeepLast: 1}, 200, &preview)
	if len(preview) != 1 || preview[0].ID != list[1].ID {
		t.Fatalf("preview: %+v", preview)
	}
	call("PUT", source, SourceInput{Rules: Rules{KeepLast: 1}}, 204, nil)
	s.work(t.Context())
	if _, err := os.Stat(older); err != nil {
		t.Fatalf("a rule removed a video without confirmation: %v", err)
	}
	// The confirmed removal hides it, and nothing empties that trash by itself.
	call("DELETE", fmt.Sprintf("/api/youtube/videos/%d/download", list[1].ID), nil, 204, nil)
	if _, err := s.db.ExecContext(t.Context(), `UPDATE youtube_videos SET trashed_at = 1 WHERE status = 'trashed'`); err != nil {
		t.Fatal(err)
	}
	s.work(t.Context())
	if _, err := os.Stat(filepath.Join(folder, "A Channel", trashPrefix+"Title [newnewnew01].mp4")); err != nil {
		t.Fatalf("the trash was emptied by itself: %v", err)
	}
	call("POST", fmt.Sprintf("/api/youtube/videos/%d/restore", list[1].ID), nil, 204, nil)
	s.work(t.Context())
	if _, err := os.Stat(older); err != nil {
		t.Fatalf("restored video was removed again: %v", err)
	}
}
