package computers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "github.com/asticore/videoplus/internal/all"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/computers"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/server"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type host struct {
	t     *testing.T
	url   string
	token string
	nodes *nodes.Registry
}

func start(t *testing.T) *host {
	t.Helper()
	h := &host{t: t}
	peek := module.Module{ID: "peek", Name: "Test", Default: true, Init: func(d module.Deps) (module.Parts, error) {
		h.nodes = d.Nodes
		return module.Parts{}, nil
	}}
	s, err := server.New(t.Context(), config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}, quiet, append(module.All(), peek))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	web := httptest.NewServer(s.Handler())
	h.url = web.URL
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		web.Close()
		s.Close()
	})
	var in auth.Login
	h.do("POST", "/api/setup", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	h.token = in.Token
	return h
}

func (h *host) do(method, path string, body any, want int, out any) {
	h.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	req, err := http.NewRequest(method, h.url+path, bytes.NewReader(raw))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		h.t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, want, got)
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *host) link() string {
	h.t.Helper()
	var l computers.JoinLink
	h.do("POST", "/api/computers/links", nil, 201, &l)
	if !strings.HasPrefix(l.Link, "http://") || !l.LocalOnly {
		h.t.Fatalf("link = %+v", l)
	}
	// Tests must not depend on the network address of this computer.
	return h.url + l.Link[strings.Index(l.Link, "/join/"):]
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 800 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out: " + what)
}

func agent(t *testing.T, dir string) (*nodes.Agent, func()) {
	t.Helper()
	a, err := nodes.NewAgent(dir, "test", media.New("", ""), quiet)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return a, stop
}

// join connects a new computer and returns its id.
func (h *host) join(in nodes.AgentInput) (int64, *nodes.Agent) {
	h.t.Helper()
	a, _ := agent(h.t, h.t.TempDir())
	in.Link = h.link()
	if err := a.Configure(in); err != nil {
		h.t.Fatal(err)
	}
	var id int64
	until(h.t, in.Name+" joins", func() bool {
		for _, c := range h.list() {
			if c.Name == in.Name && c.Online {
				id = c.ID
			}
		}
		if _, err := h.nodes.Get(id); id > 0 && len(in.Folders) > 0 && err != nil {
			return false
		}
		return id > 0 && (!in.Convert || h.nodes.Workers()[id] != nil)
	})
	return id, a
}

func (h *host) list() []computers.Computer {
	h.t.Helper()
	var out []computers.Computer
	h.do("GET", "/api/computers", nil, 200, &out)
	return out
}

func write(t *testing.T, content string, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(content), 0o644)); err != nil {
		t.Fatal(err)
	}
	return p
}

