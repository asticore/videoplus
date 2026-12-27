package music

import (
	"regexp"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/media"
)

// qualities runs from worst to best. MP3 without a number has a bitrate that
// is not known, so any clear one is better than a guess.
var qualities = []release.Quality{
	{Name: release.Unknown}, {Name: "WMA"}, {Name: "MP3-128"}, {Name: "MP3"}, {Name: "MP3-192"}, {Name: "Ogg Vorbis"}, {Name: "Opus"}, {Name: "AAC"},
	{Name: "MP3-V2"}, {Name: "MP3-256"}, {Name: "MP3-V0"}, {Name: "MP3-320"},
	{Name: "WAV"}, {Name: "APE"}, {Name: "WavPack"}, {Name: "ALAC"}, {Name: "FLAC"}, {Name: "FLAC 24bit"}, {Name: "DSD"},
}

// starters are the profiles to begin with.
func starters() []arr.Profile {
	profile := func(name, cutoff, from, to string) arr.Profile {
		p := arr.Profile{Name: name, Kind: "music", Upgrades: true, Cutoff: cutoff}
		on := false
		for _, q := range qualities {
			on = on || q.Name == from
			p.Steps = append(p.Steps, arr.Step{Name: q.Name, Qualities: []string{q.Name}, Allowed: on})
			if q.Name == to {
				on = false
			}
		}
		return p
	}
	return []arr.Profile{profile("Lossless", "FLAC", "ALAC", "FLAC 24bit"), profile("MP3 or better", "MP3-320", "MP3-256", "FLAC"), profile("Anything", "FLAC", "MP3-128", "FLAC 24bit")}
}

var (
	lead    = regexp.MustCompile(`^(?:\s*[\[(][^\])]*[\])])+\s*[-–]?\s*`)
	deep    = regexp.MustCompile(`(?i)24[ ._-]?bits?\b|\b24[ ./|-](?:44|48|88|96|176|192)|\bhi[ ._-]?res\b|\b(?:88\.2|96|176\.4|192)[ ._]?khz`)
	bitrate = regexp.MustCompile(`(?i)(?:^|[^0-9])(320|256|192|160|128)(?:$|[^0-9])`)
	vbr     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:v([02])|vbr)(?:$|[^a-z0-9])`)
	// formats start the part of a name that is no longer the title.
	formats = []struct {
		re   *regexp.Regexp
		name string
	}{
		{word(`flac(?:24)?|lossless`), "FLAC"}, {word(`alac`), "ALAC"}, {word(`ape`), "APE"}, {word(`wavpack|wv`), "WavPack"}, {word(`dsd(?:64|128|256)?|dsf|sacd`), "DSD"},
		{word(`wav|lpcm`), "WAV"}, {word(`mp3`), "MP3"}, {word(`aac|m4a`), "AAC"}, {word(`opus`), "Opus"}, {word(`ogg|vorbis`), "Ogg Vorbis"}, {word(`wma`), "WMA"},
	}
)

func word(s string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:` + s + `)(?:$|[^a-z0-9])`)
}

func mp3(name string) string {
	if m := bitrate.FindStringSubmatch(name); m != nil {
		if m[1] == "160" {
			return "MP3-128"
		}
		return "MP3-" + m[1]
	}
	if m := vbr.FindStringSubmatch(name); m != nil && m[1] != "" {
		return "MP3-V" + m[1]
	}
	return "MP3"
}

func qualityOf(name string) string {
	for _, f := range formats {
		if !f.re.MatchString(name) {
			continue
		}
		switch f.name {
		case "FLAC":
			if deep.MatchString(name) {
				return "FLAC 24bit"
			}
		case "MP3":
			return mp3(name)
		}
		return f.name
	}
	if q := mp3(name); q != "MP3" && !deep.MatchString(name) { // "[320]" is always MP3
		return q
	}
	return release.Unknown
}

