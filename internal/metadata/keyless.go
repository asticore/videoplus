package metadata

// The sources that need no key: TVmaze for shows, and Wikidata with Wikipedia
// for movies.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/asticore/videoplus/internal/arr/meta"
)

// agent tells a service who is asking. Wikimedia refuses requests without one.
const agent = "VideoPlus/1.0 (self-hosted media server)"

// gaps is the least time between two requests to a free service.
var gaps = map[string]time.Duration{
	"www.wikidata.org":     time.Second,
	"wikipedia.org":        500 * time.Millisecond,
	"upload.wikimedia.org": 500 * time.Millisecond,
	"api.tvmaze.com":       550 * time.Millisecond, // 20 calls every 10 seconds
}

// polite names us and spaces out requests to the free services.
type polite struct {
	mu   sync.Mutex
	next map[string]time.Time
}

func (p *polite) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if strings.HasSuffix(host, ".wikipedia.org") {
		host = "wikipedia.org"
	}
	if gap := gaps[host]; gap > 0 {
		p.mu.Lock()
		at := time.Now()
		if p.next[host].After(at) {
			at = p.next[host]
		}
		p.next[host] = at.Add(gap)
		p.mu.Unlock()
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(time.Until(at)):
		}
	}
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", agent)
	return http.DefaultTransport.RoundTrip(r)
}

// strict marks a source whose results are not ordered well enough to take the
// first one with the right name.
type strict interface{ strict() }

// loose is a name without case, spaces, punctuation or a leading article. File
// names often lose a colon or an apostrophe.
func loose(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, normal(s))
}

// only returns the one result with the same name and the closest year, no more
// than one out. Two equally good results are no result. A movie needs a year.
func only(found []Candidate, tv bool, name string, year int) (Candidate, bool) {
	want := loose(name)
	if want == "" || year == 0 && !tv {
		return Candidate{}, false
	}
	var best Candidate
	gap, n := 2, 0
	for _, c := range found {
		if !slices.ContainsFunc(append([]string{c.Title, c.Original}, c.aliases...), func(s string) bool { return loose(s) == want }) {
			continue
		}
		d := 0
		if year > 0 {
			d = 2
			for _, y := range append([]int{c.Year}, c.years...) {
				if y > 0 {
					d = min(d, max(year-y, y-year))
				}
			}
		}
		switch {
		case d < gap:
			best, gap, n = c, d, 1
		case d == gap:
			n++
		}
	}
	return best, gap < 2 && n == 1
}

type tvmaze struct{ api meta.TVmaze }

func (t *tvmaze) name() string { return "tvmaze" }
func (t *tvmaze) strict()      {}

// TVmaze is English only, so the language is left as it says.
func asIs(s string) string { return s }

func mazeError(err error) error {
	if errors.Is(err, meta.ErrNoShow) {
		return errNotFound
	}
	return err
}

func (t *tvmaze) search(ctx context.Context, tv bool, title string, _ int) ([]Candidate, error) {
	if !tv {
		return nil, nil
	}
	found, err := t.api.Search(ctx, title, asIs)
	if err != nil {
		return nil, mazeError(err)
	}
	out := []Candidate{}
	for _, s := range found {
		out = append(out, Candidate{Provider: "tvmaze", ID: s.IDs["tvmaze"], Title: s.Title, Original: s.Title, Year: s.Year, Overview: s.Overview, Poster: s.Poster})
	}
	return out, nil
}

func (t *tvmaze) find(ctx context.Context, tv bool, imdb string) (string, error) {
	if !tv {
		return "", nil
	}
	return t.lookup(ctx, "imdb", imdb)
}

func (t *tvmaze) lookup(ctx context.Context, source, id string) (string, error) {
	ref, err := t.api.Find(ctx, source, id)
	if errors.Is(err, meta.ErrNoShow) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return ref, nil
}

func (t *tvmaze) details(ctx context.Context, _ bool, id string) (details, error) {
	s, _, err := t.api.Show(ctx, id, asIs)
	if err != nil {
		return details{}, mazeError(err)
	}
	d := details{Title: s.Title, Released: s.Released, Year: s.Year, Overview: s.Overview, Poster: s.Poster, Genres: s.Genres, External: s.IDs}
	if s.Network != "" {
		d.Studios = []string{s.Network}
	}
	return d, nil
}

