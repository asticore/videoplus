package books

// OPDS 1.2 catalogue for reading apps, at <server>/api/books/opds. Apps sign in
// with the Video Plus name and the e-reader password that KOReader also uses.

import (
	"crypto/subtle"
	"database/sql"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

const (
	opdsBase  = "/api/books/opds"
	opdsPage  = 50
	opdsFeed  = "application/atom+xml;profile=opds-catalog;kind=acquisition"
	opdsMenu  = "application/atom+xml;profile=opds-catalog;kind=navigation"
	opdsQuery = "application/opensearchdescription+xml"
)

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Href string `xml:"href,attr"`
	Type string `xml:"type,attr"`
}

type atomAuthor struct {
	Name string `xml:"name"`
}

type atomEntry struct {
	ID      string      `xml:"id"`
	Title   string      `xml:"title"`
	Updated string      `xml:"updated"`
	Author  *atomAuthor `xml:"author,omitempty"`
	Content string      `xml:"content,omitempty"`
	Links   []atomLink  `xml:"link"`
}

type atom struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	ID      string      `xml:"id"`
	Title   string      `xml:"title"`
	Updated string      `xml:"updated"`
	Links   []atomLink  `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

func (s *service) opdsRoutes() []httpx.Route {
	r := func(p, summary string, h func(http.ResponseWriter, *http.Request) error) httpx.Route {
		return httpx.Route{Method: "GET", Path: opdsBase + p, Access: httpx.Public, Summary: summary, Handle: s.opds(h)}
	}
	return []httpx.Route{
		r("", "OPDS catalogue for reading apps", s.handleOPDSMenu),
		r("/search.xml", "OPDS: how to search", s.handleOPDSSearch),
		r("/books/{list}", "OPDS: a list of books, all, recent or reading. Query: q, page", s.handleOPDSBooks),
		r("/book/{id}/file/{file}", "OPDS: download a book", s.handleOPDSFile),
		r("/book/{id}/cover", "OPDS: the cover of a book", s.handleOPDSCover),
	}
}

// opds checks the sign-in, then runs h as that person.
func (s *service) opds(h func(http.ResponseWriter, *http.Request) error) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		refuse := func() error {
			w.Header().Set("WWW-Authenticate", `Basic realm="Video Plus", charset="UTF-8"`)
			return httpx.Unauthorized("Sign in with your Video Plus name and e-reader password.")
		}
		name, password, ok := r.BasicAuth()
		if !ok {
			return refuse()
		}
		key := "opds:" + auth.ClientIP(r)
		if s.auth.Blocked(key) {
			return httpx.TooMany("Too many wrong passwords. Try again in 15 minutes.")
		}
		var id int64
		var want string
		err := s.db.QueryRowContext(r.Context(), `SELECT u.id, d.ko_key FROM users u JOIN books_devices d ON d.user_id = u.id
			WHERE u.name = ? AND d.ko_key <> ''`, name).Scan(&id, &want)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err != nil || subtle.ConstantTimeCompare([]byte(hashKey(md5Hex(password))), []byte(want)) != 1 {
			s.auth.Failed(key)
			return refuse()
		}
		u, err := auth.Load(r.Context(), s.db, id)
		if err != nil {
			return err
		}
		if u.Blocked("books") {
			return httpx.NotFound("Books are switched off for your account.")
		}
		return h(w, r.WithContext(auth.WithUser(r.Context(), u)))
	}
}

func writeAtom(w http.ResponseWriter, kind string, f atom) error {
	w.Header().Set("Content-Type", kind+";charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	f.Updated = time.Now().UTC().Format(time.RFC3339)
	for i := range f.Entries {
		f.Entries[i].Updated = f.Updated
	}
	f.Links = append(f.Links,
		atomLink{"start", opdsBase, opdsMenu},
		atomLink{"search", opdsBase + "/search.xml", opdsQuery})
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	return xml.NewEncoder(w).Encode(f)
}

func (s *service) handleOPDSMenu(w http.ResponseWriter, _ *http.Request) error {
	entry := func(list, title string) atomEntry {
		href := opdsBase + "/books/" + list
		return atomEntry{ID: "urn:videoplus:" + list, Title: title, Links: []atomLink{{"subsection", href, opdsFeed}}}
	}
	return writeAtom(w, opdsMenu, atom{ID: "urn:videoplus:opds", Title: "Video Plus",
		Entries: []atomEntry{entry("reading", "Continue reading"), entry("recent", "Recently added"), entry("all", "All books")}})
}

func (s *service) handleOPDSSearch(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", opdsQuery+";charset=utf-8")
	_, err := io.WriteString(w, xml.Header+`<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/"><ShortName>Video Plus</ShortName>`+
		`<Description>Search your books</Description><Url type="application/atom+xml" template="`+opdsBase+`/books/all?q={searchTerms}"/></OpenSearchDescription>`)
	return err
}

