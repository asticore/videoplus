package convert_test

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
	"github.com/asticore/videoplus/internal/computers"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/convert"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/server"
)

type app struct {
	t          *testing.T
	url, token string
}

func start(t *testing.T) *app {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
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
	a := &app{t: t, url: web.URL}
	var in auth.Login
	a.do("POST", "/api/setup", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	a.token = in.Token
	return a
}

func (a *app) do(method, path string, body any, want int, out any) {
	a.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		a.t.Fatal(err)
	}
	req, err := http.NewRequest(method, a.url+path, bytes.NewReader(raw))
	if err != nil {
		a.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		a.t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, want, got)
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			a.t.Fatalf("%s: %s", err, got)
		}
	}
}

func (a *app) until(what string, ok func() bool) {
	a.t.Helper()
	for range 1200 {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	a.t.Fatal("timed out: " + what)
}

// video makes a short film with two sound tracks and subtitles.
func video(t *testing.T, path string) { film(t, path, "null", "libx264") }

func film(t *testing.T, path, filter, codec string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	srt := filepath.Join(t.TempDir(), "s.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:01,000 --> 00:00:02,000\nHello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=24:d=12", "-f", "lavfi", "-i", "sine=d=12", "-i", srt,
		"-map", "0:v", "-map", "1:a", "-map", "1:a", "-map", "2:s", "-vf", filter+",format=yuv420p", "-c:v", codec, "-preset", "ultrafast", "-b:v", "6M", "-minrate", "6M", "-maxrate", "6M", "-bufsize", "6M", "-x264-params", "nal-hrd=cbr", "-c:a", "ac3", "-c:s", "srt",
		"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=jpn", "-metadata:s:s:0", "language=eng", path).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// movies makes a library and waits for its files.
func (a *app) movies(dir string, items int) library.Library {
	a.t.Helper()
	var l library.Library
	a.do("POST", "/api/libraries", library.LibraryInput{Name: "Movies", Kind: "movies", Folders: []library.Folder{{NodeID: 1, Path: dir}}}, 201, &l)
	a.until("scan", func() bool {
		var all []library.Library
		a.do("GET", "/api/libraries", nil, 200, &all)
		return all[0].LastScannedAt != nil && all[0].Items == items
	})
	return l
}

func (a *app) rule(id int64, preset string, change func(*convert.Rule)) convert.Rule {
	a.t.Helper()
	var all []convert.Preset
	a.do("GET", "/api/convert/presets", nil, 200, &all)
	for _, p := range all {
		if p.ID == preset {
			r := convert.Rule{Preset: p.ID, Options: p.Options, AutoReplace: true}
			if change != nil {
				change(&r)
			}
			a.do("PUT", fmt.Sprintf("/api/convert/libraries/%d", id), r, 200, &r)
			return r
		}
	}
	a.t.Fatal("no preset " + preset)
	return convert.Rule{}
}

// finished waits until n files are in the history.
func (a *app) finished(n int) []convert.Task {
	a.t.Helper()
	var p convert.TaskPage
	a.until("conversion", func() bool {
		a.do("GET", "/api/convert/tasks", nil, 200, &p)
		return p.Total >= n
	})
	return p.Tasks
}

func (a *app) file(item int64) library.MediaFile {
	a.t.Helper()
	var d library.ItemDetail
	a.do("GET", fmt.Sprintf("/api/items/%d", item), nil, 200, &d)
	if len(d.Files) != 1 {
		a.t.Fatalf("files = %+v", d.Files)
	}
	return d.Files[0]
}

func listing(t *testing.T, dir string) string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return strings.Join(names, "|")
}

func TestReplaceAndUndo(t *testing.T) {
	a := start(t)
	dir := t.TempDir()
	movie := filepath.Join(dir, "Heat (1995).mkv")
	video(t, movie)
	before, err := os.ReadFile(movie)
	if err != nil {
		t.Fatal(err)
	}
	l := a.movies(dir, 1)
	base := fmt.Sprintf("/api/convert/libraries/%d", l.ID)
	a.do("POST", base+"/start", nil, 409, nil) // nothing was chosen yet
	first := a.file(1)

	r := a.rule(l.ID, "plays-everywhere", func(r *convert.Rule) { r.Codec, r.AnySize, r.AudioLanguages = "hevc", false, []string{"en"} })
	var p convert.Preview
	a.do("POST", base+"/preview", r, 200, &p)
	if p.Convert != 1 || p.Estimate >= p.SizeNow || listing(t, dir) != "Heat (1995).mkv" {
		t.Fatalf("preview = %+v", p)
	}
	a.do("POST", base+"/start", nil, 200, nil)
	task := a.finished(1)[0]
	if task.Status != "done" || !task.CanUndo || task.Score == nil || *task.Score < 0.9 || task.SizeAfter >= task.SizeBefore {
		t.Fatalf("task = %+v", task)
	}
	after := a.file(1)
	if after.ID != first.ID || after.Name != "Heat (1995).mp4" || after.Probe.Video.Codec != "hevc" || len(after.Probe.Audio) != 1 || after.Probe.Audio[0].Codec != "aac" || len(after.Probe.Subtitles) != 1 {
		t.Fatalf("file = %+v", after)
	}
	if got := listing(t, dir); got != ".videoplus-old-1.mkv|Heat (1995).mp4" {
		t.Fatal(got)
	}
	var o convert.Overview
	a.do("GET", "/api/convert/overview", nil, 200, &o)
	if o.Saved != task.SizeBefore-task.SizeAfter || o.HeldFiles != 1 || len(o.Libraries) != 1 {
		t.Fatalf("overview = %+v", o)
	}
	// The result is not converted again.
	a.do("POST", base+"/preview", r, 200, &p)
	if p.Convert != 0 {
		t.Fatalf("preview = %+v", p)
	}

	// Undo must not delete a file that came later, such as a better download.
	made := filepath.Join(dir, "Heat (1995).mp4")
	st, err := os.Stat(made)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		modified time.Time
		want     int
	}{{st.ModTime().Add(time.Hour), 409}, {st.ModTime(), 204}} {
		if err := os.Chtimes(made, time.Time{}, c.modified); err != nil {
			t.Fatal(err)
		}
		a.do("POST", "/api/convert/tasks/1/undo", nil, c.want, nil)
	}
	got, err := os.ReadFile(movie)
	if err != nil || !bytes.Equal(got, before) || listing(t, dir) != "Heat (1995).mkv" {
		t.Fatalf("undo: %v, %s", err, listing(t, dir))
	}
	if f := a.file(1); f.ID != first.ID || f.Name != first.Name || f.Probe.Video.Codec != "h264" {
		t.Fatalf("file = %+v", f)
	}
	a.do("POST", base+"/preview", r, 200, &p)
	if p.Convert != 0 {
		t.Fatal("a file that was put back would be converted again")
	}
}

