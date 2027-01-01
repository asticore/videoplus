package metadata

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

type tmdb struct {
	client    *http.Client
	base      string // API
	images    string
	key, lang string
}

func (t *tmdb) name() string { return "tmdb" }

func (t *tmdb) get(ctx context.Context, path string, q url.Values, out any) error {
	if q == nil {
		q = url.Values{}
	}
	q.Set("language", t.lang)
	token := len(t.key) > 40 // a read access token rather than a short API key
	if !token {
		q.Set("api_key", t.key)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", t.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	if token {
		req.Header.Set("Authorization", "Bearer "+t.key)
	}
	return call(ctx, t.client, req, out)
}

func (t *tmdb) image(size, p string) string {
	if p == "" {
		return ""
	}
	return t.images + "/" + size + p
}

type tmdbResult struct {
	ID            int    `json:"id"`
	Title         string `json:"title"`
	Name          string `json:"name"`
	OriginalTitle string `json:"original_title"`
	OriginalName  string `json:"original_name"`
	Released      string `json:"release_date"`
	FirstAired    string `json:"first_air_date"`
	Overview      string `json:"overview"`
	Poster        string `json:"poster_path"`
}

func kindPath(tv bool) string {
	if tv {
		return "tv"
	}
	return "movie"
}

func (t *tmdb) search(ctx context.Context, tv bool, title string, year int) ([]Candidate, error) {
	q := url.Values{"query": {title}}
	if year > 0 {
		key := "year"
		if tv {
			key = "first_air_date_year"
		}
		q.Set(key, strconv.Itoa(year))
	}
	var res struct {
		Results []tmdbResult `json:"results"`
	}
	if err := t.get(ctx, "/search/"+kindPath(tv), q, &res); err != nil {
		return nil, err
	}
	out := []Candidate{}
	for _, r := range res.Results {
		out = append(out, Candidate{Provider: "tmdb", ID: strconv.Itoa(r.ID), Title: r.Title + r.Name, Original: r.OriginalTitle + r.OriginalName,
			Year: yearOf(r.Released + r.FirstAired), Overview: r.Overview, Poster: t.image("w185", r.Poster)})
	}
	return out, nil
}

func (t *tmdb) find(ctx context.Context, tv bool, imdb string) (string, error) {
	var res struct {
		Movies []tmdbResult `json:"movie_results"`
		Shows  []tmdbResult `json:"tv_results"`
	}
	if err := t.get(ctx, "/find/"+url.PathEscape(imdb), url.Values{"external_source": {"imdb_id"}}, &res); err != nil {
		return "", err
	}
	list := res.Movies
	if tv {
		list = res.Shows
	}
	if len(list) == 0 {
		return "", nil
	}
	return strconv.Itoa(list[0].ID), nil
}

type named struct {
	Name string `json:"name"`
}

