package books

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/asticore/videoplus/internal/arr"
)

func TestBookReleases(t *testing.T) {
	unit := func(title string) arr.Unit {
		return arr.Unit{Title: title, Extra: map[string]string{"author": "Frank Herbert"}}
	}
	units := []arr.Unit{unit("Dune"), unit("Dune Messiah")}
	for _, c := range []struct{ name, book, quality string }{
		{"Frank Herbert - Dune (1965) [EPUB]", "Dune", "EPUB"},
		{"Frank.Herbert.Dune.Messiah.1969.RETAIL.EPUB.eBook-GRP", "Dune Messiah", "EPUB"},
		{"Frank Herbert - Dune Chronicles 02 - Dune Messiah - mobi", "Dune Messiah", "Unreadable"},
		{"Frank Herbert - Children of Dune", "", "Unknown"},
	} {
		r := parseBook(c.name, bookQualities)
		got, _ := match(arr.Title{}, units, r)
		title := ""
		if len(got) > 0 {
			title = got[0].Title
		}
		if title != c.book || r.Quality.Name != c.quality || !slices.Contains(r.Titles, "Frank Herbert") {
			t.Errorf("%s: book %q, quality %q, titles %v", c.name, title, r.Quality.Name, r.Titles)
		}
	}
}

func TestBookSources(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/authors/OL1A.json":
			io.WriteString(w, `{"name":"Frank Herbert"}`)
		case "/search.json":
			io.WriteString(w, `{"docs":[{"title":"Dune","first_publish_year":1965},{"title":"DUNE","first_publish_year":1970}]}`)
		case "/volumes":
			io.WriteString(w, `{"items":[{"volumeInfo":{"title":"Dune","authors":["Frank Herbert"],"publishedDate":"1965-08"}}]}`)
		case "/sparql":
			io.WriteString(w, `{"results":{"bindings":[{"s":{"value":"http://www.wikidata.org/entity/Q1"},"sLabel":{"value":"Dune series"},"wLabel":{"value":"Dune"},"aLabel":{"value":"Frank Herbert"},"date":{"value":"1965-08-01T00:00:00Z"}}]}}`)
		default:
			http.Error(w, "down", 500)
		}
	}))
	defer srv.Close()
	openLibrary, googleBooks, wikidata = srv.URL, srv.URL, srv.URL+"/sparql"
	for _, c := range []struct{ source, id, released string }{
		{"openlibrary", "OL1A", "1965-01-01"}, {"googlebooks", "Frank Herbert", "1965-08-01"}, {"wikidata", "Q1", "1965-08-01"},
	} {
		info, units, err := fetch(context.Background(), nil, map[string]string{c.source: c.id})
		if err != nil || len(units) != 1 || units[0].Released != c.released || units[0].Season != 1 || units[0].Number == 0 {
			t.Error(c.source, info, units, err)
		}
	}
	// One source being down does not stop a search.
	got, err := lookup(context.Background(), nil, "Frank Herbert")
	if err != nil || len(got) != 2 {
		t.Error(got, err)
	}
}

func TestOwnedAndDownloaded(t *testing.T) {
	units := []arr.Unit{{Title: "Dune"}, {Title: "Dune Messiah"}}
	if u := adopt(units, arr.Item{Title: "dune messiah"}); u == nil || u.Title != "Dune Messiah" {
		t.Fatal(u)
	}
	bad := filepath.Join(t.TempDir(), "x.epub")
	if err := os.WriteFile(bad, []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readBook(context.Background(), nil, bad); err == nil {
		t.Error("a damaged book passed")
	}
	look, err := readAudio(context.Background(), nil, filepath.Join("Book", "CD2", "01.mp3"))
	if err != nil || look.Quality != "MP3" || look.Tokens["part"] != "CD2 01" {
		t.Fatal(look, err)
	}
}
