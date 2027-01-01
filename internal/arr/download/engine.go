package download

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/types"
	"golang.org/x/time/rate"

	"github.com/asticore/videoplus/internal/disk"
)

// EngineOptions are the choices for the built-in downloader.
type EngineOptions struct {
	Limit Speed `json:"limit"`
	// Other is the limit that holds from From to To on Days.
	Scheduled bool  `json:"scheduled"`
	Other     Speed `json:"other"`
	From      int   `json:"from"` // minutes after midnight
	To        int   `json:"to"`
	Days      []int `json:"days"` // 0 is Sunday. None is every day

	Active      int     `json:"active"`      // downloads at the same time, 0 is any number
	Ratio       float64 `json:"ratio"`       // when a download asks for nothing else
	Hours       int     `json:"hours"`       // the same
	Connections int     `json:"connections"` // for one download
	EndsFirst   bool    `json:"endsFirst"`   // the first and last part of a file, which a preview needs

	// A change of these starts all connections again.
	Port       int    `json:"port"`
	DHT        bool   `json:"dht"`
	PEX        bool   `json:"pex"`
	Forward    bool   `json:"forward"`    // ask the router to open the port
	Encryption string `json:"encryption"` // allow, prefer or require
}

// EngineDefaults is what the built-in downloader does when nobody chose.
func EngineDefaults() EngineOptions {
	return EngineOptions{Ratio: defaultRatio, Hours: defaultHours, Connections: 50, Port: peerPort, DHT: true, PEX: true, Forward: true, Encryption: "allow", From: 8 * 60, To: 23 * 60, Days: []int{}}
}

// Check explains what is wrong with the options.
func (o EngineOptions) Check() error {
	switch {
	case o.Limit.Down < 0 || o.Limit.Up < 0 || o.Other.Down < 0 || o.Other.Up < 0:
		return errors.New("a speed limit can't be below 0. Use 0 for no limit")
	case o.From < 0 || o.From >= 24*60 || o.To < 0 || o.To >= 24*60:
		return errors.New("choose times between 0:00 and 23:59")
	case o.Active < 0 || o.Ratio < 0 || o.Hours < 0:
		return errors.New("the number of downloads, the ratio and the hours can't be below 0")
	case o.Connections < 1 || o.Connections > 1000:
		return errors.New("choose between 1 and 1000 connections for a download")
	case o.Port < 1024 || o.Port > 65535:
		return errors.New("choose a port between 1024 and 65535")
	case !slices.Contains([]string{"allow", "prefer", "require"}, o.Encryption):
		return errors.New("encryption is allow, prefer or require")
	}
	for _, d := range o.Days {
		if d < 0 || d > 6 {
			return errors.New("a day is a number from 0, Sunday, to 6, Saturday")
		}
	}
	return nil
}

// speed is the limit that holds at a time. Hours past midnight belong to the
// day they started on.
func (o EngineOptions) speed(now time.Time) Speed {
	if !o.Scheduled {
		return o.Limit
	}
	at, day := now.Hour()*60+now.Minute(), int(now.Weekday())
	on := func(d int) bool { return len(o.Days) == 0 || slices.Contains(o.Days, d) }
	switch {
	case o.From < o.To && at >= o.From && at < o.To && on(day),
		o.From >= o.To && at >= o.From && on(day),
		o.From >= o.To && at < o.To && on((day+6)%7):
		return o.Other
	}
	return o.Limit
}

// Options returns the choices in use.
func (e *Engine) Options() EngineOptions {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.opts
}

