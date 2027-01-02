package server_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/playback"
)

// Adds audio from another version and from a link, plays it, and undoes it.
func TestAddAudioTracks(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	make := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("ffmpeg", append([]string{"-v", "error"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v %s", err, out)
		}
	}
	a, token := start(t)
	one, two, site := t.TempDir(), t.TempDir(), t.TempDir()
	video := filepath.Join(one, "Clip (2020).mkv")
	for i, name := range []string{video, filepath.Join(two, "Clip (2020).mkv")} {
		size := []string{"320x240", "160x120"}[i]
		make("-f", "lavfi", "-i", "testsrc=s="+size+":r=10:d=10", "-f", "lavfi", "-i", "sine=d=10", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", name)
	}
	make("-f", "lavfi", "-i", "sine=f=600:d=10", filepath.Join(site, "dub.mp3"))
	web := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer web.Close()
	// Both versions sit in one folder.
	make("-i", filepath.Join(two, "Clip (2020).mkv"), "-c", "copy", filepath.Join(one, "Clip (2020) - 120p.mkv"))
	before, err := os.ReadFile(video)
	if err != nil {
		t.Fatal(err)
	}
	a.addLibrary(token, "movies", one)

	type file struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Probe struct {
			Audio []struct{ Language string } `json:"audio"`
		} `json:"probe"`
	}
	var item struct {
		Files []file `json:"files"`
	}
	a.do("GET", "/api/items/1", token, nil, 200, &item)
	if len(item.Files) != 2 {
		t.Fatalf("files = %+v", item.Files)
	}
	big, small := item.Files[0], item.Files[1]
	if big.Name != "Clip (2020).mkv" {
		big, small = small, big
	}
	url := fmt.Sprintf("/api/dubbing/files/%d", big.ID)
	var state struct {
		Working bool
		Error   string
		Changes []struct {
			ID       int64
			Beside   bool
			Original bool
		}
	}
	added := func(body map[string]any) {
		t.Helper()
		a.do("POST", url, token, body, 204, nil)
		until(t, "the track", func() bool { a.do("GET", url, token, nil, 200, &state); return !state.Working })
		if state.Error != "" {
			t.Fatal(state.Error)
		}
	}
	added(map[string]any{"source": "version", "fromFile": small.ID, "language": "fr"})
	until(t, "the new track to be scanned", func() bool {
		a.do("GET", "/api/items/1", token, nil, 200, &item)
		return len(item.Files[0].Probe.Audio)+len(item.Files[1].Probe.Audio) == 3
	})
	added(map[string]any{"source": "link", "link": web.URL + "/dub.mp3", "language": "de", "beside": true})
	if _, err := os.Stat(filepath.Join(one, "Clip (2020).de.dub.m4a")); err != nil {
		t.Fatal(err)
	}

	// The track beside the video is offered and plays.
	client := playback.Client{Containers: []string{"mkv"}, Video: []string{"h264"}, Audio: []string{"aac"}}
	var p playback.Playback
	a.do("POST", "/api/items/1/playback", token, playback.Request{Client: client, FileID: big.ID}, 200, &p)
	if len(p.Audio) != 3 || p.Audio[2].Language != "de" {
		t.Fatalf("audio = %+v", p.Audio)
	}
	a.do("POST", "/api/items/1/playback", token, playback.Request{Client: client, AudioIndex: &p.Audio[2].Index}, 200, &p)
	if p.Mode != "hls" || p.FileID != big.ID {
		t.Fatalf("playback = %+v", p)
	}
	if code, _, list := a.fetch(p.URL, token, ""); code != 200 || !strings.Contains(string(list), "00000.m4s") {
		t.Fatalf("playlist: %d %s", code, list)
	}
	a.do("DELETE", "/api/streams/"+p.SessionID, token, nil, 204, nil)

	for _, c := range state.Changes {
		a.do("POST", fmt.Sprintf("/api/dubbing/changes/%d/undo", c.ID), token, nil, 204, nil)
	}
	after, err := os.ReadFile(video)
	if err != nil || string(after) != string(before) {
		t.Fatalf("the original did not come back: %v", err)
	}
	left, _ := os.ReadDir(one)
	if len(left) != 2 {
		t.Fatalf("left behind: %v", left)
	}
}
