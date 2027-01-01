package arr_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/server"
)

func (w *world) downloads() arr.DownloadsView {
	w.t.Helper()
	var v arr.DownloadsView
	w.do("GET", "/api/arr/downloads", nil, 200, &v)
	return v
}

// TestFind searches for anything, downloads it to a library, and works with the
// download in its program.
func TestFind(t *testing.T) {
	w := newWorld(t)
	w.do("POST", "/api/arr/find", arr.FindInput{Term: "x", Kind: "nothing"}, 400, nil)
	const name = "Home.Video.2020.1080p.WEB-DL.H264-GRP"
	w.offer(name + "|2")
	var hits arr.Hits
	w.do("POST", "/api/arr/find", arr.FindInput{Term: "home video", Kind: "movies"}, 200, &hits)
	if len(hits.Releases) != 1 || hits.Releases[0].Link != "" || hits.Releases[0].Kind != "movies" || hits.Releases[0].Quality != "WEBDL-1080p" || hits.Releases[0].TitleID != 0 {
		t.Fatalf("%+v", hits)
	}
	w.mu.Lock()
	if q := w.asked[len(w.asked)-1]; !strings.Contains(q, "q=home+video") || !strings.Contains(q, "cat=2000") {
		t.Error("asked", q)
	}
	w.mu.Unlock()
	w.do("POST", "/api/arr/find/grab", arr.FindGrab{Key: "old", Kind: "movies"}, 404, nil)
	w.do("POST", "/api/arr/find/grab", arr.FindGrab{Key: hits.Releases[0].Key, Kind: "movies"}, 204, nil)
	w.torrent(name)

	v := w.downloads()
	var prog arr.Program
	for _, p := range v.Programs {
		if p.Kind == "qbittorrent" {
			prog = p
		}
	}
	if len(v.Downloads) != 1 || v.Downloads[0].Grab == nil || v.Downloads[0].Label != name || v.Downloads[0].State != download.Downloading || !slices.Contains(prog.Can, download.CanPause) {
		t.Fatalf("%+v", v)
	}
	id := arr.TransferID{ClientID: v.Downloads[0].ClientID, ID: v.Downloads[0].ID}
	for _, do := range []string{"pause", "resume", "top", "check", "announce"} {
		var a arr.Acted
		w.do("POST", "/api/arr/downloads/act", arr.Act{Items: []arr.TransferID{id}, Do: do}, 200, &a)
		if len(a.Problems) != 0 {
			t.Errorf("%s: %v", do, a.Problems)
		}
	}
	w.do("POST", "/api/arr/downloads/act", arr.Act{Items: []arr.TransferID{id}, Do: "explode"}, 400, nil)
	w.do("PUT", fmt.Sprintf("/api/arr/downloads/%d/%s", id.ClientID, id.ID), download.Change{Trackers: []string{"file:///etc/passwd"}}, 400, nil)
	w.do("PUT", fmt.Sprintf("/api/arr/clients/%d/speed", id.ClientID), download.Speed{Down: -1}, 400, nil)
	w.do("PUT", fmt.Sprintf("/api/arr/clients/%d/speed", id.ClientID), download.Speed{Down: 1000}, 204, nil)

	// Removing keeps the files unless a person asks otherwise.
	file := filepath.Join(w.dl, name, "a.part")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.do("POST", "/api/arr/downloads/act", arr.Act{Items: []arr.TransferID{id}, Do: "remove"}, 200, nil)
	if _, err := os.Stat(file); err != nil {
		t.Error("the files were deleted unasked")
	}
	if v := w.downloads(); len(v.Downloads) != 0 {
		t.Errorf("%+v", v.Downloads)
	}
}

// TestLeftover shows downloads that are in the library and still shared.
func TestLeftover(t *testing.T) {
	w := newWorld(t)
	w.mu.Lock()
	w.torrents["aa"] = &torrent{Hash: "aa", Name: "Added.Elsewhere", State: "uploading", Size: 5, Category: "videoplus"}
	w.mu.Unlock()
	v := w.downloads()
	if len(v.Downloads) != 1 || v.Downloads[0].Grab != nil || v.Downloads[0].State != download.Completed {
		t.Fatalf("%+v", v)
	}
	w.do("POST", "/api/arr/downloads/act", arr.Act{Items: []arr.TransferID{{ClientID: v.Downloads[0].ClientID, ID: "aa"}}, Do: "remove"}, 200, nil)
	if v := w.downloads(); len(v.Downloads) != 0 {
		t.Errorf("%+v", v.Downloads)
	}
}

