// Package meta reads movie and show details from TMDB and TVmaze.
package meta

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

// Title is a movie or show as a source describes it.
type Title struct {
	Title, Original, Overview, Status, Poster, Backdrop, Rating, Language, Network, Released string

	Year                      int
	IDs                       map[string]string
	Aliases, Genres           []string
	Score                     float64
	Runtime                   int
	Cinema, Digital, Physical string
	Set, SetID                string
	Type                      string // Scripted, Talk Show, Animation
	TV                        bool
}

// Episode is one episode of a show.
type Episode struct {
	Season, Number, Runtime   int
	Title, Overview, Released string
}

// TMDB needs a key that anyone can get for free.
type TMDB struct {
	Base   string // https://api.themoviedb.org/3
	Images string // https://image.tmdb.org/t/p
	Key    string
	Region string // US
	Client *http.Client
}

func (t *TMDB) get(ctx context.Context, path string, q url.Values, out any) error {
	if q == nil {
		q = url.Values{}
	}
	var header []string
	if len(t.Key) > 40 { // a read access token
		header = []string{"Authorization", "Bearer " + t.Key}
	} else {
		q.Set("api_key", t.Key)
	}
	for try := 0; ; try++ {
		err := fetch.JSON(ctx, t.Client, "GET", t.Base+path+"?"+q.Encode(), nil, out, header...)
		if s := fetch.Status(err); s == http.StatusTooManyRequests && try < 3 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try+1) * time.Second):
			}
			continue
		} else if s == http.StatusUnauthorized {
			return fmt.Errorf("TMDB did not accept the key. Check it in the settings")
		} else if s == http.StatusNotFound {
			return fmt.Errorf("TMDB does not know that title")
		}
		if err != nil {
			return fmt.Errorf("TMDB: %w", err)
		}
		return nil
	}
}

func (t *TMDB) image(size, p string) string {
	if p == "" {
		return ""
	}
	return t.Images + "/" + size + p
}

type tmdbItem struct {
	ID            int      `json:"id"`
	MediaType     string   `json:"media_type"`
	Title         string   `json:"title"`
	Name          string   `json:"name"`
	OriginalTitle string   `json:"original_title"`
	OriginalName  string   `json:"original_name"`
	Language      string   `json:"original_language"`
	Overview      string   `json:"overview"`
	Released      string   `json:"release_date"`
	FirstAired    string   `json:"first_air_date"`
	Poster        string   `json:"poster_path"`
	Backdrop      string   `json:"backdrop_path"`
	Score         float64  `json:"vote_average"`
	Origin        []string `json:"origin_country"`
}

func year(date string) int {
	if len(date) < 4 {
		return 0
	}
	n, _ := strconv.Atoi(date[:4])
	return n
}

func (t *TMDB) title(i tmdbItem, tv bool) Title {
	date := i.Released + i.FirstAired
	return Title{Title: i.Title + i.Name, Original: i.OriginalTitle + i.OriginalName, Overview: i.Overview, Language: i.Language, Released: date, Year: year(date), Score: i.Score,
		Poster: t.image("w500", i.Poster), Backdrop: t.image("w1280", i.Backdrop), IDs: map[string]string{"tmdb": strconv.Itoa(i.ID)}, TV: tv}
}

func path(tv bool) string {
	if tv {
		return "/tv"
	}
	return "/movie"
}

// List reads one page of any TMDB list, such as /trending/all/week.
func (t *TMDB) List(ctx context.Context, address string, q url.Values, tv bool) ([]Title, int, error) {
	var res struct {
		Results []tmdbItem `json:"results"`
		Items   []tmdbItem `json:"items"`
		Parts   []tmdbItem `json:"parts"`
		Pages   int        `json:"total_pages"`
	}
	if err := t.get(ctx, address, q, &res); err != nil {
		return nil, 0, err
	}
	out := []Title{}
	for _, i := range slices.Concat(res.Results, res.Items, res.Parts) {
		switch i.MediaType {
		case "person":
			continue
		case "tv":
			tv = true
		case "movie":
			tv = false
		}
		out = append(out, t.title(i, tv))
	}
	return out, max(1, res.Pages), nil
}

// Search finds titles by name.
func (t *TMDB) Search(ctx context.Context, tv bool, term string, y int) ([]Title, error) {
	q := url.Values{"query": {term}}
	if y > 0 {
		if tv {
			q.Set("first_air_date_year", strconv.Itoa(y))
		} else {
			q.Set("year", strconv.Itoa(y))
		}
	}
	out, _, err := t.List(ctx, "/search"+path(tv), q, tv)
	return out, err
}

// Find turns an id of another site into a TMDB id. source is imdb or tvdb.
func (t *TMDB) Find(ctx context.Context, tv bool, source, id string) (string, error) {
	var res struct {
		Movies []tmdbItem `json:"movie_results"`
		Shows  []tmdbItem `json:"tv_results"`
	}
	if err := t.get(ctx, "/find/"+url.PathEscape(id), url.Values{"external_source": {source + "_id"}}, &res); err != nil {
		return "", err
	}
	l := res.Movies
	if tv {
		l = res.Shows
	}
	if len(l) == 0 {
		return "", fmt.Errorf("TMDB does not know that title")
	}
	return strconv.Itoa(l[0].ID), nil
}

type name struct {
	Name string `json:"name"`
}