func (t *tvmaze) episodes(ctx context.Context, id string, _ []int) (show, error) {
	out := show{posters: map[int]string{}}
	_, eps, err := t.api.Show(ctx, id, asIs)
	if err != nil {
		return out, mazeError(err)
	}
	for _, e := range eps {
		out.episodes = append(out.episodes, episode{Season: e.Season, Number: e.Number, Title: e.Title, Overview: e.Overview, Released: e.Released})
	}
	return out, nil
}

// wikidata finds movies in Wikidata and takes their description and poster from
// Wikipedia.
type wikidata struct {
	client *http.Client
	api    string // Wikidata's api.php
	wiki   string // Wikipedia's REST API, with {lang} for the language
	lang   string // such as en or de
	region string
}

func (w *wikidata) name() string { return "wikidata" }
func (w *wikidata) strict()      {}

// films are the kinds of thing that count as a movie: film, feature, animated
// (short and feature), anime, short, documentary, television and 3D films.
var films = []string{"Q11424", "Q24869", "Q202866", "Q29168811", "Q17517379", "Q20650540", "Q24862", "Q93204", "Q506240", "Q229390"}

func isQID(s string) bool { return len(s) > 1 && s[0] == 'Q' && digits(s[1:]) }

func (w *wikidata) get(ctx context.Context, address string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return err
	}
	err = call(ctx, w.client, req, out)
	if errors.Is(err, errKey) { // there is no key to be wrong
		return fmt.Errorf("%s refused the request", req.URL.Host)
	}
	return err
}

