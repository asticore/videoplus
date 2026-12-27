package books

// Finding and monitoring books (B-04). The download engine in internal/arr does
// the searching, downloading and renaming. This file teaches it about books.
// A followed title is an author or a series, and its units are their books.

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
)

// The sources, replaced in tests. There are several so that one breaking, as
// Readarr's did, does not end the feature.
var (
	openLibrary = "https://openlibrary.org"
	googleBooks = "https://www.googleapis.com/books/v1"
	wikidata    = "https://query.wikidata.org/sparql"
	web         = &http.Client{Timeout: 30 * time.Second}
	// googleKey is optional. Without one Google allows very little.
	googleKey atomic.Pointer[func(context.Context) string]
)

// The first step of each list is for formats the readers cannot open. New
// profiles leave the first step refused.
var (
	bookQualities  = qualities("Unreadable", release.Unknown, "PDF", "CBR", "CBZ", "EPUB")
	audioQualities = qualities("Unreadable", release.Unknown, "MP3", "OGG", "OPUS", "FLAC", "M4A", "M4B")
)

func qualities(names ...string) []release.Quality {
	out := make([]release.Quality, len(names))
	for i, n := range names {
		out[i] = release.Quality{Name: n}
	}
	return out
}

func init() {
	text := followKind("books", "Books", "book", []int{7000}, bookQualities, bookTypes)
	text.Verb, text.Read = "read", readBook
	text.Naming = arr.Naming{Folder: "{Title}", File: "{Title} - {Unit Title}"}
	arr.RegisterKind(text)

	// An audiobook can be a folder of tracks, which keep their names.
	audio := followKind("audiobooks", "Audiobooks", "audiobook", []int{3030}, audioQualities, audioTypes)
	audio.Verb, audio.Read, audio.Many = "play", readAudio, true
	audio.FileTokens = map[string]any{"part": "01"}
	audio.Naming = arr.Naming{Folder: "{Title}", Season: "{Unit Title}", File: "{Part}"}
	arr.RegisterKind(audio)
}

func followKind(id, name, one string, categories []int, q []release.Quality, extensions []string) arr.Kind {
	parse := func(raw string) release.Release { return parseBook(raw, q) }
	return arr.Kind{
		ID: id, Name: name, One: "author or series", Unit: one,
		Categories: categories, Qualities: q, Extensions: extensions,
		Parse: parse, ParseFile: parse,
		Lookup: lookup, Fetch: fetch, Queries: queries, Match: match,
		Adopt: adopt, ByName: true, By: owner,
	}
}

func extQuality(file string) string {
	return strings.ToUpper(strings.TrimPrefix(path.Ext(filepath.ToSlash(file)), "."))
}

// readBook checks that a downloaded book opens, which FFmpeg can't tell.
func readBook(_ context.Context, _ *arr.Service, full string) (arr.Look, error) {
	look := arr.Look{Quality: extQuality(full)}
	if look.Quality != "EPUB" && look.Quality != "CBZ" {
		return look, nil
	}
	z, err := zip.OpenReader(full)
	if err != nil {
		return look, err
	}
	defer z.Close()
	a := archive{Reader: &z.Reader}
	if look.Quality == "EPUB" {
		_, err = readEPUB(a)
	} else if len(pageNames(zipNames(a))) == 0 {
		err = errors.New("there are no pictures in it")
	}
	return look, err
}

func readAudio(ctx context.Context, s *arr.Service, full string) (arr.Look, error) {
	// Discs often repeat track names, so the disc is part of the name.
	part := release.Base(filepath.ToSlash(full))
	if dir := filepath.Base(filepath.Dir(full)); discFolder.MatchString(dir) {
		part = dir + " " + part
	}
	look := arr.Look{Quality: extQuality(full), Tokens: map[string]any{"part": part}}
	if s == nil {
		return look, nil
	}
	if _, err := s.Probe(ctx, full); err != nil && !errors.Is(err, media.ErrNoFFmpeg) {
		return look, err
	}
	return look, nil
}

// adopt finds the followed book that a book in the library is.
func adopt(units []arr.Unit, item arr.Item) *arr.Unit {
	i := slices.IndexFunc(units, func(u arr.Unit) bool { return release.Key(u.Title) == release.Key(item.Title) })
	if i < 0 {
		return nil
	}
	return &units[i]
}

// nameKey is the same for "Herbert, Frank" and "Frank Herbert".
func nameKey(name string) string {
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	slices.Sort(words)
	return strings.Join(words, " ")
}

