package arr

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/asticore/videoplus/internal/arr/release"
)

// Naming holds the patterns for folders and files. They use the tokens of
// Sonarr and Radarr, such as {Movie Title} ({Release Year}).
type Naming struct {
	Folder string `json:"folder"`
	Season string `json:"season"` // folder per season
	File   string `json:"file"`
	Daily  string `json:"daily"`
	Anime  string `json:"anime"`

	Specials string `json:"specials"` // folder of season 0. Specials if empty
	Colon    string `json:"colon"`    // how to write a colon, see colons
	Several  string `json:"several"`  // how to write several episodes, see runs
	Strip    bool   `json:"strip"`    // leave out what a file name can't hold, in place of writing something like it
}

// colons are the ways to write a colon, which file names can't hold on Windows.
var colons = map[string][2]string{"": {" - ", "-"}, "dash": {"- ", "-"}, "spacedash": {" - ", " - "}, "space": {" ", " "}, "none": {" ", ""}, "ratio": {"\u2236 ", "\u2236"}}

// runs are the ways to write episodes 1 to 3: E01-E03, E01-03, E01E02E03 and
// E01-E02-E03.
var runs = []string{"", "short", "repeat", "each"}

// A token can hold separators that are only written when it has a value:
// {[Quality Full]} and {-Release Group}.
var token = regexp.MustCompile(`\{([-._ \[(]*)([A-Za-z][A-Za-z0-9]*(?:[-._ ][A-Za-z0-9]+)*)(?::([^{}]*))?([-._ \])]*)\}`)

