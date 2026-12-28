package arr

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
)

// This file takes over what Sonarr, Radarr, Lidarr, Whisparr, Prowlarr and
// Bazarr were set up with. It reads their APIs and changes nothing there.

// MoveFrom is the app to take over.
type MoveFrom struct {
	URL    string `json:"url"`
	APIKey string `json:"apiKey"`
}

// MovePlan is what can be taken over. Nothing has been changed yet.
type MovePlan struct {
	ID      string     `json:"id"`
	App     string     `json:"app"` // Sonarr
	Version string     `json:"version"`
	Parts   []MovePart `json:"parts"`
	// Folders are the app's library folders, with the folder of ours that holds
	// the same files. It is empty when that is not clear.
	Folders []MoveFolder `json:"folders"`
	Targets []string     `json:"targets"` // our folders of that kind
	Kind    string       `json:"kind"`
	Notes   []string     `json:"notes"`
}

// MovePart is one kind of thing to take over.
type MovePart struct {
	ID    string `json:"id"` // titles, profiles, sources, clients, rules, naming, history or languages
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// MoveFolder ties a folder of theirs to one of ours.
type MoveFolder struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// MoveRun starts a plan.
type MoveRun struct {
	ID      string       `json:"id"`
	Parts   []string     `json:"parts"`
	Folders []MoveFolder `json:"folders"`
	Search  bool         `json:"search"` // look for what is missing
}

// move is an app whose content was read.
type move struct {
	app     string // sonarr
	from    MoveFrom
	api     string
	kind    string
	made    time.Time
	run     MoveRun
	tags    map[int64]string
	titles  []theirTitle
	profs   []appProfile
	formats []theirFormat
	sources []appPlugin
	clients []appPlugin
	rules   []appRule
	naming  map[string]any
	langs   []string
}

type theirTitle struct {
	ID        int64   `json:"id"`
	Title     string  `json:"title"`
	Artist    string  `json:"artistName"`
	Path      string  `json:"path"`
	Monitored bool    `json:"monitored"`
	ProfileID int64   `json:"qualityProfileId"`
	Series    string  `json:"seriesType"`
	New       string  `json:"monitorNewItems"`
	Tags      []int64 `json:"tags"`
	TMDB      int64   `json:"tmdbId"`
	TVDB      int64   `json:"tvdbId"`
	TVmaze    int64   `json:"tvMazeId"`
	IMDB      string  `json:"imdbId"`
	MB        string  `json:"foreignArtistId"`
	Stash     string  `json:"stashId"`
}

func (t theirTitle) name() string { return cmp.Or(t.Title, t.Artist) }

func (t theirTitle) ids(app string) map[string]string {
	n := func(i int64) string { return strconv.FormatInt(i, 10) }
	if app == "whisparr" && t.TVDB != 0 { // version 2 keeps the number of the site there
		return idsOf("tpdb", n(t.TVDB))
	}
	return idsOf("tmdb", n(t.TMDB), "tvdb", n(t.TVDB), "tvmaze", n(t.TVmaze), "imdb", t.IMDB, "musicbrainz", t.MB, "stashdb", t.Stash)
}

type appQuality struct {
	ID      int64 `json:"id"`
	Name    string
	Quality *struct {
		ID   int64
		Name string
	} `json:"quality"`
	Items   []appQuality `json:"items"`
	Allowed bool         `json:"allowed"`
}

type appProfile struct {
	ID       int64             `json:"id"`
	Name     string            `json:"name"`
	Upgrades bool              `json:"upgradeAllowed"`
	Cutoff   int64             `json:"cutoff"`
	Items    []appQuality      `json:"items"`
	MinScore int               `json:"minFormatScore"`
	MaxScore int               `json:"cutoffFormatScore"`
	MinStep  int               `json:"minUpgradeFormatScore"`
	Language *struct{ ID int } `json:"language"`
	Formats  []struct {
		Format int64
		Score  int
	} `json:"formatItems"`
}

// appPlugin is a source or a download program.
type appPlugin struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	Impl       string          `json:"implementation"`
	Protocol   string          `json:"protocol"`
	Priority   int             `json:"priority"`
	Enable     *bool           `json:"enable"`
	RSS        *bool           `json:"enableRss"`
	Auto       *bool           `json:"enableAutomaticSearch"`
	RemoveDone *bool           `json:"removeCompletedDownloads"`
	Fields     json.RawMessage `json:"fields"`
	Tags       []int64         `json:"tags"`
}

