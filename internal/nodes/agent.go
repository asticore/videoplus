package nodes

import (
	"context"
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/media"
)

// AgentConfig is what a joined computer remembers. It holds a private key.
type AgentConfig struct {
	Server  string   `json:"server"`
	Host    string   `json:"host"` // the main host's key fingerprint
	Code    string   `json:"code"` // until it has been used
	Seed    string   `json:"seed"`
	Name    string   `json:"name"`
	Folders []string `json:"folders"`
	Convert bool     `json:"convert"`
	// Page opens the setup page from other computers, once this program was
	// switched to joined mode.
	Page    string `json:"page,omitempty"`
	Changes bool   `json:"changes"` // let converted files replace the ones in the folders
}

// AgentStatus is what the setup page on the joined computer shows.
type AgentStatus struct {
	Joined    bool     `json:"joined"`
	Connected bool     `json:"connected"`
	Problem   string   `json:"problem"`
	Server    string   `json:"server"`
	Name      string   `json:"name"`
	Folders   []string `json:"folders"`
	Convert   bool     `json:"convert"`
	Changes   bool     `json:"changes"`
	FFmpeg    bool     `json:"ffmpeg"`
}

// AgentInput changes a joined computer's settings. An empty Link keeps the
// current server.
type AgentInput struct {
	Link    string   `json:"link"`
	Name    string   `json:"name"`
	Folders []string `json:"folders"`
	Convert bool     `json:"convert"`
	Changes bool     `json:"changes"`
}

// Agent is Video Plus on a joined computer. It answers the main host, but only
// about the folders its owner chose.
type Agent struct {
	log     *slog.Logger
	path    string
	workDir string
	version string
	tools   *media.Tools
	local   *Local
	bridge  *bridge

	mu        sync.Mutex
	cfg       AgentConfig
	connected bool
	problem   string
	files     *http.Client // to the main host, while connected
	changed   chan struct{}
	left      chan struct{} // its owner left the main server
}

// NewAgent loads what was saved in dir, if anything.
func NewAgent(dir, version string, tools *media.Tools, log *slog.Logger) (*Agent, error) {
	a := &Agent{log: log, path: filepath.Join(dir, "joined.json"), workDir: filepath.Join(dir, "cache", "convert"), version: version,
		tools: tools, local: NewLocal(tools), changed: make(chan struct{}, 1), left: make(chan struct{}, 1)}
	a.bridge = &bridge{open: a.openTask}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(a.path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &a.cfg); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", a.path, err)
	}
	return a, nil
}

func (a *Agent) Status() AgentStatus {
	_, err := a.tools.FFmpeg()
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.cfg
	return AgentStatus{Joined: c.Server != "", Connected: a.connected, Problem: a.problem, Server: c.Server, Name: c.Name,
		Folders: append([]string{}, c.Folders...), Convert: c.Convert, Changes: c.Changes, FFmpeg: err == nil}
}

// Configure saves new settings and connects again with them.
func (a *Agent) Configure(in AgentInput) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.cfg
	if in.Link != "" {
		var err error
		if c.Server, c.Code, c.Host, err = parseJoinLink(in.Link); err != nil {
			return err
		}
		c.Seed = NewSeed()
	}
	if c.Server == "" {
		return errors.New("paste the join link from the main server first")
	}
	if c.Name = strings.TrimSpace(in.Name); c.Name == "" {
		c.Name, _ = os.Hostname()
	}
	c.Name = string([]rune(c.Name)[:min(64, len([]rune(c.Name)))])
	c.Folders = nil
	for _, f := range in.Folders {
		if slices.Contains(a.cfg.Folders, f) { // it may be on a drive that is not connected now
			c.Folders = append(c.Folders, f)
			continue
		}
		if !filepath.IsAbs(f) {
			return fmt.Errorf("enter the full path of %s", f)
		}
		real, err := filepath.EvalSymlinks(f)
		if err != nil {
			return fmt.Errorf("could not open %s: %w", f, plain(err))
		}
		if st, err := os.Stat(real); err != nil || !st.IsDir() {
			return fmt.Errorf("%s is not a folder", f)
		}
		if _, err := os.ReadDir(real); err != nil {
			return fmt.Errorf("could not open %s: %w", f, plain(err))
		}
		if !slices.Contains(c.Folders, real) {
			c.Folders = append(c.Folders, real)
		}
	}
	c.Convert, c.Changes = in.Convert, in.Changes
	if len(c.Folders) == 0 && !c.Convert {
		return errors.New("choose a folder to share, or let this computer convert files")
	}
	if err := a.save(c); err != nil {
		return err
	}
	a.problem = ""
	a.poke()
	return nil
}

