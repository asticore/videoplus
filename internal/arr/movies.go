package arr

import (
	"context"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/meta"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

var videoExtensions = []string{".mkv", ".mp4", ".m4v", ".avi", ".mov", ".webm", ".ts", ".m2ts", ".mpg", ".mpeg", ".wmv", ".flv", ".ogv", ".3gp"}

var movies = Kind{
	ID: "movies", Name: "Movies", One: "movie", Unit: "movie", Single: true,
	Categories: []int{2000}, Qualities: release.Video, Extensions: videoExtensions,
	Lookup: lookupMovies, Fetch: fetchMovie,
	Queries: func(t Title, _ []Unit) []indexer.Query {
		return []indexer.Query{{Kind: "movie", Term: cleanTitle(t.Title), Year: t.Year, IDs: t.IDs}}
	},
	Match: func(_ Title, units []Unit, r release.Release) ([]Unit, string) {
		if len(r.Seasons) > 0 || len(r.Episodes) > 0 {
			return nil, "This is an episode, not a movie"
		}
		return units[:min(1, len(units))], "It has no movie"
	},
	Adopt: func(units []Unit, it Item) *Unit {
		if it.Type != "movie" || len(units) == 0 {
			return nil
		}
		return &units[0]
	},
	Naming: Naming{Folder: "{Movie Title} ({Release Year}) {tmdb-{TmdbId}}", File: "{Movie Title} ({Release Year}) {[Edition Tags]}{[Quality Full]}{-Release Group}"},
	NFO: func(t Title, _ []Unit, _ File) map[string][]byte {
		return map[string][]byte{path.Join(t.Path, "movie.nfo"): titleNFO(t).bytes("movie")}
	},
}

var tv = Kind{
	ID: "tv", Name: "TV shows", One: "series", Unit: "episode",
	Categories: []int{5000}, Qualities: release.Video, Extensions: videoExtensions,
	Lookup: lookupShows, Fetch: fetchShow, Queries: showQueries, Match: matchEpisodes,
	Adopt: func(units []Unit, it Item) *Unit {
		season, number := it.Season, it.Number
		if it.Type != "episode" {
			return nil
		}
		for i := range units {
			u := &units[i]
			// Files named by date are in a season named after the year.
			if u.Season == season && u.Number == number || season > 1900 && len(u.Released) == 10 && u.Released == strconv.Itoa(season)+"-"+pad(number/100, 2)+"-"+pad(number%100, 2) {
				return u
			}
		}
		return nil
	},
	Naming: Naming{Folder: "{Series TitleYear} {tvdb-{TvdbId}}", Season: "Season {season:00}",
		File:  "{Series TitleYear} - S{season:00}E{episode:00} - {Episode Title} {[Quality Full]}{-Release Group}",
		Daily: "{Series TitleYear} - S{season:00}E{episode:00} - {Air-Date} - {Episode Title} {[Quality Full]}{-Release Group}",
		Anime: "{Series TitleYear} - S{season:00}E{episode:00} - {absolute:000} - {Episode Title} {[Quality Full]}{-Release Group}"},
	NFO: func(t Title, units []Unit, f File) map[string][]byte {
		out := map[string][]byte{path.Join(t.Path, "tvshow.nfo"): titleNFO(t).bytes("tvshow")}
		if len(units) == 1 {
			u := units[0]
			n := nfoFile{Title: u.Title, Season: &u.Season, Episode: &u.Number, Plot: u.Overview, Aired: u.Released}
			out[strings.TrimSuffix(f.Rel, path.Ext(f.Rel))+".nfo"] = n.bytes("episodedetails")
		}
		return out
	},
}

func init() {
	RegisterKind(movies)
	RegisterKind(tv)
}

// TMDB returns a client, or nil when no key is set.
func (s *Service) TMDB(ctx context.Context) (*meta.TMDB, error) {
	conf, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	if conf.TMDB == "" { // share the key of the Movie and show details settings
		other, err := settings.Get(ctx, s.db, "metadata.config", struct {
			TMDBKey string `json:"tmdbKey"`
		}{})
		if err != nil {
			return nil, err
		}
		conf.TMDB = other.TMDBKey
	}
	if conf.TMDB == "" {
		return nil, nil
	}
	return &meta.TMDB{Base: s.tmdbAPI, Images: "https://image.tmdb.org/t/p", Key: conf.TMDB, Region: conf.Region, Client: s.http}, nil
}

func (s *Service) needTMDB(ctx context.Context) (*meta.TMDB, error) {
	t, err := s.TMDB(ctx)
	if err == nil && t == nil {
		err = httpx.BadRequest("Finding movies needs a free TMDB key. Add one under Settings, Downloads and imports.")
	}
	return t, err
}

func toInfo(t meta.Title) Info {
	return Info{Title: t.Title, Original: t.Original, Year: t.Year, IDs: t.IDs, Aliases: list(t.Aliases), Overview: t.Overview, Status: t.Status, Poster: t.Poster, Backdrop: t.Backdrop,
		Genres: list(t.Genres), Rating: t.Rating, Score: t.Score, Language: t.Language, Network: t.Network, Runtime: t.Runtime, Released: t.Released, Cinema: t.Cinema, Digital: t.Digital, Physical: t.Physical,
		Set: t.Set, SetID: t.SetID, Series: "standard", Extra: map[string]string{}}
}

func infos(l []meta.Title) []Info {
	out := make([]Info, len(l))
	for i, t := range l {
		out[i] = toInfo(t)
	}
	return out
}

var (
	idTerm   = regexp.MustCompile(`(?i)^(tmdb|imdb|tvdb|tvmaze):\s*(tt\d+|\d+)$`)
	imdbTerm = regexp.MustCompile(`(tt\d{7,10})`)
	yearTail = regexp.MustCompile(`^(.+?)\s+\(?((?:19|20)\d\d)\)?$`)
)

// termID reads searches such as tmdb:603, tt0133093 or an IMDb address.
func termID(term string) (string, string) {
	if m := idTerm.FindStringSubmatch(term); m != nil {
		return strings.ToLower(m[1]), m[2]
	}
	if m := imdbTerm.FindStringSubmatch(term); m != nil {
		return "imdb", m[1]
	}
	return "", ""
}

func lookupMovies(ctx context.Context, s *Service, term string) ([]Info, error) {
	t, err := s.needTMDB(ctx)
	if err != nil {
		return nil, err
	}
	if src, id := termID(term); src != "" {
		info, _, err := fetchMovie(ctx, s, map[string]string{src: id})
		return []Info{info}, err
	}
	l, err := t.Search(ctx, false, term, 0)
	if m := yearTail.FindStringSubmatch(term); err == nil && len(l) == 0 && m != nil {
		y, _ := strconv.Atoi(m[2])
		l, err = t.Search(ctx, false, m[1], y)
	}
	return infos(l), err
}

func fetchMovie(ctx context.Context, s *Service, ids map[string]string) (Info, []Unit, error) {
	t, err := s.needTMDB(ctx)
	if err != nil {
		return Info{}, nil, err
	}
	id := ids["tmdb"]
	if id == "" {
		if ids["imdb"] == "" {
			return Info{}, nil, httpx.BadRequest("A movie needs its TMDB or IMDb id.")
		}
		if id, err = t.Find(ctx, false, "imdb", ids["imdb"]); err != nil {
			return Info{}, nil, err
		}
	}
	m, err := t.Movie(ctx, id)
	if err != nil {
		return Info{}, nil, err
	}
	i := toInfo(m)
	out, cinema := i.home()
	i.Status = "announced"
	switch today := time.Now().Format(time.DateOnly); {
	case out != "" && out <= today:
		i.Status = "released"
	case cinema != "" && cinema <= today:
		i.Status = "cinema"
	}
	return i, []Unit{{Title: i.Title, Released: out, Runtime: i.Runtime, Monitored: true}}, nil
}

// home returns the day a movie can be had in good quality, as far as is known,
// and the day it came to the cinema.
func (i Info) home() (out, cinema string) {
	out = i.Digital
	if out == "" || i.Physical != "" && i.Physical < out {
		out = i.Physical
	}
	cinema = i.Cinema
	if cinema == "" {
		cinema = i.Released
	}
	if d, err := time.Parse(time.DateOnly, cinema); err == nil && (out == "" || out < cinema) {
		out = d.AddDate(0, 0, 90).Format(time.DateOnly)
	}
	return out, cinema
}

// from returns the day to start looking for a movie, which the owner can put
// before the day it is out at home.
func (t Title) from() string {
	out, cinema := t.home()
	switch t.Available {
	case "cinema":
		if cinema != "" && (out == "" || cinema < out) {
			return cinema
		}
	case "announced":
		if added := time.UnixMilli(t.AddedAt).Format(time.DateOnly); out == "" || added < out {
			return added
		}
	}
	return out
}

func (s *Service) maze() *meta.TVmaze { return &meta.TVmaze{Base: s.tvmazeAPI, Client: s.http} }

func lookupShows(ctx context.Context, s *Service, term string) ([]Info, error) {
	if src, id := termID(term); src != "" {
		info, _, err := fetchShow(ctx, s, map[string]string{src: id})
		return []Info{info}, err
	}
	t, err := s.TMDB(ctx)
	if err != nil {
		return nil, err
	}
	var l []meta.Title
	if t != nil {
		l, err = t.Search(ctx, true, term, 0)
	} else {
		l, err = s.maze().Search(ctx, term, release.LanguageCode)
	}
	return infos(l), err
}

func fetchShow(ctx context.Context, s *Service, ids map[string]string) (Info, []Unit, error) {
	t, err := s.TMDB(ctx)
	if err != nil {
		return Info{}, nil, err
	}
	var m meta.Title
	var eps []meta.Episode
	if t != nil && (ids["tmdb"] != "" || ids["tvmaze"] == "") {
		id := ids["tmdb"]
		for _, src := range []string{"tvdb", "imdb"} {
			if id == "" && ids[src] != "" {
				id, err = t.Find(ctx, true, src, ids[src])
			}
		}
		if id == "" || err != nil {
			return Info{}, nil, httpx.BadRequest("That show was not found.")
		}
		m, eps, err = t.Show(ctx, id)
	} else {
		id := ids["tvmaze"]
		for _, src := range []string{"tvdb", "imdb"} {
			if id == "" && ids[src] != "" {
				if id, err = s.maze().Find(ctx, src, ids[src]); err != nil {
					id = ""
				}
			}
		}
		if id == "" {
			if ids["tmdb"] != "" {
				return Info{}, nil, httpx.BadRequest("This show needs a free TMDB key. Add one under Settings, Downloads and imports.")
			}
			return Info{}, nil, httpx.BadRequest("That show was not found.")
		}
		m, eps, err = s.maze().Show(ctx, id, release.LanguageCode)
	}
	if err != nil {
		return Info{}, nil, err
	}
	i := toInfo(m)
	switch {
	case m.Type == "Talk Show" || m.Type == "News" || m.Type == "Panel Show" && len(eps) > 100:
		i.Series = "daily"
	case i.Language == "ja" && (m.Type == "Animation" || contains(m.Genres, "Animation") || contains(m.Genres, "Anime")):
		i.Series = "anime"
	}
	units := make([]Unit, 0, len(eps))
	abs := 0
	for _, e := range eps {
		u := Unit{Season: e.Season, Number: e.Number, Title: e.Title, Released: e.Released, Runtime: e.Runtime, Overview: e.Overview}
		if e.Season > 0 {
			abs++
			u.Absolute = abs
		}
		units = append(units, u)
	}
	return i, units, nil
}

func contains(l []string, w string) bool {
	for _, x := range l {
		if strings.EqualFold(x, w) {
			return true
		}
	}
	return false
}

func showQueries(t Title, units []Unit) []indexer.Query {
	var out []indexer.Query
	term := cleanTitle(t.Title)
	bySeason := map[int][]Unit{}
	var order []int
	for _, u := range units {
		if len(bySeason[u.Season]) == 0 {
			order = append(order, u.Season)
		}
		bySeason[u.Season] = append(bySeason[u.Season], u)
	}
	for _, n := range order {
		list := bySeason[n]
		if t.Series == "daily" && list[0].Released != "" {
			for _, u := range list[max(0, len(list)-10):] {
				if len(u.Released) == 10 {
					year, _ := strconv.Atoi(u.Released[:4])
					out = append(out, indexer.Query{Kind: "tvsearch", Term: term, IDs: t.IDs, Season: &year, Episode: u.Released[5:7] + "/" + u.Released[8:]})
				}
			}
			continue
		}
		if len(list) >= 3 {
			out = append(out, indexer.Query{Kind: "tvsearch", Term: term, IDs: t.IDs, Season: &n})
			if t.Series != "anime" {
				continue
			}
		}
		for i, u := range list {
			if t.Series == "anime" && u.Absolute > 0 && i < 10 {
				out = append(out, indexer.Query{Kind: "search", Term: term + " " + pad(u.Absolute, 2)})
			}
			if len(list) < 3 {
				out = append(out, indexer.Query{Kind: "tvsearch", Term: term, IDs: t.IDs, Season: &n, Episode: strconv.Itoa(u.Number)})
			}
		}
	}
	return out
}

func matchEpisodes(t Title, units []Unit, r release.Release) ([]Unit, string) {
	pick := func(ok func(u Unit) bool) []Unit {
		var out []Unit
		for _, u := range units {
			if ok(u) {
				out = append(out, u)
			}
		}
		return out
	}
	has := func(l []int, n int) bool {
		for _, x := range l {
			if x == n {
				return true
			}
		}
		return false
	}
	if r.Date != "" {
		if got := pick(func(u Unit) bool { return u.Released == r.Date }); len(got) > 0 {
			return got, ""
		}
		if len(r.Episodes) == 0 {
			return nil, "No episode aired on " + r.Date
		}
	}
	seasons := r.Seasons
	if len(r.Episodes) > 0 {
		if len(seasons) == 0 {
			seasons = []int{1}
		}
		got := pick(func(u Unit) bool { return u.Season == seasons[0] && has(r.Episodes, u.Number) })
		if len(got) == 0 {
			return nil, "There is no episode S" + pad(seasons[0], 2) + "E" + pad(r.Episodes[0], 2)
		}
		return got, ""
	}
	if len(r.Absolute) > 0 {
		if len(seasons) > 0 { // "Show S2 - 05"
			if got := pick(func(u Unit) bool { return u.Season == seasons[0] && has(r.Absolute, u.Number) }); len(got) > 0 {
				return got, ""
			}
		}
		if got := pick(func(u Unit) bool { return u.Absolute > 0 && has(r.Absolute, u.Absolute) }); len(got) > 0 {
			return got, ""
		}
		return nil, "There is no episode " + strconv.Itoa(r.Absolute[0])
	}
	if len(seasons) > 0 {
		got := pick(func(u Unit) bool { return has(seasons, u.Season) })
		if len(got) == 0 {
			return nil, "There is no season " + strconv.Itoa(seasons[0])
		}
		today := time.Now().Format(time.DateOnly)
		for _, u := range got {
			if u.Released == "" || u.Released > today {
				return nil, "The season is not finished, so it can't all be there"
			}
		}
		return got, ""
	}
	return nil, "The name has no episode number"
}
