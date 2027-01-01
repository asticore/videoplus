package server_test

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/watching"
)

func rules(list ...string) string {
	var out []string
	for _, l := range list {
		p := strings.SplitN(l, "|", 3)
		out = append(out, fmt.Sprintf(`{"field":%q,"op":%q,"value":%q}`, p[0], p[1], p[2]))
	}
	return url.QueryEscape(`{"rules":[` + strings.Join(out, ",") + `]}`)
}

func titles(p library.Page) string {
	var out []string
	for _, i := range p.Items {
		out = append(out, i.Title)
	}
	return strings.Join(out, ",")
}

func TestFilters(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	touch(t, dir, "Alien (1979).mkv")
	touch(t, dir, "Aliens (1986).mkv")
	touch(t, dir, "one/Ran (1985).mkv")
	touch(t, dir, "two/Ran (1985) 4K.mkv")
	l := a.addLibrary(token, "movies", dir)
	var all library.Page
	a.do("GET", "/api/items?sort=title", token, nil, 200, &all)
	id := map[string]int64{}
	for _, i := range all.Items {
		id[i.Title] = i.ID
	}
	a.do("POST", "/api/items/edit", token, library.ManyEdits{IDs: []int64{id["Alien"], id["Aliens"]}, Add: library.TagChange{Genres: []string{"Horror", "Space"}, Collections: []string{"Xeno"}}}, 200, nil)
	a.do("POST", "/api/items/edit", token, library.ManyEdits{IDs: []int64{id["Aliens"]}, Remove: library.TagChange{Genres: []string{"horror"}}}, 200, nil)
	a.do("POST", "/api/items/watched", token, library.ManyWatched{IDs: []int64{id["Alien"], id["Heat"]}, Completed: true}, 204, nil)

	get := func(query string) library.Page {
		t.Helper()
		var p library.Page
		a.do("GET", "/api/items?library="+fmt.Sprint(l.ID)+"&"+query, token, nil, 200, &p)
		return p
	}
	for query, want := range map[string]string{
		"sort=year&order=asc&rules=" + rules("genre|is|space"):           "Alien,Aliens",
		"rules=" + rules("genre|is|Horror"):                              "Alien",
		"rules=" + rules("genre|is|Space", "genre|not_is|Horror"):        "Aliens",
		"rules=" + rules("collection|is|Xeno", "unwatched|is|yes"):       "Aliens",
		"rules=" + rules("title|begins|ali", "year|less|1980"):           "Alien",
		"rules=" + rules("decade|is|1990s"):                              "Heat",
		"rules=" + rules("duplicate|is|yes"):                             "Ran",
		"sort=title&rules=" + rules("unwatched|is|no"):                   "Alien,Heat",
		"sort=title&rules=" + rules("file|contains|4K"):                  "Ran",
		"sort=title&rules=" + rules("added|last|2", "title|is|heat"):     "Heat",
		"sort=title&rules=" + rules("unmatched|is|no"):                   "",
		"sort=title&rules=" + rules("resolution|is|4K"):                  "",
		"sort=plays&rules=" + rules("plays|more|0", "title|not_is|Heat"): "Alien",
	} {
		if got := titles(get(query)); got != want {
			t.Errorf("%s gave %q, want %q", query, got, want)
		}
	}
	if one, two := titles(get("sort=random&seed=5")), titles(get("sort=random&seed=5")); one != two {
		t.Errorf("a random order changed between pages: %s, %s", one, two)
	}
	for _, sort := range []string{"title", "added", "latest", "year", "released", "rating", "myrating", "duration", "plays", "played", "unwatched", "size", "bitrate", "resolution"} {
		for _, order := range []string{"", "asc", "desc"} {
			if p := get("sort=" + sort + "&order=" + order); len(p.Items) != p.Total || p.Total == 0 {
				t.Errorf("sort %s %s gave %d of %d", sort, order, len(p.Items), p.Total)
			}
		}
	}
	var fields []library.Field
	a.do("GET", fmt.Sprintf("/api/items/fields?library=%d", l.ID), token, nil, 200, &fields)
	for _, f := range fields { // every field has to be good SQL
		value, op := "1", "is"
		switch f.Type {
		case "yesno":
			value = "yes"
		case "date":
			op = "last"
		case "text":
			op = "contains"
		case "tag":
			a.do("GET", fmt.Sprintf("/api/items/values?library=%d&field=%s", l.ID, f.ID), token, nil, 200, nil)
		}
		get("rules=" + rules(f.ID+"|"+op+"|"+value))
	}
	var values []library.Count
	a.do("GET", fmt.Sprintf("/api/items/values?library=%d&field=genre", l.ID), token, nil, 200, &values)
	if len(values) != 2 || !slices.Contains(values, library.Count{Value: "Space", Count: 2}) {
		t.Errorf("genres = %+v", values)
	}
	var ids library.IDs
	a.do("GET", fmt.Sprintf("/api/items?library=%d&only=ids&rules=%s", l.ID, rules("genre|is|Space")), token, nil, 200, &ids)
	if len(ids.IDs) != 2 {
		t.Errorf("ids = %+v", ids)
	}
	a.do("GET", "/api/items?rules="+rules("nothing|is|1"), token, nil, 400, nil)
	a.do("GET", "/api/items?rules="+rules("year|contains|1"), token, nil, 400, nil)

	// A list that fills itself follows what changes, and cannot be filled by hand.
	q := library.Query{Library: int(l.ID), Sort: "year", Rules: library.Rules{Rules: []library.Rule{{Field: "genre", Op: "is", Value: "Space"}}}}
	var list watching.List
	a.do("POST", "/api/watching/lists", token, watching.ListInput{Name: "Space", Kind: "collection", Rules: &q}, 201, &list)
	path := fmt.Sprintf("/api/watching/lists/%d", list.ID)
	a.do("POST", "/api/items/edit", token, library.ManyEdits{IDs: []int64{id["Heat"]}, Add: library.TagChange{Genres: []string{"Space"}}}, 200, nil)
	var d watching.ListDetail
	a.do("GET", path, token, nil, 200, &d)
	if got := titles(library.Page{Items: d.Items}); got != "Heat,Aliens,Alien" || d.Rules == nil {
		t.Errorf("the list holds %s, %+v", got, d.Rules)
	}
	a.do("PUT", fmt.Sprintf("%s/items/%d", path, id["Ran"]), token, nil, 400, nil)
	a.do("PUT", path, token, watching.ListInput{Name: "In space"}, 204, nil)
	a.do("GET", path, token, nil, 200, &d)
	if d.Name != "In space" || len(d.Items) != 3 {
		t.Errorf("after the new name: %+v", d.List)
	}
	// Everyone sees a collection, so it cannot use what only admins may see.
	q.Rules.Rules = []library.Rule{{Field: "file", Op: "contains", Value: "x"}}
	a.do("POST", "/api/watching/lists", token, watching.ListInput{Name: "Files", Kind: "collection", Rules: &q}, 400, nil)
}

