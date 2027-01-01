package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"
)

// Builtin is the kind of the torrent downloader inside Video Plus.
const Builtin = "builtin"

// A torrent is shared until it has sent this much of itself back, or for this
// long, when its source asks for nothing else.
const (
	defaultRatio = 1.0
	defaultHours = 48
)

const peerPort = 42069

// Engine downloads torrents itself. It opens no connections until there is
// something to download.
type Engine struct {
	state  string // where the list of downloads is kept
	folder string // where downloads go unless a Config says otherwise
	log    *slog.Logger

	// configure lets tests keep the engine off the internet.
	configure func(*torrent.ClientConfig)

	mu     sync.Mutex
	opts   EngineOptions
	down   *rate.Limiter // for everything together
	up     *rate.Limiter
	client *torrent.Client
	done   storage.PieceCompletion
	items  map[string]*item // by info hash
	ctx    context.Context  // ends when client closes
	stop   context.CancelFunc
}

type saved struct {
	Name     string  `json:"name"`
	Folder   string  `json:"folder"`
	Magnet   string  `json:"magnet,omitempty"`
	Ratio    float64 `json:"ratio"`
	Hours    int     `json:"hours"`
	DoneAt   int64   `json:"doneAt"`
	Uploaded int64   `json:"uploaded"`
	SeedDone bool    `json:"seedDone"`
	AddedAt  int64   `json:"addedAt"`
	Place    int     `json:"place"` // in the queue
	Paused   bool    `json:"paused"`

	Down       int64       `json:"down"` // limits in bytes per second
	Up         int64       `json:"up"`
	Sequential bool        `json:"sequential"`
	Files      map[int]int `json:"files,omitempty"` // priorities by index
	Trackers   []string    `json:"trackers,omitempty"`
}

type item struct {
	saved
	t    *torrent.Torrent
	sent int64 // uploaded before this run

	// For the speed.
	read, wrote    int64
	at             time.Time
	fast, fastSent int64

	// What the torrent client was last told.
	conns        int
	held, shares bool
	waiting      bool // for its turn
	down, up     *rate.Limiter
}

// NewEngine keeps its list in state and saves downloads under folder.
func NewEngine(state, folder string, log *slog.Logger) *Engine {
	e := &Engine{state: state, folder: folder, log: log}
	e.loadOptions()
	return e
}

// Run takes up the downloads of last time, then watches seeding goals until ctx
// ends, and closes the engine.
func (e *Engine) Run(ctx context.Context) {
	if found, _ := filepath.Glob(filepath.Join(e.state, "*.json")); len(found) > 0 {
		e.mu.Lock()
		err := e.start()
		e.mu.Unlock()
		if err != nil {
			e.log.Error("could not start the downloader", "error", err)
		}
	}
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			e.Close()
			return
		case <-tick.C:
			e.mu.Lock()
			for hash, it := range e.items {
				e.update(hash, it)
			}
			e.arrange()
			e.mu.Unlock()
		}
	}
}

// Close stops all transfers. The next use starts them again.
func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.close()
}

// close is Close with e.mu held.
func (e *Engine) close() {
	if e.client == nil {
		return
	}
	for hash, it := range e.items {
		e.update(hash, it)
	}
	e.stop()
	e.client.Close()
	if err := e.done.Close(); err != nil {
		e.log.Warn("could not save download progress", "error", err)
	}
	e.client, e.items = nil, nil
}

// start opens the torrent client and adds what was saved. e.mu is held.
func (e *Engine) start() error {
	if e.client != nil {
		return nil
	}
	if err := os.MkdirAll(e.state, 0o755); err != nil {
		return err
	}
	done, err := storage.NewBoltPieceCompletion(e.state)
	if err != nil {
		return err
	}
	conf := func(port int) (*torrent.Client, error) {
		c := torrent.NewDefaultClientConfig()
		c.DataDir = e.folder
		c.DefaultStorage = storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: e.folder, PieceCompletion: done})
		c.Seed = true
		c.ListenPort = port
		c.Slogger = e.log
		e.config(c)
		if e.configure != nil {
			e.configure(c)
		}
		return torrent.NewClient(c)
	}
	client, err := conf(e.opts.Port)
	if err != nil {
		client, err = conf(0) // the usual port is taken
	}
	if err != nil {
		done.Close()
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	e.client, e.done, e.items, e.ctx, e.stop = client, done, map[string]*item{}, ctx, stop
	found, _ := filepath.Glob(filepath.Join(e.state, "*.json"))
	for _, path := range found {
		hash := strings.TrimSuffix(filepath.Base(path), ".json")
		var s saved
		raw, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(raw, &s)
		}
		if err == nil {
			err = e.add(hash, s, nil)
		}
		if err != nil {
			e.log.Warn("could not take up a download again", "name", s.Name, "error", err)
		}
	}
	e.arrange()
	return nil
}