// TestPrivateDownloads hides downloads for adults from who may not see them.
func TestPrivateDownloads(t *testing.T) {
	w := newWorld(t)
	w.do("PUT", "/api/modules/adult", server.ModuleInput{Enabled: true}, 200, nil)
	var lib library.Library
	w.do("POST", "/api/libraries", library.LibraryInput{Name: "Closed", Kind: "adult", Folders: []library.Folder{{Path: t.TempDir()}}}, 201, &lib)
	var me auth.User
	w.do("GET", "/api/me", nil, 200, &me)
	in := arr.PasteInput{Link: w.web.URL + "/dl?name=Scene.One", Category: "adult"}
	w.do("POST", "/api/arr/queue/paste", in, 400, nil)
	w.do("PUT", "/api/adult/accounts", map[string]any{"id": me.ID, "allowed": true, "pin": "1234"}, 204, nil)
	w.do("POST", "/api/adult/unlock", map[string]string{"pin": "1234"}, 200, nil)
	w.do("POST", "/api/arr/queue/paste", in, 204, nil)
	w.torrent("Scene.One")
	v := w.downloads()
	if len(v.Downloads) != 1 {
		t.Fatalf("%+v", v)
	}
	var c []arr.Coverage
	w.do("GET", "/api/arr/indexers/coverage", nil, 200, &c)
	if !slices.ContainsFunc(c, func(c arr.Coverage) bool { return c.Kind == "adult" && len(c.Sources) == 1 && c.Libraries == 1 }) {
		t.Errorf("%+v", c)
	}
	g := v.Downloads[0].Grab

	w.do("POST", "/api/adult/lock", nil, 204, nil)
	if v := w.downloads(); len(v.Downloads) != 0 {
		t.Errorf("a locked account sees %+v", v.Downloads)
	}
	var q arr.QueueView
	w.do("GET", "/api/arr/queue", nil, 200, &q)
	if len(q.Downloads) != 0 {
		t.Errorf("a locked account sees %+v", q.Downloads)
	}
	w.do("GET", "/api/arr/indexers/coverage", nil, 200, &c)
	if slices.ContainsFunc(c, func(c arr.Coverage) bool { return c.Kind == "adult" }) {
		t.Error("the kind is shown to a locked account")
	}
	w.do("POST", "/api/arr/downloads/act", arr.Act{Items: []arr.TransferID{{ClientID: g.ClientID, ID: g.DownloadID}}, Do: "remove"}, 404, nil)
	w.do("GET", fmt.Sprintf("/api/arr/downloads/%d/%s", g.ClientID, g.DownloadID), nil, 404, nil)
	w.do("POST", fmt.Sprintf("/api/arr/queue/%d/remove", g.ID), arr.RemoveInput{}, 404, nil)
}