func TestBulkRenameAndUndo(t *testing.T) {
	a, token := start(t)
	dir := t.TempDir()
	touch(t, dir, "the.heat.1995/the.heat.1995.1080p.BluRay.x264-GRP.mkv")
	touch(t, dir, "the.heat.1995/the.heat.1995.1080p.BluRay.x264-GRP.en.srt")
	touch(t, dir, "the.heat.1995/poster.jpg")
	touch(t, dir, "Alien (1979)/Alien (1979).mkv")
	a.addLibrary(token, "movies", dir)
	var ids library.IDs
	a.do("GET", "/api/items?only=ids", token, nil, 200, &ids)
	var n library.Names
	in := library.NamesInput{IDs: ids.IDs, Pattern: library.NamePattern{Folder: "{Movie Title} ({Release Year})", File: "{Movie Title} ({Release Year}) {[Quality Full]}"}}
	a.do("POST", "/api/files/names", token, in, 200, &n)
	if len(n.Files) != 1 || n.Same != 1 || n.Files[0].Problem != "" {
		t.Fatalf("names = %+v", n)
	}
	before, want := n.Files[0].From, "the heat (1995)/the heat (1995) [Bluray-1080p].mkv"
	if n.Files[0].To != want {
		t.Fatalf("the new name is %q", n.Files[0].To)
	}
	exists := func(rel string, yes bool) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); (err == nil) != yes {
			t.Errorf("%s: there is %v, want %v", rel, err == nil, yes)
		}
	}
	exists(before, true) // only a preview so far
	rename := func(id int64, to string) library.RenamePlan {
		t.Helper()
		var plans []library.RenamePlan
		a.do("POST", "/api/files/rename", token, library.RenameInput{Files: []library.RenameRow{{ID: id, To: to}}, Apply: true}, 200, &plans)
		return plans[0]
	}
	if got := rename(n.Files[0].ID, want); !got.Done {
		t.Fatalf("rename = %+v", got)
	}
	exists(want, true)
	exists("the heat (1995)/the heat (1995) [Bluray-1080p].en.srt", true)
	exists("the heat (1995)/poster.jpg", true)
	exists("the.heat.1995", false)
	if got := rename(n.Files[0].ID, before); !got.Done {
		t.Fatalf("undo = %+v", got)
	}
	exists(before, true)
	exists("the.heat.1995/the.heat.1995.1080p.BluRay.x264-GRP.en.srt", true)
	exists("the.heat.1995/poster.jpg", true)
	exists("the heat (1995)", false)

	in.Pattern.File = "no tokens"
	a.do("POST", "/api/files/names", token, in, 400, nil)

	// Files are listed first, and set aside only when asked.
	var gone library.Removal
	a.do("POST", "/api/items/remove", token, library.TakeAway{IDs: ids.IDs}, 200, &gone)
	if gone.Done || len(gone.Files) != 2 {
		t.Fatalf("preview = %+v", gone)
	}
	exists(before, true)
	a.do("POST", "/api/items/remove", token, library.TakeAway{IDs: ids.IDs, Apply: true}, 200, &gone)
	exists(before, false)
	var p library.Page
	a.do("GET", "/api/items", token, nil, 200, &p)
	if !gone.Done || p.Total != 0 {
		t.Fatalf("after removing: %+v, %d titles", gone, p.Total)
	}
}

