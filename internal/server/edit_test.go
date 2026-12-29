package server_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/library"
)

func (a *app) rescan(token string, l library.Library) library.Library {
	a.t.Helper()
	time.Sleep(2 * time.Millisecond) // the new scan needs a later time
	a.do("POST", fmt.Sprintf("/api/libraries/%d/scan?full=1", l.ID), token, nil, 204, nil)
	return a.waitScan(token, l)
}

func TestHandEditSurvivesRescan(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	touch(t, dir, "Heat (1995).nfo")
	nfo := `<movie><title>From NFO</title><plot>NFO plot</plot><year>1995</year><genre>Crime</genre></movie>`
	if err := os.WriteFile(filepath.Join(dir, "Heat (1995).nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}
	l := a.addLibrary(token, "movies", dir)
	var p library.Page
	a.do("GET", "/api/items", token, nil, 200, &p)
	url := fmt.Sprintf("/api/items/%d", p.Items[0].ID)

	in := library.DetailsInput{Title: "My Title", Year: 1996, Overview: "Mine", Genres: []string{"Heist"}, Tags: []string{"fav"}, Collections: []string{"Mann"}}
	a.do("PUT", url+"/details", token, in, 204, nil)
	// A second edit of a locked field must stick too.
	in.Title = "My Other Title"
	a.do("PUT", url+"/details", token, in, 204, nil)
	a.rescan(token, l)

	var d library.ItemDetail
	a.do("GET", url, token, nil, 200, &d)
	if d.Title != "My Other Title" || d.Year != 1996 || d.Overview != "Mine" || !slices.Equal(d.Genres, []string{"Heist"}) ||
		!slices.Equal(d.Tags, []string{"fav"}) || !slices.Equal(d.Collections, []string{"Mann"}) {
		t.Fatalf("after rescan = %+v", d)
	}
	a.do("GET", "/api/items?collection=mann", token, nil, 200, &p)
	if p.Total != 1 {
		t.Fatalf("collection = %+v", p)
	}
}

func TestRenameKeepsHistory(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	touch(t, dir, "Heat (1995).en.srt")
	touch(t, dir, "Other (2000).mkv")
	l := a.addLibrary(token, "movies", dir)
	var p library.Page
	a.do("GET", "/api/items?search=heat", token, nil, 200, &p)
	url := fmt.Sprintf("/api/items/%d", p.Items[0].ID)
	a.do("PUT", url+"/progress", token, library.ProgressInput{Position: 30, Length: 100}, 204, nil)
	var files []library.TitleFile
	a.do("GET", url+"/files", token, nil, 200, &files)

	rename := func(to string, apply bool) library.RenamePlan {
		t.Helper()
		var plans []library.RenamePlan
		a.do("POST", "/api/files/rename", token, library.RenameInput{Files: []library.RenameRow{{ID: files[0].ID, To: to}}, Apply: apply}, 200, &plans)
		return plans[0]
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "way-out")); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"Other (2000).mkv", "../gone.mkv", "/tmp/gone.mkv", "way-out/a.mkv", "way-out/b/a.mkv", ".hidden.mkv", "Heat.avi"} {
		if got := rename(to, true); got.Problem == "" || got.Done {
			t.Fatalf("rename to %q was allowed: %+v", to, got)
		}
	}
	const to = "Films/Something Else.mkv"
	if got := rename(to, false); got.Problem != "" || got.Done || len(got.Sidecars) != 1 {
		t.Fatalf("preview = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "Heat (1995).mkv")); err != nil {
		t.Fatal("a preview moved the file")
	}
	if got := rename(to, true); !got.Done {
		t.Fatalf("rename = %+v", got)
	}
	for _, name := range []string{"Films/Something Else.mkv", "Films/Something Else.en.srt", "Other (2000).mkv"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	a.rescan(token, l)
	var d library.ItemDetail
	a.do("GET", url, token, nil, 200, &d)
	if d.Position != 30 || len(d.Files) != 1 || d.Files[0].Name != "Something Else.mkv" {
		t.Fatalf("after rescan = %+v", d)
	}
	a.do("GET", "/api/items", token, nil, 200, &p)
	if p.Total != 2 {
		t.Fatalf("items = %+v", p)
	}
}
