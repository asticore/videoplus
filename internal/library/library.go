// Package library is the shared model of folders, items, files and progress.
// Modules add media types by registering a Kind.
package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"path"
	"strings"
	"sync"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

// Kind is a type of library, such as movies. The scanner walks the folders and
// asks the Kind what each file is.
type Kind struct {
	ID         string
	Name       string
	Extensions []string // lower case, with the dot
	Probe      bool     // read streams with ffprobe
	Identify   func(File) (Placement, bool)

	// Page is the web page for every library of this kind, such as "/photos". Its
	// items then stay out of Home's recently added and of browsing everything.
	// Leave it empty to use the normal poster page.
	Page string
	// PageName is the menu name for Page, when it is not the kind's own name.
	// Kinds that share a page need the same one.
	PageName string
	// NoSearch keeps the items out of the general search.
	NoSearch bool

	Module string // filled in by the server
}

// File is what the scanner knows when it asks a Kind to identify a file. The
// file may be on another computer, so read it and its neighbours only through
// Siblings and Read.
type File struct {
	nodes.Location
	Probe media.Probe

	// Siblings lists the names in a folder below the library folder. "" is the
	// library folder itself. The answer is cached for the length of the scan.
	Siblings func(dir string) []string
	// Read returns a small file such as an NFO, at most 1 MB.
	Read func(rel string) ([]byte, error)

	index func(dir string) map[string]string // lower case name to real name
}

// Find looks for a name in a folder below the library folder, ignoring case,
// and returns it as it is written there. Use it instead of looking through
// Siblings: a folder can hold 100,000 files, and every one of them asks.
func (f File) Find(dir, name string) (string, bool) {
	if f.index != nil {
		real, ok := f.index(dir)[strings.ToLower(name)]
		return real, ok
	}
	for _, s := range f.Siblings(dir) {
		if strings.EqualFold(s, name) {
			return s, true
		}
	}
	return "", false
}

// Placement says where a file belongs. Parents run from the top down, for
// example show then season. Items are what the file contains, usually one.
type Placement struct {
	Parents []Spec
	Items   []Spec
}

// Spec describes an item to create or update.
type Spec struct {
	Type     string // movie, show, season, episode, album, track, book, photo
	Key      string // identity below its parent; must not change between scans
	Title    string
	Year     int
	Season   *int
	Number   *int
	Released string // YYYY-MM-DD
	Overview string
	Rating   string
	External map[string]string // tmdb: 603
	Images   map[string]string // poster: path below the library folder
	Genres   []string
	Extra    json.RawMessage
}

