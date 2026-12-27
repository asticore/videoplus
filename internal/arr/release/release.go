// Package release reads release names, such as
// "Show.Name.S01E02.1080p.WEB-DL.DDP5.1.H.264-GROUP".
package release

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Release is everything a name says.
type Release struct {
	Raw   string `json:"raw"`
	Title string `json:"title"`
	// Titles holds every spelling of the title in the name, for releases that
	// give it in two languages.
	Titles   []string `json:"titles"`
	Year     int      `json:"year"`
	Seasons  []int    `json:"seasons"`
	Episodes []int    `json:"episodes"`
	// Absolute holds episode numbers counted from the start of the show, as anime
	// releases do. They have no season.
	Absolute []int  `json:"absolute"`
	Date     string `json:"date"` // YYYY-MM-DD, for daily shows
	// Pack means whole seasons.
	Pack bool `json:"pack"`

	Quality   Quality  `json:"quality"`
	Revision  int      `json:"revision"` // 1, or more for a proper or repack
	Repack    bool     `json:"repack"`
	Edition   string   `json:"edition"`
	Languages []string `json:"languages"` // ISO 639-1. Empty means it does not say
	Multi     bool     `json:"multi"`     // several audio languages, not named
	Group     string   `json:"group"`
	Codec     string   `json:"codec"`
	Audio     []string `json:"audio"`
	HDR       []string `json:"hdr"`
	Hardcoded bool     `json:"hardcoded"` // burned-in subtitles

	External map[string]string `json:"external"` // tmdb, tvdb or imdb ids in the name
}