// Join saves a join link. Folders and converting are chosen after that, on the
// setup page. It returns the key that opens the page from other computers.
func (a *Agent) Join(link string) (string, error) {
	server, code, host, err := parseJoinLink(link)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c := AgentConfig{Server: server, Code: code, Host: host, Seed: NewSeed(), Page: crand.Text()}
	c.Name, _ = os.Hostname()
	a.problem = ""
	if err := a.save(c); err != nil {
		return "", err
	}
	a.poke()
	return c.Page, nil
}

// Leave forgets the main server, the shared folders and this computer's key.
func (a *Agent) Leave() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	a.cfg, a.problem = AgentConfig{}, ""
	a.poke()
	select {
	case a.left <- struct{}{}:
	default:
	}
	return nil
}

func (a *Agent) poke() {
	select {
	case a.changed <- struct{}{}:
	default:
	}
}

// save needs a.mu.
func (a *Agent) save(c AgentConfig) error {
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := a.path + ".new"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, a.path); err != nil {
		return err
	}
	a.cfg = c
	return nil
}

func (a *Agent) config() AgentConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

func (a *Agent) set(connected bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.connected, a.problem = connected, ""
	if err != nil {
		a.problem = err.Error()
	}
}

// Run stays connected to the main host until ctx ends.
func (a *Agent) Run(ctx context.Context) error {
	os.RemoveAll(a.workDir) // left over from a crash
	wait := time.Second
	for ctx.Err() == nil {
		var retry <-chan time.Time
		if cfg := a.config(); cfg.Server != "" {
			began := time.Now()
			err := a.session(ctx, cfg)
			if ctx.Err() != nil {
				break
			}
			if time.Since(began) > time.Minute {
				wait = time.Second
			}
			a.set(false, err)
			var no *refusal
			if errors.As(err, &no) && no.Final {
				a.log.Error("the main server said no", "reason", err)
			} else {
				a.log.Warn("not connected to the main server; trying again", "server", cfg.Server, "reason", err, "wait", wait)
				retry = time.After(wait/2 + rand.N(wait))
				wait = min(wait*2, time.Minute)
			}
		}
		select {
		case <-ctx.Done():
		case <-retry:
		case <-a.changed:
			wait = time.Second
		}
	}
	return nil
}

// session is one connection. It ends when settings change.
func (a *Agent) session(ctx context.Context, cfg AgentConfig) error {
	id, err := ParseIdentity(cfg.Seed)
	if err != nil {
		return err
	}
	h := Hello{Kind: kindControl, Code: cfg.Code, Name: cfg.Name, Platform: runtime.GOOS + "/" + runtime.GOARCH, Version: a.version,
		Storage: len(cfg.Folders) > 0, Worker: cfg.Convert, Changes: cfg.Changes && len(cfg.Folders) > 0}
	c, err := dial(ctx, cfg.Server, id, cfg.Host, h)
	if err != nil {
		return err
	}
	defer c.Close()
	files := clientOn(func(ctx context.Context) (net.Conn, error) {
		return dial(ctx, cfg.Server, id, cfg.Host, Hello{Kind: kindFiles, Version: a.version})
	})
	files.Transport.(*http.Transport).IdleConnTimeout = time.Minute
	defer files.CloseIdleConnections()

	a.mu.Lock()
	if a.cfg.Seed == cfg.Seed && a.cfg.Code != "" {
		done := a.cfg
		done.Code = ""
		if err := a.save(done); err != nil {
			a.mu.Unlock()
			return err
		}
	}
	a.connected, a.problem, a.files = true, "", files
	a.mu.Unlock()
	a.log.Info("connected to the main server", "server", cfg.Server)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var changed bool
	var wg sync.WaitGroup
	wg.Go(func() {
		select {
		case <-a.changed:
			changed = true
			cancel()
		case <-ctx.Done():
		}
	})
	serveOn(ctx, c, a.handler(cfg))
	cancel()
	wg.Wait()
	if changed {
		a.poke() // for Run, so it connects again at once
	}
	return errors.New("the connection was lost")
}

