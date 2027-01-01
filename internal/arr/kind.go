package arr

import (
	"context"
	"slices"

	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/media"
)

// Kind teaches the engine about one kind of library. Register it from the init
// function of the package that adds the media type. Everything else, from
// searching to renaming, is shared.
type Kind struct {
	ID   string // the library kind: movies, tv, music
	Name string // Movies
	One  string // movie: what one title is called
	Unit string // episode: what one unit is called

	// Private keeps the kind's titles out of notices and job progress, and hides
	// the kind from accounts that cannot see a library of it.
	Private bool

	// Single means a title is one unit, as a movie is.
	Single bool

	Categories []int             // Newznab categories to search
	Qualities  []release.Quality // worst first
	Extensions []string          // lower case, with the dot

	// Parse reads a release name, and ParseFile one file inside a release. Leave
	// them empty for video.
	Parse     func(name string) release.Release
	ParseFile func(name string) release.Release

	// Lookup finds titles to add. Fetch returns everything about one of them,
	// from the ids Lookup gave.
	Lookup func(ctx context.Context, s *Service, term string) ([]Info, error)
	Fetch  func(ctx context.Context, s *Service, ids map[string]string) (Info, []Unit, error)

	// Queries says what to ask an indexer to find these units.
	Queries func(t Title, units []Unit) []indexer.Query
	// Match returns the units a release holds, or a reason why it holds none.
	Match func(t Title, units []Unit, r release.Release) ([]Unit, string)

	// Read looks at a file before it is imported, in place of FFmpeg's check that
	// it is a playable video. An error means the file is damaged. Use NoProbe for
	// files that need no check.
	Read func(ctx context.Context, s *Service, full string) (Look, error)
	// Seen names the quality of a file that is already in the library, from its
	// path and what FFmpeg said about it. Without it, Read is asked.
	Seen func(rel string, p media.Probe) string

	// Many means a unit is a set of files, as an album is. The set is imported,
	// replaced and deleted as one. If a unit's Extra has "files", a download with
	// fewer than that many waits for a person.
	Many bool

	// Loose lets sorting move a single file of a kind with sets. It reads the
	// file's place for the title's name and for what Info.Extra has to agree
	// with, such as a console, or returns why the file can't be moved alone. The
	// file keeps its name.
	Loose func(full string) (name string, extra map[string]string, problem string)

	// Adopt returns the unit that a library item stands for, or nil.
	Adopt func(units []Unit, item Item) *Unit
	// ByName also gives a title the library items that share no id or folder
	// with it, but have its name, or for an author or artist the name of one of
	// its units. By then tells who made an item, to be sure. It may be nil.
	ByName bool
	By     By

	// Profiles are the quality profiles to start with. It may be nil.
	Profiles func() []Profile
	Verb     string // what to do with it: watch, play or read. watch if empty

	Naming Naming // the defaults
	// Tokens adds naming tokens. Names are in lower case, without spaces.
	Tokens func(t Title, units []Unit) map[string]any
	// FileTokens shows, for the naming preview, the tokens that Read returns.
	FileTokens map[string]any
	// NFO returns files to write next to the media, by path below the title's
	// folder. It may be nil.
	NFO func(t Title, units []Unit, file File) map[string][]byte
}

var kinds []Kind

// RegisterKind adds a kind. Call it from an init function.
func RegisterKind(k Kind) {
	if k.Parse == nil {
		k.Parse = release.Parse
	}
	if k.ParseFile == nil {
		k.ParseFile = release.ParseFile
	}
	if k.Verb == "" {
		k.Verb = "watch"
	}
	kinds = append(kinds, k)
}

func private(id string) bool {
	k, _ := kindOf(id)
	return k.Private
}

func kindOf(id string) (Kind, bool) {
	i := slices.IndexFunc(kinds, func(k Kind) bool { return k.ID == id })
	if i < 0 {
		return Kind{}, false
	}
	return kinds[i], true
}

func (k Kind) video() bool {
	n := len(release.Video) - 1
	return len(k.Qualities) > n && k.Qualities[n].Name == release.Video[n].Name
}