var (
	extension = regexp.MustCompile(`(?i)\.(mkv|mp4|m4v|avi|mov|webm|ts|m2ts|mpe?g|wmv|flv|ogv|3gp|iso|img|nzb|torrent|srt|ass|ssa|sub|vtt|idx|nfo|rar|zip|7z|par2|mp3|flac|m4a|m4b|epub|pdf|cbz|cbr)$`)
	site      = regexp.MustCompile(`(?i)^\s*(?:[\[{]\s*(?:www\.)?[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:com|net|org|info|to|cc|tv|me|re|ru|in|io|ag|site|club|pro|xyz|link|ws|se|st|eu|is|wf|mx|earth|cam|tf|pw|biz|lol|vip|fans|bid|nl|cx|lt|tel|fi|am|hair|party|sbs|phd)\s*[\]}]|【[^】]*】(?:[^\pL\[]*)|(?:www?[., ][a-z0-9-]+[. ][a-z]{2,10}(?:\.[a-z]{2,4})?)(?:\s*-|\s)|(?:[a-z0-9]+\.(?:com|net|org|cc|ws|link))(?:[^a-z0-9]))\s*[-_ :]*`)
	siteTail  = regexp.MustCompile(`(?i)[ ._-]*(?:[\[({]\s*(?:rartv|rarbg|eztv(?:x?\.\w+)?|ettv|tgx|tge?t|glodls|ethel|movcr|vtv|xtv|p?mp4|ctrlhd-?|norar|no-?rar|silence|postbot|obfuscated|nzbgeek|chamele0n|buymore|xpost|asrequested|1337x[^\])}]*|publichd|(?:www[. ])?[a-z0-9-]+\.(?:com|net|org|info|to|cc|tv|me|re|ru|in|io|link|lt|am|mx|ag|tel|fi|ch|tw))\s*[\])}]|www\.[a-z0-9-]+\.[a-z]{2,4}|-(?:Obfuscated|Scrambled|postbot|xpost|Rakuv\w*|WhiteRev|BUYMORE|AsRequested|AlternativeToRequested|GEROV|Z0iDS3N|Chamele0n|4P|4Planet|AlteZachen|RePACKPOST|sample))\s*$`)
	bracket   = regexp.MustCompile(`^\s*[\[【]([^\]】]{1,60})[\]】][ ._-]*`)
	idTag     = regexp.MustCompile(`(?i)[\[{(](tmdb|tvdb|imdb)(?:id)?[-=](tt\d+|\d+)[\]})]`)

	sxxeyy    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9]|[a-z0-9])[st](\d{1,4}|o\d)[ ._-]*(?:e|ep|xe|episode)[ ._#-]*(?:\d\.)?(\d{1,5})(?:[abc](?:[^a-z0-9]|$))?((?:[ ._]?[-+]?[ ._]?(?:e|ep[ .]?|s\d{1,2}e)\d{1,4}|[ ]?[-~à+][ ]?e\d{1,4}|[-~&+,]\d{1,4}(?:[^a-z0-9]|$)|[-_.&]\d{2,3}(?:$|[ ._\])]))*)`)
	noSep     = regexp.MustCompile(`(?i)(?:^|[ ._-])s(\d{2})(\d{2})(?:$|[ ._-])`)
	nxnn      = regexp.MustCompile(`(?i)(?:^|[^0-9x])(\d{1,2})[xх×](\d{1,3})((?:[-~&x+](?:\d{1,2}[xх×])?\d{2,3})*)(?:$|[^0-9p])`)
	seasonEp  = regexp.MustCompile(`(?i)(?:season|series|saison|staffel|temporada|stagione|sezon|сезон|temp|sn|\bs)[ ._:№-]*(\d{1,3})[ ._,:/()\[\]-]*(?:episodes?|eps?|episodio|odcinek|e|cap(?:itulo)?|folge|серии|серия|эпизод)[ ._:#№(-]*(\d{1,4})(?:[ ]?(?:-|~|to)[ ]?(\d{1,4}))?(?:[^0-9]|$)`)
	epOfRu    = regexp.MustCompile(`(?i)(?:сезон|season)[ ._:]*(\d{1,2})[ /|,()\[\]]+(?:серии|серия|эпизоды?|episodes?|выпуски?)[ ._:]*(\d{1,4})(?:[ ]?-[ ]?(\d{1,4}))?`)
	ruSeason  = regexp.MustCompile(`(?i)(\d{1,2})(?:[ªº°]?[ ]?[-a][ ]?(\d{1,2}))?[ .-]*(?:й|ой|я|ая|st|nd|rd|th|ª|Âº|a|º|°|e|è|eme|ème)?[ ._-]*(?:сезоны?|сезона|season|temporada|saison|stagione|staffel|se[sz]on|sez)(?:$|[^a-zа-я])`)
	ruEpisode = regexp.MustCompile(`(?i)(?:серии|серия|эпизоды?|выпуски?|episodes?|eps?|cap|afl)[ ._:№(#-]*(\d{1,4})(?:[ ]?-[ ]?(\d{1,4}))?|(?:^|[\[( ./])(\d{1,4})(?:[ ]?-[ ]?(\d{1,4}))?[ .-]*(?:я[ ])?(?:серии|серия|сер|ser[iy]j?a|serya|ser|b[oö]l[uü]m|из|of)(?:$|[^a-zа-я])`)

	seasonWord  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(seasons?|series|saisons?|staffeln?|stagioni|stagione|sezony|sezons?o?|seizoen|temporadas?|temp|сезоны?|tem|s|t)[ ._:№(\[-]*?(\d{1,4})(?:[^0-9pi]|$)`)
	nextSeason  = regexp.MustCompile(`(?i)^([ ]*(?:[-~,&+/ .:]|to|thru|and|through)+[ ]*)(s(?:eason)?[ ._]?)?(\d{1,4})(?:[^0-9pa-z]|$)`)
	epAfter     = regexp.MustCompile(`(?i)^ (?:[ ]?-[ ]|[ .(\[]+|-)(\d{2,4})(?:[ ]?-[ ]?(\d{2,4}))?(?:$|[ .\[(\]-])`)
	daily       = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])(?:((?:19|20)\d\d)[ ._-]?(0[1-9]|1[0-2])[ ._-]?(0[1-9]|[12]\d|3[01])|(0[1-9]|[12]\d|3[01])[ ._-](0[1-9]|1[0-2])[ ._-]((?:19|20)\d\d))(?:$|\D)`)
	monthName   = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])(\d{1,2})(?:st|nd|rd|th)?[ ._-](jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*[ ._-]((?:19|20)\d\d)(?:$|\D)`)
	bareEp      = regexp.MustCompile(`(?i)(?:^|[^a-zа-я0-9])(?:episodes?|eps?|epis[oó]dios?|ca+p(?:itulo)?|folge|e|afl)[ ._:#-]*(\d{1,4})(?:v(\d))?(?:[ ]?(?:-|~|to|&)[ ]?(?:e|ep)?[ ]?(\d{1,4}))?(?:$|[^0-9a-z]|(?:end|fin)(?:$|\W))`)
	animeEp     = regexp.MustCompile(`(?i)(?:[ ._]-[ ._]*|\][ ._]?\[|[ ._]\[|\] )(?:e|ep|sp)?(\d{1,4})(?:\.5)?(?:v(\d))?(?:[ ]?(?:-|~|ao|to)[ ]?(\d{1,4}))?(?:tv)?[ ._]*(?:end|fin|final|temp|集|話|话)?(?:$|[ ._]*[\[(【\]]|[ ._]+-|[ ._]+(?:\d{3,4}p|bd|web|dvd|hdtv|x26|h26|uncensored|multi|sub|dub|raw))`)
	animeTail   = regexp.MustCompile(`(?i)[ ._](\d{2,4})(?:v(\d))?(?:[ ]?[-~][ ]?(\d{2,4}))?[ ._]*(?:end|fin)?[ ._]*(?:$|[\[(])`)
	yearRE      = regexp.MustCompile(`(19[0-9]\d|20[0-4]\d)`)
	epRange     = regexp.MustCompile(`(?i)[( ](\d{1,4})[ ]?[-~][ ]?(\d{2,4})(?:$|[)(+ ])`)
	ofTotal     = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])(\d{1,3})[ ]?(?:of|из|iz)[ ]?(\d{1,3})(?:$|[^0-9])`)
	plainSeason = regexp.MustCompile(`(?i)seasons?[ .]\d`)
	wholeShow   = regexp.MustCompile(`(?i)^[ ]*(?:complete|\+|dvd|bd)`)
	dated       = regexp.MustCompile(`(?i)(?:^|[ -])(\d{1,2})[/-](\d{1,2})[/-]((?:19|20)\d\d)(?:$|[ ])`)
	yearSpan    = regexp.MustCompile(`(?:^|[^0-9])(?:19|20)\d\d[ ]?[-–][ ]?(?:(?:19|20)\d\d|\d\d|\.{0,3})(?:$|[)\] ,.])`)

	proper  = word(`proper|repack[0-9]?|rerip|real` + sep + `proper|v[2-9]`)
	realRE  = regexp.MustCompile(`(?:^|[ ._-])REAL(?:$|[ ._-])`)
	repack  = word(`repack[0-9]?|rerip`)
	version = regexp.MustCompile(`(?i)\d(?:v|[ ._]v)([2-9])(?:$|[^a-z0-9])`)

	hardcoded = word(`hc|hard` + sep + `(?:coded|sub(?:s|bed)?)|korsub|hc-?e?subs?`)
	multiRE   = word(`multi(?:` + sep + `(?:audio|lang))?|dual` + sep + `(?:audio|aac|flac)?|multi[0-9]|tri` + sep + `audio`)

	codecs = []struct {
		re   *regexp.Regexp
		name string
	}{
		{word(`av1(?:` + sep + `10bit)?`), "av1"},
		{regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:x|h)[ ._]?265|hevc|(?:$^)`), "x265"},
		{regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:x|h)[ ._]?264|(?:^|[^a-z0-9])avc(?:$|[^a-z0-9])`), "x264"},
		{word(`xvid`), "xvid"},
		{word(`divx[0-9]?`), "divx"},
		{word(`mpe?g-?2|h` + sep + `262`), "mpeg2"},
		{word(`vc-?1`), "vc1"},
		{word(`vp9`), "vp9"},
	}
	audios = []struct {
		re   *regexp.Regexp
		name string
	}{
		{word(`(?:[a-z0-9]*` + sep + `)?atmos`), "Atmos"},
		{regexp.MustCompile(`(?i)true[ ._-]?hd`), "TrueHD"},
		{regexp.MustCompile(`(?i)dts[ ._:-]?x(?:$|[^a-z0-9]|26)`), "DTS:X"},
		{regexp.MustCompile(`(?i)dts[ ._-]?hd|dts[ ._-]?ma`), "DTS-HD"},
		{regexp.MustCompile(`(?i)(?:^|[^a-z0-9])dts`), "DTS"},
		{regexp.MustCompile(`(?i)(?:ddp|dd\+|e-?ac-?3|ddpa)`), "EAC3"},
		{regexp.MustCompile(`(?i)(?:^|[^a-z0-9e-])(?:ac-?3|dd[ ._]?[2-7][ ._]?[01]|dd[ ._-])`), "AC3"},
		{regexp.MustCompile(`(?i)(?:^|[^a-z])(?:he-?)?aac`), "AAC"},
		{regexp.MustCompile(`(?i)flac`), "FLAC"},
		{word(`(?:l)?pcm`), "PCM"},
		{word(`opus`), "Opus"},
		{word(`mp3`), "MP3"},
	}
	hdrs = []struct {
		re   *regexp.Regexp
		name string
	}{
		{regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:dv|do?vi|dolby[ ._-]?vision)(?:$|[^a-z0-9]|hdr)`), "DV"},
		{regexp.MustCompile(`(?i)hdr10(?:\+|p(?:lus)?(?:$|[^a-z]))`), "HDR10+"},
		{regexp.MustCompile(`(?i)(?:^|[^a-z0-9]|dv)hdr(?:10)?(?:$|[^a-z0-9+])`), "HDR"},
		{word(`hlg`), "HLG"},
	}
	editions = []struct {
		re   *regexp.Regexp
		name string
	}{
		{regexp.MustCompile(`(?i)director'?s?[ ._-]*(?:cut|edition)|(?:^|[ ._])dc[ ._](?:remaster|\d|blu|br|dvd|vostfr|web|hd)`), "Director's Cut"},
		{word(`extended(?:[ ._-]+(?:cut|editions?|version|director))?`), "Extended"},
		{word(`(?:[0-9]+(?:th|st|nd|rd)[ ._-]+)?anniversary[ ._-]+edition`), "Anniversary Edition"},
		{word(`special[ ._-]+edition`), "Special Edition"},
		{word(`ultimate[ ._-]+(?:edition|cut)`), "Ultimate Edition"},
		{word(`theatrical(?:[ ._-]+(?:cut|version))?`), "Theatrical"},
		{word(`collector'?s?[ ._-]+edition`), "Collector's Edition"},
		{word(`criterion(?:[ ._-]+(?:collection|edition))?`), "Criterion"},
		{word(`final[ ._-]+cut`), "Final Cut"},
		{word(`imax(?:[ ._-]+edition)?`), "IMAX"},
		{word(`open[ ._-]+matte`), "Open Matte"},
		{word(`despeciali[sz]ed`), "Despecialized"},
		{word(`un-?rated`), "Unrated"},
		{word(`uncut`), "Uncut"},
		{word(`uncensored`), "Uncensored"},
		{word(`(?:[24]k[ ._-]+)?remaster(?:ed)?|remasteris[eé]e?`), "Remastered"},
		{word(`hybrid`), "Hybrid"},
	}

	// Everything from the first of these words on is about the release.
	noise = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:\d{3,4}[pi]|(?:3840|1920|1280|720|848|640)x\d{3,4}|4k|uhd|ultra[ ._-]?hd|full[ ._-]?hd|fhd|hd1080|blu-?ray|bd-?(?:rip|remux|mux|25|50)?|br-?rip|web-?dl(?:rip)?|web-?rip|web-?mux|web|hdtv(?:rip)?|hd-?rip|pdtv|dsr|sdtv|dvd-?(?:rip|r|scr|5|9|mux|screener)?|dvdr\d|tv-?rip|sat-?rip|ppv-?rip|vhs-?rip|remux|x26[45]|h[ .]?26[45]|hevc|avc|av1|xvid|divx|hd-?cam(?:rip)?|cam-?rip|hqcam|hd-?ts|telesync|hd-?tc|telecine|screener|scr|hc|proper|repack|rerip|real[ ._]proper|extended|unrated|uncut|uncensored|remaster(?:ed)?|director'?s[ ._]cut|theatrical|limited|internal|multi|dual[ ._-]audio|vostfr|subfrench|truefrench|vff|vfi|vfq|vf2|french[ ._]|hdr10?|dolby|imax(?:[ ._]edition)?|50th[ ._]anniversary|anniversary[ ._]edition|open[ ._]matte|criterion|ac3|aac|dts|ddp?5|flac|10-?bit|8-?bit|complete[ ._](?:series|season|uhd|bluray)|the[ ._]complete|complete$|complete[ ._](?:s\d|720|1080|2160|blu)|micro-?hd|4klight|hdlight|3d|nf|amzn|dsnp|h-?sbs|season[ ._]\d|korsub|hybrid|workprint|r5|dubbed|subbed|incomplete|leaked|(?-i:FRENCH|GERMAN|ITALIAN|iTALiAN|SPANISH|HINDI|TAMIL|TELUGU|RUSSIAN|KOREAN|JAPANESE|DUTCH|NORDIC|SWEDISH|DANISH|NORWEGIAN|FiNNiSH|POLISH|PLDUB|PLSUB|CZECH|CUSTOM|INTEGRAL|INTEGRALE))(?:$|[^a-z0-9])`)

	groupTail = regexp.MustCompile(`(?i)-[ ._]?([a-z0-9][a-z0-9@!]*(?:[_.][a-z0-9]+)?)$`)
	groupSpc  = regexp.MustCompile(`(?i) - ([a-z0-9]+)$`)
	groupEnd  = regexp.MustCompile(`[\[(]([A-Za-z0-9][A-Za-z0-9 &_.-]{1,30})[\])]$`)
	notGroup  = regexp.MustCompile(`(?i)^(?:\d+|\d{3,4}[pi]|e?p?\d+|s\d+(?:e\d+)?|dl|rip|ray|hd|web|ma|x|es|hra|sbs|ou|dual|multi|10bit|8bit|avc|hevc|x26[45]|h26[45]|aac|ac3|dts|flac|mp3|sub|subs|eng|ita|dvd\d?|bd|remux|end|raw|br|season|part|complete|completa|screener|part\d*)$`)
	crc       = regexp.MustCompile(`[ ._]*[\[(]?[\[(][0-9A-Fa-f]{8}[\])][\])]?$`)
)

