package arr_test

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
	"github.com/asticore/videoplus/internal/server"
)

// world is a whole server with stand-ins for every outside service.
type world struct {
	t      *testing.T
	url    string
	token  string
	web    *httptest.Server
	movies string
	tv     string
	data   string
	dl     string // where the download program saves

	mu       sync.Mutex
	releases []string // offered by the indexer, as name|gigabytes
	torrents map[string]*torrent
	notices  []arr.Notice
	asked    []string                                      // indexer queries
	extra    func(http.ResponseWriter, *http.Request) bool // more stand-ins
}

type torrent struct {
	Hash     string `json:"hash"`
	Name     string `json:"name"`
	State    string `json:"state"`
	Size     int64  `json:"size"`
	Left     int64  `json:"amount_left"`
	Path     string `json:"content_path"`
	Category string `json:"category"`
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, torrents: map[string]*torrent{}, movies: t.TempDir(), tv: t.TempDir(), dl: t.TempDir(), data: t.TempDir()}
	w.web = httptest.NewServer(http.HandlerFunc(w.serve))
	arr.Point(w.web.URL)
	s, err := server.New(t.Context(), config.Config{DataDir: w.data, Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(testLog{t}, &slog.HandlerOptions{Level: slog.LevelWarn})), module.All())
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
	w.do("PUT", "/api/modules/arr", server.ModuleInput{Enabled: true}, 200, nil)
	for kind, dir := range map[string]string{"movies": w.movies, "tv": w.tv} {
		w.do("POST", "/api/libraries", library.LibraryInput{Name: kind, Kind: kind, Folders: []library.Folder{{Path: dir}}}, 201, nil)
	}
	w.do("PUT", "/api/arr/settings", map[string]any{"tmdb": "key"}, 200, nil)
	w.do("POST", "/api/arr/indexers", indexer.Config{Name: "Tracker", Protocol: indexer.Torrent, URL: w.web.URL + "/ix", APIKey: "ixkey", Enabled: true, RSS: true, Search: true}, 201, nil)
	w.do("POST", "/api/arr/clients", download.Config{Kind: "qbittorrent", URL: w.web.URL + "/qb", Enabled: true, RemoveDone: true, RemoveBad: true, Paths: []download.PathMap{{From: "/remote", To: w.dl}}}, 201, nil)
	w.do("POST", "/api/arr/notifiers", arr.Notifier{Kind: "webhook", URL: w.web.URL + "/hook", Enabled: true, Events: []string{"grabbed", "imported", "failed", "attention"}}, 201, nil)
	return w
}

type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

func torrentFile(name string) []byte {
	return []byte(fmt.Sprintf("d4:infod4:name%d:%see", len(name), name))
}

func hashOf(name string) string {
	h := sha1.Sum([]byte(fmt.Sprintf("d4:name%d:%se", len(name), name)))
	return hex.EncodeToString(h[:])
}

