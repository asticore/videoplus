package arr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/disk"
	"github.com/asticore/videoplus/internal/httpx"
)

// This file answers like Radarr and Sonarr version 3, so that phone apps made
// for them (nzb360, Ruddarr) work. In the app, the address is this server
// followed by /api/arr/radarr or /api/arr/sonarr, and the key is one made under
// Your account. Only what those apps ask for is here.

type obj = map[string]any

// compat is one of the two faces.
type compat struct {
	s    *Service
	app  string // radarr or sonarr
	kind string
}

// read decodes a body. Unlike httpx.Body it takes fields it does not know,
// because apps send back everything they were given.
func read(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		return httpx.BadRequest("The request body is not valid: %v", err)
	}
	return nil
}

func (s *Service) compatRoutes() []httpx.Route {
	var out []httpx.Route
	for _, c := range []compat{{s, "radarr", "movies"}, {s, "sonarr", "tv"}} {
		add := func(method, p, summary string, f func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error)) {
			out = append(out, httpx.Route{Method: method, Path: "/api/arr/" + c.app + "/api/v3/" + p, Access: httpx.Public, Summary: c.app + " compatible: " + summary,
				Handle: func(w http.ResponseWriter, r *http.Request) error {
					if k := r.URL.Query().Get("apikey"); k != "" && r.Header.Get("X-Api-Key") == "" {
						r.Header.Set("X-Api-Key", k)
					}
					u, ok, err := s.auth.Authenticate(r)
					if err != nil {
						return err
					}
					if !ok {
						return httpx.Unauthorized("Use an API key from Your account.")
					}
					if !u.Admin() {
						return httpx.Forbidden("Only an admin can manage downloads.")
					}
					res, err := f(w, r.WithContext(auth.WithUser(r.Context(), u)), u)
					if err != nil {
						return err
					}
					if res == nil {
						res = obj{}
					}
					return httpx.JSON(w, res)
				}})
		}
		c.routes(add)
	}
	return out
}

type adder func(method, p, summary string, f func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error))

func pathID(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return n
}

