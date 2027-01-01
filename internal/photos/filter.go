package photos

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// Filter chooses photos. It is also the rule of an automatic album. Every field
// that is set has to match.
type Filter struct {
	Library  int64    `json:"library,omitempty"`
	Album    int64    `json:"album,omitempty"`
	From     string   `json:"from,omitempty"` // YYYY-MM-DD
	To       string   `json:"to,omitempty"`   // that day is included
	People   []int64  `json:"people,omitempty"`
	Country  string   `json:"country,omitempty"` // two letters
	City     string   `json:"city,omitempty"`
	Tag      string   `json:"tag,omitempty"`
	Camera   string   `json:"camera,omitempty"`
	Type     string   `json:"type,omitempty"` // photo, video, live or raw
	Text     string   `json:"text,omitempty"`
	Favorite bool     `json:"favorite,omitempty"`
	NoPlace  bool     `json:"noPlace,omitempty"`
	Missing  string   `json:"missing,omitempty"` // date, album, description or picture: what the photos do not have
	South    *float64 `json:"south,omitempty"`
	West     *float64 `json:"west,omitempty"`
	North    *float64 `json:"north,omitempty"`
	East     *float64 `json:"east,omitempty"`
	trash    bool
}

func parseFilter(r *http.Request) (Filter, error) {
	q := r.URL.Query()
	id := func(name string) int64 { n, _ := strconv.ParseInt(q.Get(name), 10, 64); return n }
	f := Filter{Library: id("library"), Album: id("album"), From: q.Get("from"), To: q.Get("to"), Country: q.Get("country"), City: q.Get("city"), Tag: q.Get("tag"),
		Camera: q.Get("camera"), Type: q.Get("type"), Missing: q.Get("missing"), Text: strings.TrimSpace(q.Get("text")), Favorite: q.Get("favorite") == "1", NoPlace: q.Get("noPlace") == "1", trash: q.Get("trash") == "1"}
	for _, p := range q["person"] {
		if n, err := strconv.ParseInt(p, 10, 64); err == nil {
			f.People = append(f.People, n)
		}
	}
	for name, to := range map[string]**float64{"south": &f.South, "west": &f.West, "north": &f.North, "east": &f.East} {
		if v, err := strconv.ParseFloat(q.Get(name), 64); err == nil {
			*to = &v
		}
	}
	return f, f.check()
}

var day = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)

func (f Filter) check() error {
	for _, d := range []string{f.From, f.To} {
		if d == "" {
			continue
		}
		if _, err := time.Parse(time.DateOnly, d); err != nil || !day.MatchString(d) {
			return httpx.BadRequest("Write dates as YYYY-MM-DD.")
		}
	}
	switch f.Type {
	case "", "photo", "video", "live", "raw":
	default:
		return httpx.BadRequest("type must be photo, video, live or raw.")
	}
	switch f.Missing {
	case "", "date", "album", "description", "picture":
	default:
		return httpx.BadRequest("missing must be date, album, description or picture.")
	}
	if len(f.Text) > 200 || len(f.People) > 20 {
		return httpx.BadRequest("That is too much to search for at once.")
	}
	return nil
}

// from is the start of every query on photos. where goes after it.
const from = ` FROM photos_items p JOIN items i ON i.id = p.item_id JOIN libraries l ON l.id = i.library_id JOIN files f ON f.id = p.file_id `

type clause struct {
	sql  strings.Builder
	args []any
}

func (c *clause) and(s string, args ...any) {
	if c.sql.Len() > 0 {
		c.sql.WriteString(" AND ")
	}
	c.sql.WriteString("(" + s + ")")
	c.args = append(c.args, args...)
}

// where returns SQL for the photos in f that u may see.
func (s *service) where(ctx context.Context, u auth.User, f Filter) (string, []any, error) {
	c := &clause{}
	if f.trash {
		c.and("p.trashed_at IS NOT NULL AND EXISTS (SELECT 1 FROM photos_trash t WHERE t.item_id = p.item_id)")
	} else {
		c.and("i.available = 1 AND p.trashed_at IS NULL")
	}
	if f.Album != 0 {
		a, err := s.album(ctx, u, f.Album)
		if err != nil {
			return "", nil, err
		}
		if a.rule == nil {
			if err := s.albumItems(ctx, c, a.ID, a.OwnerID); err != nil {
				return "", nil, err
			}
		} else {
			// An automatic album shows what its owner can see.
			owner, err := s.user(ctx, a.OwnerID)
			if err != nil {
				return "", nil, err
			}
			a.rule.Album = 0
			sql, args, err := s.where(ctx, owner, *a.rule)
			if err != nil {
				return "", nil, err
			}
			c.and(sql, args...)
		}
	} else {
		sql, args := u.LibraryFilter("i.library_id")
		c.and(sql, args...)
	}
	f.match(c, u)
	return c.sql.String(), c.args, nil
}