// Library is a named set of folders of one kind.
type Library struct {
	ID            int64    `json:"id"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Folders       []Folder `json:"folders"` // empty unless you are an admin
	LastScannedAt *int64   `json:"lastScannedAt"`
	LastError     string   `json:"lastError"`
	Items         int      `json:"items"`
	Page          string   `json:"page"`     // see Kind.Page
	PageName      string   `json:"pageName"` // the menu name for a link to Page
	Private       bool     `json:"private"`  // only for its owner and who they share it with
}

// Folder is a library folder on one of the connected computers.
type Folder struct {
	NodeID int64  `json:"nodeId"` // 1 is the main server
	Path   string `json:"path"`
}

// Item is anything a person browses. See the items table for the meaning of
// each field.
type Item struct {
	ID          int64           `json:"id"`
	LibraryID   int64           `json:"libraryId"`
	ParentID    *int64          `json:"parentId"`
	Type        string          `json:"type"`
	Title       string          `json:"title"`
	Year        int             `json:"year"`
	Season      *int            `json:"season"`
	Number      *int            `json:"number"`
	Released    string          `json:"released"`
	Overview    string          `json:"overview"`
	Rating      string          `json:"rating"`
	DurationMs  int64           `json:"durationMs"`
	Playable    bool            `json:"playable"`
	Extra       json.RawMessage `json:"extra"`
	AddedAt     int64           `json:"addedAt"`
	ParentTitle string          `json:"parentTitle"` // the show, for an episode
	Position    int64           `json:"position"`
	Length      int64           `json:"length"`
	Completed   bool            `json:"completed"`
}

// ItemDetail adds what an item's own page needs.
type ItemDetail struct {
	Item
	Children    []Item      `json:"children"`
	Ancestors   []Item      `json:"ancestors"` // from the top down
	Files       []MediaFile `json:"files"`
	Genres      []string    `json:"genres"`
	Tags        []string    `json:"tags"`
	Collections []string    `json:"collections"`
	SortTitle   string      `json:"sortTitle"` // empty unless set by hand
	Studios     []string    `json:"studios"`
	People      []Person    `json:"people"`

	OriginalTitle string `json:"originalTitle"`
	Tagline       string `json:"tagline"`
}

// Person is someone who worked on a title.
type Person struct {
	Name      string `json:"name"`
	Role      string `json:"role"` // actor, director, writer, producer
	Character string `json:"character"`
}

// MediaFile is one version of an item.
type MediaFile struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Location is empty unless you are an admin.
	Location *nodes.Location `json:"location"`
	Size     int64           `json:"size"`
	Probe    media.Probe     `json:"probe"`
}

// Page is one page of a list.
type Page struct {
	Items []Item `json:"items"`
	Total int    `json:"total"`
}

// Service owns the library tables.
type Service struct {
	db    *sql.DB
	log   *slog.Logger
	hub   *events.Hub
	queue *jobs.Queue
	nodes *nodes.Registry
	kinds map[string]Kind
	// scanning is read-locked by scans; renaming takes it whole.
	scanning sync.RWMutex
	moved    []func(ctx context.Context, tx *sql.Tx, root, from, to string) error
	fields   []Field
	again    map[string]func(ctx context.Context, ids []int64, forget bool) error

	// Namer suggests names for files by the patterns in Settings. It is nil
	// without the module that has them.
	// Pattern returns the naming patterns set for a kind of library.
	Pattern func(ctx context.Context, kind string) (NamePattern, error)
	Namer   func(ctx context.Context, files []int64, p NamePattern) ([]RenameRow, error)

	// OnProgress runs after someone's place in a title is saved. It must not block.
	OnProgress func()

	// Pictures is the folder of pictures people chose, see item_pictures.
	Pictures string

	// Enabled reports whether a module is switched on.
	Enabled func(module string) bool
}

func New(conn *sql.DB, log *slog.Logger, hub *events.Hub, queue *jobs.Queue, reg *nodes.Registry) *Service {
	s := &Service{db: conn, log: log, hub: hub, queue: queue, nodes: reg, kinds: map[string]Kind{}, again: map[string]func(context.Context, []int64, bool) error{}, Enabled: func(string) bool { return true }}
	queue.Handle("library.scan", jobs.Handler{Run: s.runScan})
	return s
}

// Register adds a kind of library. Call it before the server starts.
func (s *Service) Register(k Kind) {
	if _, dup := s.kinds[k.ID]; dup {
		panic("library: duplicate kind " + k.ID)
	}
	s.kinds[k.ID] = k
}

// File finds a file the user may see. The computer it is on may be offline.
func (s *Service) File(ctx context.Context, u auth.User, fileID int64) (MediaFile, error) {
	filter, args := u.LibraryFilter("f.library_id")
	f := MediaFile{Location: &nodes.Location{}}
	var probe, kind string
	err := s.db.QueryRowContext(ctx, `SELECT f.id, f.node_id, f.root, f.rel, f.size, f.probe, l.kind FROM files f JOIN libraries l ON l.id = f.library_id
		WHERE f.id = ? AND f.missing_at IS NULL AND `+filter, append([]any{fileID}, args...)...).Scan(&f.ID, &f.Location.Node, &f.Location.Root, &f.Location.Rel, &f.Size, &probe, &kind)
	if err != nil {
		return f, err
	}
	if !s.kindEnabled(kind) || u.Blocked(s.kinds[kind].Module) {
		return f, sql.ErrNoRows
	}
	f.Name = path.Base(f.Location.Rel)
	err = json.Unmarshal([]byte(probe), &f.Probe)
	f.Probe.Fill()
	return f, err
}

func (s *Service) kindEnabled(id string) bool {
	k, ok := s.kinds[id]
	return ok && s.Enabled(k.Module)
}
