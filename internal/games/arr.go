package games

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
)

// The download engine follows games one by one, as it does movies. A title is
// one game on one console. Its files keep their names, since cue sheets name
// their tracks and picture servers know games by file name.

// current is the running module, for the engine's lookups.
var current atomic.Pointer[service]

// The first quality is the one new profiles refuse. Game releases name none.
var gameQualities = []release.Quality{{Name: release.Unknown}, {Name: "Game"}}

func init() {
	arr.RegisterKind(arr.Kind{
		ID: "games", Name: "Games", One: "game", Unit: "game", Single: true, Many: true, Verb: "play",
		Categories: []int{1000, 4050}, Qualities: gameQualities, Extensions: downloadExtensions(),
		Parse: parseRelease, ParseFile: parseRelease,
		Lookup: lookupGames, Fetch: fetchGame,
		Queries: func(t arr.Title, _ []arr.Unit) []indexer.Query {
			return []indexer.Query{{Kind: "search", Term: t.Title}}
		},
		Match: matchGame, Adopt: adoptGame, Loose: loose,
		Read:   readGame,
		Naming: arr.Naming{Folder: "{Platform}/{Game Title}", File: "{Part}"},
		Tokens: func(t arr.Title, _ []arr.Unit) map[string]any {
			p, _ := byID(t.Extra["platform"])
			return map[string]any{"platform": p.name, "gametitle": t.Title}
		},
		FileTokens: map[string]any{"part": "Super Mario World (USA)"},
	})
}

// downloadExtensions leaves programs out, since a download that holds one is
// often harmful.
func downloadExtensions() []string {
	return slices.DeleteFunc(extensions(), func(e string) bool { return e == ".exe" || e == ".lnk" })
}

var (
	regionTag = regexp.MustCompile(`(?i)\((?:usa|europe|japan|world|uk|australia|u|e|j)\b[^)]*\)`)
	sceneEnd  = regexp.MustCompile(`(?i)(?:^| )(?:nsw|switch|ps[1-5]|psx|psp|wii|wiiu|ngc|gamecube|xbox|xbox360|x360|3ds|nds|gba|gbc|snes|nes|n64|usa|eur|jpn|pal|ntsc|multi\d*|v\d+|proper|repack|update|dlc|incl)(?: .*)?$`)
	group     = regexp.MustCompile(`-[A-Za-z0-9]+$`)
)

// parseRelease reads names such as "Zelda (USA)" and "Elden.Ring-GROUP".
func parseRelease(name string) release.Release {
	raw := release.Base(name)
	if !slices.Contains(extensions(), strings.ToLower(path.Ext(name))) {
		raw = path.Base(name)
	}
	stem := raw
	if !strings.Contains(stem, " ") { // a scene name
		stem = strings.NewReplacer(".", " ", "_", " ").Replace(group.ReplaceAllString(stem, ""))
	}
	t := title(stem)
	if cut := strings.TrimSpace(sceneEnd.ReplaceAllString(t, "")); cut != "" {
		t = cut
	}
	return release.Release{Raw: raw, Title: t, Quality: release.Quality{Name: "Game"}, Revision: 1}
}

// tagged maps the words releases use to a platform. An empty one is a console
// that has no library here.
var tagged = map[string]string{
	"nsw": "switch", "switch": "switch", "ps1": "psx", "psx": "psx", "ps2": "ps2", "psp": "psp", "wii": "wii", "ngc": "gamecube", "gamecube": "gamecube",
	"nds": "nds", "gba": "gba", "gbc": "gbc", "snes": "snes", "nes": "nes", "n64": "n64", "genesis": "genesis", "megadrive": "genesis", "saturn": "saturn",
	"ps3": "", "ps4": "", "ps5": "", "xbox": "", "xbox360": "", "x360": "", "3ds": "", "wiiu": "",
}

func matchGame(t arr.Title, units []arr.Unit, r release.Release) ([]arr.Unit, string) {
	want, found := t.Extra["platform"], false
	for _, w := range strings.FieldsFunc(strings.ToLower(r.Raw), func(c rune) bool { return strings.ContainsRune(" ._-()[]", c) }) {
		p, ok := tagged[w]
		if !ok {
			continue
		}
		if p != want {
			return nil, "It is for another console"
		}
		found = true
	}
	// A name that says nothing is most often a PC game.
	if want != "pc" && !found && !regionTag.MatchString(r.Raw) {
		return nil, "The name does not say it is for this console"
	}
	return units[:min(1, len(units))], "It has no game"
}

func adoptGame(units []arr.Unit, it arr.Item) *arr.Unit {
	var x extra
	if it.Type != "game" || len(units) == 0 || json.Unmarshal([]byte(it.Extra), &x) != nil {
		return nil
	}
	// A console's folder holds many games, so the name has to match too.
	if x.Platform != units[0].Extra["platform"] || normal(it.Title) != normal(units[0].Title) {
		return nil
	}
	return &units[0]
}

