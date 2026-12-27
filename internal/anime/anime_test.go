package anime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
)

// fake is AniList with a first season of 25 episodes and a second of 12.
func fake(t *testing.T) {
	entries := map[float64]string{
		1: `{"id":1,"idMal":11,"format":"TV","status":"FINISHED","episodes":25,"duration":24,"title":{"romaji":"Shingeki no Kyojin","english":"Attack on Titan"},"startDate":{"year":2013,"month":4,"day":7}}`,
		2: `{"id":2,"format":"TV","status":"FINISHED","episodes":12,"duration":24,"description":"Titans<br>again","title":{"romaji":"Shingeki no Kyojin Season 2","english":"Attack on Titan Season 2"},"startDate":{"year":2017,"month":4,"day":1},"relations":{"edges":[{"relationType":"PREQUEL","node":{"id":1,"format":"TV"}}]}}`,
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Variables map[string]any }
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &in)
		if id, ok := in.Variables["id"].(float64); ok {
			io.WriteString(w, `{"data":{"Media":`+entries[id]+`}}`)
			return
		}
		io.WriteString(w, `{"data":{"Page":{"media":[`+entries[1]+`]}}}`)
	}))
	old := api
	api = s.URL
	t.Cleanup(func() { api = old; s.Close() })
}

func TestMatch(t *testing.T) {
	fake(t)
	ctx := context.Background()
	if l, err := lookup(ctx, nil, "titan"); err != nil || len(l) != 1 || l[0].IDs["mal"] != "11" {
		t.Fatal(l, err)
	}
	title := func(id string, tags ...string) (arr.Title, []arr.Unit) {
		i, u, err := fetchTitle(ctx, nil, map[string]string{"anilist": id})
		if err != nil {
			t.Fatal(err)
		}
		return arr.Title{Info: i, Tags: tags}, u
	}
	two, units := title("2")
	if len(units) != 12 || units[4].Absolute != 30 || units[4].Released != "2017-04-29" || two.Extra["season"] != "2" || two.Overview != "Titansagain" {
		t.Fatal(units, two.Extra, two.Overview)
	}
	for _, c := range []struct {
		name string
		tags []string
		want []int // numbers within the season
	}{
		{"[SubsPlease] Shingeki no Kyojin S2 - 05 (1080p) [ABCD1234].mkv", nil, []int{5}},
		{"[Group] Shingeki no Kyojin Season 2 - 05 [1080p]", nil, []int{5}},
		{"[Group] Shingeki no Kyojin - 30 [1080p]", nil, []int{5}},
		{"[Group] Shingeki no Kyojin - 05 [1080p]", nil, nil},
		{"[Group] Attack on Titan S01E30 [1080p]", nil, []int{5}},
		{"Attack.on.Titan.S02E05.1080p.WEB-DL", nil, []int{5}},
		{"Attack.on.Titan.S03E05.1080p.WEB-DL", nil, nil},
		{"[Group] Shingeki no Kyojin S2 - 05 [English Dub]", []string{"sub"}, nil},
		{"[Group] Shingeki no Kyojin S2 - 05 [English Dub]", []string{"dub"}, []int{5}},
		{"[Group] Shingeki no Kyojin S2 - 05 [Dual Audio]", []string{"sub"}, []int{5}},
		{"[Group] Shingeki no Kyojin S2 - 05 [1080p]", []string{"dub"}, nil},
		{"[Group] Shingeki no Kyojin S2 - 05 [English Dub]", []string{"dual"}, nil},
	} {
		x := two
		x.Tags = c.tags
		got, why := match(x, units, parse(c.name))
		var n []int
		for _, u := range got {
			n = append(n, u.Number)
		}
		if !slices.Equal(n, c.want) {
			t.Errorf("%s %v: got %v %q, want %v", c.name, c.tags, n, why, c.want)
		}
	}
	if got, why := match(two, units, parse("[Group] Shingeki no Kyojin S2 [Batch][1080p]")); len(got) != 12 {
		t.Error("batch:", len(got), why)
	}
	var terms []string
	for _, q := range queries(two, units[4:5]) {
		terms = append(terms, q.Term)
	}
	for _, want := range []string{"Shingeki no Kyojin Season 2 05", "Shingeki no Kyojin 30"} {
		if !slices.Contains(terms, want) {
			t.Error(terms)
		}
	}
	// A file of another season must not stand in for a missing episode.
	_, first := title("1")
	for _, c := range []struct {
		units          []arr.Unit
		season, number int
		want           int // absolute number, 0 for none
	}{
		{units, 2, 5, 30}, {units, 1, 30, 30}, {units, 2, 30, 30}, {units, 1, 5, 0}, {units, 3, 5, 0},
		{first, 1, 5, 5}, {first, 2, 5, 0}, {first, 0, 5, 0},
	} {
		got := 0
		if u := adopt(c.units, arr.Item{Season: c.season, Number: c.number}); u != nil {
			got = u.Absolute
		}
		if got != c.want {
			t.Errorf("adopt S%dE%d: got %d, want %d", c.season, c.number, got, c.want)
		}
	}
}

func TestIdentify(t *testing.T) {
	// The names the engine writes read back with the same number.
	for rel, want := range map[string][2]int{
		"Show/Show - 030 [WEBDL-1080p]-G.mkv":                   {1, 30},
		"Show Season 2/Show Season 2 - 030 [WEBDL-1080p]-G.mkv": {2, 30},
	} {
		p, ok := identify(library.File{Location: locate(rel), Siblings: func(string) []string { return nil }})
		if !ok || *p.Items[0].Number != want[1] || *p.Items[0].Season != want[0] && *p.Items[0].Season != 1 {
			t.Errorf("%s: %v %+v", rel, ok, p)
		}
	}
	for _, c := range []struct {
		rel, show       string
		season, episode int
	}{
		{"Frieren/[Group] Sousou no Frieren - 07 [1080p].mkv", "Frieren", 1, 7},
		{"Frieren/Frieren - S01E07 [WEBDL-1080p]-Group.mkv", "Frieren", 1, 7},
		{"One Piece/Season 2/One Piece - 070.mkv", "One Piece", 2, 70},
		{"[Group] Sousou no Frieren - 07.mkv", "Sousou no Frieren", 1, 7},
	} {
		p, ok := identify(library.File{Location: locate(c.rel), Siblings: func(string) []string { return nil }})
		if !ok || p.Parents[0].Title != c.show || *p.Items[0].Season != c.season || *p.Items[0].Number != c.episode {
			t.Errorf("%s: %v %+v", c.rel, ok, p)
		}
	}
}

func locate(rel string) nodes.Location { return nodes.Location{Rel: rel} }
