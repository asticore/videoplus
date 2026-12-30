package livetv

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The built-in channels are downloaded when first looked at, can be filtered,
// and are recorded by what their guide says.
func TestCatalog(t *testing.T) {
	begin := time.Now().Add(time.Hour).UTC().Truncate(time.Hour)
	var base string
	files := map[string]string{
		"/streams.json": `[{"channel":"News.uk","feed":"SD","title":"News","url":"http://a.example/sd.m3u8","quality":"480p","labels":[]},
			{"channel":"News.uk","title":"News","url":"http://a.example/hd.m3u8","quality":"1080p","labels":[],"referrer":"http://a.example/"},
			{"channel":"Sport.fr","title":"Sport","url":"http://a.example/sport.m3u8","labels":["Geo-blocked"]},
			{"channel":"Adult.us","title":"Adult","url":"http://a.example/adult.m3u8"},
			{"channel":"Gone.us","title":"Gone","url":"http://a.example/gone.m3u8"},
			{"channel":null,"title":"Loose","url":"http://a.example/loose.m3u8"},
			{"channel":null,"title":"Bad","url":"file:///etc/passwd"}]`,
		"/channels.json": `[{"id":"News.uk","name":"News","country":"UK","categories":["news"]},
			{"id":"Sport.fr","name":"Sport","country":"FR","categories":["sports"]},
			{"id":"Adult.us","name":"Adult","country":"US","is_nsfw":true},
			{"id":"Gone.us","name":"Gone","country":"US"}]`,
		"/blocklist.json":  `[{"channel":"Gone.us","reason":"dmca"}]`,
		"/categories.json": `[{"id":"news","name":"News"},{"id":"sports","name":"Sports"}]`,
		"/feeds.json":      `[{"channel":"News.uk","id":"SD","is_main":true,"languages":["eng"]},{"channel":"Sport.fr","id":"SD","is_main":true,"languages":["fra","eng"]}]`,
		"/logos.json":      `[]`,
	}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/guide.xml" {
			at := func(d time.Duration) string { return begin.Add(d).Format("20060102150405 +0000") }
			fmt.Fprintf(w, `<tv><channel id="News.uk@SD"><display-name>Something else</display-name></channel><channel id="Sport.de"><display-name>Sport</display-name></channel>
				<programme start="%s" stop="%s" channel="News.uk@SD"><title>Evening Report</title><desc>About the budget</desc><category>News</category></programme>
				<programme start="%s" stop="%s" channel="News.uk@SD"><title>Late Report</title></programme>
				<programme start="%s" stop="%s" channel="Sport.de"><title>Match</title></programme></tv>`,
				at(0), at(time.Hour), at(time.Hour), at(2*time.Hour), at(0), at(time.Hour))
			return
		}
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	defer web.Close()
	base = web.URL
	c, s := start(t)
	s.catalog = base
	if _, err := s.db.ExecContext(t.Context(), `UPDATE livetv_sources SET guide_url = ? WHERE url = ?`, base+"/missing.xml,"+base+"/guide.xml", catalogMark); err != nil {
		t.Fatal(err)
	}
	var list []Source
	c.call("GET", "/api/livetv/sources", nil, 200, &list)
	if len(list) != 1 || list[0].Channels != 0 || list[0].CheckedAt != 0 {
		t.Fatalf("before anyone looked: %+v", list)
	}
	c.eventually("the channels and guide", 10*time.Second, func() bool { return c.channels()["News"].Now != nil || c.channels()["News"].Next != nil })
	ch := c.channels()
	if len(ch) != 3 || ch["News"].Streams != 2 || ch["News"].Country != "UK" || ch["Sport"].Guide != "" || ch["Loose"].Group != "Uncategorised" {
		t.Errorf("channels: %+v", ch)
	}
	for filter, want := range map[string]int{"country=fr": 1, "language=eng": 2, "language=fra": 1, "only=noguide": 2, "only=guide": 1} {
		var got ChannelList
		c.call("GET", "/api/livetv/channels?"+filter, nil, 200, &got)
		if got.Total != want {
			t.Errorf("%s: %d channels, want %d", filter, got.Total, want)
		}
	}
	var f Filters
	c.call("GET", "/api/livetv/filters", nil, 200, &f)
	if f.Guide != 1 || f.NoGuide != 2 || len(f.Countries) != 2 || len(f.Languages) != 2 {
		t.Errorf("filters: %+v", f)
	}

	c.call("PUT", "/api/livetv/settings", Settings{RewindMinutes: 30, Folder: t.TempDir(), PadBefore: 1, PadAfter: 1}, 200, nil)
	preview := func(in RuleInput) int {
		t.Helper()
		var p Preview
		c.call("POST", "/api/livetv/rules/preview", in, 200, &p)
		return p.Total
	}
	minute := begin.Hour() * 60
	for i, x := range []struct {
		in   RuleInput
		want int
	}{
		{RuleInput{Title: "report", Match: "contains"}, 2},
		{RuleInput{Title: "report"}, 0},
		{RuleInput{Words: "football, budget"}, 1},
		{RuleInput{Category: "news", Country: "uk"}, 1},
		{RuleInput{Title: "Report", Match: "contains", Country: "FR"}, 0},
		{RuleInput{Title: "Report", Match: "contains", From: minute, To: (minute + 30) % 1440, Zone: "UTC"}, 1},
		{RuleInput{Title: "Report", Match: "contains", Days: 1 << begin.Weekday(), Zone: "UTC"}, map[bool]int{true: 2, false: 1}[begin.Add(time.Hour).Weekday() == begin.Weekday()]},
	} {
		if got := preview(x.in); got != x.want {
			t.Errorf("rule %d: %d programmes, want %d", i, got, x.want)
		}
	}
	c.call("POST", "/api/livetv/rules", RuleInput{}, 400, nil)
	two := 2
	in := RuleInput{Title: "Report", Match: "contains", PadAfter: &two}
	var rule Rule
	c.call("POST", "/api/livetv/rules", in, 201, &rule)
	c.call("POST", "/api/livetv/rules", in, 409, nil)
	var rec Recordings
	c.call("GET", "/api/livetv/recordings", nil, 200, &rec)
	if len(rec.Recordings) != 2 || rec.Recordings[0].PadBefore != 1 || rec.Recordings[0].PadAfter != 2 || len(rec.Rules) != 1 || rec.Rules[0].Match != "contains" || *rec.Rules[0].PadAfter != 2 {
		t.Errorf("recordings: %+v", rec)
	}
}
