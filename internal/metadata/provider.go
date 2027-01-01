package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Candidate is one search result.
type Candidate struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Original string `json:"originalTitle"`
	Year     int    `json:"year"`
	Overview string `json:"overview"`
	Poster   string `json:"poster"` // address at the provider

	// For sources that need a closer look before a result is taken.
	aliases []string
	years   []int
}

type person struct {
	Name, Role, Character string
}

// details describes a movie or show.
type details struct {
	Title, Released, Overview, Rating, Poster, Backdrop string
	Original, Tagline                                   string

	Year      int
	Genres    []string
	Studios   []string
	Countries []string
	External  map[string]string
	People    []person
}

type episode struct {
	Season, Number                   int
	Title, Overview, Released, Still string
}

type show struct {
	episodes []episode
	posters  map[int]string // by season
}

type provider interface {
	name() string
	search(ctx context.Context, tv bool, title string, year int) ([]Candidate, error)
	// find returns the provider's id for an IMDb id, or "".
	find(ctx context.Context, tv bool, imdb string) (string, error)
	details(ctx context.Context, tv bool, id string) (details, error)
	// episodes returns the episodes of the wanted seasons. A season of 1900 or
	// later means a year, for shows filed by air date.
	episodes(ctx context.Context, id string, seasons []int) (show, error)
}

var (
	errNotFound = errors.New("the provider does not know that title")
	errKey      = errors.New("the provider did not accept the key. Check it in Settings, Metadata")
	errBusy     = errors.New("the service is being asked too often. Lookups carry on later")
)

// backoff is the unit of waiting when asked to slow down. Tests shorten it.
var backoff = time.Second

// send does a request, waiting and trying again when the service says it is
// being asked too often or is briefly down.
func send(ctx context.Context, c *http.Client, req *http.Request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		r := req.Clone(ctx)
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			r.Body = body
		}
		res, err := c.Do(r)
		if err != nil {
			// The address can hold a key, so it must not reach the log.
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err
			}
			return nil, fmt.Errorf("could not reach %s: %w", req.URL.Host, err)
		}
		if res.StatusCode != http.StatusTooManyRequests && res.StatusCode != http.StatusServiceUnavailable {
			return res, nil
		}
		res.Body.Close()
		if attempt >= 4 {
			return nil, errBusy
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(retryAfterHeader(res, attempt)):
		}
	}
}

// call does one request and decodes the answer.
func call(ctx context.Context, c *http.Client, req *http.Request, out any) error {
	res, err := send(ctx, c, req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return errKey
	case res.StatusCode == http.StatusNotFound:
		return errNotFound
	case res.StatusCode >= 300:
		return fmt.Errorf("%s answered %d", req.URL.Host, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 20<<20)).Decode(out)
}

func yearOf(date string) int {
	if len(date) < 4 {
		return 0
	}
	y, _ := strconv.Atoi(date[:4])
	return y
}

// region is the country part of a language such as en-GB.
func region(lang string) string {
	if _, r, ok := strings.Cut(lang, "-"); ok {
		return strings.ToUpper(r)
	}
	return "US"
}
