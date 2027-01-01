package arr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// FindInput is a search for anything, followed or not.
type FindInput struct {
	Term       string  `json:"term"`       // empty shows what is new
	Kind       string  `json:"kind"`       // a library kind, or empty for everything
	Sources    []int64 `json:"sources"`    // none means all
	Categories []int   `json:"categories"` // none means those of the kind
}

// Hit is a release that was found.
type Hit struct {
	indexer.Result
	Key     string `json:"key"`
	Kind    string `json:"kind"` // the library kind it seems to be for
	Quality string `json:"quality"`
	// Set when it is for something that is followed.
	TitleID  int64    `json:"titleId"`
	Label    string   `json:"label"`
	Score    int      `json:"score"`
	Problems []string `json:"problems"` // why it would not be taken by itself
}

// Hits is the answer to a search for anything.
type Hits struct {
	Releases []Hit         `json:"releases"`
	Problems []SourceError `json:"problems"`
}

// FindGrab downloads something that was found.
type FindGrab struct {
	Key     string `json:"key"`
	Kind    string `json:"kind"` // where it goes: a library kind, or other
	Library int64  `json:"library"`
	Root    string `json:"root"`
	Paused  bool   `json:"paused"`
	// Follow takes it for the title it matches, so that it is renamed and sorted.
	Follow bool `json:"follow"`
}

func (s *Service) finderRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/arr/find", Access: httpx.Admin, Summary: "Search all sources for anything", Req: FindInput{}, Resp: Hits{}, Handle: s.handleFind},
		{Method: "POST", Path: "/api/arr/find/grab", Access: httpx.Admin, Summary: "Download something from the last search", Req: FindGrab{}, Handle: s.handleFindGrab},
	}
}

// shownKinds returns the kinds this account may know about.
func (s *Service) shownKinds(ctx context.Context) []Kind {
	return slices.DeleteFunc(slices.Clone(kinds), func(k Kind) bool { return !s.shows(ctx, k) })
}

// inKind reports whether a Newznab category belongs to a kind.
func inKind(k Kind, cat int) bool {
	return slices.ContainsFunc(k.Categories, func(w int) bool { return cat == w || w%1000 == 0 && cat/1000 == w/1000 })
}