// TestConnect takes the sources of Prowlarr and Jackett over.
func TestConnect(t *testing.T) {
	w := newWorld(t)
	w.extra = func(rw http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.URL.Path == "/pr/api/v1/indexer":
			if r.Header.Get("X-Api-Key") != "k" {
				rw.WriteHeader(401)
				return true
			}
			fmt.Fprint(rw, `[{"id":3,"name":"Films","protocol":"torrent","enable":true,"capabilities":{"categories":[{"id":2000,"subCategories":[{"id":2040}]}]}},{"id":4,"name":"News","protocol":"usenet","enable":true,"capabilities":{"categories":[{"id":5000}]}},{"id":5,"name":"Off","protocol":"usenet","enable":false}]`)
		case r.URL.Path == "/ja/api/v2.0/indexers/all/results/torznab/api":
			if r.URL.Query().Get("apikey") != "k" {
				fmt.Fprint(rw, `<error code="100" description="Invalid API Key"/>`)
				return true
			}
			fmt.Fprint(rw, `<indexers><indexer id="site" configured="true"><title>Site</title><caps><categories><category id="5000" name="TV"><subcat id="5070" name="Anime"/></category></categories></caps></indexer></indexers>`)
		case strings.HasSuffix(r.URL.Path, "/api"):
			fmt.Fprint(rw, `<caps><searching><search available="yes"/></searching><categories><category id="2000" name="Movies"/></categories></caps>`)
		default:
			return false
		}
		return true
	}
	path := "/api/arr/indexers/connect"
	w.do("POST", path, arr.ConnectInput{App: "other", URL: w.web.URL}, 400, nil)
	w.do("POST", path, arr.ConnectInput{App: "prowlarr", URL: w.web.URL + "/pr", APIKey: "no"}, 503, nil)
	w.do("POST", path, arr.ConnectInput{App: "jackett", URL: w.web.URL + "/ja", APIKey: "no"}, 503, nil)
	var l []arr.Offered
	w.do("POST", path, arr.ConnectInput{App: "prowlarr", URL: w.web.URL + "/pr", APIKey: "k"}, 200, &l)
	if len(l) != 2 || l[0].Added || strings.Join(l[0].Kinds, " ") != "Movies" {
		t.Fatalf("%+v", l)
	}
	w.do("POST", path, arr.ConnectInput{App: "prowlarr", URL: w.web.URL + "/pr", APIKey: "k", Add: []string{"3"}}, 200, &l)
	if !l[0].Added || l[1].Added {
		t.Fatalf("%+v", l)
	}
	w.do("POST", path, arr.ConnectInput{App: "jackett", URL: w.web.URL + "/ja", APIKey: "k", Add: []string{"site"}}, 200, &l)
	if len(l) != 1 || !l[0].Added || !strings.Contains(strings.Join(l[0].Kinds, " "), "TV") {
		t.Fatalf("%+v", l)
	}
	var have []indexer.Config
	w.do("GET", "/api/arr/indexers", nil, 200, &have)
	if len(have) != 3 || have[1].URL != w.web.URL+"/pr/3/api" || have[2].URL != w.web.URL+"/ja/api/v2.0/indexers/site/results/torznab/api" {
		t.Fatalf("%+v", have)
	}
	// The source with films only is not asked for TV.
	var c []arr.Coverage
	w.do("GET", "/api/arr/indexers/coverage", nil, 200, &c)
	for _, x := range c {
		if has := slices.Contains(x.Sources, "Films"); has != (x.Kind == "movies") {
			t.Errorf("%+v", x)
		}
	}
	var asked []arr.Asked
	w.do("GET", fmt.Sprintf("/api/arr/indexers/%d/log", have[1].ID), nil, 200, &asked)
	if len(asked) != 1 || !asked[0].OK {
		t.Errorf("%+v", asked)
	}
}

// TestRefuse does not hand a torrent with a program in it to anyone.
func TestRefuse(t *testing.T) {
	w := newWorld(t)
	const bad = "The.Matrix.1999.1080p.WEB-DL.H264-BAD.exe"
	w.extra = func(rw http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/bad" {
			return false
		}
		fmt.Fprintf(rw, "d4:infod6:lengthi5e4:name%d:%s12:piece lengthi16384e6:pieces20:01234567890123456789ee", len(bad), bad)
		return true
	}
	var s arr.DownloadSettings
	w.do("GET", "/api/arr/downloads/settings", nil, 200, &s)
	if !strings.Contains(s.Refuse, "exe") || s.Watch != "" {
		t.Fatalf("%+v", s)
	}
	s.Watch = "/does/not/exist"
	w.do("PUT", "/api/arr/downloads/settings", s, 400, nil)
	w.do("POST", "/api/arr/queue/paste", arr.PasteInput{Link: w.web.URL + "/bad", Category: "movies"}, 400, nil)
}

// TestMarkFailed blocks a release that a person found to be bad.
func TestMarkFailed(t *testing.T) {
	w := newWorld(t)
	const one, two = "The.Matrix.1999.720p.WEB-DL.H264-ONE", "The.Matrix.1999.720p.WEB-DL.H264-TWO"
	w.offer(one + "|4")
	var m arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "movies", IDs: map[string]string{"tmdb": "603"}, Search: true}, 201, &m)
	w.finish(one, map[string][]byte{one + ".mkv": video(t, 720)})
	w.until("it is imported", func() bool { return w.title(m.ID).Have == 1 })
	var h []arr.HistoryEntry
	w.do("GET", "/api/arr/history?event=grabbed&kind=movies&q=matrix", nil, 200, &h)
	if len(h) != 1 {
		t.Fatalf("%+v", h)
	}
	w.do("GET", "/api/arr/history?q=100%25", nil, 200, &[]arr.HistoryEntry{})
	w.offer(one+"|4", two+"|4")
	w.do("POST", fmt.Sprintf("/api/arr/history/%d/failed", h[0].ID), nil, 204, nil)
	w.torrent(two)
	var b []arr.Blocked
	w.do("GET", "/api/arr/blocklist", nil, 200, &b)
	if len(b) != 1 || b[0].Name != one {
		t.Errorf("%+v", b)
	}
	if w.title(m.ID).Have != 1 {
		t.Error("the old file is gone before the new one is there")
	}
}
