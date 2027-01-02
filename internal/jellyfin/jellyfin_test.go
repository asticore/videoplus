package jellyfin_test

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
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/asticore/videoplus/internal/all"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/jellyfin"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
)

const app = `MediaBrowser Client="Test%20App", Device="Sofa, TV", DeviceId="abc", Version="1.0"`

type client struct {
	t          *testing.T
	url, token string
}

func start(t *testing.T) *client {
	t.Helper()
	s, err := server.New(t.Context(), config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(io.Discard, nil)), module.All())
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
	c := &client{t: t, url: web.URL}
	c.do("POST", "/api/setup", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, nil)
	c.login("Admin", "password1")
	return c
}

func (c *client) login(name, password string) {
	c.t.Helper()
	var in struct{ AccessToken, ServerId string }
	c.token = ""
	c.do("POST", "/Users/AuthenticateByName", map[string]string{"Username": name, "Pw": password}, 200, &in)
	c.token = in.AccessToken
}

func (c *client) fetch(method, path string, body any, headers ...string) (int, http.Header, []byte) {
	c.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		c.t.Fatal(err)
	}
	req, err := http.NewRequest(method, c.url+path, bytes.NewReader(raw))
	if err != nil {
		c.t.Fatal(err)
	}
	h := app
	if c.token != "" {
		h += `, Token="` + c.token + `"`
	}
	req.Header.Set("Authorization", h)
	if strings.HasPrefix(path, "/api/") {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	got, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return res.StatusCode, res.Header, got
}

func (c *client) do(method, path string, body any, want int, out any) {
	c.t.Helper()
	code, _, got := c.fetch(method, path, body)
	if code != want {
		c.t.Fatalf("%s %s = %d, want %d: %s", method, path, code, want, got)
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			c.t.Fatalf("%s %s: %v: %s", method, path, err, got)
		}
	}
}

type items struct {
	Items            []jellyfin.Item
	TotalRecordCount int
}

func (r items) names() string {
	var out []string
	for _, i := range r.Items {
		out = append(out, i.Name)
	}
	return strings.Join(out, ",")
}

func (c *client) list(path string) items {
	c.t.Helper()
	var r items
	c.do("GET", path, nil, 200, &r)
	return r
}