func inside(folder, p string) bool {
	rel, err := filepath.Rel(folder, p)
	return err == nil && filepath.IsLocal(rel)
}

// shared checks that a file or folder is in one of the shared folders, also
// after following links.
func (c AgentConfig) shared(root, rel string) error {
	p, err := resolve(root, rel)
	if err != nil {
		return err
	}
	for _, f := range c.Folders {
		if !filepath.IsAbs(root) || !inside(f, root) || !inside(f, p) {
			continue
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			return err
		}
		top, err := filepath.EvalSymlinks(f)
		if err != nil {
			return err
		}
		if inside(top, real) {
			return nil
		}
	}
	return errors.New("the owner of that computer does not share this folder")
}

// handler is everything the main host can ask of this computer.
func (a *Agent) handler(cfg AgentConfig) http.Handler {
	mux := http.NewServeMux()
	about := func(path string, do func(ctx context.Context, t target) (any, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			var t target
			err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&t)
			var out any
			if err == nil {
				out, err = do(r.Context(), t)
			}
			reply(w, out, err)
		})
	}
	checked := func(do func(ctx context.Context, t target) (any, error)) func(context.Context, target) (any, error) {
		return func(ctx context.Context, t target) (any, error) {
			if err := cfg.shared(t.Root, t.Rel); err != nil {
				return nil, err
			}
			return do(ctx, t)
		}
	}
	about("/ping", func(context.Context, target) (any, error) { return true, nil })
	about("/walk", checked(func(ctx context.Context, t target) (any, error) { return a.local.Walk(ctx, t.Root, t.Extensions) }))
	about("/readdir", checked(func(ctx context.Context, t target) (any, error) { return a.local.ReadDir(ctx, t.Root, t.Rel) }))
	about("/probe", checked(func(ctx context.Context, t target) (any, error) { return a.local.Probe(ctx, t.Root, t.Rel) }))
	about("/stat", checked(func(ctx context.Context, t target) (any, error) {
		f, e, err := a.local.Open(ctx, t.Root, t.Rel)
		if err == nil {
			f.Close()
		}
		return e, err
	}))
	about("/browse", func(ctx context.Context, t target) (any, error) { return a.browse(ctx, cfg, t.Root) })

	query := func(r *http.Request) (string, string) { return r.URL.Query().Get("root"), r.URL.Query().Get("rel") }
	mux.HandleFunc("GET /file", func(w http.ResponseWriter, r *http.Request) {
		root, rel := query(r)
		err := cfg.shared(root, rel)
		if err != nil {
			reply(w, nil, err)
			return
		}
		f, e, err := a.local.Open(r.Context(), root, rel)
		if err != nil {
			reply(w, nil, err)
			return
		}
		defer f.Close()
		serveFile(w, r, f, e)
	})
	mux.HandleFunc("PUT /file", func(w http.ResponseWriter, r *http.Request) {
		root, rel := query(r)
		p, err := cfg.newFile(root, rel)
		if err == nil {
			err = createFile(p, r.Body, r.ContentLength)
		}
		reply(w, true, err)
	})
	about("/remove", checked(func(ctx context.Context, t target) (any, error) {
		if !cfg.Changes {
			return nil, errNoChanges
		}
		return true, a.local.Remove(ctx, t.Root, t.Rel)
	}))
	mux.HandleFunc("POST /rename", func(w http.ResponseWriter, r *http.Request) {
		var q renameRequest
		err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q)
		if err == nil && !cfg.Changes {
			err = errNoChanges
		}
		if err == nil {
			err = cfg.shared(q.Root, q.From) // the new name is in the same folder
		}
		if err == nil {
			err = a.local.Rename(r.Context(), q.Root, q.From, q.To)
		}
		reply(w, true, err)
	})
	mux.HandleFunc("POST /convert", func(w http.ResponseWriter, r *http.Request) {
		var req convertRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			reply(w, nil, err)
			return
		}
		var mu sync.Mutex
		send := func(u convertUpdate) {
			mu.Lock()
			defer mu.Unlock()
			json.NewEncoder(w).Encode(u)
			http.NewResponseController(w).Flush()
		}
		err := a.convert(r.Context(), cfg, req, func(d time.Duration) { send(convertUpdate{Micros: d.Microseconds()}) })
		if err != nil {
			f := fail(err)
			send(convertUpdate{Failed: &f})
			return
		}
		send(convertUpdate{Done: true})
	})
	return mux
}

