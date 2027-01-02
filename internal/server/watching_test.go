package server_test

import (
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/dlna"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/settings"
	"github.com/asticore/videoplus/internal/watching"
)

func TestListsRatingsExtrasAndHistory(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995)", "Heat (1995).mkv")
	touch(t, dir, "Heat (1995)", "Trailers", "First look.mp4")
	touch(t, dir, "Heat (1995)", "theme.mp3")
	touch(t, dir, "Ronin (1998)", "Ronin (1998).mkv")
	a.addLibrary(admin, "movies", dir)
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Guest", Email: "guest@example.com", Password: "password2", Role: auth.RoleGuest}, 201, nil)
	var guest auth.Login
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Guest", Password: "password2"}, 200, &guest)

	var list watching.List
	a.do("POST", "/api/watching/lists", admin, watching.ListInput{Name: "Crime", Kind: "collection"}, 201, &list)
	a.do("POST", "/api/watching/lists", guest.Token, watching.ListInput{Name: "Mine", Kind: "collection"}, 403, nil)
	for _, p := range []string{"/api/watching/lists/1/items/1", "/api/watching/lists/1/items/2"} {
		a.do("PUT", p, admin, nil, 204, nil)
	}
	a.do("PUT", "/api/watching/lists/1/order", admin, watching.OrderInput{Items: []int64{2, 1}}, 204, nil)
	var d watching.ListDetail
	a.do("GET", "/api/watching/lists/1", admin, nil, 200, &d)
	if len(d.Items) != 2 || d.Items[0].ID != 2 {
		t.Fatalf("list = %+v", d.Items)
	}
	// Someone without the library sees an empty collection and cannot change it.
	a.do("GET", "/api/watching/lists/1", guest.Token, nil, 200, &d)
	if len(d.Items) != 0 || d.Editable {
		t.Fatalf("guest sees %+v", d)
	}
	a.do("DELETE", "/api/watching/lists/1", guest.Token, nil, 403, nil)
	a.do("PUT", "/api/watching/items/1", guest.Token, watching.MineInput{}, 404, nil)

	yes, nine := true, 9
	a.do("PUT", "/api/watching/items/1", admin, watching.MineInput{Watchlist: &yes, Rating: &nine}, 204, nil)
	var mine watching.Mine
	a.do("GET", "/api/watching/items/1", admin, nil, 200, &mine)
	if !mine.Watchlist || mine.Rating != 9 || len(mine.Lists) != 1 {
		t.Fatalf("mine = %+v", mine)
	}
	var home watching.Home
	a.do("GET", "/api/watching/home", admin, nil, 200, &home)
	if len(home.Watchlist) != 1 {
		t.Fatalf("home = %+v", home)
	}

	var extras watching.Extras
	a.do("GET", "/api/watching/items/1/extras", admin, nil, 200, &extras)
	if len(extras.Videos) != 1 || extras.Videos[0].Kind != "trailer" || extras.Theme == "" {
		t.Fatalf("extras = %+v", extras)
	}
	if code, _, _ := a.fetch(extras.Videos[0].URL, admin, ""); code != 200 {
		t.Errorf("trailer: %d", code)
	}
	if code, _, _ := a.fetch(extras.Videos[0].URL, guest.Token, ""); code != 404 {
		t.Errorf("guest got the trailer: %d", code)
	}

	var cast watching.Cast
	a.do("POST", "/api/watching/cast", guest.Token, watching.CastInput{FileID: 1}, 404, nil)
	a.do("POST", "/api/watching/cast", admin, watching.CastInput{FileID: 1}, 200, &cast)
	if code, _, _ := a.fetch(cast.Path, "", ""); code != 200 {
		t.Errorf("cast address: %d", code)
	}

	// History comes from saved progress, so every player counts.
	for _, pos := range []int64{10000, 20000, 30000} {
		a.do("PUT", "/api/items/1/progress", admin, library.ProgressInput{Position: pos, Length: 600000}, 204, nil)
	}
	var st watching.Stats
	a.do("GET", "/api/watching/stats", admin, nil, 200, &st)
	if len(st.Recent) != 1 || st.Recent[0].WatchedMs != 20000 || len(st.Now) != 1 {
		t.Fatalf("stats = %+v", st)
	}
	a.do("GET", "/api/watching/stats", guest.Token, nil, 403, nil)

	var room watching.Room
	a.do("POST", "/api/watching/together", admin, watching.RoomInput{ItemID: 1, Position: 5000}, 201, &room)
	a.do("GET", "/api/watching/together/"+room.Code, guest.Token, nil, 403, nil)
	a.do("PUT", "/api/watching/together/"+room.Code, admin, watching.RoomInput{ItemID: 1, Position: 9000}, 200, &room)
	if room.Position != 9000 || room.Revision != 2 {
		t.Fatalf("room = %+v", room)
	}

	a.do("PUT", "/api/modules/watching", admin, map[string]bool{"enabled": false}, 200, nil)
	a.do("GET", "/api/watching/lists", admin, nil, 404, nil)
}

