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
}

type person struct {
	Name, Role, Character string
}

// details describes a movie or show.
type details struct {
	Title, Released, Overview, Rating, Poster, Backdrop string

	Year     int
	Genres   []string
	Studios  []string
	External map[string]string
	People   []person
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
)

// call does one request and decodes the answer. It waits when the provider says
// it is being asked too often.
func call(ctx context.Context, c *http.Client, req *http.Request, out any) error {
	for attempt := 0; ; attempt++ {
		r := req.Clone(ctx)
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return err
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
			return fmt.Errorf("could not reach %s: %w", req.URL.Host, err)
		}
		if res.StatusCode == http.StatusTooManyRequests && attempt < 4 {
			res.Body.Close()
			wait, _ := strconv.Atoi(res.Header.Get("Retry-After"))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(min(max(wait, 1), 30)) * time.Second):
			}
			continue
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