func TestBadResultKeepsOriginal(t *testing.T) {
	a := start(t)
	dir := t.TempDir()
	film(t, filepath.Join(dir, "Heat (1995).mkv"), "noise=alls=90:allf=t", "libx264")
	l := a.movies(dir, 1)
	// A size limit this low cannot look like the original.
	a.rule(l.ID, "plays-everywhere", func(r *convert.Rule) { r.MaxGBPerHour = 0.05 })
	a.do("POST", fmt.Sprintf("/api/convert/libraries/%d/start", l.ID), nil, 200, nil)
	if task := a.finished(1)[0]; task.Status != "kept" || !strings.Contains(task.Note, "too different") || task.CanUndo {
		t.Fatalf("task = %+v", task)
	}
	if got := listing(t, dir); got != "Heat (1995).mkv" {
		t.Fatal(got)
	}
}

func TestKeepBothAndDeleteOriginals(t *testing.T) {
	a := start(t)
	dir := t.TempDir()
	video(t, filepath.Join(dir, "Heat (1995).mkv"))
	l := a.movies(dir, 1)
	r := a.rule(l.ID, "save-space", func(r *convert.Rule) { r.KeepBoth = true })
	base := fmt.Sprintf("/api/convert/libraries/%d", l.ID)
	a.do("POST", base+"/start", nil, 200, nil)
	if task := a.finished(1)[0]; task.Status != "done" || !task.CanUndo {
		t.Fatalf("task = %+v", task)
	}
	if got := listing(t, dir); got != "Heat (1995) - converted.mkv|Heat (1995).mkv" {
		t.Fatal(got)
	}
	a.until("second version", func() bool {
		var d library.ItemDetail
		a.do("GET", "/api/items/1", nil, 200, &d)
		return len(d.Files) == 2
	})
	var p convert.Preview
	a.do("POST", base+"/preview", r, 200, &p)
	if p.Convert != 0 {
		t.Fatalf("preview = %+v", p)
	}
	a.do("POST", "/api/convert/tasks/1/undo", nil, 204, nil)
	if got := listing(t, dir); got != "Heat (1995).mkv" {
		t.Fatal(got)
	}

	a.rule(l.ID, "save-space", nil)
	a.do("POST", "/api/convert/tasks/1/retry", nil, 204, nil)
	a.finished(1)
	var q convert.Queued
	a.do("DELETE", "/api/convert/originals", nil, 200, &q)
	if got := listing(t, dir); q.Added != 1 || got != "Heat (1995).mkv" {
		t.Fatal(q, got)
	}
	a.do("POST", "/api/convert/tasks/1/undo", nil, 409, nil)
	if f := a.file(1); f.Probe.Video.Codec != "hevc" {
		t.Fatalf("file = %+v", f)
	}
}

