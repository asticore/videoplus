package arr

import (
	"context"
	"slices"

	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
)

// Kind teaches the engine about one kind of library. Register it from the init
// function of the package that adds the media type. Everything else, from
// searching to renaming, is shared.
type Kind struct {
	ID   string // the library kind: movies, tv, music
	Name string // Movies
	One  string // movie: what one title is called
	Unit string // episode: what one unit is called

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

	// Adopt returns the unit that a library item stands for, or nil. season and
	// number come from the item, and type is movie, episode, track and so on.
	Adopt func(units []Unit, itemType string, season, number int) *Unit

	Naming Naming // the defaults
	// Tokens adds naming tokens. Names are in lower case, without spaces.
	Tokens func(t Title, units []Unit) map[string]any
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
	kinds = append(kinds, k)
}

func kindOf(id string) (Kind, bool) {
	i := slices.IndexFunc(kinds, func(k Kind) bool { return k.ID == id })
	if i < 0 {
		return Kind{}, false
	}
	return kinds[i], true
}

func (k Kind) video() bool {
	return len(k.Qualities) > 0 && k.Qualities[0].Name == release.Video[0].Name
}

// Info is what a metadata source says about a title.
type Info struct {
	Title    string            `json:"title"`
	Original string            `json:"original"`
	Year     int               `json:"year"`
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
	AddedAt   int64    `json:"addedAt"`

	Score   int      `json:"score"`   // worked out when read
	Formats []string `json:"formats"` // same
}
