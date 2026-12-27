package photos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

// Space is a photo library: shared, or personal to one account.
type Space struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Mine      bool    `json:"mine"`
	Owner     string  `json:"owner"` // empty for a shared library
	Count     int     `json:"count"`
	CanChange bool    `json:"canChange"`
	Partners  []int64 `json:"partners"` // who can see my personal space
}

// Partners are the accounts that can see a personal space.
type Partners struct {
	Users []int64 `json:"users"`
}

const uploadsKey = "photos.uploads"

func (s *service) uploadsRoot(ctx context.Context) (string, error) {
	return settings.Get(ctx, s.db, uploadsKey, filepath.Join(s.data, "library"))
}

// Storage is where personal spaces are kept. Each gets a folder in it.
type Storage struct {
	Folder string `json:"folder"`
}

func (s *service) handleStorage(w http.ResponseWriter, r *http.Request) error {
	root, err := s.uploadsRoot(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, Storage{root})
}

// handleSetStorage only counts for spaces that start later, because moving
// someone's photos is not something to do behind their back.
func (s *service) handleSetStorage(w http.ResponseWriter, r *http.Request) error {
	var in Storage
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	in.Folder = filepath.Clean(strings.TrimSpace(in.Folder))
	if !filepath.IsAbs(in.Folder) {
		return httpx.BadRequest("Choose a folder on the main computer.")
	}
	if err := os.MkdirAll(in.Folder, 0o750); err != nil {
		return httpx.BadRequest("That folder cannot be used: %v", err)
	}
	test, err := os.CreateTemp(in.Folder, ".videoplus-test-")
	if err != nil {
		return httpx.BadRequest("Video Plus is not allowed to write in that folder.")
	}
	if err := errors.Join(test.Close(), os.Remove(test.Name())); err != nil {
		return err
	}
	if err := settings.Set(r.Context(), s.db, uploadsKey, in.Folder); err != nil {
		return err
	}
	return httpx.JSON(w, in)
}

func (s *service) handleSpaces(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	where, args := u.LibraryFilter("l.id")
	rows, err := s.db.QueryContext(ctx, `SELECT l.id, l.name, l.owner_id, coalesce(o.name, ''), (SELECT count(*) FROM items i WHERE i.library_id = l.id AND i.available = 1)
		FROM libraries l LEFT JOIN users o ON o.id = l.owner_id WHERE l.kind = ? AND `+where+` ORDER BY l.owner_id IS NOT ?, l.owner_id IS NOT NULL, l.name`,
		append(append([]any{kindID}, args...), u.ID)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Space{}
	for rows.Next() {
		sp := Space{Partners: []int64{}}
		var owner *int64
		if err := rows.Scan(&sp.ID, &sp.Name, &owner, &sp.Owner, &sp.Count); err != nil {
			return err
		}
		sp.Mine = owner != nil && *owner == u.ID
		sp.CanChange = sp.Mine || owner == nil && u.Admin()
		out = append(out, sp)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range out {
		if out[i].Mine {
			if out[i].Partners, err = queryIDs(ctx, s.db, `SELECT user_id FROM user_libraries WHERE library_id = ? AND user_id <> ? ORDER BY user_id`, out[i].ID, u.ID); err != nil {
				return err
			}
		}
	}
	return httpx.JSON(w, out)
}

// personal finds a user's own space and makes it the first time.
func (s *service) personal(ctx context.Context, u auth.User) (id int64, root string, err error) {
	if u.Role == auth.RoleGuest {
		return 0, "", httpx.Forbidden("Guest accounts cannot keep photos here.")
	}
	s.making[0].Lock() // two uploads at once must not make two spaces
	defer s.making[0].Unlock()
	find := func() error {
		return s.db.QueryRowContext(ctx, `SELECT l.id, p.path FROM libraries l JOIN library_paths p ON p.library_id = l.id WHERE l.owner_id = ? AND l.kind = ? AND p.node_id = ? ORDER BY l.id, p.path LIMIT 1`,
			u.ID, kindID, nodes.LocalID).Scan(&id, &root)
	}
	if err = find(); err != sql.ErrNoRows {
		return id, root, err
	}
	base, err := s.uploadsRoot(ctx)
	if err != nil {
		return 0, "", err
	}
	folder := filepath.Join(base, strings.TrimSpace(fmt.Sprintf("%d %s", u.ID, tidyName(u.Name))))
	if err := os.MkdirAll(folder, 0o750); err != nil {
		return 0, "", httpx.Unavailable("Could not make a folder for your photos: %v. An admin can choose another folder under Settings, Photos.", err)
	}
	if _, err := s.lib.Create(ctx, library.LibraryInput{Name: u.Name + "'s photos", Kind: kindID, Folders: []library.Folder{{NodeID: nodes.LocalID, Path: folder}}}, &u.ID); err != nil {
		return 0, "", err
	}
	return id, root, find()
}

// tidyName keeps what is safe in a file name on every system.
func tidyName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, s)
	return strings.Trim(s, ". ")
}

func (s *service) handleMine(w http.ResponseWriter, r *http.Request) error {
	if _, _, err := s.personal(r.Context(), auth.From(r.Context())); err != nil {
		return err
	}
	return s.handleSpaces(w, r)
}

func (s *service) handlePartners(w http.ResponseWriter, r *http.Request) error {
	var in Partners
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	id, _, err := s.personal(ctx, u)
	if err != nil {
		return err
	}
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_libraries WHERE library_id = ?`, id); err != nil {
			return err
		}
		for _, p := range in.Users {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO user_libraries (user_id, library_id) SELECT id, ? FROM users WHERE id = ? AND id <> ?`, id, p, u.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.changed()
	return httpx.NoContent(w)
}

// handleAccounts lists who things can be shared with.
func (s *service) handleAccounts(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	out := []Named{}
	if u.Role == auth.RoleGuest {
		return httpx.JSON(w, out)
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name FROM users WHERE id <> ? ORDER BY name`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n Named
		if err := rows.Scan(&n.ID, &n.Name); err != nil {
			return err
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}