// owner says which followed title a library book belongs under: its author,
// or a followed series that lists it by that author.
func owner(ctx context.Context, q db.Querier, item int64) (string, error) {
	var by, title string
	err := q.QueryRowContext(ctx, `SELECT m.author, i.title FROM books_meta m JOIN items i ON i.id = m.item_id WHERE i.id = ?`, item).Scan(&by, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	rows, err := q.QueryContext(ctx, `SELECT t.title, u.title, coalesce(json_extract(u.extra, '$.author'), '') FROM arr_titles t
		JOIN arr_title_ids d ON d.title_id = t.id AND d.source = 'wikidata' JOIN arr_units u ON u.title_id = t.id
		WHERE t.kind IN ('books', 'audiobooks')`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var series, book, writer string
		if err := rows.Scan(&series, &book, &writer); err != nil {
			return "", err
		}
		if release.Key(book) == release.Key(title) && nameKey(writer) == nameKey(by) {
			return series, nil
		}
	}
	return by, rows.Err()
}

func getJSON(ctx context.Context, address string, query url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", address+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "VideoPlus (media server)")
	res, err := web.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // the address may hold a key
		}
		return fmt.Errorf("%s: %w", req.URL.Host, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", req.URL.Host, res.StatusCode)
	}
	return json.NewDecoder(http.MaxBytesReader(nil, res.Body, 16<<20)).Decode(out)
}

func author(name, source, id, about string) arr.Info {
	return arr.Info{Title: name, IDs: map[string]string{source: id}, Overview: about, Status: "continuing", Series: "standard", Aliases: []string{}, Genres: []string{}, Extra: map[string]string{}}
}

// lookup asks every source. It fails only when none of them found anything and
// one of them failed. "series: name" looks for series only.
func lookup(ctx context.Context, _ *arr.Service, term string) ([]arr.Info, error) {
	term = strings.TrimSpace(term)
	name, seriesOnly := strings.CutPrefix(term, "series:")
	name = strings.TrimSpace(name)
	if name == "" {
		return []arr.Info{}, nil
	}
	out := []arr.Info{}
	var failed []error
	if !seriesOnly {
		var a struct {
			Docs []struct {
				Key     string `json:"key"`
				Name    string `json:"name"`
				TopWork string `json:"top_work"`
				Works   int    `json:"work_count"`
			} `json:"docs"`
		}
		if err := getJSON(ctx, openLibrary+"/search/authors.json", url.Values{"q": {name}, "limit": {"8"}}, &a); err != nil {
			failed = append(failed, err)
		}
		for _, d := range a.Docs {
			out = append(out, author(d.Name, "openlibrary", d.Key, fmt.Sprintf("Author on Open Library, %d works, such as %s", d.Works, d.TopWork)))
		}
		volumes, err := google(ctx, name, 0)
		if err != nil {
			failed = append(failed, err)
		}
		seen := map[string]bool{}
		for _, v := range volumes {
			for _, n := range v.Authors {
				if key := release.Key(n); !seen[key] && strings.Contains(key, release.Key(name)) {
					seen[key] = true
					out = append(out, author(n, "googlebooks", n, "Author on Google Books"))
				}
			}
		}
	}
	series, err := findSeries(ctx, name)
	if err != nil {
		failed = append(failed, err)
	}
	out = append(out, series...)
	if len(out) == 0 && len(failed) > 0 {
		return nil, httpx.Unavailable("Could not search for books: %v.", errors.Join(failed...))
	}
	return out, nil
}

type volume struct {
	Title    string   `json:"title"`
	Authors  []string `json:"authors"`
	Date     string   `json:"publishedDate"`
	Overview string   `json:"description"`
}

func google(ctx context.Context, name string, start int) ([]volume, error) {
	q := url.Values{"q": {`inauthor:"` + strings.ReplaceAll(name, `"`, "") + `"`}, "maxResults": {"40"}, "startIndex": {strconv.Itoa(start)}, "printType": {"books"}, "langRestrict": {"en"}}
	if f := googleKey.Load(); f != nil {
		if key := (*f)(ctx); key != "" {
			q.Set("key", key)
		}
	}
	var a struct {
		Items []struct {
			Info volume `json:"volumeInfo"`
		} `json:"items"`
	}
	err := getJSON(ctx, googleBooks+"/volumes", q, &a)
	out := make([]volume, len(a.Items))
	for i, it := range a.Items {
		out[i] = it.Info
	}
	return out, err
}

var qid = regexp.MustCompile(`^Q\d+$`)

