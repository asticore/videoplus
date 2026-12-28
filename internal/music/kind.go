package music

import (
	"cmp"
	"context"
	"errors"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
)

// The download engine in internal/arr searches, downloads and imports. This
// teaches it about music: a title is an artist, and a unit is an album.
func init() {
	arr.RegisterKind(arr.Kind{
		ID: "music", Name: "Music", One: "artist", Unit: "album", Verb: "play", Many: true, ByName: true,
		Categories: []int{3000}, Qualities: qualities, Extensions: extensions, Profiles: starters,
		Parse: parse, ParseFile: parse, Lookup: lookupArtists, Fetch: fetchArtist, Queries: queries, Match: match,
		Read: look, Adopt: adopt,
		Seen: func(rel string, p media.Probe) string {
			bits := 0
			if deep.MatchString(rel) {
				bits = 24
			}
			return heard(p, bits)
		},
		Naming:     arr.Naming{Folder: "{Artist Name}", Season: "{Album Title} ({Album Year})", File: "{Medium-}{track:00} - {Track Title}"},
		Tokens:     tokens,
		FileTokens: map[string]any{"medium": 1, "track": 2, "tracktitle": "The Second One", "trackartist": "Alex Example"},
	})
}

func tokens(t arr.Title, units []arr.Unit) map[string]any {
	out := map[string]any{"artistname": t.Title, "albumtitle": "", "albumtype": "", "albumyear": 0}
	if len(units) > 0 {
		u := units[0]
		out["albumtitle"], out["albumtype"], out["albumyear"], out["releaseyear"] = u.Title, u.Extra["kind"], releasedIn(u), releasedIn(u)
	}
	return out
}

func running() (*service, error) {
	s := current.Load()
	if s == nil {
		return nil, httpx.BadRequest("Turn on Music in Settings first.")
	}
	return s, nil
}

func about(a mbArtist) string {
	var out []string
	add := func(s string) {
		if s != "" {
			out = append(out, s)
		}
	}
	add(a.Type)
	add(a.Country)
	if begin := a.Life.Begin; len(begin) >= 4 {
		add("since " + begin[:4])
	}
	add(a.About)
	return strings.Join(out, ", ")
}

func (a mbArtist) info() arr.Info {
	i := arr.Info{Title: a.Name, Original: a.SortName, IDs: map[string]string{source: a.ID}, Aliases: []string{}, Overview: about(a), Status: "continuing", Series: "standard", Genres: a.genres(), Extra: map[string]string{}}
	if a.Life.Ended {
		i.Status = "ended"
	}
	for _, x := range a.Aliases {
		if x.Name != a.Name && !slices.Contains(i.Aliases, x.Name) {
			i.Aliases = append(i.Aliases, x.Name)
		}
	}
	return i
}

func lookupArtists(ctx context.Context, _ *arr.Service, term string) ([]arr.Info, error) {
	s, err := running()
	if err != nil {
		return nil, err
	}
	out := []arr.Info{}
	var list []mbArtist
	if id := strings.ToLower(term[strings.LastIndex(term, "/")+1:]); uuid.MatchString(id) { // an address on musicbrainz.org
		var a mbArtist
		a, err = s.brainz.artist(ctx, id)
		list = []mbArtist{a}
	} else {
		list, err = s.brainz.artists(ctx, term)
	}
	if errors.Is(err, errUnknown) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		if a.ID != variousID {
			out = append(out, a.info())
		}
	}
	return out, nil
}

// number turns an album's id into a number that never changes. Counting would
// move every album when an older one turns up.
func number(id string) int {
	h := fnv.New32a()
	h.Write([]byte(id))
	return int(h.Sum32()>>1) | 1
}

func fetchArtist(ctx context.Context, _ *arr.Service, ids map[string]string) (arr.Info, []arr.Unit, error) {
	s, err := running()
	if err != nil {
		return arr.Info{}, nil, err
	}
	id := ids[source]
	if !uuid.MatchString(id) || id == variousID {
		return arr.Info{}, nil, httpx.BadRequest("Choose an artist from the search.")
	}
	conf, err := s.settings(ctx)
	if err != nil {
		return arr.Info{}, nil, err
	}
	a, err := s.brainz.artist(ctx, id)
	if errors.Is(err, errUnknown) {
		return arr.Info{}, nil, httpx.NotFound("MusicBrainz no longer has this artist.")
	}
	if err != nil {
		return arr.Info{}, nil, err
	}
	albums, err := s.brainz.albums(ctx, id)
	if err != nil {
		return arr.Info{}, nil, err
	}
	albums = slices.DeleteFunc(albums, func(x mbAlbum) bool { return !slices.Contains(conf.Types, x.kind()) })
	counts, err := s.brainz.trackCounts(ctx, id)
	if err != nil {
		return arr.Info{}, nil, err
	}
	units := []arr.Unit{}
	for _, x := range albums {
		u := arr.Unit{Season: 1, Number: number(x.ID), Title: x.Title, Released: whole(x.Released), Overview: x.About, Extra: map[string]string{source: x.ID, "kind": x.kind()}}
		if n := counts[x.ID]; n > 0 {
			u.Extra["files"] = strconv.Itoa(n)
		}
		units = append(units, u)
	}
	slices.SortFunc(units, func(a, b arr.Unit) int {
		return cmp.Or(cmp.Compare(a.Released, b.Released), cmp.Compare(a.Title, b.Title))
	})
	return a.info(), units, nil
}