// SetOptions saves the choices and follows them at once.
func (e *Engine) SetOptions(o EngineOptions) error {
	if err := o.Check(); err != nil {
		return err
	}
	if o.Days == nil {
		o.Days = []int{}
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := os.MkdirAll(e.state, 0o755); err != nil {
		return err
	}
	if err := write(filepath.Join(e.state, "options"), raw); err != nil {
		return err
	}
	was := e.opts
	e.opts = o
	if e.client == nil {
		return nil
	}
	if was.Port != o.Port || was.DHT != o.DHT || was.PEX != o.PEX || was.Forward != o.Forward || was.Encryption != o.Encryption {
		e.close()
		return e.start()
	}
	e.arrange()
	return nil
}

// loadOptions reads what SetOptions saved.
func (e *Engine) loadOptions() {
	e.opts = EngineDefaults()
	raw, err := os.ReadFile(filepath.Join(e.state, "options"))
	if err != nil {
		return
	}
	o := e.opts
	if err := json.Unmarshal(raw, &o); err == nil && o.Check() == nil {
		e.opts = o
	} else {
		e.log.Warn("the settings of the downloader could not be read, so it uses the usual ones")
	}
}

// config puts the options in the settings of the torrent client.
func (e *Engine) config(c *torrent.ClientConfig) {
	c.NoDHT, c.DisablePEX, c.NoDefaultPortForwarding = !e.opts.DHT, !e.opts.PEX, !e.opts.Forward
	c.HeaderObfuscationPolicy = torrent.HeaderObfuscationPolicy{Preferred: e.opts.Encryption != "allow", RequirePreferred: e.opts.Encryption == "require"}
	e.down, e.up = limiter(), limiter()
	c.DownloadRateLimiter, c.UploadRateLimiter = e.down, e.up
}

// No read or sent block may be larger than the burst.
const minBurst = 256 << 10

func limiter() *rate.Limiter { return rate.NewLimiter(rate.Inf, minBurst) }

func setLimit(l *rate.Limiter, n int64) {
	limit, burst := rate.Inf, minBurst
	if n > 0 {
		limit, burst = rate.Limit(n), int(min(max(n, minBurst), math.MaxInt32))
	}
	if l.Limit() != limit {
		l.SetBurst(burst)
		l.SetLimit(limit)
	}
}

// wanted is how much of a download was chosen, and how much of that is
// missing. Its list of files must be known.
func (it *item) wanted() (size, left int64) {
	if !it.skips() {
		return it.t.Length(), it.t.BytesMissing()
	}
	for i, f := range it.t.Files() {
		if it.priority(i) != Skip {
			size += f.Length()
			left += f.Length() - f.BytesCompleted()
		}
	}
	return size, left
}

func (it *item) skips() bool {
	for _, p := range it.Files {
		if p == Skip {
			return true
		}
	}
	return false
}

func (it *item) wantsAny() bool {
	for i := range it.t.Files() {
		if it.priority(i) != Skip {
			return true
		}
	}
	return false
}

func (it *item) priority(file int) int {
	if p, ok := it.Files[file]; ok {
		return p
	}
	return Normal
}

// ordered lists the downloads by their place in the queue. e.mu is held.
func (e *Engine) ordered() []string {
	l := make([]string, 0, len(e.items))
	for hash := range e.items {
		l = append(l, hash)
	}
	slices.SortFunc(l, func(a, b string) int {
		return cmp.Or(cmp.Compare(e.items[a].Place, e.items[b].Place), cmp.Compare(a, b))
	})
	return l
}

// arrange decides which downloads may run, and sets limits and priorities. It
// runs after each change and now and then. e.mu is held.
func (e *Engine) arrange() {
	if e.client == nil {
		return
	}
	now := e.opts.speed(time.Now())
	setLimit(e.down, now.Down)
	setLimit(e.up, now.Up)
	running := 0
	for _, hash := range e.ordered() {
		it := e.items[hash]
		finished := it.DoneAt > 0
		if it.t.Info() != nil && !finished {
			_, left := it.wanted()
			finished = left == 0
		}
		it.waiting = false
		if !finished && !it.Paused {
			if it.waiting = e.opts.Active > 0 && running >= e.opts.Active; !it.waiting {
				running++
			}
		}
		e.hold(it, it.Paused || it.waiting)
		setLimit(it.down, it.Down)
		setLimit(it.up, it.Up)
		if !it.held && !finished && it.t.Info() != nil && it.Sequential {
			it.inOrder()
		}
	}
}

// hold stops or starts the transfers of a download.
func (e *Engine) hold(it *item, held bool) {
	conns := e.opts.Connections
	if held {
		conns = 0
	}
	if it.conns != conns {
		it.conns = conns
		it.t.SetMaxEstablishedConns(conns)
	}
	if it.held != held {
		it.held = held
		if held {
			it.t.DisallowDataDownload()
		} else {
			it.t.AllowDataDownload()
		}
	}
	if share := !held && !it.SeedDone; it.shares != share {
		it.shares = share
		if share {
			it.t.AllowDataUpload()
		} else {
			it.t.DisallowDataUpload()
		}
	}
}

// choose asks for the files that are wanted, once the list of files is known.
func (e *Engine) choose(it *item) {
	if it.t.Info() == nil {
		return
	}
	it.t.CancelPieces(0, it.t.NumPieces())
	for i, f := range it.t.Files() {
		p := it.priority(i)
		f.SetPriority([]types.PiecePriority{torrent.PiecePriorityNone, torrent.PiecePriorityNormal, torrent.PiecePriorityHigh}[p])
		if p != Skip && e.opts.EndsFirst && f.Length() > 0 {
			it.t.Piece(f.BeginPieceIndex()).SetPriority(torrent.PiecePriorityHigh)
			it.t.Piece(f.EndPieceIndex() - 1).SetPriority(torrent.PiecePriorityHigh)
		}
	}
}

// ahead is how much is fetched before the rest when a download goes in order.
const ahead = 64 << 20

// inOrder puts the first missing parts before the others.
func (it *item) inOrder() {
	size := it.t.Info().PieceLength
	n := int(max(8, ahead/max(1, size)))
	for i, f := range it.t.Files() {
		if it.priority(i) == Skip {
			continue
		}
		for p := f.BeginPieceIndex(); p < f.EndPieceIndex(); p++ {
			if it.t.PieceState(p).Complete {
				continue
			}
			it.t.Piece(p).SetPriority(torrent.PiecePriorityHigh)
			if n--; n == 0 {
				return
			}
		}
	}
}

// with runs f on a download, then saves it and arranges all of them again.
func (b builtin) with(id string, f func(it *item) error) error {
	e := b.e
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.start(); err != nil {
		return err
	}
	it, ok := e.items[id]
	if !ok {
		return errGone
	}
	if err := f(it); err != nil {
		return err
	}
	e.arrange()
	return e.save(id, it)
}

func (b builtin) Can() []string {
	return []string{CanPause, CanOrder, CanCheck, CanAnnounce, CanFiles, CanPeers, CanTrackers, CanLimit, CanSeed, CanInOrder, CanSpeed}
}

func (b builtin) Pause(_ context.Context, id string, hold bool) error {
	return b.with(id, func(it *item) error {
		it.Paused = hold
		return nil
	})
}

func (b builtin) Order(_ context.Context, id, where string) error {
	return b.with(id, func(*item) error {
		l := b.e.ordered()
		at := slices.Index(l, id)
		to, err := place(at, len(l), where)
		if err != nil {
			return err
		}
		l = slices.Insert(slices.Delete(l, at, at+1), to, id)
		for i, hash := range l {
			if it := b.e.items[hash]; it.Place != i+1 {
				it.Place = i + 1
				if err := b.e.save(hash, it); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (b builtin) Check(_ context.Context, id string) error {
	return b.with(id, func(it *item) error {
		if it.t.Info() == nil {
			return errors.New("there is nothing to check yet, because the list of files has not arrived")
		}
		ctx, name := b.e.ctx, it.Name
		go func() {
			if err := it.t.VerifyDataContext(ctx); err != nil && ctx.Err() == nil {
				b.e.log.Warn("could not check a download", "name", name, "error", err)
			}
		}()
		return nil
	})
}

func (b builtin) Announce(_ context.Context, id string) error {
	return b.with(id, func(it *item) error {
		it.t.Reannounce()
		return nil
	})
}

func (b builtin) Detail(_ context.Context, id string) (Detail, error) {
	d := detail()
	b.e.mu.Lock()
	defer b.e.mu.Unlock()
	if err := b.e.start(); err != nil {
		return d, err
	}
	it, ok := b.e.items[id]
	if !ok {
		return d, errGone
	}
	d.Options = Options{Speed: Speed{it.Down, it.Up}, Ratio: it.Ratio, Hours: it.Hours, Sequential: it.Sequential}
	pieces := 0
	if it.t.Info() != nil {
		pieces = it.t.NumPieces()
		for i, f := range it.t.Files() {
			d.Files = append(d.Files, Item{i, f.DisplayPath(), f.Length(), part(f.BytesCompleted(), f.Length()), it.priority(i)})
		}
	}
	for _, c := range it.t.PeerConns() {
		p := Peer{Address: c.RemoteAddr.String(), Down: int64(c.DownloadRate())}
		if name, ok := c.PeerClientName.Load().(string); ok {
			p.Client = name
		}
		if pieces > 0 {
			p.Done = part(int64(c.PeerPieces().GetCardinality()), int64(pieces))
		}
		d.Peers = append(d.Peers, p)
	}
	sortPeers(d.Peers)
	mi := it.t.Metainfo()
	for _, tier := range mi.UpvertedAnnounceList() {
		for _, u := range tier {
			if h := host(u); h != "" {
				d.Trackers = append(d.Trackers, Tracker{Host: h})
			}
		}
	}
	return d, nil
}

func (b builtin) Change(_ context.Context, id string, c Change) error {
	return b.with(id, func(it *item) error {
		if len(c.Files) > 0 {
			if it.t.Info() == nil {
				return errors.New("the list of files has not arrived yet")
			}
			files := map[int]int{}
			for i, p := range it.Files {
				files[i] = p
			}
			for i, p := range c.Files {
				if i < 0 || i >= len(it.t.Files()) || p < Skip || p > High {
					return errors.New("that file is not in this download")
				}
				files[i] = p
			}
			was := it.Files
			if it.Files = files; !it.wantsAny() {
				it.Files = was
				return errors.New("choose at least one file, or remove the download")
			}
			if _, left := it.wanted(); left > 0 {
				it.DoneAt, it.SeedDone = 0, false
			}
		}
		if len(c.Trackers) > 0 {
			it.Trackers = append(it.Trackers, c.Trackers...)
			it.t.AddTrackers(tiers(c.Trackers))
		}
		if o := c.Options; o != nil {
			it.Down, it.Up, it.Ratio, it.Hours, it.Sequential = o.Down, o.Up, o.Ratio, o.Hours, o.Sequential
			it.SeedDone = false // the new goal may be further away
		}
		b.e.choose(it)
		return nil
	})
}

func tiers(l []string) [][]string {
	out := make([][]string, len(l))
	for i, t := range l {
		out[i] = []string{t}
	}
	return out
}

func (b builtin) Status(ctx context.Context) (Status, error) {
	l, err := b.List(ctx)
	if err != nil {
		return Status{}, err
	}
	s := Status{Limit: b.e.Options().speed(time.Now())}
	for _, d := range l {
		s.Down += d.Speed
		s.Up += d.Up
	}
	s.Free, _ = disk.Free(b.folder())
	return s, nil
}

func (b builtin) SetSpeed(_ context.Context, s Speed) error {
	o := b.e.Options()
	o.Limit = s
	return b.e.SetOptions(o)
}