func TestDamagedFile(t *testing.T) {
	a := start(t)
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "Good (2001).mkv"), filepath.Join(dir, "Bad (2002).mkv")
	video(t, good)
	raw, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(raw) / 2; i < len(raw)/2+200_000; i++ {
		raw[i] = byte(i * 7)
	}
	if err := os.WriteFile(bad, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	l := a.movies(dir, 2)
	var q convert.Queued
	a.do("POST", fmt.Sprintf("/api/convert/libraries/%d/check", l.ID), convert.CheckInput{Thorough: true}, 200, &q)
	if q.Added != 2 {
		t.Fatal(q)
	}
	var h convert.Health
	a.until("checks", func() bool {
		a.do("GET", "/api/convert/health", nil, 200, &h)
		return h.Checked == 2
	})
	if len(h.Damaged) != 1 || h.Damaged[0].Name != "Bad (2002).mkv" || h.Damaged[0].Title != "Bad" {
		t.Fatalf("damaged = %+v", h.Damaged)
	}
	var p convert.Preview
	a.do("POST", fmt.Sprintf("/api/convert/libraries/%d/preview", l.ID), a.rule(l.ID, "save-space", nil), 200, &p)
	if p.Convert != 1 {
		t.Fatalf("a damaged file would be converted: %+v", p)
	}
	a.do("POST", fmt.Sprintf("/api/convert/health/%d/replace", h.Damaged[0].FileID), nil, 204, nil)
	a.do("GET", "/api/convert/health", nil, 200, &h)
	if h.Damaged[0].RequestedAt == nil {
		t.Fatal("the request was not saved")
	}
}

func TestPauseHoldsTheQueue(t *testing.T) {
	a := start(t)
	dir := t.TempDir()
	video(t, filepath.Join(dir, "Heat (1995).mkv"))
	l := a.movies(dir, 1)
	set := convert.Settings{Paused: true, From: "23:00", To: "07:00", Streaming: "main"}
	a.do("PUT", "/api/convert/settings", set, 200, nil)
	a.rule(l.ID, "save-space", nil)
	a.do("POST", fmt.Sprintf("/api/convert/libraries/%d/start", l.ID), nil, 200, nil)
	time.Sleep(500 * time.Millisecond)
	var o convert.Overview
	a.do("GET", "/api/convert/overview", nil, 200, &o)
	if o.Queued != 1 || len(o.Running) != 0 || o.Workers[0].Waiting != "Paused" {
		t.Fatalf("overview = %+v", o)
	}
	// Someone who is watching also holds it up, on the main host.
	a.do("PUT", "/api/items/1/progress", library.ProgressInput{Position: 3000, Length: 12000}, 204, nil)
	set.Paused = false
	a.do("PUT", "/api/convert/settings", set, 200, nil)
	time.Sleep(300 * time.Millisecond)
	a.do("GET", "/api/convert/overview", nil, 200, &o)
	if o.Queued != 1 || !strings.Contains(o.Workers[0].Waiting, "watching") {
		t.Fatalf("overview = %+v", o)
	}
	a.do("DELETE", "/api/convert/tasks/1", nil, 204, nil)
	if task := a.finished(1)[0]; task.Status != "kept" {
		t.Fatalf("task = %+v", task)
	}
}

