package music_test

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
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
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/music"
	"github.com/asticore/videoplus/internal/server"
)

const (
	artistID = "aaaaaaaa-0000-4000-8000-000000000001"
	firstID  = "bbbbbbbb-0000-4000-8000-000000000001"
	secondID = "bbbbbbbb-0000-4000-8000-000000000002"
	liveID   = "bbbbbbbb-0000-4000-8000-000000000003"
)

// world is a whole server with stand-ins for every outside service.
type world struct {
	t     *testing.T
	url   string
	token string
	web   *httptest.Server
	music string
	lib   int64
	dl    string

	mu       sync.Mutex
	releases []string
	torrents map[string]map[string]any
	asked    []string // of the indexer
	lyrics   int      // how often lyrics were asked for
}

func newWorld(t *testing.T) *world {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg is not installed")
	}
	w := &world{t: t, torrents: map[string]map[string]any{}, music: t.TempDir(), dl: t.TempDir()}
	w.web = httptest.NewServer(http.HandlerFunc(w.serve))
	music.Point(w.web.URL)
	s, err := server.New(t.Context(), config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(testLog{t}, &slog.HandlerOptions{Level: slog.LevelWarn})), module.All())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	app := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		app.Close()
		cancel()
		<-done
		s.Close()
		w.web.Close()
	})
	w.url = app.URL
	var in auth.Login
	w.do("POST", "/api/setup", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	w.token = in.Token
	w.do("PUT", "/api/modules/music", server.ModuleInput{Enabled: true}, 200, nil)
	return w
}

func (w *world) library() {
	w.t.Helper()
	var l library.Library
	w.do("POST", "/api/libraries", library.LibraryInput{Name: "Music", Kind: "music", Folders: []library.Folder{{Path: w.music}}}, 201, &l)
	w.lib = l.ID
}

type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

func hashOf(name string) string {
	h := sha1.Sum([]byte(fmt.Sprintf("d4:name%d:%se", len(name), name)))
	return hex.EncodeToString(h[:])
}

func (w *world) serve(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	const credit = `"artist-credit":[{"name":"The Testers","artist":{"id":"` + artistID + `","name":"The Testers"}}]`
	const first = `{"id":"` + firstID + `","title":"First Light","first-release-date":"2001-05","primary-type":"Album",` + credit + `}`
	const second = `{"id":"` + secondID + `","title":"Second Wind","first-release-date":"2004","primary-type":"Album",` + credit + `}`
	const live = `{"id":"` + liveID + `","title":"First Light Live","first-release-date":"2005","primary-type":"Album","secondary-types":["Live"],` + credit + `}`
	q := r.URL.Query()
	switch p := r.URL.Path; {
	case p == "/mb/artist":
		fmt.Fprint(rw, `{"artists":[{"id":"`+artistID+`","name":"The Testers","type":"Group","country":"GB","life-span":{"begin":"1999"}}]}`)
	case p == "/mb/artist/"+artistID:
		fmt.Fprint(rw, `{"id":"`+artistID+`","name":"The Testers","aliases":[{"name":"Testers UK"}],"genres":[{"name":"rock","count":3}]}`)
	case p == "/mb/release-group" && q.Get("query") != "":
		if strings.Contains(q.Get("query"), `"First Light"`) {
			fmt.Fprint(rw, `{"release-groups":[`+live+`,`+first+`]}`)
			return
		}
		fmt.Fprint(rw, `{"release-groups":[]}`)
	case p == "/mb/release-group":
		fmt.Fprint(rw, `{"release-group-count":3,"release-groups":[`+first+`,`+second+`,`+live+`]}`)
	case p == "/mb/release-group/"+secondID:
		fmt.Fprint(rw, second)
	case p == "/mb/release":
		fmt.Fprint(rw, `{"release-count":2,"releases":[{"release-group":{"id":"`+secondID+`"},"media":[{"format":"CD","track-count":2},{"format":"DVD-Video","track-count":9}]},{"release-group":{"id":"`+secondID+`"},"media":[{"format":"CD","track-count":3}]}]}`)
	case p == "/caa/release-group/"+firstID+"/front-500", p == "/caa/release-group/"+secondID+"/front-500":
		rw.Write(picture())
	case p == "/lrc/get":
		w.lyrics++
		if q.Get("track_name") != "Tone 1" || q.Get("artist_name") != "The Testers" || q.Get("duration") != "3" {
			rw.WriteHeader(404)
			return
		}
		fmt.Fprint(rw, `{"syncedLyrics":"[00:01.00]La la","plainLyrics":"La la"}`)
	case p == "/ix/api":
		if q.Get("t") == "caps" {
			fmt.Fprint(rw, `<caps><limits max="100" default="100"/><searching><search available="yes" supportedParams="q"/><music-search available="yes" supportedParams="q,artist,album"/></searching><categories/></caps>`)
			return
		}
		w.asked = append(w.asked, r.URL.RawQuery)
		fmt.Fprint(rw, `<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>`)
		for _, name := range w.releases {
			fmt.Fprintf(rw, `<item><title>%s</title><guid>%s</guid><link>%s/dl?name=%s</link><size>300000000</size><pubDate>Sat, 26 Dec 2026 10:00:00 +0000</pubDate><torznab:attr name="seeders" value="20"/></item>`, name, name, w.web.URL, url.QueryEscape(name))
		}
		fmt.Fprint(rw, `</channel></rss>`)
	case p == "/dl":
		name := q.Get("name")
		fmt.Fprintf(rw, "d4:infod4:name%d:%see", len(name), name)
	case p == "/qb/api/v2/app/version":
		fmt.Fprint(rw, "v5.0.0")
	case p == "/qb/api/v2/torrents/add":
		f, _, err := r.FormFile("torrents")
		if err != nil {
			rw.WriteHeader(400)
			return
		}
		raw, _ := io.ReadAll(f)
		s := string(raw)
		name := s[strings.LastIndex(s, ":")+1 : len(s)-2]
		w.torrents[hashOf(name)] = map[string]any{"hash": hashOf(name), "name": name, "state": "downloading", "size": 1000, "amount_left": 1000, "content_path": filepath.Join(w.dl, name), "category": r.FormValue("category")}
		fmt.Fprint(rw, "Ok.")
	case p == "/qb/api/v2/torrents/info":
		l := []map[string]any{}
		for _, x := range w.torrents {
			l = append(l, x)
		}
		json.NewEncoder(rw).Encode(l)
	case strings.HasPrefix(p, "/qb/"):
	default:
		rw.WriteHeader(404)
	}
}

