package server_test

import (
	"testing"

	"github.com/asticore/videoplus/internal/library"
)

func TestRemoveFromContinueWatching(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	a.addLibrary(token, "movies", dir)
	a.do("PUT", "/api/items/1/progress", token, library.ProgressInput{Position: 60000, Length: 600000}, 204, nil)
	var home library.Home
	a.do("GET", "/api/home", token, nil, 200, &home)
	if len(home.Continue) != 1 {
		t.Fatalf("continue = %+v", home.Continue)
	}
	a.do("DELETE", "/api/items/1/progress", token, nil, 204, nil)
	a.do("GET", "/api/home", token, nil, 200, &home)
	if len(home.Continue) != 0 {
		t.Fatalf("still there: %+v", home.Continue)
	}
}
