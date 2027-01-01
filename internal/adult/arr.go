package adult

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/httpx"
)

// The download engine follows studios and performers, as Whisparr does: each
// scene is a unit.
func init() {
	arr.RegisterKind(arr.Kind{
		ID: kindID, Name: "Adult", One: "studio", Unit: "scene", Private: true,
		Categories: []int{6000}, Qualities: release.Video, Extensions: extensions,
		Parse: parseRelease, ParseFile: parseRelease,
		Lookup: lookup, Fetch: fetch, Queries: queries, Match: match,
		Adopt: adopt, ByName: true,
		Naming: arr.Naming{Folder: "{Series Title}", Season: "{season:00}",
			File: "{Series Title} - {Air-Date} - {Episode Title} {[Quality Full]}{-Release Group}"},
	})
}

func running() (*service, error) {
	s := current.Load()
	if s == nil {
		return nil, httpx.Unavailable("This part of Video Plus is not running.")
	}
	return s, nil
}

func parseRelease(name string) release.Release {
	r := release.Parse(name)
	stem := name[strings.LastIndexByte(name, '/')+1:]
	for _, ext := range extensions {
		if strings.HasSuffix(strings.ToLower(stem), ext) {
			stem = stem[:len(stem)-len(ext)]
		}
	}
	if p, ok := parseName(stem); ok {
		r.Title, r.Titles, r.Date, r.Year = p.studio, []string{p.studio}, p.date, 0
		r.Seasons, r.Episodes, r.Absolute, r.Pack = nil, nil, nil, false
	}
	return r
}

func lookup(ctx context.Context, _ *arr.Service, term string) ([]arr.Info, error) {
	s, err := running()
	if err != nil {
		return nil, err
	}
	found, err := s.studios(ctx, term)
	if err != nil {
		return nil, err
	}
	out := []arr.Info{}
	for _, st := range found {
		out = append(out, info(st))
	}
	people, err := s.performers(ctx, term)
	if err != nil && len(out) == 0 {
		return nil, err
	}
	for _, p := range people {
		out = append(out, person(p))
	}
	return out, nil
}

// person is a performer as a title. Extra tells them from a studio.
func person(p stashPerformer) arr.Info {
	i := arr.Info{Title: p.Name, IDs: map[string]string{"stash-performer": p.ID}, Poster: image(p.Images), Status: "continuing", Network: "Performer", Extra: map[string]string{"is": "performer"}}
	if p.Hint != "" {
		i.Overview = p.Hint
	}
	return i
}

func info(st stashStudio) arr.Info {
	i := arr.Info{Title: st.Name, IDs: map[string]string{"stash": st.ID}, Poster: image(st.Images), Status: "continuing"}
	if joined := strings.ReplaceAll(st.Name, " ", ""); joined != st.Name {
		i.Aliases = []string{joined} // release names often run the words together
	}
	return i
}

// At most this many pages of 100 scenes are listed for one studio.
const pages = 20

func fetch(ctx context.Context, _ *arr.Service, ids map[string]string) (arr.Info, []arr.Unit, error) {
	s, err := running()
	if err != nil {
		return arr.Info{}, nil, err
	}
	if id := ids["stash-performer"]; id != "" {
		p, err := s.performer(ctx, id)
		if err != nil {
			return arr.Info{}, nil, err
		}
		if p == nil {
			return arr.Info{}, nil, httpx.BadRequest("That performer was not found.")
		}
		scenes, err := s.every(ctx, "performers", p.ID)
		if err != nil {
			return arr.Info{}, nil, err
		}
		i := person(*p)
		for _, x := range scenes { // releases are named after the studio
			if x.Studio != nil && !slices.Contains(i.Aliases, x.Studio.Name) {
				i.Aliases = append(i.Aliases, x.Studio.Name)
				if joined := strings.ReplaceAll(x.Studio.Name, " ", ""); joined != x.Studio.Name {
					i.Aliases = append(i.Aliases, joined)
				}
			}
		}
		return i, units(scenes), nil
	}
	st, err := s.studio(ctx, "id", ids["stash"])
	if err != nil {
		return arr.Info{}, nil, err
	}
	if st == nil {
		return arr.Info{}, nil, httpx.BadRequest("That studio was not found.")
	}
	scenes, err := s.every(ctx, "studios", st.ID)
	if err != nil {
		return arr.Info{}, nil, err
	}
	return info(*st), units(scenes), nil
}