// newFile checks where a new file would go.
func (c AgentConfig) newFile(root, rel string) (string, error) {
	if !c.Changes {
		return "", errNoChanges
	}
	p, err := resolve(root, rel)
	if err != nil {
		return "", err
	}
	if !outputs[strings.ToLower(filepath.Ext(p))] && !sidecars[strings.ToLower(filepath.Ext(p))] {
		return "", fmt.Errorf("this computer does not accept new %s files", filepath.Ext(p))
	}
	dir, err := filepath.Rel(root, filepath.Dir(p))
	if err != nil {
		return "", err
	}
	return p, c.shared(root, filepath.ToSlash(dir))
}

// browse shows the shared folders as the top level.
func (a *Agent) browse(ctx context.Context, cfg AgentConfig, path string) (Listing, error) {
	if path == "" {
		out := Listing{Folders: []Folder{}}
		for _, f := range cfg.Folders {
			out.Folders = append(out.Folders, Folder{f, f})
		}
		return out, nil
	}
	if err := cfg.shared(path, ""); err != nil {
		return Listing{Folders: []Folder{}}, err
	}
	l, err := a.local.Browse(ctx, path)
	if err == nil && (l.Parent == nil || cfg.shared(*l.Parent, "") != nil) {
		l.Parent = new(string)
	}
	return l, err
}

func (a *Agent) client() (*http.Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.files == nil {
		return nil, ErrOffline
	}
	return a.files, nil
}

// openTask opens a conversion's input on the main host. The task id is in Root.
func (a *Agent) openTask(ctx context.Context, l Location) (io.ReadSeekCloser, Entry, error) {
	var e Entry
	c, err := a.client()
	if err != nil {
		return nil, e, err
	}
	if err := call(ctx, c, "/tasks/"+l.Root+"/stat", struct{}{}, &e); err != nil {
		return nil, e, err
	}
	return &remoteFile{ctx: ctx, client: c, path: "/tasks/" + l.Root + "/input", size: e.Size}, e, nil
}

func (a *Agent) convert(ctx context.Context, cfg AgentConfig, req convertRequest, report func(time.Duration)) error {
	if !cfg.Convert {
		return errors.New("the owner of that computer has switched converting off")
	}
	if err := checkArgs(req.Args, req.Name); err != nil {
		return err
	}
	var in string
	var err error
	before := safeInput("http,tcp")
	if req.Input != nil {
		if err := cfg.shared(req.Input.Root, req.Input.Rel); err != nil {
			return err
		}
		before = safeInput("file")
		in, err = a.local.Input(ctx, req.Input.Root, req.Input.Rel)
	} else {
		in, err = a.bridge.url(Location{0, req.ID, req.From})
	}
	if err != nil {
		return err
	}
	return convertVia(ctx, a.tools, a.workDir, before, in, req.Args, req.Name, report, func(f *os.File, size int64) error {
		if req.Output != nil {
			p, err := cfg.newFile(req.Output.Root, req.Output.Rel)
			if err != nil {
				return err
			}
			return createFile(p, f, size)
		}
		c, err := a.client()
		if err != nil {
			return err
		}
		res, err := send(ctx, c, "PUT", "/tasks/"+req.ID+"/output", io.NopCloser(f), size, nil)
		if err == nil {
			res.Body.Close()
		}
		return err
	})
}
