package books

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	mailer "github.com/asticore/videoplus/internal/mail"
	"github.com/asticore/videoplus/internal/settings"
)

// Book is one book in a list.
type Book struct {
	ID      int64   `json:"id"`
	Title   string  `json:"title"`
	Author  string  `json:"author"`
	Series  string  `json:"series"`
	Number  float64 `json:"number"`
	Format  string  `json:"format"` // epub, pdf, comic or audio
	Percent float64 `json:"percent"`
}

// List is one page of books.
type List struct {
	Books    []Book `json:"books"`
	Total    int    `json:"total"`
	Continue []Book `json:"continue"`
}

// Track is one audio file of an audiobook.
type Track struct {
	FileID   int64          `json:"fileId"`
	Name     string         `json:"name"`
	Seconds  float64        `json:"seconds"`
	Chapters []TrackChapter `json:"chapters"`
}

type TrackChapter struct {
	Start float64 `json:"start"` // seconds into the track
	Title string  `json:"title"`
}

// Position is where someone is. Part is the chapter, page or track, from 0.
// Offset is a fraction of a chapter, or seconds into a track.
type Position struct {
	Part    int     `json:"part"`
	Offset  float64 `json:"offset"`
	Percent float64 `json:"percent"`
}

// Detail is what a book's page and its reader need.
type Detail struct {
	Book
	Overview string    `json:"overview"`
	Year     int       `json:"year"`
	FileID   int64     `json:"fileId"`
	FileName string    `json:"fileName"`
	RTL      bool      `json:"rtl"`
	Position *Position `json:"position"`
	Tracks   []Track   `json:"tracks"` // audiobooks
}

// Contents is what is inside an EPUB or a comic.
type Contents struct {
	Chapters []Chapter `json:"chapters"`
	Pages    int       `json:"pages"`
}

// Direction sets how a book turns.
type Direction struct {
	RTL bool `json:"rtl"`
}

func (s *service) routes() []httpx.Route {
	r := func(method, p, summary string, access httpx.Access, req, resp any, h func(http.ResponseWriter, *http.Request) error) httpx.Route {
		return httpx.Route{Method: method, Path: "/api/books/" + p, Access: access, Summary: summary, Req: req, Resp: resp, Handle: h}
	}
	routes := []httpx.Route{
		r("GET", "list", "Books you can see. Query: search, format, rules, sort (also author and series), order, seed, offset, limit, only=ids", httpx.User, nil, List{}, s.handleList),
		r("GET", "item/{id}", "One book", httpx.User, nil, Detail{}, s.handleBook),
		r("GET", "item/{id}/contents", "Chapters of an EPUB, or how many pages a comic has", httpx.User, nil, Contents{}, s.handleContents),
		r("GET", "item/{id}/epub/{path...}", "A file from inside an EPUB", httpx.User, nil, nil, s.handleEPUB),
		r("GET", "item/{id}/page/{page}", "One page of a comic, from 0", httpx.User, nil, nil, s.handlePage),
		r("GET", "item/{id}/file/{file}", "The book file. Add ?download=1 to save it", httpx.User, nil, nil, s.handleFile),
		r("PUT", "item/{id}/progress", "Save where you are", httpx.User, Position{}, nil, s.handleProgress),
		r("DELETE", "item/{id}/progress", "Forget where you are", httpx.User, nil, nil, s.handleForget),
		r("PUT", "item/{id}/direction", "Turn pages right to left or not", httpx.User, Direction{}, nil, s.handleDirection),
		r("POST", "item/{id}/send", "Email the book to your e-reader", httpx.User, nil, nil, s.handleSend),
		r("GET", "devices", "Your e-reader address and KOReader sign-in", httpx.User, nil, Devices{}, s.handleDevices),
		r("PUT", "devices", "Change your e-reader address", httpx.User, DeviceInput{}, Devices{}, s.handleSetDevices),
		r("POST", "devices/koreader", "Make a new KOReader password", httpx.User, nil, Devices{}, s.handleNewKey),
		r("GET", "sources", "Keys for the book search", httpx.Admin, nil, Sources{}, s.handleSources),
		r("PUT", "sources", "Change keys for the book search", httpx.Admin, SourcesInput{}, Sources{}, s.handleSetSources),
		r("GET", "settings", "The mail server for sending books", httpx.Admin, nil, mailer.View{}, s.mail.HandleGet),
		r("PUT", "settings", "Change the mail server", httpx.Admin, mailer.Input{}, mailer.View{}, s.mail.HandleSet),
	}
	return append(routes, s.koreaderRoutes()...)
}

