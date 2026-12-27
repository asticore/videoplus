package arr

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/httpx"
)

// The TRaSH Guides are quality profiles and custom formats that people keep up
// to date for Radarr and Sonarr. This file turns them into ours.

// theirs names the app that a kind takes profiles and settings from.
var theirs = map[string]string{"movies": "radarr", "tv": "sonarr"}

// spec is a condition of a custom format, as Radarr and Sonarr write it.
type spec struct {
	Name     string          `json:"name"`
	Impl     string          `json:"implementation"`
	Negate   bool            `json:"negate"`
	Required bool            `json:"required"`
	Fields   json.RawMessage `json:"fields"`
}

// theirFormat is a custom format of theirs. The guides use a trash_id and the
// apps a number.
type theirFormat struct {
	TrashID string         `json:"trash_id"`
	ID      int64          `json:"id"`
	Name    string         `json:"name"`
	InNames bool           `json:"includeCustomFormatWhenRenaming"`
	Scores  map[string]int `json:"trash_scores"`
	Specs   []spec         `json:"specifications"`
}

// theirItem is a quality or a group of them. The guides give plain names.
type theirItem struct {
	Name    string `json:"name"`
	Allowed bool   `json:"allowed"`
	Items   []any  `json:"items"`
}

type theirProfile struct {
	TrashID     string            `json:"trash_id"`
	Name        string            `json:"name"`
	About       string            `json:"trash_description"`
	ScoreSet    string            `json:"trash_score_set"`
	Upgrades    bool              `json:"upgradeAllowed"`
	Cutoff      string            `json:"cutoff"`
	MinScore    int               `json:"minFormatScore"`
	CutoffScore int               `json:"cutoffFormatScore"`
	MinStep     int               `json:"minUpgradeFormatScore"`
	Language    string            `json:"language"`
	Items       []theirItem       `json:"items"`
	Formats     map[string]string `json:"formatItems"`
}

// theirGroup is a set of formats that belongs to some profiles.
type theirGroup struct {
	Default any `json:"default"`
	Formats []struct {
		TrashID  string `json:"trash_id"`
		Required bool   `json:"required"`
		Default  any    `json:"default"`
	} `json:"custom_formats"`
	Profiles struct {
		Include map[string]string `json:"include"`
		Exclude map[string]string `json:"exclude"`
	} `json:"quality_profiles"`
}

// named reports whether a list of profiles, by name with their id, has one.
func named(l map[string]string, p theirProfile) bool {
	for name, id := range l {
		if name == p.Name || id == p.TrashID {
			return true
		}
	}
	return false
}

func yes(v any) bool { return v == true || v == "true" }

type guideApp struct {
	formats  map[string]theirFormat
	profiles []theirProfile
	groups   []theirGroup
}

type guide struct {
	at   time.Time
	apps map[string]*guideApp
}

// GuideProfile is a profile of the guides that can be added.
type GuideProfile struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	About     string `json:"about"`
	ProfileID int64  `json:"profileId"` // when it was added
}

const maxGuideFile = 1 << 20

// readGuide downloads the guides. They come as one archive, of which only the
// small data files are kept.
func (s *Service) readGuide(ctx context.Context) (*guide, error) {
	s.mu.Lock()
	g := s.guide
	s.mu.Unlock()
	if g != nil && time.Since(g.at) < 10*time.Minute {
		return g, nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", s.guides, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", fetch.Agent)
	c, err := fetch.Client("", 10*time.Minute)
	if err != nil {
		return nil, err
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the TRaSH Guides can't be reached: %w", fetch.Clean(err))
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the TRaSH Guides can't be reached: %w", &fetch.StatusError{Status: res.StatusCode})
	}
	if g, err = parseGuide(res.Body); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.guide = g
	s.mu.Unlock()
	time.AfterFunc(11*time.Minute, func() { // it is large, so do not hold on to it
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.guide == g {
			s.guide = nil
		}
	})
	return g, nil
}

func parseGuide(r io.Reader) (*guide, error) {
	z, err := gzip.NewReader(r)
	if err != nil {
		return nil, errors.New("the TRaSH Guides sent something that can't be read")
	}
	g := &guide{at: time.Now(), apps: map[string]*guideApp{}}
	for _, app := range theirs {
		g.apps[app] = &guideApp{formats: map[string]theirFormat{}}
	}
	t := tar.NewReader(z)
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errors.New("the download of the TRaSH Guides broke off")
		}
		_, rest, ok := strings.Cut(h.Name, "/docs/json/")
		parts := strings.Split(rest, "/")
		if !ok || len(parts) != 3 || path.Ext(rest) != ".json" || h.Size > maxGuideFile || g.apps[parts[0]] == nil {
			continue
		}
		raw, err := io.ReadAll(t)
		if err != nil {
			return nil, errors.New("the download of the TRaSH Guides broke off")
		}
		app := g.apps[parts[0]]
		// One file that can't be read does not spoil the rest.
		switch parts[1] {
		case "cf":
			var f theirFormat
			if json.Unmarshal(raw, &f) == nil && f.TrashID != "" {
				app.formats[f.TrashID] = f
			}
		case "quality-profiles":
			var p theirProfile
			if json.Unmarshal(raw, &p) == nil && p.TrashID != "" {
				app.profiles = append(app.profiles, p)
			}
		case "cf-groups":
			var x theirGroup
			if json.Unmarshal(raw, &x) == nil {
				app.groups = append(app.groups, x)
			}
		}
	}
	for _, a := range g.apps {
		slices.SortFunc(a.profiles, func(a, b theirProfile) int { return cmp.Compare(a.Name, b.Name) })
	}
	return g, nil
}