func write(t *testing.T, text string, parts ...string) {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (c *client) add(kind, dir string) library.Library {
	c.t.Helper()
	var l library.Library
	c.do("POST", "/api/libraries", library.LibraryInput{Name: kind, Kind: kind, Folders: []library.Folder{{Path: dir}}}, 201, &l)
	for range 400 {
		var all []library.Library
		c.do("GET", "/api/libraries", nil, 200, &all)
		for _, x := range all {
			if x.ID == l.ID && x.LastScannedAt != nil {
				return x
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	c.t.Fatal("the scan did not finish")
	return l
}

func TestSignIn(t *testing.T) {
	c := start(t)
	var info struct {
		Id, Version, ProductName string
		StartupWizardCompleted   bool
	}
	token := c.token
	c.token = ""
	c.do("GET", "/System/Info/Public", nil, 200, &info)
	if len(info.Id) != 32 || info.ProductName != "Jellyfin Server" || !info.StartupWizardCompleted {
		t.Fatalf("info = %+v", info)
	}
	c.do("GET", "/UserViews", nil, 401, nil)
	c.do("POST", "/Users/AuthenticateByName", map[string]string{"Username": "Admin", "Pw": "wrong"}, 401, nil)
	for _, h := range []string{"X-Emby-Token", "X-MediaBrowser-Token"} {
		if code, _, body := c.fetch("GET", "/Users/Me", nil, h, token); code != 200 {
			t.Errorf("%s: %d %s", h, code, body)
		}
	}
	// Lower case belongs to the web app, which may or may not be built here.
	if _, _, body := c.fetch("GET", "/users/me", nil); strings.Contains(string(body), "ServerId") {
		t.Errorf("/users/me reached the app API: %s", body)
	}
	c.do("GET", "/Users/me?api_key="+token, nil, 200, nil)
	// Behind a proxy, one visitor's wrong passwords do not lock out the others.
	for i := range 11 {
		want := 401
		if i == 10 {
			want = 429
		}
		if code, _, body := c.fetch("POST", "/Users/AuthenticateByName", map[string]string{"Username": "Admin", "Pw": "no"}, "X-Forwarded-For", "203.0.113.7"); code != want {
			t.Errorf("attempt %d = %d, want %d: %s", i, code, want, body)
		}
	}
	if code, _, _ := c.fetch("POST", "/Users/AuthenticateByName", map[string]string{"Username": "Admin", "Pw": "password1"}, "X-Forwarded-For", "203.0.113.8"); code != 200 {
		t.Errorf("someone else is locked out: %d", code)
	}
	c.token = token
	var sessions []auth.Session
	c.do("GET", "/api/me/sessions", nil, 200, &sessions)
	if sessions[0].Device != "Test App on Sofa, TV" {
		t.Errorf("device = %q", sessions[0].Device)
	}
	c.do("POST", "/Sessions/Logout", nil, 204, nil)
	c.do("GET", "/Users/Me", nil, 401, nil)
	c.do("PUT", "/api/modules/jellyfin", nil, 401, nil)
}

func TestSignInWithCode(t *testing.T) {
	c := start(t)
	person := c.token
	c.token = ""
	var x struct {
		Secret, Code  string
		Authenticated bool
	}
	c.do("POST", "/QuickConnect/Initiate", nil, 200, &x)
	c.do("POST", "/Users/AuthenticateWithQuickConnect", map[string]string{"Secret": x.Secret}, 401, nil)

	c.token = person
	var d jellyfin.Device
	c.do("GET", "/api/jellyfin/codes/"+x.Code, nil, 200, &d)
	if d.App != "Test App" || d.Device != "Sofa, TV" {
		t.Fatalf("device = %+v", d)
	}
	// From the web app, which has a cookie.
	c.token = ""
	if code, _, body := c.fetch("POST", "/api/jellyfin/codes", jellyfin.CodeInput{Code: x.Code}, "Cookie", "videoplus_session="+person, "Authorization", ""); code != 200 {
		t.Fatalf("approve: %d %s", code, body)
	}
	c.do("GET", "/QuickConnect/Connect?secret="+x.Secret, nil, 200, &x)
	if !x.Authenticated {
		t.Fatal("the code was not approved")
	}
	var in struct{ AccessToken string }
	c.do("POST", "/Users/AuthenticateWithQuickConnect", map[string]string{"Secret": x.Secret}, 200, &in)
	c.do("POST", "/Users/AuthenticateWithQuickConnect", map[string]string{"Secret": x.Secret}, 401, nil)
	c.token = in.AccessToken
	c.do("GET", "/Users/Me", nil, 200, nil)
	c.do("POST", "/Sessions/Logout", nil, 204, nil)
	c.do("GET", "/Users/Me", nil, 401, nil)
	c.token = person
	var keys []auth.APIKey
	c.do("GET", "/api/me/keys", nil, 200, &keys)
	if len(keys) != 0 {
		t.Errorf("signing out left a key: %+v", keys)
	}
}

func TestBrowse(t *testing.T) {
	c := start(t)
	movies, shows := t.TempDir(), t.TempDir()
	write(t, "x", movies, "Heat (1995)", "Heat (1995).mkv")
	write(t, `<movie><title>Heat</title><plot>Cops.</plot><genre>Crime</genre><uniqueid type="tmdb">949</uniqueid></movie>`, movies, "Heat (1995)", "movie.nfo")
	write(t, "x", movies, "Up (2009).mkv")
	for _, e := range []string{"S01E01", "S01E02", "S02E01", "S00E01"} {
		write(t, "x", shows, "The Wire", "Season "+e[2:3], "The.Wire."+e+".mkv")
	}
	lib := c.add("movies", movies)
	c.add("tv", shows)

	views := c.list("/UserViews")
	if views.names() != "movies,tv" || views.Items[1].CollectionType != "tvshows" {
		t.Fatalf("views = %+v", views)
	}
	m, tv := views.Items[0].Id, views.Items[1].Id
	if got := c.list("/Items?ParentId=" + m + "&SortBy=ProductionYear&SortOrder=Descending").names(); got != "Up,Heat" {
		t.Errorf("movies = %s", got)
	}
	var user struct{ Id string }
	c.do("GET", "/Users/Me", nil, 200, &user)
	crime := c.list("/Users/" + user.Id + "/Items?recursive=true&includeItemTypes=Movie,Series&genres=crime&fields=Genres,ProviderIds")
	if crime.names() != "Heat" || crime.Items[0].ProviderIds["Tmdb"] != "949" || crime.Items[0].GenreItems[0].Name != "Crime" {
		t.Fatalf("crime = %+v", crime)
	}
	if got := c.list("/Items?recursive=true&genreIds=" + crime.Items[0].GenreItems[0].Id).names(); got != "Heat" {
		t.Errorf("by genre id = %s", got)
	}
	if got := c.list("/Items?searchTerm=wire").names(); got != "The Wire" {
		t.Errorf("search = %s", got)
	}
	if got := c.list("/Items?ids=" + crime.Items[0].Id + "&ids=nonsense").names(); got != "Heat" {
		t.Errorf("by id = %s", got)
	}

	show := c.list("/Items?parentId=" + tv).Items[0]
	if show.Type != "Series" || *show.UserData.UnplayedItemCount != 4 {
		t.Fatalf("show = %+v", show)
	}
	if got := c.list("/Shows/" + show.Id + "/Seasons").names(); got != "Season 1,Season 2,Specials" {
		t.Errorf("seasons = %s", got)
	}
	eps := c.list("/Shows/" + show.Id + "/Episodes")
	if eps.TotalRecordCount != 4 || eps.Items[1].SeriesName != "The Wire" || *eps.Items[1].IndexNumber != 2 || *eps.Items[1].ParentIndexNumber != 1 {
		t.Fatalf("episodes = %+v", eps)
	}
	near := c.list("/Shows/" + show.Id + "/Episodes?adjacentTo=" + eps.Items[1].Id)
	if near.TotalRecordCount != 3 || near.Items[2].Id != eps.Items[2].Id {
		t.Errorf("next to an episode = %+v", near)
	}
	if got := c.list("/Shows/NextUp?seriesId=" + show.Id); got.Items[0].Id != eps.Items[0].Id {
		t.Errorf("first next up = %+v", got)
	}

	var data jellyfin.UserData
	c.do("POST", "/UserPlayedItems/"+eps.Items[0].Id, nil, 200, &data)
	if !data.Played {
		t.Error("not marked as played")
	}
	if got := c.list("/Shows/NextUp"); len(got.Items) != 1 || got.Items[0].Id != eps.Items[1].Id {
		t.Errorf("next up = %+v", got)
	}
	if got := c.list("/Items?recursive=true&includeItemTypes=Episode&isPlayed=false"); got.TotalRecordCount != 3 {
		t.Errorf("unwatched = %d", got.TotalRecordCount)
	}
	c.do("POST", "/UserPlayedItems/"+show.Id, nil, 200, &data)
	if got := c.list("/Items?recursive=true&includeItemTypes=Series&filters=IsUnplayed"); !data.Played || got.TotalRecordCount != 0 {
		t.Errorf("a watched show is still unwatched")
	}
	c.do("POST", "/UserFavoriteItems/"+show.Id, nil, 200, &data)
	if got := c.list("/Items?recursive=true&filters=IsFavorite").names(); got != "The Wire" || !data.IsFavorite {
		t.Errorf("favourites = %s", got)
	}
	var latest []jellyfin.Item
	c.do("GET", "/Items/Latest?parentId="+m, nil, 200, &latest)
	if len(latest) != 2 {
		t.Errorf("latest = %+v", latest)
	}
	for _, p := range []string{"/Items/Counts", "/Items/Filters", "/Items/Filters2", "/Genres", "/Studios", "/Persons", "/Search/Hints?searchTerm=heat", "/Items/Suggestions",
		"/Items/" + show.Id + "/Similar", "/Items/" + eps.Items[0].Id + "/Ancestors", "/Items/" + eps.Items[0].Id, "/Items/" + m, "/System/Info", "/UserItems/Resume", "/Library/VirtualFolders",
		"/Items?recursive=true&sortBy=DateLastContentAdded,SeriesSortName,IsPlayed,Random&sortOrder=Descending,Ascending"} {
		c.do("GET", p, nil, 200, nil)
	}
	c.do("GET", "/Items/Nothing/Here", nil, 404, nil)

	c.do("POST", "/DisplayPreferences/home?client=test", map[string]any{"CustomPrefs": map[string]string{"a": "b"}, "SortBy": "Name"}, 204, nil)
	var prefs struct {
		SortBy      string
		CustomPrefs map[string]string
	}
	c.do("GET", "/DisplayPreferences/home?client=test", nil, 200, &prefs)
	if prefs.SortBy != "Name" || prefs.CustomPrefs["a"] != "b" {
		t.Errorf("prefs = %+v", prefs)
	}

	// Someone with one library sees nothing of the other, whatever they ask for.
	c.do("POST", "/api/users", auth.UserInput{Name: "Kid", Email: "kid@example.com", Password: "password2", Role: auth.RoleChild, Libraries: []int64{lib.ID}}, 201, nil)
	c.login("Kid", "password2")
	if got := c.list("/UserViews").names(); got != "movies" {
		t.Errorf("a child sees %s", got)
	}
	for _, p := range []string{"/Items?recursive=true&includeItemTypes=Series,Episode", "/Items?ids=" + show.Id, "/Items?recursive=true&parentId=" + show.Id, "/Shows/" + show.Id + "/Episodes", "/Shows/NextUp?seriesId=" + show.Id, "/Items/" + eps.Items[0].Id + "/Similar"} {
		if got := c.list(p); len(got.Items) != 0 {
			t.Errorf("%s shows a child %s", p, got.names())
		}
	}
	for _, p := range []string{"/Items/" + show.Id, "/Items/" + show.Id + "/Images/Primary", "/Videos/" + eps.Items[0].Id + "/stream?static=true", "/Items/" + eps.Items[0].Id + "/PlaybackInfo", "/UserItems/" + show.Id + "/UserData"} {
		c.do("GET", p, nil, 404, nil)
	}
}

// appProfile can play h264 and aac in mp4, up to a bitrate.
func appProfile(bitrate int) map[string]any {
	return map[string]any{"MaxStreamingBitrate": bitrate, "DeviceProfile": map[string]any{
		"DirectPlayProfiles": []any{map[string]any{"Type": "Video", "Container": "mp4,m4v", "VideoCodec": "h264", "AudioCodec": "aac"}},
		"CodecProfiles":      []any{map[string]any{"Type": "Video", "Codec": "h264", "Conditions": []any{map[string]any{"Condition": "LessThanEqual", "Property": "VideoBitDepth", "Value": "8"}}}},
		"SubtitleProfiles":   []any{map[string]any{"Format": "srt", "Method": "External"}},
	}}
}

type info struct {
	MediaSources  []jellyfin.MediaSource
	PlaySessionId string
}

func TestPlay(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	c := start(t)
	dir := t.TempDir()
	make := func(name string, args ...string) {
		t.Helper()
		// The frame rate of most films, which does not divide into whole seconds.
		all := append([]string{"-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x240:r=24000/1001:d=61", "-f", "lavfi", "-i", "sine=d=61", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac"}, args...)
		if out, err := exec.Command("ffmpeg", append(all, filepath.Join(dir, name))...).CombinedOutput(); err != nil {
			t.Fatalf("make a test video: %v %s", err, out)
		}
	}
	make("Direct (2020).mp4")
	make("Other (2021).mkv")
	write(t, "1\n00:00:01,000 --> 00:00:02,000\nHello\n", dir, "Other (2021).en.srt")
	c.add("movies", dir)
	all := c.list("/Items?recursive=true&includeItemTypes=Movie&fields=MediaSources")
	direct, other := all.Items[0], all.Items[1]
	if len(other.MediaSources) != 1 || other.MediaSources[0].MediaStreams[0].Width != 320 {
		t.Fatalf("sources = %+v", other.MediaSources)
	}

	var p info
	c.do("POST", "/Items/"+direct.Id+"/PlaybackInfo", appProfile(100_000_000), 200, &p)
	if !p.MediaSources[0].SupportsDirectPlay || p.MediaSources[0].TranscodingUrl != "" {
		t.Fatalf("source = %+v", p.MediaSources[0])
	}
	token := c.token
	c.token = "" // as many apps do
	if code, h, body := c.fetch("GET", "/Videos/"+direct.Id+"/stream?static=true&mediaSourceId="+direct.Id, nil, "Range", "bytes=0-99"); code != 206 || len(body) != 100 || h.Get("Content-Type") != "video/mp4" {
		t.Errorf("direct: %d %d bytes %s", code, len(body), h.Get("Content-Type"))
	}
	if code, h, _ := c.fetch("GET", "/Items/"+direct.Id+"/Images/Primary?maxWidth=100", nil); code != 200 || h.Get("Content-Type") != "image/jpeg" {
		t.Errorf("picture: %d %s", code, h.Get("Content-Type"))
	}
	c.token = token

	c.do("POST", "/Items/"+other.Id+"/PlaybackInfo", appProfile(100_000_000), 200, &p)
	src := p.MediaSources[0]
	if src.SupportsDirectPlay || src.TranscodingUrl == "" {
		t.Fatalf("source = %+v", src)
	}
	sub := src.MediaStreams[len(src.MediaStreams)-1]
	if code, _, body := c.fetch("GET", sub.DeliveryUrl, nil); code != 200 || !strings.Contains(string(body), "00:00:01,000 --> 00:00:02,000\nHello") {
		t.Errorf("subtitle %+v: %d %q", sub, code, body)
	}

	main := strings.Replace(src.TranscodingUrl, "master.m3u8", "main.m3u8", 1)
	_, _, list := c.fetch("GET", main, nil)
	if n := strings.Count(string(list), "#EXTINF"); n != 16 {
		t.Fatalf("%d parts in %s", n, list)
	}
	part := func(name string) []byte {
		t.Helper()
		code, _, body := c.fetch("GET", strings.Replace(main, "main.m3u8", "hls1/main/"+name+".mp4", 1), nil)
		if code != 200 {
			t.Fatalf("part %s: %d %s", name, code, body)
		}
		return body
	}
	head := part("init")
	// Each part starts where the list says, in order and after jumping about.
	for _, n := range []int{0, 1, 2, 10, 11, 15, 14, 3} {
		file := filepath.Join(t.TempDir(), "part.mp4")
		if err := os.WriteFile(file, append(append([]byte{}, head...), part(fmt.Sprint(n))...), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "frame=pts_time", "-of", "csv=p=0", file).Output()
		if err != nil {
			t.Fatal(err)
		}
		var first float64
		fmt.Sscan(strings.Trim(strings.SplitN(string(out), "\n", 2)[0], ","), &first)
		if d := first - float64(n*4); d < -0.1 || d > 0.15 {
			t.Errorf("part %d starts at %.3f", n, first)
		}
		if frames := strings.Count(strings.TrimSpace(string(out)), "\n") + 1; n < 15 && frames < 94 || n < 14 && frames > 98 {
			t.Errorf("part %d has %d frames", n, frames)
		}
	}

	c.do("POST", "/Sessions/Playing", map[string]any{"ItemId": other.Id, "PositionTicks": 0, "PlaySessionId": p.PlaySessionId}, 204, nil)
	c.do("POST", "/Sessions/Playing/Progress", map[string]any{"ItemId": other.Id, "PositionTicks": 300_000_000, "PlaySessionId": p.PlaySessionId}, 204, nil)
	c.do("POST", "/Sessions/Playing/Stopped", map[string]any{"ItemId": other.Id, "PositionTicks": 310_000_000, "PlaySessionId": p.PlaySessionId}, 204, nil)
	resume := c.list("/UserItems/Resume?mediaTypes=Video")
	if resume.names() != "Other" || resume.Items[0].UserData.PlaybackPositionTicks != 310_000_000 {
		t.Errorf("resume = %+v", resume)
	}
	c.do("GET", "/Videos/"+strings.Repeat("0", 32)+"/stream", nil, 404, nil)
}