// The patterns also fit what is not a film.
func TestNamesOfOtherKinds(t *testing.T) {
	a, token := start(t)
	a.do("PUT", "/api/modules/books", token, map[string]bool{"enabled": true}, 200, nil)
	for _, c := range []struct{ kind, rel, want string }{
		{"tv", "Some Show/Season 1/some.show.s01e02.720p.hdtv.x264-grp.mkv", "Some Show/Season 01/"},
		{"anime", "Frieren/[Group] Frieren - 05 [1080p].mkv", "Frieren/Frieren - 005"},
		{"books", "Ursula K. Le Guin/the_dispossessed.epub", "Ursula K. Le Guin/Ursula K. Le Guin - the dispossessed.epub"},
	} {
		dir := t.TempDir()
		touch(t, dir, c.rel)
		l := a.addLibrary(token, c.kind, dir)
		var ids library.IDs
		list := "/api/items?only=ids&library="
		a.do("GET", list+fmt.Sprint(l.ID), token, nil, 200, &ids)
		// A book's author is read by a job after the scan, so give it time.
		var n library.Names
		for range 2400 {
			a.do("POST", "/api/files/names", token, library.NamesInput{IDs: ids.IDs}, 200, &n)
			if len(n.Files) == 1 && strings.HasPrefix(n.Files[0].To, c.want) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if len(n.Files) != 1 || !strings.HasPrefix(n.Files[0].To, c.want) {
			t.Errorf("%s: %+v, want %s", c.kind, n.Files, c.want)
		}
	}
}