func (c compat) routes(add adder) {
	s := c.s
	add("GET", "system/status", "status", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		return obj{"appName": map[string]string{"radarr": "Radarr", "sonarr": "Sonarr"}[c.app], "instanceName": "Video Plus", "version": map[string]string{"radarr": "5.14.0.9383", "sonarr": "4.0.11.2680"}[c.app],
			"urlBase": "/api/arr/" + c.app, "authentication": "apikey", "isProduction": true, "startupPath": "/", "appData": "/"}, nil
	})
	add("GET", "health", "problems", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		l, _, err := s.health(r.Context())
		out := []obj{}
		for _, p := range l {
			out = append(out, obj{"source": "Video Plus", "type": "warning", "message": p.Text, "wikiUrl": ""})
		}
		return out, err
	})
	add("GET", "qualityprofile", "quality profiles", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		all, err := profiles.list(r.Context(), s.db)
		out := []obj{}
		k, _ := kindOf(c.kind)
		for _, p := range all {
			if p.Kind != c.kind {
				continue
			}
			items := []obj{}
			for _, st := range p.Steps {
				for _, q := range st.Qualities {
					items = append(items, obj{"quality": quality(k, q), "items": []obj{}, "allowed": st.Allowed})
				}
			}
			out = append(out, obj{"id": p.ID, "name": p.Name, "upgradeAllowed": p.Upgrades, "cutoff": quality(k, p.Cutoff)["id"], "items": items})
		}
		return out, err
	})
	add("GET", "languageprofile", "language profiles", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		return []obj{{"id": 1, "name": "Any"}}, nil
	})
	add("GET", "rootfolder", "library folders", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		return c.roots(r.Context(), u)
	})
	add("GET", "diskspace", "free space", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		roots, err := c.roots(r.Context(), u)
		out := []obj{}
		for _, x := range roots {
			out = append(out, obj{"path": x["path"], "label": "", "freeSpace": x["freeSpace"], "totalSpace": x["freeSpace"]})
		}
		return out, err
	})
	add("GET", "tag", "tags", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		tags, err := c.tags(r.Context(), u)
		out := []obj{}
		for i, t := range tags {
			out = append(out, obj{"id": i + 1, "label": t})
		}
		return out, err
	})

	base := map[string]string{"radarr": "movie", "sonarr": "series"}[c.app]
	add("GET", base, "titles", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		ts, err := s.titles(r.Context(), u, `t.kind = ?`, c.kind)
		if err != nil {
			return nil, err
		}
		return c.many(r.Context(), u, ts)
	})
	add("GET", base+"/lookup", "search for titles to add", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		term := strings.TrimSpace(r.URL.Query().Get("term"))
		k, _ := kindOf(c.kind)
		if term == "" {
			return []obj{}, nil
		}
		found, err := k.Lookup(r.Context(), s, term)
		if err != nil {
			return nil, unavailable(r.Context(), err)
		}
		out := []obj{}
		for _, i := range found {
			x := Title{Info: i, Kind: c.kind}
			if t, err := s.byID(r.Context(), c.kind, i.IDs); err == nil {
				x = t
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			m, err := c.title(r.Context(), u, x, nil, nil)
			if err != nil {
				return nil, err
			}
			out = append(out, m)
		}
		return out, nil
	})
	add("GET", base+"/{id}", "one title", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		t, err := c.one(r.Context(), u, pathID(r))
		if err != nil {
			return nil, err
		}
		l, err := c.many(r.Context(), u, []Title{t})
		if err != nil {
			return nil, err
		}
		return l[0], nil
	})
	add("POST", base, "follow a title", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		var in struct {
			TMDB    int64  `json:"tmdbId"`
			TVDB    int64  `json:"tvdbId"`
			Profile int64  `json:"qualityProfileId"`
			Root    string `json:"rootFolderPath"`
			Series  string `json:"seriesType"`
			Watched *bool  `json:"monitored"`
			Options struct {
				Movie   bool   `json:"searchForMovie"`
				Missing bool   `json:"searchForMissingEpisodes"`
				Monitor string `json:"monitor"`
			} `json:"addOptions"`
		}
		if err := read(w, r, &in); err != nil {
			return nil, err
		}
		n := func(i int64) string { return strconv.FormatInt(i, 10) }
		ids := idsOf("tmdb", n(in.TMDB), "tvdb", n(in.TVDB))
		if len(ids) == 0 {
			return nil, httpx.BadRequest("Choose a title.")
		}
		lib, root, err := c.folder(r.Context(), u, in.Root)
		if err != nil {
			return nil, err
		}
		monitor := map[string]string{"all": "all", "missing": "missing", "future": "future", "firstSeason": "first", "latestSeason": "latest", "lastSeason": "latest", "none": "none"}[in.Options.Monitor]
		if in.Watched != nil && !*in.Watched {
			monitor = "none"
		}
		t, err := s.Add(r.Context(), u, NewTitle{Kind: c.kind, IDs: ids, LibraryID: lib, Root: root, ProfileID: in.Profile, Series: in.Series, Monitor: monitor, Search: in.Options.Movie || in.Options.Missing})
		if err != nil {
			return nil, unavailable(r.Context(), err)
		}
		return c.title(r.Context(), u, t, nil, nil)
	})
	update := func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		var in struct {
			ID      int64  `json:"id"`
			Watched *bool  `json:"monitored"`
			Profile int64  `json:"qualityProfileId"`
			Series  string `json:"seriesType"`
			Seasons []struct {
				Number  int  `json:"seasonNumber"`
				Watched bool `json:"monitored"`
			} `json:"seasons"`
		}
		if err := read(w, r, &in); err != nil {
			return nil, err
		}
		if n := pathID(r); n != 0 {
			in.ID = n
		}
		t, err := c.one(r.Context(), u, in.ID)
		if err != nil {
			return nil, err
		}
		if in.Watched != nil {
			t.Monitored = *in.Watched
		}
		if in.Profile != 0 {
			if p, err := profiles.get(r.Context(), s.db, in.Profile); err != nil || p.Kind != c.kind {
				return nil, httpx.BadRequest("That profile does not fit.")
			}
			t.ProfileID = in.Profile
		}
		if slices.Contains([]string{"standard", "daily", "anime"}, in.Series) {
			t.Series = in.Series
		}
		if err := s.saveTitle(r.Context(), s.db, &t); err != nil {
			return nil, err
		}
		k, _ := kindOf(c.kind)
		if k.Single && in.Watched != nil {
			if _, err := s.db.ExecContext(r.Context(), `UPDATE arr_units SET monitored = ? WHERE title_id = ?`, *in.Watched, t.ID); err != nil {
				return nil, err
			}
		}
		if len(in.Seasons) > 0 { // apps send every season back, so only change what differs
			units, err := s.unitsBare(r.Context(), s.db, t.ID)
			if err != nil {
				return nil, err
			}
			for _, sn := range in.Seasons {
				now := slices.ContainsFunc(units, func(x Unit) bool { return x.Season == sn.Number && x.Monitored })
				if now != sn.Watched {
					if _, err := s.db.ExecContext(r.Context(), `UPDATE arr_units SET monitored = ? WHERE title_id = ? AND season = ?`, sn.Watched, t.ID, sn.Number); err != nil {
						return nil, err
					}
				}
			}
		}
		s.changed("arr.titles")
		return c.title(r.Context(), u, t, nil, nil)
	}
	add("PUT", base, "change a title", update)
	add("PUT", base+"/{id}", "change a title", update)
	add("DELETE", base+"/{id}", "stop following", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		t, err := c.one(r.Context(), u, pathID(r))
		if err != nil {
			return nil, err
		}
		return nil, s.deleteTitle(r.Context(), t, r.URL.Query().Get("deleteFiles") == "true", "Deleted from a phone app.")
	})

	c.units(add)
	c.activity(add)
}

