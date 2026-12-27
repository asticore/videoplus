package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// tvdb talks to TheTVDB's version 4 API.
type tvdb struct {
	client       *http.Client
	base         string
	key, pin     string
	lang, region string
	token        string
}

func (t *tvdb) name() string { return "tvdb" }

// TheTVDB names languages with three letters.
var threeLetter = map[string]string{"en": "eng", "de": "deu", "fr": "fra", "es": "spa", "it": "ita", "nl": "nld", "pt": "por", "sv": "swe",
	"da": "dan", "no": "nor", "fi": "fin", "pl": "pol", "ru": "rus", "ja": "jpn", "ko": "kor", "zh": "zho"}

var countries = map[string]string{"US": "usa", "GB": "gbr", "AU": "aus", "CA": "can", "DE": "deu", "FR": "fra", "NZ": "nzl"}

func (t *tvdb) language() string {
	code, _, _ := strings.Cut(t.lang, "-")
	if l := threeLetter[code]; l != "" {
		return l
	}
	return "eng"
}

func (t *tvdb) login(ctx context.Context) error {
	if t.token != "" {
		return nil
	}
	body, err := json.Marshal(map[string]string{"apikey": t.key, "pin": t.pin})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", t.base+"/login", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	var res struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := call(ctx, t.client, req, &res); err != nil {
		return err
	}
	t.token = res.Data.Token
	return nil
}

