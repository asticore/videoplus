package server_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/asticore/videoplus/internal/library"
)

func TestDuplicates(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	touch(t, dir, "Heat (1995).mp4")
	lib := a.addLibrary(token, "movies", dir)
	there := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	find := func() []library.Duplicates {
		var out []library.Duplicates
		a.do("GET", "/api/duplicates?identical=1", token, nil, 200, &out)
		return out
	}
	groups := find()
	if len(groups) != 1 || groups[0].Reason != "versions" || len(groups[0].Copies) != 2 {
		t.Fatalf("groups = %+v", groups)
	}
	keep, drop := groups[0].Copies[0], groups[0].Copies[1]

	// Keeping nothing is refused.
	a.do("POST", "/api/duplicates/remove", token, library.RemoveInput{Keep: keep.FileID, Remove: []int64{keep.FileID}}, 400, nil)
	a.do("POST", "/api/duplicates/remove", token, library.RemoveInput{Keep: keep.FileID, Remove: []int64{drop.FileID}}, 204, nil)
	if there(drop.Path) || !there(keep.Path) || len(find()) != 0 {
		t.Fatal("after removing")
	}
	a.do("POST", "/api/libraries/1/scan", token, nil, 204, nil)
	lib = a.waitScan(token, lib)
	var removed []library.Removed
	a.do("GET", "/api/duplicates/removed", token, nil, 200, &removed)
	if len(removed) != 1 || lib.Items != 1 {
		t.Fatal(removed, lib.Items)
	}
	a.do("POST", fmt.Sprintf("/api/duplicates/removed/%d/restore", drop.FileID), token, nil, 204, nil)
	if !there(drop.Path) || len(find()) != 1 {
		t.Fatal("after restoring")
	}
	a.do("POST", "/api/duplicates/remove", token, library.RemoveInput{Keep: keep.FileID, Remove: []int64{drop.FileID}}, 204, nil)
	a.do("DELETE", fmt.Sprintf("/api/duplicates/removed/%d", drop.FileID), token, nil, 204, nil)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}

func TestMergeSurvivesScan(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	touch(t, dir, "Heat Directors Cut (1995).mkv")
	lib := a.addLibrary(token, "movies", dir)
	if lib.Items != 2 {
		t.Fatal(lib.Items)
	}
	a.do("POST", "/api/duplicates/merge", token, library.MergeInput{Into: 1, From: []int64{2}}, 204, nil)
	a.do("POST", "/api/libraries/1/scan?full=1", token, nil, 204, nil)
	lib = a.waitScan(token, lib)
	var d library.ItemDetail
	a.do("GET", "/api/items/1", token, nil, 200, &d)
	if lib.Items != 1 || len(d.Files) != 2 {
		t.Fatal(lib.Items, len(d.Files))
	}
}
