package photos

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// Link opens an album without an account.
type Link struct {
	ID        int64  `json:"id"`
	URL       string `json:"url"` // starts with / when the server's own address is not set
	Upload    bool   `json:"upload"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt *int64 `json:"expiresAt"`
}

type LinkInput struct {
	Upload bool `json:"upload"` // to send photos instead of looking at them
	Days   int  `json:"days"`   // 0 for no end
}

// LinkPage is what someone with a link sees.
type LinkPage struct {
	Album  string  `json:"album"`
	Owner  string  `json:"owner"`
	Upload bool    `json:"upload"`
	Items  []Photo `json:"items"`
}

//go:embed link.html
var linkPage []byte

const (
	linkFileLimit  = 4 << 30
	linkTotalLimit = 50 << 30
)

func (s *service) handleLinks(w http.ResponseWriter, r *http.Request) error {
	a, err := s.own(r)
	if err != nil {
		return err
	}
	return s.sendLinks(w, r, a.ID)
}

func (s *service) sendLinks(w http.ResponseWriter, r *http.Request, album int64) error {
	base, err := settings.Get(r.Context(), s.db, settings.PublicURL, "")
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, token, upload, created_at, expires_at FROM photos_links WHERE album_id = ? ORDER BY id`, album)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Link{}
	for rows.Next() {
		var l Link
		var token string
		if err := rows.Scan(&l.ID, &token, &l.Upload, &l.CreatedAt, &l.ExpiresAt); err != nil {
			return err
		}
		l.URL = base + "/api/photos/link/" + token
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleNewLink(w http.ResponseWriter, r *http.Request) error {
	a, err := s.own(r)
	if err != nil {
		return err
	}
	var in LinkInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.Upload && a.rule != nil {
		return httpx.BadRequest("An automatic album chooses its own photos, so nobody can send photos to it.")
	}
	if in.Days < 0 || in.Days > 3650 {
		return httpx.BadRequest("Choose how long the link works.")
	}
	raw := make([]byte, 24)
	rand.Read(raw)
	var expires *int64
	if in.Days > 0 {
		t := time.Now().AddDate(0, 0, in.Days).UnixMilli()
		expires = &t
	}
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO photos_links (token, album_id, upload, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`, base64.RawURLEncoding.EncodeToString(raw), a.ID, in.Upload, db.Now(), expires); err != nil {
		return err
	}
	return s.sendLinks(w, r, a.ID)
}

func (s *service) handleDeleteLink(w http.ResponseWriter, r *http.Request) error {
	a, err := s.own(r)
	if err != nil {
		return err
	}
	id, err := httpx.ID(r, "link")
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM photos_links WHERE id = ? AND album_id = ?`, id, a.ID); err != nil {
		return err
	}
	return s.sendLinks(w, r, a.ID)
}

type openLink struct {
	id     int64
	album  Album
	owner  auth.User
	upload bool
}

// link finds the album behind a link. What it shows is what its owner sees.
func (s *service) link(r *http.Request) (openLink, error) {
	var l openLink
	var album, owner int64
	gone := httpx.NotFound("This link does not work any more. Ask for a new one.")
	err := s.db.QueryRowContext(r.Context(), `SELECT k.id, k.album_id, k.upload, a.owner_id FROM photos_links k JOIN photos_albums a ON a.id = k.album_id
		WHERE k.token = ? AND (k.expires_at IS NULL OR k.expires_at > ?)`, r.PathValue("token"), db.Now()).Scan(&l.id, &album, &l.upload, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return l, gone
	}
	if err != nil {
		return l, err
	}
	if l.owner, err = s.user(r.Context(), owner); err != nil {
		return l, err
	}
	l.album, err = s.album(r.Context(), l.owner, album)
	return l, err
}

func (s *service) handleLinkPage(w http.ResponseWriter, r *http.Request) error {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Referrer-Policy", "no-referrer") // the address is the key
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self' blob:; media-src 'self'; connect-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; form-action 'none'; base-uri 'none'")
	_, err := w.Write(linkPage)
	return err
}

func (s *service) handleLinkItems(w http.ResponseWriter, r *http.Request) error {
	l, err := s.link(r)
	if err != nil {
		return err
	}
	out := LinkPage{Album: l.album.Name, Owner: l.album.Owner, Upload: l.upload, Items: []Photo{}}
	if !l.upload {
		page, err := s.list(r.Context(), l.owner, Filter{Album: l.album.ID}, 0, 5000)
		if err != nil {
			return err
		}
		out.Items = page.Items
		for i := range out.Items {
			out.Items[i].Favorite = false
		}
	}
	return httpx.JSON(w, out)
}

func (s *service) linked(r *http.Request) (photo, error) {
	l, err := s.link(r)
	if err != nil {
		return photo{}, err
	}
	id, err := httpx.ID(r, "id")
	if err != nil {
		return photo{}, err
	}
	if l.upload {
		return photo{}, errNone
	}
	return s.inAlbum(r.Context(), l.owner, l.album.ID, id)
}

func (s *service) handleLinkThumb(w http.ResponseWriter, r *http.Request) error {
	p, err := s.linked(r)
	if err != nil {
		return err
	}
	return s.serveThumb(w, r, p)
}

// handleLinkVideo sends a video without the place and other details that the
// camera saved in it. Pictures lose theirs when they are made smaller.
func (s *service) handleLinkVideo(w http.ResponseWriter, r *http.Request) error {
	p, err := s.linked(r)
	if err != nil {
		return err
	}
	if !p.Video {
		return errNone
	}
	final := filepath.Join(s.cache, "large", "clean", strconv.FormatInt(p.ID, 10)+"-"+p.Version+".mp4")
	if _, err := os.Stat(final); err != nil {
		if err := s.clean(r.Context(), p, final); err != nil {
			return problem(err)
		}
	}
	f, err := os.Open(final)
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

func (s *service) clean(ctx context.Context, p photo, final string) error {
	lock := &s.making[p.ID%int64(len(s.making))]
	lock.Lock()
	defer lock.Unlock()
	if _, err := os.Stat(final); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o750); err != nil {
		return err
	}
	in, err := s.nodes.Input(ctx, p.file)
	if err != nil {
		return err
	}
	tmp := final + ".part.mp4"
	defer os.Remove(tmp)
	if err := s.media.RunLong(ctx, "-i", in, "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", "-map_metadata", "-1", "-map_chapters", "-1", "-movflags", "+faststart", "file:"+tmp); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

func (s *service) handleLinkUpload(w http.ResponseWriter, r *http.Request) error {
	l, err := s.link(r)
	if err != nil {
		return err
	}
	if !l.upload {
		return httpx.Forbidden("This link is only for looking at photos.")
	}
	ctx := r.Context()
	size := r.ContentLength
	if size <= 0 || size > linkFileLimit {
		return httpx.BadRequest("Send files of at most 4 GB.")
	}
	// Room is claimed first, so many uploads at once cannot go over the limit.
	res, err := s.db.ExecContext(ctx, `UPDATE photos_links SET received = received + ?1 WHERE id = ?2 AND received + ?1 <= ?3`, size, l.id, int64(linkTotalLimit))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.Conflict("This link has received as much as it can. Ask %s for a new one.", l.album.Owner)
	}
	kept := false
	defer func() { // give the room back when nothing new was stored
		if !kept {
			if _, err := s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE photos_links SET received = received - ? WHERE id = ?`, size, l.id); err != nil {
				s.log.Error("could not release upload room", "error", err)
			}
		}
	}()
	lib, root, err := s.personal(ctx, l.owner)
	if err != nil {
		return err
	}
	modified, _ := strconv.ParseInt(r.URL.Query().Get("modified"), 10, 64)
	if modified < 0 || modified > math.MaxInt64/2 {
		modified = 0
	}
	saved, err := s.store(ctx, incoming{lib: lib, root: root, name: r.URL.Query().Get("name"), modified: modified, body: r.Body, size: size, limit: linkFileLimit, note: note{Albums: []int64{l.album.ID}}})
	if err != nil {
		return err
	}
	kept = true
	return httpx.JSON(w, saved)
}