func (s *Service) handleFind(w http.ResponseWriter, r *http.Request) error {
	var in FindInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	visible := s.shownKinds(ctx)
	// What an account may not see is neither searched nor shown.
	hidden := slices.DeleteFunc(slices.Clone(kinds), func(k Kind) bool { return s.shows(ctx, k) })
	q := indexer.Query{Kind: "search", Term: strings.TrimSpace(in.Term), Categories: in.Categories}
	var want Kind
	if in.Kind != "" {
		i := slices.IndexFunc(visible, func(k Kind) bool { return k.ID == in.Kind })
		if i < 0 {
			return httpx.BadRequest("Choose what to look for.")
		}
		if want = visible[i]; len(q.Categories) == 0 {
			q.Categories = want.Categories
		}
	}
	all, err := indexers.list(ctx, s.db)
	if err != nil {
		return err
	}
	var use []indexer.Config
	for _, c := range all {
		if !c.Enabled || len(in.Sources) > 0 && !slices.Contains(in.Sources, c.ID) {
			continue
		}
		if in.Kind != "" {
			st, err := s.indexerState(ctx, c.ID)
			if err != nil {
				return err
			}
			if !c.Serves(want.ID, want.Categories, st.caps) {
				continue
			}
		}
		use = append(use, c)
	}
	if len(use) == 0 {
		if in.Kind != "" {
			return httpx.BadRequest("None of your sources has %s. Add one under Settings, Sources.", strings.ToLower(want.Name))
		}
		return httpx.BadRequest("Add a source first, under Settings, Sources.")
	}
	found, bad := s.find(ctx, use, "search", []indexer.Query{q})
	if err := ctx.Err(); err != nil {
		return err
	}
	titles, err := s.titles(ctx, auth.From(ctx), `? = '' OR t.kind = ?`, in.Kind, in.Kind)
	if err != nil {
		return err
	}
	e, err := s.env(ctx)
	if err != nil {
		return err
	}
	rounds := map[int64]*round{}
	out := Hits{Releases: []Hit{}, Problems: bad}
	for _, x := range found {
		if slices.ContainsFunc(x.Categories, func(c int) bool {
			return slices.ContainsFunc(hidden, func(k Kind) bool { return inKind(k, c) })
		}) {
			continue
		}
		h := Hit{Problems: []string{}}
		for _, k := range visible {
			if in.Kind == k.ID || in.Kind == "" && slices.ContainsFunc(x.Categories, func(c int) bool { return inKind(k, c) }) {
				// Anime is also TV, and the narrower kind is the better guess.
				if h.Kind == "" || k.Categories[0]%1000 != 0 {
					h.Kind = k.ID
				}
			}
		}
		c := &Candidate{Result: x}
		if k, ok := kindOf(h.Kind); ok {
			rel := k.Parse(x.Title)
			if h.Quality = rel.Quality.Name; h.Quality == release.Unknown {
				h.Quality = ""
			}
			i := slices.IndexFunc(titles, func(t Title) bool { return t.Kind == h.Kind && t.isTitle(rel) })
			if i >= 0 {
				rd := rounds[titles[i].ID]
				if rd == nil {
					if rd, err = s.round(ctx, e, titles[i]); err != nil {
						return err
					}
					rd.manual = true
					rounds[titles[i].ID] = rd
				}
				if got := rd.judge(x); len(got.Units) > 0 {
					c = got
					h.TitleID, h.Label, h.Score = titles[i].ID, got.Label, got.Score
					for _, p := range got.Rejections {
						h.Problems = append(h.Problems, p.Text)
					}
				}
			}
		}
		h.Key = s.show(c).Key
		h.Result = x
		h.Link = ""
		out.Releases = append(out.Releases, h)
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleFindGrab(w http.ResponseWriter, r *http.Request) error {
	var in FindGrab
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	s.mu.Lock()
	c, ok := s.searches[in.Key]
	s.mu.Unlock()
	if !ok {
		return httpx.NotFound("That search is too old. Search again.")
	}
	var err error
	if in.Follow && c.TitleID != 0 {
		l, e := s.titles(ctx, auth.From(ctx), `t.id = ?`, c.TitleID)
		if e != nil {
			return e
		}
		if len(l) == 0 {
			return httpx.NotFound("That title is not on the list any more.")
		}
		_, err = s.grab(ctx, l[0], c, true)
	} else {
		err = s.fetchFound(ctx, c.Result, in)
	}
	if err != nil {
		var known *httpx.Error
		if errors.As(err, &known) {
			return err
		}
		return httpx.Unavailable("%s", sentence(err))
	}
	return httpx.NoContent(w)
}

// fetchFound downloads a release that is for nothing that is followed.
func (s *Service) fetchFound(ctx context.Context, res indexer.Result, in FindGrab) error {
	source, err := indexers.get(ctx, s.db, res.IndexerID)
	if err != nil {
		return missing(err, "source")
	}
	p := pasted{Pick: Pick{Indexer: source.Name, IndexerID: source.ID, InfoURL: res.InfoURL, Size: res.Size, Published: res.Published, Protocol: res.Protocol}, name: res.Title, paused: in.Paused, client: source.ClientID, ratio: max(source.SeedRatio, res.MinRatio), hours: max(source.SeedHours, (res.MinSeedTime+3599)/3600)}
	if err := s.direct(ctx, auth.From(ctx), &p, in.Kind, in.Library, in.Root); err != nil {
		return err
	}
	if err := s.ask(ctx, source, "grab", func(indexer.Caps) (n int, err error) {
		p.file, err = source.Fetch(ctx, res.Link)
		return 1, err
	}); err != nil {
		return fmt.Errorf("could not get it from %s: %w", source.Name, err)
	}
	return s.receive(ctx, p)
}
