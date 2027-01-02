package arr_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/library"
)

// answers makes a stand-in for web services from fixed answers by path.
func answers(m map[string]string) func(http.ResponseWriter, *http.Request) bool {
	return func(rw http.ResponseWriter, r *http.Request) bool {
		a, ok := m[r.URL.Path]
		if ok {
			fmt.Fprint(rw, a)
		}
		return ok
	}
}

func put(t *testing.T, data []byte, parts ...string) {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (w *world) lib(kind string) int64 {
	var all []library.Library
	w.do("GET", "/api/libraries", nil, 200, &all)
	return all[slices.IndexFunc(all, func(l library.Library) bool { return l.Kind == kind })].ID
}

// age makes what is on the leaving list two days older.
func (w *world) age() {
	w.t.Helper()
	d, err := sql.Open("sqlite", config.Config{DataDir: w.data}.DBPath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		w.t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`UPDATE arr_leaving SET since = since - 2 * 86400000`); err != nil {
		w.t.Fatal(err)
	}
}

func TestLists(t *testing.T) {
	w := newWorld(t)
	w.extra = answers(map[string]string{
		"/trakt/users/me/watchlist/movies": `[{"type":"movie","movie":{"title":"The Matrix","year":1999,"ids":{"trakt":1,"imdb":"tt0133093","tmdb":603}}}]`,
		"/tmdb/list/9":                     `{"items":[{"id":603,"media_type":"movie","title":"The Matrix","release_date":"1999-03-31"},{"id":77,"media_type":"tv","name":"Some Show"}],"total_pages":1}`,
		"/anilist":                         `{"data":{"MediaListCollection":{"lists":[{"entries":[{"media":{"format":"MOVIE","title":{"romaji":"Matorikkusu","english":"The Matrix"},"startDate":{"year":1999}}},{"media":{"format":"TV","title":{"romaji":"X"}}}]}]}}}`,
		"/mal/users/me/animelist":          `{"data":[{"node":{"title":"The Matrix","media_type":"movie","start_date":"1999-03-31"}}]}`,
		"/watch.rss":                       `<rss><channel><item><title>The Matrix</title><category>movie</category><guid>imdb://tt0133093</guid></item><item><title>Some Show</title><category>show</category><guid>tvdb://5</guid></item></channel></rss>`,
		"/page":                            `<a href="https://www.themoviedb.org/movie/603">The Matrix</a>`,
		"/tmdb/find/tt0133093":             `{"movie_results":[{"id":603}]}`,
	})
	csv := "Position,Const,Title,Title Type\n1,tt0133093,The Matrix,Movie\n2,tt0944947,Other,TV Series\n"
	for _, l := range []arr.List{
		{Source: "trakt", Address: "https://trakt.tv/users/me/watchlist", Key: "id"},
		{Source: "tmdb", Address: "https://www.themoviedb.org/list/9"},
		{Source: "anilist", Address: "me"},
		{Source: "mal", Address: "me", Key: "id"},
		{Source: "plex", Address: w.web.URL + "/watch.rss"},
		{Source: "web", Address: w.web.URL + "/page"},
		{Source: "imdb", CSV: csv},
	} {
		l.Name, l.Kind, l.Enabled = l.Source, "movies", true
		var made, ran arr.List
		w.do("POST", "/api/arr/lists", l, 201, &made)
		w.do("POST", fmt.Sprintf("/api/arr/lists/%d/run", made.ID), nil, 200, &ran)
		// The first list can also be read by the background round that runs at
		// start, which then adds the title itself. The titles below show it.
		if ran.LastCount > 1 || ran.LastError != "" {
			t.Errorf("%s: %+v", l.Source, ran)
			continue
		}
		var all []arr.Title
		w.do("GET", "/api/arr/titles?kind=movies", nil, 200, &all)
		if len(all) != 1 || all[0].Title != "The Matrix" {
			t.Fatal(l.Source, all)
		}
		// What was deleted stays away until it is allowed again.
		w.do("DELETE", fmt.Sprintf("/api/arr/titles/%d", all[0].ID), nil, 204, nil)
		w.do("POST", fmt.Sprintf("/api/arr/lists/%d/run", made.ID), nil, 200, &ran)
		if ran.LastCount != 0 {
			t.Errorf("%s added a deleted title", l.Source)
		}
		var no []arr.Excluded
		w.do("GET", "/api/arr/excluded", nil, 200, &no)
		if len(no) != 1 {
			t.Fatal(no)
		}
		w.do("DELETE", "/api/arr/excluded?kind=movies&title=The%20Matrix", nil, 204, nil)
	}
}

func TestSort(t *testing.T) {
	w := newWorld(t)
	w.extra = answers(map[string]string{"/tmdb/search/tv": `{"results":[{"id":77,"name":"Some Show","first_air_date":"2020-01-01"}]}`})
	mess := t.TempDir()
	put(t, video(t, 720), mess, "The.Matrix.1999.720p.WEB-DL.H264-GRP.mkv")
	put(t, []byte("sub"), mess, "The.Matrix.1999.720p.WEB-DL.H264-GRP.en.srt")
	put(t, video(t, 720), mess, "stuff", "Some.Show.S01E02.720p.HDTV.x264-A.mkv")
	put(t, []byte("x"), mess, "stuff", "sample.mkv")
	put(t, []byte("x"), mess, "notes.txt")
	before := w.files(mess)

	var p arr.SortPlan
	w.do("POST", "/api/arr/sort/preview", arr.SortInput{Path: mess, How: "move"}, 200, &p)
	var chosen []string
	for _, r := range p.Rows {
		if r.Problem == "" {
			chosen = append(chosen, r.Source)
			if !r.Sure {
				t.Errorf("%+v", r)
			}
		}
	}
	if len(p.Rows) != 3 || len(chosen) != 2 || !slices.Equal(w.files(mess), before) {
		t.Fatalf("%+v", p.Rows)
	}
	w.do("POST", "/api/arr/sort", arr.SortRun{ID: p.ID, Sources: chosen}, 204, nil)
	const film = "The Matrix (1999) {tmdb-603}/The Matrix (1999) [WEBDL-720p]-GRP"
	w.until("they are sorted", func() bool {
		return exists(w.movies, film+".mkv") && exists(w.movies, film+".en.srt") && len(w.files(w.tv)) == 1
	})
	var b []arr.Batch
	w.until("it is listed", func() bool { w.do("GET", "/api/arr/sort", nil, 200, &b); return len(b) == 1 && b[0].Files == 3 })
	w.until("it can be undone", func() bool {
		w.do("GET", "/api/arr/sort", nil, 200, &b)
		if !b[0].Undone {
			w.do("POST", fmt.Sprintf("/api/arr/sort/%d/undo", b[0].ID), nil, 204, nil)
		}
		return b[0].Undone
	})
	if got := w.files(mess); !slices.Equal(got, before) || len(w.files(w.movies))+len(w.files(w.tv)) != 0 {
		t.Error(got, w.files(w.movies), w.files(w.tv))
	}
}

func TestRenameAll(t *testing.T) {
	w := newWorld(t)
	put(t, video(t, 720), w.movies, "matrix", "The.Matrix.1999.720p.WEB-DL.H264-GRP.mkv")
	w.scanned(w.lib("movies"))
	var m arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "movies", IDs: map[string]string{"tmdb": "603"}}, 201, &m)
	if m.Have != 1 || m.Path != "matrix" {
		t.Fatalf("%+v", m)
	}
	var p arr.SortPlan
	w.do("GET", "/api/arr/rename/preview", nil, 200, &p)
	if len(p.Rows) != 1 || p.Rows[0].Problem != "" {
		t.Fatalf("%+v", p)
	}
	w.do("POST", "/api/arr/sort", arr.SortRun{ID: p.ID, Sources: []string{p.Rows[0].Source}}, 204, nil)
	const now = "matrix/The Matrix (1999) [WEBDL-720p]-GRP.mkv"
	w.until("it is renamed", func() bool { return exists(w.movies, now) && w.title(m.ID).UnitList[0].File.Rel == now })
	w.scanned(w.lib("movies"))
	if d := w.title(m.ID); d.Have != 1 {
		t.Errorf("%+v", d)
	}
}

