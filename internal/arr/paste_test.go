package arr_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/asticore/videoplus/internal/arr"
)

func TestPasteLink(t *testing.T) {
	w := newWorld(t)
	for _, bad := range []arr.PasteInput{
		{Link: "file:///etc/passwd", Category: "movies"},
		{File: []byte("hello"), Category: "movies"},
		{Link: w.web.URL + "/dl?name=x", Category: "music"},
	} {
		w.do("POST", "/api/arr/queue/paste", bad, 400, nil)
	}
	w.do("POST", "/api/arr/queue/paste", arr.PasteInput{Link: w.web.URL + "/dl?name=Film.2020", Category: "movies"}, 204, nil)
	var q arr.QueueView
	w.do("GET", "/api/arr/queue", nil, 200, &q)
	if len(q.Downloads) != 1 || q.Downloads[0].TitleID != 0 {
		t.Fatalf("queue = %+v", q.Downloads)
	}

	// Finished downloads are copied into the library, and the original stays.
	src := filepath.Join(w.dl, "Film.2020", "film.mkv")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	for _, x := range w.torrents {
		x.State, x.Left = "uploading", 0
	}
	w.mu.Unlock()
	w.until("the copy", func() bool {
		w.do("GET", "/api/arr/queue", nil, 200, &q)
		return len(q.Downloads) == 1 && q.Downloads[0].State == "completed"
	})
	for _, p := range []string{src, filepath.Join(w.movies, q.Downloads[0].Release.Name, "film.mkv")} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}
