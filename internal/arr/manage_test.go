package arr_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/config"
)

func (w *world) row(id int64) arr.TitleRow {
	w.t.Helper()
	var l []arr.TitleRow
	w.do("GET", "/api/arr/titles", nil, 200, &l)
	i := slices.IndexFunc(l, func(t arr.TitleRow) bool { return t.ID == id })
	if i < 0 {
		w.t.Fatalf("title %d is not on the list", id)
	}
	return l[i]
}

// TestManageShow goes through what can be done with a show that is on disk.
func TestManageShow(t *testing.T) {
	w := newWorld(t)
	for _, n := range []string{"S01E01", "S01E02", "S02E01"} {
		put(t, video(t, 720), w.tv, "Some Show", "Some.Show."+n+".720p.HDTV.x264-GRP.mkv")
	}
	w.scanned(w.lib("tv"))

	// It is in the library, and nobody follows it.
	var loose []arr.Loose
	w.do("GET", "/api/arr/loose", nil, 200, &loose)
	if len(loose) != 1 || loose[0].Files != 3 || loose[0].Title != "Some Show" || loose[0].Matched {
		t.Fatalf("%+v", loose)
	}
	w.do("POST", "/api/arr/loose", arr.FollowItems{Items: []arr.FollowItem{{ID: loose[0].ID}}}, 400, nil)
	w.do("POST", "/api/arr/loose", arr.FollowItems{Items: []arr.FollowItem{{ID: loose[0].ID, IDs: map[string]string{"tmdb": "77"}}}, Monitor: "all", Tags: []string{"old"}}, 204, nil)
	var l []arr.TitleRow
	w.until("it is followed", func() bool {
		w.do("GET", "/api/arr/titles?kind=tv", nil, 200, &l)
		return len(l) == 1 && l[0].Have == 3 && len(l[0].Tags) == 1
	})
	w.do("GET", "/api/arr/loose?kind=tv", nil, 200, &loose)
	if len(loose) != 0 {
		t.Fatalf("%+v", loose)
	}
	id := l[0].ID
	if x := l[0]; x.Seasons != 2 || x.Files != 3 || x.Previous != "2020-02-03" || x.Next != "" || !slices.Equal(x.Groups, []string{"GRP"}) || x.Copies != 0 || x.Twin {
		t.Errorf("%+v", x)
	}

	// Presets pick what to follow.
	on := func() (out []string) {
		for _, u := range w.title(id).UnitList {
			if u.Monitored {
				out = append(out, fmt.Sprintf("%dx%d", u.Season, u.Number))
			}
		}
		return out
	}
	for how, want := range map[string]string{"pilot": "1x1", "have": "1x1 1x2 2x1", "missing": "1x3 2x2 2x3", "latest": "2x1 2x2 2x3", "none": "", "all": "1x1 1x2 1x3 2x1 2x2 2x3"} {
		w.do("POST", "/api/arr/titles/bulk", arr.Bulk{IDs: []int64{id}, Do: "follow", Monitor: how}, 204, nil)
		if got := strings.Join(on(), " "); got != want {
			t.Errorf("%s follows %s, not %s", how, got, want)
		}
	}
	w.do("POST", "/api/arr/titles/bulk", arr.Bulk{IDs: []int64{id}, Do: "follow", Monitor: "all"}, 204, nil)
	w.do("POST", "/api/arr/titles/bulk", arr.Bulk{IDs: []int64{id}, Do: "dance"}, 400, nil)
	w.do("POST", "/api/arr/titles/bulk", arr.Bulk{IDs: []int64{id}, Do: "refresh"}, 204, nil)

	// Correct a file, and let two change places.
	units := w.title(id).UnitList
	one, two := units[0].File.ID, units[1].File.ID
	quality, group := "WEBDL-1080p", "BEST"
	w.do("PUT", "/api/arr/files", arr.FileEdit{IDs: []int64{one}, Quality: &quality, Group: &group}, 204, nil)
	bad := "Gold"
	w.do("PUT", "/api/arr/files", arr.FileEdit{IDs: []int64{one}, Quality: &bad}, 400, nil)
	w.do("PUT", "/api/arr/files/units", arr.FileUnits{Files: []arr.FilePlace{{ID: one, Units: []int64{units[1].ID}}}}, 409, nil)
	w.do("PUT", "/api/arr/files/units", arr.FileUnits{Files: []arr.FilePlace{{ID: one, Units: []int64{units[1].ID}}, {ID: two, Units: []int64{units[0].ID}}}}, 204, nil)
	units = w.title(id).UnitList
	if units[1].File.ID != one || units[0].File.ID != two || units[1].File.Quality != quality || units[1].File.Group != group {
		t.Errorf("%+v %+v", units[0].File, units[1].File)
	}

	// Tags in bulk, by rule, and renamed everywhere.
	w.do("PUT", "/api/arr/titles", arr.TitleEdit{IDs: []int64{id}, AddTags: []string{"New "}, DropTags: []string{"old"}}, 204, nil)
	w.do("POST", "/api/arr/autotags", arr.AutoTag{Tag: "done", Rules: []arr.FilterRule{{Field: "status", Is: "is", Value: "ended"}, {Field: "year", Is: "less", Value: "2021"}}}, 201, nil)
	w.do("POST", "/api/arr/autotags", arr.AutoTag{Tag: "x", Rules: []arr.FilterRule{{Field: "size", Is: "more", Value: "1"}}}, 400, nil)
	w.do("POST", "/api/arr/autotags/run", nil, 204, nil)
	w.do("POST", "/api/arr/tags", arr.TagEdit{Tag: "new", To: "fresh"}, 204, nil)
	if got := w.row(id).Tags; !slices.Equal(got, []string{"fresh", "done"}) {
		t.Error(got)
	}
	var uses []arr.TagUse
	w.do("GET", "/api/arr/tags", nil, 200, &uses)
	if len(uses) != 2 || uses[0] != (arr.TagUse{Tag: "done", Titles: 1}) {
		t.Errorf("%+v", uses)
	}

	// Move the folder, with what lies in it, and back.
	put(t, []byte("mine"), w.tv, "Some Show", "notes.txt")
	before := w.files(w.tv)
	var p arr.SortPlan
	w.do("POST", "/api/arr/folders/preview", arr.Relocate{IDs: []int64{id}, Path: "../out"}, 400, nil)
	w.do("POST", "/api/arr/folders/preview", arr.Relocate{IDs: []int64{id}, Path: "Shows/Some"}, 200, &p)
	if len(p.Rows) != 4 || !slices.Equal(w.files(w.tv), before) {
		t.Fatalf("%+v", p.Rows)
	}
	all := []string{}
	for _, r := range p.Rows {
		all = append(all, r.Source)
	}
	w.do("POST", "/api/arr/sort", arr.SortRun{ID: p.ID, Sources: all}, 204, nil)
	w.until("the folder moved", func() bool { d := w.title(id); return d.Path == "Shows/Some" && d.Have == 3 })
	if !exists(w.tv, "Shows/Some/notes.txt") || exists(w.tv, "Some Show") {
		t.Error(w.files(w.tv))
	}
	var b []arr.Batch
	w.do("GET", "/api/arr/sort", nil, 200, &b)
	w.do("POST", fmt.Sprintf("/api/arr/sort/%d/undo", b[0].ID), nil, 204, nil)
	if got := w.files(w.tv); !slices.Equal(got, before) {
		t.Error(got)
	}
	w.until("the files are known again", func() bool { return w.title(id).Have == 3 })

	// The feed needs a key, and holds what comes out.
	w.do("GET", "/api/arr/calendar.ics", nil, 200, nil)
	token := w.token
	w.token = ""
	w.do("GET", "/api/arr/calendar.ics", nil, 401, nil)
	w.token = token

	// Deleting several files recycles them.
	units = w.title(id).UnitList
	w.do("POST", "/api/arr/files/delete", arr.FileIDs{IDs: []int64{units[0].File.ID, units[1].File.ID}}, 204, nil)
	var bin []arr.Recycled
	w.do("GET", "/api/arr/recycled", nil, 200, &bin)
	if len(bin) != 2 || w.title(id).Have != 1 {
		t.Errorf("%+v", bin)
	}
	w.do("POST", "/api/arr/titles/bulk", arr.Bulk{IDs: []int64{id}, Do: "delete"}, 204, nil)
	w.do("GET", "/api/arr/titles", nil, 200, &l)
	if len(l) != 0 || len(w.files(w.tv)) != 4 {
		t.Error(l, w.files(w.tv))
	}
}