// Numbers that stand for something in Radarr and Sonarr.
var (
	theirSources = map[string][]release.Source{
		"radarr": {release.SourceUnknown, release.SourceCam, release.SourceTelesync, release.SourceTelecine, release.SourceWorkprint, release.SourceDVD, release.SourceTV, release.SourceWeb, release.SourceWebRip, release.SourceBluray},
		"sonarr": {release.SourceUnknown, release.SourceTV, "raw", release.SourceWeb, release.SourceWebRip, release.SourceDVD, release.SourceBluray, "remux"},
	}
	theirLanguages = map[string][]string{
		"radarr": strings.Split(",en,fr,es,de,it,da,nl,ja,is,zh,ru,pl,vi,sv,no,fi,tr,pt,nl,el,ko,hu,he,lt,cs,hi,ro,th,bg,pt-br,ar,uk,fa,bn,sk,lv,es-419,ca,hr,sr,bs,et,ta,id,te,mk,sl,ml,kn,sq,af,mr,tl,ur,rm,mn,ka,ga", ","),
		"sonarr": strings.Split(",en,fr,es,de,it,da,nl,ja,is,zh,ru,pl,vi,sv,no,fi,tr,pt,nl,el,ko,hu,he,lt,cs,ar,hi,bg,ml,uk,sk,th,pt-br,es-419,ro,lv,fa,ca,hr,sr,bs,et,ta,id,mk,sl,az,uz,ms,ur,rm,ka,ga", ","),
	}
)

func languageOf(app string, id int) string {
	switch l := theirLanguages[app]; {
	case id == -1:
		return "any"
	case id == -2:
		return "original"
	case id > 0 && id < len(l):
		return l[id]
	}
	return ""
}

// languageNamed reads a language as the guides and apps write it.
func languageNamed(s string) string {
	switch s = strings.ToLower(s); s {
	case "any", "original":
		return s
	case "portuguese (brazil)":
		return "pt-br"
	case "spanish (latino)":
		return "es-419"
	}
	return release.LanguageCode(s)
}

// fields reads the settings of a condition: {"value": 1} in the guides, and
// [{"name": "value", "value": 1}] in the apps.
func (x spec) fields() map[string]any {
	out := map[string]any{}
	if json.Unmarshal(x.Fields, &out) == nil {
		return out
	}
	var l []struct {
		Name  string
		Value any
	}
	if json.Unmarshal(x.Fields, &l) == nil {
		out = map[string]any{}
		for _, f := range l {
			out[f.Name] = f.Value
		}
	}
	return out
}

func number(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case string:
		i, err := strconv.Atoi(n)
		if err == nil {
			return i
		}
	}
	return -99
}

// condition translates one condition. ok is false when we have nothing like it.
func (x spec) condition(app string) (c Condition, ok bool) {
	f := x.fields()
	c = Condition{Name: x.Name, Negate: x.Negate, Required: x.Required}
	v := f["value"]
	switch x.Impl {
	case "ReleaseTitleSpecification":
		c.Type = "title"
	case "ReleaseGroupSpecification":
		c.Type = "group"
	case "EditionSpecification":
		c.Type = "edition"
	case "SourceSpecification":
		n, l := number(v), theirSources[app]
		if n <= 0 || n >= len(l) {
			return c, false
		}
		if c.Type, c.Value = "source", string(l[n]); l[n] == "raw" || l[n] == "remux" {
			c.Type = "modifier"
		}
		return c, true
	case "ResolutionSpecification":
		c.Type, c.Value = "resolution", strconv.Itoa(number(v))
		return c, number(v) > 0
	case "QualityModifierSpecification":
		c.Type = "modifier"
		switch number(v) {
		case 2:
			c.Type, c.Value = "source", string(release.SourceScreener)
		case 3:
			c.Value = string(release.ModRaw)
		case 4:
			c.Value = string(release.ModDisk)
		case 5:
			c.Value = string(release.ModRemux)
		default:
			return c, false
		}
		return c, true
	case "LanguageSpecification":
		c.Type, c.Value = "language", languageOf(app, number(v))
		return c, c.Value != "" && !yes(f["exceptLanguage"])
	case "SizeSpecification", "YearSpecification":
		c.Type = map[string]string{"SizeSpecification": "size", "YearSpecification": "year"}[x.Impl]
		c.Value = fmt.Sprintf("%v-%v", f["min"], f["max"])
		return c, f["min"] != nil && f["max"] != nil
	case "IndexerFlagSpecification":
		c.Type, c.Value = "flag", "freeleech"
		return c, number(v) == 1
	case "ReleaseTypeSpecification":
		c.Type = "pack"
		if n := number(v); n >= 1 && n <= 3 {
			c.Value = []string{"single", "multi", "season"}[n-1]
			return c, true
		}
		return c, false
	default:
		return c, false
	}
	c.Value, _ = v.(string)
	return c, c.Value != ""
}

