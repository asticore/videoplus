package music

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/nodes"
)

const (
	day   = int64(86_400_000)
	retry = 30 * day // look again for what was not found
)

type looseEnd struct {
	id, artistID       int64
	title, artist, mbz string
	year               int
	state              string
	cover              bool // it has one
	tried, coverTried  int64
}

// enrich gives albums their covers and MusicBrainz ids.
func (s *service) enrich(ctx context.Context) error {
	conf, err := s.settings(ctx)
	if err != nil {
		return err
	}
	list, err := s.looseEnds(ctx, `1`)
	if err != nil {
		return err
	}
	changed := false
	var last error
	for _, a := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		did, err := s.enrichAlbum(ctx, conf, a)
		if err != nil {
			last = err
			if conf.Online {
				conf.Online = false // the service is out of reach, but covers in files still work
			}
		}
		changed = changed || did
	}
	n, err := s.artistPictures(ctx)
	if changed || n > 0 {
		s.hub.Publish(events.Event{Type: "music.updated", Audience: events.Everyone, Data: map[string]any{}})
	}
	return errors.Join(last, err)
}

// looseEnds returns the albums with something left to find.
func (s *service) looseEnds(ctx context.Context, where string, args ...any) ([]looseEnd, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (SELECT i.id AS id, i.parent_id, i.title, a.title AS artist, i.year, coalesce(e.value, '') AS mbz, coalesce(m.state, '') AS state, coalesce(m.tried_at, 0) AS tried, coalesce(m.cover_at, 0) AS cover_at,
			EXISTS (SELECT 1 FROM item_images p WHERE p.item_id = i.id AND p.kind = 'poster') AS cover
		FROM items i JOIN libraries l ON l.id = i.library_id AND l.kind = 'music' JOIN items a ON a.id = i.parent_id
		LEFT JOIN item_external_ids e ON e.item_id = i.id AND e.source = '`+source+`' LEFT JOIN music_matches m ON m.item_id = i.id
		WHERE i.type = 'album' AND i.available = 1 AND i.title <> '`+looseAlbum+`') WHERE (NOT cover OR state = '' OR state = 'none') AND `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []looseEnd
	for rows.Next() {
		var a looseEnd
		if err := rows.Scan(&a.id, &a.artistID, &a.title, &a.artist, &a.year, &a.mbz, &a.state, &a.tried, &a.coverTried, &a.cover); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *service) enrichAlbum(ctx context.Context, conf Settings, a looseEnd) (changed bool, err error) {
	now := db.Now()
	if !a.cover && a.coverTried == 0 { // pictures inside the files come first
		if a.cover, err = s.embeddedCover(ctx, a.id); err != nil {
			s.log.Debug("no picture in the file", "album", a.title, "reason", err)
		}
		changed = a.cover
	}
	if !conf.Online {
		return changed, nil
	}
	if a.state == "" || a.state == "none" && a.tried < now-retry {
		var found *mbAlbum
		if a.mbz != "" { // the tags say which it is
			m, err := s.brainz.album(ctx, a.mbz)
			if err != nil && !errors.Is(err, errUnknown) {
				return changed, err
			}
			if err == nil {
				found = &m
			}
		}
		if found == nil {
			list, err := s.brainz.findAlbums(ctx, withoutEdition(a.title), a.artist)
			if err != nil && !errors.Is(err, errUnknown) {
				return changed, err
			}
			found = pick(list, a.title, a.artist, a.year)
		}
		if err := s.setMatch(ctx, a, found, "found"); err != nil {
			return changed, err
		}
		if found != nil {
			a.mbz, changed = found.ID, true
		}
	}
	if !a.cover && a.mbz != "" && a.coverTried < now-retry {
		ok, err := s.onlineCover(ctx, a.id, a.mbz)
		if err != nil {
			return changed, err
		}
		changed = changed || ok
		if _, err := s.db.ExecContext(ctx, `UPDATE music_matches SET cover_at = ? WHERE item_id = ?`, now, a.id); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

// setMatch stores which album on MusicBrainz an item is. nil means none.
func (s *service) setMatch(ctx context.Context, a looseEnd, m *mbAlbum, state string) error {
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if m == nil && state == "found" {
			state = "none"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO music_matches (item_id, state, tried_at) VALUES (?, ?, ?)
			ON CONFLICT DO UPDATE SET state = excluded.state, tried_at = excluded.tried_at, cover_at = 0`, a.id, state, db.Now()); err != nil {
			return err
		}
		if m == nil {
			if state == "manual" {
				_, err := tx.ExecContext(ctx, `DELETE FROM item_external_ids WHERE item_id = ? AND source = ?`, a.id, source)
				return err
			}
			return nil
		}
		extra, err := json.Marshal(map[string]string{"kind": m.kind()})
		if err != nil {
			return err
		}
		year := m.year()
		if year == 0 {
			year = a.year
		}
		if _, err := tx.ExecContext(ctx, `UPDATE items SET released = ?, year = ?, extra = ? WHERE id = ?`, m.Released, year, string(extra), a.id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO item_external_ids (item_id, source, value) VALUES (?, ?, ?) ON CONFLICT DO UPDATE SET value = excluded.value`, a.id, source, m.ID); err != nil {
			return err
		}
		for _, c := range m.Credit {
			if key(c.Name) == key(a.artist) || key(c.Artist.Name) == key(a.artist) {
				_, err := tx.ExecContext(ctx, `INSERT INTO item_external_ids (item_id, source, value) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, a.artistID, source, c.Artist.ID)
				return err
			}
		}
		return nil
	})
}

