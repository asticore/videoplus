package music

import (
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/dhowden/tag"
	"github.com/dhowden/tag/mbz"

	"github.com/asticore/videoplus/internal/arr/release"
)

// tags is what a file says about itself.
type tags struct {
	Title, Album, Artist, AlbumArtist, Genre, Lyrics string
	Year, Track, Disc, Discs                         int
	Compilation                                      bool

	// MusicBrainz ids, which Picard and beets write.
	ArtistID, AlbumID, RecordingID string

	picture []byte
}

var uuid = regexp.MustCompile(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// readTags reads the tags of an audio file. Damaged tags are an error, never a
// crash.
func readTags(r io.ReadSeeker) (t tags, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("damaged tags: %v", p)
		}
	}()
	m, err := tag.ReadFrom(r)
	if err != nil {
		return t, err
	}
	tidy := func(s string) string { return strings.TrimSpace(strings.Trim(s, "\x00")) }
	t = tags{Title: tidy(m.Title()), Album: tidy(m.Album()), Artist: tidy(m.Artist()), AlbumArtist: tidy(m.AlbumArtist()), Genre: tidy(m.Genre()), Lyrics: tidy(m.Lyrics()), Year: m.Year()}
	t.Track, _ = m.Track()
	t.Disc, t.Discs = m.Disc()
	if p := m.Picture(); p != nil {
		t.picture = p.Data
	}
	for k, v := range m.Raw() {
		switch strings.ToLower(k) {
		case "compilation", "tcmp", "tcp", "cpil":
			s := tidy(fmt.Sprint(v))
			t.Compilation = s == "1" || s == "true"
		case "lyrics", "unsyncedlyrics":
			if s, ok := v.(string); ok && t.Lyrics == "" {
				t.Lyrics = tidy(s)
			}
		case "date", "originaldate":
			if s, ok := v.(string); ok && len(s) >= 4 && (t.Year == 0 || k == "originaldate") {
				if y, err := strconv.Atoi(s[:4]); err == nil {
					t.Year = y
				}
			}
		}
	}
	if t.Year < 1000 || t.Year > 2200 {
		t.Year = 0
	}
	ids := mbz.Extract(m)
	id := func(names ...string) string {
		for _, n := range names {
			if v := strings.ToLower(tidy(ids.Get(n))); uuid.MatchString(v) {
				return v
			}
		}
		return ""
	}
	t.ArtistID, t.AlbumID, t.RecordingID = id(mbz.AlbumArtist), id(mbz.ReleaseGroup), id(mbz.Recording, mbz.Track)
	return t, nil
}

var (
	discDir    = regexp.MustCompile(`(?i)^(?:cd|dis[ck]|vinyl)[ ._-]*(\d{1,2})(?:\D|$)`)
	numbered   = regexp.MustCompile(`^(?:(\d{1,2})[-.](\d{2})|(\d{1,3}))(?:[ ._-]+|$)(.*)$`)
	numberedIn = regexp.MustCompile(` - (?:(\d{1,2})[-.])?(\d{1,3})(?: - |[. ]+)(.+)$`)
	yearFirst  = regexp.MustCompile(`^[\[(]?((?:19|20)\d\d)[\])]?[ ._-]+(.+)$`)
	yearIn     = regexp.MustCompile(`[\[(]((?:19|20)\d\d)[^\])]*[\])]`)
	bracketed  = regexp.MustCompile(`\s*[\[({][^\[\](){}]*[\])}]`)
	aboutFile  = regexp.MustCompile(`(?i)flac|mp3|aac|alac|ogg|opus|vbr|kbps|lossless|\bv0\b|\b320\b|\b24[ -]?bit|khz|\bweb\b|\bcd\b|vinyl|^\s*[\[({](?:19|20)\d\d`)
)

// named is what a path says about a file.
type named struct {
	Artist, Album, Title string
	Year, Track, Disc    int
}

// albumFolder reads "1997 - OK Computer [FLAC]" or "Artist - Album (1997)".
func albumFolder(dir string) (album string, year int) {
	if m := yearFirst.FindStringSubmatch(dir); m != nil {
		year, _ = strconv.Atoi(m[1])
		dir = m[2]
	} else if m := yearIn.FindStringSubmatch(dir); m != nil {
		year, _ = strconv.Atoi(m[1])
	}
	plain := bracketed.ReplaceAllStringFunc(dir, func(s string) string {
		if aboutFile.MatchString(s) {
			return ""
		}
		return s
	})
	if plain = strings.TrimSpace(plain); plain != "" {
		dir = plain
	}
	return dir, year
}

// readPath understands Artist/Album/01 - Title, with folders per disc.
func readPath(rel string) named {
	var n named
	dirs := strings.Split(path.Dir(rel), "/")
	if dirs[0] == "." {
		dirs = nil
	}
	if len(dirs) > 1 {
		if m := discDir.FindStringSubmatch(dirs[len(dirs)-1]); m != nil {
			n.Disc, _ = strconv.Atoi(m[1])
			dirs = dirs[:len(dirs)-1]
		}
	}
	if len(dirs) > 0 {
		n.Album, n.Year = albumFolder(dirs[len(dirs)-1])
		if len(dirs) > 1 {
			n.Artist = dirs[len(dirs)-2]
		} else if a, b, ok := strings.Cut(n.Album, " - "); ok {
			n.Artist, n.Album = strings.TrimSpace(a), strings.TrimSpace(b)
			if m := yearFirst.FindStringSubmatch(n.Album); m != nil {
				n.Year, _ = strconv.Atoi(m[1])
				n.Album = m[2]
			}
		}
		// "Radiohead/Radiohead - OK Computer"
		if rest, ok := strings.CutPrefix(n.Album, n.Artist+" - "); ok && n.Artist != "" && rest != "" {
			n.Album = rest
		}
	}
	base := strings.TrimSpace(strings.ReplaceAll(release.Base(rel), "_", " "))
	n.Title = base
	if m := numbered.FindStringSubmatch(base); m != nil {
		if m[1] != "" {
			n.Disc, _ = strconv.Atoi(m[1])
			n.Track, _ = strconv.Atoi(m[2])
		} else {
			n.Track, _ = strconv.Atoi(m[3])
			if n.Track > 100 && n.Track%100 > 0 { // 203 is disc 2, track 3
				n.Disc, n.Track = n.Track/100, n.Track%100
			}
		}
		if m[4] != "" {
			n.Title = strings.TrimSpace(m[4])
		}
	} else if m := numberedIn.FindStringSubmatch(base); m != nil {
		n.Disc = max(n.Disc, atoi(m[1]))
		n.Track, n.Title = atoi(m[2]), strings.TrimSpace(m[3])
	}
	// "01 - Artist - Title"
	if rest, ok := strings.CutPrefix(n.Title, n.Artist+" - "); ok && n.Artist != "" && rest != "" {
		n.Title = rest
	} else if a, b, ok := strings.Cut(n.Title, " - "); ok && n.Artist == "" {
		n.Artist, n.Title = strings.TrimSpace(a), strings.TrimSpace(b)
	}
	return n
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// key makes names comparable. Names without letters, such as "÷", keep their
// own signs.
func key(s string) string {
	if k := release.Key(s); k != "" {
		return k
	}
	return strings.ToLower(strings.TrimSpace(s))
}