func TestSkipIntroAndOfflineCopy(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	a, admin := start(t)
	a.do("PUT", "/api/background", admin, settings.Background{Auto: true}, 200, nil)
	dir := t.TempDir()
	make := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.Command("ffmpeg", append(append([]string{"-v", "error"}, args...), filepath.Join(dir, name))...).CombinedOutput(); err != nil {
			t.Fatalf("make a test video: %v %s", err, out)
		}
	}
	// Two episodes that open with the same 20 seconds of changing sound.
	for i, rest := range []string{"anoisesrc=d=60:seed=5:a=0.3", "anoisesrc=d=60:seed=9:a=0.3"} {
		make("Show S01E0"+string(rune('1'+i))+".mp4", "-f", "lavfi", "-i", "testsrc=s=160x120:r=5:d=80",
			"-f", "lavfi", "-i", "anoisesrc=d=20:seed=1:a=0.3", "-f", "lavfi", "-i", rest,
			"-filter_complex", "[1:a][2:a]concat=n=2:v=0:a=1[a]", "-map", "0:v", "-map", "[a]", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-shortest")
	}
	// Comparing sound is heavy, so it is off until an admin turns it on.
	a.do("PUT", "/api/watching/settings", admin, map[string]bool{"detect": true}, 204, nil)
	a.addLibrary(admin, "tv", dir)
	var markers []watching.Marker
	for range 300 {
		a.do("GET", "/api/watching/files/1/markers", admin, nil, 200, &markers)
		if len(markers) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(markers) == 0 || markers[0].Kind != "intro" || markers[0].StartMs > 3000 || markers[0].EndMs < 17000 || markers[0].EndMs > 23000 {
		t.Fatalf("markers = %+v", markers)
	}
	a.do("PUT", "/api/watching/files/1/markers", admin, watching.MarkerInput{Kind: "intro"}, 204, nil)
	a.do("GET", "/api/watching/files/1/markers", admin, nil, 200, &markers)
	for _, m := range markers {
		if m.Kind == "intro" {
			t.Fatalf("removed intro is still there: %+v", markers)
		}
	}

	var items library.Page
	a.do("GET", "/api/items?search=Episode+1", admin, nil, 200, &items)
	var c watching.Copy
	a.do("POST", "/api/watching/copies", admin, watching.CopyInput{ItemID: items.Items[0].ID, Height: 480}, 201, &c)
	var copies []watching.Copy
	for range 600 {
		a.do("GET", "/api/watching/copies", admin, nil, 200, &copies)
		if copies[0].Status == "ready" || copies[0].Status == "failed" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if copies[0].Status != "ready" {
		t.Fatalf("copy = %+v", copies[0])
	}
	if code, h, body := a.fetch("/api/watching/copies/1/file", admin, ""); code != 200 || len(body) != int(copies[0].Size) || h.Get("Content-Disposition") == "" {
		t.Fatalf("download: %d %d", code, len(body))
	}
	a.do("DELETE", "/api/watching/copies/1", admin, nil, 204, nil)
}

func TestDLNA(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mp4")
	a.addLibrary(admin, "movies", dir)
	browse := func(id string, extra ...string) (int, string) {
		t.Helper()
		body := `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:Browse xmlns:u="urn:schemas-upnp-org:service:ContentDirectory:1">` +
			`<ObjectID>` + id + `</ObjectID><BrowseFlag>BrowseDirectChildren</BrowseFlag></u:Browse></s:Body></s:Envelope>`
		req, _ := http.NewRequest("POST", a.url+"/api/dlna/control", strings.NewReader(body))
		req.Header.Set("SOAPACTION", `"urn:schemas-upnp-org:service:ContentDirectory:1#Browse"`)
		if len(extra) > 0 {
			req.Header.Set("X-Forwarded-For", extra[0])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		got, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(got)
	}
	if code, _ := browse("0"); code != 404 {
		t.Fatalf("answered while switched off: %d", code)
	}
	a.do("PUT", "/api/modules/dlna", admin, map[string]bool{"enabled": true}, 200, nil)
	// Nothing is shared until a library is chosen.
	if code, got := browse("L1"); code != 200 || strings.Contains(got, "Heat") {
		t.Fatalf("before choosing: %d %s", code, got)
	}
	if code, _, _ := a.fetch("/api/dlna/file/1", "", ""); code != 404 {
		t.Fatalf("file before choosing: %d", code)
	}
	a.do("PUT", "/api/dlna/settings", admin, dlna.Settings{Libraries: []int64{1}}, 204, nil)
	if code, got := browse("L1"); code != 200 || !strings.Contains(got, "Heat") || !strings.Contains(got, "/api/dlna/file/1") {
		t.Fatalf("browse: %d %s", code, got)
	}
	if code, _, _ := a.fetch("/api/dlna/file/1", "", ""); code != 200 {
		t.Fatalf("file: %d", code)
	}
	if code, _ := browse("0", "8.8.8.8"); code != 404 {
		t.Fatalf("answered someone outside: %d", code)
	}
}
