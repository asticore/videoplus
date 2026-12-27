package download

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/asticore/videoplus/internal/arr/indexer"
)

func TestLocal(t *testing.T) {
	c := Config{Paths: []PathMap{{"/downloads", "/mnt/nas/dl"}, {"/downloads/tv/", "/mnt/tv"}, {"/win", `D:\Files\`}}}
	for in, want := range map[string]string{
		"/downloads/a/b.mkv":  "/mnt/nas/dl/a/b.mkv",
		"/downloads/tv/b.mkv": "/mnt/tv/b.mkv",
		"/downloads/tvs/b":    "/mnt/nas/dl/tvs/b",
		"/downloads":          "/mnt/nas/dl",
		"/win/x/y.mkv":        `D:\Files\x\y.mkv`,
		"/other/x":            "/other/x",
	} {
		if got := c.Local(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func open(t *testing.T, c Config, h http.HandlerFunc) Client {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c.URL = srv.URL
	cl, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

// A real Download Station needs a Synology NAS, so this follows the published API.
func TestDownloadStation(t *testing.T) {
	logins, tasks := 0, []map[string]any{}
	cl := open(t, Config{Kind: "downloadstation", Protocol: indexer.Torrent, Username: "u", Password: "p", Category: "video/dl"}, func(w http.ResponseWriter, r *http.Request) {
		get := r.FormValue
		say := func(v any) { json.NewEncoder(w).Encode(map[string]any{"success": true, "data": v}) }
		fail := func(code int) {
			json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]int{"code": code}})
		}
		switch {
		case get("method") == "login":
			if get("passwd") != "p" {
				fail(400)
				return
			}
			logins++
			say(map[string]string{"sid": fmt.Sprint("s", logins)})
		case get("_sid") != fmt.Sprint("s", max(2, logins)): // the first session has ended
			fail(119)
		case get("method") == "create":
			title := "Magnet"
			if f, h, err := r.FormFile("file"); err == nil {
				b, _ := io.ReadAll(f)
				if len(b) == 0 || h.Filename != "download.torrent" {
					t.Error("bad upload", h.Filename, len(b))
				}
				title = "File"
			}
			if get("destination") != "video/dl" {
				t.Error("destination", get("destination"))
			}
			tasks = append(tasks, map[string]any{"id": fmt.Sprint("dbid_", len(tasks)), "type": "bt", "title": title, "size": 100, "status": "seeding",
				"additional": map[string]any{"detail": map[string]any{"destination": "video/dl"}, "transfer": map[string]any{"size_downloaded": 100, "size_uploaded": 50}}})
			say(nil)
		case get("method") == "list":
			say(map[string]any{"tasks": tasks})
		case get("method") == "delete":
			tasks = tasks[1:]
			say([]any{})
		case get("method") == "getinfo":
			say(map[string]any{"version_string": "3.8"})
		}
	})
	ctx := t.Context()
	if v, err := cl.Test(ctx); err != nil || v != "3.8" {
		t.Fatal(v, err)
	}
	file, _ := makeTorrent("x")
	for i, f := range []indexer.File{{Magnet: "magnet:?xt=urn:btih:a"}, file} {
		if id, err := cl.Add(ctx, Add{File: f}); err != nil || id != fmt.Sprint("dbid_", i) {
			t.Fatal(id, err)
		}
	}
	list, err := cl.List(ctx)
	if err != nil || len(list) != 2 || list[1].Path != "/video/dl/File" || list[1].State != Completed || list[1].Ratio != 0.5 {
		t.Fatal(list, err)
	}
	if err := cl.Remove(ctx, "dbid_0", true); err != nil || len(tasks) != 1 {
		t.Fatal(err, tasks)
	}
}

// qBittorrent 5.2 signs in with 204 and names its states differently.
func TestQBittorrentNew(t *testing.T) {
	cl := open(t, Config{Kind: "qbittorrent", Username: "u", Password: "p"}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			http.SetCookie(w, &http.Cookie{Name: "QBT_SID_8080", Value: "x", Path: "/"})
			w.WriteHeader(204)
			return
		}
		if c, err := r.Cookie("QBT_SID_8080"); err != nil || c.Value != "x" {
			w.WriteHeader(403)
			return
		}
		fmt.Fprint(w, `[{"hash":"AB","name":"a","state":"stoppedUP","size":5,"content_path":"/d/a"},{"hash":"cd","name":"b","state":"stoppedDL","size":5,"amount_left":5,"save_path":"/d","eta":8640000}]`)
	})
	list, err := cl.List(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	if a, b := list[0], list[1]; a.ID != "ab" || a.State != Completed || !a.SeedDone || b.State != Paused || b.Path != "/d/b" || b.ETA != 0 {
		t.Error(list)
	}
}

func TestUsenetHistory(t *testing.T) {
	sab := open(t, Config{Kind: "sabnzbd", Category: "tv"}, func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("mode") == "queue" {
			fmt.Fprint(w, `{"queue":{"kbpersec":"100","slots":[{"nzo_id":"q","filename":"Q","cat":"TV","status":"Downloading","mb":"10","mbleft":"5","timeleft":"0:01:05"},{"nzo_id":"o","cat":"other"}]}}`)
			return
		}
		fmt.Fprint(w, `{"history":{"slots":[{"nzo_id":"a","name":"A","category":"tv","status":"Completed","bytes":7,"storage":"/d/A"},{"nzo_id":"b","category":"tv","status":"Failed","fail_message":"Missing articles"},{"nzo_id":"c","category":"tv","status":"Extracting"}]}}`)
	})
	get := open(t, Config{Kind: "nzbget", Category: "tv"}, func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Method string }
		json.NewDecoder(r.Body).Decode(&q)
		fmt.Fprint(w, map[string]string{
			"listgroups": `{"result":[{"NZBID":1,"NZBName":"Q","Category":"tv","Status":"DOWNLOADING","FileSizeHi":1,"FileSizeLo":4000000000,"RemainingSizeLo":2048}]}`,
			"status":     `{"result":{"DownloadRate":1024}}`,
			"history":    `{"result":[{"NZBID":2,"Name":"A","Category":"tv","Status":"SUCCESS/UNPACK","DestDir":"/d/A","FinalDir":""},{"NZBID":3,"Category":"tv","Status":"FAILURE/PAR"},{"NZBID":4,"Category":"tv","Status":"DELETED/MANUAL"}]}`,
		}[q.Method])
	})
	s, err := sab.List(t.Context())
	if err != nil || len(s) != 4 || s[0].ETA != 65 || s[0].Speed != 102400 || s[1].State != Completed || s[1].Path != "/d/A" || s[2].State != Failed || s[3].State != Queued {
		t.Error(s, err)
	}
	n, err := get.List(t.Context())
	if err != nil || len(n) != 3 || n[0].Size != 1<<32+4000000000 || n[0].ETA != 2 || n[1].Path != "/d/A" || n[2].State != Failed {
		t.Error(n, err)
	}
}
