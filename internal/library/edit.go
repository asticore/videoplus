package library

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
)

// Bits of items.edited, see the migration.
const (
	lockTitle = 1 << iota
	lockSort
	lockYear
	lockOverview
	lockGenres
	lockReleased
	lockRating
	lockStudios
	lockOriginal
	lockTagline
)

// DetailsInput is everything a person can change about an item by hand.
type DetailsInput struct {
	Title       string   `json:"title"`
	SortTitle   string   `json:"sortTitle"` // empty to follow the title
	Year        int      `json:"year"`
	Overview    string   `json:"overview"`
	Genres      []string `json:"genres"`
	Tags        []string `json:"tags"`
	Collections []string `json:"collections"` // series and other shared collections

	// Leave these out to keep what is there.
	OriginalTitle *string   `json:"originalTitle"`
	Tagline       *string   `json:"tagline"`
	Rating        *string   `json:"rating"`   // content rating, such as PG-13
	Released      *string   `json:"released"` // YYYY-MM-DD
	Studios       *[]string `json:"studios"`
}

func (in DetailsInput) check() error {
	if in.Title == "" {
		return httpx.BadRequest("Give it a title.")
	}
	if in.Year < 0 || in.Year > 3000 {
		return httpx.BadRequest("That year does not look right.")
	}
	if in.Released != nil && *in.Released != "" {
		if _, err := time.Parse(time.DateOnly, *in.Released); err != nil {
			return httpx.BadRequest("Write the release date as YYYY-MM-DD.")
		}
	}
	return nil
}

func clean(values []string) []string {
	out := []string{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v != "" && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, v) }) {
			out = append(out, v)
		}
	}
	return out
}

func strs(ctx context.Context, q db.Querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

const (
	tagsQuery        = `SELECT value FROM item_tags WHERE item_id = ? AND kind = ? ORDER BY value`
	collectionsQuery = `SELECT c.name FROM collection_items x JOIN collections c ON c.id = x.collection_id
		WHERE x.item_id = ? AND c.kind = 'collection' AND c.owner_id IS NULL ORDER BY c.name`
)

// handleDetails saves hand edits. A field that changed is locked, so scans and
// metadata providers leave it alone from then on.
func (s *Service) handleDetails(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in DetailsInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	item, err := s.Item(ctx, auth.From(ctx), id)
	if err != nil {
		return err
	}
	in.Title, in.Overview = strings.TrimSpace(in.Title), strings.TrimSpace(in.Overview)
	in.Genres, in.Tags, in.Collections = clean(in.Genres), clean(in.Tags), clean(in.Collections)
	if err := in.check(); err != nil {
		return err
	}
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var lock int
		var oldSort string
		if err := tx.QueryRowContext(ctx, `SELECT edited, sort_title FROM items WHERE id = ?`, id).Scan(&lock, &oldSort); err != nil {
			return err
		}
		genres, err := strs(ctx, tx, tagsQuery, id, "genre")
		if err != nil {
			return err
		}
		if in.Title != item.Title {
			lock |= lockTitle
		}
		sorted := SortTitle(in.Title)
		switch typed := strings.TrimSpace(in.SortTitle); {
		case typed == "":
			lock &^= lockSort
			if lock&lockTitle != 0 {
				lock |= lockSort // or a scan would sort by the name it found
			}
		case typed != oldSort:
			sorted, lock = SortTitle(typed), lock|lockSort
		case lock&lockSort != 0:
			sorted = oldSort
		}
		if in.Year != item.Year {
			lock |= lockYear
		}
		if in.Overview != item.Overview {
			lock |= lockOverview
		}
		slices.Sort(genres)
		if now := slices.Sorted(slices.Values(in.Genres)); !slices.Equal(now, genres) {
			lock |= lockGenres
		}
		// Open the locks, write, then lock: see the triggers in the migration.
		if _, err := tx.ExecContext(ctx, `UPDATE items SET edited = 0 WHERE id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE items SET title = ?, sort_title = ?, year = ?, overview = ? WHERE id = ?`, in.Title, sorted, in.Year, in.Overview, id); err != nil {
			return err
		}
		for _, f := range []struct {
			column string
			to     *string
			bit    int
		}{{"original_title", in.OriginalTitle, lockOriginal}, {"tagline", in.Tagline, lockTagline}, {"rating", in.Rating, lockRating}, {"released", in.Released, lockReleased}} {
			if f.to == nil {
				continue
			}
			res, err := tx.ExecContext(ctx, `UPDATE items SET `+f.column+` = ?1 WHERE id = ?2 AND `+f.column+` <> ?1`, strings.TrimSpace(*f.to), id)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				lock |= f.bit
			}
		}
		if err := setTags(ctx, tx, id, "genre", in.Genres); err != nil {
			return err
		}
		if err := setTags(ctx, tx, id, "tag", in.Tags); err != nil {
			return err
		}
		if in.Studios != nil {
			old, err := strs(ctx, tx, tagsQuery, id, "studio")
			if err != nil {
				return err
			}
			studios := clean(*in.Studios)
			if now := slices.Sorted(slices.Values(studios)); !slices.Equal(now, old) {
				lock |= lockStudios
				if err := setTags(ctx, tx, id, "studio", studios); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE items SET edited = ? WHERE id = ?`, lock, id); err != nil {
			return err
		}
		return setCollections(ctx, tx, id, in.Collections)
	})
	if err != nil {
		return err
	}
	s.hub.Publish(events.Event{Type: "metadata.updated", Audience: events.Everyone, Data: map[string]int64{"libraryId": item.LibraryID}})
	return httpx.NoContent(w)
}

// setTags replaces an item's values of one kind. The locks must be open.
func setTags(ctx context.Context, tx *sql.Tx, item int64, kind string, values []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM item_tags WHERE item_id = ? AND kind = ?`, item, kind); err != nil {
		return err
	}
	for _, v := range values {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO item_tags (item_id, kind, value) VALUES (?, ?, ?)`, item, kind, v); err != nil {
			return err
		}
	}
	return nil
}

// setCollections puts an item in the named shared collections and takes it out
// of the others. A collection itself is never removed here.
func setCollections(ctx context.Context, tx *sql.Tx, item int64, names []string) error {
	have, err := strs(ctx, tx, collectionsQuery, item)
	if err != nil {
		return err
	}
	const shared = `kind = 'collection' AND owner_id IS NULL AND rules = '' AND name = ? COLLATE NOCASE`
	for _, name := range have {
		if slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE item_id = ? AND collection_id IN (SELECT id FROM collections WHERE `+shared+`)`, item, name); err != nil {
			return err
		}
	}
	for _, name := range names {
		if slices.ContainsFunc(have, func(n string) bool { return strings.EqualFold(n, name) }) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO collections (name, kind, created_at) SELECT ?1, 'collection', ?2
			WHERE NOT EXISTS (SELECT 1 FROM collections WHERE kind = 'collection' AND owner_id IS NULL AND name = ?1 COLLATE NOCASE)`, name, db.Now()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO collection_items (collection_id, item_id, position)
			SELECT c.id, ?2, (SELECT coalesce(max(position), 0) + 1 FROM collection_items WHERE collection_id = c.id)
			FROM collections c WHERE `+strings.Replace(shared, "?", "?1", 1)+` ORDER BY c.id LIMIT 1`, name, item); err != nil {
			return err
		}
	}
	return nil
}
