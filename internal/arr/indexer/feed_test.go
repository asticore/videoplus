package indexer

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFeed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "uid=1" {
			w.WriteHeader(403)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".torrent") {
			w.Write([]byte("d4:infode"))
			return
		}
		w.Write([]byte(`<?xml version="1.0"?><rss><channel>
			<item><title>Some.Show.S01E02.1080p.WEB</title><link>/get/1.torrent</link><guid>1</guid><description>Size: 1.5 GiB</description></item>
			<item><title>Other.Show.S01E02.1080p.WEB</title><link>/get/2.torrent</link><guid>2</guid></item></channel></rss>`))
	}))
	defer srv.Close()
	c := Config{Name: "Feed", Kind: Feed, Protocol: Torrent, URL: srv.URL + "/rss", Cookie: "uid=1"}
	caps, err := c.Capabilities(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	all, err := c.Find(t.Context(), caps, Query{Kind: "search"})
	if err != nil || len(all) != 2 {
		t.Fatal(all, err)
	}
	season := 1
	got, err := c.Find(t.Context(), caps, Query{Kind: "tvsearch", Term: "Some Show", Season: &season, Episode: "2"})
	if err != nil || len(got) != 1 || got[0].Link != srv.URL+"/get/1.torrent" || got[0].Size != 3<<29 {
		t.Fatalf("%+v %v", got, err)
	}
	if f, err := c.Fetch(t.Context(), got[0].Link); err != nil || len(f.Data) == 0 {
		t.Fatal(err)
	}
	c.Cookie = ""
	if _, err := c.Capabilities(t.Context()); err == nil {
		t.Error("a feed that refuses counts as working")
	}
}

func TestArchive(t *testing.T) {
	asked := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query().Get("q")
		w.Write([]byte(`{"response":{"docs":[{"identifier":"night_dead","title":"Night of the Living Dead","year":1968,"item_size":5000,"mediatype":"movies","downloads":9,"publicdate":"2004-05-04T00:00:00Z"},{"identifier":"x","title":["A","B"],"mediatype":"movies"}]}}`))
	}))
	defer srv.Close()
	c := Config{Name: "Archive", Kind: Archive, Protocol: Torrent, URL: srv.URL}
	caps, err := c.Capabilities(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Find(t.Context(), caps, Query{Kind: "movie", Term: "Night of: the (Living) Dead", Year: 1968, Categories: []int{2000}})
	if err != nil || len(got) != 2 || got[0].Title != "Night of the Living Dead (1968)" || got[0].Link != srv.URL+"/download/night_dead/night_dead_archive.torrent" || got[0].Published == 0 || got[1].Title != "A" {
		t.Fatalf("%+v %v", got, err)
	}
	if want := "mediatype:(movies) AND NOT access-restricted-item:true AND title:(Night of the Living Dead) AND year:[1967 TO 1969]"; asked != want {
		t.Errorf("asked %s", asked)
	}
	if got, err := c.Find(t.Context(), caps, Query{Kind: "search", Categories: []int{6000}}); err != nil || len(got) != 0 {
		t.Error("it has nothing for adults", got, err)
	}
}

func TestServes(t *testing.T) {
	caps := Caps{Categories: []Category{{2000, "Movies"}, {2040, "Movies/HD"}, {5000, "TV"}, {5070, "TV/Anime"}, {4050, "PC/Games"}}}
	for _, x := range []struct {
		c    Config
		kind string
		cats []int
		want bool
	}{
		{Config{}, "movies", []int{2000}, true},
		{Config{}, "adult", []int{6000}, false},
		{Config{}, "games", []int{1000, 4050}, true},
		{Config{Categories: []int{2040}}, "movies", []int{2000}, true},
		{Config{Categories: []int{2040}}, "tv", []int{5000}, false},
		{Config{Categories: []int{5040}}, "anime", []int{5070}, false},
		{Config{Categories: []int{100123}}, "tv", []int{5000}, true},
		{Config{Kinds: []string{"tv"}}, "movies", []int{2000}, false},
		{Config{Kind: Feed}, "adult", []int{6000}, true},
	} {
		if got := x.c.Serves(x.kind, x.cats, caps); got != x.want {
			t.Errorf("%+v serves %s: %v", x.c, x.kind, got)
		}
	}
}