func (c compat) roots(ctx context.Context, u auth.User) ([]obj, error) {
	all, err := c.s.targets(ctx, u)
	out := []obj{}
	for _, t := range all {
		if t.Kind != c.kind {
			continue
		}
		for _, p := range t.Roots {
			free, _ := disk.Free(p)
			out = append(out, obj{"id": len(out) + 1, "path": p, "accessible": true, "freeSpace": free, "unmappedFolders": []obj{}})
		}
	}
	return out, err
}

func (c compat) folder(ctx context.Context, u auth.User, root string) (int64, string, error) {
	all, err := c.s.targets(ctx, u)
	if err != nil {
		return 0, "", err
	}
	for _, t := range all {
		if t.Kind == c.kind && (root == "" || slices.Contains(t.Roots, root)) {
			if root == "" {
				root = t.Roots[0]
			}
			return t.ID, root, nil
		}
	}
	return 0, "", httpx.BadRequest("Choose a library folder.")
}

func (c compat) tags(ctx context.Context, u auth.User) ([]string, error) {
	ts, err := c.s.titles(ctx, u, `t.kind = ?`, c.kind)
	out := []string{}
	for _, t := range ts {
		for _, x := range t.Tags {
			if !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
	}
	slices.Sort(out)
	return out, err
}

func (c compat) one(ctx context.Context, u auth.User, id int64) (Title, error) {
	l, err := c.s.titles(ctx, u, `t.id = ? AND t.kind = ?`, id, c.kind)
	if err != nil {
		return Title{}, err
	}
	if len(l) == 0 {
		return Title{}, httpx.NotFound("That title is not on the list.")
	}
	return l[0], nil
}

func (c compat) many(ctx context.Context, u auth.User, ts []Title) ([]obj, error) {
	tags, err := c.tags(ctx, u)
	if err != nil {
		return nil, err
	}
	out := []obj{}
	for _, t := range ts {
		units, err := c.s.Units(ctx, t)
		if err != nil {
			return nil, err
		}
		m, err := c.title(ctx, u, t, units, tags)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func when(date string) any {
	if date == "" {
		return nil
	}
	return date + "T00:00:00Z"
}

func stamp(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339) }

func images(i Info) []obj {
	out := []obj{}
	for kind, at := range map[string]string{"poster": i.Poster, "fanart": i.Backdrop} {
		if at != "" {
			out = append(out, obj{"coverType": kind, "url": at, "remoteUrl": at})
		}
	}
	slices.SortFunc(out, func(a, b obj) int { return strings.Compare(a["coverType"].(string), b["coverType"].(string)) })
	return out
}

// quality writes a quality the way the apps do.
func quality(k Kind, name string) obj {
	i := max(0, slices.IndexFunc(k.Qualities, func(q release.Quality) bool { return q.Name == name }))
	q := k.Qualities[i]
	return obj{"id": i, "name": q.Name, "resolution": q.Resolution, "source": string(q.Source)}
}

func fileJSON(k Kind, f File) obj {
	return obj{"id": f.ID, "relativePath": f.Rel, "path": f.full(f.Rel), "size": f.Size, "dateAdded": stamp(f.AddedAt), "releaseGroup": f.Group,
		"quality": obj{"quality": quality(k, f.Quality), "revision": obj{"version": max(1, f.Revision), "real": 0}}, "languages": []obj{},
		"mediaInfo": obj{"videoCodec": f.Media.Video, "audioCodec": f.Media.Audio, "resolution": strconv.Itoa(f.Media.Resolution)}}
}

// title writes a title as a movie or a series. units may be nil.
func (c compat) title(ctx context.Context, u auth.User, t Title, units []Unit, tags []string) (obj, error) {
	k, _ := kindOf(c.kind)
	num := func(src string) int64 { n, _ := strconv.ParseInt(t.IDs[src], 10, 64); return n }
	ids := []int{}
	for _, x := range t.Tags {
		if i := slices.Index(tags, x); i >= 0 {
			ids = append(ids, i+1)
		}
	}
	folder := ""
	if t.Root != "" {
		folder = strings.TrimSuffix(t.Root, "/") + "/" + t.Path
	}
	m := obj{"id": t.ID, "title": t.Title, "sortTitle": strings.ToLower(t.Title), "originalTitle": t.Original, "year": t.Year, "overview": t.Overview, "images": images(t.Info),
		"monitored": t.Monitored, "qualityProfileId": t.ProfileID, "path": folder, "rootFolderPath": t.Root, "runtime": t.Runtime, "genres": list(t.Genres), "certification": t.Rating,
		"imdbId": t.IDs["imdb"], "tmdbId": num("tmdb"), "tvdbId": num("tvdb"), "titleSlug": strconv.FormatInt(t.ID, 10), "tags": ids, "added": stamp(t.AddedAt),
		"ratings": obj{"tmdb": obj{"value": t.Score, "votes": 0}, "value": t.Score, "votes": 0}, "sizeOnDisk": t.Size}
	if c.app == "radarr" {
		m["studio"], m["status"] = t.Network, map[string]string{"released": "released", "announced": "announced", "ended": "released"}[t.Status]
		m["hasFile"], m["isAvailable"], m["minimumAvailability"] = t.Have > 0, t.Released != "" && t.Released <= time.Now().Format(time.DateOnly), "released"
		m["inCinemas"], m["digitalRelease"], m["physicalRelease"] = when(t.Cinema), when(t.Digital), when(t.Physical)
		for _, x := range units {
			if x.File != nil {
				f := fileJSON(k, *x.File)
				f["movieId"] = t.ID
				m["movieFile"] = f
				break
			}
		}
		return m, nil
	}
	m["network"], m["status"], m["ended"], m["seriesType"], m["seasonFolder"], m["languageProfileId"] = t.Network, map[string]string{"ended": "ended"}[t.Status], t.Status == "ended", t.Series, true, 1
	if m["status"] == "" {
		m["status"] = "continuing"
	}
	m["firstAired"] = when(t.Released)
	type tally struct {
		total, have, aired int
		size               int64
		on                 bool
	}
	seasons := map[int]*tally{}
	today := time.Now().Format(time.DateOnly)
	for _, x := range units {
		y := seasons[x.Season]
		if y == nil {
			y = &tally{}
			seasons[x.Season] = y
		}
		y.total++
		y.on = y.on || x.Monitored
		if x.File != nil {
			y.have, y.size = y.have+1, y.size+x.File.Size
		}
		if x.File != nil || x.Monitored && x.Released != "" && x.Released <= today {
			y.aired++
		}
	}
	nums := []int{}
	for n := range seasons {
		nums = append(nums, n)
	}
	slices.Sort(nums)
	list := []obj{}
	stats := func(have, aired, total int, size int64) obj {
		pct := 0.0
		if aired > 0 {
			pct = float64(have) * 100 / float64(aired)
		}
		return obj{"episodeFileCount": have, "episodeCount": aired, "totalEpisodeCount": total, "sizeOnDisk": size, "percentOfEpisodes": pct}
	}
	for _, n := range nums {
		y := seasons[n]
		list = append(list, obj{"seasonNumber": n, "monitored": y.on, "statistics": stats(y.have, y.aired, y.total, y.size)})
	}
	m["seasons"] = list
	all := stats(t.Have, t.Units, t.Total, t.Size)
	all["seasonCount"] = len(nums)
	m["statistics"] = all
	return m, nil
}

func episodeJSON(k Kind, t Title, x Unit) obj {
	m := obj{"id": x.ID, "seriesId": t.ID, "seasonNumber": x.Season, "episodeNumber": x.Number, "absoluteEpisodeNumber": x.Absolute, "title": x.Title, "overview": x.Overview,
		"airDate": x.Released, "airDateUtc": when(x.Released), "monitored": x.Monitored, "hasFile": x.FileID != nil, "runtime": x.Runtime, "episodeFileId": 0}
	if x.File != nil {
		f := fileJSON(k, *x.File)
		f["seriesId"], f["seasonNumber"] = t.ID, x.Season
		m["episodeFileId"], m["episodeFile"] = x.File.ID, f
	}
	return m
}

// units serves episodes and files.
func (c compat) units(add adder) {
	s := c.s
	k, _ := kindOf(c.kind)
	noun, key := "moviefile", "movieId"
	if c.app == "sonarr" {
		noun, key = "episodefile", "seriesId"
		add("GET", "episode", "episodes of a series", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
			id, _ := strconv.ParseInt(r.URL.Query().Get("seriesId"), 10, 64)
			t, err := c.one(r.Context(), u, id)
			if err != nil {
				return nil, err
			}
			units, err := s.Units(r.Context(), t)
			out := []obj{}
			for _, x := range units {
				if v := r.URL.Query().Get("seasonNumber"); v == "" || v == strconv.Itoa(x.Season) {
					out = append(out, episodeJSON(k, t, x))
				}
			}
			slices.SortFunc(out, func(a, b obj) int {
				return (a["seasonNumber"].(int)*10000 + a["episodeNumber"].(int)) - (b["seasonNumber"].(int)*10000 + b["episodeNumber"].(int))
			})
			return out, err
		})
		follow := func(ctx context.Context, u auth.User, ids []int64, on bool) error {
			where, args := u.LibraryFilter("library_id")
			_, err := s.db.ExecContext(ctx, `UPDATE arr_units SET monitored = ? WHERE id IN (SELECT value FROM json_each(?)) AND title_id IN (SELECT id FROM arr_titles WHERE `+where+`)`, append([]any{on, toJSON(list(ids))}, args...)...)
			s.changed("arr.titles")
			return err
		}
		add("PUT", "episode/monitor", "follow episodes", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
			var in struct {
				IDs     []int64 `json:"episodeIds"`
				Watched bool    `json:"monitored"`
			}
			if err := read(w, r, &in); err != nil {
				return nil, err
			}
			return []obj{}, follow(r.Context(), u, in.IDs, in.Watched)
		})
		add("PUT", "episode/{id}", "follow an episode", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
			var in struct {
				Watched bool `json:"monitored"`
			}
			if err := read(w, r, &in); err != nil {
				return nil, err
			}
			return nil, follow(r.Context(), u, []int64{pathID(r)}, in.Watched)
		})
	}
	add("GET", noun, "files of a title", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		id, _ := strconv.ParseInt(r.URL.Query().Get(key), 10, 64)
		t, err := c.one(r.Context(), u, id)
		if err != nil {
			return nil, err
		}
		files, err := s.files(r.Context(), t)
		out := []obj{}
		for _, f := range files {
			m := fileJSON(k, f)
			m[key] = t.ID
			out = append(out, m)
		}
		return out, err
	})
	add("DELETE", noun+"/{id}", "delete a file", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		r2 := r.Clone(r.Context())
		r2.URL.RawQuery = ""
		rec := &discardWriter{}
		if err := s.handleDeleteFile(rec, r2, pathID(r)); err != nil {
			return nil, err
		}
		return nil, nil
	})
}

