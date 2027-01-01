// Package indexer searches Torznab and Newznab sources.
package indexer

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html/charset"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

// Protocol is how a release is downloaded.
type Protocol string

const (
	Torrent Protocol = "torrent"
	Usenet  Protocol = "usenet"
)

// Config is one source.
type Config struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Protocol   Protocol `json:"protocol"` // torrent for Torznab, usenet for Newznab
	URL        string   `json:"url"`      // up to and including /api
	APIKey     string   `json:"apiKey" secret:"1"`
	Categories []int    `json:"categories"` // empty means the usual ones
	Priority   int      `json:"priority"`   // 1 is tried first, 50 last
	Enabled    bool     `json:"enabled"`
	RSS        bool     `json:"rss"`    // check for new releases
	Search     bool     `json:"search"` // use for searches
	Proxy      string   `json:"proxy" secret:"1"`
	// QueryLimit and GrabLimit are per 24 hours. 0 means no limit.
	QueryLimit int      `json:"queryLimit"`
	GrabLimit  int      `json:"grabLimit"`
	MinSeeders int      `json:"minSeeders"`
	SeedRatio  float64  `json:"seedRatio"` // 0 leaves it to the download client
	SeedHours  int      `json:"seedHours"`
	Tags       []string `json:"tags"` // only for titles with one of these tags

	Kind   string `json:"kind"`              // Torznab, Feed or Archive
	Cookie string `json:"cookie" secret:"1"` // for a feed of a site with accounts
	Extra  string `json:"extra"`             // more to send with each search: a=1&b=2
	// Kinds are the library kinds it is used for. None means all it has.
	Kinds []string `json:"kinds"`
	// Freeleech leaves out what counts against a ratio.
	Freeleech bool `json:"freeleech"`
	// ClientID is the download program to use, or 0 for the first one.
	ClientID int64 `json:"clientId"`
	// PackRatio and PackHours are goals for whole seasons. 0 means the same as
	// for the rest.
	PackRatio float64 `json:"packRatio"`
	PackHours int     `json:"packHours"`
}

// Serves reports whether the source may have releases for a library kind with
// these categories. caps may be empty, when the source was not asked yet.
func (c Config) Serves(kind string, cats []int, caps Caps) bool {
	if len(c.Kinds) > 0 && !slices.Contains(c.Kinds, kind) {
		return false
	}
	if c.Kind == Feed {
		return true // it does not say what it has
	}
	same := func(id int) bool {
		return slices.ContainsFunc(cats, func(w int) bool {
			// A narrow category, such as anime, also needs its own place in the list.
			return id == w || id/1000 == w/1000 && (id%1000 == 0 || w%1000 == 0)
		})
	}
	if len(c.Categories) > 0 && !slices.ContainsFunc(c.Categories, func(id int) bool { return id >= 100000 || same(id) }) {
		return false
	}
	return len(caps.Categories) == 0 || slices.ContainsFunc(caps.Categories, func(x Category) bool { return same(x.ID) })
}

// Query is one search. Ids are used when the source supports them.
type Query struct {
	Kind       string // search, movie, tvsearch, music, book
	Term       string
	Year       int
	Season     *int
	Episode    string // a number, or MM/DD for a daily show
	IDs        map[string]string
	Extra      map[string]string // artist, album, author, title
	Categories []int
	Limit      int
	Offset     int
}

// Result is one release a source offers.
type Result struct {
	IndexerID   int64    `json:"indexerId"`
	Indexer     string   `json:"indexer"`
	Protocol    Protocol `json:"protocol"`
	GUID        string   `json:"guid"`
	Title       string   `json:"title"`
	Link        string   `json:"link"`    // where to download it. Holds secrets
	InfoURL     string   `json:"infoUrl"` // page about it
	Size        int64    `json:"size"`
	Published   int64    `json:"published"` // Unix milliseconds
	Categories  []int    `json:"categories"`
	Seeders     *int     `json:"seeders"`
	Peers       *int     `json:"peers"`
	Grabs       int      `json:"grabs"`
	InfoHash    string   `json:"infoHash"`
	Languages   []string `json:"languages"`
	Freeleech   bool     `json:"freeleech"`
	MinSeedTime int      `json:"minSeedTime"` // seconds
	MinRatio    float64  `json:"minRatio"`

	IDs map[string]string `json:"ids"`
}

// Caps is what a source supports.
type Caps struct {
	Modes      map[string][]string `json:"modes"` // tvsearch: q, season, ep, tvdbid
	Categories []Category          `json:"categories"`
	Limit      int                 `json:"limit"`
}

type Category struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// ErrLimit means the source says its daily limit is reached.
var ErrLimit = errors.New("the source says its request limit is reached")