// every lists the scenes of a studio or performer.
func (s *service) every(ctx context.Context, by, id string) ([]stashScene, error) {
	var out []stashScene
	for page := 1; page <= pages; page++ {
		got, err := s.scenes(ctx, by, id, "", page)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
		if len(got) < 100 {
			break
		}
	}
	return out, nil
}

// units numbers scenes by date: the season is the year, and the number is month,
// day and the order within the day. Ids are sorted first, so that the order
// within a day does not change between refreshes.
func units(scenes []stashScene) []arr.Unit {
	slices.SortFunc(scenes, func(a, b stashScene) int { return strings.Compare(a.Date+a.ID, b.Date+b.ID) })
	out, seen := []arr.Unit{}, map[string]int{}
	for _, x := range scenes {
		if len(x.Date) != 10 {
			continue // nothing to file it under
		}
		year, _ := strconv.Atoi(x.Date[:4])
		day, _ := strconv.Atoi(x.Date[5:7] + x.Date[8:])
		studio := ""
		if x.Studio != nil {
			studio = x.Studio.Name
		}
		out = append(out, arr.Unit{
			Season: year, Number: day*100 + seen[x.Date], Title: x.Title, Released: x.Date, Overview: x.Details, Runtime: x.Duration / 60,
			Extra: map[string]string{"stash": x.ID, "performers": strings.Join(x.performers(), ", "), "studio": studio},
		})
		seen[x.Date]++
	}
	return out
}

func queries(t arr.Title, units []arr.Unit) []indexer.Query {
	var out []indexer.Query
	seen := map[string]bool{}
	for _, u := range units[max(0, len(units)-20):] {
		studio := t.Title
		if t.Extra["is"] == "performer" {
			studio = u.Extra["studio"]
		}
		if len(u.Released) != 10 || seen[studio+u.Released] {
			continue
		}
		seen[studio+u.Released] = true
		date := u.Released[2:4] + " " + u.Released[5:7] + " " + u.Released[8:]
		out = append(out, indexer.Query{Kind: "search", Term: strings.TrimSpace(studio + " " + date)})
	}
	return out
}

// match finds the scene a release holds by its date, and by title or performer
// when the studio released more than one that day.
func match(t arr.Title, units []arr.Unit, r release.Release) ([]arr.Unit, string) {
	if r.Date == "" {
		return nil, "It has no date"
	}
	var day []arr.Unit
	for _, u := range units {
		if u.Released == r.Date && (t.Extra["is"] != "performer" || key(u.Extra["studio"]) == key(r.Title)) {
			day = append(day, u)
		}
	}
	if len(day) <= 1 {
		return day, "No scene came out on that date"
	}
	raw := key(r.Raw)
	var hit []arr.Unit
	for _, u := range day {
		ok := u.Title != "" && strings.Contains(raw, key(u.Title))
		for _, p := range strings.Split(u.Extra["performers"], ", ") {
			ok = ok || p != "" && strings.Contains(raw, key(p))
		}
		if ok {
			hit = append(hit, u)
		}
	}
	if len(hit) != 1 {
		return nil, "More than one scene came out that day, and the name does not say which"
	}
	return hit, ""
}

// adopt links a scene that is already in the library. The engine gives no date
// for one, so go by the title.
func adopt(units []arr.Unit, it arr.Item) *arr.Unit {
	if it.Type != "scene" {
		return nil
	}
	for i := range units {
		if u := &units[i]; u.Title != "" && key(u.Title) == key(it.Title) {
			return u
		}
	}
	return nil
}
