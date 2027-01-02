package server_test

import (
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/playback"
)

func (a *app) fetch(path, token, byteRange string) (int, http.Header, []byte) {
	a.t.Helper()
	req, err := http.NewRequest("GET", a.url+path, nil)
	if err != nil {
		a.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	return res.StatusCode, res.Header, body
}

func TestPlayback(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	a, token := start(t)
	dir := t.TempDir()
	video := filepath.Join(dir, "Clip (2020).mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x240:r=10:d=20", "-f", "lavfi", "-i", "sine=d=20",
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "30", "-pix_fmt", "yuv420p", "-c:a", "aac", video).CombinedOutput(); err != nil {
		t.Fatalf("make a test video: %v %s", err, out)
	}
	// Latin-1 text, which FFmpeg refuses unless told.
	if err := os.WriteFile(filepath.Join(dir, "Clip (2020).fr.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\nD\xe9j\xe0 vu\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.addLibrary(token, "movies", dir)

	mkv := playback.Client{Containers: []string{"mkv"}, Video: []string{"h264"}, Audio: []string{"aac"}}
	mp4 := playback.Client{Containers: []string{"mp4"}, Video: []string{"h264"}, Audio: []string{"aac"}}

	var p playback.Playback
	a.do("POST", "/api/items/1/playback", token, playback.Request{Client: mkv}, 200, &p)
	if p.Mode != "direct" {
		t.Fatalf("playback = %+v", p)
	}
	if code, h, body := a.fetch(p.URL, token, "bytes=0-99"); code != 206 || len(body) != 100 || h.Get("Content-Type") != "video/x-matroska" {
		t.Fatalf("range: %d %d %s", code, len(body), h.Get("Content-Type"))
	}
	if len(p.Subtitles) != 1 || p.Subtitles[0].Language != "fr" {
		t.Fatalf("subtitles = %+v", p.Subtitles)
	}
	if code, _, body := a.fetch(p.Subtitles[0].URL, token, ""); code != 200 || !strings.HasPrefix(string(body), "WEBVTT") || !strings.Contains(string(body), "Déjà vu") {
		t.Fatalf("subtitle: %d %q", code, body)
	}

	// The copy starts on the keyframe before 10 s, which is 9 s.
	a.do("POST", "/api/items/1/playback", token, playback.Request{Client: mp4, StartMs: 10000}, 200, &p)
	if p.Mode != "hls" || p.StartMs != 9000 {
		t.Fatalf("playback = %+v", p)
	}
	code, _, list := a.fetch(p.URL, token, "")
	if code != 200 || !strings.Contains(string(list), "00000.m4s") {
		t.Fatalf("playlist: %d %s", code, list)
	}
	base := strings.TrimSuffix(p.URL, "index.m3u8")
	for _, name := range []string{"init.mp4", "00000.m4s"} {
		if code, _, body := a.fetch(base+name, token, ""); code != 200 || len(body) == 0 {
			t.Fatalf("%s: %d, %d bytes", name, code, len(body))
		}
	}
	for _, bad := range []string{"..%2f..%2fvideoplus.db", "index.m3u8.tmp"} {
		if code, _, _ := a.fetch(base+bad, token, ""); code != 404 {
			t.Errorf("%s: %d, want 404", bad, code)
		}
	}

	// Someone else cannot use the stream, and it is gone once ended.
	a.do("POST", "/api/users", token, auth.UserInput{Name: "Other", Email: "other@example.com", Password: "password2", Role: auth.RoleMember, AllLibraries: true}, 201, nil)
	var other auth.Login
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Other", Password: "password2"}, 200, &other)
	if code, _, _ := a.fetch(p.URL, other.Token, ""); code != 404 {
		t.Errorf("another user got the stream: %d", code)
	}
	a.do("DELETE", "/api/streams/"+p.SessionID, token, nil, 204, nil)
	a.do("POST", "/api/streams/"+p.SessionID+"/ping", token, nil, 404, nil)

	// A smaller picture is converted.
	a.do("POST", "/api/items/1/playback", token, playback.Request{Client: mp4, MaxHeight: 120}, 200, &p)
	if code, _, body := a.fetch(p.URL, token, ""); code != 200 {
		t.Fatalf("converted: %d %s", code, body)
	}
	if code, h, body := a.fetch("/api/items/1/image/poster", token, ""); code != 200 || h.Get("Content-Type") != "image/jpeg" || len(body) < 500 {
		t.Fatalf("poster: %d %s %d bytes", code, h.Get("Content-Type"), len(body))
	}

	if err := os.Remove(video); err != nil {
		t.Fatal(err)
	}
	a.do("POST", "/api/items/1/playback", token, playback.Request{Client: mkv}, 404, nil)
}

func TestFilesNeedLibraryAccess(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	a.addLibrary(admin, "movies", dir)
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Guest", Email: "guest@example.com", Password: "password2", Role: auth.RoleGuest}, 201, nil)
	var in auth.Login
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Guest", Password: "password2"}, 200, &in)
	var d library.ItemDetail
	a.do("GET", "/api/items/1", admin, nil, 200, &d)
	if d.Files[0].ID != 1 {
		t.Fatalf("file id = %d", d.Files[0].ID)
	}
	for _, p := range []string{"/api/files/1/stream", "/api/files/1/subtitles/x0", "/api/items/1/image/poster"} {
		if code, _, _ := a.fetch(p, in.Token, ""); code != 404 {
			t.Errorf("%s: %d, want 404", p, code)
		}
	}
	a.do("POST", "/api/items/1/playback", in.Token, playback.Request{}, 404, nil)
}
