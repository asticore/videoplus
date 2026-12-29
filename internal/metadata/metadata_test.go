package metadata

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/settings"
)

func TestPick(t *testing.T) {
	found := []Candidate{{ID: "1", Title: "Heat Wave", Year: 1995}, {ID: "2", Title: "Heat", Year: 1986}, {ID: "3", Title: "Heat", Year: 1996}, {ID: "4", Title: "Heat", Year: 1995}}
	for _, c := range []struct {
		name string
		year int
		want string
	}{{"Heat", 1995, "4"}, {"Heat", 1997, "3"}, {"Heat", 0, "2"}, {"Heat", 2020, ""}, {"Hea", 1995, ""}} {
		if got, _ := pick(found, c.name, c.year); got.ID != c.want {
			t.Errorf("%s %d: got %q, want %q", c.name, c.year, got.ID, c.want)
		}
	}
	if normal("Fast & Furious") != normal("Fast and Furious") {
		t.Error("& should read as and")
	}
}

func fake(t *testing.T) *httptest.Server {
	answers := map[string]string{
		"/3/search/movie":                   `{"results":[{"id":603,"title":"The Matrix","release_date":"1999-03-30"}]}`,
		"/3/movie/603":                      `{"id":603,"title":"The Matrix","release_date":"1999-03-30","overview":"A hacker.","poster_path":"/p.jpg","genres":[{"name":"Action"}],"external_ids":{"imdb_id":"tt0133093"},"credits":{"cast":[{"name":"Keanu Reeves","character":"Neo"}],"crew":[]},"release_dates":{"results":[{"iso_3166_1":"US","release_dates":[{"certification":"R"}]}]}}`,
		"/3/search/tv":                      `{"results":[]}`,
		"/v4/login":                         `{"data":{"token":"t"}}`,
		"/v4/search":                        `{"data":[{"tvdb_id":"9","name":"Lost","year":"2004"}]}`,
		"/v4/series/9/extended":             `{"data":{"name":"Lost","firstAired":"2004-09-22","overview":"A crash.","characters":[]}}`,
		"/v4/series/9/episodes/default/eng": `{"data":{"episodes":[{"seasonNumber":1,"number":1,"name":"Pilot","overview":"It begins.","aired":"2004-09-22"}]},"links":{}}`,
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/img/w780/p.jpg" {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write([]byte("jpeg"))
			return
		}
		if a, ok := answers[r.URL.Path]; ok {
			w.Write([]byte(a))
			return
		}
		http.NotFound(w, r)
	}))
}

func TestMatchLibrary(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "test.db"), db.Source{Name: "metadata", FS: Module.Migrations})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	srv := fake(t)
	defer srv.Close()
	s, err := newService(module.Deps{DB: conn, Log: slog.Default(), Hub: events.NewHub(), Config: config.Config{DataDir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	s.tmdbAPI, s.tmdbImages, s.tvdbAPI = srv.URL+"/3", srv.URL+"/img", srv.URL+"/v4"
	s.tvmazeAPI, s.wikidataAPI, s.wikipediaAPI = srv.URL+"/maze", srv.URL+"/wd", srv.URL+"/wiki/{lang}"
	exec := func(q string) {
		t.Helper()
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO libraries (id, name, kind, created_at) VALUES (1, 'Mixed', 'movies', 0)`)
	media := filepath.Join(dir, "media")
	if err := os.MkdirAll(filepath.Join(media, "The Matrix"), 0o755); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(media, "The Matrix", "movie.nfo")
	if err := os.WriteFile(own, []byte("<movie/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO items (id, library_id, type, key, title, sort_title, year, available, added_at) VALUES
		(1, 1, 'movie', 'a', 'the matrix', 'matrix', 1999, 1, 0), (2, 1, 'show', 'b', 'Lost', 'lost', 0, 1, 0), (5, 1, 'movie', 'e', 'Home video', 'home video', 0, 1, 0)`)
	exec(`INSERT INTO items (id, library_id, parent_id, type, key, title, sort_title, season, number, available, added_at) VALUES
		(3, 1, 2, 'season', 'b/s1', 'Season 1', 'season 1', 1, NULL, 1, 0), (4, 1, 3, 'episode', 'b/s1/e1', 'Episode 1', 'episode 1', 1, 1, 1, 0)`)
	exec(`INSERT INTO files (id, library_id, node_id, root, rel, size, modified_at, added_at) VALUES (1, 1, 1, '` + media + `', 'The Matrix/m.mkv', 1, 0, 0)`)
	exec(`INSERT INTO item_files (item_id, file_id) VALUES (1, 1)`)
	if err := os.MkdirAll(filepath.Join(media, "Lost", "Season 1"), 0o755); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO files (id, library_id, node_id, root, rel, size, modified_at, added_at) VALUES (2, 1, 1, '` + media + `', 'Lost/Season 1/Lost S01E01.mkv', 1, 0, 0)`)
	exec(`INSERT INTO item_files (item_id, file_id) VALUES (4, 2)`)
	if err := settings.Set(ctx, conn, configKey, map[string]string{"tmdbKey": "k", "tvdbKey": "k"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(matchPayload{LibraryID: 1})
	for range 2 { // the second run has nothing to do
		if err := s.runMatch(ctx, raw, func(float64, string) {}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(q, want string) {
		t.Helper()
		var got string
		if err := conn.QueryRow(q).Scan(&got); err != nil || got != want {
			t.Errorf("%s: got %q %v, want %q", q, got, err, want)
		}
	}
	check(`SELECT title || '|' || overview || '|' || rating FROM items WHERE id = 1`, "The Matrix|A hacker.|R")
	check(`SELECT value FROM item_external_ids WHERE item_id = 1 AND source = 'imdb'`, "tt0133093")
	check(`SELECT character FROM item_people WHERE item_id = 1`, "Neo")
	check(`SELECT provider FROM metadata_state WHERE item_id = 2`, "tvdb")
	check(`SELECT title || '|' || overview FROM items WHERE id = 4`, "Pilot|It begins.")
	check(`SELECT status FROM metadata_state WHERE item_id = 5`, "unmatched")
	if raw, err := os.ReadFile(filepath.Join(s.images, "1-poster.jpg")); err != nil || string(raw) != "jpeg" {
		t.Errorf("poster: %q %v", raw, err)
	}
	if raw, err := os.ReadFile(filepath.Join(media, "The Matrix", "poster.jpg")); err != nil || string(raw) != "jpeg" {
		t.Errorf("poster in the media folder: %q %v", raw, err)
	}
	if raw, err := os.ReadFile(own); err != nil || string(raw) != "<movie/>" {
		t.Errorf("the user's own NFO changed: %q %v", raw, err)
	}
	for _, f := range []string{"Lost/tvshow.nfo", "Lost/Season 1/Lost S01E01.nfo"} {
		if raw, err := os.ReadFile(filepath.Join(media, filepath.FromSlash(f))); err != nil || !strings.Contains(string(raw), marker) {
			t.Errorf("%s: %q %v", f, raw, err)
		}
	}
}