func TestRequests(t *testing.T) {
	w := newWorld(t)
	w.extra = answers(map[string]string{
		"/tmdb/trending/movie/week": `{"results":[{"id":603,"title":"The Matrix","release_date":"1999-03-31"}],"total_pages":3}`,
		"/tmdb/search/tv":           `{"results":[{"id":77,"name":"Some Show","first_air_date":"2020-01-01"}]}`,
	})
	admin := w.token
	as := func(name string) {
		w.do("POST", "/api/users", auth.UserInput{Name: name, Email: strings.ToLower(name) + "@example.com", Password: "password1", Role: "member", AllLibraries: true}, 201, nil)
		w.token = ""
		var in auth.Login
		w.do("POST", "/api/auth/login", auth.Credentials{Name: name, Password: "password1"}, 200, &in)
		w.token = in.Token
	}
	w.do("PUT", "/api/arr/request-limits/0", arr.RequestLimit{Allowed: true, Limits: map[string]int{"tv": 1}}, 204, nil)
	as("Sam")
	sam := w.token
	w.do("GET", "/api/arr/titles", nil, 403, nil)
	var page arr.DiscoverPage
	w.do("GET", "/api/arr/discover?kind=movies&list=trending", nil, 200, &page)
	if len(page.Titles) != 1 || page.Pages != 3 || page.Titles[0].State != "" {
		t.Fatalf("%+v", page)
	}
	var d arr.DiscoverDetail
	w.do("GET", "/api/arr/discover/title?kind=tv&source=tmdb&id=77", nil, 200, &d)
	if len(d.Seasons) != 2 || d.Seasons[1].Units != 3 {
		t.Fatalf("%+v", d)
	}
	var movie, show arr.Request
	w.do("POST", "/api/arr/requests", arr.RequestInput{Kind: "movies", IDs: map[string]string{"tmdb": "603"}}, 201, &movie)
	w.do("POST", "/api/arr/requests", arr.RequestInput{Kind: "movies", IDs: map[string]string{"tmdb": "603"}}, 409, nil)
	w.do("POST", "/api/arr/requests", arr.RequestInput{Kind: "tv", IDs: map[string]string{"tmdb": "77"}, Seasons: []int{2}}, 201, &show)
	w.do("POST", "/api/arr/requests", arr.RequestInput{Kind: "tv", IDs: map[string]string{"tmdb": "78"}}, 429, nil)
	w.do("POST", fmt.Sprintf("/api/arr/requests/%d/answer", movie.ID), arr.Answer{Approve: true}, 403, nil)

	w.token = admin
	w.do("POST", fmt.Sprintf("/api/arr/requests/%d/answer", movie.ID), arr.Answer{Reason: "Seen it"}, 200, &movie)
	w.do("POST", fmt.Sprintf("/api/arr/requests/%d/answer", show.ID), arr.Answer{Approve: true}, 200, &show)
	if movie.Status != "declined" || show.Status != "approved" || show.TitleID == nil || show.Units != 3 {
		t.Fatalf("%+v %+v", movie, show)
	}
	for _, u := range w.title(*show.TitleID).UnitList {
		if u.Monitored != (u.Season == 2) {
			t.Errorf("%+v", u)
		}
	}
	// Somebody else sees nothing of it, and one with approval gets it at once.
	as("Kim")
	var l []arr.Request
	w.do("GET", "/api/arr/requests", nil, 200, &l)
	if len(l) != 0 {
		t.Error(l)
	}
	w.do("DELETE", fmt.Sprintf("/api/arr/requests/%d", movie.ID), nil, 404, nil)
	kim := w.token
	w.token = admin
	var c arr.RequestSettings
	w.do("GET", "/api/arr/request-limits", nil, 200, &c)
	i := slices.IndexFunc(c.People, func(p arr.PersonLimit) bool { return p.Name == "Kim" })
	w.do("PUT", fmt.Sprintf("/api/arr/request-limits/%d", c.People[i].UserID), arr.RequestLimit{Allowed: true, Auto: true}, 204, nil)
	w.token = kim
	w.do("POST", "/api/arr/requests", arr.RequestInput{Kind: "movies", IDs: map[string]string{"tmdb": "603"}}, 201, &movie)
	if movie.Status != "approved" {
		t.Errorf("%+v", movie)
	}
	w.token = sam
	w.do("GET", "/api/arr/requests", nil, 200, &l)
	if len(l) != 2 || l[0].User != "Sam" {
		t.Error(l)
	}
	w.token = admin
}

