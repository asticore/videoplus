package adult

import (
	"encoding/json"
	"encoding/xml"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/library"
)

var extensions = []string{".mkv", ".mp4", ".m4v", ".avi", ".mov", ".webm", ".ts", ".m2ts", ".mpg", ".mpeg", ".wmv", ".flv", ".ogv", ".3gp"}

var (
	// "Studio.24.03.15.Names.And.Title" or "Studio - 2024-03-15 - Title"
	dated   = regexp.MustCompile(`^(.*?)[ ._-]+((?:19|20)\d\d|\d\d)[ ._-](0[1-9]|1[0-2])[ ._-](0[1-9]|[12]\d|3[01])(?:[ ._-]+(.*))?$`)
	tail    = regexp.MustCompile(`(?i)[ ._-]+(?:xxx|\d{3,4}p|web-?dl|webrip|h\.?26[45]|x26[45]|hevc|mp4).*$`)
	quality = regexp.MustCompile(`\s*\[[^\]]*\](?:-\w+)?$`)
)

// parsed is what a file or release name says.
type parsed struct{ studio, date, title string }

func spaced(s string) string {
	return strings.Trim(strings.Join(strings.Fields(strings.NewReplacer(".", " ", "_", " ").Replace(s)), " "), " -")
}

func parseName(stem string) (parsed, bool) {
	m := dated.FindStringSubmatch(stem)
	if m == nil {
		return parsed{}, false
	}
	year := m[2]
	if len(year) == 2 {
		year = "20" + year
	}
	date := year + "-" + m[3] + "-" + m[4]
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return parsed{}, false
	}
	title := tail.ReplaceAllString(quality.ReplaceAllString(m[5], ""), "")
	return parsed{spaced(m[1]), date, spaced(title)}, true
}

// Extra is what a scene item holds beside the usual fields.
type Extra struct {
	Studio     string   `json:"studio,omitempty"`
	Performers []string `json:"performers,omitempty"`
	Stash      string   `json:"stash,omitempty"` // the scene's id at the details service
}

// identify places a scene below its studio: the top folder, or else what the
// file name starts with.
func identify(f library.File) (library.Placement, bool) {
	stem := strings.TrimSuffix(path.Base(f.Rel), path.Ext(f.Rel))
	p, ok := parseName(stem)
	if !ok {
		p = parsed{title: spaced(stem)}
	}
	if top, _, found := strings.Cut(f.Rel, "/"); found {
		p.studio = top
	}
	if p.studio == "" {
		p.studio = "Unsorted"
	}
	if p.title == "" {
		p.title = p.studio + " " + p.date
	}
	extra := Extra{Studio: p.studio}
	sp := library.Spec{Type: "scene", Key: f.Rel, Title: p.title, Released: p.date}
	if len(p.date) == 10 {
		sp.Year, _ = strconv.Atoi(p.date[:4])
	}
	readNFO(f, &sp, &extra, strings.TrimSuffix(f.Rel, path.Ext(f.Rel))+".nfo")
	sp.Extra, _ = json.Marshal(extra) // only strings
	return library.Placement{
		Parents: []library.Spec{{Type: "studio", Key: strings.ToLower(p.studio), Title: p.studio}},
		Items:   []library.Spec{sp},
	}, true
}

// readNFO takes what a sidecar file says over what the name says.
func readNFO(f library.File, sp *library.Spec, extra *Extra, rel string) {
	if real, ok := f.Find(strings.TrimSuffix(path.Dir(rel), "."), path.Base(rel)); !ok || real != path.Base(rel) {
		return
	}
	raw, err := f.Read(rel)
	if err != nil {
		return
	}
	var n struct {
		Title     string   `xml:"title"`
		Plot      string   `xml:"plot"`
		Premiered string   `xml:"premiered"`
		Aired     string   `xml:"aired"`
		Actors    []string `xml:"actor>name"`
	}
	if xml.Unmarshal(raw, &n) != nil {
		return
	}
	if n.Title != "" {
		sp.Title = n.Title
	}
	sp.Overview = n.Plot
	if d := max(n.Premiered, n.Aired); len(d) == 10 {
		sp.Released = d
		sp.Year, _ = strconv.Atoi(d[:4])
	}
	extra.Performers = n.Actors
}
