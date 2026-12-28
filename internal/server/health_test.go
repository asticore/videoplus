package server_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/asticore/videoplus/internal/library"
)

// A library whose folder went missing shows a fix button, and the button's route scans again.
func TestHealthFixButtons(t *testing.T) {
	a, token := start(t)
	dir := filepath.Join(t.TempDir(), "movies")
	touch(t, dir, "Heat (1995).mkv")
	lib := a.addLibrary(token, "movies", dir)
	if err := os.Rename(dir, dir+"-away"); err != nil {
		t.Fatal(err)
	}
	lib = a.scanAgain(token, lib)
	if lib.LastError == "" {
		t.Fatalf("expected a scan error: %+v", lib)
	}

	var h struct {
		Problems []struct {
			Title, Explain, Button, Method, Route, Detail string
		}
	}
	a.do("GET", "/api/health", token, nil, 200, &h)
	var found bool
	for _, p := range h.Problems {
		if p.Title != "The last scan of movies had problems" {
			continue
		}
		found = true
		if p.Explain == "" || p.Detail == "" {
			t.Fatalf("no plain explanation or detail: %+v", p)
		}
		if p.Button != "Scan again" || p.Method != "POST" || p.Route != "/api/libraries/1/scan" {
			t.Fatalf("wrong fix button: %+v", p)
		}
		a.do(p.Method, p.Route, token, nil, 204, nil)
	}
	if !found {
		t.Fatalf("scan problem missing: %+v", h.Problems)
	}
}

// scanAgain asks for a scan of a library and waits until it finishes.
func (a *app) scanAgain(token string, lib library.Library) library.Library {
	a.t.Helper()
	a.do("POST", "/api/libraries/1/scan", token, nil, 204, nil)
	return a.waitScan(token, lib)
}