func TestCleanup(t *testing.T) {
	w := newWorld(t)
	put(t, video(t, 720), w.movies, "matrix", "The.Matrix.1999.720p.WEB-DL.H264-GRP.mkv")
	w.scanned(w.lib("movies"))
	var m arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "movies", IDs: map[string]string{"tmdb": "603"}}, 201, &m)
	c := arr.Cleanup{Name: "Old", Enabled: true, Kind: "movies", Action: "delete", Days: 1}
	w.do("POST", "/api/arr/cleanups", c, 400, nil) // no conditions would match all
	c.Conditions = []arr.CleanupIf{{Field: "watched", Value: "0"}, {Field: "older", Value: "2005"}}
	var l []arr.Leaving
	w.do("POST", "/api/arr/cleanups/preview", c, 200, &l)
	if len(l) != 0 {
		t.Fatal("it was not watched yet", l)
	}
	w.do("PUT", fmt.Sprintf("/api/items/%d/watched", m.ItemID), map[string]bool{"completed": true}, 204, nil)
	w.do("POST", "/api/arr/cleanups/preview", c, 200, &l)
	if len(l) != 1 {
		t.Fatal(l)
	}
	w.do("POST", "/api/arr/cleanups", c, 201, &c)
	w.do("POST", "/api/arr/cleanups/run", nil, 204, nil)
	w.do("GET", "/api/arr/leaving", nil, 200, &l)
	if len(l) != 1 || l[0].At < time.Now().UnixMilli() || w.title(m.ID).Have != 1 {
		t.Fatalf("%+v", l)
	}
	w.age()
	w.do("PUT", fmt.Sprintf("/api/arr/leaving/%d", m.ID), arr.KeepInput{RuleID: c.ID, Keep: true}, 204, nil)
	w.age()
	w.do("POST", "/api/arr/cleanups/run", nil, 204, nil)
	if w.title(m.ID).Have != 1 {
		t.Fatal("a title that was kept is gone")
	}
	w.do("PUT", fmt.Sprintf("/api/arr/leaving/%d", m.ID), arr.KeepInput{RuleID: c.ID}, 204, nil)
	w.age()
	// Being due is not enough: nothing goes until it is confirmed.
	w.do("POST", "/api/arr/cleanups/run", nil, 204, nil)
	if w.title(m.ID).Have != 1 {
		t.Fatal("a title was removed without confirmation")
	}
	w.do("POST", "/api/arr/leaving/remove", []arr.LeavingRef{{TitleID: m.ID, RuleID: c.ID}}, 204, nil)
	w.do("GET", fmt.Sprintf("/api/arr/titles/%d", m.ID), nil, 404, nil)
	var bin []arr.Recycled
	w.do("GET", "/api/arr/recycled", nil, 200, &bin)
	if len(bin) != 1 {
		t.Fatal(bin)
	}
	w.do("POST", fmt.Sprintf("/api/arr/recycled/%d/restore", bin[0].ID), nil, 204, nil)
	if !exists(w.movies, "matrix", "The.Matrix.1999.720p.WEB-DL.H264-GRP.mkv") {
		t.Error(w.files(w.movies))
	}
}

