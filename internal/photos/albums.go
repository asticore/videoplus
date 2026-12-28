package photos

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// Album is a set of photos picked by hand, or chosen by a rule.
type Album struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	OwnerID   int64    `json:"ownerId"`
	Owner     string   `json:"owner"`
	Mine      bool     `json:"mine"`
	CanAdd    bool     `json:"canAdd"`
	Rule      *Filter  `json:"rule"` // null for an album picked by hand
	Count     int      `json:"count"`
	Cover     *Photo   `json:"cover"`
	Members   []Member `json:"members"` // empty unless it is yours
	CreatedAt int64    `json:"createdAt"`

	rule    *Filter
	coverID *int64
}

type Member struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	CanAdd bool   `json:"canAdd"`
}

type AlbumInput struct {
	Name  string  `json:"name"`
	Rule  *Filter `json:"rule"`
	Cover *int64  `json:"cover"`
	IDs   []int64 `json:"ids"` // only when making one
}

type IDs struct {
	IDs []int64 `json:"ids"`
}

type Members struct {
	Members []Member `json:"members"`
}

const albumColumns = `SELECT a.id, a.name, a.owner_id, o.name, a.rule, a.cover_id, a.created_at,
	a.owner_id = ?1 OR coalesce((SELECT can_add FROM photos_album_members WHERE album_id = a.id AND user_id = ?1), 0)
	FROM photos_albums a JOIN users o ON o.id = a.owner_id WHERE (a.owner_id = ?1 OR a.id IN (SELECT album_id FROM photos_album_members WHERE user_id = ?1))`

