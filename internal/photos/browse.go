package photos

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

// Photo is one photo or video in a grid.
type Photo struct {
	ID         int64  `json:"id"`
	TakenAt    int64  `json:"takenAt"` // the camera's clock as if it were UTC
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Video      bool   `json:"video"`
	Live       bool   `json:"live"` // has a short video, see /motion
	Raw        bool   `json:"raw"`
	DurationMs int64  `json:"durationMs"`
	Color      string `json:"color"`
	Favorite   bool   `json:"favorite"`
	State      int    `json:"state"`   // 0 not read yet, 1 fine, 2 no picture
	Version    string `json:"version"` // changes with the file; add it to picture addresses
}

type photo struct {
	Photo
	library  int64
	fileID   int64
	file     nodes.Location
	motionID *int64
	motionAt int64
}

const columns = `p.item_id, p.taken_at, p.width, p.height, p.video, p.motion_id, p.motion_at, p.raw, p.duration_ms, p.color, p.state, f.modified_at, f.size,
	EXISTS (SELECT 1 FROM photos_favorites v WHERE v.item_id = p.item_id AND v.user_id = ?), i.library_id, f.id, f.node_id, f.root, f.rel`

func (s *service) query(ctx context.Context, u auth.User, tail string, args ...any) ([]photo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+from+tail, append([]any{u.ID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []photo{}
	for rows.Next() {
		var p photo
		var color int
		var modified, size int64
		if err := rows.Scan(&p.ID, &p.TakenAt, &p.Width, &p.Height, &p.Video, &p.motionID, &p.motionAt, &p.Raw, &p.DurationMs, &color, &p.State, &modified, &size,
			&p.Favorite, &p.library, &p.fileID, &p.file.Node, &p.file.Root, &p.file.Rel); err != nil {
			return nil, err
		}
		p.Live = p.motionID != nil || p.motionAt > 0
		p.Color = fmt.Sprintf("#%06x", color)
		p.Version = fmt.Sprintf("%x-%d", modified/1000+size, p.State)
		out = append(out, p)
	}
	return out, rows.Err()
}

// newest lists part of the photos that match where, newest first. CROSS JOIN
// makes SQLite walk them in date order and stop when it has enough, and only
// the rows that are returned are read in full.
func (s *service) newest(ctx context.Context, u auth.User, where string, args []any, offset, limit int) ([]photo, error) {
	const order = ` ORDER BY p.taken_at DESC, p.item_id DESC`
	return s.query(ctx, u, `WHERE p.item_id IN (SELECT p.item_id FROM photos_items p CROSS JOIN items i ON i.id = p.item_id JOIN libraries l ON l.id = i.library_id JOIN files f ON f.id = p.file_id WHERE `+
		where+order+` LIMIT ? OFFSET ?)`+order, append(slices.Clip(args), limit, offset)...)
}

func public(in []photo) []Photo {
	out := make([]Photo, len(in))
	for i, p := range in {
		out[i] = p.Photo
	}
	return out
}

// photo finds one photo that u may see, in a library or in an album.
func (s *service) photo(ctx context.Context, u auth.User, id int64) (photo, error) {
	where, args := u.LibraryFilter("i.library_id")
	list, err := s.query(ctx, u, `WHERE p.item_id = ? AND (p.trashed_at IS NULL OR l.owner_id = ? OR l.owner_id IS NULL AND ?) AND `+where, append([]any{id, u.ID, u.Admin()}, args...)...)
	if err != nil {
		return photo{}, err
	}
	if len(list) == 1 {
		return list[0], nil
	}
	// It may still be in an album of theirs or one shared with them.
	albums, err := queryIDs(ctx, s.db, `SELECT a.id FROM photos_albums a WHERE (a.owner_id = ?1 OR a.id IN (SELECT album_id FROM photos_album_members WHERE user_id = ?1))
		AND (a.rule <> '' OR a.id IN (SELECT album_id FROM photos_album_items WHERE item_id = ?2))`, u.ID, id)
	if err != nil {
		return photo{}, err
	}
	for _, a := range albums {
		p, err := s.inAlbum(ctx, u, a, id)
		if !errors.Is(err, errNone) {
			return p, err
		}
	}
	return photo{}, errNone
}

func (s *service) inAlbum(ctx context.Context, u auth.User, album, id int64) (photo, error) {
	where, args, err := s.where(ctx, u, Filter{Album: album})
	if err != nil {
		return photo{}, err
	}
	list, err := s.query(ctx, u, "WHERE p.item_id = ? AND "+where, append([]any{id}, args...)...)
	if err != nil || len(list) == 0 {
		return photo{}, max2(err, errNone)
	}
	return list[0], nil
}

// canChange reports whether u may edit or remove photos in a library: the
// owner of a personal space, or an admin for a shared library.
func (s *service) canChange(ctx context.Context, u auth.User, library int64) (bool, error) {
	var owner *int64
	if err := s.db.QueryRowContext(ctx, `SELECT owner_id FROM libraries WHERE id = ?`, library).Scan(&owner); err != nil {
		return false, err
	}
	if owner != nil {
		return *owner == u.ID, nil
	}
	return u.Admin(), nil
}

func (s *service) changeable(ctx context.Context, u auth.User, ids []int64) ([]photo, error) {
	if len(ids) == 0 || len(ids) > 5000 {
		return nil, httpx.BadRequest("Choose between 1 and 5,000 photos.")
	}
	allowed := map[int64]bool{}
	var out []photo
	for _, id := range ids {
		p, err := s.photo(ctx, u, id)
		if err != nil {
			return nil, err
		}
		ok, seen := allowed[p.library]
		if !seen {
			if ok, err = s.canChange(ctx, u, p.library); err != nil {
				return nil, err
			}
			allowed[p.library] = ok
		}
		if !ok {
			return nil, httpx.Forbidden("Some of these photos belong to someone else, so you cannot change them.")
		}
		out = append(out, p)
	}
	return out, nil
}

// Month is one part of the timeline.
type Month struct {
	Month string `json:"month"` // YYYY-MM
	Count int    `json:"count"`
}

func (s *service) handleTimeline(w http.ResponseWriter, r *http.Request) error {
	f, err := parseFilter(r)
	if err != nil {
		return err
	}
	where, args, err := s.where(r.Context(), auth.From(r.Context()), f)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT strftime('%Y-%m', p.taken_at / 1000, 'unixepoch') AS m, count(*)`+from+`WHERE `+where+` GROUP BY m ORDER BY m DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Month{}
	for rows.Next() {
		var m Month
		if err := rows.Scan(&m.Month, &m.Count); err != nil {
			return err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// PhotoPage is part of a list of photos.
type PhotoPage struct {
	Items []Photo `json:"items"`
	Total int     `json:"total"`
}

func (s *service) handleList(w http.ResponseWriter, r *http.Request) error {
	f, err := parseFilter(r)
	if err != nil {
		return err
	}
	if m := r.URL.Query().Get("month"); m != "" {
		t, err := time.Parse("2006-01", m)
		if err != nil {
			return httpx.BadRequest("Write a month as YYYY-MM.")
		}
		start, end := t.Format(time.DateOnly), t.AddDate(0, 1, -1).Format(time.DateOnly)
		f.From, f.To = max(f.From, start), end
		if to := r.URL.Query().Get("to"); to != "" {
			f.To = min(to, end)
		}
	}
	page, err := s.list(r.Context(), auth.From(r.Context()), f, httpx.QueryInt(r, "offset", 0, 0, 1<<31-1), httpx.QueryInt(r, "limit", 200, 1, 20000))
	if err != nil {
		return err
	}
	return httpx.JSON(w, page)
}

func (s *service) list(ctx context.Context, u auth.User, f Filter, offset, limit int) (PhotoPage, error) {
	page := PhotoPage{Items: []Photo{}}
	where, args, err := s.where(ctx, u, f)
	if err != nil {
		return page, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*)`+from+`WHERE `+where, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	list, err := s.newest(ctx, u, where, args, offset, limit)
	page.Items = public(list)
	return page, err
}

// Detail is everything known about one photo.
type Detail struct {
	Photo
	Name        string   `json:"name"`
	Path        string   `json:"path"` // empty unless you may change it
	Size        int64    `json:"size"`
	LibraryID   int64    `json:"libraryId"`
	Library     string   `json:"library"`
	Exif        Exif     `json:"exif"`
	Lat         *float64 `json:"lat"`
	Lon         *float64 `json:"lon"`
	Country     string   `json:"country"`
	City        string   `json:"city"`
	Description string   `json:"description"`
	Words       string   `json:"words"` // text in the photo
	Tags        []string `json:"tags"`
	Faces       []Face   `json:"faces"`
	Albums      []Named  `json:"albums"`
	CanChange   bool     `json:"canChange"`
	CanPlay     bool     `json:"canPlay"` // the normal player can convert it
}

type Named struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (s *service) handleDetail(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	p, err := s.one(r)
	if err != nil {
		return err
	}
	d := Detail{Photo: p.Photo, LibraryID: p.library, Name: path.Base(p.file.Rel), Tags: []string{}, Albums: []Named{}}
	var exif string
	if err := s.db.QueryRowContext(ctx, `SELECT f.size, l.name, p.exif, p.lat, p.lon, p.country, p.city, p.description, p.words`+from+`WHERE p.item_id = ?`, p.ID).
		Scan(&d.Size, &d.Library, &exif, &d.Lat, &d.Lon, &d.Country, &d.City, &d.Description, &d.Words); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(exif), &d.Exif); err != nil {
		return err
	}
	if d.CanChange, err = s.canChange(ctx, u, p.library); err != nil {
		return err
	}
	if d.CanChange {
		d.Path = p.file.Rel
	}
	_, err = s.lib.Item(ctx, u, p.ID)
	d.CanPlay = err == nil
	if d.Faces, err = s.faces(ctx, p, d.CanPlay); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT tag FROM photos_tags WHERE item_id = ? ORDER BY score DESC`, p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return err
		}
		d.Tags = append(d.Tags, t)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT a.id, a.name FROM photos_albums a JOIN photos_album_items x ON x.album_id = a.id
		WHERE x.item_id = ? AND (a.owner_id = ? OR a.id IN (SELECT album_id FROM photos_album_members WHERE user_id = ?)) ORDER BY a.name`, p.ID, u.ID, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n Named
		if err := rows.Scan(&n.ID, &n.Name); err != nil {
			return err
		}
		d.Albums = append(d.Albums, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, d)
}

func (s *service) one(r *http.Request) (photo, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return photo{}, err
	}
	return s.photo(r.Context(), auth.From(r.Context()), id)
}

func (s *service) handleThumb(w http.ResponseWriter, r *http.Request) error {
	p, err := s.one(r)
	if err != nil {
		return err
	}
	return s.serveThumb(w, r, p)
}

func (s *service) serveThumb(w http.ResponseWriter, r *http.Request, p photo) error {
	file, err := s.thumb(r.Context(), p, r.PathValue("size"))
	if err != nil {
		return problem(err)
	}
	w.Header().Set("Content-Type", "image/jpeg")
	if r.URL.Query().Get("v") == p.Version {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	http.ServeContent(w, r, "", info.ModTime(), f)
	return nil
}

func problem(err error) error {
	switch {
	case offline(err):
		return httpx.Unavailable("The computer that has this photo is offline.")
	case errors.Is(err, os.ErrNotExist):
		return httpx.NotFound("This photo is no longer there. Scan the library again.")
	case errors.Is(err, media.ErrNoFFmpeg):
		return httpx.Unavailable("FFmpeg is needed to show this photo. Settings, Health says how to install it.")
	case errors.Is(err, context.Canceled):
		return err
	}
	return httpx.NotFound("This photo could not be read. The file may be damaged.")
}

var contentTypes = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".jpe": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp", ".heic": "image/heic", ".heif": "image/heif",
	".avif": "image/avif", ".bmp": "image/bmp", ".tif": "image/tiff", ".tiff": "image/tiff", ".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/mp4", ".webm": "video/webm",
	".mkv": "video/x-matroska", ".avi": "video/x-msvideo", ".3gp": "video/3gpp",
}

func (s *service) handleOriginal(w http.ResponseWriter, r *http.Request) error {
	p, err := s.one(r)
	if err != nil {
		return err
	}
	return s.serveFile(w, r, p.file)
}

func (s *service) serveFile(w http.ResponseWriter, r *http.Request, loc nodes.Location) error {
	f, info, err := s.nodes.Open(r.Context(), loc)
	if err != nil {
		return problem(err)
	}
	defer f.Close()
	ct := contentTypes[ext(loc.Rel)]
	if ct == "" {
		ct = "application/octet-stream" // never let a browser guess
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(loc.Rel)}))
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", time.UnixMilli(info.Modified), f)
	return nil
}

// handleMotion sends the video of a Live Photo or of an Android motion photo.
func (s *service) handleMotion(w http.ResponseWriter, r *http.Request) error {
	p, err := s.one(r)
	if err != nil {
		return err
	}
	if p.motionID != nil {
		var loc nodes.Location
		if err := s.db.QueryRowContext(r.Context(), `SELECT node_id, root, rel FROM files WHERE id = ?`, *p.motionID).Scan(&loc.Node, &loc.Root, &loc.Rel); err != nil {
			return err
		}
		return s.serveFile(w, r, loc)
	}
	if p.motionAt == 0 {
		return httpx.NotFound("This photo has no video.")
	}
	f, info, err := s.nodes.Open(r.Context(), p.file)
	if err != nil {
		return problem(err)
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", time.UnixMilli(info.Modified), &tail{f, p.motionAt, info.Size})
	return nil
}

// tail is the part of a file from off to the end.
type tail struct {
	io.ReadSeeker
	off, size int64
}

func (t *tail) Seek(n int64, whence int) (int64, error) {
	if whence == io.SeekEnd {
		n, whence = t.size+n, io.SeekStart
	} else if whence == io.SeekStart {
		n += t.off
	}
	at, err := t.ReadSeeker.Seek(n, whence)
	return at - t.off, err
}

// Edit changes several photos at once. Fields that are left out stay as they are.
type Edit struct {
	IDs         []int64  `json:"ids"`
	Favorite    *bool    `json:"favorite"`
	TakenAt     *int64   `json:"takenAt"` // for a single photo
	ShiftMs     *int64   `json:"shiftMs"` // for a camera whose clock was wrong
	Lat         *float64 `json:"lat"`     // together with lon
	Lon         *float64 `json:"lon"`     //
	NoPlace     bool     `json:"noPlace"` // forget the place
	Description *string  `json:"description"`
}

func (s *service) handleEdit(w http.ResponseWriter, r *http.Request) error {
	var in Edit
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if (in.Lat == nil) != (in.Lon == nil) || in.Lat != nil && (math.Abs(*in.Lat) > 90 || math.Abs(*in.Lon) > 180) {
		return httpx.BadRequest("That is not a place on Earth.")
	}
	if in.Description != nil && len(*in.Description) > 5000 {
		return httpx.BadRequest("That description is too long.")
	}
	if in.TakenAt != nil && (*in.TakenAt < -5e12 || *in.TakenAt > db.Now()+48*3600e3) || in.ShiftMs != nil && math.Abs(float64(*in.ShiftMs)) > 5e12 {
		return httpx.BadRequest("Choose a date that is not in the future.")
	}
	if len(in.IDs) == 0 || len(in.IDs) > 5000 {
		return httpx.BadRequest("Choose between 1 and 5,000 photos.")
	}
	if in.Favorite != nil {
		for _, id := range in.IDs {
			if _, err := s.photo(ctx, u, id); err != nil {
				return err
			}
		}
		if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
			q := `DELETE FROM photos_favorites WHERE user_id = ? AND item_id = ?`
			if *in.Favorite {
				q = `INSERT OR IGNORE INTO photos_favorites (user_id, item_id) VALUES (?, ?)`
			}
			for _, id := range in.IDs {
				if _, err := tx.ExecContext(ctx, q, u.ID, id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if in.TakenAt == nil && in.ShiftMs == nil && in.Lat == nil && !in.NoPlace && in.Description == nil {
		return httpx.NoContent(w)
	}
	list, err := s.changeable(ctx, u, in.IDs)
	if err != nil {
		return err
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, p := range list {
			set := []string{}
			args := []any{}
			if in.TakenAt != nil {
				set, args = append(set, "taken_at = ?, fixed_taken = ?"), append(args, *in.TakenAt, *in.TakenAt)
			} else if in.ShiftMs != nil {
				set, args = append(set, "taken_at = taken_at + ?, fixed_taken = taken_at + ?"), append(args, *in.ShiftMs, *in.ShiftMs)
			}
			if in.NoPlace {
				set = append(set, "lat = NULL, lon = NULL, fixed_lat = NULL, fixed_lon = NULL")
			} else if in.Lat != nil {
				set, args = append(set, "lat = ?, lon = ?, fixed_lat = ?, fixed_lon = ?"), append(args, *in.Lat, *in.Lon, *in.Lat, *in.Lon)
			}
			if in.Description != nil {
				set, args = append(set, "description = ?"), append(args, strings.TrimSpace(*in.Description))
			}
			if _, err := tx.ExecContext(ctx, `UPDATE photos_items SET `+strings.Join(set, ", ")+` WHERE item_id = ?`, append(args, p.ID)...); err != nil {
				return err
			}
			if err := s.settle(ctx, tx, p.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.changed()
	return httpx.NoContent(w)
}

func (s *service) changed() {
	s.hub.Publish(events.Event{Type: "photos.changed", Audience: events.Everyone})
}

// Memory is a look back at this day in an earlier year.
type Memory struct {
	Year  int     `json:"year"`
	Items []Photo `json:"items"`
}

func (s *service) handleMemories(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	today, err := time.Parse(time.DateOnly, r.URL.Query().Get("date"))
	if err != nil {
		return httpx.BadRequest("Write the date as YYYY-MM-DD.")
	}
	where, args, err := s.where(ctx, u, Filter{})
	if err != nil {
		return err
	}
	list, err := s.query(ctx, u, `WHERE `+where+` AND strftime('%m-%d', p.taken_at / 1000, 'unixepoch') = ? AND i.year < ? AND (p.dated = 1 OR p.fixed_taken IS NOT NULL) AND p.state = 1
		ORDER BY p.taken_at DESC LIMIT 500`, append(args, today.Format("01-02"), today.Year())...)
	if err != nil {
		return err
	}
	out := []Memory{}
	for _, p := range list {
		y := time.UnixMilli(p.TakenAt).UTC().Year()
		if len(out) == 0 || out[len(out)-1].Year != y {
			out = append(out, Memory{Year: y})
		}
		out[len(out)-1].Items = append(out[len(out)-1].Items, p.Photo)
	}
	return httpx.JSON(w, out)
}

// Place is a country, or a city when City is set.
type Place struct {
	Country string `json:"country"`
	Name    string `json:"name"` // of the country, in English
	City    string `json:"city"`
	Count   int    `json:"count"`
	Cover   int64  `json:"cover"`
}

// Camera is a camera or phone and how many photos it took.
type Camera struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func (s *service) handleCameras(w http.ResponseWriter, r *http.Request) error {
	where, args, err := s.where(r.Context(), auth.From(r.Context()), Filter{})
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT p.camera, count(*)`+from+`WHERE `+where+` AND p.camera <> '' GROUP BY p.camera ORDER BY count(*) DESC LIMIT 200`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Camera{}
	for rows.Next() {
		var c Camera
		if err := rows.Scan(&c.Name, &c.Count); err != nil {
			return err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handlePlaces(w http.ResponseWriter, r *http.Request) error {
	where, args, err := s.where(r.Context(), auth.From(r.Context()), Filter{Country: r.URL.Query().Get("country")})
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT p.country, p.city, count(*), max(p.item_id)`+from+`WHERE `+where+` AND p.country <> '' GROUP BY p.country, p.city ORDER BY count(*) DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	names := map[string]string{}
	for _, c := range countries() {
		names[c[0]] = c[1]
	}
	out := []Place{}
	for rows.Next() {
		var p Place
		if err := rows.Scan(&p.Country, &p.City, &p.Count, &p.Cover); err != nil {
			return err
		}
		p.Name = names[p.Country]
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}