func (w *world) fetch(path, token, byteRange string) (int, http.Header, []byte) {
	w.t.Helper()
	req, err := http.NewRequest("GET", w.url+path, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	return res.StatusCode, res.Header, body
}

func (w *world) do(method, path string, body any, want int, out any) {
	w.t.Helper()
	w.as(w.token, method, path, body, want, out)
}

func (w *world) as(token, method, path string, body any, want int, out any) {
	w.t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(method, w.url+path, bytes.NewReader(raw))
	if err != nil {
		w.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		w.t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, want, got)
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			w.t.Fatalf("%s %s: %v: %s", method, path, err, got)
		}
	}
}

func (w *world) until(what string, ok func() bool) {
	w.t.Helper()
	for range 1200 {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	w.t.Fatalf("still waiting until %s", what)
}

func picture() []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 40, 40)), nil); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// tone writes three seconds of sound with these tags.
func tone(t *testing.T, file string, args ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	args = slices.Concat([]string{"-v", "error", "-y", "-f", "lavfi", "-i", "sine=frequency=330:sample_rate=44100:duration=3"}, args, []string{file})
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func meta(kv ...string) []string {
	var out []string
	for _, x := range kv {
		out = append(out, "-metadata", x)
	}
	return out
}

func TestLibraryAndPlayer(t *testing.T) {
	w := newWorld(t)
	dir := filepath.Join(w.music, "The Testers", "First Light")
	tags := []string{"artist=The Testers", "album=First Light", "date=2001", "genre=Rock"}
	tone(t, filepath.Join(dir, "01.flac"), meta(append(tags, "title=Tone 1", "track=1/2")...)...)
	tone(t, filepath.Join(dir, "02.mp3"), append(meta(append(tags, "title=Tone 2", "track=2/2")...), "-b:a", "320k")...)
	tone(t, filepath.Join(w.music, "The Testers", "Demo Tapes", "01 - Basement.m4a"))
	if err := os.WriteFile(filepath.Join(dir, "02.lrc"), []byte("[00:00.50]Beside the file"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.library()
	var albums music.AlbumPage
	w.until("the album is matched and has a cover", func() bool {
		w.do("GET", "/api/music/albums", nil, 200, &albums)
		i := slices.IndexFunc(albums.Albums, func(a music.Album) bool { return a.Title == "First Light" })
		return i >= 0 && albums.Total == 2 && albums.Albums[i].Matched && albums.Albums[i].Image
	})
	i := slices.IndexFunc(albums.Albums, func(a music.Album) bool { return a.Title == "First Light" })
	demo, a := albums.Albums[1-i], albums.Albums[i]
	if a.Kind != "album" || a.Year != 2001 || a.Artist != "The Testers" {
		t.Errorf("%+v", a)
	}
	if code, h, _ := w.fetch(fmt.Sprintf("/api/items/%d/image/poster", a.ID), w.token, ""); code != 200 || h.Get("Content-Type") != "image/jpeg" {
		t.Errorf("cover: %d %s", code, h.Get("Content-Type"))
	}
	var artists music.ArtistPage
	w.until("the artist has a picture", func() bool {
		w.do("GET", "/api/music/artists?search=test", nil, 200, &artists)
		return artists.Total == 1 && artists.Artists[0].Image && artists.Artists[0].Albums == 2
	})
	var d music.AlbumDetail
	w.do("GET", fmt.Sprintf("/api/music/albums/%d", a.ID), nil, 200, &d)
	if len(d.Songs) != 2 || d.Songs[0].Title != "Tone 1" || d.Songs[0].Codec != "flac" || d.Songs[1].Number != 2 || len(d.Genres) != 1 {
		t.Fatalf("%+v", d)
	}

	// Every song has its exact length, so that the next one can follow at once.
	for _, s := range d.Songs {
		var p music.Parts
		w.do("GET", fmt.Sprintf("/api/music/files/%d/parts", s.FileID), nil, 200, &p)
		if len(p.Parts) == 0 || p.Init == 0 || p.Parts[0].From != p.Init || p.Parts[0].At != 0 {
			t.Fatalf("%s: %+v", s.Title, p)
		}
		code, h, body := w.fetch(p.URL, w.token, fmt.Sprintf("bytes=0-%d", p.Parts[len(p.Parts)-1].To))
		if code != 206 || h.Get("Content-Type") != "audio/mp4" || int64(len(body)) != p.Parts[len(p.Parts)-1].To+1 {
			t.Fatalf("%s: %d %v %d bytes", s.Title, code, h, len(body))
		}
		f := filepath.Join(t.TempDir(), "x.mp4")
		if err := os.WriteFile(f, body, 0o644); err != nil {
			t.Fatal(err)
		}
		pcm, err := exec.Command("ffmpeg", "-v", "error", "-i", f, "-f", "s16le", "-ac", "1", "-").Output()
		if sec := float64(len(pcm)) / 2 / 44100; err != nil || math.Abs(sec-3) > 0.0005 {
			t.Errorf("%s is %f seconds: %v", s.Title, sec, err)
		}
	}

	// Lyrics: online with times, and from the file next to the song.
	var l music.Lyrics
	for range 2 {
		w.do("GET", fmt.Sprintf("/api/music/songs/%d/lyrics", d.Songs[0].ID), nil, 200, &l)
	}
	if !l.Timed || l.From != "online" || l.Lines[0].Text != "La la" || w.lyrics != 1 {
		t.Errorf("%+v, asked %d times", l, w.lyrics)
	}
	w.do("GET", fmt.Sprintf("/api/music/songs/%d/lyrics", d.Songs[1].ID), nil, 200, &l)
	if l.From != "file" || w.lyrics != 1 {
		t.Errorf("%+v", l)
	}

	// Plays count, and songs stay out of Continue watching.
	w.do("POST", fmt.Sprintf("/api/music/songs/%d/played", d.Songs[1].ID), nil, 204, nil)
	w.do("POST", fmt.Sprintf("/api/music/songs/%d/played", d.Songs[1].ID), nil, 204, nil)
	var songs music.SongPage
	w.do("GET", "/api/music/songs?sort=played", nil, 200, &songs)
	if songs.Total != 1 || songs.Songs[0].Plays != 2 {
		t.Errorf("%+v", songs)
	}
	w.do("GET", "/api/music/albums?sort=played", nil, 200, &albums)
	if albums.Total != 1 || albums.Albums[0].ID != a.ID {
		t.Errorf("%+v", albums)
	}
	var home struct{ Continue, NextUp []library.Item }
	w.do("GET", "/api/home", nil, 200, &home)
	if len(home.Continue)+len(home.NextUp) != 0 {
		t.Errorf("%+v", home)
	}
	w.do("GET", "/api/music/songs?search=basement%20demo&sort=random", nil, 200, &songs)
	if songs.Total != 1 {
		t.Errorf("%+v", songs)
	}

	// A person can correct the match.
	w.do("PUT", fmt.Sprintf("/api/music/albums/%d/match", demo.ID), music.MatchInput{ID: secondID}, 204, nil)
	w.do("GET", fmt.Sprintf("/api/music/albums/%d", demo.ID), nil, 200, &d)
	if !d.Matched || !d.Image || d.Year != 2004 {
		t.Errorf("%+v", d)
	}
	w.do("PUT", fmt.Sprintf("/api/music/albums/%d/match", demo.ID), music.MatchInput{ID: "nonsense"}, 400, nil)

	// Someone without this library sees and plays nothing.
	w.do("POST", "/api/users", auth.UserInput{Name: "Other", Email: "other@example.com", Password: "password2", Role: auth.RoleMember}, 201, nil)
	var other auth.Login
	w.as("", "POST", "/api/auth/login", auth.Credentials{Name: "Other", Password: "password2"}, 200, &other)
	w.as(other.Token, "GET", "/api/music/songs", nil, 200, &songs)
	if songs.Total != 0 {
		t.Error("another user sees the songs")
	}
	for _, p := range []string{"albums/%d", "artists/%d", "songs/%d/lyrics"} {
		id := map[string]int64{"albums/%d": a.ID, "artists/%d": a.ArtistID, "songs/%d/lyrics": 3}[p]
		w.as(other.Token, "GET", "/api/music/"+fmt.Sprintf(p, id), nil, 404, nil)
	}
	for _, p := range []string{"parts", "audio"} {
		if code, _, _ := w.fetch("/api/music/files/1/"+p, other.Token, ""); code != 404 {
			t.Errorf("another user got %s: %d", p, code)
		}
	}
	w.as(other.Token, "PUT", fmt.Sprintf("/api/music/albums/%d/match", a.ID), music.MatchInput{}, 403, nil)

	// Subsonic apps: their own password, and the same access as in the web app.
	var mine, theirs music.Apps
	w.do("POST", "/api/music/apps", nil, 200, &mine)
	w.as(other.Token, "POST", "/api/music/apps", nil, 200, &theirs)
	sub := func(name, password, method, extra string) string {
		sum := md5.Sum([]byte(password + "salt"))
		code, _, body := w.fetch("/api/music/rest/"+method+".view?f=json&v=1.16.1&c=test&s=salt&u="+name+"&t="+hex.EncodeToString(sum[:])+extra, "", "")
		if code != 200 {
			t.Fatalf("%s: %d %s", method, code, body)
		}
		return string(body)
	}
	id := fmt.Sprint(a.ID)
	for method, want := range map[string]string{
		"ping": `"status":"ok"`, "getArtists": "The Testers", "getIndexes": "The Testers", "getMusicFolders": `"name":"Music"`,
		"getAlbumList2&type=newest": "First Light", "getAlbumList&type=frequent": "First Light", "getAlbumList2&type=recent": "First Light",
		"getAlbumList2&type=byGenre&genre=Rock": "First Light", "getRandomSongs": "Tone 1", "getGenres": `"value":"Rock"`,
		"search3&query=tone": "Tone 2", "getAlbum&id=" + id: `"songCount":2`, "getMusicDirectory&id=" + id: "Tone 1",
		"getArtist&id=" + fmt.Sprint(a.ArtistID): "First Light", "getUser": `"streamRole":true`,
	} {
		name, extra, _ := strings.Cut(method, "&")
		if got := sub("Admin", mine.Password, name, "&"+extra); !strings.Contains(got, want) {
			t.Errorf("%s: %s", method, got)
		}
	}
	var list struct {
		Response struct {
			Album struct {
				Song []struct{ ID, CoverArt, Suffix string }
			}
		} `json:"subsonic-response"`
	}
	if err := json.Unmarshal([]byte(sub("Admin", mine.Password, "getAlbum", "&id="+id)), &list); err != nil || len(list.Response.Album.Song) != 2 {
		t.Fatalf("%v %+v", err, list)
	}
	first, second := list.Response.Album.Song[0], list.Response.Album.Song[1]
	if got := sub("Admin", mine.Password, "stream", "&id="+first.ID); !strings.HasPrefix(got, "fLaC") {
		t.Error("not the song as it is")
	}
	if got := sub("Admin", mine.Password, "stream", "&format=mp3&id="+first.ID); strings.HasPrefix(got, "fLaC") || len(got) < 1000 {
		t.Errorf("not converted: %d bytes", len(got))
	}
	if got := sub("Admin", mine.Password, "getCoverArt", "&id="+first.CoverArt); len(got) < 100 {
		t.Errorf("cover: %s", got)
	}
	if got := sub("Admin", mine.Password, "scrobble", "&id="+second.ID); !strings.Contains(got, `"status":"ok"`) {
		t.Error(got)
	}
	if got := sub("Admin", "wrong", "ping", ""); !strings.Contains(got, `"code":40`) {
		t.Error(got)
	}
	if code, _, body := w.fetch("/api/music/rest/ping?u=Admin&p="+mine.Password, "", ""); code != 200 || !strings.Contains(string(body), `status="ok"`) {
		t.Errorf("%d %s", code, body)
	}
	for _, method := range []string{"stream", "getSong", "getAlbum", "getCoverArt"} {
		x := first.ID
		if method == "getAlbum" || method == "getCoverArt" {
			x = id
		}
		if got := sub("Other", theirs.Password, method, "&id="+x); !strings.Contains(got, `"code":70`) {
			t.Errorf("another user: %s gave %.200s", method, got)
		}
	}
	if got := sub("Other", theirs.Password, "search3", "&query="); strings.Contains(got, "Tone") || strings.Contains(got, "Testers") {
		t.Errorf("another user finds %s", got)
	}
	w.do("DELETE", "/api/music/apps", nil, 204, nil)
	if got := sub("Admin", mine.Password, "ping", ""); !strings.Contains(got, `"code":40`) {
		t.Error("still signed in")
	}
}

func TestFollowArtist(t *testing.T) {
	w := newWorld(t)
	w.do("PUT", "/api/modules/arr", server.ModuleInput{Enabled: true}, 200, nil)
	tone(t, filepath.Join(w.music, "Testers", "First Light", "01 Tone.flac"), meta("artist=The Testers", "album=First Light", "title=Tone", "track=1")...)
	w.library()
	w.until("the library is scanned and matched", func() bool {
		var p music.AlbumPage
		w.do("GET", "/api/music/albums", nil, 200, &p)
		return p.Total == 1 && p.Albums[0].Matched
	})
	w.do("POST", "/api/arr/indexers", indexer.Config{Name: "Tracker", Protocol: indexer.Torrent, URL: w.web.URL + "/ix", Enabled: true, RSS: true, Search: true}, 201, nil)
	w.do("POST", "/api/arr/clients", download.Config{Kind: "qbittorrent", URL: w.web.URL + "/qb", Enabled: true}, 201, nil)
	const want = "The_Testers-Second_Wind-WEB-FLAC-2004-GRP"
	w.mu.Lock()
	w.releases = []string{"The Testers - Second Wind Live [FLAC]", "The Testers - Second Wind (2004) [MP3 128]", "Testers Tribute - Second Wind [FLAC]", want, "The Testers - First Light (2001) [FLAC]"}
	w.mu.Unlock()

	var found []arr.Lookup
	w.do("GET", "/api/arr/lookup?kind=music&term=testers", nil, 200, &found)
	if len(found) != 1 || found[0].Overview != "Group, GB, since 1999" {
		t.Fatalf("%+v", found)
	}
	var a arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "music", IDs: found[0].IDs, Search: true}, 201, &a)
	detail := func() arr.TitleDetail {
		var d arr.TitleDetail
		w.do("GET", fmt.Sprintf("/api/arr/titles/%d", a.ID), nil, 200, &d)
		return d
	}
	d := detail()
	slices.SortFunc(d.UnitList, func(a, b arr.Unit) int { return strings.Compare(a.Released, b.Released) })
	if len(d.UnitList) != 2 || d.Have != 1 || d.UnitList[0].File == nil || d.UnitList[0].File.Quality != "FLAC" || d.UnitList[1].Extra["files"] != "2" {
		t.Fatalf("live albums are left out, and the one that is there is used: %+v", d.UnitList)
	}

	w.until("it is downloading", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.torrents[hashOf(want)] != nil
	})
	tone(t, filepath.Join(w.dl, want, "01-a.flac"), meta("artist=The Testers", "title=One: More?", "track=1")...)
	tone(t, filepath.Join(w.dl, want, "02-b.flac"), meta("artist=The Testers", "title=Two", "track=2")...)
	if err := os.WriteFile(filepath.Join(w.dl, want, "cover.jpg"), picture(), 0o644); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	if n := len(w.torrents); n != 1 {
		t.Errorf("%d downloads, want 1", n)
	}
	if !slices.ContainsFunc(w.asked, func(q string) bool { return strings.Contains(q, "t=music") && strings.Contains(q, "album=Second+Wind") }) {
		t.Errorf("asked %q", w.asked)
	}
	w.torrents[hashOf(want)]["state"], w.torrents[hashOf(want)]["amount_left"] = "stalledUP", 0
	w.mu.Unlock()
	w.until("the album is imported", func() bool { return detail().Have == 2 })
	base := filepath.Join(w.music, "Testers", "Second Wind (2004)")
	for _, f := range []string{"01 - One - More.flac", "02 - Two.flac", "cover.jpg"} {
		if _, err := os.Stat(filepath.Join(base, f)); err != nil {
			got, _ := filepath.Glob(filepath.Join(w.music, "*", "*", "*"))
			t.Fatalf("%v in %q", err, got)
		}
	}
	w.until("the library shows it", func() bool {
		var p music.AlbumPage
		w.do("GET", "/api/music/albums?search=second", nil, 200, &p)
		return p.Total == 1 && p.Albums[0].Artist == "The Testers"
	})
}