func (p appPlugin) fields() map[string]any { return spec{Fields: p.Fields}.fields() }

type appRule struct {
	Name     string  `json:"name"`
	Enabled  bool    `json:"enabled"`
	Required any     `json:"required"`
	Ignored  any     `json:"ignored"`
	Tags     []int64 `json:"tags"`
}

var moveKinds = map[string]string{"sonarr": "tv", "radarr": "movies", "lidarr": "music", "whisparr": "adult", "prowlarr": "", "bazarr": ""}

func (m *move) get(ctx context.Context, s *Service, p string, out any) error {
	return fetch.JSON(ctx, s.http, "GET", m.api+p, nil, out, "X-Api-Key", m.from.APIKey)
}

// readApp finds out which app is at an address and reads what it holds.
func (s *Service) readApp(ctx context.Context, from MoveFrom) (*move, string, error) {
	base, err := fetch.Base(from.URL)
	if err != nil {
		return nil, "", httpx.BadRequest("%s", sentence(err))
	}
	from.APIKey = strings.TrimSpace(from.APIKey)
	if from.APIKey == "" {
		return nil, "", httpx.BadRequest("Fill in the API key. The app shows it under Settings, General.")
	}
	m := &move{from: from, made: time.Now(), tags: map[int64]string{}}
	var status struct {
		App     string `json:"appName"`
		Version string `json:"version"`
		Data    struct {
			Version string `json:"bazarr_version"`
		} `json:"data"`
	}
	var last error
	for _, v := range []string{"/api/v3", "/api/v1", "/api"} { // the last one is Bazarr
		m.api = base + v
		if last = m.get(ctx, s, "/system/status", &status); last == nil && (status.App != "" || status.Data.Version != "") {
			break
		}
		if last == nil {
			last = errors.New("that is not one of the apps that can be taken over")
		}
		if n := fetch.Status(last); n == 401 || n == 403 {
			break
		}
	}
	if status.Data.Version != "" {
		status.App, status.Version = "Bazarr", status.Data.Version
	}
	if status.App == "" {
		return nil, "", unavailable(ctx, last)
	}
	m.app = strings.ToLower(status.App)
	kind, ok := moveKinds[m.app]
	if !ok {
		return nil, "", httpx.BadRequest("%s can't be taken over.", status.App)
	}
	m.kind = kind
	type read struct {
		at  string
		out any
	}
	var todo []read
	switch m.app {
	case "bazarr":
		var l []struct {
			Code    string `json:"code2"`
			Enabled bool   `json:"enabled"`
		}
		if err := m.get(ctx, s, "/system/languages", &l); err != nil {
			return nil, "", unavailable(ctx, err)
		}
		for _, x := range l {
			if x.Enabled {
				m.langs = append(m.langs, map[string]string{"pb": "pt-br", "ea": "es-419", "zt": "zh"}[x.Code])
				if i := len(m.langs) - 1; m.langs[i] == "" {
					m.langs[i] = x.Code
				}
			}
		}
	case "prowlarr":
		todo = []read{{"/indexer", &m.sources}, {"/downloadclient", &m.clients}}
	default:
		list := map[string]string{"sonarr": "/series", "radarr": "/movie", "lidarr": "/artist", "whisparr": "/series"}[m.app]
		if m.app == "whisparr" && strings.HasPrefix(status.Version, "3") {
			list = "/movie"
		}
		todo = []read{{list, &m.titles}, {"/qualityprofile", &m.profs}, {"/customformat", &m.formats}, {"/indexer", &m.sources}, {"/downloadclient", &m.clients}, {"/releaseprofile", &m.rules}, {"/config/naming", &m.naming}}
	}
	if m.app != "bazarr" {
		var tags []struct {
			ID    int64
			Label string
		}
		todo = append(todo, read{"/tag", &tags})
		for _, x := range todo {
			if err := m.get(ctx, s, x.at, x.out); fetch.Status(err) == http.StatusNotFound {
				continue // older versions do not have everything
			} else if err != nil {
				return nil, "", unavailable(ctx, fmt.Errorf("%s: %w", status.App, err))
			}
		}
		for _, t := range tags {
			m.tags[t.ID] = strings.ToLower(t.Label)
		}
	}
	return m, status.App + " " + status.Version, nil
}