func (s *service) embeddedCover(ctx context.Context, album int64) (bool, error) {
	l, _, ok, err := s.lib.FirstFile(ctx, album)
	if err != nil || !ok {
		return false, err
	}
	t, err := s.tags(ctx, l)
	if err != nil || len(t.picture) == 0 {
		return false, err
	}
	return true, s.saveCover(ctx, album, t.picture)
}

func (s *service) onlineCover(ctx context.Context, album int64, mbz string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", online.covers+"/release-group/"+mbz+"/front-500", nil)
	if err != nil {
		return false, err
	}
	raw, _, err := fetch.Do(s.http, req)
	if fetch.Status(err) == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("Cover Art Archive: %w", err)
	}
	return true, s.saveCover(ctx, album, raw)
}

// saveCover keeps a picture in the data folder. The music folders are left as
// they are.
func (s *service) saveCover(ctx context.Context, album int64, raw []byte) error {
	ext := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/gif": ".gif"}[http.DetectContentType(raw)]
	if ext == "" {
		return errors.New("it is not a picture")
	}
	if err := os.MkdirAll(s.covers, 0o750); err != nil {
		return err
	}
	name := fmt.Sprintf("%d%s", album, ext)
	if err := os.WriteFile(filepath.Join(s.covers, name), raw, 0o640); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO item_images (item_id, kind, node_id, root, rel) VALUES (?, 'poster', ?, ?, ?)
		ON CONFLICT DO UPDATE SET node_id = excluded.node_id, root = excluded.root, rel = excluded.rel`, album, nodes.LocalID, s.covers, name)
	return err
}

// artistPictures gives artists without a picture the cover of their newest
// album.
func (s *service) artistPictures(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO item_images (item_id, kind, node_id, root, rel)
		SELECT artist, 'poster', node_id, root, rel FROM (
			SELECT a.id AS artist, p.node_id, p.root, p.rel, row_number() OVER (PARTITION BY a.id ORDER BY b.year DESC, b.id) AS n
			FROM items a JOIN libraries l ON l.id = a.library_id AND l.kind = 'music' JOIN items b ON b.parent_id = a.id AND b.available = 1 JOIN item_images p ON p.item_id = b.id AND p.kind = 'poster'
			WHERE a.type = 'artist' AND NOT EXISTS (SELECT 1 FROM item_images x WHERE x.item_id = a.id AND x.kind = 'poster')) WHERE n = 1`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// rematch is a person's choice for an album. An empty id means that it is not
// on MusicBrainz.
func (s *service) rematch(ctx context.Context, u auth.User, album int64, mbz string) error {
	item, err := s.lib.Item(ctx, u, album)
	if err != nil {
		return err
	}
	if item.Type != "album" || item.ParentID == nil {
		return sql.ErrNoRows
	}
	a := looseEnd{id: album, artistID: *item.ParentID, title: item.Title, artist: item.ParentTitle, year: item.Year}
	if mbz == "" {
		return s.setMatch(ctx, a, nil, "manual")
	}
	m, err := s.brainz.album(ctx, mbz)
	if err != nil {
		return err
	}
	if err := s.setMatch(ctx, a, &m, "manual"); err != nil {
		return err
	}
	// A cover that came from the wrong album has to go. One next to the music stays.
	var root string
	err = s.db.QueryRowContext(ctx, `SELECT root FROM item_images WHERE item_id = ? AND kind = 'poster'`, album).Scan(&root)
	if err == nil && root != s.covers {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := s.onlineCover(ctx, album, m.ID); err != nil {
		s.log.Warn("could not get the cover", "album", item.Title, "error", err)
	}
	return nil
}

// again looks albums up anew. An artist stands for all their albums and a song
// for its album. forget also drops what they were matched with.
func (s *service) again(ctx context.Context, ids []int64, forget bool) error {
	const albums = `(SELECT id FROM items WHERE id = ?1 AND type = 'album' UNION SELECT id FROM items WHERE parent_id = ?1 AND type = 'album' UNION SELECT parent_id FROM items WHERE id = ?1 AND type = 'track')`
	// An album a person called unknown to MusicBrainz stays so.
	queries := []string{`DELETE FROM music_matches WHERE item_id IN ` + albums + ` AND (state <> 'manual' OR EXISTS (SELECT 1 FROM item_external_ids e WHERE e.item_id = music_matches.item_id AND e.source = '` + source + `'))`}
	if forget {
		queries = []string{`DELETE FROM music_matches WHERE item_id IN ` + albums, `DELETE FROM item_external_ids WHERE source = '` + source + `' AND item_id IN ` + albums}
	}
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, id := range ids {
			for _, q := range queries {
				if _, err := tx.ExecContext(ctx, q, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	select {
	case s.poke <- struct{}{}:
	default:
	}
	return nil
}
