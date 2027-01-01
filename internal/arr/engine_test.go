package arr

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
)

func TestNaming(t *testing.T) {
	m, units, f := sample(movies)
	show, eps, ef := sample(tv)
	long := Unit{Season: 1, Number: 2, Title: strings.Repeat("Very long name ", 30)}
	for _, c := range []struct {
		k       Kind
		pattern string
		t       Title
		u       []Unit
		f       File
		want    string
	}{
		{movies, movies.Naming.Folder, m, units, f, "The Example - Part Two (2024) {tmdb-12345}"},
		{movies, movies.Naming.File, m, units, f, "The Example - Part Two (2024) [Director's Cut][Bluray-1080p Proper]-GROUP"},
		{movies, movies.Naming.File, m, units, File{Quality: "WEBDL-1080p", Revision: 1}, "The Example - Part Two (2024) [WEBDL-1080p]"},
		{movies, "{Movie Title} {tmdb-{TmdbId}} {imdb-{ImdbId}}", Title{Info: Info{Title: "A/B: C?"}}, units, f, "A+B - C"},
		{movies, "{movie.title}.{Release.Year}.{MEDIAINFO.VIDEOCODEC}", m, units, f, "the.example.-.part.two.2024.H264"},
		{movies, "{Movie TitleThe}/{Movie CleanTitle}", m, units, f, "Example - Part Two, The/The Example Part Two"},
		{movies, "{Movie Title}", Title{Info: Info{Title: "../../etc"}}, units, f, "..+..+etc"},
		{movies, "{Movie Title}", Title{Info: Info{Title: "CON"}}, units, f, "_CON"},
		{tv, tv.Naming.File, show, eps[:1], ef, "The Example - Part Two (2024) - S01E02 - The Second One [Bluray-1080p Proper]-GROUP"},
		{tv, tv.Naming.File, show, eps, ef, "The Example - Part Two (2024) - S01E02-E03 - The Second One + The Third One [Bluray-1080p Proper]-GROUP"},
		{tv, "{season}x{episode:00}", show, eps, ef, "1x02-03"},
		{tv, "{Series Title} {Air-Date} {absolute:000}", show, eps[:1], ef, "The Example - Part Two 2024-05-08 002"},
	} {
		if got := (Naming{}).render(c.k, c.pattern, c.t, c.u, c.f); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.pattern, got, c.want)
		}
	}
	if got := (Naming{}).render(tv, tv.Naming.File, show, []Unit{long}, ef); len(got) > 240 || !strings.Contains(got, "S01E02") || !strings.HasSuffix(got, "-GROUP") {
		t.Errorf("%d bytes: %s", len(got), got)
	}
	three := append(eps[:2:2], Unit{Season: 1, Number: 4, Title: "The Fourth One"})
	for _, c := range []struct {
		n    Naming
		want string
	}{
		{Naming{}, "The Example - Part Two S01E02-E04"},
		{Naming{Colon: "dash", Several: "short"}, "The Example- Part Two S01E02-04"},
		{Naming{Colon: "none", Several: "repeat"}, "The Example Part Two S01E02E03E04"},
		{Naming{Strip: true, Several: "each"}, "The Example Part Two S01E02-E03-E04"},
	} {
		if got := c.n.render(tv, "{Series Title} S{season:00}E{episode:00}", show, three, ef); got != c.want {
			t.Errorf("got %s, want %s", got, c.want)
		}
	}
	n := tv.Naming
	n.Specials = "Extras"
	if got := n.target(tv, show, []Unit{{Number: 1}}, ef); !strings.HasPrefix(got, "Extras/") {
		t.Error(got)
	}
	show.Flat = true
	if got := n.target(tv, show, eps, ef); strings.Contains(got, "/") {
		t.Error(got)
	}
	if n.Specials = "a/b"; n.check(tv) == nil {
		t.Error("a path was accepted for the specials")
	}
	for _, k := range []Kind{movies, tv} {
		if err := k.Naming.check(k); err != nil {
			t.Error(err)
		}
	}
	for _, bad := range []string{"{Movie Titel}", "x", "{Movie Title}/{Release Year}"} {
		if (Naming{Folder: "{Movie Title}", File: bad}).check(movies) == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if (Naming{Folder: "{Series Title}", File: "{Series Title} {Episode Title}"}).check(tv) == nil {
		t.Error("a pattern without an episode number was accepted")
	}
}