// apiError is how Wikidata reports a problem in an answer that says 200.
type apiError struct {
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func (e apiError) err() error {
	switch {
	case e.Error == nil:
		return nil
	case e.Error.Code == "no-such-entity":
		return errNotFound
	case e.Error.Code == "maxlag" || e.Error.Code == "ratelimited" || e.Error.Code == "cirrussearch-too-busy-error":
		return errBusy
	}
	return fmt.Errorf("Wikidata answered %q", e.Error.Code)
}

type text struct {
	Value string `json:"value"`
}

type claim struct {
	Rank     string `json:"rank"`
	Mainsnak struct {
		Datavalue struct {
			Value any `json:"value"`
		} `json:"datavalue"`
	} `json:"mainsnak"`
}

type entity struct {
	ID           string             `json:"id"`
	Labels       map[string]text    `json:"labels"`
	Descriptions map[string]text    `json:"descriptions"`
	Aliases      map[string][]text  `json:"aliases"`
	Claims       map[string][]claim `json:"claims"`
	Sitelinks    map[string]struct {
		Title string `json:"title"`
	} `json:"sitelinks"`
}

func (e entity) values(property string) []any {
	var out []any
	for _, c := range e.Claims[property] {
		if v := c.Mainsnak.Datavalue.Value; v != nil && c.Rank != "deprecated" {
			out = append(out, v)
		}
	}
	return out
}

func (e entity) strings(property string) []string {
	var out []string
	for _, v := range e.values(property) {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// items returns the ids of the entities a property points at.
func (e entity) items(property string) []string {
	var out []string
	for _, v := range e.values(property) {
		if m, ok := v.(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				out = append(out, id)
			}
		}
	}
	return out
}

// dates returns the publication dates, earliest first. A date known only to
// the year ends in -00-00.
func (e entity) dates() []string {
	var out []string
	for _, v := range e.values("P577") {
		m, _ := v.(map[string]any)
		s, _ := m["time"].(string)
		if s = strings.TrimPrefix(s, "+"); len(s) >= 10 && yearOf(s) > 0 {
			out = append(out, s[:10])
		}
	}
	slices.Sort(out)
	return out
}

func (w *wikidata) pick(m map[string]text) string {
	// "mul" holds a name that is the same in every language.
	for _, lang := range []string{w.lang, "en", "mul"} {
		if v := m[lang].Value; v != "" {
			return v
		}
	}
	return ""
}

func (w *wikidata) entities(ctx context.Context, ids []string, props string) (map[string]entity, error) {
	q := url.Values{"action": {"wbgetentities"}, "format": {"json"}, "ids": {strings.Join(ids, "|")},
		"props": {props}, "languages": {w.lang + "|en|mul"}}
	var res struct {
		apiError
		Entities map[string]entity `json:"entities"`
	}
	if err := w.get(ctx, w.api+"?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	return res.Entities, res.err()
}

func (w *wikidata) query(ctx context.Context, search string) ([]string, error) {
	q := url.Values{"action": {"query"}, "format": {"json"}, "list": {"search"}, "srsearch": {search}, "srlimit": {"20"}}
	var res struct {
		apiError
		Query struct {
			Search []struct {
				Title string `json:"title"`
			} `json:"search"`
		} `json:"query"`
	}
	if err := w.get(ctx, w.api+"?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range res.Query.Search {
		if isQID(r.Title) {
			out = append(out, r.Title)
		}
	}
	return out, res.err()
}

// names finds items by their name alone. It is a different service from the
// full search, so it still answers when that one is too busy.
func (w *wikidata) names(ctx context.Context, title string) ([]string, error) {
	q := url.Values{"action": {"wbsearchentities"}, "format": {"json"}, "type": {"item"}, "language": {w.lang}, "uselang": {w.lang}, "search": {title}, "limit": {"20"}}
	var res struct {
		apiError
		Search []struct {
			ID string `json:"id"`
		} `json:"search"`
	}
	if err := w.get(ctx, w.api+"?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range res.Search {
		if isQID(r.ID) {
			out = append(out, r.ID)
		}
	}
	return out, res.err()
}

// film reports whether an item is one of the kinds in films.
func (e entity) film() bool {
	for _, v := range e.values("P31") {
		if m, ok := v.(map[string]any); ok {
			if id, _ := m["id"].(string); slices.Contains(films, id) {
				return true
			}
		}
	}
	return false
}

// words drops what the search would read as an instruction.
func words(title string) string {
	var out []string
	for _, f := range strings.Fields(strings.NewReplacer(`"`, " ", ":", " ", "!", " ", "?", " ", "*", " ", "~", " ", `\`, " ").Replace(title)) {
		if f = strings.TrimLeft(f, "-"); f != "" {
			out = append(out, f)
		}
	}
	return strings.Join(out, " ")
}

func (w *wikidata) search(ctx context.Context, tv bool, title string, year int) ([]Candidate, error) {
	text := words(title)
	if tv || text == "" {
		return nil, nil
	}
	ids, err := w.query(ctx, text+" haswbstatement:P31="+strings.Join(films, "|P31="))
	byName := errors.Is(err, errBusy)
	if byName {
		ids, err = w.names(ctx, text)
	}
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	found, err := w.entities(ctx, ids, "labels|aliases|descriptions|claims")
	if err != nil {
		return nil, err
	}
	out := []Candidate{}
	for _, id := range ids {
		e, ok := found[id]
		if !ok || byName && !e.film() { // the search by name finds people and places too
			continue
		}
		c := Candidate{Provider: "wikidata", ID: id, Title: w.pick(e.Labels), Original: cmp.Or(e.Labels["en"].Value, e.Labels["mul"].Value), Overview: w.pick(e.Descriptions)}
		for _, list := range e.Aliases {
			for _, a := range list {
				c.aliases = append(c.aliases, a.Value)
			}
		}
		for _, v := range e.values("P1476") { // the title it was released under
			if m, ok := v.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					c.aliases = append(c.aliases, s)
				}
			}
		}
		// Later dates are mostly re-releases, which must not match a remake.
		for _, d := range e.dates() {
			if c.Year == 0 {
				c.Year = yearOf(d)
			}
			if yearOf(d) <= c.Year+2 {
				c.years = append(c.years, yearOf(d))
			}
		}
		out = append(out, c)
	}
	if year > 0 { // nearest first, for a person choosing
		slices.SortStableFunc(out, func(a, b Candidate) int { return max(a.Year-year, year-a.Year) - max(b.Year-year, year-b.Year) })
	}
	return out, nil
}

func (w *wikidata) find(ctx context.Context, tv bool, imdb string) (string, error) {
	if tv || !strings.HasPrefix(imdb, "tt") || !digits(imdb[2:]) {
		return "", nil
	}
	ids, err := w.query(ctx, "haswbstatement:P345="+imdb)
	if err != nil || len(ids) != 1 {
		return "", err
	}
	return ids[0], nil
}

func (w *wikidata) details(ctx context.Context, _ bool, id string) (details, error) {
	found, err := w.entities(ctx, []string{id}, "labels|claims|sitelinks")
	if err != nil {
		return details{}, err
	}
	e, ok := found[id]
	if !ok || e.Claims == nil {
		return details{}, errNotFound
	}
	d := details{Title: w.pick(e.Labels), External: map[string]string{"wikidata": id}}
	if dates := e.dates(); len(dates) > 0 {
		d.Year = yearOf(dates[0])
		if !strings.Contains(dates[0], "-00") {
			d.Released = dates[0]
		}
	}
	for source, property := range map[string]string{"imdb": "P345", "tmdb": "P4947"} {
		if v := e.strings(property); len(v) > 0 {
			d.External[source] = v[0]
		}
	}

	// Genres, people and companies are entities, so their names take one more call.
	genres, studios := e.items("P136"), e.items("P272")
	directors, cast, rating := e.items("P57"), e.items("P161"), []string(nil)
	if w.region == "US" {
		rating = e.items("P1657")
	}
	genres, studios, directors = first(genres, 8), first(studios, 6), first(directors, 4)
	cast, rating = first(cast, 20), first(rating, 1)
	if ids := slices.Concat(genres, studios, directors, cast, rating); len(ids) > 0 {
		names, err := w.entities(ctx, ids, "labels")
		if err != nil {
			return details{}, err
		}
		label := func(id string) string { return w.pick(names[id].Labels) }
		for _, g := range genres {
			if n := genre(label(g)); n != "" && !slices.Contains(d.Genres, n) {
				d.Genres = append(d.Genres, n)
			}
		}
		for _, s := range studios {
			if n := label(s); n != "" {
				d.Studios = append(d.Studios, n)
			}
		}
		for _, p := range directors {
			d.People = append(d.People, person{label(p), "director", ""})
		}
		for _, p := range cast {
			d.People = append(d.People, person{label(p), "actor", ""})
		}
		for _, r := range rating {
			d.Rating = label(r)
		}
	}

	lang := w.lang
	page := e.Sitelinks[lang+"wiki"].Title
	if page == "" {
		lang, page = "en", e.Sitelinks["enwiki"].Title
	}
	if page == "" {
		return d, nil
	}
	var summary struct {
		Extract string `json:"extract"`
		Thumb   struct {
			Source string `json:"source"`
		} `json:"thumbnail"`
		Original struct {
			Source string `json:"source"`
			Width  int    `json:"width"`
		} `json:"originalimage"`
	}
	err = w.get(ctx, strings.ReplaceAll(w.wiki, "{lang}", lang)+"/page/summary/"+url.PathEscape(strings.ReplaceAll(page, " ", "_")), &summary)
	if err != nil && !errors.Is(err, errNotFound) {
		return details{}, err
	}
	d.Overview, d.Poster = summary.Extract, summary.Thumb.Source
	if summary.Original.Source != "" && summary.Original.Width <= 2000 {
		d.Poster = summary.Original.Source
	}
	return d, nil
}

func (w *wikidata) episodes(context.Context, string, []int) (show, error) {
	return show{posters: map[int]string{}}, nil
}

func first(s []string, n int) []string { return s[:min(len(s), n)] }

// genre turns "science fiction film" into "Science fiction".
func genre(label string) string {
	label = strings.TrimSpace(strings.TrimSuffix(label, " film"))
	if label == "" {
		return ""
	}
	return strings.ToUpper(label[:1]) + label[1:]
}

// language is the first part of a language such as en-GB.
func language(tag string) string {
	code, _, _ := strings.Cut(tag, "-")
	code = strings.ToLower(code)
	if len(code) < 2 || len(code) > 3 || strings.Trim(code, "abcdefghijklmnopqrstuvwxyz") != "" {
		return "en"
	}
	return code
}

// retryAfterHeader is how long a service asked us to wait, at least attempt's
// own share of backoff.
func retryAfterHeader(res *http.Response, attempt int) time.Duration {
	wait, _ := strconv.Atoi(res.Header.Get("Retry-After"))
	return min(max(time.Duration(wait)*backoff, backoff<<attempt), 60*backoff)
}
