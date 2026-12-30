// Package video adds movie and TV libraries.
package video

import (
	"encoding/xml"
	"fmt"
	"path"
	"strings"

	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
)

// Module is always useful, so it starts switched on.
var Module = module.Module{
	ID: "video", Name: "Movies and TV", Description: "Watch movies and shows from your own files.", Default: true,
	Init: func(module.Deps) (module.Parts, error) {
		return module.Parts{Kinds: []library.Kind{
			{ID: "movies", Name: "Movies", Extensions: extensions, Probe: true, Identify: movie},
			{ID: "tv", Name: "TV shows", Extensions: extensions, Probe: true, Identify: episode},
			{ID: "other", Name: "Other videos", Extensions: extensions, Probe: true, Identify: other},
		}}, nil
	},
}

var extensions = []string{".mkv", ".mp4", ".m4v", ".avi", ".mov", ".webm", ".ts", ".m2ts", ".mpg", ".mpeg", ".wmv", ".flv", ".ogv", ".3gp"}

func movie(f library.File) (library.Placement, bool) {
	dir, file := path.Split(f.Rel)
	dir = strings.TrimSuffix(dir, "/")
	n := parseTitle(stem(file))
	// "The Matrix (1999)/anything.mkv": a folder that names a year is the better
	// source, unless it is a box set holding several differently named movies.
	if dir != "" {
		if d := parseTitle(path.Base(dir)); d.Year > 0 && (n.Year == 0 || n.Year == d.Year) {
			if len(d.External) == 0 {
				d.External = n.External
			}
			n = d
		}
	}
	if n.Title == "" {
		return library.Placement{}, false
	}
	sp := library.Spec{Type: "movie", Title: n.Title, Year: n.Year, External: n.External, Images: artwork(f, dir, stem(file))}
	sp.Key = key(n)
	readNFO(f, &sp, path.Join(dir, stem(file)+".nfo"), path.Join(dir, "movie.nfo"))
	return library.Placement{Items: []library.Spec{sp}}, true
}

// other takes any video as it is: home films, courses, clips. The file name is
// the title and the top folder is a tag to filter by.
func other(f library.File) (library.Placement, bool) {
	dir, file := path.Split(f.Rel)
	dir = strings.TrimSuffix(dir, "/")
	title := stem(file)
	sp := library.Spec{Type: "video", Key: strings.ToLower(f.Rel), Title: title, Images: artwork(f, "", title)}
	if dir != "" {
		sp.Genres = []string{strings.Split(dir, "/")[0]}
	}
	return library.Placement{Items: []library.Spec{sp}}, true
}

func episode(f library.File) (library.Placement, bool) {
	parts := strings.Split(f.Rel, "/")
	base := stem(f.Rel)
	ep, ok := parseEpisode(base)
	if !ok {
		return library.Placement{}, false
	}
	show, showDir := name{Title: ep.Title, Year: ep.Year, External: ep.External}, ""
	if len(parts) > 1 {
		showDir = parts[0]
		if d := parseTitle(showDir); d.Title != "" {
			show = d
		}
		if season, ok := seasonOf(parts[len(parts)-2]); ok && ep.Season < 0 {
			ep.Season = season
		}
	}
	if show.Title == "" {
		return library.Placement{}, false
	}
	if ep.Season < 0 {
		ep.Season = 1
	}
	sp := library.Spec{Type: "show", Key: key(show), Title: show.Title, Year: show.Year, External: show.External}
	if showDir != "" {
		sp.Images = artwork(f, showDir, "")
		readNFO(f, &sp, showDir+"/tvshow.nfo")
	}
	season := library.Spec{Type: "season", Key: fmt.Sprintf("s%d", ep.Season), Title: fmt.Sprintf("Season %d", ep.Season), Season: &ep.Season}
	if ep.Season == 0 {
		season.Title = "Specials"
	}
	if showDir != "" {
		if img := pick(f, showDir, fmt.Sprintf("season%02d-poster", ep.Season)); img != "" {
			season.Images = map[string]string{"poster": img}
		}
	}
	out := library.Placement{Parents: []library.Spec{sp, season}}
	dir := path.Dir(f.Rel)
	if dir == "." {
		dir = ""
	}
	for _, num := range ep.Episodes {
		e := library.Spec{Type: "episode", Key: fmt.Sprintf("e%d", num), Title: fmt.Sprintf("Episode %d", num), Season: &ep.Season, Number: &num, Released: ep.Date}
		if ep.Date != "" {
			e.Title = ep.Date
		}
		if img := pick(f, dir, base+"-thumb"); img != "" {
			e.Images = map[string]string{"poster": img}
		}
		if len(ep.Episodes) == 1 { // an NFO for a double episode describes both
			readNFO(f, &e, path.Join(dir, base+".nfo"))
		}
		out.Items = append(out.Items, e)
	}
	return out, true
}

