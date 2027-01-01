package download

import (
	"context"
	"errors"
	"net/url"
)

// Things a program may be able to do with a download, so that the web app only
// offers what works.
const (
	CanPause    = "pause"
	CanOrder    = "order"    // change the place in the queue
	CanCheck    = "check"    // check the data on disk again
	CanAnnounce = "announce" // ask the trackers for peers now
	CanFiles    = "files"    // choose files
	CanPeers    = "peers"
	CanTrackers = "trackers"
	CanLimit    = "limit" // a speed limit for one download
	CanSeed     = "seed"  // a sharing goal for one download
	CanInOrder  = "sequential"
	CanSpeed    = "speed" // a limit for the whole program
)

// ErrCannot means the program has no such function.
var ErrCannot = errors.New("this download program can't do that")

// ErrFilesStay means the download was removed, but the program can't delete
// its files.
var ErrFilesStay = errors.New("the program can't delete files, so they stay")

// Controller does more than adding and removing. Every Client is one, and
// answers ErrCannot to what its program can't do.
type Controller interface {
	Can() []string
	// Pause holds a download, or lets it go on.
	Pause(ctx context.Context, id string, hold bool) error
	// Order moves a download to the top, up, down or to the bottom.
	Order(ctx context.Context, id, where string) error
	Check(ctx context.Context, id string) error
	Announce(ctx context.Context, id string) error
	Detail(ctx context.Context, id string) (Detail, error)
	Change(ctx context.Context, id string, c Change) error
	Status(ctx context.Context) (Status, error)
	SetSpeed(ctx context.Context, s Speed) error
}

// Speed is a pair of limits in bytes per second. 0 means no limit.
type Speed struct {
	Down int64 `json:"down"`
	Up   int64 `json:"up"`
}

// Status is how a whole program is doing.
type Status struct {
	Down  int64 `json:"down"` // bytes per second
	Up    int64 `json:"up"`
	Limit Speed `json:"limit"`
	Free  int64 `json:"free"` // on the disk it saves to, or 0 when it does not say
}

// Detail is everything about one download.
type Detail struct {
	Files    []Item    `json:"files"`
	Peers    []Peer    `json:"peers"`
	Trackers []Tracker `json:"trackers"`
	Options  Options   `json:"options"`
}

// Priorities of a file.
const (
	Skip = iota
	Normal
	High
)

// Item is a file in a download.
type Item struct {
	Index    int     `json:"index"`
	Name     string  `json:"name"` // with its folder
	Size     int64   `json:"size"`
	Done     float64 `json:"done"`     // 0 to 1
	Priority int     `json:"priority"` // 0 is not downloaded, 1 normal, 2 first
}

// Peer is someone else who shares a download.
type Peer struct {
	Address string  `json:"address"`
	Client  string  `json:"client"`
	Done    float64 `json:"done"` // 0 to 1
	Down    int64   `json:"down"`
	Up      int64   `json:"up"`
}

// Tracker is named by its host only, because addresses often hold a pass key.
type Tracker struct {
	Host    string `json:"host"`
	Message string `json:"message"`
}

// Options are the choices for one download. 0 leaves a choice to the program.
type Options struct {
	Speed
	Ratio      float64 `json:"ratio"`
	Hours      int     `json:"hours"`
	Sequential bool    `json:"sequential"` // in order, to watch while it downloads
}

// Change alters a download. What is left out stays as it is.
type Change struct {
	Files    map[int]int `json:"files"` // priority by index
	Trackers []string    `json:"trackers"`
	Options  *Options    `json:"options"`
}

// limited is the answer of programs that can do none of it. Every program
// starts from it.
type limited struct{}

func (limited) Can() []string                                { return []string{} }
func (limited) Pause(context.Context, string, bool) error    { return ErrCannot }
func (limited) Order(context.Context, string, string) error  { return ErrCannot }
func (limited) Check(context.Context, string) error          { return ErrCannot }
func (limited) Announce(context.Context, string) error       { return ErrCannot }
func (limited) Change(context.Context, string, Change) error { return ErrCannot }
func (limited) SetSpeed(context.Context, Speed) error        { return ErrCannot }
func (limited) Status(context.Context) (Status, error)       { return Status{}, nil }
func (limited) Detail(context.Context, string) (Detail, error) {
	return Detail{Files: []Item{}, Peers: []Peer{}, Trackers: []Tracker{}}, nil
}

func detail() Detail { return Detail{Files: []Item{}, Peers: []Peer{}, Trackers: []Tracker{}} }

func host(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Hostname()
	}
	return ""
}

func part(done, all int64) float64 {
	if all <= 0 {
		return 0
	}
	return min(1, float64(done)/float64(all))
}
