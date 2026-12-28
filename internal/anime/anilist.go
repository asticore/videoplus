package anime

import (
	"context"
	"html"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/httpx"
)

var (
	api    = "https://graphql.anilist.co"
	client = &http.Client{Timeout: 30 * time.Second}
)

type date struct{ Year, Month, Day int }

func (d date) time() time.Time {
	if d.Year == 0 {
		return time.Time{}
	}
	return time.Date(d.Year, time.Month(max(1, d.Month)), max(1, d.Day), 0, 0, 0, 0, time.UTC)
}

type media struct {
	ID, IDMal, Episodes, Duration, AverageScore int
	Format, Status, Description, BannerImage    string
	Title                                       struct{ Romaji, English, Native string }
	Synonyms, Genres                            []string
	StartDate                                   date
	CoverImage                                  struct{ ExtraLarge string }
	Studios                                     struct{ Nodes []struct{ Name string } }
	NextAiringEpisode                           *struct{ Episode, AiringAt int }
	AiringSchedule                              struct {
		Nodes []struct{ Episode, AiringAt int }
	}
	Relations struct {
		Edges []struct {
			RelationType string
			Node         struct {
				ID     int
				Format string
			}
		}
	}
}

const fields = `id idMal episodes duration averageScore format status description bannerImage
title { romaji english native } synonyms genres startDate { year month day } coverImage { extraLarge }
studios(isMain: true) { nodes { name } } nextAiringEpisode { episode airingAt }
airingSchedule(notYetAired: true, perPage: 50) { nodes { episode airingAt } }
relations { edges { relationType node { id format } } }`

func ask(ctx context.Context, query string, vars map[string]any, out any) error {
	in := map[string]any{"query": query, "variables": vars}
	for try := 0; ; try++ {
		err := fetch.JSON(ctx, client, "POST", api, in, out)
		switch s := fetch.Status(err); {
		case s == http.StatusTooManyRequests && try < 3:
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try+1) * 5 * time.Second):
			}
			continue
		case s == http.StatusNotFound:
			return httpx.BadRequest("AniList does not know that anime.")
		case err != nil:
			return httpx.BadRequest("AniList did not answer. Try again in a minute.")
		}
		return nil
	}
}

func byID(ctx context.Context, id int) (media, error) {
	var out struct{ Data struct{ Media media } }
	err := ask(ctx, `query($id: Int) { Media(id: $id, type: ANIME) { `+fields+` } }`, map[string]any{"id": id}, &out)
	return out.Data.Media, err
}

var idTerm = regexp.MustCompile(`(?i)^(?:anilist:\s*|https?://anilist\.co/anime/)(\d+)`)

func lookup(ctx context.Context, _ *arr.Service, term string) ([]arr.Info, error) {
	var found []media
	if m := idTerm.FindStringSubmatch(strings.TrimSpace(term)); m != nil {
		id, _ := strconv.Atoi(m[1])
		one, err := byID(ctx, id)
		if err != nil {
			return nil, err
		}
		found = []media{one}
	} else {
		var out struct {
			Data struct{ Page struct{ Media []media } }
		}
		if err := ask(ctx, `query($q: String) { Page(perPage: 20) { media(search: $q, type: ANIME, isAdult: false) { `+fields+` } } }`, map[string]any{"q": term}, &out); err != nil {
			return nil, err
		}
		found = out.Data.Page.Media
	}
	infos := make([]arr.Info, len(found))
	for i, m := range found {
		infos[i] = info(m, 0, 0)
	}
	return infos, nil
}

// series reports whether a prequel counts towards absolute numbering. Films and
// extras do not.
func series(format string) bool { return format == "TV" || format == "TV_SHORT" || format == "ONA" }

func fetchTitle(ctx context.Context, _ *arr.Service, ids map[string]string) (arr.Info, []arr.Unit, error) {
	id, err := strconv.Atoi(ids["anilist"])
	if err != nil {
		return arr.Info{}, nil, httpx.BadRequest("An anime needs its AniList id.")
	}
	m, err := byID(ctx, id)
	if err != nil {
		return arr.Info{}, nil, err
	}
	// Walk back through the earlier seasons to count their episodes.
	offset, seasons, first := 0, 1, m
	seen := map[int]bool{m.ID: true}
	for at := m; series(m.Format) && len(seen) < 20; {
		prev := 0
		for _, e := range at.Relations.Edges {
			if e.RelationType == "PREQUEL" && series(e.Node.Format) && !seen[e.Node.ID] {
				prev = e.Node.ID
				break
			}
		}
		if prev == 0 {
			break
		}
		if at, err = byID(ctx, prev); err != nil {
			return arr.Info{}, nil, err
		}
		seen[prev] = true
		offset += at.Episodes
		seasons++
		first = at
	}
	if n := named(m); n > 0 {
		seasons = n
	}
	i := info(m, seasons, offset)
	if first.ID != m.ID {
		i.Extra["base"] = first.Title.Romaji
		for _, a := range []string{first.Title.Romaji, first.Title.English} {
			if a != "" {
				i.Aliases = append(i.Aliases, a)
			}
		}
	}
	units := episodes(m, offset, time.Now())
	for n := range units { // adopt needs the season
		units[n].Extra = map[string]string{"season": i.Extra["season"]}
	}
	return i, units, nil
}