func (w *world) serve(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	p := r.URL.Path
	switch {
	case p == "/tmdb/search/movie":
		fmt.Fprint(rw, `{"results":[{"id":603,"title":"The Matrix","original_title":"The Matrix","release_date":"1999-03-31","poster_path":"/p.jpg","overview":"A hacker."}]}`)
	case p == "/tmdb/movie/603":
		fmt.Fprint(rw, `{"id":603,"imdb_id":"tt0133093","title":"The Matrix","original_title":"The Matrix","original_language":"en","release_date":"1999-03-31","overview":"A hacker.","runtime":136,"status":"Released",
			"genres":[{"name":"Action"}],"release_dates":{"results":[{"iso_3166_1":"US","release_dates":[{"certification":"R","release_date":"1999-03-31T00:00:00.000Z","type":3},{"release_date":"1999-09-21T00:00:00.000Z","type":5}]}]}}`)
	case p == "/tmdb/tv/77":
		if strings.Contains(r.URL.Query().Get("append_to_response"), "season/") {
			eps := func(s int) string {
				var l []string
				for n := 1; n <= 3; n++ {
					l = append(l, fmt.Sprintf(`{"season_number":%d,"episode_number":%d,"name":"Part %d","air_date":"2020-0%d-0%d","runtime":45,"overview":"Things happen."}`, s, n, n, s, n))
				}
				return `{"episodes":[` + strings.Join(l, ",") + `]}`
			}
			fmt.Fprintf(rw, `{"season/1":%s,"season/2":%s}`, eps(1), eps(2))
			return
		}
		fmt.Fprint(rw, `{"id":77,"name":"Some Show","original_name":"Some Show","original_language":"en","first_air_date":"2020-01-01","status":"Ended","episode_run_time":[45],"external_ids":{"tvdb_id":5},"seasons":[{"season_number":1},{"season_number":2}]}`)
	case p == "/ix/api":
		if r.URL.Query().Get("apikey") != "ixkey" {
			fmt.Fprint(rw, `<error code="100" description="Wrong key"/>`)
			return
		}
		if r.URL.Query().Get("t") == "caps" {
			fmt.Fprint(rw, `<caps><limits max="100" default="100"/><searching><search available="yes" supportedParams="q"/><tv-search available="yes" supportedParams="q,season,ep,tvdbid"/><movie-search available="yes" supportedParams="q,imdbid"/></searching><categories/></caps>`)
			return
		}
		w.asked = append(w.asked, r.URL.RawQuery)
		fmt.Fprint(rw, `<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>`)
		for _, x := range w.releases {
			name, gb, _ := strings.Cut(x, "|")
			var size float64
			fmt.Sscan(gb, &size)
			fmt.Fprintf(rw, `<item><title>%s</title><guid>%s</guid><link>%s/dl?name=%s&amp;passkey=SECRET</link><size>%d</size><pubDate>Sat, 26 Dec 2026 10:00:00 +0000</pubDate><torznab:attr name="seeders" value="20"/></item>`, name, name, w.web.URL, url.QueryEscape(name), int64(size*(1<<30)))
		}
		fmt.Fprint(rw, `</channel></rss>`)
	case p == "/dl":
		rw.Write(torrentFile(r.URL.Query().Get("name")))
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
		h := hashOf(name)
		w.torrents[h] = &torrent{Hash: h, Name: name, State: "downloading", Size: 1000, Left: 1000, Path: "/remote/" + name, Category: r.FormValue("category")}
		fmt.Fprint(rw, "Ok.")
	case p == "/qb/api/v2/torrents/info":
		l := []*torrent{}
		for _, x := range w.torrents {
			l = append(l, x)
		}
		json.NewEncoder(rw).Encode(l)
	case p == "/qb/api/v2/torrents/delete":
		if x := w.torrents[r.FormValue("hashes")]; x != nil && r.FormValue("deleteFiles") == "true" {
			os.RemoveAll(filepath.Join(w.dl, x.Name))
		}
		delete(w.torrents, r.FormValue("hashes"))
	case strings.HasPrefix(p, "/qb/"):
	case p == "/hook":
		var n arr.Notice
		json.NewDecoder(r.Body).Decode(&n)
		w.notices = append(w.notices, n)
		fmt.Fprint(rw, "{}")
	case w.extra != nil && w.extra(rw, r):
	default:
		w.t.Log("not expected:", p)
		rw.WriteHeader(404)
	}
}

func (w *world) do(method, path string, body any, want int, out any) {
	w.t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(method, w.url+path, bytes.NewReader(raw))
	if err != nil {
		w.t.Fatal(err)
	}
	if w.token != "" {
		req.Header.Set("Authorization", "Bearer "+w.token)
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
	if strings.Contains(string(got), "SECRET") || strings.Contains(string(got), "ixkey") {
		w.t.Errorf("%s %s shows a secret: %s", method, path, got)
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			w.t.Fatalf("%s %s: %v: %s", method, path, err, got)
		}
	}
}

func (w *world) offer(names ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.releases = names
}