// loose says where a single file belongs when a folder is sorted.
func loose(full string) (string, map[string]string, string) {
	ext := strings.ToLower(filepath.Ext(full))
	stem := strings.ToLower(release.Base(filepath.ToSlash(full)))
	together := ext == ".cue" || ext == ".m3u" || ext == ".bin" && exists(strings.TrimSuffix(full, filepath.Ext(full))+".cue")
	if !together {
		others, _ := os.ReadDir(filepath.Dir(full))
		together = slices.ContainsFunc(others, func(e os.DirEntry) bool {
			x := strings.ToLower(filepath.Ext(e.Name()))
			return (x == ".cue" || x == ".gdi") && (ext == ".bin" || strings.HasPrefix(stem, strings.ToLower(release.Base(e.Name()))))
		})
	}
	if together {
		return "", nil, "It is one of a set of files that name each other. Move the whole folder into the library instead"
	}
	rel := strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(full, filepath.VolumeName(full))), "/")
	it, ok := identify(library.File{Rel: rel, Siblings: func(string) []string { return nil }})
	var x extra
	if !ok || json.Unmarshal(it.Items[0].Extra, &x) != nil || ext == ".md" && isText(full) {
		return "", nil, "It is not clear which console it is for. Put it in a folder named after the console"
	}
	return it.Items[0].Title, map[string]string{"platform": x.Platform}, ""
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// isText tells a Markdown file from a Mega Drive game, which both end in .md.
func isText(full string) bool {
	f, err := os.Open(full)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 512)
	n, _ := io.ReadFull(f, b)
	return n > 0 && !bytes.ContainsRune(b[:n], 0)
}

func readGame(_ context.Context, _ *arr.Service, full string) (arr.Look, error) {
	look := arr.Look{Quality: "Game", Tokens: map[string]any{"part": release.Base(filepath.ToSlash(full))}}
	if strings.EqualFold(filepath.Ext(full), ".md") && isText(full) {
		return look, errors.New("it is a text file")
	}
	return look, nil
}

func running(ctx context.Context) (*service, options, error) {
	s := current.Load()
	if s == nil {
		return nil, options{}, httpx.Unavailable("The games part of Video Plus is not running.")
	}
	c, err := s.config(ctx)
	if err == nil && c.ClientID == "" {
		err = httpx.BadRequest("Finding games needs a free IGDB client ID and secret. Add them in the Games settings.")
	}
	return s, c, err
}

// gameInfo is one game on one console.
func (s *service) gameInfo(g igdbGame, p platform) arr.Info {
	i := arr.Info{Title: g.Name, By: p.name, IDs: map[string]string{"igdbgame": strconv.FormatInt(g.ID, 10) + ":" + p.id},
		Overview: g.Summary, Status: "announced", Series: "standard", Aliases: []string{}, Genres: []string{}, Extra: map[string]string{"platform": p.id}}
	if g.Date != 0 {
		t := time.Unix(g.Date, 0).UTC()
		i.Released, i.Year = t.Format(time.DateOnly), t.Year()
		if !t.After(time.Now()) {
			i.Status = "released"
		}
	}
	for _, x := range g.Genres {
		i.Genres = append(i.Genres, x.Name)
	}
	if g.Cover.Image != "" {
		i.Poster = s.igdbImages + "/t_cover_big_2x/" + g.Cover.Image + ".jpg"
	}
	if len(g.Artworks) > 0 {
		i.Backdrop = s.igdbImages + "/t_1080p/" + g.Artworks[0].Image + ".jpg"
	}
	return i
}

func lookupGames(ctx context.Context, _ *arr.Service, term string) ([]arr.Info, error) {
	s, c, err := running(ctx)
	if err != nil {
		return nil, err
	}
	found, err := s.search(ctx, c, "", term)
	if err != nil {
		return nil, err
	}
	out := []arr.Info{}
	for _, g := range found {
		for _, p := range platforms {
			if p.igdb > 0 && slices.Contains(g.Platforms, p.igdb) {
				out = append(out, s.gameInfo(g, p))
			}
		}
	}
	return out, nil
}

func fetchGame(ctx context.Context, _ *arr.Service, ids map[string]string) (arr.Info, []arr.Unit, error) {
	s, c, err := running(ctx)
	if err != nil {
		return arr.Info{}, nil, err
	}
	number, console, _ := strings.Cut(ids["igdbgame"], ":")
	p, ok := byID(console)
	id, err := strconv.ParseInt(number, 10, 64)
	if err != nil || !ok {
		return arr.Info{}, nil, httpx.BadRequest("That game was not found.")
	}
	found, err := s.igdb(ctx, c, igdbFields+` where id = `+strconv.FormatInt(id, 10)+`;`)
	if err != nil {
		return arr.Info{}, nil, err
	}
	if len(found) == 0 {
		return arr.Info{}, nil, httpx.BadRequest("That game was not found.")
	}
	i := s.gameInfo(found[0], p)
	return i, []arr.Unit{{Title: i.Title, Released: i.Released, Monitored: true, Extra: i.Extra}}, nil
}