func (t *tmdb) details(ctx context.Context, tv bool, id string) (details, error) {
	var r struct {
		tmdbResult
		Tagline   string  `json:"tagline"`
		Backdrop  string  `json:"backdrop_path"`
		Genres    []named `json:"genres"`
		Companies []named `json:"production_companies"`
		Networks  []named `json:"networks"`
		Countries []named `json:"production_countries"`
		Creators  []named `json:"created_by"`
		IDs       struct {
			IMDB string `json:"imdb_id"`
			TVDB int    `json:"tvdb_id"`
		} `json:"external_ids"`
		Credits struct {
			Cast []struct {
				Name      string `json:"name"`
				Character string `json:"character"`
			} `json:"cast"`
			Crew []struct {
				Name string `json:"name"`
				Job  string `json:"job"`
			} `json:"crew"`
		} `json:"credits"`
		Releases struct {
			Results []struct {
				Country string `json:"iso_3166_1"`
				Dates   []struct {
					Certification string `json:"certification"`
				} `json:"release_dates"`
			} `json:"results"`
		} `json:"release_dates"`
		Ratings struct {
			Results []struct {
				Country string `json:"iso_3166_1"`
				Rating  string `json:"rating"`
			} `json:"results"`
		} `json:"content_ratings"`
	}
	more := "external_ids,credits,release_dates"
	if tv {
		more = "external_ids,credits,content_ratings"
	}
	if err := t.get(ctx, "/"+kindPath(tv)+"/"+url.PathEscape(id), url.Values{"append_to_response": {more}}, &r); err != nil {
		return details{}, err
	}
	released := r.Released + r.FirstAired
	d := details{Title: r.Title + r.Name, Released: released, Year: yearOf(released), Overview: r.Overview,
		Poster: t.image("w780", r.Poster), Backdrop: t.image("w1280", r.Backdrop), External: map[string]string{"tmdb": id}, Original: r.OriginalTitle + r.OriginalName, Tagline: r.Tagline}
	for _, c := range r.Countries {
		d.Countries = append(d.Countries, c.Name)
	}
	if r.IDs.IMDB != "" {
		d.External["imdb"] = r.IDs.IMDB
	}
	if r.IDs.TVDB > 0 {
		d.External["tvdb"] = strconv.Itoa(r.IDs.TVDB)
	}
	for _, g := range r.Genres {
		d.Genres = append(d.Genres, g.Name)
	}
	studios := r.Companies
	if tv {
		studios = r.Networks
	}
	for _, s := range studios {
		d.Studios = append(d.Studios, s.Name)
	}
	for _, c := range r.Creators {
		d.People = append(d.People, person{c.Name, "writer", ""})
	}
	for _, c := range r.Credits.Crew {
		role := map[string]string{"Director": "director", "Writer": "writer", "Screenplay": "writer", "Story": "writer", "Producer": "producer"}[c.Job]
		if role != "" {
			d.People = append(d.People, person{c.Name, role, ""})
		}
	}
	for _, c := range r.Credits.Cast[:min(len(r.Credits.Cast), 20)] {
		d.People = append(d.People, person{c.Name, "actor", c.Character})
	}
	ratings := map[string]string{}
	for _, c := range r.Releases.Results {
		for _, x := range c.Dates {
			if x.Certification != "" {
				ratings[c.Country] = x.Certification
			}
		}
	}
	for _, c := range r.Ratings.Results {
		ratings[c.Country] = c.Rating
	}
	if d.Rating = ratings[region(t.lang)]; d.Rating == "" {
		d.Rating = ratings["US"]
	}
	return d, nil
}

func (t *tmdb) episodes(ctx context.Context, id string, seasons []int) (show, error) {
	var head struct {
		Seasons []struct {
			Number int    `json:"season_number"`
			Aired  string `json:"air_date"`
		} `json:"seasons"`
	}
	out := show{posters: map[int]string{}}
	if err := t.get(ctx, "/tv/"+url.PathEscape(id), nil, &head); err != nil {
		return out, err
	}
	var want []int
	for _, s := range head.Seasons {
		for _, w := range seasons {
			// A year can fall in any season that had started by then.
			if (s.Number == w || w >= 1900 && yearOf(s.Aired) <= w) && !slices.Contains(want, s.Number) {
				want = append(want, s.Number)
			}
		}
	}
	for _, n := range want {
		var s struct {
			Poster   string `json:"poster_path"`
			Episodes []struct {
				Number   int    `json:"episode_number"`
				Name     string `json:"name"`
				Overview string `json:"overview"`
				Aired    string `json:"air_date"`
				Still    string `json:"still_path"`
			} `json:"episodes"`
		}
		err := t.get(ctx, fmt.Sprintf("/tv/%s/season/%d", url.PathEscape(id), n), nil, &s)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return out, err
		}
		out.posters[n] = t.image("w780", s.Poster)
		for _, e := range s.Episodes {
			out.episodes = append(out.episodes, episode{n, e.Number, e.Name, e.Overview, e.Aired, t.image("w780", e.Still)})
		}
	}
	return out, nil
}
