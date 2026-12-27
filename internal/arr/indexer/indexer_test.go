package indexer

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const caps = `<?xml version="1.0" encoding="UTF-8"?><caps><limits max="100" default="50"/><searching>
<search available="yes" supportedParams="q"/><tv-search available="yes" supportedParams="q,season,ep,tvdbid"/><movie-search available="no" supportedParams="q"/></searching>
<categories><category id="5000" name="TV"><subcat id="5040" name="HD"/></category></categories></caps>`

const feed = `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>
<item><title>Show.S01E02.1080p.WEB.H264-GRP</title><guid>https://x/1</guid><link>%s/dl/1?passkey=SECRET</link><comments>https://x/1</comments>
<pubDate>Sun, 27 Dec 2026 10:00:00 +0000</pubDate><size>1500000000</size><category>5040</category>
<torznab:attr name="seeders" value="12"/><torznab:attr name="peers" value="15"/><torznab:attr name="infohash" value="ABCDEF"/><torznab:attr name="tvdbid" value="77"/><torznab:attr name="downloadvolumefactor" value="0"/></item>
<item><title></title></item></channel></rss>`

func TestTorznab(t *testing.T) {
	var last string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = r.URL.RawQuery
		switch {
		case r.URL.Path == "/dl/1":
			http.Redirect(w, r, "/dl/2", http.StatusFound)
		case r.URL.Path == "/dl/2":
			fmt.Fprint(w, "d4:infod4:name1:aee")
		case r.URL.Path == "/magnet":
			w.Header().Set("Location", "magnet:?xt=urn:btih:C12FE1C06BBA254A9DC9F519B335AA7C1367A88A&dn=x")
			w.WriteHeader(302)
		case r.URL.Query().Get("apikey") != "key":
			fmt.Fprint(w, `<?xml version="1.0"?><error code="100" description="Invalid API Key"/>`)
		case r.URL.Query().Get("q") == "limit":
			w.WriteHeader(429)
		case r.URL.Query().Get("t") == "caps":
			fmt.Fprint(w, caps)
		default:
			fmt.Fprintf(w, feed, srv.URL)
		}
	}))
	defer srv.Close()
	ctx := t.Context()
	c := Config{ID: 3, Name: "X", Protocol: Torrent, URL: srv.URL, APIKey: "key"}
	cp, err := c.Capabilities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	season := 1
	got, err := c.Find(ctx, cp, Query{Kind: "tvsearch", Term: "Show", Season: &season, Episode: "2", IDs: map[string]string{"tvdb": "77"}, Categories: []int{5000}})
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	r := got[0]
	if r.Seeders == nil || *r.Seeders != 12 || r.Size != 1500000000 || !r.Freeleech || r.IDs["tvdb"] != "77" || r.Published == 0 || r.InfoHash != "abcdef" || r.IndexerID != 3 {
		t.Errorf("%+v", r)
	}
	for _, want := range []string{"t=tvsearch", "tvdbid=77", "season=1", "ep=2", "cat=5000"} {
		if !strings.Contains(last, want) {
			t.Errorf("%s is not in %s", want, last)
		}
	}
	f, err := c.Fetch(ctx, r.Link)
	if err != nil || len(f.Data) == 0 {
		t.Fatal(f, err)
	}
	f, err = c.Fetch(ctx, srv.URL+"/magnet")
	if h, e := f.Hash(); err != nil || e != nil || h != "c12fe1c06bba254a9dc9f519b335aa7c1367a88a" {
		t.Error(f, err, h, e)
	}
	if _, err := c.Find(ctx, cp, Query{Kind: "search", Term: "limit"}); !errors.Is(err, ErrLimit) {
		t.Error("limit:", err)
	}
	c.APIKey = "SECRET"
	if _, err := c.Capabilities(ctx); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Error("wrong key:", err)
	}
	srv.Close()
	if _, err := c.Find(ctx, cp, Query{Kind: "search"}); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Error("the key leaked:", err)
	}
}
