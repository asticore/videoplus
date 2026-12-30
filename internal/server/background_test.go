package server_test

import (
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/settings"
)

func TestPausedScanWaitsAndCarriesOn(t *testing.T) {
	a, token := start(t)
	var b settings.Background
	a.do("GET", "/api/background", token, nil, 200, &b)
	if b.Auto || b.ScanPaused {
		t.Fatalf("background work must start off: %+v", b)
	}
	a.do("PUT", "/api/background", token, settings.Background{ScanPaused: true}, 200, nil)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	var lib library.Library
	a.do("POST", "/api/libraries", token, library.LibraryInput{Name: "movies", Kind: "movies", Folders: []library.Folder{{Path: dir}}}, 201, &lib)
	items := func() int {
		var all []library.Library
		a.do("GET", "/api/libraries", token, nil, 200, &all)
		for _, l := range all {
			if l.ID == lib.ID {
				return l.Items
			}
		}
		return 0
	}
	time.Sleep(time.Second)
	if n := items(); n != 0 {
		t.Fatalf("scanned while paused: %d", n)
	}
	a.do("PUT", "/api/background", token, settings.Background{}, 200, nil)
	for range 100 {
		if items() == 1 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the scan did not carry on after resuming")
}
