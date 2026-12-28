package video

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// name is what a file or folder name tells us.
type name struct {
	Title    string
	Year     int
	Season   int
	Episodes []int
	Date     string // YYYY-MM-DD, for daily shows
	External map[string]string
}

var (
	// {tmdb-603}, [tvdbid-79126], {imdb-tt0133093}
	idTag     = regexp.MustCompile(`(?i)[\[{(](tmdb|tvdb|imdb)(?:id)?[-=](tt\d+|\d+)[\]})]`)
	yearTag   = regexp.MustCompile(`[\[(. _](19\d\d|20\d\d)(?:\b|_)`)
	sxxeyy    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,4})[. _-]?e(\d{1,4})((?:[. _]?-?e\d{1,4}\b|-\d{1,4}\b)*)`)
	extraEp   = regexp.MustCompile(`(?i)(-?)(e?)(\d{1,4})`)
	nxnn      = regexp.MustCompile(`(?:^|[^a-zA-Z0-9])(\d{1,2})x(\d{2,3})(?:$|[^0-9])`)
	daily     = regexp.MustCompile(`(?:^|\D)((?:19|20)\d\d)[. _-](0[1-9]|1[0-2])[. _-](0[1-9]|[12]\d|3[01])(?:$|\D)`)
	absolute  = regexp.MustCompile(`(?i)(?:^|[. _])-[. _]+(?:e|ep|episode[. _]?)?(\d{1,4})(?:v\d)?(?:$|[. _\[(])`)
	epWord    = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:episode|ep|e)[. _]?(\d{1,4})(?:$|\D)`)
	group     = regexp.MustCompile(`^\[[^\]]+\][. _]*`)
	seasonDir = regexp.MustCompile(`(?i)^(?:season|series|staffel|saison|s)[. _]?(\d{1,4})(?:$|[^0-9a-z])`)
	special   = regexp.MustCompile(`(?i)^specials?$`)
	// Everything from the first of these words on is about the release.
	noise = regexp.MustCompile(`(?i)[\[(. _-](?:2160p|1080[pi]|720p|576p|480p|4k|uhd|blu-?ray|bdrip|brrip|web-?dl|web-?rip|webrip|web|hdtv|dvdrip|dvd|remux|x26[45]|h\.?26[45]|hevc|xvid|proper|repack|extended|unrated|remastered|multi|hdr10?|imax)(?:$|[\]). _-])`)
)

func stem(p string) string { return strings.TrimSuffix(path.Base(p), path.Ext(p)) }

func clean(s string) string {
	s = group.ReplaceAllString(s, "")
	if !strings.Contains(s, " ") {
		s = strings.NewReplacer(".", " ", "_", " ").Replace(s)
	}
	return strings.Trim(strings.Join(strings.Fields(s), " "), " -[({")
}

// external cuts provider ids out of a name.
func external(s string) (string, map[string]string) {
	ids := map[string]string{}
	for _, m := range idTag.FindAllStringSubmatch(s, -1) {
		ids[strings.ToLower(m[1])] = m[2]
	}
	return idTag.ReplaceAllString(s, ""), ids
}

// parseTitle reads "The.Matrix.1999.1080p.BluRay" or "The Matrix (1999)".
func parseTitle(s string) name {
	s, ids := external(s)
	n := name{External: ids}
	s = group.ReplaceAllString(s, "")
	cut := len(s)
	if m := noise.FindStringIndex(s); m != nil && m[0] > 0 {
		cut = m[0]
	}
	// The last year wins, so "2001 A Space Odyssey (1968)" works, and a name
	// that is only a year, such as "1917", stays a title.
	years := yearTag.FindAllStringSubmatchIndex(s, -1)
	for i := len(years) - 1; i >= 0; i-- {
		if at := years[i][0]; at > 0 && at <= cut {
			n.Year, _ = strconv.Atoi(s[years[i][2]:years[i][3]])
			cut = at
			break
		}
	}
	n.Title = clean(s[:cut])
	if n.Title == "" {
		n.Title = clean(s)
	}
	return n
}

// parseEpisode reads a file name such as "Show.S01E02E03.1080p". Title is what
// comes before the numbers. Season is -1 when the name does not say.
func parseEpisode(s string) (name, bool) {
	s, ids := external(s)
	if m := sxxeyy.FindStringSubmatchIndex(s); m != nil {
		n := parseTitle(s[:m[0]])
		n.External = ids
		n.Season, _ = strconv.Atoi(s[m[2]:m[3]])
		first, _ := strconv.Atoi(s[m[4]:m[5]])
		n.Episodes = []int{first}
		for _, x := range extraEp.FindAllStringSubmatch(s[m[6]:m[7]], -1) {
			e, _ := strconv.Atoi(x[3])
			last := n.Episodes[len(n.Episodes)-1]
			switch {
			case x[1] == "-" && e > last && e-last <= 50: // E01-E03 and E01-03
				for k := last + 1; k <= e; k++ {
					n.Episodes = append(n.Episodes, k)
				}
			case x[2] != "" && e == last+1: // E01E02
				n.Episodes = append(n.Episodes, e)
			}
		}
		return n, true
	}
	if m := daily.FindStringSubmatchIndex(s); m != nil {
		n := parseTitle(s[:m[0]])
		n.External = ids
		year, month, day := s[m[2]:m[3]], s[m[4]:m[5]], s[m[6]:m[7]]
		n.Date = year + "-" + month + "-" + day
		n.Season, _ = strconv.Atoi(year)
		e, _ := strconv.Atoi(month + day)
		n.Episodes = []int{e}
		return n, true
	}
	if m := nxnn.FindStringSubmatchIndex(s); m != nil {
		n := parseTitle(s[:m[0]])
		n.External = ids
		n.Season, _ = strconv.Atoi(s[m[2]:m[3]])
		e, _ := strconv.Atoi(s[m[4]:m[5]])
		n.Episodes = []int{e}
		return n, true
	}
	for _, re := range []*regexp.Regexp{absolute, epWord} {
		if m := re.FindStringSubmatchIndex(s); m != nil {
			n := parseTitle(s[:m[0]])
			n.External = ids
			n.Season = -1
			e, _ := strconv.Atoi(s[m[2]:m[3]])
			n.Episodes = []int{e}
			return n, true
		}
	}
	return name{}, false
}

// seasonOf reads a folder name such as "Season 02" or "Specials".
func seasonOf(dir string) (int, bool) {
	if special.MatchString(dir) {
		return 0, true
	}
	if m := seasonDir.FindStringSubmatch(dir); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, true
	}
	return 0, false
}