// Info is what a metadata source says about a title.
type Info struct {
	Title    string `json:"title"`
	Original string `json:"original"`
	Year     int    `json:"year"`
	// By is the author or artist, for kinds whose titles have one. Leave it empty
	// when the title itself is the author or artist.
	By       string            `json:"by"`
	IDs      map[string]string `json:"ids"`
	Aliases  []string          `json:"aliases"`
	Overview string            `json:"overview"`
	Status   string            `json:"status"` // announced, continuing, ended or released
	Poster   string            `json:"poster"` // web address
	Backdrop string            `json:"backdrop"`
	Genres   []string          `json:"genres"`
	Rating   string            `json:"rating"` // age rating
	Score    float64           `json:"score"`  // 0 to 10
	Language string            `json:"language"`
	Network  string            `json:"network"` // or studio
	Runtime  int               `json:"runtime"` // minutes
	Released string            `json:"released"`
	Series   string            `json:"series"`  // standard, daily or anime
	Cinema   string            `json:"cinema"`  // YYYY-MM-DD
	Digital  string            `json:"digital"` // YYYY-MM-DD
	Physical string            `json:"physical"`
	Set      string            `json:"set"` // movie collection
	SetID    string            `json:"setId"`
	Extra    map[string]string `json:"extra"` // for a kind's own use
}

// Title is something that is followed.
type Title struct {
	Info
	ID          int64    `json:"id"`
	Kind        string   `json:"kind"`
	LibraryID   int64    `json:"libraryId"`
	Root        string   `json:"root"`
	Path        string   `json:"path"`
	Monitored   bool     `json:"monitored"`
	MonitorNew  bool     `json:"monitorNew"`
	ProfileID   int64    `json:"profileId"`
	Tags        []string `json:"tags"`
	AddedAt     int64    `json:"addedAt"`
	RefreshedAt int64    `json:"refreshedAt"`
	Flat        bool     `json:"flat"`      // no folder per season
	Available   string   `json:"available"` // when a movie may be looked for: "" (out at home), cinema or announced

	Units  int   `json:"units"`  // released and monitored, or with a file
	Have   int   `json:"have"`   // of those, how many have a file
	Total  int   `json:"total"`  // all units
	Size   int64 `json:"size"`   // bytes on disk
	ItemID int64 `json:"itemId"` // the same title in the library, or 0
}

// Unit is one part of a title: the movie, an episode, an album.
type Unit struct {
	ID        int64             `json:"id"`
	TitleID   int64             `json:"titleId"`
	Season    int               `json:"season"`
	Number    int               `json:"number"`
	Absolute  int               `json:"absolute"`
	Title     string            `json:"title"`
	Released  string            `json:"released"`
	Runtime   int               `json:"runtime"`
	Overview  string            `json:"overview"`
	Extra     map[string]string `json:"extra"`
	Monitored bool              `json:"monitored"`
	FileID    *int64            `json:"fileId"`
	File      *File             `json:"file"`

	searchedAt int64
}

// Media is what the streams of a file show.
type Media struct {
	Resolution int      `json:"resolution"`
	Video      string   `json:"video"`
	Bits       int      `json:"bits"`
	HDR        []string `json:"hdr"`
	Audio      string   `json:"audio"`
	Channels   string   `json:"channels"`
	Languages  []string `json:"languages"`
	Subtitles  []string `json:"subtitles"`
	Duration   int64    `json:"duration"` // milliseconds
}

// File is one file of a title.
type File struct {
	ID        int64    `json:"id"`
	TitleID   int64    `json:"titleId"`
	Node      int64    `json:"node"`
	Root      string   `json:"root"`
	Rel       string   `json:"rel"`
	Size      int64    `json:"size"`
	Quality   string   `json:"quality"`
	Revision  int      `json:"revision"`
	Languages []string `json:"languages"`
	Group     string   `json:"group"`
	Edition   string   `json:"edition"`
	Scene     string   `json:"scene"`
	Hash      string   `json:"hash"`
	Media     Media    `json:"media"`
	Parts     []Part   `json:"parts"` // all files, when it is a set
	AddedAt   int64    `json:"addedAt"`

	Score   int      `json:"score"`   // worked out when read
	Formats []string `json:"formats"` // same

	tokens map[string]any // see Look
}