func (w *world) until(what string, ok func() bool) {
	w.t.Helper()
	for range 800 {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	var q arr.QueueView
	w.do("GET", "/api/arr/queue", nil, 200, &q)
	var h []arr.HistoryEntry
	w.do("GET", "/api/arr/history", nil, 200, &h)
	w.t.Fatalf("still waiting until %s\nqueue %+v\nhistory %+v", what, q, h)
}

// torrent waits until the program has a release.
func (w *world) torrent(name string) {
	w.t.Helper()
	w.until(name+" is downloading", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.torrents[hashOf(name)] != nil
	})
}

// finish completes a download that holds these files.
func (w *world) finish(name string, files map[string][]byte) {
	w.t.Helper()
	w.torrent(name)
	for f, data := range files {
		p := filepath.Join(w.dl, name, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			w.t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			w.t.Fatal(err)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	x := w.torrents[hashOf(name)]
	x.State, x.Left = "stalledUP", 0
}

var clips sync.Map

// video makes a short video of a size, so checks on the streams are real.
func video(t *testing.T, height int) []byte {
	t.Helper()
	if v, ok := clips.Load(height); ok {
		return v.([]byte)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg is not installed")
	}
	p := filepath.Join(t.TempDir(), "v.mkv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", fmt.Sprintf("testsrc=size=%dx%d:rate=5:duration=2", height*16/9/2*2, height), "-c:v", "libx264", "-preset", "ultrafast", p).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	clips.Store(height, raw)
	return raw
}

func (w *world) title(id int64) arr.TitleDetail {
	w.t.Helper()
	var d arr.TitleDetail
	w.do("GET", fmt.Sprintf("/api/arr/titles/%d", id), nil, 200, &d)
	return d
}

func (w *world) files(dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
		if !d.IsDir() {
			r, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(r))
		}
		return nil
	})
	return out
}

