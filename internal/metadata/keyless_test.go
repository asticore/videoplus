package metadata

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/module"
)

func TestOnly(t *testing.T) {
	found := []Candidate{
		{ID: "Q1", Title: "Heat", Year: 1986}, {ID: "Q2", Title: "Heat", Year: 1995},
		{ID: "Q3", Title: "Twins", Year: 2000}, {ID: "Q4", Title: "Twins", Year: 2000},
		{ID: "Q5", Title: "Star Trek: First Contact", Year: 1996},
	}
	for _, c := range []struct {
		tv   bool
		name string
		year int
		want string
	}{
		{false, "Heat", 1996, "Q2"}, {false, "Heat", 0, ""}, {false, "Heat", 2005, ""}, {false, "Twins", 2000, ""},
		{false, "Star Trek First Contact", 1996, "Q5"}, {true, "Heat", 0, ""}, {true, "Star Trek - First Contact", 0, "Q5"},
	} {
		got, ok := only(found, c.tv, c.name, c.year)
		if !ok {
			got.ID = ""
		}
		if got.ID != c.want {
			t.Errorf("%s %d: got %q, want %q", c.name, c.year, got.ID, c.want)
		}
	}
}

func TestKeyless(t *testing.T) {
	backoff = time.Millisecond
	t.Cleanup(func() { backoff = time.Second })
	ctx := context.Background()
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "test.db"), db.Source{Name: "metadata", FS: Module.Migrations})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	limited := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != agent {
			t.Errorf("user agent %q", r.UserAgent())
		}
		q := r.URL.Query()
		var a string
		switch {
		case r.URL.Path == "/wd" && q.Get("list") == "search":
			if limited++; limited == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			a = `{"query":{"search":[{"title":"Q83495"}]}}`
		case r.URL.Path == "/wd" && strings.Contains(q.Get("props"), "claims"):
			a = `{"entities":{"Q83495":{"id":"Q83495","labels":{"mul":{"value":"The Matrix"}},"claims":{
				"P577":[{"mainsnak":{"datavalue":{"value":{"time":"+1999-03-31T00:00:00Z"}}}}],
				"P345":[{"mainsnak":{"datavalue":{"value":"tt0133093"}}}],
				"P4947":[{"mainsnak":{"datavalue":{"value":"603"}}}],
				"P136":[{"mainsnak":{"datavalue":{"value":{"id":"Q471839"}}}}]},
				"sitelinks":{"enwiki":{"title":"The Matrix"}}}}}`
		case r.URL.Path == "/wd":
			a = `{"entities":{"Q471839":{"labels":{"en":{"value":"science fiction film"}}}}}`
		case r.URL.Path == "/wiki/en/page/summary/The_Matrix":
			a = `{"extract":"A hacker.","thumbnail":{"source":"` + srv.URL + `/p.jpg"}}`
		case r.URL.Path == "/p.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			a = "jpeg"
		case r.URL.Path == "/maze/search/shows":
			a = `[{"show":{"id":123,"name":"Lost","premiered":"2004-09-22"}}]`
		case r.URL.Path == "/maze/shows/123":
			a = `{"id":123,"name":"Lost","premiered":"2004-09-22","summary":"<p>A crash.</p>","genres":["Drama"],
				"_embedded":{"episodes":[{"season":1,"number":1,"name":"Pilot","summary":"<p>It begins.</p>","airdate":"2004-09-22"}]}}`
		default:
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(a))
	}))
	defer srv.Close()

	s, err := newService(module.Deps{DB: conn, Log: slog.Default(), Hub: events.NewHub(), Config: config.Config{DataDir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	s.tvmazeAPI, s.wikidataAPI, s.wikipediaAPI = srv.URL+"/maze", srv.URL+"/wd", srv.URL+"/wiki/{lang}"
	for _, q := range []string{
		`INSERT INTO libraries (id, name, kind, created_at) VALUES (1, 'Mixed', 'movies', 0)`,
		`INSERT INTO items (id, library_id, type, key, title, sort_title, year, available, added_at) VALUES
			(1, 1, 'movie', 'a', 'the matrix', 'matrix', 1999, 1, 0), (2, 1, 'show', 'b', 'Lost', 'lost', 0, 1, 0)`,
		`INSERT INTO items (id, library_id, parent_id, type, key, title, sort_title, season, number, available, added_at) VALUES
			(3, 1, 2, 'season', 'b/s1', 'Season 1', 'season 1', 1, NULL, 1, 0), (4, 1, 3, 'episode', 'b/s1/e1', 'Episode 1', 'episode 1', 1, 1, 1, 0)`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(matchPayload{LibraryID: 1})
	if err := s.runMatch(ctx, raw, func(float64, string) {}); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{
		`SELECT title || '|' || overview || '|' || released FROM items WHERE id = 1`:                                           "The Matrix|A hacker.|1999-03-31",
		`SELECT group_concat(source || '=' || value) FROM (SELECT * FROM item_external_ids WHERE item_id = 1 ORDER BY source)`: "imdb=tt0133093,tmdb=603,wikidata=Q83495",
		`SELECT value FROM item_tags WHERE item_id = 1 AND kind = 'genre'`:                                                     "Science fiction",
		`SELECT provider || ref FROM metadata_state WHERE item_id = 1`:                                                         "wikidataQ83495",
		`SELECT provider || ref FROM metadata_state WHERE item_id = 2`:                                                         "tvmaze123",
		`SELECT title || '|' || overview FROM items WHERE id = 4`:                                                              "Pilot|It begins.",
		`SELECT kind FROM item_images WHERE item_id = 1 AND kind = 'poster'`:                                                   "poster",
	} {
		var got string
		if err := conn.QueryRow(q).Scan(&got); err != nil || got != want {
			t.Errorf("%s: got %q %v, want %q", q, got, err, want)
		}
	}
}