// add puts a torrent in the client. data is the .torrent file, when there is
// one that has not been saved yet. e.mu is held.
func (e *Engine) add(hash string, s saved, data []byte) error {
	file := filepath.Join(e.state, hash+".torrent")
	keep := data != nil
	if data == nil {
		data, _ = os.ReadFile(file)
	}
	var spec *torrent.TorrentSpec
	var err error
	if len(data) > 0 {
		var mi *metainfo.MetaInfo
		if mi, err = metainfo.Load(bytes.NewReader(data)); err == nil {
			spec, err = torrent.TorrentSpecFromMetaInfoErr(mi)
		}
	} else {
		spec, err = torrent.TorrentSpecFromMagnetUri(s.Magnet)
	}
	if err != nil {
		return err
	}
	// Each torrent has its own folder, so two with one name don't mix. Files
	// keep their mode and are not memory mapped, because importing moves them.
	spec.Storage = storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: filepath.Join(s.Folder, hash), PieceCompletion: e.done, DisableMmap: true, KeepFileModes: true})
	t, _, err := e.client.AddTorrentSpec(spec)
	if err != nil {
		return err
	}
	it := &item{saved: s, t: t, sent: s.Uploaded, at: time.Now(), conns: -1, shares: true, down: limiter(), up: limiter()}
	t.SetRateLimiters(it.down, it.up)
	if len(s.Trackers) > 0 {
		t.AddTrackers(tiers(s.Trackers))
	}
	e.items[hash] = it
	if keep {
		if err := write(file, data); err != nil {
			t.Drop()
			delete(e.items, hash)
			return err
		}
	}
	// A torrent from a magnet link is saved once its details arrive.
	save := !keep && len(data) == 0
	ctx := e.ctx
	go func() {
		select {
		case <-t.GotInfo():
		case <-t.Closed():
			return
		case <-ctx.Done():
			return
		}
		if save {
			mi := t.Metainfo()
			var b bytes.Buffer
			err := mi.Write(&b)
			if err == nil {
				err = write(file, b.Bytes())
			}
			if err != nil {
				e.log.Warn("could not save a torrent", "name", s.Name, "error", err)
			}
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.items[hash] == it {
			e.choose(it)
			e.arrange()
		}
	}()
	return nil
}