func TestMovie(t *testing.T) {
	w := newWorld(t)
	var o arr.Overview
	w.do("GET", "/api/arr/overview", nil, 200, &o)
	if !o.Ready || len(o.Health) != 0 {
		t.Errorf("%+v", o)
	}
	var found []arr.Lookup
	w.do("GET", "/api/arr/lookup?kind=movies&term=matrix", nil, 200, &found)
	if len(found) != 1 || found[0].Year != 1999 {
		t.Fatal(found)
	}
	const web, blu = "The.Matrix.1999.720p.WEB-DL.H264-GRP", "The.Matrix.1999.1080p.BluRay.x264-BEST"
	w.offer(web+"|4", "The.Matrix.1999.HDCAM.x264-BAD|2", "Matrix.Something.Else.1999.1080p.BluRay.x264-X|8")
	var m arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "movies", IDs: found[0].IDs, Search: true}, 201, &m)
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "movies", IDs: found[0].IDs}, 409, nil)

	// A person sees why the others are refused.
	var res arr.ShownResults
	w.do("GET", fmt.Sprintf("/api/arr/titles/%d/releases", m.ID), nil, 200, &res)
	if len(res.Releases) != 3 {
		t.Fatalf("%+v", res)
	}

	w.finish(web, map[string][]byte{web + ".mkv": video(t, 720), web + ".en.srt": []byte("1\n00:00:01,000 --> 00:00:02,000\nHi\n"), "Sample/sample.mkv": []byte("x"), "readme.txt": []byte("x")})
	const folder = "The Matrix (1999) {tmdb-603}/"
	first := folder + "The Matrix (1999) [WEBDL-720p]-GRP"
	w.until("it is imported", func() bool { return w.title(m.ID).Have == 1 })
	got := strings.Join(w.files(w.movies), "\n")
	for _, f := range []string{first + ".mkv", first + ".en.srt", folder + "movie.nfo"} {
		if !strings.Contains(got, f) {
			t.Fatalf("%s is missing from\n%s", f, got)
		}
	}
	a, _ := os.Stat(filepath.Join(w.movies, first+".mkv"))
	b, err := os.Stat(filepath.Join(w.dl, web, web+".mkv"))
	if err != nil || !os.SameFile(a, b) {
		t.Error("it is not a hard link, or the shared file is gone", err)
	}
	// The library shows it, tied to the title.
	w.until("the library has it", func() bool { return w.title(m.ID).ItemID != 0 })

	// A better release comes by itself and replaces it.
	w.offer(blu + "|9")
	w.do("POST", "/api/arr/rss", nil, 204, nil)
	w.finish(blu, map[string][]byte{"movie.mkv": video(t, 1080)})
	w.until("the upgrade is in", func() bool {
		d := w.title(m.ID)
		return d.UnitList[0].File != nil && d.UnitList[0].File.Quality == "Bluray-1080p"
	})
	if exists(w.movies, first+".mkv") {
		t.Error("the old file is still there")
	}
	var bin []arr.Recycled
	w.do("GET", "/api/arr/recycled", nil, 200, &bin)
	if len(bin) != 1 || bin[0].Rel != first+".mkv" {
		t.Fatal(bin)
	}
	// Restoring puts the old one back, with its subtitle, and recycles the new.
	w.do("POST", fmt.Sprintf("/api/arr/recycled/%d/restore", bin[0].ID), nil, 204, nil)
	if !exists(w.movies, first+".mkv") || !exists(w.movies, first+".en.srt") {
		t.Error("it was not restored", w.files(w.movies))
	}
	if q := w.title(m.ID).UnitList[0].File; q == nil || q.Quality != "WEBDL-720p" {
		t.Errorf("%+v", q)
	}

	// Nothing seeds forever: when the program is done, it is removed. What was
	// downloaded is not deleted with it.
	downloaded, err := os.ReadDir(w.dl)
	if err != nil || len(downloaded) == 0 {
		t.Fatal("nothing was downloaded", err)
	}
	w.mu.Lock()
	for _, x := range w.torrents {
		x.State = "pausedUP"
	}
	w.mu.Unlock()
	w.until("the torrents are removed", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return len(w.torrents) == 0 })
	if left, err := os.ReadDir(w.dl); err != nil || len(left) != len(downloaded) {
		t.Error("downloads were deleted", left, err)
	}

	w.mu.Lock()
	var events []string
	for _, n := range w.notices {
		events = append(events, n.Event)
	}
	w.mu.Unlock()
	if s := strings.Join(events, " "); !strings.Contains(s, "grabbed") || !strings.Contains(s, "imported") {
		t.Error(s)
	}

	// Deleting a file from disk stops looking for it.
	// Windows refuses while the scan is still reading it.
	w.until("the file can be deleted", func() bool { return os.Remove(filepath.Join(w.movies, first+".mkv")) == nil })
	var libs []library.Library
	w.do("GET", "/api/libraries", nil, 200, &libs)
	w.do("POST", fmt.Sprintf("/api/libraries/%d/scan", m.LibraryID), nil, 204, nil)
	w.until("it is noticed", func() bool { d := w.title(m.ID); return d.Have == 0 && !d.UnitList[0].Monitored })
	w.do("DELETE", fmt.Sprintf("/api/arr/titles/%d?files=1", m.ID), nil, 204, nil)
}

func exists(parts ...string) bool { _, err := os.Stat(filepath.Join(parts...)); return err == nil }

