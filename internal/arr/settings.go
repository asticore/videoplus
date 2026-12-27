package arr

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

const settingsKey = "arr.settings"

// Settings are the choices that are not lists.
type Settings struct {
	RSSMinutes int  `json:"rssMinutes"`
	Hardlinks  bool `json:"hardlinks"` // use one when the download is on the same disk
	// Recycle keeps replaced and deleted files for this many days. 0 removes
	// them at once.
	RecycleDays int    `json:"recycleDays"`
	FileMode    string `json:"fileMode"` // 0644, or "" to leave it
	FolderMode  string `json:"folderMode"`
	NFO         bool   `json:"nfo"`    // write details and pictures next to the media
	Extras      string `json:"extras"` // file types to bring along: srt,ass
	MinFreeGB   int    `json:"minFreeGb"`
	Rename      bool   `json:"rename"`
	Unmonitor   bool   `json:"unmonitor"` // stop following what was deleted from disk
	// Upgrades of releases already downloaded.
	Propers      bool `json:"propers"`    // take corrected releases
	Hardcoded    bool `json:"hardcoded"`  // allow burned-in subtitles
	BeforeOut    bool `json:"beforeOut"`  // take releases that claim to be early
	Retry        bool `json:"retry"`      // search again after a failed download
	MaxAgeDays   int  `json:"maxAgeDays"` // Usenet retention. 0 means no limit
	MaxSizeGB    int  `json:"maxSizeGb"`
	StalledHours int  `json:"stalledHours"` // give up on stuck downloads. 0 never does

	Naming map[string]Naming `json:"naming"` // by kind
	// Sizes overrides megabytes per minute, by quality.
	Sizes map[string]Size `json:"sizes"`
	// TMDB is a key for TMDB. When it is empty, the one from the metadata
	// settings is used.
	TMDB   string `json:"tmdb" secret:"1"`
	Region string `json:"region"` // two letters, for release dates and age ratings
}

// Size is a range in megabytes per minute. Max 0 means no limit.
type Size struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

func defaults() Settings {
	s := Settings{RSSMinutes: 15, Hardlinks: true, RecycleDays: 14, NFO: true, Extras: "srt,ass,ssa,sub,idx,vtt", MinFreeGB: 1, Rename: true, Unmonitor: true,
		Propers: true, Retry: true, StalledHours: 48, Naming: map[string]Naming{}, Sizes: map[string]Size{}, Region: "US"}
	return s
}

// Settings returns the current settings with every kind's naming filled in.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	c, err := settings.Get(ctx, s.db, settingsKey, defaults())
	if err != nil {
		return c, err
	}
	if c.Naming == nil {
		c.Naming = map[string]Naming{}
	}
	if c.Sizes == nil {
		c.Sizes = map[string]Size{}
	}
	for _, k := range kinds {
		n := c.Naming[k.ID]
		if n.Folder == "" {
			n.Folder = k.Naming.Folder
		}
		if n.Season == "" {
			n.Season = k.Naming.Season
		}
		if n.File == "" {
			n.File = k.Naming.File
		}
		if n.Daily == "" {
			n.Daily = k.Naming.Daily
		}
		if n.Anime == "" {
			n.Anime = k.Naming.Anime
		}
		c.Naming[k.ID] = n
	}
	return c, nil
}

