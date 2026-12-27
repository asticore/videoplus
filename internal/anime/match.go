package anime

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
)

// Tags that choose the audio of a title.
const (
	tagSub  = "sub"  // original audio with subtitles: no dub-only releases
	tagDub  = "dub"  // needs English audio
	tagDual = "dual" // needs both
)

var (
	dubRE   = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:dub|dubbed|eng(?:lish)?[ ._-]?dub(?:bed)?)(?:$|[^a-z])`)
	dualRE  = regexp.MustCompile(`(?i)(?:dual|multi)[ ._-]?audio`)
	batchRE = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:batch|complete)(?:$|[^a-z])`)
)

// audio refuses a release that does not have the audio the title's tags ask for.
func audio(tags []string, r release.Release) string {
	has := func(tag string) bool {
		return slices.ContainsFunc(tags, func(s string) bool { return strings.EqualFold(s, tag) })
	}
	dual := r.Multi || dualRE.MatchString(r.Raw)
	dub := dubRE.MatchString(r.Raw)
	switch {
	case has(tagDual) && !dual:
		return "It does not have both audio languages"
	case has(tagDub) && !dub && !dual:
		return "It is not dubbed"
	case has(tagSub) && dub && !dual:
		return "It is dubbed only"
	}
	return ""
}

func number(t arr.Title, key string, fallback int) int {
	if n, err := strconv.Atoi(t.Extra[key]); err == nil {
		return n
	}
	return fallback
}

// match reads the numbers of a release. "Show S2 - 05" and "Show 2nd Season - 05"
// count within the season. "Show - 29", with the name of the first season,
// counts from the start.
func match(t arr.Title, units []arr.Unit, r release.Release) ([]arr.Unit, string) {
	if why := audio(t.Tags, r); why != "" {
		return nil, why
	}
	season, offset := number(t, "season", 1), number(t, "offset", 0)
	// Whether the release names this season, not only the show.
	full := season == 1
	for _, name := range strings.Split(t.Extra["names"], "\n") {
		for _, got := range append([]string{r.Title}, r.Titles...) {
			full = full || name != "" && release.Key(got) == release.Key(name)
		}
	}
	nums := r.Episodes
	if len(nums) == 0 {
		nums = r.Absolute
	}
	named := len(r.Seasons) > 0
	if named && !slices.Contains(r.Seasons, season) {
		// Some groups call everything season 1 and count on.
		if season == 1 || r.Seasons[0] != 1 || len(nums) == 0 || nums[0] <= offset {
			return nil, "This is another season"
		}
		named, full = false, false
	}
	if len(nums) == 0 {
		if !(named || full && batchRE.MatchString(r.Raw)) {
			return nil, "The name has no episode number"
		}
		today := time.Now().Format(time.DateOnly)
		for _, u := range units {
			if u.Released == "" || u.Released > today {
				return nil, "The season is not finished, so it can't all be there"
			}
		}
		return units, ""
	}
	pick := func(ok func(arr.Unit, int) bool) []arr.Unit {
		var out []arr.Unit
		for _, u := range units {
			if slices.ContainsFunc(nums, func(n int) bool { return ok(u, n) }) {
				out = append(out, u)
			}
		}
		return out
	}
	var got []arr.Unit
	if named || full {
		got = pick(func(u arr.Unit, n int) bool { return u.Number == n })
	}
	if len(got) == 0 {
		got = pick(func(u arr.Unit, n int) bool { return u.Absolute == n })
	}
	if len(got) == 0 {
		return nil, fmt.Sprintf("There is no episode %d", nums[0])
	}
	return got, ""
}

// words keeps the letters and digits of a name, as indexers search best.
func words(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '-':
			return r
		case r == '\'', r == '’', r == '!', r == '?':
			return -1
		}
		return ' '
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// queries asks for the whole season, and for single episodes by the two ways of
// numbering them.
func queries(t arr.Title, units []arr.Unit) []indexer.Query {
	var out []indexer.Query
	add := func(term string) {
		if !slices.ContainsFunc(out, func(q indexer.Query) bool { return q.Term == term }) {
			out = append(out, indexer.Query{Kind: "search", Term: term})
		}
	}
	names := []string{t.Title}
	if e := t.Extra["english"]; e != "" && release.Key(e) != release.Key(t.Title) {
		names = append(names, e)
	}
	base := t.Extra["base"]
	for _, name := range names {
		if len(units) >= 3 {
			add(words(name))
		}
		for i, u := range units {
			if i >= 10 {
				break
			}
			add(fmt.Sprintf("%s %02d", words(name), u.Number))
		}
	}
	if base != "" {
		for i, u := range units {
			if i >= 10 {
				break
			}
			add(fmt.Sprintf("%s %02d", words(base), u.Absolute))
		}
	}
	return out
}
