package server_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/watching"
)

func TestCleanupAndHistory(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	touch(t, dir, "Ronin (1998).mkv")
	lib := a.addLibrary(token, "movies", dir)
	a.do("PUT", "/api/items/1/progress", token, library.ProgressInput{Position: 60000, Length: 600000}, 204, nil)

	var list library.CleanupList
	a.do("GET", "/api/cleanup/files", token, nil, 200, &list)
	if list.Total != 2 || len(list.Files) != 2 {
		t.Fatalf("all = %+v", list)
	}
	a.do("GET", "/api/cleanup/files?show=never", token, nil, 200, &list)
	if list.Total != 1 || list.Files[0].Path != "Ronin (1998).mkv" {
		t.Fatalf("never = %+v", list)
	}
	never := list.Files[0].FileID
	a.do("GET", "/api/cleanup/files?show=watched", token, nil, 200, &list)
	if list.Total != 1 || len(list.Files[0].People) != 1 {
		t.Fatalf("watched = %+v", list)
	}
	a.do("GET", "/api/cleanup/files?idle=30", token, nil, 200, &list)
	if list.Total != 0 {
		t.Fatalf("idle = %+v", list)
	}

	// A stale choice removes nothing.
	a.do("POST", "/api/cleanup/remove", token, library.CleanupInput{Files: []int64{never, 999}}, 409, nil)
	a.do("POST", "/api/cleanup/remove", token, library.CleanupInput{Files: []int64{never, never}}, 204, nil)
	if _, err := os.Stat(filepath.Join(dir, "Ronin (1998).mkv")); err == nil {
		t.Fatal("still there")
	}
	var removed []library.Removed
	a.do("GET", "/api/duplicates/removed", token, nil, 200, &removed)
	if len(removed) != 1 || lib.Items != 2 {
		t.Fatal(removed, lib.Items)
	}

	var plays []watching.Play
	a.do("GET", "/api/watching/history?user=all", token, nil, 200, &plays)
	if len(plays) != 1 {
		t.Fatal(plays)
	}
	a.do("POST", "/api/users", token, auth.UserInput{Name: "kim", Email: "kim@example.com", Password: "correct horse battery", Role: "member"}, 201, nil)
	// Removing a watched file keeps its history.
	a.do("GET", "/api/cleanup/files?show=watched", token, nil, 200, &list)
	a.do("POST", "/api/cleanup/remove", token, library.CleanupInput{Files: []int64{list.Files[0].FileID}}, 204, nil)
	a.do("GET", "/api/watching/history?user=all", token, nil, 200, &plays)
	if len(plays) != 1 || plays[0].Title != "Heat" {
		t.Fatal("history after removing", plays)
	}
	var in struct{ Token string }
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "kim", Password: "correct horse battery"}, 200, &in)
	a.do("GET", "/api/watching/history?user=all", in.Token, nil, 403, nil)
	a.do("GET", "/api/cleanup/files", in.Token, nil, 403, nil)
}