// The kind decides the format together with the extension of the first file.
const selectBooks = `SELECT i.id, i.title, coalesce(m.author, ''), coalesce(m.series, ''), coalesce(m.number, 0),
	l.kind, coalesce((SELECT f.rel FROM item_files x JOIN files f ON f.id = x.file_id WHERE x.item_id = i.id AND f.missing_at IS NULL LIMIT 1), ''),
	coalesce(p.percent, 0)
	FROM items i JOIN libraries l ON l.id = i.library_id LEFT JOIN books_meta m ON m.item_id = i.id
	LEFT JOIN books_progress p ON p.item_id = i.id AND p.user_id = ? `

const bySeries = ` ORDER BY lower(coalesce(nullif(m.series, ''), i.sort_title)), coalesce(m.number, 0), i.sort_title, i.id`

func format(kind, rel string) string {
	if kind == "audiobooks" {
		return "audio"
	}
	switch e := strings.ToLower(path.Ext(rel)); e {
	case ".cbz", ".cbr":
		return "comic"
	default:
		return strings.TrimPrefix(e, ".")
	}
}

func (s *service) books(ctx context.Context, tail string, args ...any) ([]Book, error) {
	rows, err := s.db.QueryContext(ctx, selectBooks+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Book{}
	for rows.Next() {
		var b Book
		var kind, rel string
		if err := rows.Scan(&b.ID, &b.Title, &b.Author, &b.Series, &b.Number, &kind, &rel, &b.Percent); err != nil {
			return nil, err
		}
		b.Format = format(kind, rel)
		out = append(out, b)
	}
	return out, rows.Err()
}

func visible(u auth.User) (string, []any) {
	where, args := u.LibraryFilter("i.library_id")
	return `i.type = 'book' AND i.available = 1 AND l.kind IN ('books', 'audiobooks') AND ` + where, args
}

func (s *service) handleList(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	where, args := visible(u)
	cont := append([]any{u.ID}, args...)
	var out List
	var err error
	if out.Continue, err = s.books(ctx, `WHERE `+where+` AND p.percent > 0 AND p.completed = 0 ORDER BY p.updated_at DESC LIMIT 12`, cont...); err != nil {
		return err
	}
	q := r.URL.Query()
	if text := strings.TrimSpace(q.Get("search")); text != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
		where += ` AND (i.title LIKE ? ESCAPE '\' OR m.author LIKE ? ESCAPE '\' OR m.series LIKE ? ESCAPE '\')`
		args = append(args, like, like, like)
	}
	ext := `EXISTS (SELECT 1 FROM item_files x JOIN files f ON f.id = x.file_id WHERE x.item_id = i.id AND (lower(f.rel) LIKE ? OR lower(f.rel) LIKE ?))`
	switch q.Get("format") {
	case "audio":
		where += ` AND l.kind = 'audiobooks'`
	case "comic":
		where += ` AND ` + ext
		args = append(args, "%.cbz", "%.cbr")
	case "epub", "pdf":
		where += ` AND l.kind = 'books' AND ` + ext
		args = append(args, "%."+q.Get("format"), "%."+q.Get("format"))
	}
	rules, err := library.ParseRules(r)
	if err != nil {
		return err
	}
	sql, more, err := s.lib.Where(u, rules)
	if err != nil {
		return err
	}
	where, args = where+" AND "+sql, append(args, more...)
	if q.Get("only") == "ids" {
		return s.lib.OnlyIDs(w, r, `FROM items i JOIN libraries l ON l.id = i.library_id LEFT JOIN books_meta m ON m.item_id = i.id WHERE `+where, args)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM items i JOIN libraries l ON l.id = i.library_id LEFT JOIN books_meta m ON m.item_id = i.id WHERE `+where, args...).Scan(&out.Total); err != nil {
		return err
	}
	order := bySeries
	down := ""
	if q.Get("order") == "desc" {
		down = " DESC"
	}
	switch sort := q.Get("sort"); {
	case sort == "author":
		order = ` ORDER BY coalesce(m.author, '') = '', lower(m.author)` + down + `, lower(m.series), m.number, i.sort_title, i.id`
	case sort != "" && sort != "series":
		order = " ORDER BY " + library.SortFrom(r)
	case down != "":
		order = ` ORDER BY lower(coalesce(nullif(m.series, ''), i.sort_title)) DESC, coalesce(m.number, 0) DESC, i.sort_title DESC, i.id`
	}
	page := append([]any{u.ID}, args...)
	page = append(page, httpx.QueryInt(r, "limit", 120, 1, 500), httpx.QueryInt(r, "offset", 0, 0, 1<<31-1))
	if out.Books, err = s.books(ctx, `WHERE `+where+order+` LIMIT ? OFFSET ?`, page...); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

type loaded struct {
	item   library.Item
	format string
	files  []library.MediaFile // in reading order
}

// load finds a book the user may see. Every route that reads a book uses it.
func (s *service) load(r *http.Request) (loaded, error) {
	var b loaded
	id, err := httpx.ID(r, "id")
	if err != nil {
		return b, err
	}
	ctx := r.Context()
	u := auth.From(ctx)
	if b.item, err = s.lib.Item(ctx, u, id); err != nil {
		return b, err
	}
	if b.item.Type != "book" {
		return b, httpx.NotFound("That book was not found.")
	}
	if b.files, err = s.lib.Files(ctx, u, id); err != nil {
		return b, err
	}
	if len(b.files) == 0 {
		return b, httpx.NotFound("That book's file is missing.")
	}
	slices.SortFunc(b.files, func(x, y library.MediaFile) int {
		return strings.Compare(naturalKey(x.Location.Rel), naturalKey(y.Location.Rel))
	})
	var kind string
	if err := s.db.QueryRowContext(ctx, `SELECT kind FROM libraries WHERE id = ?`, b.item.LibraryID).Scan(&kind); err != nil {
		return b, err
	}
	if kind != "books" && kind != "audiobooks" {
		return b, httpx.NotFound("That book was not found.")
	}
	b.format = format(kind, b.files[0].Location.Rel)
	return b, nil
}

func (s *service) handleBook(w http.ResponseWriter, r *http.Request) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	list, err := s.books(ctx, `WHERE i.id = ?`, u.ID, b.item.ID)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return httpx.NotFound("That book was not found.")
	}
	out := Detail{Book: list[0], Overview: b.item.Overview, Year: b.item.Year, FileID: b.files[0].ID, FileName: b.files[0].Name, Tracks: []Track{}}
	out.Format = b.format
	err = s.db.QueryRowContext(ctx, `SELECT coalesce((SELECT rtl FROM books_direction WHERE user_id = ? AND item_id = ?),
		(SELECT rtl FROM books_meta WHERE item_id = ?), 0)`, u.ID, b.item.ID, b.item.ID).Scan(&out.RTL)
	if err != nil {
		return err
	}
	var p Position
	err = s.db.QueryRowContext(ctx, `SELECT part, offset, percent FROM books_progress WHERE user_id = ? AND item_id = ?`, u.ID, b.item.ID).Scan(&p.Part, &p.Offset, &p.Percent)
	if err == nil {
		out.Position = &p
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if b.format == "audio" {
		for _, f := range b.files {
			t := Track{FileID: f.ID, Name: stem(f.Name), Seconds: float64(f.Probe.DurationMs) / 1000, Chapters: []TrackChapter{}}
			for _, c := range f.Probe.Chapters {
				t.Chapters = append(t.Chapters, TrackChapter{float64(c.StartMs) / 1000, c.Title})
			}
			out.Tracks = append(out.Tracks, t)
		}
	}
	return httpx.JSON(w, out)
}

var unreadable = "The file cannot be read. It may be damaged, or its computer may be offline."

func (s *service) handleContents(w http.ResponseWriter, r *http.Request) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	out := Contents{Chapters: []Chapter{}}
	ctx, f := r.Context(), b.files[0]
	switch ext := strings.ToLower(path.Ext(f.Name)); {
	case ext == ".epub":
		a, err := s.openZip(ctx, *f.Location)
		if err != nil {
			return httpx.Unavailable("%s", unreadable)
		}
		defer a.Close()
		book, err := readEPUB(a)
		if err != nil {
			return httpx.Unavailable("Could not open this book: %v.", err)
		}
		out.Chapters = book.Chapters
	case ext == ".cbz":
		a, err := s.openZip(ctx, *f.Location)
		if err != nil {
			return httpx.Unavailable("%s", unreadable)
		}
		defer a.Close()
		out.Pages = len(pageNames(zipNames(a)))
	case ext == ".cbr":
		dir, err := s.unpacked(ctx, f)
		if err != nil {
			s.log.Warn("could not unpack a comic", "file", f.Name, "error", err)
			return httpx.Unavailable("%s", unreadable)
		}
		pages, err := unpackedPages(dir)
		if err != nil {
			return err
		}
		out.Pages = len(pages)
	default:
		return httpx.BadRequest("This book has no pages to list.")
	}
	return httpx.JSON(w, out)
}

var bookContent = map[string]string{
	".xhtml": "application/xhtml+xml", ".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8",
	".css": "text/css; charset=utf-8", ".svg": "image/svg+xml", ".ttf": "font/ttf", ".otf": "font/otf",
	".woff": "font/woff", ".woff2": "font/woff2",
}

// lock keeps anything inside a book from running as this app, even when its
// address is opened directly.
func lock(h http.Header) {
	h.Set("Content-Security-Policy", "sandbox allow-same-origin; default-src 'none'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; frame-ancestors 'self'")
	h.Set("Cache-Control", "private, max-age=3600")
}

func (s *service) handleEPUB(w http.ResponseWriter, r *http.Request) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	if b.format != "epub" {
		return httpx.NotFound("That was not found.")
	}
	a, err := s.openZip(r.Context(), *b.files[0].Location)
	if err != nil {
		return httpx.Unavailable("%s", unreadable)
	}
	defer a.Close()
	name := r.PathValue("path")
	raw, err := a.read(name)
	if err != nil {
		return httpx.NotFound("That is not in the book.")
	}
	ext := strings.ToLower(path.Ext(name))
	kind := bookContent[ext]
	if kind == "" {
		kind = imageTypes[ext]
	}
	if kind == "" {
		kind = "application/octet-stream"
	}
	lock(w.Header())
	w.Header().Set("Content-Type", kind)
	_, err = w.Write(raw)
	return err
}

func (s *service) handlePage(w http.ResponseWriter, r *http.Request) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(r.PathValue("page"))
	if err != nil || n < 0 || b.format != "comic" {
		return httpx.NotFound("That page was not found.")
	}
	ctx, f := r.Context(), b.files[0]
	var name string
	var body io.ReadCloser
	if strings.EqualFold(path.Ext(f.Name), ".cbz") {
		a, err := s.openZip(ctx, *f.Location)
		if err != nil {
			return httpx.Unavailable("%s", unreadable)
		}
		defer a.Close()
		pages := pageNames(zipNames(a))
		if n >= len(pages) {
			return httpx.NotFound("That page was not found.")
		}
		name = pages[n]
		if body, err = a.entry(name).Open(); err != nil {
			return httpx.Unavailable("%s", unreadable)
		}
	} else {
		dir, err := s.unpacked(ctx, f)
		if err != nil {
			return httpx.Unavailable("%s", unreadable)
		}
		pages, err := unpackedPages(dir)
		if err != nil {
			return err
		}
		if n >= len(pages) {
			return httpx.NotFound("That page was not found.")
		}
		name = pages[n]
		if body, err = os.Open(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	defer body.Close()
	lock(w.Header())
	w.Header().Set("Content-Type", imageTypes[strings.ToLower(path.Ext(name))])
	_, err = io.Copy(w, io.LimitReader(body, maxEntry))
	return err
}

var fileContent = map[string]string{
	".epub": "application/epub+zip", ".pdf": "application/pdf", ".cbz": "application/vnd.comicbook+zip", ".cbr": "application/vnd.comicbook-rar",
	".m4b": "audio/mp4", ".m4a": "audio/mp4", ".mp3": "audio/mpeg", ".flac": "audio/flac", ".ogg": "audio/ogg", ".opus": "audio/ogg",
}

func (s *service) handleFile(w http.ResponseWriter, r *http.Request) error {
	return s.sendFile(w, r, r.URL.Query().Get("download") != "")
}

// sendFile sends a book to read, or to keep.
func (s *service) sendFile(w http.ResponseWriter, r *http.Request, keep bool) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(b.files, func(f library.MediaFile) bool { return strconv.FormatInt(f.ID, 10) == r.PathValue("file") })
	if i < 0 {
		return httpx.NotFound("That file was not found.")
	}
	f := b.files[i]
	body, info, err := s.nodes.Open(r.Context(), *f.Location)
	if err != nil {
		return httpx.Unavailable("%s", unreadable)
	}
	defer body.Close()
	kind := fileContent[strings.ToLower(path.Ext(f.Name))]
	if kind == "" {
		kind = "application/octet-stream"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "private, no-cache")
	if keep {
		if r.Method == http.MethodGet {
			if err := s.auth.Download(r.Context(), auth.From(r.Context()), fmt.Sprintf("file:%d", f.ID), info.Size); err != nil {
				return err
			}
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	}
	http.ServeContent(w, r, "", time.UnixMilli(info.Modified), body)
	return nil
}

const finished = 0.98

func (s *service) save(ctx context.Context, user, item int64, p Position) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO books_progress (user_id, item_id, part, offset, percent, completed, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET part = excluded.part, offset = excluded.offset, percent = excluded.percent, completed = excluded.completed, updated_at = excluded.updated_at`,
		user, item, p.Part, p.Offset, p.Percent, p.Percent >= finished, db.Now())
	return err
}