func TestFormats(t *testing.T) {
	x := func(name string) subject {
		return subject{Release: release.Parse(name), Original: "en", Units: 1, Size: 5 << 30}
	}
	hdr := Format{Conditions: []Condition{{Type: "title", Value: `\bDV\b`}, {Type: "title", Value: `\bHDR(10)?\b`}, {Type: "resolution", Value: "2160", Required: true}}}
	notGroup := Format{Conditions: []Condition{{Type: "group", Value: "^(BAD)$", Negate: true}}}
	web := Format{Conditions: []Condition{{Type: "source", Value: "web"}, {Type: "title", Value: `(?<!Net)Flix`, Negate: true, Required: true}}}
	other := Format{Conditions: []Condition{{Type: "language", Value: "original", Negate: true}}}
	big := Format{Conditions: []Condition{{Type: "size", Value: "4-6"}}}
	for _, c := range []struct {
		f    Format
		name string
		want bool
	}{
		{hdr, "Movie.2020.2160p.WEB-DL.HDR.H265-GRP", true},
		{hdr, "Movie.2020.1080p.WEB-DL.HDR.H265-GRP", false},
		{hdr, "Movie.2020.2160p.WEB-DL.H265-GRP", false},
		{notGroup, "Movie.2020.1080p.WEB-DL.H264-BAD", false},
		{notGroup, "Movie.2020.1080p.WEB-DL.H264-GOOD", true},
		{web, "Movie.2020.1080p.WEB-DL.H264-GOOD", true},
		{web, "Movie.2020.1080p.BluRay.x264-GOOD", false},
		{other, "Movie.2020.GERMAN.1080p.WEB.H264-GRP", true},
		{other, "Movie.2020.1080p.WEB.H264-GRP", false},
		{big, "Movie.2020.1080p.WEB.H264-GRP", true},
		{Format{}, "Movie", false},
	} {
		if got := c.f.match(x(c.name)); got != c.want {
			t.Errorf("%+v on %s = %v", c.f.Conditions, c.name, got)
		}
	}
}

// testRound is a show with two finished seasons of three episodes and one that
// is half way.
func testRound(t *testing.T) *round {
	p := starters(tv)[0]
	if err := checkProfile(t.Context(), nil, &p); err != nil {
		t.Fatal(err)
	}
	p.ID, p.Scores, p.MinScore = 1, map[string]int{"Good": 50, "Bad": -1000}, 0
	k, _ := kindOf("tv")
	r := &round{kind: k, now: time.Now(), profile: p, blocked: map[string]string{}, indexers: map[int64]indexer.Config{1: {ID: 1, Priority: 25}},
		clients: []download.Config{{Enabled: true, Protocol: indexer.Torrent}, {Enabled: true, Protocol: indexer.Usenet}}}
	r.env = &env{Settings: defaults(), profiles: []Profile{p}, formats: []Format{
		{Name: "Good", Conditions: []Condition{{Type: "group", Value: "^GOOD$"}}},
		{Name: "Bad", Conditions: []Condition{{Type: "group", Value: "^BAD$"}}}}}
	r.title = Title{ID: 9, Kind: "tv", Monitored: true, ProfileID: 1, Info: Info{Title: "Some Show", Year: 2020, Language: "en", Aliases: []string{"Une Série"}, IDs: map[string]string{"tvdb": "5"}, Runtime: 45}}
	for season := 1; season <= 3; season++ {
		for n := 1; n <= 3; n++ {
			u := Unit{ID: int64(season*10 + n), Season: season, Number: n, Absolute: (season-1)*3 + n, Released: "2020-01-0" + string(rune('0'+n)), Monitored: true}
			if season == 3 && n > 1 {
				u.Released = time.Now().AddDate(0, 1, 0).Format(time.DateOnly)
			}
			r.units = append(r.units, u)
		}
	}
	return r
}

func offer(name string, gb float64) indexer.Result {
	seeds := 10
	return indexer.Result{IndexerID: 1, Protocol: indexer.Torrent, Title: name, GUID: name, Size: int64(gb * (1 << 30)), Seeders: &seeds}
}

