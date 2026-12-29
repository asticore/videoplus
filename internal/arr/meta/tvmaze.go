package meta

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

// TVmaze knows shows and needs no key.
type TVmaze struct {
	Base   string // https://api.tvmaze.com
	Client *http.Client
}

// ErrNoShow is returned for a show or id TVmaze does not have.
var ErrNoShow = errors.New("TVmaze does not know that show")

func (t *TVmaze) get(ctx context.Context, path string, out any) error {
	for try := 0; ; try++ {
		err := fetch.JSON(ctx, t.Client, "GET", t.Base+path, nil, out)
		switch s := fetch.Status(err); {
		case s == http.StatusTooManyRequests && try < 4: // 20 calls every 10 seconds
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try+1) * 3 * time.Second):
			}
			continue
		case s == http.StatusNotFound:
			return ErrNoShow
		case err != nil:
			return fmt.Errorf("TVmaze: %w", err)
		}
		return nil
	}
}

type mazeShow struct {
	ID        int      `json:"id"`
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Language  string   `json:"language"`
	Genres    []string `json:"genres"`
	Status    string   `json:"status"`
	Runtime   int      `json:"runtime"`
	Average   int      `json:"averageRuntime"`
	Premiered string   `json:"premiered"`
	Rating    struct {
		Average float64 `json:"average"`
	} `json:"rating"`
	Network *name `json:"network"`
	Web     *name `json:"webChannel"`
	IDs     struct {
		TVDB int    `json:"thetvdb"`
		IMDB string `json:"imdb"`
	} `json:"externals"`
	Image *struct {
		Medium   string `json:"medium"`
		Original string `json:"original"`
	} `json:"image"`
	Summary  string `json:"summary"`
	Embedded struct {
		Episodes []struct {
			Season   int    `json:"season"`
			Number   *int   `json:"number"`
			Name     string `json:"name"`
			Airdate  string `json:"airdate"`
			Runtime  int    `json:"runtime"`
			Summary  string `json:"summary"`
			Airstamp string `json:"airstamp"`
		} `json:"episodes"`
		Akas []name `json:"akas"`
	} `json:"_embedded"`
}

var tags = regexp.MustCompile(`<[^>]*>`)

func text(s string) string {
	return strings.TrimSpace(html.UnescapeString(tags.ReplaceAllString(s, "")))
}

func (s mazeShow) title(lang func(string) string) Title {
	t := Title{Title: s.Name, Overview: text(s.Summary), Released: s.Premiered, Year: year(s.Premiered), Genres: s.Genres, Score: s.Rating.Average, Runtime: s.Runtime,
		Type: s.Type, IDs: map[string]string{"tvmaze": strconv.Itoa(s.ID)}, Language: lang(s.Language), TV: true}
	if t.Runtime == 0 {
		t.Runtime = s.Average
	}
	if s.IDs.TVDB > 0 {
		t.IDs["tvdb"] = strconv.Itoa(s.IDs.TVDB)
	}
	if s.IDs.IMDB != "" {
		t.IDs["imdb"] = s.IDs.IMDB
	}
	if s.Network != nil {
		t.Network = s.Network.Name
	} else if s.Web != nil {
		t.Network = s.Web.Name
	}
	if s.Image != nil {
		t.Poster = s.Image.Original
	}
	switch s.Status {
	case "Ended":
		t.Status = "ended"
	case "Running", "To Be Determined":
		t.Status = "continuing"
	default:
		t.Status = "announced"
	}
	for _, a := range s.Embedded.Akas {
		t.Aliases = append(t.Aliases, a.Name)
	}
	return t
}

// Search finds shows by name.
func (t *TVmaze) Search(ctx context.Context, term string, lang func(string) string) ([]Title, error) {
	var res []struct {
		Show mazeShow `json:"show"`
	}
	if err := t.get(ctx, "/search/shows?q="+url.QueryEscape(term), &res); err != nil {
		return nil, err
	}
	out := []Title{}
	for _, r := range res {
		out = append(out, r.Show.title(lang))
	}
	return out, nil
}

// Find turns a TheTVDB or IMDb id into a TVmaze id.
func (t *TVmaze) Find(ctx context.Context, source, id string) (string, error) {
	if source == "tvdb" {
		source = "thetvdb"
	}
	var s mazeShow
	err := t.get(ctx, "/lookup/shows?"+source+"="+url.QueryEscape(id), &s)
	return strconv.Itoa(s.ID), err
}

// Show returns a show with its episodes. TVmaze has no numbers for specials,
// so those are left out.
func (t *TVmaze) Show(ctx context.Context, id string, lang func(string) string) (Title, []Episode, error) {
	var s mazeShow
	if err := t.get(ctx, "/shows/"+url.PathEscape(id)+"?embed[]=episodes&embed[]=akas", &s); err != nil {
		return Title{}, nil, err
	}
	var eps []Episode
	for _, e := range s.Embedded.Episodes {
		if e.Number != nil {
			eps = append(eps, Episode{e.Season, *e.Number, e.Runtime, e.Name, text(e.Summary), e.Airdate})
		}
	}
	return s.title(lang), eps, nil
}
