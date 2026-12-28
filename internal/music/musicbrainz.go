package music

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

// source is the name of MusicBrainz in item_external_ids.
const source = "musicbrainz"

// online holds the addresses of the services used. Tests point them elsewhere.
var online = struct{ brainz, covers, lyrics string }{"https://musicbrainz.org/ws/2", "https://coverartarchive.org", "https://lrclib.net/api"}

// brainzEvery is how often MusicBrainz lets one program ask.
var brainzEvery = 1100 * time.Millisecond

var errUnknown = errors.New("MusicBrainz does not know that")

// brainz asks MusicBrainz. It is free, needs no key, and allows one request a
// second.
type brainz struct {
	http *http.Client
	mu   sync.Mutex
	next time.Time
}

func (b *brainz) turn(ctx context.Context) error {
	b.mu.Lock()
	at := time.Now()
	if b.next.After(at) {
		at = b.next
	}
	b.next = at.Add(brainzEvery)
	b.mu.Unlock()
	return sleep(ctx, time.Until(at))
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (b *brainz) get(ctx context.Context, path string, q url.Values, out any) error {
	q.Set("fmt", "json")
	for try := 1; ; try++ {
		if err := b.turn(ctx); err != nil {
			return err
		}
		err := fetch.JSON(ctx, b.http, "GET", online.brainz+path+"?"+q.Encode(), nil, out)
		switch code := fetch.Status(err); {
		case code == http.StatusServiceUnavailable && try < 4: // asked too fast
			if err := sleep(ctx, time.Duration(try)*2*brainzEvery); err != nil {
				return err
			}
			continue
		case code == http.StatusNotFound || code == http.StatusBadRequest:
			return errUnknown
		case err != nil:
			return fmt.Errorf("MusicBrainz: %w", err)
		}
		return nil
	}
}

type mbTag struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type mbArtist struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	SortName string `json:"sort-name"`
	About    string `json:"disambiguation"`
	Type     string `json:"type"` // Person, Group
	Country  string `json:"country"`
	Score    int    `json:"score"`
	Life     struct {
		Begin string `json:"begin"`
		End   string `json:"end"`
		Ended bool   `json:"ended"`
	} `json:"life-span"`
	Aliases []struct {
		Name string `json:"name"`
	} `json:"aliases"`
	Genres []mbTag `json:"genres"`
	Tags   []mbTag `json:"tags"`
}

func (a mbArtist) genres() []string {
	l := a.Genres
	if len(l) == 0 {
		l = a.Tags
	}
	l = slices.Clone(l)
	slices.SortStableFunc(l, func(a, b mbTag) int { return cmp.Compare(b.Count, a.Count) })
	out := []string{}
	for _, t := range l[:min(5, len(l))] {
		out = append(out, t.Name)
	}
	return out
}

type mbAlbum struct { // MusicBrainz calls it a release group
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Released  string     `json:"first-release-date"` // YYYY, YYYY-MM or YYYY-MM-DD
	Primary   string     `json:"primary-type"`       // Album, EP, Single, Broadcast, Other
	Secondary []string   `json:"secondary-types"`    // Live, Compilation, Remix
	About     string     `json:"disambiguation"`
	Score     int        `json:"score"`
	Credit    []mbCredit `json:"artist-credit"`
}

