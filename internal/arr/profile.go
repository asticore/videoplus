package arr

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/httpx"
)

// Profile says which releases are good enough, and when to stop looking.
type Profile struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Steps runs from worst to best. Qualities in one step count as equal.
	Steps    []Step `json:"steps"`
	Upgrades bool   `json:"upgrades"`
	// Cutoff is the step to stop at.
	Cutoff string `json:"cutoff"`
	// Scores gives custom formats, by name, their points.
	Scores      map[string]int `json:"scores"`
	MinScore    int            `json:"minScore"`
	CutoffScore int            `json:"cutoffScore"` // upgrades by score stop here
	MinStep     int            `json:"minStep"`     // points an upgrade has to add
	Language    string         `json:"language"`    // any, original, or a code
	// Guide is the TRaSH Guides id when the profile is kept in sync.
	Guide string `json:"guide"`
}

// Step is one or more qualities that count as equally good.
type Step struct {
	Name      string   `json:"name"`
	Qualities []string `json:"qualities"`
	Allowed   bool     `json:"allowed"`
}

var profiles = document[Profile]{kind: "profile", id: func(p *Profile) *int64 { return &p.ID }, check: checkProfile,
	used: func(ctx context.Context, s *Service, id int64) error {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_titles WHERE profile_id = ?`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return httpx.Conflict("%d titles use this profile. Give them another one first.", n)
		}
		return nil
	}}

func checkProfile(_ context.Context, _ *Service, p *Profile) error {
	k, ok := kindOf(p.Kind)
	if !ok {
		return httpx.BadRequest("Choose what the profile is for.")
	}
	if p.Name = strings.TrimSpace(p.Name); p.Name == "" {
		return httpx.BadRequest("Give the profile a name.")
	}
	seen, allowed := map[string]bool{}, false
	for i := range p.Steps {
		st := &p.Steps[i]
		if len(st.Qualities) == 0 {
			return httpx.BadRequest("Every step needs a quality.")
		}
		for _, q := range st.Qualities {
			if seen[q] || !slices.ContainsFunc(k.Qualities, func(x release.Quality) bool { return x.Name == q }) {
				return httpx.BadRequest("%q is in the profile twice, or is not a quality.", q)
			}
			seen[q] = true
		}
		if st.Name == "" {
			st.Name = st.Qualities[0]
		}
		allowed = allowed || st.Allowed
	}
	for _, q := range k.Qualities { // new qualities start out refused
		if !seen[q.Name] {
			p.Steps = append([]Step{{Name: q.Name, Qualities: []string{q.Name}}}, p.Steps...)
		}
	}
	if !allowed {
		return httpx.BadRequest("Allow at least one quality.")
	}
	if c := p.step(p.Cutoff); c < 0 || !p.Steps[c].Allowed {
		for _, st := range p.Steps {
			if st.Allowed {
				p.Cutoff = st.Name
			}
		}
	}
	if p.Language == "" {
		p.Language = "any"
	}
	if p.Scores == nil {
		p.Scores = map[string]int{}
	}
	if p.CutoffScore == 0 {
		p.CutoffScore = 10000
	}
	p.MinStep = max(1, p.MinStep)
	return nil
}

// step finds a quality or a step by name. -1 means it is not there.
func (p Profile) step(name string) int {
	if i := slices.IndexFunc(p.Steps, func(s Step) bool { return s.Name == name }); i >= 0 {
		return i
	}
	return slices.IndexFunc(p.Steps, func(s Step) bool { return slices.Contains(s.Qualities, name) })
}

func (p Profile) allows(quality string) bool {
	i := p.step(quality)
	return i >= 0 && p.Steps[i].Allowed
}

// done reports whether a file is as good as the profile asks for.
func (p Profile) done(f File) bool {
	return !p.Upgrades || p.step(f.Quality) >= p.step(p.Cutoff) && f.Score >= p.CutoffScore
}

// better compares a release with the file or queued release it would replace,
// and says why it is not better.
func (p Profile) better(quality string, revision, score int, have File) (bool, string) {
	now, was := p.step(quality), p.step(have.Quality)
	switch {
	case !p.allows(have.Quality) && p.allows(quality):
		return true, ""
	case now < was:
		return false, "The one you have is better quality (" + have.Quality + ")"
	case !p.Upgrades && now >= was && revision <= have.Revision:
		return false, "The profile does not upgrade"
	case now > was:
		if was >= p.step(p.Cutoff) {
			return false, "The one you have already meets the profile's goal"
		}
		if score < have.Score && have.Score >= p.MinScore && score < p.MinScore {
			return false, "The one you have has a better score"
		}
		return true, ""
	case revision > have.Revision && score >= have.Score:
		return true, ""
	case revision < have.Revision:
		return false, "The one you have is a corrected release"
	case score <= have.Score:
		return false, "The one you have is just as good"
	case have.Score >= p.CutoffScore:
		return false, "The one you have already reached the profile's score"
	case score < have.Score+p.MinStep:
		return false, "The score is not enough of an improvement"
	}
	return true, ""
}

// Delay holds back releases for a while, in case a better one comes.
type Delay struct {
	ID      int64            `json:"id"`
	Prefer  indexer.Protocol `json:"prefer"`  // "" means no preference
	Usenet  int              `json:"usenet"`  // minutes
	Torrent int              `json:"torrent"` // minutes
	NoTop   bool             `json:"noTop"`   // also wait when it is the best quality allowed
	Tags    []string         `json:"tags"`    // empty applies to everything else
}

var delays = document[Delay]{kind: "delay", id: func(d *Delay) *int64 { return &d.ID }, check: func(_ context.Context, _ *Service, d *Delay) error {
	if d.Usenet < 0 || d.Torrent < 0 || d.Usenet > 60*24*60 || d.Torrent > 60*24*60 {
		return httpx.BadRequest("A delay is between 0 minutes and 60 days.")
	}
	return nil
}}

// Rule refuses releases by the words in their name.
type Rule struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Enabled  bool     `json:"enabled"`
	Required []string `json:"required"` // at least one has to be there. /pattern/ works
	Ignored  []string `json:"ignored"`  // none may be there
	Indexer  int64    `json:"indexer"`  // 0 means all
	Tags     []string `json:"tags"`
}

var rules = document[Rule]{kind: "rule", id: func(r *Rule) *int64 { return &r.ID }, check: func(_ context.Context, _ *Service, r *Rule) error {
	trim := func(l []string) []string {
		out := []string{}
		for _, w := range l {
			if w = strings.TrimSpace(w); w != "" {
				out = append(out, w)
			}
		}
		return out
	}
	r.Required, r.Ignored = trim(r.Required), trim(r.Ignored)
	if len(r.Required)+len(r.Ignored) == 0 {
		return httpx.BadRequest("Add a word that must or must not be in the name.")
	}
	for _, w := range append(slices.Clone(r.Required), r.Ignored...) {
		if t, ok := slashes(w); ok {
			if _, err := pattern(t); err != nil {
				return httpx.BadRequest("The pattern %s is not valid.", w)
			}
		}
	}
	return nil
}}

func slashes(w string) (string, bool) {
	if len(w) > 2 && w[0] == '/' {
		if i := strings.LastIndexByte(w, '/'); i > 0 {
			return w[1:i], true
		}
	}
	return "", false
}

func hasTerm(name, term string) bool {
	if t, ok := slashes(term); ok {
		return matches(t, name)
	}
	return strings.Contains(strings.ToLower(name), strings.ToLower(term))
}

// tagged picks what applies to a title: things without tags, or that share one.
func tagged(tags, title []string) bool {
	return len(tags) == 0 || slices.ContainsFunc(tags, func(t string) bool { return slices.Contains(title, t) })
}

// starters makes the profiles a new install begins with.
func starters(k Kind) []Profile {
	if k.Profiles != nil {
		return k.Profiles()
	}
	if !k.video() {
		all := Profile{Name: "Any", Kind: k.ID, Upgrades: true, Language: "any"}
		for i, q := range k.Qualities {
			all.Steps = append(all.Steps, Step{Name: q.Name, Qualities: []string{q.Name}, Allowed: i > 0})
		}
		return []Profile{all}
	}
	build := func(name, cutoff string, ok func(q release.Quality) bool) Profile {
		p := Profile{Name: name, Kind: k.ID, Upgrades: true, Cutoff: cutoff, Language: "original"}
		for _, q := range k.Qualities {
			// WEB-DL and WEBRip of one size count as equal, as the guides advise.
			if q.Source == release.SourceWeb && q.Modifier == release.ModNone && len(p.Steps) > 0 {
				if last := &p.Steps[len(p.Steps)-1]; strings.HasPrefix(last.Name, "WEBRip") {
					last.Name = strings.Replace(last.Name, "WEBRip-", "WEB ", 1)
					last.Qualities = append(last.Qualities, q.Name)
					continue
				}
			}
			p.Steps = append(p.Steps, Step{Name: q.Name, Qualities: []string{q.Name}, Allowed: ok(q)})
		}
		return p
	}
	normal := func(q release.Quality) bool {
		return q.Source != release.SourceUnknown && q.Source != release.SourceCam && q.Source != release.SourceTelesync && q.Source != release.SourceTelecine &&
			q.Source != release.SourceWorkprint && q.Source != release.SourceScreener && q.Modifier != release.ModDisk && q.Modifier != release.ModRaw
	}
	return []Profile{
		build("HD", "Bluray-1080p", func(q release.Quality) bool {
			return normal(q) && q.Modifier == release.ModNone && (q.Resolution == 720 || q.Resolution == 1080)
		}),
		build("4K", "Bluray-2160p", func(q release.Quality) bool {
			return normal(q) && q.Modifier == release.ModNone && q.Resolution >= 1080
		}),
		build("Small files", "WEB 720p", func(q release.Quality) bool {
			return normal(q) && q.Modifier == release.ModNone && q.Resolution <= 720
		}),
		build("Any", "Remux-2160p", normal),
	}
}

// Candidate is a release that was found, and what the engine thinks of it.
type Candidate struct {
	indexer.Result
	Release    release.Release `json:"release"`
	TitleID    int64           `json:"titleId"`
	Units      []int64         `json:"units"`
	Label      string          `json:"label"`
	Formats    []string        `json:"formats"`
	Score      int             `json:"score"`
	Accepted   bool            `json:"accepted"`
	Rejections []Rejection     `json:"rejections"`

	step     int
	priority int   // of the source
	waiting  bool  // refused only by the delay
	judged   int64 // when the queue it was judged against was read
}

// Rejection is a reason not to download something.
type Rejection struct {
	Text string `json:"text"`
	// Temporary means a later check may accept it.
	Temporary bool `json:"temporary"`
}

// compare sorts the best candidate first.
func compare(a, b *Candidate, d Delay, wantBytes int64) int {
	peers := func(c *Candidate) int {
		if c.Protocol != indexer.Torrent || c.Seeders == nil {
			return 0
		}
		return int(math.Round(math.Log10(float64(max(1, *c.Seeders)))))
	}
	prefer := func(c *Candidate) int {
		if d.Prefer != "" && c.Protocol == d.Prefer {
			return 1
		}
		return 0
	}
	age := func(c *Candidate) int64 { // Usenet releases get worse with age, in days
		if c.Protocol != indexer.Usenet {
			return 0
		}
		return c.Published / 86_400_000
	}
	off := func(c *Candidate) int64 { // hundreds of megabytes away from the usual size
		if wantBytes == 0 {
			return -c.Size / 200e6
		}
		n := (c.Size - wantBytes) / 200e6
		return max(n, -n)
	}
	return cmp.Or(
		cmp.Compare(b.step, a.step),
		cmp.Compare(b.Release.Revision, a.Release.Revision),
		cmp.Compare(b.Score, a.Score),
		cmp.Compare(prefer(b), prefer(a)),
		cmp.Compare(len(b.Units), len(a.Units)),
		cmp.Compare(a.priority, b.priority),
		cmp.Compare(peers(b), peers(a)),
		cmp.Compare(age(b), age(a)),
		cmp.Compare(off(a), off(b)),
	)
}