// TestRematch turns a title into another one, and keeps its files.
func TestRematch(t *testing.T) {
	w := newWorld(t)
	w.extra = answers(map[string]string{
		"/tmdb/movie/604":      `{"id":604,"title":"The Matrix Reloaded","original_language":"en","release_date":"2003-05-15","runtime":138,"status":"Released","belongs_to_collection":{"id":9,"name":"The Matrix Collection"}}`,
		"/tmdb/collection/9":   `{"id":9,"name":"The Matrix Collection","parts":[{"id":604,"title":"The Matrix Reloaded","release_date":"2003-05-15"},{"id":603,"title":"The Matrix","release_date":"1999-03-31"}]}`,
		"/tmdb/movie/upcoming": `{}`,
	})
	put(t, video(t, 720), w.movies, "matrix", "The.Matrix.1999.720p.WEB-DL.H264-GRP.mkv")
	put(t, video(t, 1080), w.movies, "matrix", "The.Matrix.1999.1080p.WEB-DL.H264-GRP.mkv")
	w.scanned(w.lib("movies"))
	var m arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "movies", IDs: map[string]string{"tmdb": "603"}}, 201, &m)
	if x := w.row(m.ID); x.Copies != 1 || x.Files != 1 {
		t.Errorf("%+v", x)
	}
	match := fmt.Sprintf("/api/arr/titles/%d/match", m.ID)
	w.do("POST", match, arr.MatchInput{IDs: map[string]string{"tmdb": "604"}}, 204, nil)
	d := w.title(m.ID)
	if d.Info.Title != "The Matrix Reloaded" || d.IDs["tmdb"] != "604" || d.IDs["imdb"] != "" || d.Have != 1 || d.Path != "matrix" {
		t.Fatalf("%+v", d)
	}

	// The collection knows which movie is missing.
	var c []arr.Collection
	w.do("GET", "/api/arr/collections", nil, 200, &c)
	if len(c) != 1 || c[0].ID != "9" || c[0].Have != 1 {
		t.Fatalf("%+v", c)
	}
	var parts []arr.CollectionPart
	w.do("GET", "/api/arr/collections/9", nil, 200, &parts)
	if len(parts) != 2 || parts[0].Info.Title != "The Matrix" || parts[0].TitleID != 0 || parts[1].TitleID != m.ID {
		t.Fatalf("%+v", parts)
	}

	// The same movie can't be there twice.
	var other arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "movies", IDs: map[string]string{"tmdb": "603"}}, 201, &other)
	w.do("POST", match, arr.MatchInput{IDs: map[string]string{"tmdb": "603"}}, 409, nil)

	// When to look for a movie.
	set := func(v string, want int) {
		t.Helper()
		w.do("PUT", "/api/arr/titles", arr.TitleEdit{IDs: []int64{other.ID}, Available: &v}, want, nil)
	}
	set("someday", 400)
	set("cinema", 204)
	if u := w.title(other.ID).UnitList[0]; u.Released != "1999-03-31" {
		t.Error(u.Released)
	}
	set("", 204)
	if u := w.title(other.ID).UnitList[0]; u.Released != "1999-09-21" {
		t.Error(u.Released)
	}
}