type mbCredit struct {
	Name   string `json:"name"` // as it is on the cover
	Artist struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"artist"`
}

func (a mbAlbum) year() int {
	if len(a.Released) < 4 {
		return 0
	}
	return atoi(a.Released[:4])
}

// kind is one word for what it is. Live albums and the like come before their
// primary type, because that is what people want to leave out.
func (a mbAlbum) kind() string {
	for _, s := range a.Secondary {
		return strings.ToLower(s)
	}
	if a.Primary == "" {
		return "other"
	}
	return strings.ToLower(a.Primary)
}

func (a mbAlbum) artist() string {
	var b strings.Builder
	for i, c := range a.Credit {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(c.Name)
	}
	return b.String()
}

// by reports whether the album is by an artist with this name.
func (a mbAlbum) by(name string) bool {
	k := key(name)
	return k == key(a.artist()) || slices.ContainsFunc(a.Credit, func(c mbCredit) bool { return key(c.Name) == k || key(c.Artist.Name) == k })
}

func quote(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }

func (b *brainz) artists(ctx context.Context, term string) ([]mbArtist, error) {
	var out struct {
		Artists []mbArtist `json:"artists"`
	}
	q := quote(term)
	err := b.get(ctx, "/artist", url.Values{"query": {"artist:" + q + " OR alias:" + q}, "limit": {"15"}}, &out)
	return out.Artists, err
}

func (b *brainz) artist(ctx context.Context, id string) (mbArtist, error) {
	var a mbArtist
	err := b.get(ctx, "/artist/"+url.PathEscape(id), url.Values{"inc": {"aliases genres"}}, &a)
	return a, err
}

// albums returns everything an artist put out officially.
func (b *brainz) albums(ctx context.Context, artist string) ([]mbAlbum, error) {
	var out []mbAlbum
	for {
		var page struct {
			Count  int       `json:"release-group-count"`
			Albums []mbAlbum `json:"release-groups"`
		}
		q := url.Values{"artist": {artist}, "release-group-status": {"website-default"}, "limit": {"100"}, "offset": {strconv.Itoa(len(out))}}
		if err := b.get(ctx, "/release-group", q, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Albums...)
		if len(page.Albums) == 0 || len(out) >= page.Count || len(out) >= 2000 {
			return out, nil
		}
	}
}

func (b *brainz) album(ctx context.Context, id string) (mbAlbum, error) {
	var a mbAlbum
	err := b.get(ctx, "/release-group/"+url.PathEscape(id), url.Values{"inc": {"artist-credits"}}, &a)
	return a, err
}

// findAlbums searches by title, and by artist unless that is empty.
func (b *brainz) findAlbums(ctx context.Context, title, artist string) ([]mbAlbum, error) {
	q := "releasegroup:" + quote(title)
	switch artist {
	case "", unknownArtist:
	case variousName:
		q += " AND arid:" + variousID
	default:
		q += " AND artist:" + quote(artist)
	}
	var out struct {
		Albums []mbAlbum `json:"release-groups"`
	}
	err := b.get(ctx, "/release-group", url.Values{"query": {q}, "limit": {"25"}}, &out)
	return out.Albums, err
}

var edition = regexp.MustCompile(`(?i)\s*(?:[\[(][^\])]*(?:edition|version|remaster(?:ed)?|deluxe|expanded|anniversary|bonus|reissue|explicit|mono|stereo|disc|cd)[^\])]*[\])]|[ -]+(?:\d{4} )?(?:remaster(?:ed)?|deluxe edition|deluxe|expanded edition))\s*$`)

// withoutEdition removes "(Deluxe Edition)" and the like.
func withoutEdition(s string) string {
	for {
		t := strings.TrimSpace(edition.ReplaceAllString(s, ""))
		if t == s || t == "" {
			return s
		}
		s = t
	}
}

// pick returns the album that is surely the one meant, or nil.
func pick(list []mbAlbum, title, artist string, year int) *mbAlbum {
	want := key(withoutEdition(title))
	var best *mbAlbum
	points := func(a *mbAlbum) int {
		p := 0
		if key(a.Title) == key(title) {
			p += 2
		}
		if y := a.year(); year > 0 && y > 0 {
			switch d := max(y-year, year-y); {
			case d == 0:
				p += 6
			case d == 1:
				p += 4
			}
		}
		switch a.kind() { // most files are from albums
		case "album":
			p += 3
		case "ep", "soundtrack", "compilation":
			p += 2
		case "single":
			p++
		}
		return p
	}
	for i := range list {
		a := &list[i]
		if key(withoutEdition(a.Title)) != want || artist != variousName && !a.by(artist) {
			continue
		}
		if best == nil || points(a) > points(best) {
			best = a
		}
	}
	return best
}

// trackCounts returns, for each album of an artist, how many tracks its
// shortest official edition has. An incomplete download shows by that.
func (b *brainz) trackCounts(ctx context.Context, artist string) (map[string]int, error) {
	out := map[string]int{}
	for seen := 0; seen < 1000; { // 10 seconds at most
		var page struct {
			Count    int `json:"release-count"`
			Releases []struct {
				Album struct {
					ID string `json:"id"`
				} `json:"release-group"`
				Media []struct {
					Format string `json:"format"`
					Tracks int    `json:"track-count"`
				} `json:"media"`
			} `json:"releases"`
		}
		q := url.Values{"artist": {artist}, "status": {"official"}, "inc": {"media release-groups"}, "limit": {"100"}, "offset": {strconv.Itoa(seen)}}
		if err := b.get(ctx, "/release", q, &page); err != nil {
			return nil, err
		}
		for _, r := range page.Releases {
			n := 0
			for _, m := range r.Media {
				if !strings.Contains(m.Format, "DVD") && !strings.Contains(m.Format, "Blu-ray") {
					n += m.Tracks
				}
			}
			if have := out[r.Album.ID]; n > 0 && (have == 0 || n < have) {
				out[r.Album.ID] = n
			}
		}
		seen += len(page.Releases)
		if len(page.Releases) == 0 || seen >= page.Count {
			break
		}
	}
	return out, nil
}
