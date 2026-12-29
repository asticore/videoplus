package server_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/asticore/videoplus/internal/library"
)

func TestBrowseFilters(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	for name, nfo := range map[string]string{
		"Alien (1979)":  "<movie><genre>Horror</genre><mpaa>R</mpaa></movie>",
		"Brazil (1985)": "<movie><genre>Comedy</genre><mpaa>R</mpaa></movie>",
		"Clue (1985)":   "<movie><genre>Comedy</genre><mpaa>PG</mpaa></movie>",
		"Dredd (2012)":  "<movie><genre>Action</genre></movie>",
	} {
		touch(t, dir, name, name+".mkv")
		write(t, filepath.Join(dir, name, name+".nfo"), nfo)
	}
	films := a.addLibrary(token, "movies", dir)
	shows := t.TempDir()
	touch(t, shows, "Lost (2004)", "Season 1", "Lost S01E01.mkv")
	touch(t, shows, "Lost (2004)", "Season 1", "Lost S01E02.mkv")
	tv := a.addLibrary(token, "tv", shows)

	titles := func(query string) []string {
		t.Helper()
		var p library.Page
		a.do("GET", "/api/items?"+query, token, nil, 200, &p)
		out := []string{}
		for _, i := range p.Items {
			out = append(out, i.Title)
		}
		return out
	}
	lib := "library=" + itoa(films.ID)
	for query, want := range map[string][]string{
		"":                        {"Alien", "Brazil", "Clue", "Dredd"},
		"&genre=comedy":           {"Brazil", "Clue"},
		"&year=1979":              {"Alien"},
		"&decade=1980":            {"Brazil", "Clue"},
		"&rating=R":               {"Alien", "Brazil"},
		"&title=r":                {"Brazil", "Dredd"},
		"&genre=Comedy&rating=PG": {"Clue"},
		"&sort=title&order=desc":  {"Dredd", "Clue", "Brazil", "Alien"},
		"&sort=year":              {"Dredd", "Brazil", "Clue", "Alien"},
		"&sort=year&order=asc":    {"Alien", "Brazil", "Clue", "Dredd"},
		"&sort=rating":            {"Clue", "Alien", "Brazil", "Dredd"},
		"&watched=yes":            {},
		"&limit=2&offset=2":       {"Clue", "Dredd"},
	} {
		if got := titles(lib + query); !slices.Equal(got, want) {
			t.Errorf("%q = %v, want %v", query, got, want)
		}
	}

	var f library.Filters
	a.do("GET", "/api/items/filters?"+lib, token, nil, 200, &f)
	if want := []library.Count{{Value: "Action", Count: 1}, {Value: "Comedy", Count: 2}, {Value: "Horror", Count: 1}}; !slices.Equal(f.Genres, want) {
		t.Errorf("genres = %v", f.Genres)
	}
	if len(f.Years) != 3 || len(f.Ratings) != 2 || f.Ratings[0].Value != "PG" {
		t.Errorf("years %v, ratings %v", f.Years, f.Ratings)
	}

	// A show counts as watched once every episode is.
	show := "library=" + itoa(tv.ID)
	var p library.Page
	a.do("GET", "/api/items?"+show, token, nil, 200, &p)
	var d library.ItemDetail
	a.do("GET", "/api/items/"+itoa(p.Items[0].ID), token, nil, 200, &d)
	a.do("GET", "/api/items/"+itoa(d.Children[0].ID), token, nil, 200, &d)
	a.do("PUT", "/api/items/"+itoa(d.Children[0].ID)+"/watched", token, library.WatchedInput{Completed: true}, 204, nil)
	if got := titles(show + "&watched=no"); len(got) != 1 {
		t.Errorf("part watched show: %v", got)
	}
	a.do("PUT", "/api/items/"+itoa(p.Items[0].ID)+"/watched", token, library.WatchedInput{Completed: true}, 204, nil)
	if got := titles(show + "&watched=yes"); len(got) != 1 {
		t.Errorf("watched show: %v", got)
	}

	var h library.Home
	a.do("GET", "/api/home", token, nil, 200, &h)
	if len(h.Libraries) != 2 || len(h.Genres) != 1 || h.Genres[0].Genre != "Comedy" {
		t.Errorf("home rows: %+v %+v", h.Libraries, h.Genres)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