// write replaces a file whole, so that a stop half way leaves the old one.
func write(path string, data []byte) error {
	if err := os.WriteFile(path+".new", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func (e *Engine) save(hash string, it *item) error {
	raw, err := json.Marshal(it.saved)
	if err != nil {
		return err
	}
	return write(filepath.Join(e.state, hash+".json"), raw)
}

// update notes when a torrent finished and stops sharing it when it has been
// shared enough. e.mu is held.
func (e *Engine) update(hash string, it *item) {
	if it.t.Info() == nil {
		return
	}
	size, left := it.wanted()
	if left > 0 || size == 0 {
		return
	}
	done, uploaded, shared := it.DoneAt, it.Uploaded, it.SeedDone
	if it.DoneAt == 0 {
		it.DoneAt = time.Now().Unix()
	}
	stats := it.t.Stats()
	it.Uploaded = it.sent + stats.BytesWrittenData.Int64()
	ratio, hours := it.Ratio, it.Hours
	if ratio == 0 && hours == 0 {
		ratio, hours = e.opts.Ratio, e.opts.Hours
	}
	if !it.SeedDone && (ratio > 0 && float64(it.Uploaded) >= ratio*float64(size) || hours > 0 && time.Now().Unix()-it.DoneAt >= int64(hours)*3600) {
		it.SeedDone = true
		e.hold(it, it.held)
	}
	if it.DoneAt != done || it.Uploaded != uploaded || it.SeedDone != shared {
		if err := e.save(hash, it); err != nil {
			e.log.Warn("could not save download progress", "name", it.Name, "error", err)
		}
	}
}

// Client returns the engine as a download program.
func (e *Engine) Client(c Config) Client { return builtin{e, c} }

type builtin struct {
	e *Engine
	c Config
}

func (b builtin) folder() string {
	if b.c.Folder != "" {
		return b.c.Folder
	}
	return b.e.folder
}

func (b builtin) Test(context.Context) (string, error) {
	if err := os.MkdirAll(b.folder(), 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(b.folder(), ".test-*")
	if err != nil {
		return "", errors.New("can't save files in " + b.folder())
	}
	f.Close()
	os.Remove(f.Name())
	b.e.mu.Lock()
	defer b.e.mu.Unlock()
	return "built in", b.e.start()
}

func (b builtin) Add(_ context.Context, a Add) (string, error) {
	hash := strings.ToLower(a.Hash)
	if hash == "" || !filepath.IsLocal(hash) || strings.ContainsAny(hash, `/\`) {
		return "", errAdd
	}
	b.e.mu.Lock()
	defer b.e.mu.Unlock()
	if err := b.e.start(); err != nil {
		return "", err
	}
	if _, ok := b.e.items[hash]; ok {
		return hash, nil
	}
	first, last := 1, 0
	for _, it := range b.e.items {
		first, last = min(first, it.Place), max(last, it.Place)
	}
	if err := os.MkdirAll(b.folder(), 0o755); err != nil {
		return "", err
	}
	s := saved{Name: a.Name, Folder: b.folder(), Magnet: a.File.Magnet, Ratio: a.SeedRatio, Hours: a.SeedHours, AddedAt: time.Now().UnixMilli(), Place: last + 1, Paused: a.Paused}
	if a.Top {
		s.Place = first - 1
	}
	data := a.File.Data
	if s.Magnet != "" {
		data = nil
	}
	if err := b.e.add(hash, s, data); err != nil {
		return "", err
	}
	b.e.arrange()
	return hash, b.e.save(hash, b.e.items[hash])
}

// unfinished reports a file that still has its temporary name. Every piece can
// be in before the last rename is done.
func unfinished(it *item) bool {
	for i, f := range it.t.Files() {
		if it.priority(i) == Skip {
			continue
		}
		p := filepath.Join(it.Folder, it.t.InfoHash().HexString(), f.Path())
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			if _, err := os.Stat(p + ".part"); err == nil {
				return true
			}
		}
	}
	return false
}

func (b builtin) List(context.Context) ([]Download, error) {
	b.e.mu.Lock()
	defer b.e.mu.Unlock()
	if err := b.e.start(); err != nil {
		return nil, err
	}
	out := []Download{}
	for i, hash := range b.e.ordered() {
		it := b.e.items[hash]
		b.e.update(hash, it)
		d := Download{ID: hash, Name: it.Name, State: Downloading, SeedDone: it.SeedDone, Place: i + 1, AddedAt: it.AddedAt}
		if it.t.Info() == nil {
			d.Message = "Fetching the list of files"
			if it.held {
				d.State, d.Message = held(it)
			}
			out = append(out, d)
			continue
		}
		stats := it.t.Stats()
		now, read, wrote := time.Now(), stats.BytesReadUsefulData.Int64(), stats.BytesWrittenData.Int64()
		if secs := now.Sub(it.at).Seconds(); secs > 0.5 {
			it.fast, it.fastSent = int64(float64(read-it.read)/secs), int64(float64(wrote-it.wrote)/secs)
			it.read, it.wrote, it.at = read, wrote, now
		}
		d.Speed, d.Up = it.fast, it.fastSent
		d.Seeds, d.Peers = stats.ConnectedSeeders, max(0, stats.ActivePeers-stats.ConnectedSeeders)
		d.Size, d.Left = it.wanted()
		d.Path = filepath.Join(it.Folder, hash, it.t.Info().BestName())
		if d.Size > 0 {
			d.Ratio = float64(it.Uploaded) / float64(d.Size)
		}
		switch {
		case d.Left == 0 && !unfinished(it):
			d.State = Completed
			if it.Paused && !it.SeedDone {
				d.Message = "Sharing is paused"
			}
		case it.held:
			d.State, d.Message = held(it)
		case stats.ActivePeers == 0:
			d.State, d.Message = Stalled, "No one is sharing it right now"
		case d.Speed > 0:
			d.ETA = d.Left / d.Speed
		}
		out = append(out, d)
	}
	return out, nil
}

// held says why a download does not run.
func held(it *item) (State, string) {
	if it.Paused {
		return Paused, ""
	}
	return Queued, "Waiting for its turn"
}

func (b builtin) Remove(_ context.Context, id string, files bool) error {
	b.e.mu.Lock()
	defer b.e.mu.Unlock()
	if err := b.e.start(); err != nil {
		return err
	}
	id = strings.ToLower(id)
	it, ok := b.e.items[id]
	if !ok {
		return nil
	}
	it.t.Drop()
	delete(b.e.items, id)
	b.e.arrange()
	for _, ext := range []string{".json", ".torrent"} {
		if err := os.Remove(filepath.Join(b.e.state, id+ext)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if files {
		return os.RemoveAll(filepath.Join(it.Folder, id))
	}
	return nil
}
