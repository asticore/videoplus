// Package download talks to torrent and Usenet programs.
package download

import (
	"context"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/arr/indexer"
)

// Config is one download program.
type Config struct {
	ID       int64            `json:"id"`
	Name     string           `json:"name"`
	Kind     string           `json:"kind"` // one of Kinds
	Protocol indexer.Protocol `json:"protocol"`
	URL      string           `json:"url"`
	Username string           `json:"username"`
	Password string           `json:"password" secret:"1"`
	APIKey   string           `json:"apiKey" secret:"1"`
	Category string           `json:"category"`
	Folder   string           `json:"folder"`   // where the built-in downloader saves
	Priority int              `json:"priority"` // 1 is tried first
	Enabled  bool             `json:"enabled"`
	// RemoveDone removes a download after it is imported. Torrents stay until
	// they have seeded enough.
	RemoveDone bool `json:"removeDone"`
	RemoveBad  bool `json:"removeBad"` // remove failed downloads
	// Paths translate the folders the program reports into the ones this
	// computer sees, for a program in a container or on another computer.
	Paths []PathMap `json:"paths"`
	Tags  []string  `json:"tags"`
}

// PathMap says that From on the download program is To here.
type PathMap struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// State is what a download is doing.
type State string

const (
	Queued      State = "queued"
	Paused      State = "paused"
	Downloading State = "downloading"
	Stalled     State = "stalled"
	Completed   State = "completed"
	Failed      State = "failed"
)

// Download is one download as the program sees it.
type Download struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Category string  `json:"category"`
	State    State   `json:"state"`
	Size     int64   `json:"size"`
	Left     int64   `json:"left"`
	Speed    int64   `json:"speed"` // bytes per second
	ETA      int64   `json:"eta"`   // seconds, or 0
	Path     string  `json:"path"`  // the file or folder, as the program sees it
	Message  string  `json:"message"`
	Ratio    float64 `json:"ratio"`
	// SeedDone means the program stopped seeding because its goal was reached.
	SeedDone bool `json:"seedDone"`
}

// Add is a new download.
type Add struct {
	Name      string
	File      indexer.File
	Hash      string // torrents only
	SeedRatio float64
	SeedHours int
	Top       bool // before everything else in the queue
}

// Client is a download program.
type Client interface {
	// Test signs in and returns the program's version.
	Test(ctx context.Context) (string, error)
	// Add returns the id the download has in List.
	Add(ctx context.Context, a Add) (string, error)
	// List returns the downloads in our category.
	List(ctx context.Context) ([]Download, error)
	Remove(ctx context.Context, id string, files bool) error
}

// Kind describes a supported program for the settings page.
type Kind struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Protocol indexer.Protocol `json:"protocol"`
	URL      string           `json:"url"`  // example
	Auth     string           `json:"auth"` // user, password, key or none

	open func(base) Client
}

// Kinds lists the supported programs.
var Kinds = []Kind{
	{Builtin, "Built into Video Plus", indexer.Torrent, "", "none", nil},
	{"qbittorrent", "qBittorrent", indexer.Torrent, "http://localhost:8080", "user", func(b base) Client { return &qbittorrent{base: b} }},
	{"transmission", "Transmission", indexer.Torrent, "http://localhost:9091", "user", func(b base) Client { return &transmission{base: b} }},
	{"deluge", "Deluge", indexer.Torrent, "http://localhost:8112", "password", func(b base) Client { return &deluge{base: b} }},
	{"rtorrent", "rTorrent", indexer.Torrent, "http://localhost:8000/RPC2", "user", func(b base) Client { return &rtorrent{base: b} }},
	{"downloadstation", "Synology Download Station", indexer.Torrent, "http://localhost:5000", "user", func(b base) Client { return &synology{base: b} }},
	{"downloadstation-usenet", "Synology Download Station (Usenet)", indexer.Usenet, "http://localhost:5000", "user", func(b base) Client { return &synology{base: b} }},
	{"sabnzbd", "SABnzbd", indexer.Usenet, "http://localhost:8080", "key", func(b base) Client { return &sabnzbd{base: b} }},
	{"nzbget", "NZBGet", indexer.Usenet, "http://localhost:6789", "user", func(b base) Client { return &nzbget{base: b} }},
}

type base struct {
	c    Config
	url  string
	http *http.Client
}

func (b base) category() string {
	if b.c.Category == "" {
		return "videoplus"
	}
	return b.c.Category
}

// Open returns the program behind a configuration without connecting to it.
func Open(c Config) (Client, error) {
	i := slices.IndexFunc(Kinds, func(k Kind) bool { return k.ID == c.Kind })
	if i < 0 || Kinds[i].open == nil {
		return nil, errors.New("choose which download program this is")
	}
	u, err := fetch.Base(c.URL)
	if err != nil {
		return nil, err
	}
	h, err := fetch.Client("", 30*time.Second)
	if err != nil {
		return nil, err
	}
	h.Jar, _ = cookiejar.New(nil)
	return Kinds[i].open(base{c: c, url: u, http: h}), nil
}

// Local translates a path the program reported into one on this computer.
func (c Config) Local(p string) string {
	best := PathMap{}
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, `\`, "/"), "/") }
	at := norm(p)
	for _, m := range c.Paths {
		from := norm(m.From)
		if from != "" && len(from) > len(norm(best.From)) && (at == from || strings.HasPrefix(at, from+"/")) {
			best = m
		}
	}
	if best.From == "" {
		return p
	}
	rest := at[len(norm(best.From)):]
	to := strings.TrimRight(best.To, `/\`)
	if strings.Contains(best.To, `\`) {
		rest = strings.ReplaceAll(rest, "/", `\`)
	}
	return to + rest
}

func left(size int64, done float64) int64 { return max(0, size-int64(float64(size)*done)) }