func (n Naming) check(k Kind) error {
	if _, ok := colons[n.Colon]; !ok || !slices.Contains(runs, n.Several) {
		return errors.New("that is not a way to write names")
	}
	if strings.ContainsAny(n.Specials, `/\:*?"<>|`) || strings.Trim(n.Specials, ". ") != n.Specials {
		return errors.New("the specials folder is not a folder name")
	}
	t, units, f := sample(k)
	for _, p := range []string{n.Folder, n.Season, n.File, n.Daily, n.Anime} {
		if p == "" {
			continue
		}
		vals := values(k, t, units, f)
		for _, m := range token.FindAllStringSubmatch(p, -1) {
			if _, ok := vals[tokenKey(m[2])]; !ok {
				return fmt.Errorf("{%s} is not a known naming token", m[2])
			}
		}
		if strings.Contains(p, "..") || strings.ContainsAny(p, "\x00") {
			return errors.New("a naming pattern can't hold two dots in a row")
		}
	}
	if strings.ContainsAny(n.File+n.Daily+n.Anime, `/\`) {
		return errors.New("a file name can't hold a slash. Use the folder patterns for folders")
	}
	if n.Folder == "" || !token.MatchString(n.Folder) || !token.MatchString(n.File) {
		return errors.New("a naming pattern needs the title in it")
	}
	if !k.Single && k.Unit == "episode" {
		for _, p := range []string{n.File, n.Anime} {
			r := release.ParseFile(n.render(k, p, t, units[:1], f))
			if p != "" && len(r.Episodes) == 0 && len(r.Absolute) == 0 {
				return errors.New("the file name needs a season and episode number")
			}
		}
	}
	return nil
}

func tokenKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// sample is what the live preview shows.
func sample(k Kind) (Title, []Unit, File) {
	f := File{Quality: k.Qualities[len(k.Qualities)/2].Name, Revision: 2, Group: "GROUP", Languages: []string{"en"}, Edition: "", Formats: []string{"IMAX"},
		Media: Media{Resolution: 1080, Video: "h264", Bits: 10, HDR: []string{"HDR10"}, Audio: "dts", Channels: "5.1", Languages: []string{"en", "de"}, Subtitles: []string{"en"}}, tokens: k.FileTokens}
	t := Title{Kind: k.ID, Info: Info{Title: "The Example: Part Two", By: "Alex Example", Year: 2024, IDs: map[string]string{"tmdb": "12345", "tvdb": "54321", "imdb": "tt0123456", "tvmaze": "777"}}}
	if k.video() {
		f.Quality = "Bluray-1080p"
	}
	if k.Single {
		f.Edition, f.Scene = "Director's Cut", "The.Example.Part.Two.2024.Directors.Cut.1080p.BluRay.DTS.x264-GROUP"
		return t, []Unit{{Title: t.Title, Released: "2024-05-01"}}, f
	}
	f.Scene = "The.Example.Part.Two.S01E02.1080p.BluRay.DTS.x264-GROUP"
	return t, []Unit{{Season: 1, Number: 2, Absolute: 2, Title: "The Second One", Released: "2024-05-08"}, {Season: 1, Number: 3, Absolute: 3, Title: "The Third One", Released: "2024-05-15"}}, f
}

var plain = strings.NewReplacer("&", "and", "’", "'", "‘", "'", "“", `"`, "”", `"`)

// cleanTitle keeps letters, digits and spaces.
func cleanTitle(s string) string {
	s, _, _ = transform.String(transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), plain.Replace(s))
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == ' ', r == '-':
			return r
		case r == '/', r == ':', r == '.', r == '_':
			return ' '
		}
		return -1
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func titleThe(s string) string {
	for _, a := range []string{"The ", "A ", "An "} {
		if len(s) > len(a) && strings.EqualFold(s[:len(a)], a) {
			return s[len(a):] + ", " + strings.TrimSpace(s[:len(a)])
		}
	}
	return s
}

func withYear(s string, year int) string {
	if year == 0 || strings.HasSuffix(s, fmt.Sprintf("(%d)", year)) {
		return s
	}
	return fmt.Sprintf("%s (%d)", s, year)
}

func values(k Kind, t Title, units []Unit, f File) map[string]any {
	q := release.Find(k.Qualities, f.Quality)
	proper := ""
	if f.Revision > 1 {
		proper = "Proper"
	}
	full := f.Quality
	if proper != "" {
		full += " " + proper
	}
	upper := func(l []string) string {
		if len(l) == 0 {
			return ""
		}
		return "[" + strings.ToUpper(strings.Join(l, "+")) + "]"
	}
	hdr := strings.Join(f.Media.HDR, " ")
	range_ := ""
	if hdr != "" {
		range_ = "HDR"
	}
	video, audio := codecNames[f.Media.Video], codecNames[f.Media.Audio]
	if f.Media.Video != "" && video == "" {
		video = strings.ToUpper(f.Media.Video)
	}
	if f.Media.Audio != "" && audio == "" {
		audio = strings.ToUpper(f.Media.Audio)
	}
	scene := f.Scene
	if scene == "" {
		scene = release.Base(f.Rel)
	}
	v := map[string]any{
		"releaseyear": t.Year, "edition": f.Edition, "editiontags": f.Edition,
		"qualityfull": full, "qualitytitle": f.Quality, "qualityproper": proper, "qualitysource": string(q.Source),
		"releasegroup": f.Group, "originaltitle": scene, "originalfilename": release.Base(f.Rel), "customformats": strings.Join(f.Formats, " "),
		"mediainfovideocodec": video, "mediainfoaudiocodec": audio, "mediainfoaudiochannels": f.Media.Channels, "mediainfoaudiolanguages": upper(f.Media.Languages),
		"mediainfosubtitlelanguages": upper(f.Media.Subtitles), "mediainfovideobitdepth": f.Media.Bits, "mediainfovideodynamicrange": range_, "mediainfovideodynamicrangetype": hdr,
		"mediainfosimple": strings.TrimSpace(video + " " + audio), "mediainfofull": strings.TrimSpace(video + " " + audio + " " + upper(f.Media.Languages)),
		"tmdbid": t.IDs["tmdb"], "tvdbid": t.IDs["tvdb"], "imdbid": t.IDs["imdb"], "tvmazeid": t.IDs["tvmaze"], "moviecollection": t.Set, "certification": t.Rating, "by": t.By,
	}
	for _, one := range []string{"movie", "series", "title", strings.ToLower(k.One)} {
		pre := one
		if one == "title" {
			pre = ""
		}
		v[pre+"title"], v[pre+"cleantitle"], v[pre+"titlethe"], v[pre+"originaltitle"] = t.Title, cleanTitle(t.Title), titleThe(t.Title), t.Original
		v[pre+"titleyear"], v[pre+"cleantitleyear"], v[pre+"titletheyear"], v[pre+"year"] = withYear(t.Title, t.Year), withYear(cleanTitle(t.Title), t.Year), withYear(titleThe(t.Title), t.Year), t.Year
		v[pre+"titlewithoutyear"], v[pre+"titlefirstcharacter"], v[pre+"cleantitlethe"] = t.Title, first(titleThe(t.Title)), titleThe(cleanTitle(t.Title))
	}
	v["originaltitle"] = scene
	if len(units) > 0 && !k.Single {
		u, last := units[0], units[len(units)-1]
		var names []string
		for _, x := range units {
			if x.Title != "" && len(names) < 3 {
				names = append(names, x.Title)
			}
		}
		name := strings.Join(names, " + ")
		v["season"], v["episode"], v["absolute"] = u.Season, numbers{u.Number, last.Number}, numbers{u.Absolute, last.Absolute}
		v["episodetitle"], v["episodecleantitle"], v["unittitle"] = name, cleanTitle(name), name
		v["airdate"] = u.Released
	}
	if k.Tokens != nil {
		for name, x := range k.Tokens(t, units) {
			v[name] = x
		}
	}
	for name, x := range f.tokens {
		v[name] = x
	}
	return v
}

func first(s string) string {
	for _, r := range cleanTitle(s) {
		if unicode.IsLetter(r) {
			return string(unicode.ToUpper(r))
		}
		return "#"
	}
	return "#"
}

// numbers is a run of episodes.
type numbers struct{ from, to int }

var codecNames = map[string]string{"h264": "h264", "hevc": "h265", "av1": "AV1", "vp9": "VP9", "mpeg2video": "MPEG2", "mpeg4": "XviD", "vc1": "VC1",
	"aac": "AAC", "ac3": "AC3", "eac3": "EAC3", "dts": "DTS", "truehd": "TrueHD", "flac": "FLAC", "opus": "Opus", "mp3": "MP3", "vorbis": "Vorbis"}

var (
	emptyTag = regexp.MustCompile(`[\[{(][a-z]*[-=][\]})]|\[\]|\(\)|\{\}`)
	spaces   = regexp.MustCompile(`\s{2,}`)
)

// render fills in a pattern. The result is safe as part of a path.
func (n Naming) render(k Kind, pattern string, t Title, units []Unit, f File) string {
	vals := values(k, t, units, f)
	cut := 0
	for {
		out := n.fill(pattern, vals)
		// File systems allow 255 bytes. Leave room for a subtitle language and
		// an ending, and shorten the longest part, the episode title.
		name, _ := vals["episodetitle"].(string)
		if len(out) <= 230 || len([]rune(name)) <= 10 || strings.Contains(pattern, "/") {
			if len(out) > 240 && !strings.Contains(pattern, "/") {
				out = strings.ToValidUTF8(out[:240], "")
			}
			return out
		}
		cut = max(1, (len(out)-230)/4)
		r := []rune(name)
		short := strings.TrimSpace(string(r[:max(10, len(r)-cut-3)]))
		vals["episodetitle"], vals["episodecleantitle"], vals["unittitle"] = short+"…", cleanTitle(short), short+"…"
		if len([]rune(short)) <= 10 {
			vals["episodetitle"] = short
		}
	}
}

func (n Naming) fill(pattern string, vals map[string]any) string {
	var b strings.Builder
	at := 0
	for _, m := range token.FindAllStringSubmatchIndex(pattern, -1) {
		b.WriteString(pattern[at:m[0]])
		at = m[1]
		pre, name, suf := pattern[m[2]:m[3]], pattern[m[4]:m[5]], pattern[m[8]:m[9]]
		format := ""
		if m[6] >= 0 {
			format = pattern[m[6]:m[7]]
		}
		lead := ""
		if m[0] > 0 {
			lead = pattern[m[0]-1 : m[0]]
		}
		if v := n.show(vals[tokenKey(name)], name, format, lead); v != "" {
			b.WriteString(pre + v + suf)
		}
	}
	b.WriteString(pattern[at:])
	var parts []string
	for _, p := range strings.Split(strings.ReplaceAll(b.String(), `\`, "/"), "/") {
		p = spaces.ReplaceAllString(emptyTag.ReplaceAllString(p, ""), " ")
		p = strings.TrimRight(strings.TrimSpace(p), ". -")
		if p != "" {
			parts = append(parts, reserved(p))
		}
	}
	return strings.Join(parts, "/")
}

// reserved renames what Windows keeps for devices, since a library may be
// shared with a Windows computer.
func reserved(p string) string {
	stem, _, _ := strings.Cut(p, ".")
	switch strings.ToLower(stem) {
	case "con", "prn", "aux", "nul", "com1", "com2", "com3", "com4", "lpt1", "lpt2", "lpt3":
		return "_" + p
	}
	return p
}

func (n Naming) show(v any, name, format, lead string) string {
	digits := len(format)
	if strings.Trim(format, "0") != "" {
		digits = 0
	}
	switch x := v.(type) {
	case int:
		if x == 0 && !strings.EqualFold(name, "season") {
			return ""
		}
		return pad(x, digits)
	case numbers:
		if x.from == 0 && x.to == 0 {
			if strings.EqualFold(name, "absolute") {
				return ""
			}
		}
		s := pad(x.from, digits)
		if lead != "E" && lead != "e" {
			lead = ""
		}
		between := "-" + lead
		if n.Several == "short" {
			between = "-"
		} else if n.Several == "repeat" && lead != "" {
			between = lead
		}
		if (n.Several == "repeat" || n.Several == "each") && x.to-x.from < 20 {
			for i := x.from + 1; i <= x.to; i++ {
				s += between + pad(i, digits)
			}
		} else if x.to > x.from {
			s += between + pad(x.to, digits)
		}
		return s
	case string:
		if tokenKey(name) == "airdate" && format != "" && len(x) == 10 {
			return strings.NewReplacer("yyyy", x[:4], "MM", x[5:7], "dd", x[8:]).Replace(format)
		}
		if most, err := strconv.Atoi(format); err == nil && most > 0 {
			if r := []rune(x); len(r) > most {
				x = strings.TrimSpace(string(r[:most]))
			}
		}
		letters := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) {
				return r
			}
			return -1
		}, name)
		switch letters {
		case strings.ToLower(letters):
			x = strings.ToLower(x)
		case strings.ToUpper(letters):
			x = strings.ToUpper(x)
		}
		x = n.safe(x)
		if i := strings.IndexAny(name, ".-_"); i >= 0 {
			x = strings.ReplaceAll(x, " ", name[i:i+1])
		}
		return x
	}
	return ""
}

var illegal = strings.NewReplacer("/", "+", `\`, "+", "?", "", "*", "", `"`, "'", "<", "", ">", "", "|", "", "\x00", "")

func (n Naming) safe(s string) string {
	if n.Strip {
		s = strings.NewReplacer("/", "", `\`, "", ":", "").Replace(s)
	} else {
		c := colons[n.Colon]
		s = strings.NewReplacer(": ", c[0], ":", c[1]).Replace(s)
	}
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, illegal.Replace(s)))
}

// folder returns a title's own folder.
func (n Naming) folder(k Kind, t Title) string { return n.render(k, n.Folder, t, nil, File{}) }

// target returns the path below the title's folder for a file, without its ending.
func (n Naming) target(k Kind, t Title, units []Unit, f File) string {
	p := n.File
	switch {
	case t.Series == "daily" && n.Daily != "" && len(units) == 1 && units[0].Released != "":
		p = n.Daily
	case t.Series == "anime" && n.Anime != "":
		p = n.Anime
	}
	name := n.render(k, p, t, units, f)
	if n.Season == "" || t.Flat || k.Single || len(units) == 0 {
		return name
	}
	season := n.Season
	if units[0].Season == 0 && k.Unit == "episode" {
		if season = n.Specials; season == "" {
			season = "Specials"
		}
	}
	return path.Join(n.render(k, season, t, units, f), name)
}