func (s *service) handleOPDSBooks(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	where, args := visible(u)
	list, q := r.PathValue("list"), r.URL.Query()
	title, order := "All books", bySeries
	switch list {
	case "all":
	case "recent":
		title, order = "Recently added", ` ORDER BY i.added_at DESC, i.id DESC`
	case "reading":
		title, order = "Continue reading", ` ORDER BY p.updated_at DESC, i.id`
		where += ` AND p.percent > 0 AND p.completed = 0`
	default:
		return httpx.NotFound("There is no such list.")
	}
	text := strings.TrimSpace(q.Get("q"))
	if text != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
		where += ` AND (i.title LIKE ? ESCAPE '\' OR m.author LIKE ? ESCAPE '\' OR m.series LIKE ? ESCAPE '\')`
		args = append(args, like, like, like)
	}
	page := httpx.QueryInt(r, "page", 0, 0, 1<<20)
	// One more than a page shows whether there is another.
	all := append([]any{u.ID}, args...)
	books, err := s.books(ctx, `WHERE `+where+order+` LIMIT ? OFFSET ?`, append(all, opdsPage+1, page*opdsPage)...)
	if err != nil {
		return err
	}
	f := atom{ID: "urn:videoplus:" + list, Title: title}
	if len(books) > opdsPage {
		books = books[:opdsPage]
		next := url.Values{"page": {strconv.Itoa(page + 1)}}
		if text != "" {
			next.Set("q", text)
		}
		f.Links = append(f.Links, atomLink{"next", opdsBase + "/books/" + list + "?" + next.Encode(), opdsFeed})
	}
	for _, b := range books {
		files, err := s.lib.Files(ctx, u, b.ID)
		if err != nil {
			return err
		}
		at := opdsBase + "/book/" + strconv.FormatInt(b.ID, 10)
		e := atomEntry{ID: "urn:videoplus:book:" + strconv.FormatInt(b.ID, 10), Title: b.Title}
		if b.Author != "" {
			e.Author = &atomAuthor{b.Author}
		}
		if b.Series != "" {
			e.Content = strings.TrimSpace(b.Series + " " + strconv.FormatFloat(b.Number, 'f', -1, 64))
		}
		if _, ok, err := s.lib.Image(ctx, b.ID, "poster"); err != nil {
			return err
		} else if ok {
			e.Links = append(e.Links,
				atomLink{"http://opds-spec.org/image", at + "/cover", "image/jpeg"},
				atomLink{"http://opds-spec.org/image/thumbnail", at + "/cover", "image/jpeg"})
		}
		if !u.Limits.NoDownloads {
			for _, file := range files {
				kind := fileContent[strings.ToLower(path.Ext(file.Name))]
				if kind != "" {
					e.Links = append(e.Links, atomLink{"http://opds-spec.org/acquisition", at + "/file/" + strconv.FormatInt(file.ID, 10), kind})
				}
			}
		}
		f.Entries = append(f.Entries, e)
	}
	return writeAtom(w, opdsFeed, f)
}

func (s *service) handleOPDSFile(w http.ResponseWriter, r *http.Request) error {
	if auth.From(r.Context()).Limits.NoDownloads {
		return httpx.Forbidden("Downloads are switched off for your account.")
	}
	return s.handleFile(w, r)
}

func (s *service) handleOPDSCover(w http.ResponseWriter, r *http.Request) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	loc, ok, err := s.lib.Image(r.Context(), b.item.ID, "poster")
	if err != nil {
		return err
	}
	if !ok {
		return httpx.NotFound("This book has no cover.")
	}
	body, info, err := s.nodes.Open(r.Context(), loc)
	if err != nil {
		return httpx.Unavailable("%s", unreadable)
	}
	defer body.Close()
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, path.Base(loc.Rel), time.UnixMilli(info.Modified), body)
	return nil
}