// TestAsked looks for an episode that is not followed, because a person said so.
func TestAsked(t *testing.T) {
	w := newWorld(t)
	var s arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "tv", IDs: map[string]string{"tmdb": "77"}, Monitor: "none"}, 201, &s)
	w.offer("Some.Show.S01E02.720p.HDTV.x264-A|1")
	u := w.title(s.ID).UnitList[1]
	w.do("POST", fmt.Sprintf("/api/arr/titles/%d/search", s.ID), arr.SearchInput{Units: []int64{u.ID}}, 204, nil)
	w.do("POST", "/api/arr/units/search", arr.FileIDs{IDs: []int64{u.ID}}, 204, nil)
	w.until("it is downloading", func() bool {
		var q arr.QueueView
		w.do("GET", "/api/arr/queue", nil, 200, &q)
		return len(q.Downloads) == 1 && slices.Equal(q.Downloads[0].Units, []int64{u.ID})
	})
	var rows []arr.UnitRow
	w.do("GET", "/api/arr/wanted", nil, 200, &rows)
	if len(rows) != 0 {
		t.Error(rows)
	}
	w.do("GET", "/api/arr/wanted?paused=1", nil, 200, &rows)
	if len(rows) != 6 {
		t.Error(rows)
	}
}

// TestFixRow places a file whose name says nothing.
func TestFixRow(t *testing.T) {
	w := newWorld(t)
	var s arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "tv", IDs: map[string]string{"tmdb": "77"}}, 201, &s)
	mess := t.TempDir()
	put(t, video(t, 720), mess, "holiday tape.mkv")
	var p arr.SortPlan
	w.do("POST", "/api/arr/sort/preview", arr.SortInput{Path: mess, How: "move"}, 200, &p)
	fix := "/api/arr/sort/" + p.ID + "/fix"
	src := filepath.Join(mess, "holiday tape.mkv")
	w.do("POST", fix, arr.RowFix{Source: src, TitleID: s.ID}, 400, nil)
	var row arr.SortRow
	w.do("POST", fix, arr.RowFix{Source: src, TitleID: s.ID, Units: []int64{w.title(s.ID).UnitList[2].ID}, Quality: "HDTV-720p"}, 200, &row)
	if row.Problem != "" || !strings.Contains(row.Target, "S01E03") || !strings.Contains(row.Target, "HDTV-720p") {
		t.Fatalf("%+v", row)
	}
	w.do("POST", "/api/arr/sort", arr.SortRun{ID: p.ID, Sources: []string{src}}, 204, nil)
	w.until("it is in the show", func() bool { return w.title(s.ID).Have == 1 })
}