func TestWriteTags(t *testing.T) {
	w := newWorld(t)
	dir := filepath.Join(w.music, "The Testers", "First Light")
	tags := []string{"artist=The Testers", "album=First Light", "date=2001"}
	files := []string{filepath.Join(dir, "01.flac"), filepath.Join(dir, "02.mp3")}
	tone(t, files[0], meta(append(tags, "title=Tone 1", "track=1/2", "composer=Somebody")...)...)
	tone(t, files[1], meta(append(tags, "title=Tone 2", "track=2/2", "composer=Somebody")...)...)
	w.library()
	var songs music.SongPage
	w.until("the songs are there", func() bool {
		w.do("GET", "/api/music/songs?sort=title", nil, 200, &songs)
		return songs.Total == 2
	})
	album := songs.Songs[0].AlbumID
	probe := func(f string, args ...string) string {
		out, err := exec.Command(args[0], append(args[1:], f)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	sound := func(f string) string {
		out, err := exec.Command("ffmpeg", "-v", "error", "-i", f, "-map", "0:a", "-c", "copy", "-f", "md5", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	read := func(f string) string {
		return strings.ToLower(probe(f, "ffprobe", "-v", "error", "-show_entries", "format_tags", "-of", "default=nk=0:nw=1"))
	}
	was := []string{sound(files[0]), sound(files[1])}

	w.do("PUT", fmt.Sprintf("/api/items/%d/details", album), map[string]any{"title": "Első fény"}, 204, nil)
	var p music.Retags
	w.do("POST", "/api/music/tags/preview", music.RetagInput{IDs: []int64{album}, Fields: []string{"album", "title"}}, 200, &p)
	if len(p.Files) != 2 || len(p.Files[0].Changes) != 1 || p.Files[0].Changes[0] != (music.RetagChange{Field: "album", From: "First Light", To: "Első fény"}) {
		t.Fatalf("preview: %+v", p)
	}
	both := music.RetagFiles{Files: []int64{p.Files[0].ID, p.Files[1].ID}, Fields: []string{"album"}}
	var did []music.Retag
	w.do("POST", "/api/music/tags", both, 200, &did)
	for i, f := range files {
		if !did[i].Done || !strings.Contains(read(f), "tag:album=első fény") || !strings.Contains(read(f), "tag:composer=somebody") || sound(f) != was[i] {
			t.Errorf("%+v\n%s", did[i], read(f))
		}
	}
	w.do("POST", fmt.Sprintf("/api/libraries/%d/scan", w.lib), nil, 204, nil)
	w.do("POST", "/api/music/tags/undo", both, 200, &did)
	for i, f := range files {
		if !did[i].Done || !strings.Contains(read(f), "tag:album=first light") || sound(f) != was[i] {
			t.Errorf("undo: %+v\n%s", did[i], read(f))
		}
	}
	w.do("POST", "/api/music/tags/undo", both, 200, &did)
	if did[0].Done || did[0].Problem == "" {
		t.Errorf("undone twice: %+v", did[0])
	}
	w.do("GET", "/api/music/songs?sort=title", nil, 200, &songs)
	if songs.Total != 2 || songs.Songs[0].AlbumID != album {
		t.Errorf("the songs moved: %+v", songs)
	}
}