func (c Config) address(params url.Values) (string, error) {
	u, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("the web address is not valid")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/api") && !strings.HasSuffix(u.Path, "/torznab") && !strings.Contains(u.Path, "/api/") {
		u.Path += "/api"
	}
	q := u.Query()
	more, err := url.ParseQuery(strings.TrimLeft(c.Extra, "?&"))
	if err != nil {
		return "", errors.New("the additional parameters are not valid. Write them as name=value&name=value")
	}
	for k, v := range more {
		q[k] = v
	}
	for k, v := range params {
		q[k] = v
	}
	if c.APIKey != "" {
		q.Set("apikey", c.APIKey)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c Config) get(ctx context.Context, params url.Values, out any) error {
	addr, err := c.address(params)
	if err != nil {
		return err
	}
	client, err := fetch.Client(c.Proxy, 60*time.Second)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", addr, nil)
	if err != nil {
		return errors.New("the web address is not valid")
	}
	raw, _, err := fetch.Do(client, req)
	if e := apiError(raw); e != nil {
		return e
	}
	if err != nil {
		if fetch.Status(err) == 429 {
			return ErrLimit
		}
		return err
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	d.CharsetReader = charset.NewReaderLabel
	d.Strict = false
	if err := d.Decode(out); err != nil {
		return errors.New("the answer is not a Torznab or Newznab feed. Check the address")
	}
	return nil
}

func apiError(raw []byte) error {
	head := raw[:min(len(raw), 600)]
	if !bytes.Contains(head, []byte("<error")) {
		return nil
	}
	var e struct {
		XMLName     xml.Name `xml:"error"`
		Code        string   `xml:"code,attr"`
		Description string   `xml:"description,attr"`
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	d.CharsetReader = charset.NewReaderLabel
	d.Strict = false
	if d.Decode(&e) != nil {
		return nil
	}
	switch e.Code {
	case "100", "101", "102":
		return errors.New("the API key was refused")
	case "429", "500", "501":
		return ErrLimit
	}
	if e.Description == "" {
		e.Description = "error " + e.Code
	}
	return fmt.Errorf("the source answered: %s", e.Description)
}

// Capabilities asks the source what it supports.
func (c Config) Capabilities(ctx context.Context) (Caps, error) {
	var x struct {
		Limits struct {
			Max     int `xml:"max,attr"`
			Default int `xml:"default,attr"`
		} `xml:"limits"`
		Searching struct {
			Modes []struct {
				XMLName   xml.Name
				Available string `xml:"available,attr"`
				Params    string `xml:"supportedParams,attr"`
			} `xml:",any"`
		} `xml:"searching"`
		Categories []struct {
			ID   int    `xml:"id,attr"`
			Name string `xml:"name,attr"`
			Subs []struct {
				ID   int    `xml:"id,attr"`
				Name string `xml:"name,attr"`
			} `xml:"subcat"`
		} `xml:"categories>category"`
	}
	switch c.Kind {
	case Feed:
		_, err := c.readFeed(ctx, Query{})
		return simple(), err
	case Archive:
		out := simple()
		for _, t := range archiveTypes {
			out.Categories = append(out.Categories, t.cat)
		}
		return out, nil
	}
	out := Caps{Modes: map[string][]string{}, Categories: []Category{}}
	if err := c.get(ctx, url.Values{"t": {"caps"}}, &x); err != nil {
		return out, err
	}
	names := map[string]string{"search": "search", "tv-search": "tvsearch", "movie-search": "movie", "music-search": "music", "audio-search": "music", "book-search": "book"}
	for _, m := range x.Searching.Modes {
		name := names[m.XMLName.Local]
		if name == "" || !strings.EqualFold(m.Available, "yes") {
			continue
		}
		params := []string{"q"}
		if m.Params != "" {
			params = strings.Split(strings.ReplaceAll(strings.ToLower(m.Params), " ", ""), ",")
		} else if name == "tvsearch" {
			params = []string{"q", "season", "ep"}
		}
		out.Modes[name] = params
	}
	for _, cat := range x.Categories {
		out.Categories = append(out.Categories, Category{cat.ID, cat.Name})
		for _, s := range cat.Subs {
			out.Categories = append(out.Categories, Category{s.ID, cat.Name + "/" + s.Name})
		}
	}
	out.Limit = max(x.Limits.Max, x.Limits.Default)
	if len(out.Modes) == 0 {
		return out, errors.New("the source does not offer any search")
	}
	return out, nil
}

type item struct {
	Title    string `xml:"title"`
	GUID     string `xml:"guid"`
	Link     string `xml:"link"`
	Comments string `xml:"comments"`
	PubDate  string `xml:"pubDate"`

	Description string `xml:"description"`
	Size        int64  `xml:"size"`
	Encl        struct {
		URL    string `xml:"url,attr"`
		Length int64  `xml:"length,attr"`
		Type   string `xml:"type,attr"`
	} `xml:"enclosure"`
	Categories []string `xml:"category"`
	Attrs      []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"attr"`
}

// Find asks the source for releases. With no term, ids or season it returns
// the newest ones.
func (c Config) Find(ctx context.Context, caps Caps, q Query) ([]Result, error) {
	out, err := c.look(ctx, caps, q)
	if c.Freeleech {
		out = slices.DeleteFunc(out, func(r Result) bool { return !r.Freeleech })
	}
	return out, err
}

func (c Config) look(ctx context.Context, caps Caps, q Query) ([]Result, error) {
	switch c.Kind {
	case Feed:
		p, _ := params(simple(), q) // the season becomes part of the words
		q.Term = p.Get("q")
		return c.readFeed(ctx, q)
	case Archive:
		return c.searchArchive(ctx, q)
	}
	p, ok := params(caps, q)
	if !ok {
		return nil, nil
	}
	cats := q.Categories
	if len(c.Categories) > 0 {
		// The owner's choice counts, but only within the kind of media wanted.
		var both []int
		for _, id := range c.Categories {
			if len(q.Categories) == 0 || id >= 100000 || slices.ContainsFunc(q.Categories, func(w int) bool { return w/1000 == id/1000 }) {
				both = append(both, id)
			}
		}
		if len(both) == 0 {
			return nil, nil
		}
		cats = both
	}
	if len(cats) > 0 {
		s := make([]string, len(cats))
		for i, id := range cats {
			s[i] = strconv.Itoa(id)
		}
		p.Set("cat", strings.Join(s, ","))
	}
	p.Set("extended", "1")
	limit := q.Limit
	if limit == 0 {
		limit = 100
	}
	if caps.Limit > 0 {
		limit = min(limit, caps.Limit)
	}
	p.Set("limit", strconv.Itoa(limit))
	if q.Offset > 0 {
		p.Set("offset", strconv.Itoa(q.Offset))
	}
	var feed struct {
		Items []item `xml:"channel>item"`
	}
	if err := c.get(ctx, p, &feed); err != nil {
		return nil, err
	}
	out := make([]Result, 0, len(feed.Items))
	for _, it := range feed.Items {
		if r, ok := c.result(it); ok {
			out = append(out, r)
		}
	}
	return out, nil
}

var idParams = []struct{ id, param string }{{"tmdb", "tmdbid"}, {"imdb", "imdbid"}, {"tvdb", "tvdbid"}, {"tvmaze", "tvmazeid"}, {"trakt", "traktid"}}

// params picks the best search the source supports. It reports false when the
// source cannot answer the question at all.
func params(caps Caps, q Query) (url.Values, bool) {
	p := url.Values{}
	have := caps.Modes[q.Kind]
	if len(have) == 0 {
		have = caps.Modes["search"]
		if len(have) == 0 {
			return nil, false
		}
		term := q.Term
		if q.Season != nil {
			if q.Episode != "" && !strings.Contains(q.Episode, "/") {
				term += fmt.Sprintf(" S%02dE%s", *q.Season, two(q.Episode))
			} else if q.Episode != "" {
				term += fmt.Sprintf(" %d %s", *q.Season, strings.ReplaceAll(q.Episode, "/", " "))
			} else {
				term += fmt.Sprintf(" S%02d", *q.Season)
			}
		} else if q.Year > 0 {
			term += " " + strconv.Itoa(q.Year)
		}
		p.Set("t", "search")
		if term != "" {
			p.Set("q", term)
		}
		return p, true
	}
	p.Set("t", q.Kind)
	byID := false
	for _, x := range idParams {
		if v := q.IDs[x.id]; v != "" && slices.Contains(have, x.param) {
			p.Set(x.param, strings.TrimPrefix(v, "tt"))
			byID = true
			if q.Kind == "movie" {
				break // some sources need every id they are given to match
			}
		}
	}
	if !byID && q.Term != "" {
		term := q.Term
		if q.Year > 0 {
			if slices.Contains(have, "year") {
				p.Set("year", strconv.Itoa(q.Year))
			} else if q.Kind != "tvsearch" {
				term += " " + strconv.Itoa(q.Year)
			}
		}
		p.Set("q", term)
	}
	for k, v := range q.Extra {
		if v != "" && slices.Contains(have, k) {
			p.Set(k, v)
			p.Del("q")
		}
	}
	if q.Season != nil {
		if !slices.Contains(have, "season") {
			q.Kind = ""
			return params(Caps{Modes: map[string][]string{"search": {"q"}}}, q)
		}
		p.Set("season", strconv.Itoa(*q.Season))
		if q.Episode != "" && slices.Contains(have, "ep") {
			p.Set("ep", q.Episode)
		}
	}
	return p, true
}

func two(s string) string {
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

func (c Config) result(it item) (Result, bool) {
	r := Result{IndexerID: c.ID, Indexer: c.Name, Protocol: c.Protocol, GUID: strings.TrimSpace(it.GUID), Title: strings.TrimSpace(it.Title), Size: it.Size,
		Categories: []int{}, Languages: []string{}, IDs: map[string]string{}, InfoURL: strings.TrimSpace(it.Comments)}
	r.Link = strings.TrimSpace(it.Encl.URL)
	if r.Link == "" {
		r.Link = strings.TrimSpace(it.Link)
	}
	if r.Size == 0 {
		r.Size = it.Encl.Length
	}
	if r.InfoURL == "" && strings.HasPrefix(r.GUID, "http") && r.GUID != r.Link {
		r.InfoURL = r.GUID
	}
	r.InfoURL, _, _ = strings.Cut(r.InfoURL, "#")
	r.Published = date(it.PubDate)
	for _, a := range it.Categories {
		if n, err := strconv.Atoi(a); err == nil {
			r.Categories = append(r.Categories, n)
		}
	}
	magnet := ""
	for _, a := range it.Attrs {
		v := strings.TrimSpace(a.Value)
		n, _ := strconv.Atoi(v)
		switch strings.ToLower(a.Name) {
		case "size":
			if s, err := strconv.ParseInt(v, 10, 64); err == nil && s > 0 {
				r.Size = s
			}
		case "category":
			if n > 0 && !slices.Contains(r.Categories, n) {
				r.Categories = append(r.Categories, n)
			}
		case "seeders":
			r.Seeders = &n
		case "peers":
			r.Peers = &n
		case "grabs":
			r.Grabs = n
		case "infohash":
			r.InfoHash = strings.ToLower(v)
		case "magneturl":
			magnet = v
		case "downloadvolumefactor":
			f, err := strconv.ParseFloat(v, 64)
			r.Freeleech = err == nil && f == 0
		case "minimumseedtime":
			r.MinSeedTime = n
		case "minimumratio":
			r.MinRatio, _ = strconv.ParseFloat(v, 64)
		case "usenetdate":
			if d := date(v); d > 0 {
				r.Published = d
			}
		case "language":
			r.Languages = append(r.Languages, v)
		case "tvdbid":
			r.IDs["tvdb"] = v
		case "tmdbid":
			r.IDs["tmdb"] = v
		case "imdb", "imdbid":
			if v != "" && strings.Trim(v, "0") != "" {
				r.IDs["imdb"] = "tt" + strings.TrimPrefix(v, "tt")
			}
		}
	}
	for k, v := range r.IDs {
		if v == "" || v == "0" {
			delete(r.IDs, k)
		}
	}
	if r.Link == "" {
		r.Link = magnet
	}
	if r.GUID == "" {
		r.GUID = r.Link
	}
	return r, r.Title != "" && r.Link != ""
}

func date(s string) int64 {
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC3339, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

// File is a downloaded torrent or NZB, or a magnet link.
type File struct {
	Magnet string
	Name   string
	Data   []byte
}

// Fetch downloads the torrent or NZB through the source's proxy.
func (c Config) Fetch(ctx context.Context, link string) (File, error) {
	if strings.HasPrefix(link, "magnet:") {
		return File{Magnet: link}, nil
	}
	client, err := fetch.Client(c.Proxy, 60*time.Second)
	if err != nil {
		return File{}, err
	}
	defer client.CloseIdleConnections()
	magnet := ""
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme == "magnet" {
			magnet = req.URL.String()
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil {
		return File{}, errors.New("the download address is not valid")
	}
	c.sign(req)
	raw, _, err := fetch.Do(client, req)
	if magnet != "" {
		return File{Magnet: magnet}, nil
	}
	if e := apiError(raw); e != nil {
		return File{}, e
	}
	if err != nil {
		return File{}, err
	}
	trimmed := bytes.TrimSpace(raw)
	switch {
	case bytes.HasPrefix(trimmed, []byte("magnet:")):
		return File{Magnet: string(trimmed)}, nil
	case c.Protocol == Torrent && !bytes.HasPrefix(trimmed, []byte("d")):
		return File{}, errors.New("the source did not return a torrent file. You may have to sign in to it again")
	case c.Protocol == Usenet && !bytes.Contains(trimmed[:min(len(trimmed), 2000)], []byte("<nzb")):
		return File{}, errors.New("the source did not return an NZB file")
	}
	return File{Data: raw}, nil
}