type binding map[string]struct {
	Value string `json:"value"`
}

func sparql(ctx context.Context, query string) ([]binding, error) {
	var a struct {
		Results struct {
			Bindings []binding `json:"bindings"`
		} `json:"results"`
	}
	err := getJSON(ctx, wikidata, url.Values{"query": {query}, "format": {"json"}}, &a)
	return a.Results.Bindings, err
}

func findSeries(ctx context.Context, name string) ([]arr.Info, error) {
	quoted, err := json.Marshal(name) // a JSON string is a valid SPARQL string
	if err != nil {
		return nil, err
	}
	rows, err := sparql(ctx, `SELECT DISTINCT ?s ?sLabel WHERE {
  SERVICE wikibase:mwapi { bd:serviceParam wikibase:api "EntitySearch"; wikibase:endpoint "www.wikidata.org"; mwapi:search `+string(quoted)+`; mwapi:language "en". ?s wikibase:apiOutputItem mwapi:item. }
  FILTER EXISTS { ?w wdt:P179 ?s; wdt:P50 [] }
  SERVICE wikibase:label { bd:serviceParam wikibase:language "en". }
} LIMIT 8`)
	var out []arr.Info
	for _, r := range rows {
		id := r["s"].Value[strings.LastIndex(r["s"].Value, "/")+1:]
		if qid.MatchString(id) {
			out = append(out, author(r["sLabel"].Value, "wikidata", id, "Series on Wikidata"))
		}
	}
	return out, err
}

// books collects one unit per book, however many editions a source lists.
type bookList struct {
	units []arr.Unit
	seen  map[string]int
}

// add keeps a book's number the same between refreshes by making it from the
// title. The engine follows new units only when their season is above 0.
func (l *bookList) add(title, released, by, overview string) {
	key := release.Key(title)
	if key == "" {
		return
	}
	if i, ok := l.seen[key]; ok {
		if u := &l.units[i]; released != "" && (u.Released == "" || released < u.Released) {
			u.Released = released
		}
		return
	}
	h := fnv.New32a()
	h.Write([]byte(key))
	l.seen[key] = len(l.units)
	l.units = append(l.units, arr.Unit{Season: 1, Number: int(h.Sum32() >> 1), Title: title, Released: released, Overview: overview, Monitored: true, Extra: map[string]string{"author": by}})
}

// day fills a year or month out to a date.
func day(s string) string {
	s, _, _ = strings.Cut(s, "T")
	switch len(s) {
	case 4:
		s += "-01-01"
	case 7:
		s += "-01"
	}
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return ""
	}
	return s
}

func fetch(ctx context.Context, _ *arr.Service, ids map[string]string) (arr.Info, []arr.Unit, error) {
	l := &bookList{seen: map[string]int{}}
	var info arr.Info
	switch {
	case ids["openlibrary"] != "":
		id := strings.TrimPrefix(ids["openlibrary"], "/authors/")
		var who struct {
			Name string `json:"name"`
		}
		if err := getJSON(ctx, openLibrary+"/authors/"+url.PathEscape(id)+".json", url.Values{}, &who); err != nil {
			return info, nil, err
		}
		var a struct {
			Docs []struct {
				Title string `json:"title"`
				Year  int    `json:"first_publish_year"`
			} `json:"docs"`
		}
		if err := getJSON(ctx, openLibrary+"/search.json", url.Values{"author_key": {id}, "fields": {"title,first_publish_year"}, "limit": {"500"}}, &a); err != nil {
			return info, nil, err
		}
		info = author(who.Name, "openlibrary", ids["openlibrary"], "")
		for _, d := range a.Docs {
			l.add(d.Title, day(strconv.Itoa(d.Year)), who.Name, "")
		}
	case ids["googlebooks"] != "":
		name := ids["googlebooks"]
		info = author(name, "googlebooks", name, "")
		for start := 0; start < 200; start += 40 {
			list, err := google(ctx, name, start)
			if err != nil {
				return info, nil, err
			}
			for _, v := range list {
				if slices.ContainsFunc(v.Authors, func(a string) bool { return release.Key(a) == release.Key(name) }) {
					l.add(v.Title, day(v.Date), name, v.Overview)
				}
			}
			if len(list) < 40 {
				break
			}
		}
	case qid.MatchString(ids["wikidata"]):
		id := ids["wikidata"]
		rows, err := sparql(ctx, `SELECT ?sLabel ?wLabel ?date ?aLabel WHERE {
  VALUES ?s { wd:`+id+` } ?w wdt:P179 ?s; wdt:P50 ?a. OPTIONAL { ?w wdt:P577 ?date }
  SERVICE wikibase:label { bd:serviceParam wikibase:language "en". }
} LIMIT 1000`)
		if err != nil {
			return info, nil, err
		}
		if len(rows) == 0 {
			return info, nil, httpx.NotFound("That series has no books on Wikidata.")
		}
		info = author(rows[0]["sLabel"].Value, "wikidata", id, "")
		for _, r := range rows {
			title, by := r["wLabel"].Value, r["aLabel"].Value
			if qid.MatchString(title) { // no English name
				continue
			}
			l.add(title, day(r["date"].Value), by, "")
			// Releases name the author more often than the series.
			if !slices.Contains(info.Aliases, by) {
				info.Aliases = append(info.Aliases, by)
			}
		}
	default:
		return info, nil, httpx.BadRequest("Choose an author or series from the search.")
	}
	if len(l.units) == 0 {
		return info, nil, httpx.NotFound("No books were found for %s.", info.Title)
	}
	return info, l.units, nil
}

