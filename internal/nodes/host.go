package nodes

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/media"
)

// Host is the main host's side of the connections to joined computers.
type Host struct {
	registry *Registry
	tools    *media.Tools
	workDir  string
	bridge   *bridge

	mu    sync.Mutex
	tasks map[string]running
}

type running struct {
	worker int64
	task   Task
}

// NewHost also teaches the main host's own worker to use files on other
// computers. workDir holds unfinished conversions.
func NewHost(reg *Registry, tools *media.Tools, workDir string) *Host {
	h := &Host{registry: reg, tools: tools, workDir: workDir, bridge: &bridge{open: reg.Open}, tasks: map[string]running{}}
	reg.Connect(LocalID, nil, hostWorker{h})
	return h
}

// Connected makes a welcomed computer's files and worker available. It returns
// an error if the computer has already gone.
func (h *Host) Connected(ctx context.Context, id int64, in *Incoming) (*Remote, error) {
	r := &Remote{id: id, client: clientOn(once(in.conn)), host: h, changes: in.Changes}
	ctx, cancel := context.WithTimeout(ctx, connectWithin)
	defer cancel()
	var ok bool
	// The first request also starts the checks that notice a lost connection.
	return r, call(ctx, r.client, "/ping", struct{}{}, &ok)
}

// begin lets a worker fetch the files of one task until end is called.
func (h *Host) begin(worker int64, t Task) (id string, end func()) {
	id = rand.Text()
	h.mu.Lock()
	h.tasks[id] = running{worker, t}
	h.mu.Unlock()
	return id, func() {
		h.mu.Lock()
		delete(h.tasks, id)
		h.mu.Unlock()
	}
}

// ServeFiles answers a worker's requests until it disconnects. It only gives
// access to the files of tasks that this worker is running.
func (h *Host) ServeFiles(ctx context.Context, worker int64, in *Incoming) {
	find := func(r *http.Request) (Task, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		t, ok := h.tasks[r.PathValue("id")]
		if !ok || t.worker != worker {
			return Task{}, errors.New("that conversion was cancelled")
		}
		return t.task, nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /tasks/{id}/stat", func(w http.ResponseWriter, r *http.Request) {
		t, err := find(r)
		var e Entry
		if err == nil {
			var f io.Closer
			if f, e, err = h.registry.Open(r.Context(), t.Input); err == nil {
				f.Close()
			}
		}
		reply(w, e, err)
	})
	mux.HandleFunc("GET /tasks/{id}/input", func(w http.ResponseWriter, r *http.Request) {
		t, err := find(r)
		if err != nil {
			reply(w, nil, err)
			return
		}
		f, e, err := h.registry.Open(r.Context(), t.Input)
		if err != nil {
			reply(w, nil, err)
			return
		}
		defer f.Close()
		serveFile(w, r, f, e)
	})
	mux.HandleFunc("PUT /tasks/{id}/output", func(w http.ResponseWriter, r *http.Request) {
		t, err := find(r)
		if err == nil {
			err = h.create(r.Context(), t.Output, r.Body, r.ContentLength)
		}
		reply(w, true, err)
	})
	serveOn(ctx, in.conn, mux)
}

func (h *Host) create(ctx context.Context, l Location, body io.Reader, size int64) error {
	if l.Node == LocalID {
		p, err := resolve(l.Root, l.Rel)
		if err != nil {
			return err
		}
		return createFile(p, body, size)
	}
	n, err := h.registry.Get(l.Node)
	if err != nil {
		return err
	}
	r, ok := n.(*Remote)
	if !ok {
		return errNoChanges
	}
	return r.create(ctx, l.Root, l.Rel, body, size)
}

// checkOutput finds out before hours of work whether the result can be saved.
func (h *Host) checkOutput(ctx context.Context, l Location) error {
	n, err := h.registry.Get(l.Node)
	if err != nil {
		return err
	}
	if r, ok := n.(*Remote); ok && !r.changes {
		return errNoChanges
	}
	f, _, err := n.Open(ctx, l.Root, l.Rel)
	if err == nil {
		f.Close()
		return fmt.Errorf("%s already exists", l.Rel)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// createFile writes beside the final name and renames at the end, so a file is
// complete or absent. size of -1 means unknown.
func createFile(p string, body io.Reader, size int64) (err error) {
	if _, err := os.Lstat(p); err == nil {
		return fmt.Errorf("%s already exists", filepath.Base(p))
	}
	tmp := filepath.Join(filepath.Dir(p), ".videoplus-"+filepath.Base(p))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer os.Remove(tmp) // does nothing after the rename
	n, err := io.Copy(f, body)
	if err == nil && size >= 0 && n != size {
		err = io.ErrUnexpectedEOF
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// hostWorker converts on the main host.
type hostWorker struct{ *Host }

func (h hostWorker) Convert(ctx context.Context, t Task, report func(time.Duration)) error {
	if t.Input.Node == LocalID && t.Output.Node == LocalID {
		return h.registry.local.Convert(ctx, t, report)
	}
	if err := h.checkOutput(ctx, t.Output); err != nil {
		return err
	}
	in, err := h.registry.Input(ctx, t.Input)
	if err != nil {
		return err
	}
	return convertVia(ctx, h.tools, h.workDir, safeInput("http,tcp,file"), in, t.Args, base(t.Output.Rel), report, func(f *os.File, size int64) error {
		return h.create(ctx, t.Output, f, size)
	})
}