// Parse reads a release or file name. It never fails: fields the name does not
// mention stay empty.
func Parse(raw string) Release {
	r := Release{Raw: raw, Revision: 1, Titles: []string{}, Seasons: []int{}, Episodes: []int{}, Absolute: []int{}, Languages: []string{}, Audio: []string{}, HDR: []string{}, External: map[string]string{}}
	s := strings.TrimSpace(norm.NFC.String(raw))
	if i := strings.LastIndexAny(s, `/\`); i >= 0 && extension.MatchString(s) && !strings.Contains(s[i:], " / ") && !strings.HasPrefix(s[i+1:], " ") {
		s = s[i+1:]
	}
	s = extension.ReplaceAllString(s, "")
	for _, m := range idTag.FindAllStringSubmatch(s, -1) {
		r.External[strings.ToLower(m[1])] = m[2]
	}
	s = idTag.ReplaceAllString(s, " ")
	for _, ext := range []string{" mkv", " mp4", " avi"} {
		s = strings.TrimSuffix(s, ext)
	}
	for {
		t := siteTail.ReplaceAllString(site.ReplaceAllString(s, ""), "")
		if t == s || strings.TrimSpace(t) == "" {
			break
		}
		s = t
	}
	s = strings.ReplaceAll(s, "_", " ")

	lead := ""
	if m := bracket.FindStringSubmatchIndex(s); m != nil && m[1] < len(s) {
		lead = s[m[2]:m[3]]
		s = s[m[1]:]
	}
	r.Quality = ParseQuality(lead + " " + s)
	r.Group = group(s, lead)

	cut := len(s) // where the title ends
	mark := func(at int) {
		if at >= 0 && at < cut {
			cut = at
		}
	}
	r.numbers(s, lead != "", mark)

	first := len(s)
	yearsAt := years(s)
	for _, m := range noise.FindAllStringIndex(s, -1) {
		if m[0] > 0 && strings.TrimFunc(s[:m[0]], func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) }) != "" {
			// "Madame Web 2024": a word before the year belongs to the title.
			if softNoise.MatchString(s[m[0]:m[1]]) && slices.ContainsFunc(yearsAt, func(y int) bool { return y >= m[1]-1 && y <= m[1]+1 }) {
				continue
			}
			first = m[0]
			break
		}
	}
	// The last year before the release words wins, so "2001 A Space Odyssey 1968"
	// works, and a name that is only a year, such as "1917", stays a title.
	if r.Date == "" {
		best := -1
		for _, y := range years(s) {
			if y == 0 || len(clean(s[:y])) == 0 {
				continue
			}
			if best < 0 || y <= min(first+1, cut+1) {
				best = y
			}
		}
		if best > 0 {
			r.Year = atoi(s[best : best+4])
			mark(best - 1)
		}
	}
	if m := yearSpan.FindStringIndex(s); m != nil && m[0] > 0 {
		mark(m[0])
	}
	mark(first)
	if clean(s[:cut]) == "" && len(r.Episodes) > 0 { // "S01E01-Name of the episode"
		if m := sxxeyy.FindStringSubmatchIndex(s); m != nil {
			r.titles(s[m[5]:], s)
		}
	} else {
		r.titles(s[:cut], s)
	}

	all := lead + " " + s
	if proper.MatchString(all) {
		r.Revision = 2
	}
	if m := version.FindStringSubmatch(s); m != nil {
		r.Revision, _ = strconv.Atoi(m[1])
	}
	if realRE.MatchString(strings.TrimSuffix(s[min(cut, len(s)):], r.Group)) {
		r.Revision++
	}
	rest := s[min(cut, len(s)):]
	r.Repack = repack.MatchString(rest)
	r.Hardcoded = hardcoded.MatchString(rest)
	r.Multi = multiRE.MatchString(lead + " " + rest)
	r.Languages = languages(rest)
	for _, c := range codecs {
		if c.re.MatchString(all) {
			r.Codec = c.name
			break
		}
	}
	for _, a := range audios {
		if a.re.MatchString(rest) && !(a.name == "DTS" && (slices.Contains(r.Audio, "DTS-HD") || slices.Contains(r.Audio, "DTS:X"))) {
			r.Audio = append(r.Audio, a.name)
		}
	}
	for _, h := range hdrs {
		if h.re.MatchString(rest) {
			r.HDR = append(r.HDR, h.name)
		}
	}
	var eds []string
	for _, e := range editions {
		if e.re.MatchString(rest) {
			eds = append(eds, e.name)
		}
	}
	r.Edition = strings.Join(eds, " ")
	return r
}

var softNoise = regexp.MustCompile(`(?i)^[^a-z0-9]?(?:web|3d|nf|hc|real|multi|dolby|internal|limited|proper|uncut|imax|complete|r5|max|ma)[^a-z0-9]?$`)

// years returns where a year may stand in s.
func years(s string) []int {
	var out []int
	alnum := func(i int) bool {
		return i >= 0 && i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'z' && s[i] != 'x' || s[i] >= 'A' && s[i] <= 'Z')
	}
	for at := 0; ; {
		m := yearRE.FindStringIndex(s[at:])
		if m == nil {
			return out
		}
		i := at + m[0]
		ru := strings.HasPrefix(s[i+4:], "г")
		if !alnum(i-1) && (ru || !alnum(i+4) && !strings.HasPrefix(s[i+4:], "x")) && !yearSpan.MatchString(s[max(0, i-1):min(len(s), i+10)]) {
			out = append(out, i)
		}
		at = i + 1
	}
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimLeft(strings.ToLower(s), "o"))
	return n
}

func span(a, b int) []int {
	if b <= a || b-a > 2000 {
		return []int{a}
	}
	out := make([]int, 0, b-a+1)
	for i := a; i <= b; i++ {
		out = append(out, i)
	}
	return out
}

var numbersIn = regexp.MustCompile(`(-|~|to|thru|through)?[^0-9]*(\d{1,4})`)

// more reads the numbers after the first one: "E02E03", "-E05" or "-05".
func more(first int, rest string) []int {
	out := []int{first}
	for _, m := range numbersIn.FindAllStringSubmatch(strings.ToLower(rest), -1) {
		n, last := atoi(m[2]), out[len(out)-1]
		if n <= last {
			continue
		}
		if n-last > 60 && len(out) == 1 { // "S05E53 - Ep.129" gives the absolute number too
			continue
		}
		if m[1] != "" || strings.Contains(m[0], "à") || strings.Contains(m[0], "-") || strings.Contains(m[0], "~") {
			out = append(out, span(last+1, n)...)
		} else {
			out = append(out, n)
		}
	}
	return out
}

// numbers finds seasons, episodes and dates, and marks where the first starts.
func (r *Release) numbers(s string, bracketed bool, mark func(int)) {
	if m := sxxeyy.FindStringSubmatchIndex(s); m != nil {
		r.Seasons = []int{atoi(s[m[2]:m[3]])}
		rest := regexp.MustCompile(`(?i)s\d{1,2}e`).ReplaceAllString(s[m[6]:m[7]], "-")
		r.Episodes = more(atoi(s[m[4]:m[5]]), rest)
		mark(m[2] - 1)
		return
	}
	for _, re := range []*regexp.Regexp{seasonEp, epOfRu} {
		if m := re.FindStringSubmatchIndex(s); m != nil {
			r.Seasons = []int{atoi(s[m[2]:m[3]])}
			last := 0
			if m[6] >= 0 {
				last = atoi(s[m[6]:m[7]])
			}
			r.Episodes = span(atoi(s[m[4]:m[5]]), last)
			mark(m[0])
			return
		}
	}
	if m := nxnn.FindStringSubmatchIndex(s); m != nil && s[m[4]:m[5]] != "264" && (s[m[2]:m[3]] != "0" || m[5]-m[4] > 1) && s[m[4]:m[5]] != "265" {
		r.Seasons = []int{atoi(s[m[2]:m[3]])}
		rest := regexp.MustCompile(`\d{1,2}[x×]`).ReplaceAllString(s[m[6]:m[7]], "")
		r.Episodes = more(atoi(s[m[4]:m[5]]), rest)
		mark(m[2])
		return
	}
	if m := noSep.FindStringSubmatchIndex(s); m != nil {
		r.Seasons, r.Episodes = []int{atoi(s[m[2]:m[3]])}, []int{atoi(s[m[4]:m[5]])}
		mark(m[0])
		return
	}
	if m := dated.FindStringSubmatchIndex(s); m != nil && m[0] > 0 {
		a, b := atoi(s[m[2]:m[3]]), atoi(s[m[4]:m[5]])
		if a > 12 { // day first
			a, b = b, a
		}
		if a >= 1 && a <= 12 && b >= 1 && b <= 31 {
			r.Date = s[m[6]:m[7]] + "-" + two(a) + "-" + two(b)
			mark(m[0])
			return
		}
	}
	if m := daily.FindStringSubmatchIndex(s); m != nil && m[0] > 0 {
		if m[2] >= 0 {
			r.Date = s[m[2]:m[3]] + "-" + s[m[4]:m[5]] + "-" + s[m[6]:m[7]]
		} else {
			r.Date = s[m[12]:m[13]] + "-" + s[m[10]:m[11]] + "-" + s[m[8]:m[9]]
		}
		mark(m[0])
		return
	}
	if m := monthName.FindStringSubmatchIndex(s); m != nil && m[0] > 0 {
		month := strings.Index("janfebmaraprmayjunjulaugsepoctnovdec", strings.ToLower(s[m[4]:m[5]]))/3 + 1
		r.Date = s[m[6]:m[7]] + "-" + two(month) + "-" + two(atoi(s[m[2]:m[3]]))
		mark(m[0])
		return
	}
	if m := ruSeason.FindStringSubmatchIndex(s); m != nil && isBoundary(s, m[0]) && !plainSeason.MatchString(s) {
		last := 0
		if m[4] >= 0 {
			last = atoi(s[m[4]:m[5]])
		}
		if n := atoi(s[m[2]:m[3]]); n > 0 {
			r.Seasons = span(n, last)
			mark(max(m[0], 0))
			if e := ruEpisode.FindStringSubmatch(s[m[1]-1:]); e != nil {
				r.Episodes = span(atoi(e[1]+e[3]), atoi(e[2]+e[4]))
			} else if a := animeEp.FindStringSubmatch(s[m[1]-1:]); a != nil {
				r.Episodes = span(atoi(a[1]), atoi(a[3]))
			}
			r.Pack = len(r.Episodes) == 0
			return
		}
	}
	if r.packs(s, mark) {
		return
	}
	if m := ofTotal.FindStringSubmatchIndex(s); m != nil && m[0] > 0 {
		r.Absolute = []int{atoi(s[m[2]:m[3]])}
		mark(m[0])
		return
	}
	best, from := []int(nil), 0
	for i, re := range []*regexp.Regexp{bareEp, animeEp, animeTail} {
		if i == 2 && (!bracketed || best != nil) {
			break // "Movie 13 (2011)" is not episode 13
		}
		for at := 0; at < len(s); {
			m := re.FindStringSubmatchIndex(s[at:])
			if m == nil {
				break
			}
			start, n := at+m[0], atoi(s[at+m[2]:at+m[3]])
			if start == 0 && i != 0 || (n >= 1900 && n < 2050) || n == 720 || n == 1080 || n == 480 || n == 2160 {
				at += m[3]
				continue
			}
			if best == nil || start < from {
				last := 0
				if m[6] >= 0 {
					last = atoi(s[at+m[6] : at+m[7]])
				}
				best, from = span(n, last), start
			}
			break
		}
	}
	if best != nil {
		r.Absolute = best
		mark(from)
		return
	}
	if m := epRange.FindStringSubmatchIndex(s); m != nil && m[0] > 0 {
		if a, b := atoi(s[m[2]:m[3]]), atoi(s[m[4]:m[5]]); a <= 1000 && b > a && !(a > 1900 && a < 2050) && b-a >= 9 {
			r.Absolute = span(a, b)
			mark(m[0])
		}
	}
}

// packs reads "Season 3", "Seasons 1-4", "S01 S02" and an episode number that
// follows, as in "Season 2 - 10".
func (r *Release) packs(s string, mark func(int)) bool {
	at := 0
	for {
		m := seasonWord.FindStringSubmatchIndex(s[at:])
		if m == nil {
			return false
		}
		for i := range m {
			if m[i] >= 0 {
				m[i] += at
			}
		}
		word := strings.ToLower(s[m[2]:m[3]])
		n := atoi(s[m[4]:m[5]])
		if word == "t" && m[5]-m[4] != 2 || n > 100 && word == "s" || m[0] == 0 && len(word) == 1 {
			at = m[5]
			continue
		}
		r.Seasons = []int{n}
		mark(m[2])
		rest := s[m[5]:]
		plural := strings.HasSuffix(word, "s") && len(word) > 1
		for {
			x := nextSeason.FindStringSubmatchIndex(rest)
			if x == nil {
				break
			}
			link, repeat, num := strings.ToLower(rest[x[2]:x[3]]), x[4] >= 0, atoi(rest[x[6]:x[7]])
			last := r.Seasons[len(r.Seasons)-1]
			isRange := strings.ContainsAny(link, "-~:") || strings.Contains(link, "to") || strings.Contains(link, "thru")
			spaced := strings.HasPrefix(link, " ") && strings.HasSuffix(link, " ") && strings.Contains(link, "-")
			switch {
			case num == last && repeat: // "S02 Season 2"
			case num <= last, x[7]-x[6] > 2, word == "s" && !repeat && (!isRange || m[5]-m[4] == 1 && x[7]-x[6] == 2):
				num = -1
			case repeat, !isRange && num == last+1 && strings.Trim(link, ". ") != "", !isRange && num == last+1 && link != ".", isRange && (plural || !spaced && len(word) > 1 && link != "-" || !spaced && link == "-"), isRange && wholeShow.MatchString(rest[x[7]:]):
				if isRange {
					r.Seasons = append(r.Seasons, span(last+1, num)...)
				} else {
					r.Seasons = append(r.Seasons, num)
				}
			default:
				num = -1
			}
			if num < 0 {
				break
			}
			rest = rest[x[7]:]
		}
		if len(r.Seasons) == 1 {
			for _, re := range []*regexp.Regexp{ruEpisode, epRange, epAfter, animeEp, bareEp} {
				e := re.FindStringSubmatch(" " + rest)
				if e == nil {
					continue
				}
				a, b := e[1], e[len(e)-1]
				if re == ruEpisode {
					a, b = e[1]+e[3], e[2]+e[4]
				}
				if n := atoi(a); n > 0 && n < 1900 && n != 720 && n != 1080 {
					r.Episodes = span(n, atoi(b))
					break
				}
			}
		}
		r.Pack = len(r.Episodes) == 0
		return true
	}
}

func two(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func isBoundary(s string, at int) bool {
	return at == 0 || !(s[at-1] >= '0' && s[at-1] <= '9')
}

func group(s, lead string) string {
	s = strings.TrimSpace(crc.ReplaceAllString(s, ""))
	for _, re := range []*regexp.Regexp{groupTail, groupSpc} {
		if m := re.FindStringSubmatchIndex(s); m != nil && m[0] > 0 && noise.MatchString(s[:m[0]]+" ") {
			if g := s[m[2]:m[3]]; !notGroup.MatchString(g) {
				return g
			}
		}
	}
	plain := func(g string) bool {
		g = strings.TrimSpace(g)
		return g != "" && !noise.MatchString(" "+g+" ") && !notGroup.MatchString(g) && !strings.Contains(g, ".") && len(years(g)) == 0 && ParseQuality(g).Name == Unknown && parseResolution(g) == 0
	}
	if lead != "" && plain(lead) && !hasHan(lead) {
		return strings.TrimSpace(lead)
	}
	if m := groupEnd.FindStringSubmatch(s); m != nil && plain(m[1]) && noise.MatchString(s) {
		return m[1]
	}
	return ""
}

func hasHan(s string) bool {
	return strings.ContainsFunc(s, func(c rune) bool { return unicode.In(c, unicode.Han, unicode.Hiragana, unicode.Katakana) })
}

func latin(s string) bool {
	for _, c := range s {
		if unicode.IsLetter(c) && !unicode.Is(unicode.Latin, c) {
			return false
		}
	}
	return strings.ContainsFunc(s, unicode.IsLetter)
}

var (
	castInfo  = regexp.MustCompile(`\([^)]*/[^)]*\)|\([^)]*(?:$|\))`)
	edgeChars = " .-–:,;/|~[](){}【】★!+&*"
	cjkPart   = regexp.MustCompile(`[\]\[【】]+`)
	latinTail = regexp.MustCompile(`[A-Za-z][\p{Latin}0-9 .,'’!:&-]+$`)
	aka       = regexp.MustCompile(`(?i)[ ._](?:a\.?k\.?a\.?)[ ._]| / | \| `)
)

