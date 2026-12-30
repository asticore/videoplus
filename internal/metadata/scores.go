package metadata

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// Scores are what critics and viewers gave a title. Empty when unknown.
type Scores struct {
	RottenTomatoes string `json:"rottenTomatoes"` // such as 87%
	IMDb           string `json:"imdb"`           // such as 8.1
}

type scored struct {
	Scores
	at time.Time
}

// handleScores asks OMDb when someone opens a title, so nothing runs in the
// background. Answers are remembered for a day, as the free key has a daily limit.
func (s *service) handleScores(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx := r.Context()
	item, err := s.lib.Item(ctx, auth.From(ctx), id)
	if err != nil {
		return err
	}
	c, err := s.config(ctx)
	if err != nil {
		return err
	}
	if c.OMDbKey == "" || item.Type != "movie" && item.Type != "show" {
		return httpx.JSON(w, Scores{})
	}
	var imdb string
	q := url.Values{}
	if s.db.QueryRowContext(ctx, `SELECT value FROM item_external_ids WHERE item_id = ? AND source = 'imdb'`, id).Scan(&imdb) == nil {
		q.Set("i", imdb)
	} else {
		q.Set("t", item.Title)
		if item.Year > 0 {
			q.Set("y", strconv.Itoa(item.Year))
		}
		q.Set("type", map[string]string{"movie": "movie", "show": "series"}[item.Type])
	}
	key := q.Encode()
	if v, ok := s.scores.Load(key); ok && time.Since(v.(scored).at) < 24*time.Hour {
		return httpx.JSON(w, v.(scored).Scores)
	}
	q.Set("apikey", c.OMDbKey)
	req, err := http.NewRequestWithContext(ctx, "GET", s.omdbAPI+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return httpx.JSON(w, Scores{}) // a missing score is no reason to show an error
	}
	defer res.Body.Close()
	var in struct {
		IMDbRating string `json:"imdbRating"`
		Ratings    []struct{ Source, Value string }
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&in) != nil {
		return httpx.JSON(w, Scores{})
	}
	var out Scores
	if in.IMDbRating != "N/A" {
		out.IMDb = in.IMDbRating
	}
	for _, x := range in.Ratings {
		if x.Source == "Rotten Tomatoes" {
			out.RottenTomatoes = x.Value
		}
	}
	s.scores.Store(key, scored{out, time.Now()})
	return httpx.JSON(w, out)
}