// heard names the quality from what FFmpeg says. bits is 0 when not known.
func heard(p media.Probe, bits int) string {
	if len(p.Audio) == 0 {
		return ""
	}
	kbps := p.Bitrate / 1000
	switch c := p.Audio[0].Codec; {
	case c == "flac":
		// CD sound is never more than 1411 kbps.
		if bits > 16 || bits == 0 && kbps > 1500 && p.Audio[0].Channels <= 2 {
			return "FLAC 24bit"
		}
		return "FLAC"
	case c == "mp3":
		switch {
		case kbps >= 310:
			return "MP3-320"
		case kbps >= 251 && kbps <= 262:
			return "MP3-256"
		case kbps >= 215:
			return "MP3-V0"
		case kbps >= 194 || kbps >= 165 && kbps < 189:
			return "MP3-V2"
		case kbps >= 189:
			return "MP3-192"
		case kbps > 0:
			return "MP3-128"
		}
		return "MP3"
	case strings.HasPrefix(c, "pcm_"):
		return "WAV"
	case strings.HasPrefix(c, "dsd_"):
		return "DSD"
	case strings.HasPrefix(c, "wma"):
		return "WMA"
	default:
		return map[string]string{"alac": "ALAC", "ape": "APE", "wavpack": "WavPack", "aac": "AAC", "opus": "Opus", "vorbis": "Ogg Vorbis"}[c]
	}
}

// split cuts a name into words. Letters with accents and signs are left for
// key, which knows them.
func split(s string) []string {
	s = strings.NewReplacer("'", "", "’", "", "`", "", "&", " and ").Replace(s)
	return strings.FieldsFunc(s, func(r rune) bool {
		return r < 128 && !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') || r == '–' || r == '—'
	})
}

// parse reads the name of a music release, such as
//
//	Artist-Album_Name-WEB-FLAC-2020-GROUP
//	Artist - Album (2020) [FLAC 24-96]
//	(Rock) [CD] Artist - 2020 - Album, FLAC (tracks+.cue), lossless
//
// Nothing in it says where the artist ends. The engine knows which artist it
// looks for, so it gets every beginning of the name to choose from.
func parse(name string) release.Release {
	r := release.Release{Raw: name, Quality: release.Find(qualities, qualityOf(name)), Revision: 1, Languages: []string{}, Titles: []string{}}
	rest := name
	if s := lead.ReplaceAllString(name, ""); s != "" {
		rest = s
	}
	words := split(rest)
	for i := 1; i <= min(14, len(words)); i++ {
		r.Titles = append(r.Titles, strings.Join(words[:i], " "))
	}
	if artist, _, ok := strings.Cut(rest, " - "); ok {
		r.Title = strings.TrimSpace(strings.ReplaceAll(artist, "_", " "))
	} else if artist, _, ok := strings.Cut(rest, "-"); ok {
		r.Title = strings.TrimSpace(strings.ReplaceAll(artist, "_", " "))
	} else {
		r.Title = strings.Join(words, " ")
	}
	low := strings.ToLower(name)
	r.Repack = word(`repack|rerip`).MatchString(low)
	if r.Repack || word(`proper`).MatchString(low) {
		r.Revision = 2
	}
	if i := strings.LastIndex(name, "-"); i > 0 && !strings.ContainsAny(name[i+1:], " ])}") && len(words) > 1 && strings.Count(name, "-") > 1 && uint(len(name)-i-2) < 20 && yearOf(name[i+1:]) == 0 {
		r.Group = name[i+1:]
	}
	r.Pack = discography.MatchString(name)
	return r
}

var (
	discography = regexp.MustCompile(`(?i)discograph(?:y|ie|ia)|дискография|(?:^|[^a-z])complete (?:studio )?(?:albums|collection|works)`)
	yearSpan    = regexp.MustCompile(`((?:19|20)\d\d)\s*[-–—]\s*((?:19|20)\d\d)`)

	// These say nothing about which album it is.
	noise = set(`remaster remastered remasters deluxe edition expanded extended anniversary bonus track tracks explicit clean limited special collectors japan japanese import reissue version
		complete cd cds cd1 cd2 1cd 2cd 3cd disc disk lp 2lp ep album the and original recording full official retail us uk eu nl digital super standard version mono stereo tour 1 2 3 4 5 hi res 10th 15th 20th 25th 30th 35th 40th 45th 50th 60th`)
	// After one of these comes only what the file is like.
	aboutFrom = set(`flac flac24 mp3 aac alac ape wav wv wavpack ogg opus m4a wma dsd dsd64 dsd128 dsf sacd lossless lossy web cd cdda cdrip dvda vinyl lp vls webflac v0 v2 vbr cbr 320 320kbps 256 256kbps 192kbps 192 128kbps 128 kbps 16bit 24bit 16 24 bit
		44 khz proper repack rerip read nfo pmedia rym cdr promo digipak`)
	// These are a different recording, unless the album is called that.
	different = set(`live tribute karaoke instrumental instrumentals remix remixes remixed demo demos bootleg cover covers unplugged acoustic mixtape mixed interview outtakes session sessions soundtrack multitrack stems dvd dvdrip bdrip bluray 1080p 720p x264 h264 mkv
		discography anthology trilogy best hits greatest`)
)

