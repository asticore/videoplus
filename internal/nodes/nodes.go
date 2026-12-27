// Package nodes hides which computer a file is on.
//
// The main host is node 1. Other computers join it, either to share folders or
// to convert files. All code that reads library files goes through a Node, so
// it works the same for a local disk and for a computer across the internet.
package nodes

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/media"
)

// LocalID is the main host.
const LocalID int64 = 1

// ErrOffline means the computer that has the file is not connected.
var ErrOffline = errors.New("that computer is offline")

// Location is where a file is. Rel always uses forward slashes. Root is in the
// node's own style, such as D:\Movies, so never take it apart or join to it.
type Location struct {
	Node int64  `json:"nodeId"`
	Root string `json:"root"`
	Rel  string `json:"rel"`
}

// Entry is a file found by Walk.
type Entry struct {
	Rel      string `json:"rel"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"` // Unix milliseconds
}

// WalkResult lists files, and folders that could not be read.
type WalkResult struct {
	Entries    []Entry  `json:"entries"`
	Unreadable []string `json:"unreadable"`
}

// Listing is one level of the folder picker.
type Listing struct {
	Path    string   `json:"path"`   // "" is the list of drives on Windows
	Parent  *string  `json:"parent"` // null at the top
	Folders []Folder `json:"folders"`
}

type Folder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Node is a computer that holds files. Methods return ErrOffline when it cannot
// be reached.
type Node interface {
	// Walk finds every file below root with one of the extensions, skipping
	// hidden, system and extras folders.
	Walk(ctx context.Context, root string, extensions []string) (WalkResult, error)
	// ReadDir returns the names in one folder.
	ReadDir(ctx context.Context, root, rel string) ([]string, error)
	Open(ctx context.Context, root, rel string) (io.ReadSeekCloser, Entry, error)
	Probe(ctx context.Context, root, rel string) (media.Probe, error)
	// Input returns what to put after ffmpeg's -i on the main host: a file: path,
	// or a loopback URL for a file on another computer.
	Input(ctx context.Context, root, rel string) (string, error)
	// Browse lists folders for the folder picker.
	Browse(ctx context.Context, path string) (Listing, error)
}

// Task is one conversion. The worker runs:
//
//	ffmpeg -i <Input> <Args...> <Output>
type Task struct {
	Input  Location `json:"input"`
	Args   []string `json:"args"`
	Output Location `json:"output"`
}

// Worker is a computer that converts files.
type Worker interface {
	// Convert reports how much of the output is written. The output is complete
	// or absent when it returns, never partial.
	Convert(ctx context.Context, t Task, report func(done time.Duration)) error
}

// Registry knows which nodes are connected right now.
type Registry struct {
	local *Local

	mu      sync.RWMutex
	nodes   map[int64]Node
	workers map[int64]Worker
}

func NewRegistry(tools *media.Tools) *Registry {
	l := &Local{tools: tools}
	return &Registry{local: l, nodes: map[int64]Node{LocalID: l}, workers: map[int64]Worker{LocalID: l}}
}

// Get returns a connected node, or ErrOffline.
func (r *Registry) Get(id int64) (Node, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if n, ok := r.nodes[id]; ok {
		return n, nil
	}
	return nil, ErrOffline
}

// Workers returns the connected computers that convert files.
func (r *Registry) Workers() map[int64]Worker {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[int64]Worker, len(r.workers))
	for id, w := range r.workers {
		out[id] = w
	}
	return out
}

// Connect adds a computer that has just come online. Either role may be nil.
func (r *Registry) Connect(id int64, n Node, w Worker) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n != nil {
		r.nodes[id] = n
	}
	if w != nil {
		r.workers[id] = w
	}
}

// Disconnect removes a computer that went offline. The main host stays.
func (r *Registry) Disconnect(id int64) {
	if id == LocalID {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.nodes, id)
	delete(r.workers, id)
}

// Open opens a file wherever it is.
func (r *Registry) Open(ctx context.Context, l Location) (io.ReadSeekCloser, Entry, error) {
	n, err := r.Get(l.Node)
	if err != nil {
		return nil, Entry{}, err
	}
	return n.Open(ctx, l.Root, l.Rel)
}

// Input returns an ffmpeg input for a file wherever it is.
func (r *Registry) Input(ctx context.Context, l Location) (string, error) {
	n, err := r.Get(l.Node)
	if err != nil {
		return "", err
	}
	return n.Input(ctx, l.Root, l.Rel)
}