func (t *tvdb) get(ctx context.Context, path string, out any) error {
	if err := t.login(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", t.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t.token)
	return call(ctx, t.client, req, out)
}

func tvKind(tv bool) string {
	if tv {
		return "series"
	}
	return "movie"
}

func (t *tvdb) search(ctx context.Context, tv bool, title string, year int) ([]Candidate, error) {
	q := url.Values{"query": {title}, "type": {tvKind(tv)}}
	if year > 0 {
		q.Set("year", strconv.Itoa(year))
	}
	var res struct {
		Data []struct {
			ID           string            `json:"tvdb_id"`
			Name         string            `json:"name"`
			Year         string            `json:"year"`
			Overview     string            `json:"overview"`
			Image        string            `json:"image_url"`
			Translations map[string]string `json:"translations"`
			Overviews    map[string]string `json:"overviews"`
		} `json:"data"`
	}
	if err := t.get(ctx, "/search?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	out := []Candidate{}
	for _, r := range res.Data {
		c := Candidate{Provider: "tvdb", ID: r.ID, Title: r.Name, Original: r.Name, Year: yearOf(r.Year), Overview: r.Overview, Poster: r.Image}
		if n := r.Translations[t.language()]; n != "" {
			c.Title = n
		}
		if o := r.Overviews[t.language()]; o != "" {
			c.Overview = o
		}
		out = append(out, c)
	}
	return out, nil
}

func (t *tvdb) find(ctx context.Context, tv bool, imdb string) (string, error) {
	type ref struct {
		ID int `json:"id"`
	}
	var res struct {
		Data []struct {
			Series *ref `json:"series"`
			Movie  *ref `json:"movie"`
		} `json:"data"`
	}
	if err := t.get(ctx, "/search/remoteid/"+url.PathEscape(imdb), &res); err != nil {
		return "", err
	}
	for _, r := range res.Data {
		x := r.Movie
		if tv {
			x = r.Series
		}
		if x != nil {
			return strconv.Itoa(x.ID), nil
		}
	}
	return "", nil
}

func (t *tvdb) details(ctx context.Context, tv bool, id string) (details, error) {
	path := "/movies/"
	if tv {
		path = "/series/"
	}
	var res struct {
		Data struct {
			Name         string  `json:"name"`
			Year         string  `json:"year"`
			Overview     string  `json:"overview"`
			Image        string  `json:"image"`
			FirstAired   string  `json:"firstAired"`
			Genres       []named `json:"genres"`
			Network      *named  `json:"originalNetwork"`
			FirstRelease struct {
				Date string `json:"date"`
			} `json:"first_release"`
			Artworks []struct {
				Type  int    `json:"type"`
				Image string `json:"image"`
			} `json:"artworks"`
			RemoteIDs []struct {
				ID     string `json:"id"`
				Source string `json:"sourceName"`
			} `json:"remoteIds"`
			Characters []struct {
				Name   string `json:"name"`
				Person string `json:"personName"`
				Type   string `json:"peopleType"`
			} `json:"characters"`
			Ratings []struct {
				Name    string `json:"name"`
				Country string `json:"country"`
			} `json:"contentRatings"`
			Translations struct {
				Names []struct {
					Language string `json:"language"`
					Name     string `json:"name"`
				} `json:"nameTranslations"`
				Overviews []struct {
					Language string `json:"language"`
					Overview string `json:"overview"`
				} `json:"overviewTranslations"`
			} `json:"translations"`
		} `json:"data"`
	}
	if err := t.get(ctx, path+url.PathEscape(id)+"/extended?meta=translations", &res); err != nil {
		return details{}, err
	}
	r := res.Data
	released := r.FirstAired + r.FirstRelease.Date
	d := details{Title: r.Name, Released: released, Year: yearOf(released), Overview: r.Overview, Poster: r.Image, External: map[string]string{"tvdb": id}}
	if d.Year == 0 {
		d.Year = yearOf(r.Year)
	}
	for _, n := range r.Translations.Names {
		if n.Language == t.language() && n.Name != "" {
			d.Title = n.Name
		}
	}
	for _, o := range r.Translations.Overviews {
		if o.Language == t.language() && o.Overview != "" {
			d.Overview = o.Overview
		}
	}
	backdrop := 15
	if tv {
		backdrop = 3
	}
	for _, a := range r.Artworks {
		if a.Type == backdrop && d.Backdrop == "" {
			d.Backdrop = a.Image
		}
	}
	for _, x := range r.RemoteIDs {
		if x.Source == "IMDB" {
			d.External["imdb"] = x.ID
		}
	}
	for _, g := range r.Genres {
		d.Genres = append(d.Genres, g.Name)
	}
	if r.Network != nil && r.Network.Name != "" {
		d.Studios = []string{r.Network.Name}
	}
	actors := 0
	for _, c := range r.Characters {
		switch {
		case c.Type == "Director":
			d.People = append(d.People, person{c.Person, "director", ""})
		case c.Type == "Actor" && actors < 20:
			actors++
			d.People = append(d.People, person{c.Person, "actor", c.Name})
		}
	}
	for _, c := range r.Ratings {
		if c.Country == countries[t.region] || c.Country == "usa" && d.Rating == "" {
			d.Rating = c.Name
		}
	}
	return d, nil
}

func (t *tvdb) episodes(ctx context.Context, id string, _ []int) (show, error) {
	out := show{posters: map[int]string{}}
	for page := 0; page < 40; page++ { // 500 episodes a page
		var res struct {
			Data struct {
				Episodes []struct {
					Season   int    `json:"seasonNumber"`
					Number   int    `json:"number"`
					Name     string `json:"name"`
					Overview string `json:"overview"`
					Aired    string `json:"aired"`
					Image    string `json:"image"`
				} `json:"episodes"`
			} `json:"data"`
			Links struct {
				Next string `json:"next"`
			} `json:"links"`
		}
		path := fmt.Sprintf("/series/%s/episodes/default/%s?page=%d", url.PathEscape(id), t.language(), page)
		if err := t.get(ctx, path, &res); err != nil {
			return out, err
		}
		for _, e := range res.Data.Episodes {
			out.episodes = append(out.episodes, episode{e.Season, e.Number, e.Name, e.Overview, e.Aired, e.Image})
		}
		if res.Links.Next == "" {
			break
		}
	}
	return out, nil
}
