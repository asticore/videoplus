package arr_test

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/library"
)

// userToken logs in as a person made by the test, and keeps the admin token.
func userToken(w *world, name string) string {
	w.t.Helper()
	admin := w.token
	w.token = ""
	defer func() { w.token = admin }()
	var in auth.Login
	w.do("POST", "/api/auth/login", auth.Credentials{Name: name, Password: "password1"}, 200, &in)
	return in.Token
}

// itemFor reads an item as one person.
func itemFor(w *world, token string, id int64) library.Item {
	w.t.Helper()
	admin := w.token
	w.token = token
	defer func() { w.token = admin }()
	var d library.ItemDetail
	w.do("GET", fmt.Sprintf("/api/items/%d", id), nil, 200, &d)
	return d.Item
}

// TestMove takes over a Radarr: its titles, profile, source, download program,
// release rule and history.
func TestMove(t *testing.T) {
	w := newWorld(t)
	// Radarr's answers, by path under /api/v3. The source and the download
	// program point at this test server, so they can be checked.
	radarr := map[string]string{
		"/system/status": `{"appName":"Radarr","version":"5.2.0.1"}`,
		"/movie":         `[{"id":5,"title":"The Matrix","year":1999,"tmdbId":603,"imdbId":"tt0133093","path":"/data/movies/The Matrix (1999)","monitored":true,"qualityProfileId":4,"tags":[1]}]`,
		"/qualityprofile": `[{"id":4,"name":"Their HD","upgradeAllowed":true,"cutoff":7,"minFormatScore":0,"cutoffFormatScore":10000,"minUpgradeFormatScore":1,` +
			`"items":[{"quality":{"id":1,"name":"SDTV"},"allowed":false,"items":[]},{"quality":{"id":3,"name":"WEBDL-1080p"},"allowed":true,"items":[]},{"quality":{"id":7,"name":"Bluray-1080p"},"allowed":true,"items":[]}],` +
			`"formatItems":[{"format":7,"score":1500}]}]`,
		"/customformat": `[{"id":7,"name":"Their Tier","specifications":[` +
			`{"name":"Source","implementation":"SourceSpecification","negate":false,"required":true,"fields":{"value":9}},` +
			`{"name":"Group","implementation":"ReleaseGroupSpecification","negate":false,"required":false,"fields":{"value":"^(GRP)$"}}]}]`,
		"/indexer": fmt.Sprintf(`[{"id":1,"name":"Radarr Tracker","implementation":"Torznab","protocol":"torrent","priority":1,"enable":true,"enableRss":true,"enableAutomaticSearch":true,`+
			`"fields":[{"name":"baseUrl","value":%q},{"name":"apiPath","value":"/api"},{"name":"apiKey","value":"ixkey"},{"name":"categories","value":[2000]}]}]`, w.web.URL+"/ix"),
		"/downloadclient": `[{"id":2,"name":"Radarr qB","implementation":"QBittorrent","protocol":"torrent","priority":1,"enable":true,"removeCompletedDownloads":true,` +
			`"fields":[{"name":"host","value":"127.0.0.1"},{"name":"port","value":` + portOf(t, w.web.URL) + `},{"name":"urlBase","value":"qbmove"},{"name":"username","value":"qbuser"},{"name":"password","value":"qbpass"},{"name":"movieCategory","value":"radarr"}]}]`,
		"/releaseprofile": `[{"name":"No CAM","enabled":true,"required":[],"ignored":["CAM","HDTS"],"tags":[]}]`,
		"/config/naming":  `{"movieFolderFormat":"{Movie Title} ({Release Year})","standardMovieFormat":"{Movie Title} ({Release Year})"}`,
		"/tag":            `[{"id":1,"label":"Kids"}]`,
		"/rootfolder":     `[{"path":"/data/movies"}]`,
		"/history": `{"totalRecords":2,"records":[` +
			`{"date":"2026-12-20T10:00:00Z","eventType":"grabbed","sourceTitle":"The.Matrix.1999.720p.WEB-DL.H264-GRP","movieId":5,"quality":{"quality":{"name":"WEBDL-720p"}},"data":{"indexer":"Radarr Tracker","size":"4000000000"}},` +
			`{"date":"2026-12-20T11:00:00Z","eventType":"movieFolderImported","sourceTitle":"The.Matrix.1999.720p.WEB-DL.H264-GRP","movieId":5,"quality":{"quality":{"name":"WEBDL-720p"}},"data":{}}]}`,
	}
	w.extra = func(rw http.ResponseWriter, r *http.Request) bool {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/radarr/api/v3/"):
			if r.Header.Get("X-Api-Key") != "radarrkey" {
				rw.WriteHeader(http.StatusUnauthorized)
				return true
			}
			body, ok := radarr[strings.TrimPrefix(p, "/radarr/api/v3")]
			if !ok {
				rw.WriteHeader(http.StatusNotFound)
				return true
			}
			fmt.Fprint(rw, body)
			return true
		case strings.HasPrefix(p, "/qbmove/"):
			switch {
			case strings.HasSuffix(p, "/app/version"):
				fmt.Fprint(rw, "v5.0.0")
			case strings.HasSuffix(p, "/torrents/info"):
				fmt.Fprint(rw, "[]")
			default:
				fmt.Fprint(rw, "Ok.")
			}
			return true
		}
		return false
	}

	var plan arr.MovePlan
	w.do("POST", "/api/arr/move/preview", arr.MoveFrom{URL: w.web.URL + "/radarr", APIKey: "radarrkey"}, 200, &plan)
	if plan.App != "Radarr" || plan.Kind != "movies" || plan.Version != "5.2.0.1" || plan.ID == "" {
		t.Fatalf("%+v", plan)
	}
	parts := map[string]int{}
	for _, x := range plan.Parts {
		parts[x.ID] = x.Count
	}
	for id, n := range map[string]int{"titles": 1, "profiles": 1, "sources": 1, "clients": 1, "rules": 1, "naming": 1, "history": 2} {
		if parts[id] != n {
			t.Errorf("part %s = %d, want %d: %+v", id, parts[id], n, plan.Parts)
		}
	}
	if len(plan.Folders) != 1 || plan.Folders[0].From != "/data/movies" || plan.Folders[0].To != w.movies {
		t.Fatalf("folders %+v", plan.Folders)
	}

	// Nothing has been changed by the preview.
	var before []arr.Title
	w.do("GET", "/api/arr/titles?kind=movies", nil, 200, &before)
	if len(before) != 0 {
		t.Fatal("the preview changed something", before)
	}

	w.do("POST", "/api/arr/move", arr.MoveRun{ID: plan.ID, Parts: []string{"profiles", "rules", "sources", "clients", "titles", "history"}, Folders: plan.Folders}, 204, nil)

	var all []arr.Title
	w.until("the title is taken over", func() bool {
		w.do("GET", "/api/arr/titles?kind=movies", nil, 200, &all)
		return len(all) == 1
	})
	var hist []arr.HistoryEntry
	w.until("the history is taken over", func() bool {
		w.do("GET", "/api/arr/history", nil, 200, &hist)
		n := 0
		for _, h := range hist {
			if h.TitleID != nil {
				n++
			}
		}
		return n >= 2
	})

	// History comes after the titles, so by now they are finished.
	w.do("GET", "/api/arr/titles?kind=movies", nil, 200, &all)
	m := all[0]
	if m.Title != "The Matrix" || m.Year != 1999 || m.Root != w.movies || !slices.Contains(m.Tags, "kids") {
		t.Errorf("title %+v", m)
	}

	var profs []arr.Profile
	w.do("GET", "/api/arr/profiles", nil, 200, &profs)
	i := slices.IndexFunc(profs, func(p arr.Profile) bool { return p.Name == "Their HD" })
	if i < 0 {
		t.Fatalf("profile is missing: %+v", profs)
	}
	if prof := profs[i]; m.ProfileID != prof.ID || prof.Cutoff != "Bluray-1080p" || prof.Scores["Their Tier"] != 1500 {
		t.Errorf("profile %+v, title uses %d", prof, m.ProfileID)
	}

	var ix []indexer.Config
	w.do("GET", "/api/arr/indexers", nil, 200, &ix)
	i = slices.IndexFunc(ix, func(x indexer.Config) bool { return x.Name == "Radarr Tracker" })
	if i < 0 || ix[i].URL != w.web.URL+"/ix/api" || !ix[i].Enabled || ix[i].Protocol != indexer.Torrent {
		t.Errorf("source %+v", ix)
	}

	var cl []download.Config
	w.do("GET", "/api/arr/clients", nil, 200, &cl)
	i = slices.IndexFunc(cl, func(c download.Config) bool { return c.Name == "Radarr qB" })
	if i < 0 || cl[i].Kind != "qbittorrent" || cl[i].URL != w.web.URL+"/qbmove" || !cl[i].Enabled {
		t.Errorf("download program %+v", cl)
	}

	var rules []arr.Rule
	w.do("GET", "/api/arr/rules", nil, 200, &rules)
	if !slices.ContainsFunc(rules, func(r arr.Rule) bool { return r.Name == "No CAM" }) {
		t.Errorf("release rule is missing: %+v", rules)
	}

	// The history lines belong to the title and keep what Radarr said.
	var grabbed, imported bool
	for _, h := range hist {
		if h.TitleID == nil || *h.TitleID != m.ID || h.Name != "The.Matrix.1999.720p.WEB-DL.H264-GRP" {
			continue
		}
		switch h.Event {
		case "grabbed":
			grabbed = true
		case "imported":
			imported = true
		}
	}
	if !grabbed || !imported {
		t.Errorf("history lines missing, grabbed %v imported %v: %+v", grabbed, imported, hist)
	}
}