// discardWriter takes the answer of a handler whose answer is not wanted.
type discardWriter struct{ h http.Header }

func (d *discardWriter) Header() http.Header {
	if d.h == nil {
		d.h = http.Header{}
	}
	return d.h
}
func (d *discardWriter) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardWriter) WriteHeader(int)             {}

func page(r *http.Request, records []obj) obj {
	n := len(records)
	p := httpx.QueryInt(r, "page", 1, 1, 100000)
	size := httpx.QueryInt(r, "pageSize", 20, 1, 1000)
	from := min(n, (p-1)*size)
	return obj{"page": p, "pageSize": size, "totalRecords": n, "records": records[from:min(n, from+size)]}
}

var states = map[string]string{stateImporting: "importing", stateImported: "imported", stateAttention: "importPending"}

// activity serves the queue, history, calendar, searches and commands.
func (c compat) activity(add adder) {
	s := c.s
	k, _ := kindOf(c.kind)
	idKey := "movieId"
	if c.app == "sonarr" {
		idKey = "seriesId"
	}
	queue := func(ctx context.Context, u auth.User) ([]obj, error) {
		grabs, err := s.grabs(ctx, `g.state <> 'imported'`)
		if err != nil {
			return nil, err
		}
		ts, err := s.titles(ctx, u, `t.kind = ?`, c.kind)
		if err != nil {
			return nil, err
		}
		out := []obj{}
		for _, g := range grabs {
			i := slices.IndexFunc(ts, func(t Title) bool { return t.ID == g.TitleID })
			if i < 0 {
				continue
			}
			units, err := s.unitsBare(ctx, s.db, g.TitleID)
			if err != nil {
				return nil, err
			}
			status := "downloading"
			if g.State == stateImporting || g.State == stateAttention {
				status = "completed"
			}
			x := obj{"id": g.ID, idKey: g.TitleID, "title": g.Release.Name, "size": g.Size, "sizeleft": g.Remaining, "status": status, "protocol": g.Release.Protocol,
				"trackedDownloadState": states[g.State], "trackedDownloadStatus": "ok", "errorMessage": g.Message, "statusMessages": []obj{}, "downloadClient": g.Client, "indexer": g.Release.Indexer,
				"quality": obj{"quality": quality(k, g.Release.Quality)}}
			if g.ETA > 0 {
				x["estimatedCompletionTime"] = time.Now().Add(time.Duration(g.ETA) * time.Second).UTC().Format(time.RFC3339)
			}
			if c.app == "radarr" {
				x["movie"], err = c.title(ctx, u, ts[i], nil, nil)
				out = append(out, x)
			} else {
				x["series"], err = c.title(ctx, u, ts[i], nil, nil)
				for _, unit := range pickUnits(units, g.Units) { // one row for each episode
					y := obj{}
					for name, v := range x {
						y[name] = v
					}
					y["episodeId"], y["episode"] = unit.ID, episodeJSON(k, ts[i], unit)
					out = append(out, y)
				}
			}
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	add("GET", "queue", "downloads", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		l, err := queue(r.Context(), u)
		if err != nil {
			return nil, err
		}
		return page(r, l), nil
	})
	add("GET", "queue/details", "all downloads", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		return queue(r.Context(), u)
	})
	add("DELETE", "queue/{id}", "remove a download", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		q := r.URL.Query()
		return nil, s.removeGrab(r.Context(), pathID(r), RemoveInput{Block: q.Get("blocklist") == "true", Keep: q.Get("removeFromClient") == "false", Search: q.Get("blocklist") == "true" && q.Get("skipRedownload") != "true"})
	})

	names := map[string]string{"grabbed": "grabbed", "imported": "downloadFolderImported", "failed": "downloadFailed", "deleted": "episodeFileDeleted", "renamed": "episodeFileRenamed"}
	if c.app == "radarr" {
		names["deleted"], names["renamed"] = "movieFileDeleted", "movieFileRenamed"
	}
	add("GET", "history", "what happened", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		where, args := u.LibraryFilter("t.library_id")
		id, _ := strconv.ParseInt(r.URL.Query().Get(idKey), 10, 64)
		rows, err := s.db.QueryContext(r.Context(), `SELECT h.id, h.at, h.event, h.title_id, h.name, h.data FROM arr_history h JOIN arr_titles t ON t.id = h.title_id
			WHERE t.kind = ? AND (? = 0 OR t.id = ?) AND `+where+` ORDER BY h.id DESC LIMIT 1000`, append([]any{c.kind, id, id}, args...)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []obj{}
		for rows.Next() {
			var hid, at, tid int64
			var event, name, raw string
			if err := rows.Scan(&hid, &at, &event, &tid, &name, &raw); err != nil {
				return nil, err
			}
			var data obj
			if err := json.Unmarshal([]byte(raw), &data); err != nil {
				return nil, err
			}
			q, _ := data["quality"].(string)
			out = append(out, obj{"id": hid, "date": stamp(at), "eventType": names[event], "sourceTitle": name, idKey: tid, "data": data, "quality": obj{"quality": quality(k, q)}})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return page(r, out), nil
	})

	rowsJSON := func(ctx context.Context, u auth.User, l []UnitRow) ([]obj, error) {
		out := []obj{}
		done := map[int64]bool{}
		for _, x := range l {
			if x.Kind != c.kind {
				continue
			}
			t, err := c.one(ctx, u, x.TitleID)
			if err != nil {
				return nil, err
			}
			if c.app == "radarr" {
				if done[t.ID] {
					continue
				}
				done[t.ID] = true
				m, err := c.title(ctx, u, t, nil, nil)
				if err != nil {
					return nil, err
				}
				out = append(out, m)
				continue
			}
			m := episodeJSON(k, t, x.Unit)
			m["series"], err = c.title(ctx, u, t, nil, nil)
			if err != nil {
				return nil, err
			}
			out = append(out, m)
		}
		return out, nil
	}
	add("GET", "calendar", "what comes out", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		day := func(name string, def time.Time) string {
			if v := r.URL.Query().Get(name); len(v) >= 10 {
				return v[:10]
			}
			return def.Format(time.DateOnly)
		}
		l, err := s.calendar(r.Context(), u, day("start", time.Now()), day("end", time.Now().AddDate(0, 0, 14)))
		if err != nil {
			return nil, err
		}
		return rowsJSON(r.Context(), u, l)
	})
	add("GET", "wanted/missing", "what is missing", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		l, err := s.unitRows(r.Context(), u, `t.kind = ? AND t.monitored = 1 AND u.monitored = 1 AND u.file_id IS NULL AND u.released <> '' AND u.released <= date('now') ORDER BY u.released DESC, t.sort_title LIMIT 500`, c.kind)
		if err != nil {
			return nil, err
		}
		out, err := rowsJSON(r.Context(), u, l)
		if err != nil {
			return nil, err
		}
		return page(r, out), nil
	})

	add("GET", "command", "running commands", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		return []obj{}, nil
	})
	add("POST", "command", "search or refresh", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		var in struct {
			Name     string  `json:"name"`
			Movies   []int64 `json:"movieIds"`
			Series   int64   `json:"seriesId"`
			Season   *int    `json:"seasonNumber"`
			Episodes []int64 `json:"episodeIds"`
		}
		if err := read(w, r, &in); err != nil {
			return nil, err
		}
		search := func(id int64, units []int64) error {
			t, err := c.one(r.Context(), u, id)
			if err != nil {
				return err
			}
			return s.QueueSearch(r.Context(), t.ID, units)
		}
		var err error
		switch strings.ToLower(in.Name) {
		case "moviessearch":
			for _, id := range in.Movies {
				if err = search(id, nil); err != nil {
					break
				}
			}
		case "seriessearch", "seasonsearch":
			var ids []int64
			if in.Season != nil {
				units, e := s.unitsBare(r.Context(), s.db, in.Series)
				if e != nil {
					return nil, e
				}
				for _, x := range units {
					if x.Season == *in.Season {
						ids = append(ids, x.ID)
					}
				}
			}
			err = search(in.Series, ids)
		case "episodesearch":
			for _, e := range in.Episodes {
				var id int64
				if err = s.db.QueryRowContext(r.Context(), `SELECT title_id FROM arr_units WHERE id = ?`, e).Scan(&id); err != nil {
					return nil, missing(err, "episode")
				}
				if err = search(id, []int64{e}); err != nil {
					break
				}
			}
		case "refreshmovie", "refreshseries", "rescanmovie", "rescanseries":
			ids := in.Movies
			if in.Series != 0 {
				ids = append(ids, in.Series)
			}
			for _, id := range ids {
				if _, e := c.one(r.Context(), u, id); e != nil {
					return nil, e
				}
				if err = s.jobs.Add(r.Context(), "arr.refresh", strconv.FormatInt(id, 10), refreshPayload{id}); err != nil {
					break
				}
			}
		case "rsssync":
			err = s.rss(r.Context())
		case "missingmoviessearch", "missingepisodesearch":
			l, e := s.unitRows(r.Context(), u, `t.kind = ? AND t.monitored = 1 AND u.monitored = 1 AND u.file_id IS NULL AND u.released <> '' AND u.released <= date('now') LIMIT 500`, c.kind)
			if e != nil {
				return nil, e
			}
			done := map[int64]bool{}
			for _, x := range l {
				if !done[x.TitleID] {
					done[x.TitleID] = true
					if err = s.QueueSearch(r.Context(), x.TitleID, nil); err != nil {
						break
					}
				}
			}
		default:
			return nil, httpx.BadRequest("Video Plus does not know that command.")
		}
		return obj{"id": db.Now() % 1_000_000, "name": in.Name, "status": "completed", "queued": stamp(db.Now())}, err
	})

	add("GET", "release", "search now", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		q := r.URL.Query()
		var title int64
		var units []int64
		if v := q.Get("episodeId"); v != "" {
			id, _ := strconv.ParseInt(v, 10, 64)
			if err := s.db.QueryRowContext(r.Context(), `SELECT title_id FROM arr_units WHERE id = ?`, id).Scan(&title); err != nil {
				return nil, missing(err, "episode")
			}
			units = []int64{id}
		} else {
			title, _ = strconv.ParseInt(q.Get(idKey), 10, 64)
		}
		t, err := c.one(r.Context(), u, title)
		if err != nil {
			return nil, err
		}
		if v := q.Get("seasonNumber"); v != "" && len(units) == 0 {
			all, err := s.unitsBare(r.Context(), s.db, t.ID)
			if err != nil {
				return nil, err
			}
			for _, x := range all {
				if strconv.Itoa(x.Season) == v {
					units = append(units, x.ID)
				}
			}
		}
		res, err := s.Search(r.Context(), t, units, true)
		if err != nil {
			return nil, unavailable(r.Context(), err)
		}
		out := []obj{}
		for _, x := range res.Releases {
			shown := s.show(x)
			why := []string{}
			for _, j := range x.Rejections {
				why = append(why, j.Text)
			}
			seeders := 0
			if x.Seeders != nil {
				seeders = *x.Seeders
			}
			out = append(out, obj{"guid": shown.Key, "indexerId": 1, "indexer": x.Indexer, "title": x.Title, "size": x.Size, "protocol": x.Protocol, "seeders": seeders, "leechers": 0,
				"quality": obj{"quality": quality(k, x.Release.Quality.Name)}, "approved": x.Accepted, "rejected": !x.Accepted, "downloadAllowed": true, "rejections": why,
				"age": max(0, int(time.Since(time.UnixMilli(x.Published)).Hours()/24)), "publishDate": stamp(x.Published), "customFormatScore": x.Score, idKey: t.ID})
		}
		return out, nil
	})
	add("POST", "release", "download a release", func(w http.ResponseWriter, r *http.Request, u auth.User) (any, error) {
		var in struct {
			GUID string `json:"guid"`
		}
		if err := read(w, r, &in); err != nil {
			return nil, err
		}
		s.mu.Lock()
		x, ok := s.searches[in.GUID]
		s.mu.Unlock()
		if !ok {
			return nil, httpx.NotFound("That search is too old. Search again.")
		}
		t, err := c.one(r.Context(), u, x.TitleID)
		if err != nil {
			return nil, err
		}
		v := *x
		if len(v.Units) == 0 {
			return nil, httpx.BadRequest("It is not clear what this release is for. Use the website.")
		}
		if _, err := s.grab(r.Context(), t, &v, true); err != nil {
			return nil, unavailable(r.Context(), err)
		}
		return obj{"guid": in.GUID}, nil
	})
}