// format translates a custom format. ok is false when it can't work here.
func (f theirFormat) format(app string) (Format, bool) {
	out := Format{Name: f.Name, InNames: f.InNames, Guide: f.TrashID, Conditions: []Condition{}}
	for _, x := range f.Specs {
		c, ok := x.condition(app)
		if ok && (c.Type == "title" || c.Type == "group" || c.Type == "edition") {
			_, err := pattern(c.Value)
			ok = err == nil
		}
		if ok {
			out.Conditions = append(out.Conditions, c)
		} else if x.Required && !x.Negate {
			return out, false
		}
	}
	return out, len(out.Conditions) > 0
}

var remuxName = regexp.MustCompile(`^Bluray-(\d+p) Remux$`)

// steps translates qualities, best or worst first, to ours, worst first.
func theirSteps(items []theirItem, k Kind) ([]Step, map[string]string) {
	rank := func(name string) int {
		return slices.IndexFunc(k.Qualities, func(q release.Quality) bool { return q.Name == name })
	}
	names := map[string]string{} // theirs to ours, for the cutoff
	var out []Step
	lone := []int{}
	for _, i := range items {
		st := Step{Name: remuxName.ReplaceAllString(i.Name, "Remux-$1"), Allowed: i.Allowed}
		if len(i.Items) == 0 {
			i.Items = []any{i.Name}
		}
		for _, q := range i.Items {
			name, _ := q.(string)
			name = remuxName.ReplaceAllString(name, "Remux-$1")
			if rank(name) >= 0 {
				st.Qualities = append(st.Qualities, name)
			}
		}
		if len(st.Qualities) == 0 {
			continue
		}
		names[i.Name] = st.Name
		out = append(out, st)
		if !st.Allowed { // what is allowed can be in any order
			lone = append(lone, rank(st.Qualities[0]))
		}
	}
	if n := len(lone); n > 1 && lone[0] > lone[n-1] || n < 2 {
		slices.Reverse(out)
	}
	return out, names
}

// applyGuide adds or updates a profile of the guides with its formats.
func (s *Service) applyGuide(ctx context.Context, g *guide, id string) (Profile, error) {
	for _, k := range kinds {
		app := g.apps[theirs[k.ID]]
		if app == nil {
			continue
		}
		i := slices.IndexFunc(app.profiles, func(p theirProfile) bool { return p.TrashID == id })
		if i >= 0 {
			return s.applyProfile(ctx, app, theirs[k.ID], k, app.profiles[i])
		}
	}
	return Profile{}, httpx.NotFound("The guides have no such profile any more.")
}

func (s *Service) applyProfile(ctx context.Context, app *guideApp, from string, k Kind, p theirProfile) (Profile, error) {
	want := map[string]bool{}
	for _, id := range p.Formats {
		want[id] = true
	}
	for _, x := range app.groups {
		in, out := named(x.Profiles.Include, p), named(x.Profiles.Exclude, p)
		if !yes(x.Default) || out || len(x.Profiles.Include) > 0 && !in {
			continue
		}
		for _, f := range x.Formats {
			if f.Required || yes(f.Default) {
				want[f.TrashID] = true
			}
		}
	}
	scores := map[string]int{}
	for id := range want {
		f, ok := app.formats[id]
		if !ok {
			continue
		}
		score, ok := f.Scores[p.ScoreSet]
		if !ok {
			score = f.Scores["default"]
		}
		ours, ok := f.format(from)
		if !ok {
			s.log.Info("skipped a custom format of the guides", "name", f.Name)
			continue
		}
		name, err := s.saveFormat(ctx, k, ours)
		if err != nil {
			return Profile{}, err
		}
		if score != 0 {
			scores[name] = score
		}
	}
	all, err := profiles.list(ctx, s.db)
	if err != nil {
		return Profile{}, err
	}
	out := Profile{Guide: p.TrashID}
	if i := slices.IndexFunc(all, func(x Profile) bool { return x.Guide == p.TrashID }); i >= 0 {
		out = all[i] // keep its name and the points of the owner's own formats
		ours, err := s.guided(ctx)
		if err != nil {
			return Profile{}, err
		}
		for name, n := range out.Scores {
			if _, set := scores[name]; !set && !ours[name] {
				scores[name] = n
			}
		}
	} else {
		out.Name = p.Name
	}
	steps, names := theirSteps(p.Items, k)
	out.Kind, out.Steps, out.Upgrades, out.Cutoff, out.Scores = k.ID, steps, p.Upgrades, names[p.Cutoff], scores
	out.MinScore, out.CutoffScore, out.MinStep = p.MinScore, p.CutoffScore, p.MinStep
	if out.Language = languageNamed(p.Language); out.Language == "" {
		out.Language = "any"
	}
	if err := checkProfile(ctx, s, &out); err != nil {
		return out, err
	}
	return out, profiles.save(ctx, s.db, &out)
}