func (r *Release) titles(head, whole string) {
	head = strings.TrimSpace(head)
	if t := strings.Trim(castInfo.ReplaceAllString(head, " "), edgeChars); t != "" && !regexp.MustCompile(`\([A-Z]`).MatchString(head) || strings.Contains(head, "/") && t != "" {
		head = castInfo.ReplaceAllString(head, " ")
	}
	var parts []string
	pieces := aka.Split(head, -1)
	if strings.Contains(head, "][") || strings.ContainsAny(head, "★") || strings.Contains(head, "】") { // "[中文名][Name][01]"
		pieces = nil
		for _, p := range cjkPart.Split(head, -1) {
			pieces = append(pieces, aka.Split(strings.ReplaceAll(p, "/", " / "), -1)...)
		}
	}
	for _, p := range pieces {
		if hasHan(p) { // "劇場版 ペンギン Penguin Highway"
			if m := latinTail.FindString(p); len(m) > 5 {
				parts = append(parts, clean(m))
			}
		}
		if p = clean(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		if t := clean(head); t != "" {
			parts = []string{t}
		} else if t := clean(whole); t != "" && len(r.Seasons)+len(r.Absolute) == 0 && r.Date == "" {
			parts = []string{t}
		} else {
			return
		}
	}
	// A title in Latin letters is the one metadata providers know best.
	slices.SortStableFunc(parts, func(a, b string) int {
		switch la, lb := latin(a), latin(b); {
		case la == lb:
			return 0
		case la:
			return -1
		}
		return 1
	})
	r.Titles, r.Title = parts, parts[0]
}

func clean(s string) string {
	if !strings.Contains(strings.TrimSpace(s), " ") {
		// Dots stand for spaces, except in initials such as S.H.I.E.L.D.
		s = undot(s)
	}
	s = strings.Join(strings.Fields(s), " ")
	if initials.MatchString(s) {
		s += "."
	}
	keep := strings.HasSuffix(s, "!")
	open := strings.Count(s, "(") > 0 && strings.Count(s, "(") == strings.Count(s, ")") && strings.HasSuffix(s, ")")
	if i := strings.LastIndexAny(s, "[【"); i > 0 && !strings.ContainsAny(s[i:], "]】") {
		s = s[:i]
	}
	if t := tags.ReplaceAllString(s, " "); strings.TrimSpace(t) != "" {
		s = strings.Join(strings.Fields(t), " ")
	}
	s = tailWord.ReplaceAllString(s, "")
	t := strings.TrimLeft(s, edgeChars)
	t = strings.TrimRight(t, edgeChars)
	if keep {
		t += "!"
	}
	if open && !strings.HasSuffix(t, ")") && strings.Contains(t, "(") {
		t += ")"
	}
	return t
}

var tags, tailWord = regexp.MustCompile(`\[[^\]]*\]`), regexp.MustCompile(`(?i)[ :-]+(?:season|complete)$`)

var initials = regexp.MustCompile(`(?:^| )(?:[A-Z]\.){2,}[A-Z]$`)

func undot(s string) string {
	parts := strings.Split(s, ".")
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			single := func(x string) bool { return len(x) == 1 && x[0] >= 'A' && x[0] <= 'Z' }
			if single(parts[i-1]) && single(p) {
				b.WriteByte('.')
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteString(p)
	}
	return b.String()
}

// Key reduces a title to what stays the same between spellings: no accents,
// punctuation, articles or "and".
func Key(title string) string {
	var b strings.Builder
	for _, c := range norm.NFD.String(strings.ToLower(title)) {
		switch {
		case unicode.Is(unicode.Mn, c), c == '\'', c == '’', c == '.', c == '`':
		case c == '&':
			b.WriteString(" and ")
		case c == 'ß':
			b.WriteString("ss")
		case c == 'ø':
			b.WriteByte('o')
		case c == 'æ':
			b.WriteString("ae")
		case unicode.IsLetter(c), unicode.IsDigit(c):
			b.WriteRune(c)
		default:
			b.WriteByte(' ')
		}
	}
	words := strings.Fields(b.String())
	out := words[:0:0]
	for i, w := range words {
		if (w == "and" || w == "the" && (i == 0 || i == len(words)-1) || (w == "a" || w == "an") && i == 0) && len(words) > 1 {
			continue
		}
		out = append(out, w)
	}
	return strings.Join(out, "")
}

// Base is the file name without folders or extension.
func Base(p string) string {
	b := path.Base(strings.ReplaceAll(p, `\`, "/"))
	return strings.TrimSuffix(b, path.Ext(b))
}

var (
	looseDotted = regexp.MustCompile(`(?:^|[ \[(._-]|[a-zа-я]-)(\d{1,2})[._x-](\d{2,3})(?:[ \])._-]|$)`)
	looseE      = regexp.MustCompile(`(?i)(?:^|[ ._-])(\d{1,2})e(\d{1,3})(?:[^0-9]|$)`)
	looseStart  = regexp.MustCompile(`^(\d{1,4})(?:-(\d{1,4}))?[ .-]`)
	looseMid    = regexp.MustCompile(` - (\d{2,4})[ab]?(?:, (\d{2,4}))? - `)
	looseRu     = regexp.MustCompile(`(?i)(?:^|[ .(_-])(?:серия[ ]?)?(\d{1,3})[ .]?(?:сер|ser[iy]?[jy]?a|$)`)
)

// ParseFile reads the name of a file already known to belong to a show. It also
// accepts bare numbers, such as "4-13 Cursed" or "102 - The Invitation", which
// would be guesswork in a list of releases.
func ParseFile(name string) Release {
	r := Parse(name)
	if len(r.Seasons)+len(r.Episodes)+len(r.Absolute) > 0 || r.Date != "" {
		return r
	}
	s := extension.ReplaceAllString(name, "")
	if i := noise.FindStringIndex(s); i != nil && i[0] > 0 {
		s = s[:i[0]+1]
	}
	for _, re := range []*regexp.Regexp{looseE, looseDotted} {
		if m := re.FindStringSubmatch(s); m != nil {
			r.Seasons, r.Episodes, r.Pack = []int{atoi(m[1])}, []int{atoi(m[2])}, false
			return r
		}
	}
	for _, re := range []*regexp.Regexp{looseMid, looseStart, looseRu} {
		if m := re.FindStringSubmatch(s); m != nil {
			r.Absolute = []int{atoi(m[1])}
			if re != looseRu && m[2] != "" {
				r.Absolute = append(r.Absolute, atoi(m[2]))
			}
			return r
		}
	}
	return r
}