func queries(t arr.Title, units []arr.Unit) []indexer.Query {
	var out []indexer.Query
	for _, u := range units[:min(len(units), 10)] {
		by := u.Extra["author"]
		if by == "" {
			by = t.Title
		}
		out = append(out, indexer.Query{Kind: "book", Term: by + " " + u.Title, Extra: map[string]string{"author": by, "title": u.Title}})
	}
	return out
}

var (
	noise     = regexp.MustCompile(`(?i)\b(epub|pdf|cbz|cbr|mobi|azw3?|djvu|mp3|m4a|m4b|flac|aac|retail|ebook|e-book|audiobook|audio book|unabridged|abridged|english|eng|narrated by .*|read by .*|\d{2,3} ?kbps|(19|20)\d\d)\b`)
	group     = regexp.MustCompile(`-[A-Za-z0-9]{2,12}$`)
	splitter  = regexp.MustCompile(`\s[-–—]\s|[\[\](){}]`)
	formatTag = regexp.MustCompile(`(?i)\b(epub|pdf|cbz|cbr|mobi|azw3?|djvu|mp3|m4a|m4b|flac)\b`)
)

// segments splits a release name into the parts that could be an author, a
// series or a title, without format words and the like.
func segments(raw string) []string {
	if !strings.Contains(raw, " ") { // a scene name: Author.Title.2001.EPUB-GRP
		raw = strings.NewReplacer(".", " ", "_", " ").Replace(group.ReplaceAllString(raw, ""))
	}
	var out []string
	for _, s := range splitter.Split(raw, -1) {
		if s = strings.Join(strings.Fields(noise.ReplaceAllString(s, " ")), " "); release.Key(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// parseBook reads what a release name says. The engine checks that one of
// Titles is the followed author or series, so every run of words is offered.
func parseBook(raw string, q []release.Quality) release.Release {
	r := release.Release{Raw: raw, Revision: 1, Quality: release.Quality{Name: release.Unknown}}
	parts := segments(raw)
	r.Title = strings.Join(parts, " - ")
	for _, p := range parts {
		words := strings.Fields(p)
		for i := range words {
			for j := i + 1; j <= min(len(words), i+6); j++ {
				r.Titles = append(r.Titles, strings.Join(words[i:j], " "))
			}
		}
	}
	// The best readable format named. A name with only others is unreadable.
	best := -1
	for _, tag := range formatTag.FindAllString(raw, -1) {
		i := slices.IndexFunc(q, func(x release.Quality) bool { return strings.EqualFold(x.Name, tag) })
		best = max(best, max(i, 0))
	}
	if best >= 0 {
		r.Quality = q[best]
	}
	return r
}

// match finds the book a release holds: a part of its name has to be the book's
// title, alone or next to the author's name. "Dune" is not "Dune Messiah".
func match(t arr.Title, units []arr.Unit, r release.Release) ([]arr.Unit, string) {
	parts := segments(r.Raw)
	found := -1
	for i, u := range units {
		title, by := release.Key(u.Title), release.Key(u.Extra["author"])
		is := func(p string) bool {
			k := release.Key(p)
			return k == title || by != "" && (k == by+title || k == title+by)
		}
		if slices.ContainsFunc(parts, is) && (found < 0 || len(title) > len(release.Key(units[found].Title))) {
			found = i
		}
	}
	if found < 0 {
		return nil, "It is not one of the followed books"
	}
	return units[found : found+1], ""
}