func set(s string) map[string]bool {
	m := map[string]bool{}
	for w := range strings.FieldsSeq(s) {
		m[w] = true
	}
	return m
}

func yearOf(w string) int {
	if len(w) == 4 && (w[:2] == "19" || w[:2] == "20") {
		if n := atoi(w); n > 0 {
			return n
		}
	}
	return 0
}

// begins returns how many words of the name make up a title, or 0. Spelling
// differences, such as "B.o.B" and "BoB", do not matter.
func begins(words []string, title string) int {
	want := key(title)
	best := 0
	for i := 1; i <= min(30, len(words)); i++ {
		if k := key(strings.Join(words[:i], " ")); k == want {
			best = i
		} else if len(k) > len(want)+12 {
			break
		}
	}
	return best
}

// album finds the album that words name, with the years next to it. why is
// what stands in the way.
func album(words []string, units []arr.Unit) (found []arr.Unit, years []int, why string) {
	starts := [][]string{words}
	for len(words) > 1 && yearOf(words[0]) > 0 { // "1997 - OK Computer"
		years, words = append(years, yearOf(words[0])), words[1:]
		starts = append(starts, words)
	}
	longest := 0
	var rest []string
	for i, ws := range starts {
		for _, u := range units {
			n := 0
			for _, name := range []string{u.Title, withoutEdition(u.Title)} {
				n = max(n, begins(ws, name))
			}
			if n == 0 || n+i < longest {
				continue
			}
			if n+i > longest {
				longest, rest, found = n+i, ws[n:], nil
			}
			if !slices.ContainsFunc(found, func(x arr.Unit) bool { return x.Season == u.Season && x.Number == u.Number }) {
				found = append(found, u)
			}
		}
	}
	if len(found) == 0 {
		return nil, years, "It is another album"
	}
	about := false
	for _, w := range rest {
		w = strings.ToLower(w)
		if y := yearOf(w); y > 0 {
			years, about = append(years, y), true
			continue
		}
		if different[w] {
			return nil, years, "It is a different recording (" + w + ")"
		}
		if aboutFrom[w] {
			about = true
		}
		if !about && !noise[w] {
			return nil, years, "It is another album"
		}
	}
	return found, years, ""
}

// match says which albums a release holds.
func match(t arr.Title, units []arr.Unit, r release.Release) ([]arr.Unit, string) {
	name := r.Raw
	early := yearIn.FindStringSubmatch(lead.FindString(name)) // "[1997] OK Computer"
	if s := lead.ReplaceAllString(name, ""); s != "" {
		name = s
	}
	words := split(name)
	skip := 0
	for _, a := range append([]string{t.Title, t.Original}, t.Aliases...) {
		if a != "" {
			skip = max(skip, begins(words, a))
		}
	}
	if r.Pack {
		return pack(units, r.Raw)
	}
	found, years, why := album(words[skip:], units)
	if len(found) == 0 && skip > 0 { // a folder of an album that has the artist's name
		if f, y, _ := album(words, units); len(f) > 0 {
			found, years = f, y
		}
	}
	if len(found) == 0 {
		return nil, why
	}
	if early != nil {
		years = append(years, atoi(early[1]))
	}
	if len(found) > 1 { // several albums called "Weezer"
		same := slices.DeleteFunc(slices.Clone(found), func(u arr.Unit) bool {
			return !slices.ContainsFunc(years, func(y int) bool { return y == releasedIn(u) })
		})
		if len(same) != 1 {
			return nil, "There are several albums with this name, and it does not say which"
		}
		return same, ""
	}
	return found, ""
}

func releasedIn(u arr.Unit) int {
	if len(u.Released) < 4 {
		return 0
	}
	return atoi(u.Released[:4])
}

// pack handles a whole discography. It is only worth it when most of it is
// wanted, because it is large.
func pack(units []arr.Unit, name string) ([]arr.Unit, string) {
	var in []arr.Unit
	span := yearSpan.FindStringSubmatch(name)
	wanted := 0
	for _, u := range units {
		y := releasedIn(u)
		if y == 0 || span != nil && (y < atoi(span[1]) || y > atoi(span[2])) {
			continue
		}
		in = append(in, u)
		if u.Monitored && u.FileID == nil && u.File == nil {
			wanted++
		}
	}
	if len(in) == 0 {
		return nil, "It has none of the albums"
	}
	if wanted*2 < len(in) {
		return nil, "It is a whole discography, and you want only some of it"
	}
	return in, ""
}