// whole makes a full date of "1997" or "1997-06". The engine compares dates as
// text to know what is out.
func whole(s string) string {
	switch len(s) {
	case 4:
		return s + "-01-01"
	case 7:
		return s + "-01"
	}
	return s
}

func queries(t arr.Title, units []arr.Unit) []indexer.Query {
	artist := strings.Join(split(t.Title), " ")
	if artist == "" {
		artist = t.Title
	}
	if len(units) > 3 { // one question for all of them, instead of one each
		return []indexer.Query{{Kind: "music", Term: artist, Extra: map[string]string{"artist": artist}}}
	}
	var out []indexer.Query
	for _, u := range units {
		title := strings.Join(split(withoutEdition(u.Title)), " ")
		if title == "" {
			title = u.Title
		}
		term := artist + " " + title
		if key(title) == key(artist) {
			term = artist
			if y := releasedIn(u); y > 0 {
				term += " " + strconv.Itoa(y)
			}
		}
		out = append(out, indexer.Query{Kind: "music", Term: term, Extra: map[string]string{"artist": artist, "album": title}})
	}
	return out
}

// look reads the tags of a downloaded track, for its name and quality.
func look(ctx context.Context, s *arr.Service, full string) (arr.Look, error) {
	f, err := os.Open(full)
	if err != nil {
		return arr.Look{}, err
	}
	defer f.Close()
	t, _ := readTags(f) // the name of the file will do without
	bits := 0
	if _, err := f.Seek(0, io.SeekStart); err == nil {
		bits = flacBits(f)
	}
	parent := filepath.Dir(full)
	n := readPath(filepath.ToSlash(filepath.Join(filepath.Base(filepath.Dir(parent)), filepath.Base(parent), filepath.Base(full))))
	if t.Track == 0 {
		t.Track = n.Track
	}
	if t.Title == "" {
		t.Title = n.Title
	}
	if n.Disc > 0 && t.Disc <= 1 {
		t.Disc = n.Disc
	} else if t.Discs <= 1 && t.Disc <= 1 {
		t.Disc = 0 // the only one, so it is left out of the name
	}
	l := arr.Look{Tokens: map[string]any{"medium": t.Disc, "track": t.Track, "tracktitle": t.Title, "trackartist": t.Artist}}
	p, err := s.Probe(ctx, full)
	if errors.Is(err, media.ErrNoFFmpeg) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	if len(p.Audio) == 0 {
		return l, errors.New("there is no sound in it")
	}
	l.Quality = heard(p, bits)
	l.Media = arr.Media{Audio: p.Audio[0].Codec, Bits: bits, Duration: p.DurationMs, HDR: []string{}, Languages: []string{}, Subtitles: []string{}}
	return l, nil
}

// flacBits returns the bits per sample of a FLAC file, or 0 for anything else.
func flacBits(r io.Reader) int {
	b := make([]byte, 22)
	if _, err := io.ReadFull(r, b); err != nil || string(b[:4]) != "fLaC" {
		return 0
	}
	return (int(b[20]&1)<<4 | int(b[21]>>4)) + 1
}

// adopt finds the album that a track in the library is from.
func adopt(units []arr.Unit, it arr.Item) *arr.Unit {
	if it.Type != "track" {
		return nil
	}
	if id := it.ParentIDs[source]; id != "" {
		if i := slices.IndexFunc(units, func(u arr.Unit) bool { return u.Extra[source] == id }); i >= 0 {
			return &units[i]
		}
	}
	want, best := key(withoutEdition(it.Parent)), -1
	far := func(i int) int {
		y := releasedIn(units[i])
		if y == 0 || it.ParentYear == 0 {
			return 1
		}
		return max(y-it.ParentYear, it.ParentYear-y)
	}
	for i, u := range units {
		if u.Title != it.Parent && key(withoutEdition(u.Title)) != want {
			continue
		}
		if best < 0 || far(i) < far(best) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	return &units[best]
}
