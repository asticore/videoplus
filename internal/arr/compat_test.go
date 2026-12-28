package arr_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// The answers look like Radarr and Sonarr to their phone apps.
func TestCompat(t *testing.T) {
	w := newWorld(t)
	admin := w.token
	var key struct{ Key string }
	w.do("POST", "/api/me/keys", map[string]string{"name": "phone"}, 201, &key)
	w.token = ""
	w.do("GET", "/api/arr/radarr/api/v3/system/status", nil, 401, nil)
	get := func(path string, out any) {
		t.Helper()
		sep := "?"
		for _, c := range path {
			if c == '?' {
				sep = "&"
			}
		}
		res, err := http.Get(w.url + "/api/arr/" + path + sep + "apikey=" + key.Key)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("%s = %d", path, res.StatusCode)
		}
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatal(path, err)
		}
	}
	var status map[string]any
	get("radarr/api/v3/system/status", &status)
	if status["appName"] != "Radarr" {
		t.Error(status)
	}
	var roots, profs []map[string]any
	get("radarr/api/v3/rootfolder", &roots)
	get("radarr/api/v3/qualityprofile", &profs)
	if len(roots) != 1 || len(profs) < 4 {
		t.Fatal(roots, profs)
	}

	w.token = key.Key
	var movie map[string]any
	w.do("POST", "/api/arr/radarr/api/v3/movie", map[string]any{"tmdbId": 603, "qualityProfileId": profs[0]["id"], "rootFolderPath": roots[0]["path"], "monitored": true, "title": "ignored"}, 200, &movie)
	if movie["title"] != "The Matrix" || movie["tmdbId"] != 603.0 {
		t.Fatal(movie)
	}
	id := int64(movie["id"].(float64))
	movie["monitored"] = false
	w.do("PUT", fmt.Sprintf("/api/arr/radarr/api/v3/movie/%d", id), movie, 200, &movie)
	var movies []map[string]any
	get("radarr/api/v3/movie", &movies)
	if len(movies) != 1 || movies[0]["monitored"] != false {
		t.Fatal(movies)
	}
	var series []map[string]any
	get("sonarr/api/v3/series", &series)
	if len(series) != 0 {
		t.Error(series)
	}
	w.do("POST", "/api/arr/sonarr/api/v3/series", map[string]any{"tvdbId": 0, "tmdbId": 77, "addOptions": map[string]any{"monitor": "all"}}, 200, &movie)
	var eps []map[string]any
	get(fmt.Sprintf("sonarr/api/v3/episode?seriesId=%v", movie["id"]), &eps)
	if len(eps) != 6 || eps[0]["episodeNumber"] != 1.0 {
		t.Fatal(eps)
	}
	var page struct {
		TotalRecords int `json:"totalRecords"`
		Records      []map[string]any
	}
	get("sonarr/api/v3/wanted/missing", &page)
	if page.TotalRecords != 6 {
		t.Error(page.TotalRecords)
	}
	get("radarr/api/v3/queue", &page)
	get("radarr/api/v3/history", &page)
	var list []map[string]any
	get("radarr/api/v3/health", &list)
	get("radarr/api/v3/calendar?start=1999-01-01&end=1999-12-31", &list)
	if len(list) != 1 {
		t.Error(list)
	}
	w.do("POST", "/api/arr/radarr/api/v3/command", map[string]any{"name": "MoviesSearch", "movieIds": []int64{id}}, 200, nil)
	w.do("POST", "/api/arr/radarr/api/v3/command", map[string]any{"name": "Backup"}, 400, nil)
	w.do("DELETE", fmt.Sprintf("/api/arr/radarr/api/v3/movie/%d", id), nil, 200, nil)
	w.token = admin
	w.do("GET", fmt.Sprintf("/api/arr/titles/%d", id), nil, 404, nil)
}