func (f Filter) match(c *clause, u auth.User) {
	if f.Library != 0 {
		c.and("i.library_id = ?", f.Library)
	}
	if t, err := time.Parse(time.DateOnly, f.From); err == nil {
		c.and("p.taken_at >= ?", t.UnixMilli())
	}
	if t, err := time.Parse(time.DateOnly, f.To); err == nil {
		c.and("p.taken_at < ?", t.AddDate(0, 0, 1).UnixMilli())
	}
	for _, id := range f.People {
		c.and("p.item_id IN (SELECT item_id FROM photos_faces WHERE person_id = ?)", id)
	}
	if f.Country != "" {
		c.and("p.country = ?", f.Country)
	}
	if f.City != "" {
		c.and("p.city = ?", f.City)
	}
	if f.Tag != "" {
		c.and("p.item_id IN (SELECT item_id FROM photos_tags WHERE tag = ?)", f.Tag)
	}
	if f.Camera != "" {
		c.and("p.camera = ?", f.Camera)
	}
	switch f.Type {
	case "photo":
		c.and("p.video = 0")
	case "video":
		c.and("p.video = 1")
	case "live":
		c.and("p.motion_id IS NOT NULL OR p.motion_at > 0")
	case "raw":
		c.and("p.raw = 1")
	}
	switch f.Missing {
	case "date": // the time of the file is only a guess
		c.and("p.state > 0 AND p.dated = 0 AND p.fixed_taken IS NULL")
	case "album":
		c.and("p.item_id NOT IN (SELECT x.item_id FROM photos_album_items x JOIN photos_albums a ON a.id = x.album_id WHERE a.owner_id = ?)", u.ID)
	case "description":
		c.and("p.description = ''")
	case "picture":
		c.and("p.state = 2")
	}
	if f.Favorite {
		c.and("p.item_id IN (SELECT item_id FROM photos_favorites WHERE user_id = ?)", u.ID)
	}
	if f.NoPlace {
		c.and("p.lat IS NULL")
	}
	if f.South != nil && f.North != nil {
		c.and("p.lat BETWEEN ? AND ?", *f.South, *f.North)
	}
	if f.West != nil && f.East != nil {
		if *f.West <= *f.East {
			c.and("p.lon BETWEEN ? AND ?", *f.West, *f.East)
		} else { // across the date line
			c.and("p.lon >= ? OR p.lon <= ?", *f.West, *f.East)
		}
	}
	for _, w := range strings.Fields(f.Text) {
		matchWord(c, w)
	}
}

// matchWord looks for a word in everything that is written about a photo.
func matchWord(c *clause, w string) {
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(w) + "%"
	sql := `i.title LIKE ?1 ESCAPE '\' OR p.description LIKE ?1 ESCAPE '\' OR p.words LIKE ?1 ESCAPE '\' OR p.city LIKE ?1 ESCAPE '\' OR p.camera LIKE ?1 ESCAPE '\'
		OR p.item_id IN (SELECT item_id FROM photos_tags WHERE tag LIKE ?1 ESCAPE '\')
		OR p.item_id IN (SELECT fa.item_id FROM photos_faces fa JOIN photos_people pe ON pe.id = fa.person_id WHERE pe.name LIKE ?1 ESCAPE '\')`
	n := strings.Count(sql, "?1")
	args := []any{}
	for range n {
		args = append(args, like)
	}
	sql = strings.ReplaceAll(sql, "?1", "?")
	if y, err := strconv.Atoi(w); err == nil && len(w) == 4 {
		sql += " OR i.year = ?"
		args = append(args, y)
	}
	for m := time.January; m <= time.December; m++ {
		if strings.EqualFold(m.String(), w) {
			sql += " OR strftime('%m', p.taken_at / 1000, 'unixepoch') = ?"
			args = append(args, time.Date(2000, m, 1, 0, 0, 0, 0, time.UTC).Format("01"))
		}
	}
	for _, code := range countriesLike(w) {
		sql += " OR p.country = ?"
		args = append(args, code)
	}
	c.and(sql, args...)
}

var countries = sync.OnceValue(func() [][2]string {
	z, err := gzip.NewReader(bytes.NewReader(cityData))
	if err != nil {
		return nil
	}
	raw := make([]byte, 16<<10) // the names come first
	n, _ := io.ReadFull(z, raw)
	raw = raw[:n]
	count, k := binary.Uvarint(raw)
	raw = raw[k:]
	var out [][2]string
	for ; count > 0; count-- {
		size := int(raw[2])
		out = append(out, [2]string{string(raw[:2]), string(raw[3 : 3+size])})
		raw = raw[3+size:]
	}
	return out
})

func countriesLike(w string) []string {
	var out []string
	if len(w) < 3 {
		return nil
	}
	for _, c := range countries() {
		if strings.Contains(strings.ToLower(c[1]), strings.ToLower(w)) {
			out = append(out, c[0])
		}
	}
	return out
}

// user loads an account for work done on its behalf.
func (s *service) user(ctx context.Context, id int64) (auth.User, error) {
	return auth.Load(ctx, s.db, id)
}

func parseRule(raw string) (*Filter, error) {
	if raw == "" {
		return nil, nil
	}
	var f Filter
	return &f, json.Unmarshal([]byte(raw), &f)
}

var errNone = sql.ErrNoRows

// albumItems keeps the photos put in an album by someone who can still see them,
// so that losing access to a library also takes its photos out of albums.
func (s *service) albumItems(ctx context.Context, c *clause, album, owner int64) error {
	adders, err := queryIDs(ctx, s.db, `SELECT DISTINCT coalesce(added_by, ?) FROM photos_album_items WHERE album_id = ?`, owner, album)
	if err != nil {
		return err
	}
	may, args := []string{"0"}, []any{album}
	for _, id := range adders {
		adder, err := s.user(ctx, id)
		if err != nil {
			return err
		}
		sql, a := adder.LibraryFilter("i.library_id")
		may = append(may, "coalesce(x.added_by, ?) = ? AND ("+sql+")")
		args = append(append(args, owner, id), a...)
	}
	c.and("EXISTS (SELECT 1 FROM photos_album_items x WHERE x.item_id = p.item_id AND x.album_id = ? AND (("+strings.Join(may, ") OR (")+")))", args...)
	return nil
}
