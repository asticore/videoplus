package music

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
)

var extensions = []string{".flac", ".mp3", ".m4a", ".ogg", ".oga", ".opus", ".wav", ".aac", ".wma", ".aif", ".aiff", ".ape", ".wv", ".dsf"}

const (
	unknownArtist = "Unknown artist"
	variousName   = "Various Artists"
	variousID     = "89ad4ac3-39f7-470e-963a-56509c546377" // on MusicBrainz
	looseAlbum    = "Other songs"
)

var featuring = regexp.MustCompile(`(?i)\s+[(\[]?(?:feat\.?|ft\.?|featuring)\s.*$`)

// trackExtra is what only music needs to know about a track.
type trackExtra struct {
	Artist string `json:"artist,omitempty"` // when it differs from the album's
}

func (s *service) tags(ctx context.Context, l nodes.Location) (tags, error) {
	f, _, err := s.nodes.Open(ctx, l)
	if err != nil {
		return tags{}, err
	}
	defer f.Close()
	return readTags(f)
}

func (s *service) identify(f library.File) (library.Placement, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	t, err := s.tags(ctx, f.Location)
	if err != nil { // many files have no tags, so the path has to do
		s.log.Debug("no tags", "file", f.Rel, "reason", err)
	}
	return place(f, t), true
}

// place decides where a track belongs. Tags are better than names, except for
// the artist of an album whose songs are by several people.
func place(f library.File, t tags) library.Placement {
	n := readPath(f.Rel)
	artist := t.AlbumArtist
	switch {
	case artist != "":
	case t.Compilation:
		artist = variousName
	case t.Artist != "" && key(t.Artist) == key(n.Artist): // the tags have the better spelling
		artist = t.Artist
	case n.Artist != "" && (t.Artist == "" || strings.HasPrefix(key(t.Artist), key(n.Artist))):
		artist = n.Artist
	case t.Artist != "":
		artist = strings.TrimSpace(featuring.ReplaceAllString(t.Artist, ""))
	}
	if artist == "" {
		artist = unknownArtist
	}
	if k := key(artist); k == "various" || k == "va" || k == "variousartists" {
		artist, t.ArtistID = variousName, ""
	}
	album := t.Album
	if album == "" {
		album = n.Album
		if album == "" || t.Title != "" && strings.Count(f.Rel, "/") < 2 && key(album) == key(artist) {
			album = looseAlbum
		}
	}
	title := t.Title
	if title == "" {
		title = n.Title
	}
	if t.Track == 0 {
		t.Track = n.Track
	}
	disc := max(1, t.Disc)
	if t.Disc == 0 && n.Disc > 0 {
		disc = n.Disc
	}
	year := t.Year
	if n.Year > 0 {
		year = n.Year
	}

	dir := path.Dir(f.Rel)
	if dir == "." {
		dir = ""
	}
	top := dir // the album's folder, when it has one per disc
	if discDir.MatchString(path.Base(dir)) {
		if top = path.Dir(dir); top == "." {
			top = ""
		}
	}
	as := library.Spec{Type: "artist", Key: key(artist), Title: artist, External: external(t.ArtistID)}
	if up := path.Dir(top); top != "" && up != "." && key(path.Base(up)) == key(artist) {
		as.Images = pictures(f, up, "artist", "poster", "folder")
	}
	al := library.Spec{Type: "album", Key: key(album), Title: album, Year: year, External: external(t.AlbumID)}
	if n.Year > 0 { // tells albums with the same name apart
		al.Key += fmt.Sprintf(" (%d)", n.Year)
	}
	if t.Genre != "" {
		al.Genres = genres(t.Genre)
	}
	if dir != "" && album != looseAlbum {
		if al.Images = pictures(f, top, "cover", "folder", "front", "album", "albumart"); al.Images == nil && dir != top {
			al.Images = pictures(f, dir, "cover", "folder", "front")
		}
	}
	tr := library.Spec{Type: "track", Key: fmt.Sprintf("%d-%d %s", disc, t.Track, key(title)), Title: title, Year: year, Season: &disc, External: external(t.RecordingID)}
	if t.Track > 0 {
		tr.Number = &t.Track
	}
	if t.Artist != "" && key(t.Artist) != key(artist) {
		tr.Extra, _ = json.Marshal(trackExtra{t.Artist}) // a struct of strings always works
	}
	return library.Placement{Parents: []library.Spec{as, al}, Items: []library.Spec{tr}}
}

func external(id string) map[string]string {
	if id == "" {
		return nil
	}
	return map[string]string{source: id}
}

func genres(s string) []string {
	var out []string
	for _, g := range strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == '/' || r == ',' || r == 0 }) {
		if g = strings.TrimSpace(g); g != "" && len(out) < 5 {
			out = append(out, g)
		}
	}
	return out
}

func pictures(f library.File, dir string, names ...string) map[string]string {
	have := map[string]string{}
	for _, s := range f.Siblings(dir) {
		have[strings.ToLower(s)] = s
	}
	for _, n := range names {
		for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp"} {
			if real, ok := have[n+ext]; ok {
				return map[string]string{"poster": path.Join(dir, real)}
			}
		}
	}
	return nil
}