type tmdbFull struct {
	tmdbItem
	IMDB     string `json:"imdb_id"`
	Status   string `json:"status"`
	Type     string `json:"type"`
	Runtime  int    `json:"runtime"`
	Runtimes []int  `json:"episode_run_time"`
	Genres   []name `json:"genres"`
	Studios  []name `json:"production_companies"`
	Networks []name `json:"networks"`
	Set      *struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"belongs_to_collection"`
	IDs struct {
		IMDB string `json:"imdb_id"`
		TVDB int    `json:"tvdb_id"`
	} `json:"external_ids"`
	Alt struct {
		Titles  []struct{ Title, ISO string } `json:"titles"`
		Results []struct{ Title, ISO string } `json:"results"`
	} `json:"alternative_titles"`
	Dates struct {
		Results []struct {
			Country string `json:"iso_3166_1"`
			Dates   []struct {
				Rating string `json:"certification"`
				Date   string `json:"release_date"`
				Type   int    `json:"type"`
			} `json:"release_dates"`
		} `json:"results"`
	} `json:"release_dates"`
	Ratings struct {
		Results []struct {
			Country string `json:"iso_3166_1"`
			Rating  string `json:"rating"`
		} `json:"results"`
	} `json:"content_ratings"`
	Seasons []struct {
		Number int `json:"season_number"`
	} `json:"seasons"`
}

func (t *TMDB) full(r tmdbFull, tv bool) Title {
	x := t.title(r.tmdbItem, tv)
	x.Runtime, x.Type = r.Runtime, r.Type
	if len(r.Runtimes) > 0 {
		x.Runtime = r.Runtimes[0]
	}
	if id := r.IMDB + r.IDs.IMDB; strings.HasPrefix(id, "tt") {
		x.IDs["imdb"] = "tt" + strings.Split(id, "tt")[1]
	}
	if r.IDs.TVDB > 0 {
		x.IDs["tvdb"] = strconv.Itoa(r.IDs.TVDB)
	}
	for _, g := range r.Genres {
		x.Genres = append(x.Genres, g.Name)
	}
	if n := append(r.Networks, r.Studios...); len(n) > 0 {
		x.Network = n[0].Name
	}
	for _, a := range append(r.Alt.Titles, r.Alt.Results...) {
		if a.Title != "" && !slices.Contains(x.Aliases, a.Title) {
			x.Aliases = append(x.Aliases, a.Title)
		}
	}
	if r.Set != nil {
		x.Set, x.SetID = r.Set.Name, strconv.Itoa(r.Set.ID)
	}
	region := t.Region
	if region == "" {
		region = "US"
	}
	earliest := func(p *string, d string) {
		if len(d) >= 10 && (*p == "" || d[:10] < *p) {
			*p = d[:10]
		}
	}
	for _, own := range []bool{true, false} { // the own country's dates count first
		for _, c := range r.Dates.Results {
			if (c.Country == region) != own {
				continue
			}
			for _, d := range c.Dates {
				if own || x.Rating == "" && c.Country == "US" {
					if d.Rating != "" {
						x.Rating = d.Rating
					}
				}
				switch d.Type {
				case 2, 3:
					earliest(&x.Cinema, d.Date)
				case 4, 6:
					earliest(&x.Digital, d.Date)
				case 5:
					earliest(&x.Physical, d.Date)
				}
			}
		}
		if own && x.Cinema != "" && x.Digital != "" && x.Physical != "" {
			break
		}
	}
	for _, c := range r.Ratings.Results {
		if c.Country == region || x.Rating == "" && c.Country == "US" {
			x.Rating = c.Rating
		}
	}
	switch r.Status {
	case "Ended", "Canceled":
		x.Status = "ended"
	case "Released":
		x.Status = "released"
	case "Returning Series", "In Production", "Pilot":
		x.Status = "continuing"
	default:
		x.Status = "announced"
	}
	return x
}

// Movie returns everything about a movie.
// Brief reads what decides who may see a title, with one call: its age rating
// and genres.
func (t *TMDB) Brief(ctx context.Context, tv bool, id string) (Title, error) {
	var r tmdbFull
	at, more := "/movie/", "release_dates"
	if tv {
		at, more = "/tv/", "content_ratings"
	}
	err := t.get(ctx, at+url.PathEscape(id), url.Values{"append_to_response": {more}}, &r)
	if err != nil {
		return Title{}, err
	}
	return t.full(r, tv), nil
}

func (t *TMDB) Movie(ctx context.Context, id string) (Title, error) {
	var r tmdbFull
	err := t.get(ctx, "/movie/"+url.PathEscape(id), url.Values{"append_to_response": {"external_ids,alternative_titles,release_dates"}}, &r)
	return t.full(r, false), err
}

// Show returns a show with every episode.
func (t *TMDB) Show(ctx context.Context, id string) (Title, []Episode, error) {
	var r tmdbFull
	at := "/tv/" + url.PathEscape(id)
	if err := t.get(ctx, at, url.Values{"append_to_response": {"external_ids,alternative_titles,content_ratings"}}, &r); err != nil {
		return Title{}, nil, err
	}
	var eps []Episode
	for chunk := range slices.Chunk(r.Seasons, 20) { // the most one request may add
		var names []string
		for _, s := range chunk {
			names = append(names, fmt.Sprintf("season/%d", s.Number))
		}
		var res map[string]any
		if err := t.get(ctx, at, url.Values{"append_to_response": {strings.Join(names, ",")}}, &res); err != nil {
			return Title{}, nil, err
		}
		for _, n := range names {
			season, _ := res[n].(map[string]any)
			list, _ := season["episodes"].([]any)
			for _, e := range list {
				m, _ := e.(map[string]any)
				num := func(k string) int { f, _ := m[k].(float64); return int(f) }
				str := func(k string) string { s, _ := m[k].(string); return s }
				eps = append(eps, Episode{Season: num("season_number"), Number: num("episode_number"), Runtime: num("runtime"), Title: str("name"), Overview: str("overview"), Released: str("air_date")})
			}
		}
	}
	return t.full(r, true), eps, nil
}