// TestManageAccess keeps a closed library out of every new page, also for admins.
func TestManageAccess(t *testing.T) {
	w := newWorld(t)
	var m arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "movies", IDs: map[string]string{"tmdb": "603"}}, 201, &m)
	put(t, video(t, 720), w.movies, "x", "Other.2001.720p.WEB-DL.mkv")
	w.scanned(w.lib("movies"))
	d, err := sql.Open("sqlite", config.Config{DataDir: w.data}.DBPath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`UPDATE libraries SET closed = 1 WHERE kind = 'movies'`); err != nil {
		t.Fatal(err)
	}
	var loose []arr.Loose
	w.do("GET", "/api/arr/loose", nil, 200, &loose)
	var roots []arr.RootFolder
	w.do("GET", "/api/arr/roots", nil, 200, &roots)
	if len(loose) != 0 || len(roots) != 1 || roots[0].Kind != "tv" {
		t.Errorf("%+v %+v", loose, roots)
	}
	w.do("POST", "/api/arr/titles/bulk", arr.Bulk{IDs: []int64{m.ID}, Do: "delete"}, 400, nil)
	w.do("POST", fmt.Sprintf("/api/arr/titles/%d/match", m.ID), arr.MatchInput{IDs: map[string]string{"tmdb": "603"}}, 404, nil)
}

// TestSavedFilters covers the documents and the import of formats.
func TestSavedFilters(t *testing.T) {
	w := newWorld(t)
	w.do("POST", "/api/arr/filters", arr.Filter{Name: "Big", Rules: []arr.FilterRule{{Field: "size", Is: "more", Value: "20"}}}, 201, nil)
	w.do("POST", "/api/arr/filters", arr.Filter{Name: "Empty"}, 400, nil)
	var l []arr.Filter
	w.do("GET", "/api/arr/filters", nil, 200, &l)
	if len(l) != 1 || l[0].Rules[0].Value != "20" {
		t.Errorf("%+v", l)
	}
	const radarr = `{"name":"Remux","includeCustomFormatWhenRenaming":true,"specifications":[{"name":"word","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"fields":[{"name":"value","value":"\\bRemux\\b"}]}]}`
	var names []string
	w.do("POST", "/api/arr/formats/import", arr.FormatImport{Kind: "movies", Text: radarr}, 200, &names)
	w.do("POST", "/api/arr/formats/import", arr.FormatImport{Kind: "movies", Text: "hello"}, 400, nil)
	var all []arr.Format
	w.do("GET", "/api/arr/formats", nil, 200, &all)
	if len(all) != 1 || names[0] != "Remux" || all[0].Conditions[0].Value != `\bRemux\b` || !all[0].InNames {
		t.Errorf("%+v", all)
	}
}
