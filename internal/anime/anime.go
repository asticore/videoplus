// Package anime adds anime libraries and teaches the download engine to follow
// anime, with details from AniList.
//
// AniList lists every season as its own entry, so a title here is one season.
// Each episode has its number within the season and its absolute number, which
// counts from the start of the first season. Release names use either.
package anime

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
)

// Module adds the anime library type. Following anime also needs "arr".
var Module = module.Module{
	ID: "anime", Name: "Anime", Description: "Anime libraries, and anime downloads through Find and download.", Default: true,
	Init: func(module.Deps) (module.Parts, error) {
		return module.Parts{Kinds: []library.Kind{{ID: "anime", Name: "Anime", Extensions: extensions, Probe: true, Identify: identify}}}, nil
	},
}

var extensions = []string{".mkv", ".mp4", ".m4v", ".avi", ".mov", ".webm", ".ts", ".m2ts", ".ogv"}

func init() {
	const file = "{Series Title} - {absolute:000} {[Quality Full]}{-Release Group}"
	arr.RegisterKind(arr.Kind{
		ID: "anime", Name: "Anime", One: "anime", Unit: "episode",
		Categories: []int{5070}, Qualities: release.Video, Extensions: extensions,
		Parse: parse, ParseFile: parseFile,
		Lookup: lookup, Fetch: fetchTitle,
		Queries: queries, Match: match, Adopt: adopt,
		Naming: arr.Naming{Folder: "{Series Title}", File: file, Anime: file},
	})
}

// parse drops "English" from the languages. On anime releases it nearly always
// means the subtitles, and profiles would refuse it as the wrong audio. The sub
// and dub tags choose the audio instead.
func parse(name string) release.Release { return subtitled(release.Parse(name)) }

func parseFile(name string) release.Release { return subtitled(release.ParseFile(name)) }

func subtitled(r release.Release) release.Release {
	for _, l := range r.Languages {
		if l == "en" {
			r.Languages = []string{}
			break
		}
	}
	return r
}

var seasonDir = regexp.MustCompile(`(?i)^(?:season|series|s)[. _]?(\d{1,3})$`)

// identify reads a file in an anime library. The top folder names the show, and
// numbers without a season are in season 1.
func identify(f library.File) (library.Placement, bool) {
	parts := strings.Split(f.Rel, "/")
	r := release.ParseFile(release.Base(f.Rel))
	nums := r.Episodes
	if len(nums) == 0 {
		nums = r.Absolute
	}
	if len(nums) == 0 {
		return library.Placement{}, false
	}
	title, season := r.Title, 1
	if len(parts) > 1 {
		if d := release.Parse(parts[0]); d.Title != "" {
			title = parts[0]
		}
	}
	if len(r.Episodes) > 0 && len(r.Seasons) > 0 {
		season = r.Seasons[0]
	} else if len(parts) > 2 {
		if m := seasonDir.FindStringSubmatch(parts[len(parts)-2]); m != nil {
			fmt.Sscan(m[1], &season)
		}
	}
	if title == "" {
		return library.Placement{}, false
	}
	show := library.Spec{Type: "show", Key: library.SortTitle(title), Title: title}
	if len(parts) > 1 {
		have := f.Siblings(parts[0])
		for _, s := range have {
			switch strings.ToLower(s) {
			case "poster.jpg", "folder.jpg", "poster.png":
				show.Images = map[string]string{"poster": path.Join(parts[0], s)}
			}
		}
	}
	out := library.Placement{Parents: []library.Spec{show, {Type: "season", Key: fmt.Sprintf("s%d", season), Title: fmt.Sprintf("Season %d", season), Season: &season}}}
	for _, n := range nums {
		out.Items = append(out.Items, library.Spec{Type: "episode", Key: fmt.Sprintf("e%d", n), Title: fmt.Sprintf("Episode %d", n), Season: &season, Number: &n})
	}
	return out, true
}

// adopt finds the episode of a file in a library. A title is one season, so a
// file of another season is not taken. Season 1 is also where files with
// absolute numbers land, so those match by absolute number.
func adopt(units []arr.Unit, it arr.Item) *arr.Unit {
	if len(units) == 0 {
		return nil
	}
	season, err := strconv.Atoi(units[0].Extra["season"])
	if err != nil {
		season = 1
	}
	if it.Season == season {
		for i := range units {
			if units[i].Number == it.Number {
				return &units[i]
			}
		}
	}
	if it.Season != season && it.Season != 1 {
		return nil
	}
	for i := range units {
		if units[i].Absolute == it.Number {
			return &units[i]
		}
	}
	return nil
}