// key identifies a title. Two copies of a movie share a key and so become two
// versions of one item.
func key(n name) string { return fmt.Sprintf("%s (%d)", library.SortTitle(n.Title), n.Year) }

// pick finds an image next to the media, ignoring case.
func pick(f library.File, dir string, names ...string) string {
	for _, n := range names {
		for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp"} {
			if real, ok := f.Find(dir, n+ext); ok {
				return path.Join(dir, real)
			}
		}
	}
	return ""
}

func artwork(f library.File, dir, base string) map[string]string {
	posters, backdrops := []string{}, []string{}
	if base != "" {
		posters, backdrops = append(posters, base+"-poster"), append(backdrops, base+"-fanart")
	}
	if dir != "" { // in the library folder itself, poster.jpg belongs to no one title
		posters, backdrops = append(posters, "poster", "folder", "cover"), append(backdrops, "fanart", "backdrop", "background")
	}
	if base != "" {
		posters = append(posters, base)
	}
	out := map[string]string{}
	if p := pick(f, dir, posters...); p != "" {
		out["poster"] = p
	}
	if p := pick(f, dir, backdrops...); p != "" {
		out["backdrop"] = p
	}
	return out
}

// nfo covers the fields that Kodi, Sonarr and Radarr write.
type nfo struct {
	Title     string   `xml:"title"`
	Year      int      `xml:"year"`
	Plot      string   `xml:"plot"`
	MPAA      string   `xml:"mpaa"`
	Premiered string   `xml:"premiered"`
	Aired     string   `xml:"aired"`
	Genres    []string `xml:"genre"`
	IDs       []struct {
		Type  string `xml:"type,attr"`
		Value string `xml:",chardata"`
	} `xml:"uniqueid"`
}

// readNFO fills the spec from the first of the files that exists and parses. It
// never changes the key.
func readNFO(f library.File, sp *library.Spec, files ...string) {
	for _, rel := range files {
		dir, file := path.Split(rel)
		if real, ok := f.Find(strings.TrimSuffix(dir, "/"), file); !ok || real != file {
			continue
		}
		raw, err := f.Read(rel)
		if err != nil {
			continue
		}
		var n nfo
		if xml.Unmarshal(raw, &n) != nil {
			continue // some NFO files are ASCII art, not XML
		}
		if t := strings.TrimSpace(n.Title); t != "" {
			sp.Title = t
		}
		if n.Year > 0 {
			sp.Year = n.Year
		}
		sp.Overview, sp.Rating = strings.TrimSpace(n.Plot), strings.TrimSpace(n.MPAA)
		for _, d := range []string{n.Premiered, n.Aired} {
			if len(d) == 10 && sp.Released == "" {
				sp.Released = d
			}
		}
		for _, g := range n.Genres {
			if g = strings.TrimSpace(g); g != "" {
				sp.Genres = append(sp.Genres, g)
			}
		}
		for _, id := range n.IDs {
			t, v := strings.ToLower(id.Type), strings.TrimSpace(id.Value)
			if v != "" && (t == "tmdb" || t == "tvdb" || t == "imdb") {
				if sp.External == nil {
					sp.External = map[string]string{}
				}
				sp.External[t] = v
			}
		}
		return
	}
}