func TestShow(t *testing.T) {
	w := newWorld(t)
	// One episode is there already.
	old := filepath.Join(w.tv, "Some Show", "Season 1", "Some.Show.S01E01.720p.HDTV.x264-OLD.mkv")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, video(t, 720), 0o644); err != nil {
		t.Fatal(err)
	}
	w.do("POST", "/api/libraries/2/scan", nil, 204, nil)
	w.do("POST", "/api/libraries/1/scan", nil, 204, nil)
	w.until("the scan found it", func() bool {
		var p library.Page
		w.do("GET", "/api/items?type=show", nil, 200, &p)
		return p.Total == 1
	})
	const pack, fake, good = "Some.Show.S02.1080p.WEB-DL.H264-GRP", "Some.Show.S01E02.1080p.WEB-DL.H264-FAKE", "Some.Show.S01E02.1080p.WEBRip.x264-REAL"
	w.offer(pack+"|6", fake+"|2.1", good+"|2")
	var s arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "tv", IDs: map[string]string{"tmdb": "77"}, Search: true}, 201, &s)
	if s.Path != "Some Show" || s.Have != 1 {
		t.Errorf("the existing folder was not taken over: %+v", s)
	}
	w.finish(pack, map[string][]byte{"Some.Show.S02E01.1080p.mkv": video(t, 1080), "Some.Show.S02E02.1080p.mkv": video(t, 1080), "Some.Show.S02E03.1080p.mkv": video(t, 1080)})
	w.finish(fake, map[string][]byte{"setup.exe": []byte("MZ")})
	// The fake is blocked and the next best is taken.
	w.finish(good, map[string][]byte{good + ".mkv": video(t, 1080)})
	w.until("everything there is has come in", func() bool { return w.title(s.ID).Have == 5 })
	got := strings.Join(w.files(w.tv), "\n")
	for _, f := range []string{"Some Show/Season 02/Some Show (2020) - S02E03 - Part 3 [WEBDL-1080p]-GRP.mkv", "Some Show/Season 01/Some Show (2020) - S01E02 - Part 2 [WEBRip-1080p]-REAL.mkv", "Some Show/tvshow.nfo"} {
		if !strings.Contains(got, f) {
			t.Errorf("%s is missing from\n%s", f, got)
		}
	}
	var blocked []arr.Blocked
	w.do("GET", "/api/arr/blocklist", nil, 200, &blocked)
	if len(blocked) != 1 || blocked[0].Name != fake || !strings.Contains(blocked[0].Reason, "setup.exe") {
		t.Error(blocked)
	}
	var wanted []arr.UnitRow
	w.do("GET", "/api/arr/wanted", nil, 200, &wanted)
	if len(wanted) != 1 || wanted[0].Label != "Some Show S01E03" {
		t.Errorf("%+v", wanted)
	}
	w.do("GET", "/api/arr/wanted?upgrade=1", nil, 200, &wanted)
	if len(wanted) == 0 {
		t.Error("nothing to upgrade")
	}
	var cal []arr.UnitRow
	w.do("GET", "/api/arr/calendar?from=2020-01-02&to=2020-01-03", nil, 200, &cal)
	if len(cal) != 2 {
		t.Error(cal)
	}

	// A file that is not clear waits for a person.
	const odd = "Some.Show.S01E03.1080p.WEB-DL.H264-ODD"
	w.offer(odd + "|2")
	w.do("POST", fmt.Sprintf("/api/arr/titles/%d/search", s.ID), arr.SearchInput{}, 204, nil)
	w.finish(odd, map[string][]byte{"disc one.mkv": video(t, 1080), "disc two.mkv": video(t, 720)})
	var q arr.QueueView
	w.until("it asks for help", func() bool {
		w.do("GET", "/api/arr/queue", nil, 200, &q)
		return len(q.Downloads) == 1 && q.Downloads[0].State == "attention"
	})
	var view arr.ImportView
	at := fmt.Sprintf("/api/arr/queue/%d/", q.Downloads[0].ID)
	w.do("GET", at+"files", nil, 200, &view)
	if len(view.Files) != 2 {
		t.Fatalf("%+v", view)
	}
	w.do("POST", at+"import", arr.ImportInput{Files: []arr.Choice{{Path: view.Files[0].Path, Units: q.Downloads[0].Units}}}, 204, nil)
	if d := w.title(s.ID); d.Have != 6 {
		t.Error("have", d.Have)
	}
}

func TestOnlyAdmins(t *testing.T) {
	w := newWorld(t)
	w.token = ""
	for _, p := range []string{"overview", "titles", "indexers", "clients", "settings"} {
		w.do("GET", "/api/arr/"+p, nil, 401, nil)
	}
}