func (s *service) albums(ctx context.Context, u auth.User, more string, args ...any) ([]Album, error) {
	rows, err := s.db.QueryContext(ctx, albumColumns+more, append([]any{u.ID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Album{}
	for rows.Next() {
		a := Album{Members: []Member{}}
		var rule string
		if err := rows.Scan(&a.ID, &a.Name, &a.OwnerID, &a.Owner, &rule, &a.coverID, &a.CreatedAt, &a.CanAdd); err != nil {
			return nil, err
		}
		a.Mine = a.OwnerID == u.ID
		if a.rule, err = parseRule(rule); err != nil {
			return nil, err
		}
		if a.rule != nil {
			a.CanAdd = false
			if a.Mine {
				copied := *a.rule
				a.Rule = &copied
			} else {
				a.Rule = &Filter{} // the owner's rule can name people
			}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *service) album(ctx context.Context, u auth.User, id int64) (Album, error) {
	list, err := s.albums(ctx, u, ` AND a.id = ?2`, id)
	if err != nil {
		return Album{}, err
	}
	if len(list) == 0 {
		return Album{}, httpx.NotFound("That album was not found.")
	}
	return list[0], nil
}

func (s *service) fill(ctx context.Context, u auth.User, a *Album) error {
	where, args, err := s.where(ctx, u, Filter{Album: a.ID})
	if err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*)`+from+`WHERE `+where, args...).Scan(&a.Count); err != nil {
		return err
	}
	// The chosen cover, else the newest photo that has a picture, else any.
	var cover []photo
	if a.coverID != nil {
		if cover, err = s.query(ctx, u, `WHERE p.item_id = ? AND `+where, append([]any{*a.coverID}, args...)...); err != nil {
			return err
		}
	}
	for _, more := range []string{" AND p.state = 1", ""} {
		if len(cover) == 0 && a.Count > 0 {
			if cover, err = s.newest(ctx, u, where+more, args, 0, 1); err != nil {
				return err
			}
		}
	}
	if len(cover) > 0 {
		a.Cover = &cover[0].Photo
	}
	if !a.Mine {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT u.id, u.name, m.can_add FROM photos_album_members m JOIN users u ON u.id = m.user_id WHERE m.album_id = ? ORDER BY u.name`, a.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.ID, &m.Name, &m.CanAdd); err != nil {
			return err
		}
		a.Members = append(a.Members, m)
	}
	return rows.Err()
}

func (s *service) handleAlbums(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	list, err := s.albums(ctx, u, ` ORDER BY a.created_at DESC`)
	if err != nil {
		return err
	}
	for i := range list {
		if err := s.fill(ctx, u, &list[i]); err != nil {
			return err
		}
	}
	return httpx.JSON(w, list)
}

func (s *service) handleAlbum(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	return s.sendAlbum(w, r, id)
}

func (s *service) sendAlbum(w http.ResponseWriter, r *http.Request, id int64) error {
	u := auth.From(r.Context())
	a, err := s.album(r.Context(), u, id)
	if err != nil {
		return err
	}
	if err := s.fill(r.Context(), u, &a); err != nil {
		return err
	}
	return httpx.JSON(w, a)
}

func (in *AlbumInput) check() (string, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 200 {
		return "", httpx.BadRequest("Give the album a name.")
	}
	if in.Rule == nil {
		return "", nil
	}
	in.Rule.Album = 0
	if err := in.Rule.check(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(in.Rule)
	if err == nil && string(raw) == "{}" {
		return "", httpx.BadRequest("Choose at least one thing the photos have in common.")
	}
	return string(raw), err
}

func (s *service) handleNewAlbum(w http.ResponseWriter, r *http.Request) error {
	var in AlbumInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if u.Role == auth.RoleGuest {
		return httpx.Forbidden("Guest accounts cannot make albums.")
	}
	rule, err := in.check()
	if err != nil {
		return err
	}
	var id int64
	if err := s.db.QueryRowContext(ctx, `INSERT INTO photos_albums (owner_id, name, rule, created_at) VALUES (?, ?, ?, ?) RETURNING id`, u.ID, in.Name, rule, db.Now()).Scan(&id); err != nil {
		return err
	}
	if len(in.IDs) > 0 && rule == "" {
		if err := s.addTo(ctx, u, id, in.IDs); err != nil {
			return err
		}
	}
	return s.sendAlbum(w, r, id)
}

// own finds an album that belongs to the person asking.
func (s *service) own(r *http.Request) (Album, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return Album{}, err
	}
	a, err := s.album(r.Context(), auth.From(r.Context()), id)
	if err == nil && !a.Mine {
		err = httpx.Forbidden("Only %s can change this album.", a.Owner)
	}
	return a, err
}

func (s *service) handleEditAlbum(w http.ResponseWriter, r *http.Request) error {
	a, err := s.own(r)
	if err != nil {
		return err
	}
	var in AlbumInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	rule, err := in.check()
	if err != nil {
		return err
	}
	if (a.rule == nil) != (in.Rule == nil) {
		return httpx.BadRequest("An album stays either automatic or picked by hand. Make a new one instead.")
	}
	if in.Cover == nil {
		in.Cover = a.coverID
	}
	if _, err := s.db.ExecContext(r.Context(), `UPDATE photos_albums SET name = ?, rule = ?, cover_id = (SELECT id FROM items WHERE id = ?) WHERE id = ?`, in.Name, rule, in.Cover, a.ID); err != nil {
		return err
	}
	return s.sendAlbum(w, r, a.ID)
}

func (s *service) handleDeleteAlbum(w http.ResponseWriter, r *http.Request) error {
	a, err := s.own(r)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM photos_albums WHERE id = ?`, a.ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) addTo(ctx context.Context, u auth.User, album int64, ids []int64) error {
	if len(ids) > 5000 {
		return httpx.BadRequest("Add at most 5,000 photos at once.")
	}
	for _, id := range ids {
		// Seeing a photo through someone's album does not allow passing it on.
		where, args := u.LibraryFilter("i.library_id")
		list, err := s.query(ctx, u, "WHERE p.item_id = ? AND "+where, append([]any{id}, args...)...)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return errNone
		}
	}
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO photos_album_items (album_id, item_id, added_by, added_at) VALUES (?, ?, ?, ?)`, album, id, u.ID, db.Now()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *service) handleAlbumAdd(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in IDs
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u := auth.From(r.Context())
	a, err := s.album(r.Context(), u, id)
	if err != nil {
		return err
	}
	if !a.CanAdd || a.rule != nil {
		return httpx.Forbidden("You cannot add photos to this album.")
	}
	if err := s.addTo(r.Context(), u, id, in.IDs); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// handleAlbumRemove takes photos out of an album. The photos themselves stay.
func (s *service) handleAlbumRemove(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in IDs
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	a, err := s.album(ctx, u, id)
	if err != nil {
		return err
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, item := range in.IDs { // others can only take back what they added
			if _, err := tx.ExecContext(ctx, `DELETE FROM photos_album_items WHERE album_id = ? AND item_id = ? AND (? OR added_by = ?)`, id, item, a.Mine, u.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleMembers(w http.ResponseWriter, r *http.Request) error {
	a, err := s.own(r)
	if err != nil {
		return err
	}
	var in Members
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	in.Members = slices.DeleteFunc(in.Members, func(m Member) bool { return m.ID == a.OwnerID })
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM photos_album_members WHERE album_id = ?`, a.ID); err != nil {
			return err
		}
		for _, m := range in.Members {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO photos_album_members (album_id, user_id, can_add) SELECT ?, id, ? FROM users WHERE id = ?`, a.ID, m.CanAdd && a.rule == nil, m.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return s.sendAlbum(w, r, a.ID)
}