func TestJudge(t *testing.T) {
	have := func(q string, score int) func(*round) {
		return func(r *round) { r.units[0].File = &File{Quality: q, Revision: 1, Score: score} }
	}
	for _, c := range []struct {
		name  string
		gb    float64
		setup func(*round)
		want  string // part of the first reason, or "" when accepted
	}{
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, nil, ""},
		{"Une.Serie.S01E01.1080p.WEB-DL.H264-GRP", 2, nil, ""},
		{"Other.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, nil, "different title"},
		{"Some.Show.2005.S01E01.1080p.WEB-DL.H264-GRP", 2, nil, "different year"},
		{"Some.Show.S01E09.1080p.WEB-DL.H264-GRP", 2, nil, "no episode S01E09"},
		{"Some.Show.S01.1080p.WEB-DL.H264-GRP", 6, nil, ""},
		{"Some.Show.S03.1080p.WEB-DL.H264-GRP", 6, nil, "not finished"},
		{"Some.Show.S03E02.1080p.WEB-DL.H264-GRP", 2, nil, "not out yet"},
		{"Some.Show.S01E01.HDCAM.x264-GRP", 2, nil, "not in the profile"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-BAD", 2, nil, "score -1000"},
		{"Some.Show.S01E01.GERMAN.1080p.WEB-DL.H264-GRP", 2, nil, "right language"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 0.05, nil, "too small"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 40, nil, "too large"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, func(r *round) { r.blocked["1 Some.Show.S01E01.1080p.WEB-DL.H264-GRP"] = "it was fake" }, "it was fake"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, func(r *round) { r.units[0].Monitored = false }, "don't follow"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, func(r *round) { r.clients = nil }, "no torrent download program"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, func(r *round) { r.rules = []Rule{{Enabled: true, Ignored: []string{"/h\\.?264/"}}} }, "a rule refuses"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, func(r *round) { r.rules = []Rule{{Enabled: true, Required: []string{"x265"}, Tags: []string{"4k"}}} }, ""},
		// Upgrades
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, have("HDTV-720p", 0), ""},
		{"Some.Show.S01E01.720p.HDTV.x264-GRP", 1, have("WEBDL-1080p", 0), "better quality"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, have("WEBRip-1080p", 0), "just as good"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GOOD", 2, have("WEBDL-1080p", 0), ""},
		{"Some.Show.S01E01.PROPER.1080p.WEB-DL.H264-GRP", 2, have("WEBDL-1080p", 0), ""},
		{"Some.Show.S01E01.1080p.BluRay.x264-GRP", 4, have("Bluray-1080p", 0), "just as good"},
		{"Some.Show.S01.720p.HDTV.x264-GRP", 3, have("WEBDL-1080p", 0), "better quality"},
		{"Some.Show.S01.1080p.WEB-DL.H264-GRP", 6, have("WEBDL-1080p", 0), ""},
		// In the queue
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, func(r *round) {
			r.queue = []Grab{{Units: []int64{11}, Release: Pick{Quality: "WEBDL-1080p", Revision: 1}}}
		}, "already being downloaded"},
		{"Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2, func(r *round) { r.delay = Delay{Torrent: 60} }, "Waiting"},
		{"Some.Show.S01E01.1080p.BluRay.x264-GRP", 4, func(r *round) { r.delay = Delay{Torrent: 60} }, ""},
		{"Some Show - 05 [1080p][WEB-DL]", 2, nil, ""},
	} {
		r := testRound(t)
		if c.setup != nil {
			c.setup(r)
		}
		got := r.judge(offer(c.name, c.gb))
		reason := ""
		if len(got.Rejections) > 0 {
			reason = got.Rejections[0].Text
		}
		if c.want == "" && reason != "" || !strings.Contains(reason, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, reason, c.want)
		}
	}
}

func TestChoose(t *testing.T) {
	r := testRound(t)
	var list []*Candidate
	for _, x := range []indexer.Result{
		offer("Some.Show.S01E01.720p.HDTV.x264-GRP", 1),
		offer("Some.Show.S01E01.1080p.WEB-DL.H264-GRP", 2),
		offer("Some.Show.S01.1080p.WEB-DL.H264-GRP", 6),
		offer("Some.Show.S01E02.1080p.WEB-DL.H264-GOOD", 2),
		offer("Some.Show.S02E01.1080p.WEB-DL.H264-GRP", 2),
	} {
		list = append(list, r.judge(x))
	}
	r.sort(list)
	var got []string
	for _, c := range choose(list) {
		got = append(got, c.Label)
	}
	if s := strings.Join(got, "; "); s != "Some Show S01E02; Some Show S01E01; Some Show S02E01" {
		t.Error(s) // the better scored episode wins over the pack
	}
}

func TestDocuments(t *testing.T) {
	c := download.Config{Password: "secret", APIKey: ""}
	was := c
	mask(&c)
	if c.Password != secretMask || c.APIKey != "" {
		t.Error(c)
	}
	unmask(&c, &was)
	if c.Password != "secret" {
		t.Error(c)
	}
	if lo, hi, err := span("5-"); err != nil || lo != 5 || !math.IsInf(hi, 1) {
		t.Error(lo, hi, err)
	}
}
