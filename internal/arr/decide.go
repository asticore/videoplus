package arr

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
)

// round is everything needed to judge releases for one title.
type round struct {
	*env
	kind     Kind
	title    Title
	units    []Unit
	profile  Profile
	delay    Delay
	indexers map[int64]indexer.Config
	clients  []download.Config
	queue    []Grab
	blocked  map[string]string // hash to reason
	manual   bool              // a person is looking, so what is not monitored counts too
	asked    bool              // a person named the units to look for
	now      time.Time
}

func (s *Service) round(ctx context.Context, e *env, t Title) (*round, error) {
	k, ok := kindOf(t.Kind)
	if !ok {
		return nil, fmt.Errorf("%s is switched off", t.Kind)
	}
	r := &round{env: e, kind: k, title: t, profile: e.profile(t), delay: e.delay(t), indexers: map[int64]indexer.Config{}, blocked: map[string]string{}, now: time.Now()}
	var err error
	if r.units, err = s.Units(ctx, t); err != nil {
		return nil, err
	}
	list, err := indexers.list(ctx, s.db)
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		r.indexers[x.ID] = x
	}
	if r.clients, err = clients.list(ctx, s.db); err != nil {
		return nil, err
	}
	if r.queue, err = s.grabs(ctx, `title_id = ? AND state NOT IN ('imported','failed')`, t.ID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT hash, reason FROM arr_blocklist WHERE title_id = ? OR title_id IS NULL`, t.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h, why string
		if err := rows.Scan(&h, &why); err != nil {
			return nil, err
		}
		r.blocked[h] = why
	}
	return r, rows.Err()
}

// identity names a release, to recognise it again.
func identity(r indexer.Result) string {
	if r.InfoHash != "" {
		return strings.ToLower(r.InfoHash)
	}
	return fmt.Sprintf("%d %s", r.IndexerID, r.GUID)
}

// isTitle reports whether a release name is about the title.
func (t Title) isTitle(r release.Release) bool {
	names := map[string]bool{release.Key(t.Title): true}
	for _, a := range append([]string{t.Original}, t.Aliases...) {
		if k := release.Key(a); k != "" {
			names[k] = true
		}
	}
	if t.Year > 0 { // "Show 2024" for one of two shows with a name
		names[release.Key(fmt.Sprint(t.Title, " ", t.Year))] = true
	}
	delete(names, "")
	return slices.ContainsFunc(append([]string{r.Title}, r.Titles...), func(n string) bool { return names[release.Key(n)] })
}

func (r *round) judge(res indexer.Result) *Candidate {
	c := &Candidate{Result: res, Release: r.kind.Parse(res.Title), TitleID: r.title.ID, Units: []int64{}, Formats: []string{}, Rejections: []Rejection{}, judged: r.now.UnixMilli()}
	no := func(format string, a ...any) {
		c.Rejections = append(c.Rejections, Rejection{Text: fmt.Sprintf(format, a...)})
	}
	later := func(format string, a ...any) {
		c.Rejections = append(c.Rejections, Rejection{Text: fmt.Sprintf(format, a...), Temporary: true})
	}
	x := r.indexers[res.IndexerID]
	c.priority = x.Priority
	rel := &c.Release
	if len(res.Languages) > 0 && len(rel.Languages) == 0 {
		rel.Languages = res.Languages
	}

	switch {
	case !r.title.isTitle(*rel):
		no("This is a different title")
	case r.kind.Single && rel.Year > 0 && r.title.Year > 0 && abs(rel.Year-r.title.Year) > 1:
		no("This is from a different year (%d)", rel.Year)
	case !r.kind.Single && rel.Year > 1900 && r.title.Year > 0 && rel.Date == "" && abs(rel.Year-r.title.Year) > 1 && !slices.Contains(rel.Seasons, rel.Year) && !r.unitYear(rel.Year):
		no("This is a show from a different year (%d)", rel.Year)
	}
	for source, id := range res.IDs {
		if mine := r.title.IDs[source]; mine != "" && strings.TrimLeft(strings.TrimPrefix(mine, "tt"), "0") != strings.TrimLeft(strings.TrimPrefix(id, "tt"), "0") && id != "0" && !r.title.isTitle(*rel) {
			no("The source files it under another title")
			break
		}
	}
	var units []Unit
	if len(c.Rejections) == 0 {
		var why string
		if units, why = r.kind.Match(r.title, r.units, *rel); len(units) == 0 {
			no("%s", why)
		}
	}
	c.Units, c.Label = unitIDs(units), r.title.Label(units)
	if len(units) == 0 {
		c.Label = ""
	}
	c.step = r.profile.step(rel.Quality.Name)
	c.Score, c.Formats = r.score(r.profile, subject{Release: *rel, Size: res.Size, Original: r.title.Language, Freeleech: res.Freeleech, Units: len(units), Year: r.title.Year})

	if !r.profile.allows(rel.Quality.Name) {
		no("%s is not in the profile %s", rel.Quality.Name, r.profile.Name)
	}
	if c.Score < r.profile.MinScore {
		no("The score %d is below the profile's %d", c.Score, r.profile.MinScore)
	}
	if want := r.profile.Language; want != "any" && len(rel.Languages) > 0 {
		if want == "original" {
			want = r.title.Language
		}
		if want != "" && !slices.Contains(rel.Languages, want) && !rel.Multi {
			no("It is not in the right language")
		}
	}
	if rel.Hardcoded && !r.Hardcoded {
		no("It has burned-in subtitles")
	}
	if why, ok := r.blocked[identity(res)]; ok {
		no("It is on the blocklist: %s", why)
	}
	r.judgeSize(c, units, no)
	for _, rule := range r.rules {
		if !rule.Enabled || !tagged(rule.Tags, r.title.Tags) || rule.Indexer != 0 && rule.Indexer != res.IndexerID {
			continue
		}
		if len(rule.Required) > 0 && !slices.ContainsFunc(rule.Required, func(w string) bool { return hasTerm(res.Title, w) }) {
			no("The name has none of: %s", strings.Join(rule.Required, ", "))
		}
		for _, w := range rule.Ignored {
			if hasTerm(res.Title, w) {
				no("The name has %s, which a rule refuses", w)
			}
		}
	}
	if res.Protocol == indexer.Torrent && res.Seeders != nil && *res.Seeders < max(1, x.MinSeeders) {
		later("Too few people share it (%d)", *res.Seeders)
	}
	if res.Protocol == indexer.Usenet && r.MaxAgeDays > 0 && res.Published > 0 && r.now.UnixMilli()-res.Published > int64(r.MaxAgeDays)*86_400_000 {
		no("It is older than your Usenet provider keeps")
	}
	if age := time.Duration(r.now.UnixMilli()-res.Published) * time.Millisecond; res.Protocol == indexer.Usenet && res.Published > 0 && age < time.Duration(r.minAge)*time.Minute {
		later("It was posted so recently that parts may be missing")
	}
	if !slices.ContainsFunc(r.clients, func(d download.Config) bool { return d.Enabled && d.Protocol == res.Protocol }) {
		later("There is no %s download program", res.Protocol)
	}
	r.judgeUnits(c, units, no, later)

	if len(c.Rejections) == 0 && !r.manual {
		if wait := r.wait(c); wait > 0 {
			c.waiting = true
			later("Waiting %s for a better release", minutes(wait))
		}
	}
	c.Accepted = len(c.Rejections) == 0
	return c
}

func abs(n int) int { return max(n, -n) }

func minutes(d time.Duration) string {
	if d >= 48*time.Hour {
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
	if d >= 2*time.Hour {
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
	if d <= time.Minute {
		return "a minute"
	}
	return fmt.Sprintf("%d minutes", int(d.Minutes())+1)
}

// unitYear reports whether something aired that year, since some releases name
// the year of the season.
func (r *round) unitYear(y int) bool {
	return slices.ContainsFunc(r.units, func(u Unit) bool { return strings.HasPrefix(u.Released, fmt.Sprint(y)) })
}

func (r *round) judgeSize(c *Candidate, units []Unit, no func(string, ...any)) {
	if c.Size <= 0 {
		return
	}
	if r.MaxSizeGB > 0 && c.Size > int64(r.MaxSizeGB)<<30 {
		no("It is larger than %d GB", r.MaxSizeGB)
	}
	total := 0
	for _, u := range units {
		run := u.Runtime
		if run == 0 {
			run = r.title.Runtime
		}
		if run == 0 {
			return
		}
		total += run
	}
	if total == 0 {
		return
	}
	mb, lim := float64(c.Size)/(1<<20), r.sizes(c.Release.Quality)
	if mb < lim.Min*float64(total) {
		no("It is too small for %s", c.Release.Quality.Name)
	}
	if lim.Max > 0 && mb > lim.Max*float64(total) {
		no("It is too large for %s", c.Release.Quality.Name)
	}
}

func (r *round) judgeUnits(c *Candidate, units []Unit, no, later func(string, ...any)) {
	today := r.now.AddDate(0, 0, 1).Format(time.DateOnly)
	rel := c.Release
	skipped, reasons := 0, []string{}
	for _, u := range units {
		if !r.manual && !r.asked && (!u.Monitored || !r.title.Monitored) {
			skipped++
			continue
		}
		if !r.BeforeOut && !r.manual && !r.asked && (u.Released == "" || u.Released > today) {
			later("%s is not out yet", r.title.Label([]Unit{u}))
			return
		}
		if u.File != nil {
			if u.File.Hash != "" && u.File.Hash == identity(c.Result) {
				reasons = append(reasons, "You already have this exact release")
				continue
			}
			revision := rel.Revision
			if !r.Propers {
				revision = 1
			}
			if ok, why := r.profile.better(rel.Quality.Name, revision, c.Score, *u.File); !ok {
				reasons = append(reasons, why)
				continue
			}
		}
		for _, g := range r.queue {
			if !slices.Contains(g.Units, u.ID) {
				continue
			}
			have := File{Quality: g.Release.Quality, Revision: g.Release.Revision, Score: g.Release.Score}
			if ok, _ := r.profile.better(rel.Quality.Name, rel.Revision, c.Score, have); !ok {
				reasons = append(reasons, "As good a release is already being downloaded")
				break
			}
		}
	}
	if len(units) > 0 && skipped == len(units) {
		no("You don't follow %s", r.title.Label(units))
		return
	}
	// A pack is worth taking when it improves something and makes nothing worse.
	if len(reasons) > 0 && (len(units) == 1 || len(reasons) >= len(units)-skipped || slices.ContainsFunc(reasons, func(s string) bool { return strings.Contains(s, "better quality") })) {
		no("%s", reasons[0])
	}
}

// wait returns how long the delay still holds a release back.
func (r *round) wait(c *Candidate) time.Duration {
	mins := r.delay.Torrent
	if c.Protocol == indexer.Usenet {
		mins = r.delay.Usenet
	}
	if mins == 0 {
		return 0
	}
	best := -1
	for i, s := range r.profile.Steps {
		if s.Allowed {
			best = i
		}
	}
	if cut := r.profile.step(r.profile.Cutoff); cut >= 0 {
		best = min(best, cut)
	}
	if !r.delay.NoTop && c.step >= best && (r.delay.Prefer == "" || r.delay.Prefer == c.Protocol) {
		return 0
	}
	from := c.Published
	if from == 0 {
		from = r.now.UnixMilli()
	}
	return max(0, time.UnixMilli(from).Add(time.Duration(mins)*time.Minute).Sub(r.now))
}

// sort puts the best first, and accepted ones before the rest.
func (r *round) sort(list []*Candidate) {
	slices.SortStableFunc(list, func(a, b *Candidate) int {
		if a.Accepted != b.Accepted {
			if a.Accepted {
				return -1
			}
			return 1
		}
		var want int64
		return compare(a, b, r.delay, want)
	})
}

// choose picks what to download so that no unit is taken twice.
func choose(list []*Candidate) []*Candidate {
	taken := map[int64]bool{}
	var out []*Candidate
	for _, c := range list {
		if !c.Accepted && !c.waiting || slices.ContainsFunc(c.Units, func(u int64) bool { return taken[u] }) {
			continue
		}
		for _, u := range c.Units {
			taken[u] = true
		}
		if c.Accepted || c.waiting {
			out = append(out, c)
		}
	}
	return out
}

// Pick is what is remembered about a release that was chosen.
type Pick struct {
	Name      string           `json:"name"`
	Hash      string           `json:"hash"`
	Indexer   string           `json:"indexer"`
	IndexerID int64            `json:"indexerId"`
	Protocol  indexer.Protocol `json:"protocol"`
	Quality   string           `json:"quality"`
	Revision  int              `json:"revision"`
	Score     int              `json:"score"`
	Formats   []string         `json:"formats"`
	Languages []string         `json:"languages"`
	Group     string           `json:"group"`
	Size      int64            `json:"size"`
	InfoURL   string           `json:"infoUrl"`
	Published int64            `json:"published"`
	Manual    bool             `json:"manual"`
	// Set for a download that a person pasted: movies, tv or other, and where
	// to copy it to.
	To      string `json:"to,omitempty"`
	Library int64  `json:"library,omitempty"`
	Root    string `json:"root,omitempty"`
}

func (c *Candidate) pick(manual bool) Pick {
	langs := c.Release.Languages
	if langs == nil {
		langs = []string{}
	}
	return Pick{Name: c.Title, Hash: identity(c.Result), Indexer: c.Indexer, IndexerID: c.IndexerID, Protocol: c.Protocol, Quality: c.Release.Quality.Name, Revision: c.Release.Revision,
		Score: c.Score, Formats: c.Formats, Languages: langs, Group: c.Release.Group, Size: c.Size, InfoURL: c.InfoURL, Published: c.Published, Manual: manual}
}

func decode[T any](raw string) (T, error) {
	var v T
	err := json.Unmarshal([]byte(raw), &v)
	return v, err
}