func TestGuides(t *testing.T) {
	w := newWorld(t)
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	a := tar.NewWriter(z)
	for name, body := range map[string]string{
		"radarr/quality-profiles/hd.json": `{"trash_id":"p1","name":"HD Bluray + WEB","trash_description":"Good<br>stuff","trash_score_set":"set","upgradeAllowed":true,"cutoff":"Bluray-1080p","minFormatScore":0,"cutoffFormatScore":9000,"minUpgradeFormatScore":1,"language":"Original",
			"items":[{"name":"Bluray-1080p","allowed":true},{"name":"WEB 1080p","allowed":true,"items":["WEBRip-1080p","WEBDL-1080p"]},{"name":"Bluray-720p","allowed":true},{"name":"Raw-HD","allowed":false},{"name":"DVD-R","allowed":false},{"name":"SDTV","allowed":false},{"name":"Unknown","allowed":false}],"formatItems":{"Tier":"f1"}}`,
		"sonarr/quality-profiles/web.json": `{"trash_id":"p2","name":"WEB-1080p","upgradeAllowed":true,"cutoff":"WEB 1080p","items":[{"name":"WEB 1080p","allowed":true,"items":["WEBRip-1080p","WEBDL-1080p"]},{"name":"Bluray-2160p Remux","allowed":false},{"name":"SDTV","allowed":false}],"formatItems":{"Tier":"f3"}}`,
		"radarr/cf/tier.json":              `{"trash_id":"f1","name":"Tier","trash_scores":{"default":1,"set":1800},"specifications":[{"name":"b","implementation":"SourceSpecification","negate":false,"required":true,"fields":{"value":9}},{"name":"g","implementation":"ReleaseGroupSpecification","negate":false,"required":false,"fields":{"value":"^(GRP)$"}}]}`,
		"radarr/cf/bad.json":               `{"trash_id":"f2","name":"BR-DISK","trash_scores":{"default":-10000},"specifications":[{"name":"b","implementation":"QualityModifierSpecification","negate":false,"required":true,"fields":{"value":4}}]}`,
		"sonarr/cf/tier.json":              `{"trash_id":"f3","name":"Tier","trash_scores":{"default":1700},"specifications":[{"name":"b","implementation":"SourceSpecification","negate":true,"required":true,"fields":{"value":7}}]}`,
		"radarr/cf-groups/unwanted.json":   `{"name":"Unwanted","default":"true","custom_formats":[{"name":"BR-DISK","trash_id":"f2","required":true}],"quality_profiles":{"include":{"HD Bluray + WEB":"p1"}}}`,
	} {
		if err := a.WriteHeader(&tar.Header{Name: "Guides-master/docs/json/" + name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		a.Write([]byte(body))
	}
	a.Close()
	z.Close()
	w.extra = answers(map[string]string{"/guides.tar.gz": buf.String()})
	var l []arr.GuideProfile
	w.do("GET", "/api/arr/guides", nil, 200, &l)
	if len(l) != 2 || l[0].About != "Good stuff" {
		t.Fatalf("%+v", l)
	}
	var p, tv arr.Profile
	w.do("POST", "/api/arr/guides/p1", nil, 200, &p)
	w.do("POST", "/api/arr/guides/p1", nil, 200, &p) // twice is an update
	w.do("POST", "/api/arr/guides/p2", nil, 200, &tv)
	top := p.Steps[len(p.Steps)-1]
	if top.Name != "Bluray-1080p" || p.Cutoff != "Bluray-1080p" || p.Scores["Tier"] != 1800 || p.Scores["BR-DISK"] != -10000 || p.Language != "original" || p.CutoffScore != 9000 {
		t.Errorf("%+v", p)
	}
	if tv.Steps[len(tv.Steps)-1].Name != "WEB 1080p" || tv.Scores["Tier (TV)"] != 1700 && len(tv.Scores) != 1 {
		t.Errorf("%+v", tv)
	}
	var f []arr.Format
	w.do("GET", "/api/arr/formats", nil, 200, &f)
	if len(f) != 3 || !strings.HasPrefix(f[2].Name, "Tier (") || f[2].Conditions[0].Type != "modifier" {
		t.Errorf("%+v", f)
	}
}

func TestSubtitles(t *testing.T) {
	w := newWorld(t)
	const name = "The.Matrix.1999.720p.WEB-DL.H264-GRP"
	put(t, video(t, 720), w.movies, "matrix", name+".mkv")
	put(t, []byte("1\n00:00:00,000 --> 00:00:01,000\nHallo\n"), w.movies, "matrix", name+".de.srt")
	var asked []string
	w.extra = func(rw http.ResponseWriter, r *http.Request) bool {
		row := func(id int, lang, rel, more string) string {
			return fmt.Sprintf(`{"attributes":{"language":%q,"release":%q,"download_count":5,"files":[{"file_id":%d,"file_name":"x.srt"}]%s}}`, lang, rel, id, more)
		}
		switch r.URL.Path {
		case "/subs/subtitles":
			asked = append(asked, r.URL.RawQuery)
			fmt.Fprint(rw, `{"data":[`+strings.Join([]string{row(1, "en", "The.Matrix.1999.1080p.BluRay.x264-OTHER", ""), row(2, "en", name, ""), row(3, "en", name, `,"foreign_parts_only":true`), row(4, "pt-PT", "The.Matrix.1999.HDCAM-X", `,"machine_translated":true`)}, ",")+`]}`)
		case "/subs/login":
			fmt.Fprint(rw, `{"token":"tok","base_url":"evil.example"}`)
		case "/subs/download":
			if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("Api-Key") != "k" {
				rw.WriteHeader(401)
			}
			fmt.Fprintf(rw, `{"link":"%s/file.srt","remaining":9}`, w.web.URL)
		case "/file.srt":
			fmt.Fprint(rw, "1\n00:00:01,000 --> 00:00:02,000\nHello\n")
		default:
			return false
		}
		return true
	}
	put(t, video(t, 720), w.movies, "heat", "Heat.1995.mkv")
	w.scanned(w.lib("movies"))
	var m arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "movies", IDs: map[string]string{"tmdb": "603"}}, 201, &m)
	var page library.Page
	w.do("GET", "/api/items?search=Heat", nil, 200, &page)
	var heat library.ItemDetail
	w.do("GET", fmt.Sprintf("/api/items/%d", page.Items[0].ID), nil, 200, &heat)
	loose := heat.Files[0].ID
	path := fmt.Sprintf("/api/arr/library/%d/subtitles", loose)
	w.do("GET", path+"?language=en", nil, 400, nil) // no account yet
	w.do("PUT", "/api/arr/subtitles/settings", arr.SubtitleSettings{Enabled: true, Languages: []string{"en"}}, 400, nil)
	w.do("PUT", "/api/arr/subtitles/settings", arr.SubtitleSettings{Enabled: true, Languages: []string{"en", "de", "pt"}, APIKey: "k", Username: "u", Password: "p", MinScore: 60, Sync: true, UpgradeDays: 14}, 204, nil)
	en := filepath.Join(w.movies, "matrix", name+".en.srt")
	w.until("it has English subtitles", func() bool { return exists(en) })
	var l []arr.FileSubtitles
	w.until("they are listed", func() bool {
		w.do("GET", fmt.Sprintf("/api/arr/titles/%d/subtitles", m.ID), nil, 200, &l)
		return len(l) == 1 && len(l[0].Have) == 2
	})
	if len(l[0].Missing) != 1 || l[0].Missing[0] != "pt" || l[0].Have[0].Name != name {
		t.Fatalf("%+v", l)
	}
	if !strings.Contains(asked[0], "imdb_id=133093&languages=en%2Cpt-pt") {
		t.Error(asked)
	}
	// The player can also get subtitles for a file that is not on the list.
	var found []arr.FoundSubtitle
	w.do("GET", path+"?language=en", nil, 200, &found)
	w.do("POST", path, arr.SubtitlePick{Ref: found[0].Ref, Language: "en", Score: 100}, 204, nil)
	if !exists(w.movies, "heat", "Heat.1995.en.srt") {
		t.Error(w.files(w.movies))
	}
	w.do("POST", path, arr.SubtitlePick{Ref: found[0].Ref, Language: "en", Score: 100}, 409, nil)
	// Moving the times and deleting only work on what was downloaded.
	var h arr.HadSubtitle
	w.do("POST", fmt.Sprintf("/api/arr/subtitles/%d/shift", l[0].Have[0].ID), arr.ShiftInput{Ms: 500}, 200, &h)
	raw, err := os.ReadFile(en)
	if err != nil || h.Shift != 500 || !strings.Contains(string(raw), "00:00:01,500 --> 00:00:02,500") {
		t.Errorf("%+v %s", h, raw)
	}
	w.do("POST", fmt.Sprintf("/api/arr/files/%d/subtitles", l[0].FileID), arr.SubtitlePick{Ref: "1", Language: "de", Score: 50}, 409, nil)
	w.do("DELETE", fmt.Sprintf("/api/arr/subtitles/%d", h.ID), nil, 204, nil)
	if exists(en) || !exists(w.movies, "matrix", name+".de.srt") {
		t.Error(w.files(w.movies))
	}
}