func TestTdarr(t *testing.T) {
	a := start(t)
	var sent []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "tapi_secret" {
			w.WriteHeader(401)
			return
		}
		var in struct {
			Data struct {
				Collection string
				ScanConfig struct {
					DbID        string
					ArrayOrPath []string
				}
			}
		}
		json.NewDecoder(r.Body).Decode(&in)
		switch {
		case r.URL.Path == "/api/v2/scan-files" && in.Data.ScanConfig.DbID == "lib1":
			sent = append(sent, in.Data.ScanConfig.ArrayOrPath...)
			io.WriteString(w, "OK")
		case in.Data.Collection == "LibrarySettingsJSONDB":
			io.WriteString(w, `[{"_id":"lib1","name":"Films"}]`)
		case in.Data.Collection == "StatisticsJSONDB":
			io.WriteString(w, `{"table1Count":"3","table2Count":7,"sizeDiff":12.5}`)
		}
	}))
	defer fake.Close()
	dir := t.TempDir()
	video(t, filepath.Join(dir, "Heat (1995).mkv"))
	l := a.movies(dir, 1)
	var td convert.Tdarr
	a.do("PUT", "/api/convert/tdarr", convert.TdarrInput{URL: fake.URL, Key: "wrong"}, 200, &td)
	if td.Connected || !strings.Contains(td.Problem, "API key") {
		t.Fatalf("tdarr = %+v", td)
	}
	a.do("PUT", "/api/convert/tdarr", convert.TdarrInput{URL: fake.URL + "/", Key: "tapi_secret", PathFrom: dir, PathTo: "/media"}, 200, &td)
	if !td.Connected || td.Queue != 3 || td.Done != 7 || td.SavedGB != 12.5 || len(td.Libraries) != 1 {
		t.Fatalf("tdarr = %+v", td)
	}
	a.rule(l.ID, "save-space", func(r *convert.Rule) { r.TdarrLibrary = "lib1" })
	a.do("POST", fmt.Sprintf("/api/convert/libraries/%d/start", l.ID), nil, 200, nil)
	a.do("POST", fmt.Sprintf("/api/convert/libraries/%d/start", l.ID), nil, 200, nil)
	if len(sent) != 1 || sent[0] != "/media/Heat (1995).mkv" {
		t.Fatalf("sent = %q", sent)
	}
}