// slashed is a folder with one kind of slash and none at the end.
func slashed(p string) string { return strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/") }

// planMove reads an app and says what can be taken over.
func (s *Service) planMove(ctx context.Context, u auth.User, from MoveFrom) (MovePlan, error) {
	m, name, err := s.readApp(ctx, from)
	if err != nil {
		return MovePlan{}, err
	}
	app, version, _ := strings.Cut(name, " ")
	p := MovePlan{App: app, Version: version, Kind: m.kind, Notes: []string{}, Folders: []MoveFolder{}, Targets: []string{}, Parts: []MovePart{}}
	add := func(id, name string, n int) {
		if n > 0 {
			p.Parts = append(p.Parts, MovePart{id, name, n})
		}
	}
	if m.kind != "" {
		if _, ok := kindOf(m.kind); !ok {
			return p, httpx.BadRequest("Video Plus can't follow what %s follows yet.", app)
		}
		add("titles", "Titles, with what is followed", len(m.titles))
		add("profiles", "Quality profiles and custom formats", len(m.profs))
	}
	add("sources", "Sources", len(m.sources))
	add("clients", "Download programs", len(m.clients))
	add("rules", "Words that must or must not appear", len(m.rules))
	if m.kind != "" {
		add("naming", "Names of files and folders", min(1, len(m.naming)))
		var h struct {
			Total int `json:"totalRecords"`
		}
		if err := m.get(ctx, s, "/history?page=1&pageSize=1", &h); err != nil {
			return p, unavailable(ctx, err)
		}
		add("history", "History", min(h.Total, maxMoved))
	}
	add("languages", "Languages of subtitles", len(m.langs))
	if len(m.titles) > 0 {
		all, err := s.targets(ctx, u)
		if err != nil {
			return p, err
		}
		for _, t := range all {
			if t.Kind == m.kind {
				p.Targets = append(p.Targets, t.Roots...)
			}
		}
		if len(p.Targets) == 0 {
			p.Notes = append(p.Notes, "Add a library with the folder that holds these files first. Then its titles can be taken over.")
			p.Parts = slices.DeleteFunc(p.Parts, func(x MovePart) bool { return x.ID == "titles" || x.ID == "history" })
		}
		roots := map[string]bool{}
		var known []struct{ Path string }
		if err := m.get(ctx, s, "/rootfolder", &known); err != nil {
			return p, unavailable(ctx, err)
		}
		for _, r := range known {
			roots[slashed(r.Path)] = true
		}
		for _, t := range m.titles {
			if t.Path != "" && !m.under(roots, t.Path) {
				roots[path.Dir(slashed(t.Path))] = true
			}
		}
		for r := range roots {
			f := MoveFolder{From: r}
			if len(p.Targets) == 1 {
				f.To = p.Targets[0]
			}
			for _, t := range p.Targets {
				if strings.EqualFold(slashed(t), r) {
					f.To = t
				}
			}
			p.Folders = append(p.Folders, f)
		}
		slices.SortFunc(p.Folders, func(a, b MoveFolder) int { return strings.Compare(a.From, b.From) })
	}
	if slices.ContainsFunc(append(slices.Clone(m.sources), m.clients...), appPlugin.masked) {
		p.Notes = append(p.Notes, app+" does not give out passwords and keys. What needs one is added switched off, so fill it in under Settings.")
	}
	if m.app == "prowlarr" {
		p.Notes = append(p.Notes, "Sources keep going through Prowlarr, so leave it running. Sources that speak Torznab or Newznab can be added here directly later.")
	}
	p.ID = strconv.FormatInt(m.made.UnixNano(), 36)
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, old := range s.moves { // they hold a key, so not for long
		if time.Since(old.made) > 2*time.Hour {
			delete(s.moves, id)
		}
	}
	s.moves[p.ID] = m
	return p, nil
}

func (m *move) under(roots map[string]bool, p string) bool {
	for r := range roots {
		if strings.HasPrefix(slashed(p)+"/", r+"/") {
			return true
		}
	}
	return false
}

// maxMoved is how much history is taken over.
const maxMoved = 5000

type movePayload struct {
	ID string `json:"id"`
}

func (s *Service) startMove(ctx context.Context, in MoveRun) error {
	s.mu.Lock()
	m := s.moves[in.ID]
	if m != nil {
		m.run = in
	}
	s.mu.Unlock()
	if m == nil {
		return httpx.NotFound("That took too long. Read the app again.")
	}
	return s.jobs.Add(ctx, "arr.move", in.ID, movePayload{in.ID})
}

func (s *Service) runMove(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p movePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	s.mu.Lock()
	m := s.moves[p.ID]
	s.mu.Unlock()
	if m == nil {
		return errors.New("the server restarted in between. Start again")
	}
	var done []string
	count := func(n int, one, many string) {
		if n == 1 {
			done = append(done, "1 "+one)
		} else {
			done = append(done, fmt.Sprintf("%d %s", n, many))
		}
	}
	var profs map[int64]int64
	var skipped []string
	for _, part := range []string{"profiles", "naming", "rules", "sources", "clients", "languages", "titles", "history"} {
		if !slices.Contains(m.run.Parts, part) {
			continue
		}
		var n int
		var err error
		switch part {
		case "profiles":
			if profs, err = s.moveProfiles(ctx, m); err == nil {
				count(len(profs), "profile", "profiles")
			}
		case "naming":
			var ok bool
			if ok, err = s.moveNaming(ctx, m); err == nil && ok {
				done = append(done, "the names of files")
			} else if err == nil {
				skipped = append(skipped, "the names of files")
			}
		case "rules":
			if n, err = s.moveRules(ctx, m); err == nil {
				count(n, "word rule", "word rules")
			}
		case "sources":
			if n, err = s.moveSources(ctx, m); err == nil {
				count(n, "source", "sources")
			}
		case "clients":
			if n, err = s.moveClients(ctx, m); err == nil {
				count(n, "download program", "download programs")
			}
		case "languages":
			if n, err = s.moveLanguages(ctx, m); err == nil {
				count(n, "language", "languages")
			}
		case "titles":
			var bad []string
			if n, bad, err = s.moveTitles(ctx, m, profs, report); err == nil {
				count(n, "title", "titles")
				skipped = append(skipped, bad...)
			}
		case "history":
			report(0.95, "Reading the history")
			if n, err = s.moveHistory(ctx, m); err == nil {
				count(n, "line of history", "lines of history")
			}
		}
		if err != nil {
			return fmt.Errorf("could not take over the %s: %w", part, err)
		}
	}
	s.changed("arr.titles")
	text := "Took over " + strings.Join(done, ", ") + "."
	if n := len(skipped); n > 0 {
		text += " Left out: " + strings.Join(skipped[:min(n, 20)], ", ")
		if n > 20 {
			text += fmt.Sprintf(" and %d more", n-20)
		}
		text += "."
	}
	report(1, text)
	return nil
}

func (m *move) labels(ids []int64) []string {
	out := []string{}
	for _, id := range ids {
		if l := m.tags[id]; l != "" {
			out = append(out, l)
		}
	}
	return out
}

// moveProfiles returns our profile for each of theirs.
func (s *Service) moveProfiles(ctx context.Context, m *move) (map[int64]int64, error) {
	k, _ := kindOf(m.kind)
	names := map[int64]string{}
	have, err := formats.list(ctx, s.db)
	if err != nil {
		return nil, err
	}
	app := m.app
	if theirSources[app] == nil { // Whisparr is made from the others
		app = map[bool]string{true: "radarr", false: "sonarr"}[k.Single]
	}
	for _, f := range m.formats {
		ours, ok := f.format(app)
		if !ok {
			continue
		}
		if i := slices.IndexFunc(have, func(x Format) bool { return x.Name == ours.Name && toJSON(x.Conditions) == toJSON(ours.Conditions) }); i >= 0 {
			names[f.ID] = ours.Name // from an earlier time
			continue
		}
		if names[f.ID], err = s.saveFormat(ctx, k, ours); err != nil {
			var known *httpx.Error
			if errors.As(err, &known) {
				delete(names, f.ID)
				continue
			}
			return nil, err
		}
	}
	all, err := profiles.list(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := map[int64]int64{}
	for _, p := range m.profs {
		x := Profile{Name: p.Name, Kind: k.ID, Upgrades: p.Upgrades, MinScore: p.MinScore, CutoffScore: p.MaxScore, MinStep: p.MinStep, Scores: map[string]int{}, Language: "any"}
		if p.Language != nil {
			x.Language = cmp.Or(languageOf(app, p.Language.ID), "any")
		}
		for _, f := range p.Formats {
			if n := names[f.Format]; n != "" && f.Score != 0 {
				x.Scores[n] = f.Score
			}
		}
		var items []theirItem
		cutoff := ""
		for _, q := range p.Items {
			i := theirItem{Name: q.Name, Allowed: q.Allowed}
			id := q.ID
			if q.Quality != nil {
				i.Name, id = q.Quality.Name, q.Quality.ID
			}
			for _, sub := range q.Items {
				if sub.Quality != nil {
					i.Items = append(i.Items, sub.Quality.Name)
				}
			}
			if id == p.Cutoff {
				cutoff = i.Name
			}
			items = append(items, i)
		}
		slices.Reverse(items) // the apps list the worst first
		steps, names := theirSteps(items, k)
		x.Steps, x.Cutoff = steps, names[cutoff]
		if i := slices.IndexFunc(all, func(o Profile) bool { return o.Kind == k.ID && strings.EqualFold(o.Name, x.Name) }); i >= 0 {
			x.ID = all[i].ID
		}
		if err := checkProfile(ctx, s, &x); err != nil {
			s.log.Warn("could not take over a profile", "name", p.Name, "error", err)
			continue
		}
		if err := profiles.save(ctx, s.db, &x); err != nil {
			return nil, err
		}
		out[p.ID] = x.ID
	}
	return out, nil
}

// moveNaming takes over patterns. It reports false when they hold something
// that does not work here.
func (s *Service) moveNaming(ctx context.Context, m *move) (bool, error) {
	k, _ := kindOf(m.kind)
	conf, err := s.Settings(ctx)
	if err != nil {
		return false, err
	}
	n := conf.Naming[k.ID]
	text := func(to *string, keys ...string) {
		for _, key := range keys {
			if v, _ := m.naming[key].(string); v != "" {
				*to = v
			}
		}
	}
	text(&n.Folder, "seriesFolderFormat", "movieFolderFormat", "artistFolderFormat")
	text(&n.Season, "seasonFolderFormat")
	text(&n.File, "standardEpisodeFormat", "standardMovieFormat")
	text(&n.Daily, "dailyEpisodeFormat")
	text(&n.Anime, "animeEpisodeFormat")
	if n.check(k) != nil {
		return false, nil
	}
	conf.Naming[k.ID] = n
	for _, key := range []string{"renameEpisodes", "renameMovies", "renameTracks"} {
		if v, ok := m.naming[key].(bool); ok {
			conf.Rename = v
		}
	}
	return true, s.saveSettings(ctx, conf)
}

func words(v any) []string {
	out := []string{}
	switch l := v.(type) {
	case string: // older versions
		out = strings.Split(l, ",")
	case []any:
		for _, x := range l {
			if t, ok := x.(string); ok {
				out = append(out, t)
			}
		}
	}
	return slices.DeleteFunc(out, func(x string) bool { return strings.TrimSpace(x) == "" })
}

func (s *Service) moveRules(ctx context.Context, m *move) (int, error) {
	have, err := rules.list(ctx, s.db)
	if err != nil {
		return 0, err
	}
	n := 0
	for i, r := range m.rules {
		x := Rule{Name: cmp.Or(r.Name, fmt.Sprintf("From %s %d", m.app, i+1)), Enabled: r.Enabled, Required: words(r.Required), Ignored: words(r.Ignored), Tags: m.labels(r.Tags)}
		if slices.ContainsFunc(have, func(o Rule) bool { return o.Name == x.Name }) || rules.check(ctx, s, &x) != nil {
			continue
		}
		if err := rules.save(ctx, s.db, &x); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// masked reports whether the app hides a password that is set.
func (p appPlugin) masked() bool {
	for _, v := range p.fields() {
		if t, ok := v.(string); ok && strings.HasPrefix(t, "****") {
			return true
		}
	}
	return false
}

func on(v *bool) bool { return v == nil || *v }

func (s *Service) moveSources(ctx context.Context, m *move) (int, error) {
	have, err := indexers.list(ctx, s.db)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range m.sources {
		f := p.fields()
		text := func(key string) string { v, _ := f[key].(string); return strings.TrimSpace(v) }
		x := indexer.Config{Name: p.Name, Protocol: indexer.Protocol(p.Protocol), Priority: p.Priority, Enabled: on(p.Enable) && on(p.Auto), RSS: on(p.RSS), Search: on(p.Auto), Tags: []string{}, Categories: []int{}}
		if m.app == "prowlarr" {
			// Prowlarr offers each of its sources at an address of its own.
			x.URL, x.APIKey = fmt.Sprintf("%s/%d/api", strings.TrimSuffix(m.api, "/api/v1"), p.ID), m.from.APIKey
			x.RSS, x.Search = true, true
		} else {
			if p.Impl != "Torznab" && p.Impl != "Newznab" { // made for one site
				continue
			}
			x.URL = strings.TrimRight(text("baseUrl"), "/") + "/" + strings.Trim(cmp.Or(text("apiPath"), "/api"), "/")
			if x.APIKey = text("apiKey"); strings.HasPrefix(x.APIKey, "****") {
				x.APIKey, x.Enabled = "", false
			}
			if l, ok := f["categories"].([]any); ok {
				for _, c := range l {
					x.Categories = append(x.Categories, number(c))
				}
			}
			if v := number(f["minimumSeeders"]); v > 0 {
				x.MinSeeders = v
			}
			x.Tags = m.labels(p.Tags)
		}
		if slices.ContainsFunc(have, func(o indexer.Config) bool { return strings.EqualFold(o.URL, x.URL) }) || indexers.check(ctx, s, &x) != nil {
			continue
		}
		if err := indexers.save(ctx, s.db, &x); err != nil {
			return n, err
		}
		have = append(have, x)
		n++
	}
	return n, nil
}

var theirClients = map[string]string{"QBittorrent": "qbittorrent", "Transmission": "transmission", "Vuze": "transmission", "Deluge": "deluge", "RTorrent": "rtorrent", "Sabnzbd": "sabnzbd", "Nzbget": "nzbget",
	"TorrentDownloadStation": "downloadstation", "UsenetDownloadStation": "downloadstation-usenet"}

func (s *Service) moveClients(ctx context.Context, m *move) (int, error) {
	have, err := clients.list(ctx, s.db)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range m.clients {
		kind := theirClients[p.Impl]
		f := p.fields()
		text := func(keys ...string) string {
			for _, k := range keys {
				if v, _ := f[k].(string); v != "" {
					return strings.TrimSpace(v)
				}
			}
			return ""
		}
		if kind == "" || text("host") == "" {
			continue
		}
		scheme := "http"
		if yes(f["useSsl"]) {
			scheme = "https"
		}
		x := download.Config{Name: p.Name, Kind: kind, URL: fmt.Sprintf("%s://%s:%d", scheme, text("host"), number(f["port"])), Username: text("username"), Password: text("password"), APIKey: text("apiKey"),
			Category: text("tvCategory", "movieCategory", "musicCategory", "category"), Priority: p.Priority, Enabled: on(p.Enable), RemoveDone: on(p.RemoveDone), RemoveBad: true, Paths: []download.PathMap{}, Tags: m.labels(p.Tags)}
		if b := strings.Trim(text("urlBase"), "/"); b != "" && b != "transmission" && b != "jsonrpc" {
			x.URL += "/" + b
		}
		for _, v := range []*string{&x.Password, &x.APIKey} {
			if strings.HasPrefix(*v, "****") {
				*v, x.Enabled = "", false
			}
		}
		if slices.ContainsFunc(have, func(o download.Config) bool { return o.Kind == x.Kind && strings.EqualFold(o.URL, x.URL) }) || clients.check(ctx, s, &x) != nil {
			continue
		}
		if err := clients.save(ctx, s.db, &x); err != nil {
			return n, err
		}
		have = append(have, x)
		n++
	}
	return n, nil
}

func (s *Service) moveLanguages(ctx context.Context, m *move) (int, error) {
	c, err := s.subtitleSettings(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range m.langs {
		if !slices.Contains(c.Languages, l) {
			c.Languages, n = append(c.Languages, l), n+1
		}
	}
	return n, s.saveSubtitleSettings(ctx, c)
}

// ours turns a folder of theirs into a library folder and what is below it.
func (m *move) ours(p string) (root, rel string) {
	p = slashed(p)
	long := ""
	for _, f := range m.run.Folders {
		if from := slashed(f.From); strings.HasPrefix(p+"/", from+"/") && len(from) >= len(long) && f.To != "" {
			long, root, rel = from, f.To, strings.Trim(p[len(from):], "/")
		}
	}
	return root, rel
}

func (s *Service) moveTitles(ctx context.Context, m *move, profs map[int64]int64, report jobs.Report) (int, []string, error) {
	k, _ := kindOf(m.kind)
	all, err := s.targets(ctx, everyone)
	if err != nil {
		return 0, nil, err
	}
	n := 0
	var bad []string
	var last error
	failed := 0
	for i, x := range m.titles {
		report(0.9*float64(i)/float64(len(m.titles)), x.name())
		root, rel := m.ours(x.Path)
		lib := slices.IndexFunc(all, func(t target) bool { return t.Kind == k.ID && slices.Contains(t.Roots, root) })
		if lib < 0 {
			bad = append(bad, x.name()+" (no folder)")
			continue
		}
		t, err := s.Add(ctx, everyone, NewTitle{Kind: k.ID, IDs: x.ids(m.app), LibraryID: all[lib].ID, Root: root, ProfileID: profs[x.ProfileID], Series: x.Series, Monitor: "all"})
		var known *httpx.Error
		if errors.As(err, &known) && known.Status == http.StatusConflict {
			err = nil // it was here already, so only bring it up to date
		}
		if ctx.Err() != nil {
			return n, bad, ctx.Err()
		}
		if err != nil {
			bad, last, failed = append(bad, x.name()), err, failed+1
			s.log.Warn("could not take over a title", "title", x.name(), "error", err)
			if failed == 10 && n == 0 { // it will not get better
				return n, bad, last
			}
			continue
		}
		t.Monitored, t.MonitorNew = x.Monitored, x.New != "none"
		for _, l := range m.labels(x.Tags) {
			if !slices.Contains(t.Tags, l) {
				t.Tags = append(t.Tags, l)
			}
		}
		if t.Have == 0 && rel != "" && filepath.IsLocal(filepath.FromSlash(rel)) {
			t.Root, t.Path = root, rel
		}
		if err := s.saveTitle(ctx, s.db, &t); err != nil {
			return n, bad, err
		}
		if t.Have == 0 { // the folder may say what the names did not
			if err := s.adopt(ctx, t.LibraryID, t.ID); err != nil {
				return n, bad, err
			}
		}
		if err := s.moveUnits(ctx, m, k, x, t); err != nil {
			return n, bad, err
		}
		if m.run.Search && x.Monitored {
			if err := s.QueueSearch(ctx, t.ID, nil); err != nil {
				return n, bad, err
			}
		}
		n++
	}
	return n, bad, nil
}

// moveUnits follows the same episodes or albums.
func (s *Service) moveUnits(ctx context.Context, m *move, k Kind, x theirTitle, t Title) error {
	if k.Single {
		_, err := s.db.ExecContext(ctx, `UPDATE arr_units SET monitored = ? WHERE title_id = ?`, x.Monitored, t.ID)
		return err
	}
	at := fmt.Sprintf("/episode?seriesId=%d", x.ID)
	if m.app == "lidarr" {
		at = fmt.Sprintf("/album?artistId=%d", x.ID)
	}
	var theirs []struct {
		Season    int    `json:"seasonNumber"`
		Number    int    `json:"episodeNumber"`
		Title     string `json:"title"`
		Monitored bool   `json:"monitored"`
	}
	if err := m.get(ctx, s, at, &theirs); err != nil {
		return err
	}
	units, err := s.unitsBare(ctx, s.db, t.ID)
	if err != nil {
		return err
	}
	var follow, not []int64
	for _, u := range units {
		for _, e := range theirs {
			if k.Unit == "episode" && e.Season == u.Season && e.Number == u.Number || k.Unit != "episode" && strings.EqualFold(e.Title, u.Title) {
				if e.Monitored {
					follow = append(follow, u.ID)
				} else {
					not = append(not, u.ID)
				}
				break
			}
		}
	}
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for on, ids := range map[bool][]int64{true: follow, false: not} {
			if _, err := tx.ExecContext(ctx, `UPDATE arr_units SET monitored = ? WHERE id IN (SELECT value FROM json_each(?))`, on, toJSON(list(ids))); err != nil {
				return err
			}
		}
		return nil
	})
}

var theirEvents = map[string]string{"grabbed": "grabbed", "downloadFolderImported": "imported", "seriesFolderImported": "imported", "movieFolderImported": "imported", "downloadImported": "imported", "trackFileImported": "imported",
	"downloadFailed": "failed", "episodeFileDeleted": "deleted", "movieFileDeleted": "deleted", "trackFileDeleted": "deleted", "episodeFileRenamed": "renamed", "movieFileRenamed": "renamed"}

func (s *Service) moveHistory(ctx context.Context, m *move) (int, error) {
	k, _ := kindOf(m.kind)
	titles := map[int64]Title{}
	for _, x := range m.titles {
		if t, err := s.byID(ctx, k.ID, x.ids(m.app)); err == nil {
			titles[x.ID] = t
		} else if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	type record struct {
		Date    time.Time         `json:"date"`
		Event   string            `json:"eventType"`
		Name    string            `json:"sourceTitle"`
		Series  int64             `json:"seriesId"`
		Movie   int64             `json:"movieId"`
		Artist  int64             `json:"artistId"`
		Data    map[string]string `json:"data"`
		Quality struct {
			Quality struct{ Name string } `json:"quality"`
		} `json:"quality"`
	}
	var all []record
	for page := 1; len(all) < maxMoved; page++ {
		var res struct {
			Total   int      `json:"totalRecords"`
			Records []record `json:"records"`
		}
		if err := m.get(ctx, s, fmt.Sprintf("/history?page=%d&pageSize=500&sortKey=date&sortDirection=descending", page), &res); err != nil {
			return 0, err
		}
		all = append(all, res.Records...)
		if len(res.Records) == 0 || len(all) >= res.Total {
			break
		}
	}
	slices.Reverse(all) // the list is shown by id, so the oldest goes first
	n := 0
	return n, db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		// Taking over twice does not double it.
		if _, err := tx.ExecContext(ctx, `DELETE FROM arr_history WHERE json_extract(data, '$.from') = ?`, m.app); err != nil {
			return err
		}
		for _, r := range all {
			event, t := theirEvents[r.Event], titles[r.Series+r.Movie+r.Artist]
			if event == "" || t.ID == 0 {
				continue
			}
			label := t.Label(nil)
			if got := release.Parse(r.Name); !k.Single && len(got.Seasons) == 1 && len(got.Episodes) == 1 {
				label = t.Label([]Unit{{Season: got.Seasons[0], Number: got.Episodes[0]}})
			}
			data := map[string]any{"from": m.app, "quality": r.Quality.Quality.Name}
			for _, key := range []string{"indexer", "reason", "message", "size"} {
				if v := r.Data[key]; v != "" {
					data[key] = v
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO arr_history (at, event, title_id, title, name, data) VALUES (?,?,?,?,?,?)`, r.Date.UnixMilli(), event, t.ID, label, r.Name, toJSON(data)); err != nil {
				return err
			}
			n++
		}
		return nil
	})
}

func (s *Service) moveRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/arr/move/preview", Access: httpx.Admin, Summary: "Read a Sonarr, Radarr, Lidarr, Whisparr, Prowlarr or Bazarr, and show what can be taken over. Nothing is changed", Req: MoveFrom{}, Resp: MovePlan{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in MoveFrom
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			p, err := s.planMove(r.Context(), auth.From(r.Context()), in)
			if err != nil {
				return err
			}
			return httpx.JSON(w, p)
		}},
		{Method: "POST", Path: "/api/arr/move", Access: httpx.Admin, Summary: "Take over the chosen parts of a preview, in the background", Req: MoveRun{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in MoveRun
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			if err := s.startMove(r.Context(), in); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
}