func folder(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestJoinedFilesAppearInLibraries(t *testing.T) {
	h := start(t)
	dir := folder(t)
	big := strings.Repeat("0123456789", 300_000)
	write(t, big, dir, "Heat (1995)", "Heat 100%#&+.mkv")
	id, a := h.join(nodes.AgentInput{Name: "Laptop", Folders: []string{dir}})

	var l nodes.Listing
	h.do("GET", "/api/browse?node=2", nil, 200, &l)
	if id != 2 || len(l.Folders) != 1 || l.Folders[0].Path != dir {
		t.Fatalf("id %d, listing %+v", id, l)
	}
	h.do("POST", "/api/libraries", library.LibraryInput{Name: "Movies", Kind: "movies", Folders: []library.Folder{{NodeID: id, Path: dir}}}, 201, nil)
	var p library.Page
	until(t, "the title appears", func() bool { h.do("GET", "/api/items", nil, 200, &p); return p.Total == 1 })

	loc := nodes.Location{Node: id, Root: dir, Rel: "Heat (1995)/Heat 100%#&+.mkv"}
	f, e, err := h.nodes.Open(t.Context(), loc)
	if err != nil || e.Size != int64(len(big)) {
		t.Fatalf("open: %+v %v", e, err)
	}
	defer f.Close()
	if all, err := io.ReadAll(f); err != nil || string(all) != big {
		t.Fatalf("read %d bytes: %v", len(all), err)
	}
	f.Seek(-5, io.SeekEnd)
	if end, err := io.ReadAll(f); err != nil || string(end) != "56789" {
		t.Fatalf("end = %q %v", end, err)
	}

	// What ffmpeg and the player use.
	in, err := h.nodes.Input(t.Context(), loc)
	if err != nil {
		t.Fatal(err)
	}
	get := func(url string) (int, string) {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("Range", "bytes=1000001-1000004")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := get(in); code != 206 || body != "1234" {
		t.Fatalf("range = %d %q", code, body)
	}
	if code, _ := get(strings.Replace(in, "//127.0.0.1", "//127.0.0.1", 1)[:len(in)-60] + "x/y"); code != 404 {
		t.Fatalf("a changed address gave %d", code)
	}

	// Turning the computer off keeps the title.
	if err := a.Configure(nodes.AgentInput{Name: "Laptop", Convert: true}); err != nil {
		t.Fatal(err)
	}
	until(t, "sharing stops", func() bool { _, err := h.nodes.Get(id); return errors.Is(err, nodes.ErrOffline) })
	h.do("GET", "/api/items", nil, 200, &p)
	if p.Total != 1 {
		t.Fatal("the title went away with the computer")
	}
	h.do("DELETE", "/api/computers/2", nil, 204, nil)
	until(t, "the title is hidden", func() bool { h.do("GET", "/api/items", nil, 200, &p); return p.Total == 0 })
}

func TestOnlySharedFoldersCanBeRead(t *testing.T) {
	h := start(t)
	top := folder(t)
	dir := filepath.Join(top, "shared")
	write(t, "ok", dir, "a.mkv")
	secret := write(t, "secret", top, "private", "secret.mkv")
	if runtime.GOOS != "windows" { // links need extra rights there
		if err := errors.Join(os.Symlink(secret, filepath.Join(dir, "link.mkv")), os.Symlink(filepath.Dir(secret), filepath.Join(dir, "linked"))); err != nil {
			t.Fatal(err)
		}
	}
	id, _ := h.join(nodes.AgentInput{Name: "Laptop", Folders: []string{dir}})
	n, err := h.nodes.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if f, _, err := n.Open(ctx, dir, "a.mkv"); err != nil {
		t.Fatal(err)
	} else {
		f.Close()
	}
	for _, c := range [][2]string{{top, "private/secret.mkv"}, {dir, "../private/secret.mkv"}, {dir, "link.mkv"}, {dir, "linked/secret.mkv"}, {dir + "/../private", "secret.mkv"}, {"", secret}, {"/", "etc/passwd"}} {
		if _, _, err := n.Open(ctx, c[0], c[1]); err == nil {
			t.Errorf("opened %v", c)
		}
		if _, err := n.Probe(ctx, c[0], c[1]); err == nil {
			t.Errorf("probed %v", c)
		}
	}
	for _, p := range []string{top, filepath.Join(dir, ".."), "/"} {
		if _, err := n.Browse(ctx, p); err == nil {
			t.Errorf("browsed %s", p)
		}
		if _, err := n.Walk(ctx, p, []string{".mkv"}); err == nil {
			t.Errorf("walked %s", p)
		}
		if _, err := n.ReadDir(ctx, p, ""); err == nil {
			t.Errorf("listed %s", p)
		}
	}
}

func TestKeysAndCodes(t *testing.T) {
	h := start(t)
	dir := folder(t)
	link := h.link()
	in := nodes.AgentInput{Link: link, Name: "First", Folders: []string{dir}}
	data := t.TempDir()
	first, stop := agent(t, data)
	if err := first.Configure(in); err != nil {
		t.Fatal(err)
	}
	until(t, "the first one connects", func() bool { return first.Status().Connected })

	// A link works once.
	second, _ := agent(t, t.TempDir())
	in.Name = "Second"
	if err := second.Configure(in); err != nil {
		t.Fatal(err)
	}
	until(t, "the second one is refused", func() bool { return strings.Contains(second.Status().Problem, "new join link") })
	if n := len(h.list()); n != 2 {
		t.Fatalf("%d computers, want 2", n)
	}

	// The key is remembered after a restart, and pausing survives it.
	h.do("PUT", "/api/computers/2", computers.ComputerInput{Name: "Attic", Paused: true}, 204, nil)
	if _, err := h.nodes.Get(2); !errors.Is(err, nodes.ErrOffline) {
		t.Fatalf("paused, but get = %v", err)
	}
	stop()
	until(t, "it goes offline", func() bool { return !h.list()[1].Online })
	again, _ := agent(t, data)
	until(t, "it connects again", func() bool { return h.list()[1].Online })
	if c := h.list()[1]; c.Name != "Attic" || !c.Paused {
		t.Fatalf("computer = %+v", c)
	}
	if _, err := h.nodes.Get(2); !errors.Is(err, nodes.ErrOffline) {
		t.Fatalf("still paused, but get = %v", err)
	}
	h.do("PUT", "/api/computers/2", computers.ComputerInput{Name: "Attic"}, 204, nil)
	if _, err := h.nodes.Get(2); err != nil {
		t.Fatal(err)
	}

	// Removing it cancels the key.
	h.do("DELETE", "/api/computers/2", nil, 204, nil)
	until(t, "the removed one is refused", func() bool { return strings.Contains(again.Status().Problem, "new join link") })
	h.do("DELETE", "/api/computers/1", nil, 400, nil)

	// A server with another key is not trusted, whatever its address is.
	other := start(t)
	fake := h.url + strings.TrimPrefix(other.link(), other.url)
	third, _ := agent(t, t.TempDir())
	if err := third.Configure(nodes.AgentInput{Link: fake, Name: "Third", Folders: []string{dir}}); err != nil {
		t.Fatal(err)
	}
	until(t, "the wrong server is noticed", func() bool { return strings.Contains(third.Status().Problem, "not the one that made") })
}

func TestConvertAcrossComputers(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	h := start(t)
	local, storage, readOnly := folder(t), folder(t), folder(t)
	for _, d := range []string{local, storage, readOnly} {
		if out, err := exec.Command(ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=s=320x240:d=3", "-c:v", "mpeg4", filepath.Join(d, "in.mkv")).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	nas, _ := h.join(nodes.AgentInput{Name: "NAS", Folders: []string{storage}, Convert: true, Changes: true})
	ro, _ := h.join(nodes.AgentInput{Name: "Read only", Folders: []string{readOnly}})
	fast, _ := h.join(nodes.AgentInput{Name: "Fast", Convert: true})
	const here = nodes.LocalID
	at := func(node int64, root, rel string) nodes.Location {
		return nodes.Location{Node: node, Root: root, Rel: rel}
	}
	args := []string{"-vf", "scale=160:-2", "-c:v", "mpeg4"}
	ctx := t.Context()

	for _, c := range []struct {
		name    string
		worker  int64
		in, out nodes.Location
	}{
		{"worker, files on the main host", fast, at(here, local, "in.mkv"), at(here, local, "a.mkv")},
		{"worker, files on another computer", fast, at(nas, storage, "in.mkv"), at(nas, storage, "b.mkv")},
		{"worker, from one computer to the main host", fast, at(ro, readOnly, "in.mkv"), at(here, local, "c.mp4")},
		{"a computer's own files", nas, at(nas, storage, "in.mkv"), at(nas, storage, ".videoplus-new-1.mkv")},
		{"main host, files on another computer", here, at(nas, storage, "in.mkv"), at(nas, storage, "e.mkv")},
		{"main host, own files", here, at(here, local, "in.mkv"), at(here, local, "f.mkv")},
	} {
		var last time.Duration
		if err := h.nodes.Workers()[c.worker].Convert(ctx, nodes.Task{Input: c.in, Args: args, Output: c.out}, func(d time.Duration) { last = d }); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		p, err := media.New("", "").Probe(ctx, filepath.Join(c.out.Root, c.out.Rel), c.out.Rel)
		if err != nil || p.Video == nil || p.Video.Width != 160 || p.DurationMs < 2900 || last < 2*time.Second {
			t.Errorf("%s: %+v, progress %s, %v", c.name, p, last, err)
		}
	}

	for name, task := range map[string]nodes.Task{
		"already exists": {Input: at(here, local, "in.mkv"), Output: at(here, local, "a.mkv"), Args: args},
		"not allowed":    {Input: at(here, local, "in.mkv"), Output: at(ro, readOnly, "x.mkv"), Args: args},
		"not accept":     {Input: at(here, local, "in.mkv"), Output: at(here, local, "x.mkv"), Args: []string{"-i", "/etc/passwd"}},
		"ffmpeg":         {Input: at(here, local, "in.mkv"), Output: at(here, local, "x.mkv"), Args: []string{"-c:v", "nonsense"}},
	} {
		err := h.nodes.Workers()[fast].Convert(ctx, task, func(time.Duration) {})
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}

	slow, cancel := context.WithCancel(ctx)
	err = h.nodes.Workers()[fast].Convert(slow, nodes.Task{Input: at(here, local, "in.mkv"), Output: at(here, local, "y.mkv"),
		Args: []string{"-vf", "nlmeans=s=10,scale=1920:-2", "-c:v", "mpeg4"}}, func(time.Duration) { cancel() })
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	for _, d := range []string{local, storage, readOnly} {
		left, _ := filepath.Glob(filepath.Join(d, ".videoplus-.*"))
		more, _ := filepath.Glob(filepath.Join(d, "[xy].mkv"))
		if len(left)+len(more) > 0 {
			t.Errorf("left behind: %v %v", left, more)
		}
	}
}

func TestReplaceFiles(t *testing.T) {
	h := start(t)
	open, closed := folder(t), folder(t)
	for _, d := range []string{open, closed} {
		write(t, "old", d, "sub", "Film.mkv")
		write(t, "new", d, "sub", ".videoplus-new-1.mkv")
	}
	a, _ := h.join(nodes.AgentInput{Name: "Open", Folders: []string{open}, Changes: true})
	b, _ := h.join(nodes.AgentInput{Name: "Closed", Folders: []string{closed}})
	type replacer interface {
		Rename(ctx context.Context, root, from, to string) error
		Remove(ctx context.Context, root, rel string) error
	}
	get := func(id int64) replacer {
		n, err := h.nodes.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return n.(replacer)
	}
	ctx := t.Context()
	const film, fresh, aside = "sub/Film.mkv", "sub/.videoplus-new-1.mkv", "sub/.videoplus-old-1.mkv"
	for _, err := range []error{get(b).Rename(ctx, closed, film, aside), get(b).Remove(ctx, closed, fresh)} {
		if err == nil || !strings.Contains(err.Error(), "not allowed changes") {
			t.Errorf("without permission: %v", err)
		}
	}
	for id, root := range map[int64]string{a: open, nodes.LocalID: closed} { // the main host reads its own disk
		n := get(id)
		for _, bad := range [][2]string{{fresh, film}, {film, "sub/Other.mkv"}, {film, ".videoplus-old-1.mkv"}, {film, "sub/.videoplus-old-1.sh"}, {"sub", ".videoplus-sub"}, {"sub/none.mkv", aside}, {"../x.mkv", "../.videoplus-x.mkv"}} {
			if n.Rename(ctx, root, bad[0], bad[1]) == nil {
				t.Errorf("node %d renamed %v", id, bad)
			}
		}
		if n.Remove(ctx, root, film) == nil {
			t.Errorf("node %d removed a normal file", id)
		}
		if err := errors.Join(n.Rename(ctx, root, film, aside), n.Rename(ctx, root, fresh, film), n.Remove(ctx, root, aside)); err != nil {
			t.Fatalf("node %d: %v", id, err)
		}
		left, _ := os.ReadDir(filepath.Join(root, "sub"))
		if got, _ := os.ReadFile(filepath.Join(root, "sub", "Film.mkv")); string(got) != "new" || len(left) != 1 {
			t.Errorf("node %d: film is %q with %d files", id, got, len(left))
		}
	}
}

func TestAddressSettings(t *testing.T) {
	h := start(t)
	for _, bad := range []computers.AddressInput{
		{Mode: "domain", Domain: "localhost", Port: 8443}, {Mode: "domain", Domain: "a b.com", Port: 8443}, {Mode: "domain", Domain: "x.com", Port: 0},
		{Mode: "other", URL: "http://media.example.com"}, {Mode: "other", URL: "https://media.example.com/path"}, {Mode: "tunnel", URL: "https://media.example.com"}, {Mode: "x"},
	} {
		h.do("PUT", "/api/computers/address", bad, 400, nil)
	}
	var a computers.Address
	h.do("PUT", "/api/computers/address", computers.AddressInput{Mode: "tunnel", URL: "https://media.example.com/", Token: "cloudflared service install abc123"}, 200, &a)
	if !a.HasToken || a.URL != "https://media.example.com" || a.Ready {
		t.Fatalf("address = %+v", a)
	}
	raw, _ := json.Marshal(a)
	if strings.Contains(string(raw), "abc123") {
		t.Fatal("the tunnel token is shown")
	}
	h.do("PUT", "/api/computers/address", computers.AddressInput{}, 200, nil)
	h.do("POST", "/api/computers/address/check", nil, 400, nil)
}

func TestSetupPageNeedsKey(t *testing.T) {
	a, _ := agent(t, t.TempDir())
	url, err := a.ServePage(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base, key, _ := strings.Cut(url, "#")
	for _, c := range []struct {
		key  string
		want int
	}{{"", 403}, {"wrong", 403}, {key, 200}} {
		req, _ := http.NewRequest("GET", base+"browse?path=/", nil)
		req.Header.Set("X-Key", c.key)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != c.want && !(runtime.GOOS == "windows" && c.want == 200) {
			t.Errorf("key %q gave %d, want %d", c.key, res.StatusCode, c.want)
		}
	}
}