// guided names the formats that come from the guides.
func (s *Service) guided(ctx context.Context) (map[string]bool, error) {
	l, err := formats.list(ctx, s.db)
	out := map[string]bool{}
	for _, f := range l {
		out[f.Name] = f.Guide != ""
	}
	return out, err
}

// saveFormat adds a format, or updates the one with the same guide id. Movies
// and TV have different formats with the same name, so the second gets a longer
// one. It returns the name.
func (s *Service) saveFormat(ctx context.Context, k Kind, f Format) (string, error) {
	all, err := formats.list(ctx, s.db)
	if err != nil {
		return "", err
	}
	if i := slices.IndexFunc(all, func(x Format) bool { return f.Guide != "" && x.Guide == f.Guide }); i >= 0 {
		f.ID, f.Name, f.InNames = all[i].ID, all[i].Name, all[i].InNames
	} else {
		name := f.Name
		for n := 1; slices.ContainsFunc(all, func(x Format) bool { return strings.EqualFold(x.Name, f.Name) }); n++ {
			f.Name = name + " (" + k.Name + ")"
			if n > 1 {
				f.Name = fmt.Sprintf("%s (%s %d)", name, k.Name, n)
			}
		}
	}
	if err := checkFormat(ctx, s, &f); err != nil {
		return "", err
	}
	return f.Name, formats.save(ctx, s.db, &f)
}

// syncGuides updates the profiles that follow the guides, once a week.
func (s *Service) syncGuides(ctx context.Context) error {
	last, err := s.lastRun(ctx, "guides")
	if err != nil || time.Since(last) < 7*24*time.Hour {
		return err
	}
	all, err := profiles.list(ctx, s.db)
	if err != nil || !slices.ContainsFunc(all, func(p Profile) bool { return p.Guide != "" }) {
		return err
	}
	g, err := s.readGuide(ctx)
	if err != nil {
		return err
	}
	for _, p := range all {
		if p.Guide == "" {
			continue
		}
		var known *httpx.Error
		if _, err := s.applyGuide(ctx, g, p.Guide); errors.As(err, &known) {
			s.log.Warn("could not update a profile from the guides", "profile", p.Name, "error", err)
		} else if err != nil {
			return err
		}
	}
	return s.markRun(ctx, "guides")
}

var tags = regexp.MustCompile(`<[^>]*>`)

func (s *Service) guideRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/arr/guides", Access: httpx.Admin, Summary: "Quality profiles of the TRaSH Guides", Resp: []GuideProfile{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			g, err := s.readGuide(r.Context())
			if err != nil {
				return unavailable(r.Context(), err)
			}
			all, err := profiles.list(r.Context(), s.db)
			if err != nil {
				return err
			}
			out := []GuideProfile{}
			for _, k := range kinds {
				if app := g.apps[theirs[k.ID]]; app != nil {
					for _, p := range app.profiles {
						x := GuideProfile{ID: p.TrashID, Kind: k.ID, Name: p.Name, About: strings.TrimSpace(tags.ReplaceAllString(p.About, " "))}
						if i := slices.IndexFunc(all, func(o Profile) bool { return o.Guide == p.TrashID }); i >= 0 {
							x.ProfileID = all[i].ID
						}
						out = append(out, x)
					}
				}
			}
			return httpx.JSON(w, out)
		}},
		{Method: "POST", Path: "/api/arr/guides/{id}", Access: httpx.Admin, Summary: "Add a profile of the TRaSH Guides with its custom formats, or update it now. It stays up to date until its guide field is cleared", Resp: Profile{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			g, err := s.readGuide(r.Context())
			if err != nil {
				return unavailable(r.Context(), err)
			}
			p, err := s.applyGuide(r.Context(), g, r.PathValue("id"))
			if err != nil {
				return err
			}
			return httpx.JSON(w, p)
		}},
	}
}