// portOf is the port of a test address, as a number for JSON.
func portOf(t *testing.T, base string) string {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil || u.Port() == "" {
		t.Fatalf("unexpected test address %s", base)
	}
	return u.Port()
}

// TestWatched takes over who watched what from a Plex and a Jellyfin server.
func TestWatched(t *testing.T) {
	w := newWorld(t)
	raw := video(t, 720)
	size := int64(len(raw))
	const name = "The.Matrix.1999.720p.WEB-DL.H264-GRP"
	put(t, raw, w.movies, "matrix", name+".mkv")
	w.scanned(w.lib("movies"))
	var page library.Page
	w.do("GET", "/api/items?type=movie", nil, 200, &page)
	if len(page.Items) != 1 {
		t.Fatalf("%+v", page)
	}
	id := page.Items[0].ID

	// Plex: Carol finished the film. The owner is not taken over here.
	plex := map[string]string{
		"/plex/library/sections": `{"MediaContainer":{"size":1,"Directory":[{"key":"1","type":"movie","title":"Movies"}]}}`,
		"/plex/accounts":         `{"MediaContainer":{"size":2,"Account":[{"id":1,"name":"Owner"},{"id":2,"name":"Carol"}]}}`,
		"/plex/library/sections/1/all": fmt.Sprintf(`{"MediaContainer":{"totalSize":1,"size":1,"Metadata":[{"ratingKey":"1","title":"The Matrix","viewCount":0,"duration":8160000,`+
			`"Media":[{"Part":[{"file":"/plexmedia/Movies/matrix/%s.mkv","size":%d}]}]}]}}`, name, size),
		"/plex/status/sessions/history/all": `{"MediaContainer":{"totalSize":1,"size":1,"Metadata":[{"ratingKey":"1","accountID":2,"viewedAt":1798000000}]}}`,
	}
	// Jellyfin: Alice finished it, Bob stopped at one minute.
	mediaSource := fmt.Sprintf(`"MediaSources":[{"Path":"/jf/matrix/%s.mkv","Size":%d}]`, name, size)
	users := `[{"Id":"u-alice","Name":"Alice"},{"Id":"u-bob","Name":"Bob"}]`
	alice := fmt.Sprintf(`{"Items":[{"Id":"j1","Name":"The Matrix","Type":"Movie","RunTimeTicks":1360000000000,%s,`+
		`"UserData":{"Played":true,"PlayCount":2,"PlaybackPositionTicks":0,"LastPlayedDate":"2026-12-01T10:00:00Z"}}]}`, mediaSource)
	bob := fmt.Sprintf(`{"Items":[{"Id":"j1","Name":"The Matrix","Type":"Movie","RunTimeTicks":1360000000000,%s,`+
		`"UserData":{"Played":false,"PlayCount":0,"PlaybackPositionTicks":600000000}}]}`, mediaSource)

	w.extra = func(rw http.ResponseWriter, r *http.Request) bool {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/plex/"):
			if r.Header.Get("X-Plex-Token") != "plextok" {
				rw.WriteHeader(http.StatusUnauthorized)
				return true
			}
			body, ok := plex[p]
			if !ok { // collections are not there
				rw.WriteHeader(http.StatusNotFound)
				return true
			}
			fmt.Fprint(rw, body)
			return true
		case strings.HasPrefix(p, "/jellyfin/"):
			if r.Header.Get("X-Emby-Token") != "jfkey" {
				rw.WriteHeader(http.StatusUnauthorized)
				return true
			}
			var body string
			switch {
			case p == "/jellyfin/Users":
				body = users
			case p == "/jellyfin/Users/u-alice/Items" && r.URL.Query().Get("IncludeItemTypes") == "BoxSet":
				body = `{"Items":[]}`
			case p == "/jellyfin/Users/u-alice/Items":
				body = alice
			case p == "/jellyfin/Users/u-bob/Items":
				body = bob
			default:
				rw.WriteHeader(http.StatusNotFound)
				return true
			}
			fmt.Fprint(rw, body)
			return true
		}
		return false
	}

	// Plex.
	var plan arr.WatchedPlan
	w.do("POST", "/api/arr/watched/preview", arr.WatchedFrom{Server: "plex", URL: w.web.URL + "/plex", Token: "plextok"}, 200, &plan)
	if plan.Videos != 1 || plan.Matched != 1 || len(plan.People) != 2 || plan.People[1].Name != "Carol" || plan.People[1].ID != "2" {
		t.Fatalf("plex plan %+v", plan)
	}
	w.do("POST", "/api/arr/watched", arr.WatchedRun{ID: plan.ID, People: []arr.PersonMap{{From: "2", Name: "Carol", Password: "password1"}}, History: true}, 204, nil)
	carol := userToken(w, "Carol")
	w.until("Carol has finished it", func() bool { return itemFor(w, carol, id).Completed })

	// Jellyfin.
	plan = arr.WatchedPlan{}
	w.do("POST", "/api/arr/watched/preview", arr.WatchedFrom{Server: "jellyfin", URL: w.web.URL + "/jellyfin", Token: "jfkey"}, 200, &plan)
	if plan.Videos != 1 || plan.Matched != 1 || len(plan.People) != 2 || plan.People[0].Name != "Alice" || plan.People[1].Name != "Bob" {
		t.Fatalf("jellyfin plan %+v", plan)
	}
	w.do("POST", "/api/arr/watched", arr.WatchedRun{ID: plan.ID, People: []arr.PersonMap{
		{From: "u-alice", Name: "Alice", Password: "password1"},
		{From: "u-bob", Name: "Bob", Password: "password1"},
	}, History: true}, 204, nil)
	alice2 := userToken(w, "Alice")
	bob2 := userToken(w, "Bob")
	w.until("Alice has finished it", func() bool { return itemFor(w, alice2, id).Completed })
	w.until("Bob is partway through", func() bool { return itemFor(w, bob2, id).Position > 0 })
	if got := itemFor(w, bob2, id); got.Completed || got.Position != 60000 {
		t.Errorf("Bob's progress %+v, want 60000 ms and not finished", got)
	}
	// Each person only gets their own progress.
	if got := itemFor(w, carol, id); !got.Completed {
		t.Errorf("Carol lost her progress: %+v", got)
	}
}