// The files are on one joined computer and another one converts them.
func TestJoinedComputers(t *testing.T) {
	a := start(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	video(t, filepath.Join(dir, "Heat (1995).mkv"))
	for _, in := range []nodes.AgentInput{{Name: "Storage", Folders: []string{dir}, Changes: true}, {Name: "Fast", Convert: true}} {
		var l computers.JoinLink
		a.do("POST", "/api/computers/links", nil, 201, &l)
		in.Link = a.url + l.Link[strings.Index(l.Link, "/join/"):]
		agent, err := nodes.NewAgent(t.TempDir(), "test", media.New("", ""), slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { agent.Run(ctx); close(done) }()
		t.Cleanup(func() { cancel(); <-done })
		if err := agent.Configure(in); err != nil {
			t.Fatal(err)
		}
		a.until(in.Name+" joins", func() bool {
			var all []computers.Computer
			a.do("GET", "/api/computers", nil, 200, &all)
			return all[len(all)-1].Name == in.Name && all[len(all)-1].Online
		})
	}
	var l library.Library
	a.do("POST", "/api/libraries", library.LibraryInput{Name: "Movies", Kind: "movies", Folders: []library.Folder{{NodeID: 2, Path: dir}}}, 201, &l)
	a.until("scan", func() bool {
		var libs []convert.Library
		a.do("GET", "/api/convert/libraries", nil, 200, &libs)
		return len(libs) == 1
	})
	a.do("PUT", "/api/convert/workers/1", convert.WorkerSettings{Limit: 0}, 200, nil)
	a.rule(l.ID, "save-space", nil)
	a.do("POST", fmt.Sprintf("/api/convert/libraries/%d/start", l.ID), nil, 200, nil)
	if task := a.finished(1)[0]; task.Status != "done" || task.Worker != "Fast" {
		t.Fatalf("task = %+v", task)
	}
	if f := a.file(1); f.Probe.Video.Codec != "hevc" {
		t.Fatalf("file = %+v", f)
	}
	a.do("POST", "/api/convert/tasks/1/undo", nil, 204, nil)
	if got := listing(t, dir); got != "Heat (1995).mkv" {
		t.Fatal(got)
	}
}

func TestReplacingAsksFirst(t *testing.T) {
	a := start(t)
	dir := t.TempDir()
	video(t, filepath.Join(dir, "Heat (1995).mkv"))
	l := a.movies(dir, 1)
	a.rule(l.ID, "save-space", func(r *convert.Rule) { r.AutoReplace = false })
	start := fmt.Sprintf("/api/convert/libraries/%d/start", l.ID)
	waiting := func() bool {
		var o convert.Overview
		a.do("GET", "/api/convert/overview", nil, 200, &o)
		return len(o.Running) == 1 && o.Running[0].Status == "ready" && strings.HasPrefix(o.Running[0].Note, "Waiting for you")
	}
	a.do("POST", start, nil, 200, nil)
	a.until("a new file waiting", waiting)
	if got := listing(t, dir); !strings.Contains(got, "Heat (1995).mkv") || !strings.Contains(got, ".videoplus-new") {
		t.Fatal("before agreeing: " + got)
	}
	a.do("DELETE", "/api/convert/tasks/1", nil, 204, nil)
	if got := listing(t, dir); got != "Heat (1995).mkv" {
		t.Fatal("after discarding: " + got)
	}
	a.do("POST", "/api/convert/tasks/1/retry", nil, 204, nil)
	a.until("a new file waiting again", waiting)
	a.do("POST", "/api/convert/tasks/1/replace", nil, 204, nil)
	if task := a.finished(1)[0]; task.Status != "done" || !task.CanUndo {
		t.Fatalf("task = %+v", task)
	}
}

// Phone and web videos vary their frame rate, and some H.264 keeps full colour
// detail that most devices cannot play.
func TestPlaysEverywhereOddSources(t *testing.T) {
	a := start(t)
	dir := t.TempDir()
	for _, args := range [][]string{
		{"-vf", "select='lt(n,100)+not(mod(n,3))',format=yuv420p", "-fps_mode", "vfr", "-c:v", "libvpx", "-b:v", "4M", "Web (2010).webm"},
		{"-vf", "format=yuv444p", "-c:v", "libx264", "-preset", "ultrafast", "Full (2011).mkv"},
	} {
		args[len(args)-1] = filepath.Join(dir, args[len(args)-1])
		all := append([]string{"-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=24:d=12"}, args...)
		if out, err := exec.Command("ffmpeg", all...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	l := a.movies(dir, 2)
	a.rule(l.ID, "plays-everywhere", nil)
	a.do("POST", fmt.Sprintf("/api/convert/libraries/%d/start", l.ID), nil, 200, nil)
	for _, task := range a.finished(2) {
		if task.Status != "done" {
			t.Errorf("task = %+v", task)
		}
	}
	for _, name := range []string{"Web (2010).mp4", "Full (2011).mp4"} {
		got, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v", "-show_entries", "stream=codec_name,pix_fmt", "-of", "csv=p=0", filepath.Join(dir, name)).Output()
		if err != nil || strings.TrimSpace(string(got)) != "h264,yuv420p" {
			t.Errorf("%s: %v %s", name, err, got)
		}
	}
}
