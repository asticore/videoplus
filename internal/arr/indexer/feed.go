package indexer

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html/charset"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

// The kinds of source.
const (
	Torznab = ""        // Torznab or Newznab
	Feed    = "feed"    // a plain RSS or Atom feed with torrents or NZB files
	Archive = "archive" // the Internet Archive, which needs no account
)

// ArchiveURL is where the Internet Archive is.
const ArchiveURL = "https://archive.org"

// simple is what a source supports that only searches for words.
func simple(cats ...Category) Caps {
	return Caps{Modes: map[string][]string{"search": {"q"}}, Categories: append([]Category{}, cats...)}
}

var feedSize = regexp.MustCompile(`(?i)([\d.,]+)\s*([KMGT])i?B`)

// readFeed returns what a feed lists now, newest first as the source gives it.
// A feed can't search, so the releases are compared with the words instead.
func (c Config) readFeed(ctx context.Context, q Query) ([]Result, error) {
	if q.Offset > 0 {
		return nil, nil
	}
	client, err := fetch.Client(c.Proxy, 60*time.Second)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSpace(c.URL), nil)
	if err != nil || req.URL.Host == "" {
		return nil, errors.New("the web address is not valid")
	}
	c.sign(req)
	raw, _, err := fetch.Do(client, req)
	if err != nil {
		return nil, err
	}
	var feed struct {
		Items   []item `xml:"channel>item"`
		Entries []struct {
			Title string `xml:"title"`
			ID    string `xml:"id"`
			Date  string `xml:"updated"`
			Links []struct {
				Rel  string `xml:"rel,attr"`
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	d.CharsetReader = charset.NewReaderLabel
	d.Strict = false
	if err := d.Decode(&feed); err != nil {
		return nil, errors.New("the answer is not an RSS feed. Check the address")
	}
	for _, e := range feed.Entries {
		it := item{Title: e.Title, GUID: e.ID, PubDate: e.Date}
		for _, l := range e.Links {
			if l.Rel == "enclosure" || it.Link == "" {
				it.Link = l.Href
			}
		}
		feed.Items = append(feed.Items, it)
	}
	words := strings.Fields(strings.ToLower(plain(q.Term)))
	out := []Result{}
	for _, it := range feed.Items {
		r, ok := c.result(it)
		if !ok {
			continue
		}
		if link, err := req.URL.Parse(r.Link); err == nil {
			r.Link = link.String() // some feeds leave out the host
		}
		if r.Size == 0 {
			r.Size = sizeIn(it.Description)
		}
		name := " " + strings.ToLower(plain(r.Title)) + " "
		for _, w := range words {
			ok = ok && strings.Contains(name, " "+w+" ")
		}
		if ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// sign adds the cookie of a site that wants a person to be signed in.
func (c Config) sign(req *http.Request) {
	u, err := url.Parse(c.URL)
	if c.Cookie != "" && err == nil && u.Host == req.URL.Host {
		req.Header.Set("Cookie", c.Cookie)
	}
}

var notWord = regexp.MustCompile(`[^\pL\pN]+`)

func plain(s string) string { return strings.TrimSpace(notWord.ReplaceAllString(s, " ")) }

func sizeIn(text string) int64 {
	m := feedSize.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
	return int64(n * float64(int64(1)<<(10*(1+strings.Index("KMGT", strings.ToUpper(m[2]))))))
}

// What the Internet Archive calls each kind of media, and its Newznab category.
var archiveTypes = []struct {
	name string
	cat  Category
}{{"movies", Category{2000, "Movies"}}, {"audio", Category{3000, "Audio"}}, {"software", Category{4000, "Software"}}, {"texts", Category{7000, "Books"}}}

var archiveSpecial = regexp.MustCompile(`[^\pL\pN ]+`)

// searchArchive looks for works that are free to share. Everything there has a
// torrent that the Archive itself shares.
func (c Config) searchArchive(ctx context.Context, q Query) ([]Result, error) {
	term := strings.Join(strings.Fields(archiveSpecial.ReplaceAllString(q.Term, " ")), " ")
	if term == "" {
		term = strings.Join(strings.Fields(archiveSpecial.ReplaceAllString(q.Extra["artist"]+" "+q.Extra["author"]+" "+q.Extra["album"]+" "+q.Extra["title"], " ")), " ")
	}
	types := []string{}
	for _, t := range archiveTypes {
		for _, id := range q.Categories {
			if id/1000 == t.cat.ID/1000 || id/1000 == 1 && t.name == "software" {
				types = append(types, t.name)
				break
			}
		}
	}
	if len(q.Categories) == 0 {
		types = []string{"movies", "audio", "software", "texts"}
	}
	if len(types) == 0 || q.Season != nil {
		return nil, nil
	}
	find := "mediatype:(" + strings.Join(types, " OR ") + ") AND NOT access-restricted-item:true"
	if term != "" {
		find += " AND title:(" + term + ")"
	}
	if q.Year > 0 {
		find += fmt.Sprintf(" AND year:[%d TO %d]", q.Year-1, q.Year+1)
	}
	v := url.Values{"q": {find}, "fl[]": {"identifier", "title", "item_size", "publicdate", "mediatype", "downloads", "year"}, "sort[]": {"downloads desc"}, "rows": {"50"}, "page": {strconv.Itoa(1 + q.Offset/50)}, "output": {"json"}}
	if term == "" {
		v["sort[]"] = []string{"publicdate desc"}
	}
	client, err := fetch.Client(c.Proxy, 60*time.Second)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	base, err := fetch.Base(c.URL)
	if err != nil {
		return nil, err
	}
	var a struct {
		Response struct {
			Docs []struct {
				ID        string `json:"identifier"`
				Title     any    `json:"title"`
				Size      int64  `json:"item_size"`
				Date      string `json:"publicdate"`
				Type      string `json:"mediatype"`
				Downloads int    `json:"downloads"`
				Year      any    `json:"year"`
			} `json:"docs"`
		} `json:"response"`
	}
	if err := fetch.JSON(ctx, client, "GET", base+"/advancedsearch.php?"+v.Encode(), nil, &a); err != nil {
		return nil, err
	}
	out := []Result{}
	for _, d := range a.Response.Docs {
		title := fmt.Sprint(d.Title)
		if l, ok := d.Title.([]any); ok && len(l) > 0 {
			title = fmt.Sprint(l[0])
		}
		if d.ID == "" || d.Title == nil {
			continue
		}
		if y := fmt.Sprint(d.Year); d.Year != nil && len(y) == 4 && !strings.Contains(title, y) {
			title += " (" + y + ")"
		}
		id := url.PathEscape(d.ID)
		r := Result{IndexerID: c.ID, Indexer: c.Name, Protocol: Torrent, GUID: d.ID, Title: title, Size: d.Size, Grabs: d.Downloads, Published: date(d.Date), Languages: []string{}, IDs: map[string]string{}, Categories: []int{},
			Link: base + "/download/" + id + "/" + id + "_archive.torrent", InfoURL: base + "/details/" + id}
		for _, t := range archiveTypes {
			if t.name == d.Type {
				r.Categories = append(r.Categories, t.cat.ID)
			}
		}
		out = append(out, r)
	}
	return out, nil
}