var (
	seasonName = regexp.MustCompile(`(?i)\s*(?:\b(\d{1,2})(?:st|nd|rd|th) season\b|\bseason (\d{1,2})\b|\s(II|III|IV|V|VI)$)`)
	roman      = map[string]int{"II": 2, "III": 3, "IV": 4, "V": 5, "VI": 6}
)

// named returns the season number a name gives, or 0.
func named(m media) int {
	for _, s := range []string{m.Title.Romaji, m.Title.English} {
		if g := seasonName.FindStringSubmatch(s); g != nil {
			if n, err := strconv.Atoi(g[1] + g[2]); err == nil {
				return n
			}
			return roman[strings.ToUpper(g[3])]
		}
	}
	return 0
}

var tag = regexp.MustCompile(`<[^>]*>`)

// info describes an entry. season and offset are 0 when they are not known yet.
func info(m media, season, offset int) arr.Info {
	title := m.Title.Romaji
	if title == "" {
		title = m.Title.English
	}
	i := arr.Info{
		Title: title, Original: m.Title.Native, Year: m.StartDate.Year, Language: "ja", Series: "anime",
		IDs:      map[string]string{"anilist": strconv.Itoa(m.ID)},
		Aliases:  []string{},
		Overview: strings.TrimSpace(html.UnescapeString(tag.ReplaceAllString(m.Description, ""))),
		Poster:   m.CoverImage.ExtraLarge, Backdrop: m.BannerImage, Genres: m.Genres,
		Score: float64(m.AverageScore) / 10, Runtime: m.Duration,
		Extra: map[string]string{"english": m.Title.English, "offset": strconv.Itoa(offset)},
	}
	if i.Genres == nil {
		i.Genres = []string{}
	}
	if season > 0 {
		i.Extra["season"] = strconv.Itoa(season)
	}
	if m.IDMal > 0 {
		i.IDs["mal"] = strconv.Itoa(m.IDMal)
	}
	if len(m.Studios.Nodes) > 0 {
		i.Network = m.Studios.Nodes[0].Name
	}
	switch m.Status {
	case "FINISHED", "CANCELLED":
		i.Status = "ended"
	case "NOT_YET_RELEASED":
		i.Status = "announced"
	default:
		i.Status = "continuing"
	}
	if d := m.StartDate.time(); !d.IsZero() {
		i.Released = d.Format(time.DateOnly)
	}
	// Names that count episodes within this season, and the same without the
	// season, which releases write as "S2".
	var full []string
	for _, a := range append([]string{m.Title.Romaji, m.Title.English}, m.Synonyms...) {
		if a == "" {
			continue
		}
		full = append(full, a)
		i.Aliases = append(i.Aliases, a)
		if short := strings.TrimSpace(seasonName.ReplaceAllString(a, "")); short != "" && short != a {
			i.Aliases = append(i.Aliases, short)
		}
	}
	slices.Sort(i.Aliases)
	i.Aliases = slices.Compact(i.Aliases)
	i.Extra["names"] = strings.Join(full, "\n")
	return i
}

// episodes lists a season. AniList gives dates only for what is still to come,
// so earlier ones are counted weekly from the first.
func episodes(m media, offset int, now time.Time) []arr.Unit {
	aired := 0
	when := map[int]string{}
	for _, a := range m.AiringSchedule.Nodes {
		when[a.Episode] = time.Unix(int64(a.AiringAt), 0).UTC().Format(time.DateOnly)
	}
	if n := m.NextAiringEpisode; n != nil {
		aired = n.Episode - 1
		when[n.Episode] = time.Unix(int64(n.AiringAt), 0).UTC().Format(time.DateOnly)
	}
	total := max(m.Episodes, aired)
	for n := range when {
		total = max(total, n)
	}
	if m.Status == "FINISHED" {
		aired = total
	}
	yesterday := now.AddDate(0, 0, -1)
	units := make([]arr.Unit, 0, total)
	for n := 1; n <= total; n++ {
		u := arr.Unit{Season: 1, Number: n, Absolute: offset + n, Title: "Episode " + strconv.Itoa(n), Runtime: m.Duration, Released: when[n]}
		if d := m.StartDate.time(); u.Released == "" && n <= aired && !d.IsZero() {
			if d = d.AddDate(0, 0, 7*(n-1)); d.After(yesterday) {
				d = yesterday
			}
			u.Released = d.Format(time.DateOnly)
		}
		units = append(units, u)
	}
	return units
}
