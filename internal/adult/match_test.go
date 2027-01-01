package adult

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/settings"
)

// A dated scene gets the details of the one scene its studio released that day.
func TestRunMatch(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "findStudio") {
			io.WriteString(w, `{"data":{"findStudio":{"id":"s1","name":"Sample Studio","images":[]}}}`)
			return
		}
		io.WriteString(w, `{"data":{"queryScenes":{"scenes":[{"id":"c1","title":"The Real Title","details":"About it.","release_date":"2024-03-15","performers":[{"performer":{"name":"Sample Person"}}]}]}}}`)
	}))
	defer fake.Close()
	s := &service{db: d, http: fake.Client()}
	if err := settings.Set(t.Context(), d, settingsKey, Settings{Endpoint: fake.URL, APIKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO libraries (id, name, kind, created_at) VALUES (1, 'A', 'adult', 0);
		INSERT INTO items (id, library_id, parent_id, type, key, title, sort_title, released, added_at) VALUES
			(1, 1, NULL, 'studio', 's', 'Sample Studio', 'sample studio', '', 0), (2, 1, 1, 'scene', 'a', 'some file', 'some file', '2024-03-15', 0), (3, 1, 1, 'scene', 'b', 'no date', 'no date', '', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := s.runMatch(t.Context(), nil, func(float64, string) {}); err != nil {
		t.Fatal(err)
	}
	var title, sort, overview, extra, other string
	if err := d.QueryRow(`SELECT title, sort_title, overview, extra, (SELECT title FROM items WHERE id = 3) FROM items WHERE id = 2`).Scan(&title, &sort, &overview, &extra, &other); err != nil {
		t.Fatal(err)
	}
	if title != "The Real Title" || sort != "real title" || overview != "About it." || !strings.Contains(extra, "Sample Person") || !strings.Contains(extra, `"c1"`) || other != "no date" {
		t.Errorf("got %q, %q, %q, %s, %q", title, sort, overview, extra, other)
	}
}