func (s *Service) saveSettings(ctx context.Context, c Settings) error {
	if c.RSSMinutes != 0 && c.RSSMinutes < 10 {
		return httpx.BadRequest("Checking for new releases more than every 10 minutes gets you banned by most sources.")
	}
	if c.RecycleDays < 0 || c.MinFreeGB < 0 || c.MaxAgeDays < 0 || c.MaxSizeGB < 0 || c.StalledHours < 0 {
		return httpx.BadRequest("Use 0 or a higher number.")
	}
	for _, m := range []string{c.FileMode, c.FolderMode} {
		if _, err := mode(m); err != nil {
			return httpx.BadRequest("Write permissions as three or four digits, such as 0644.")
		}
	}
	for id, n := range c.Naming {
		k, ok := kindOf(id)
		if !ok {
			delete(c.Naming, id)
			continue
		}
		if err := n.check(k); err != nil {
			return httpx.BadRequest("%s", sentence(err))
		}
	}
	for name, z := range c.Sizes {
		if z.Min < 0 || z.Max < 0 || z.Max > 0 && z.Max < z.Min {
			return httpx.BadRequest("The size limits of %s are the wrong way round.", name)
		}
	}
	c.Region = strings.ToUpper(strings.TrimSpace(c.Region))
	return settings.Set(ctx, s.db, settingsKey, c)
}

func mode(s string) (uint32, error) {
	if s == "" {
		return 0, nil
	}
	if len(s) < 3 || len(s) > 4 {
		return 0, errors.New("not a mode")
	}
	var n uint32
	for _, r := range s {
		if r < '0' || r > '7' {
			return 0, errors.New("not a mode")
		}
		n = n<<3 | uint32(r-'0')
	}
	return n, nil
}

// env is the setup that decisions need, read once per search.
type env struct {
	Settings
	profiles []Profile
	formats  []Format
	delays   []Delay
	rules    []Rule
}

func (s *Service) env(ctx context.Context) (*env, error) {
	var e env
	var err error
	if e.Settings, err = s.Settings(ctx); err != nil {
		return nil, err
	}
	if e.profiles, err = profiles.list(ctx, s.db); err != nil {
		return nil, err
	}
	if e.formats, err = formats.list(ctx, s.db); err != nil {
		return nil, err
	}
	if e.delays, err = delays.list(ctx, s.db); err != nil {
		return nil, err
	}
	e.rules, err = rules.list(ctx, s.db)
	return &e, err
}

// profile returns the title's profile, or the first one of its kind.
func (e *env) profile(t Title) Profile {
	first := Profile{}
	for _, p := range e.profiles {
		if p.ID == t.ProfileID {
			return p
		}
		if first.ID == 0 && p.Kind == t.Kind {
			first = p
		}
	}
	return first
}

func (e *env) delay(t Title) Delay {
	var rest Delay
	for _, d := range e.delays {
		if len(d.Tags) == 0 {
			rest = d
		} else if tagged(d.Tags, t.Tags) {
			return d
		}
	}
	return rest
}

// score adds up the formats that a release or file matches.
func (e *env) score(p Profile, x subject) (int, []string) {
	total, names := 0, []string{}
	for _, f := range e.formats {
		if f.match(x) {
			names = append(names, f.Name)
			total += p.Scores[f.Name]
		}
	}
	return total, names
}

func (e *env) scoreFile(t Title, f *File) {
	k, _ := kindOf(t.Kind)
	r := release.Release{}
	if f.Scene != "" {
		r = k.Parse(f.Scene)
	} else {
		r = k.ParseFile(release.Base(f.Rel))
	}
	r.Quality, r.Revision, r.Languages = release.Find(k.Qualities, f.Quality), f.Revision, f.Languages
	if f.Group != "" {
		r.Group = f.Group
	}
	if f.Edition != "" {
		r.Edition = f.Edition
	}
	f.Score, f.Formats = e.score(e.profile(t), subject{Release: r, Size: f.Size, Original: t.Language, Year: t.Year, Units: 1})
}

func (e *env) sizes(q release.Quality) Size {
	if s, ok := e.Sizes[q.Name]; ok {
		return s
	}
	return Size{q.MinMB, q.MaxMB}
}

func (e *env) extras() []string {
	var out []string
	for _, x := range strings.FieldsFunc(strings.ToLower(e.Settings.Extras), func(r rune) bool { return r == ',' || r == ' ' || r == '.' }) {
		if !slices.Contains(out, "."+x) {
			out = append(out, "."+x)
		}
	}
	return out
}