func (s *service) handleProgress(w http.ResponseWriter, r *http.Request) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	var in Position
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.Part < 0 || in.Offset < 0 || in.Percent < 0 || in.Percent > 1 {
		return httpx.BadRequest("That position is not valid.")
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if err := s.save(ctx, u.ID, b.item.ID, in); err != nil {
		return err
	}
	if err := s.toKOReader(ctx, u.ID, b.item.ID, b.format, in); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleForget(w http.ResponseWriter, r *http.Request) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM books_progress WHERE user_id = ? AND item_id = ?`, auth.From(r.Context()).ID, b.item.ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleDirection(w http.ResponseWriter, r *http.Request) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	var in Direction
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO books_direction (user_id, item_id, rtl) VALUES (?, ?, ?)
		ON CONFLICT DO UPDATE SET rtl = excluded.rtl`, auth.From(r.Context()).ID, b.item.ID, in.RTL); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

const sourcesKey = "books.sources"

type sourceConfig struct {
	GoogleKey string `json:"googleKey"`
}

// Sources says which keys are set. A key is never sent back.
type Sources struct {
	Google bool `json:"google"`
}

// SourcesInput changes the keys. Empty removes one.
type SourcesInput struct {
	GoogleKey string `json:"googleKey"`
}

func (s *service) googleKey(ctx context.Context) string {
	c, err := settings.Get(ctx, s.db, sourcesKey, sourceConfig{})
	if err != nil && ctx.Err() == nil {
		s.log.Error("could not read the book search key", "error", err)
	}
	return c.GoogleKey
}

func (s *service) handleSources(w http.ResponseWriter, r *http.Request) error {
	return httpx.JSON(w, Sources{Google: s.googleKey(r.Context()) != ""})
}

func (s *service) handleSetSources(w http.ResponseWriter, r *http.Request) error {
	var in SourcesInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if err := settings.Set(r.Context(), s.db, sourcesKey, sourceConfig{strings.TrimSpace(in.GoogleKey)}); err != nil {
		return err
	}
	return s.handleSources(w, r)
}
