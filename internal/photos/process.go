package photos

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

// Progress says what the server is doing with new photos.
type Progress struct {
	Stage string `json:"stage"` // "", reading, checking or ai
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

func (s *service) report(p Progress) {
	s.mu.Lock()
	same := s.progress == p
	s.progress = p
	s.mu.Unlock()
	if !same {
		s.hub.Publish(events.Event{Type: "photos.progress", Audience: events.Everyone, Data: p})
	}
}

// work brings everything up to date and returns when there is nothing to do.
func (s *service) work(ctx context.Context) error {
	defer s.report(Progress{})
	if err := s.sync(ctx); err != nil {
		return err
	}
	if err := s.each(ctx, "reading", `SELECT item_id FROM photos_items p JOIN items i ON i.id = p.item_id WHERE p.state = 0 AND i.available = 1 ORDER BY p.taken_at DESC`, cap(s.decoding), s.read); err != nil {
		return err
	}
	if err := s.each(ctx, "checking", `SELECT p.item_id FROM photos_items p JOIN items i ON i.id = p.item_id JOIN files f ON f.id = p.file_id WHERE p.sha256 = '' AND i.available = 1
		AND f.size IN (SELECT f.size FROM photos_items p JOIN files f ON f.id = p.file_id JOIN items i ON i.id = p.item_id WHERE i.available = 1 GROUP BY f.size HAVING count(*) > 1)`, 1, s.hashFile); err != nil {
		return err
	}
	if err := s.prune(); err != nil {
		return err
	}
	return s.ai.work(ctx)
}

// each runs fn for every id, a few at a time. A photo on a computer that is
// offline is left for later.
func (s *service) each(ctx context.Context, stage, query string, workers int, fn func(context.Context, int64) error) error {
	ids, err := queryIDs(ctx, s.db, query)
	if err != nil || len(ids) == 0 {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	next := make(chan int64)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for id := range next {
				if err := fn(ctx, id); err != nil && !offline(err) && !errors.Is(err, media.ErrNoFFmpeg) {
					cancel(err)
				}
			}
		})
	}
	last := time.Now()
	s.report(Progress{stage, 0, len(ids)})
loop:
	for i, id := range ids {
		if time.Since(last) > 2*time.Second {
			last = time.Now()
			s.report(Progress{stage, i, len(ids)})
		}
		select {
		case next <- id:
		case <-ctx.Done():
			break loop
		}
	}
	close(next)
	wg.Wait()
	s.hub.Publish(events.Event{Type: "photos.changed", Audience: events.Everyone})
	return context.Cause(ctx)
}

func queryIDs(ctx context.Context, q db.Querier, query string, args ...any) ([]int64, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type part struct {
	id       int64
	rel, sig string
	modified int64
}

// shot is an item with its files, as the scanner left it.
type shot struct {
	item  int64
	have  string
	parts []part
}

func rank(p part) int {
	switch {
	case isVideo(p.rel):
		return 2
	case isRaw(p.rel):
		return 1
	}
	return 0
}

// sync adds a row for each new photo, so it is on the timeline at once, and
// marks photos whose files have changed.
func (s *service) sync(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, coalesce(p.sig, ''), f.id, f.rel, f.id || ':' || f.size || ':' || f.modified_at, f.modified_at
		FROM items i JOIN libraries l ON l.id = i.library_id JOIN item_files x ON x.item_id = i.id JOIN files f ON f.id = x.file_id LEFT JOIN photos_items p ON p.item_id = i.id
		WHERE l.kind = ? AND f.missing_at IS NULL ORDER BY i.id, f.id`, kindID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var changed []shot
	var cur shot
	flush := func() {
		if len(cur.parts) == 0 {
			return
		}
		slices.SortStableFunc(cur.parts, func(a, b part) int { return rank(a) - rank(b) })
		sig := ""
		for _, p := range cur.parts {
			sig += p.sig + " "
		}
		if sig != cur.have {
			cur.have = sig
			changed = append(changed, cur)
		}
	}
	for rows.Next() {
		var item int64
		var have string
		var p part
		if err := rows.Scan(&item, &have, &p.id, &p.rel, &p.sig, &p.modified); err != nil {
			return err
		}
		if item != cur.item {
			flush()
			cur = shot{item: item, have: have}
		}
		cur.parts = append(cur.parts, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	flush()
	for batch := range slices.Chunk(changed, 500) {
		if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
			for _, c := range batch {
				main := c.parts[0]
				var motion *int64
				if last := c.parts[len(c.parts)-1]; rank(last) == 2 && rank(main) < 2 {
					motion = &last.id
				}
				taken, ok := dateInName(main.rel)
				if !ok {
					taken = wall(time.UnixMilli(main.modified))
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO photos_items (item_id, file_id, motion_id, sig, taken_at, video, raw) VALUES (?, ?, ?, ?, ?, ?, ?)
					ON CONFLICT DO UPDATE SET file_id = excluded.file_id, motion_id = excluded.motion_id, sig = excluded.sig, state = 0, ai = 0, sha256 = '',
						video = excluded.video, raw = excluded.raw`,
					c.item, main.id, motion, c.have, taken.UnixMilli(), rank(main) == 2, slices.ContainsFunc(c.parts, func(p part) bool { return isRaw(p.rel) })); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if len(changed) > 0 {
		s.hub.Publish(events.Event{Type: "photos.changed", Audience: events.Everyone})
	}
	return nil
}

// note is what an import or upload knows about a file.
type note struct {
	Taken       int64   `json:"taken,omitempty"`
	Lat         float64 `json:"lat,omitempty"`
	Lon         float64 `json:"lon,omitempty"`
	Description string  `json:"description,omitempty"`
	Favorite    int64   `json:"favorite,omitempty"` // the user
	Albums      []int64 `json:"albums,omitempty"`
	AddedBy     *int64  `json:"addedBy,omitempty"`
}

// read fills in one photo's details and makes its small picture.
func (s *service) read(ctx context.Context, id int64) error {
	var loc nodes.Location
	var lib int64
	var video bool
	var file, modified int64
	err := s.db.QueryRowContext(ctx, `SELECT f.id, f.node_id, f.root, f.rel, f.modified_at, f.library_id, p.video FROM photos_items p JOIN files f ON f.id = p.file_id WHERE p.item_id = ?`, id).
		Scan(&file, &loc.Node, &loc.Root, &loc.Rel, &modified, &lib, &video)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	node, err := s.nodes.Get(loc.Node)
	if err != nil {
		return err
	}
	f, info, err := node.Open(ctx, loc.Root, loc.Rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil // the next scan notices
	}
	var d details
	if err == nil {
		d, _ = read(newSource(f, info.Size), loc.Rel) // a photo without details is still shown
		f.Close()
	} else if offline(err) || ctx.Err() != nil {
		return err
	}

	var duration int64
	if video {
		probe, err := node.Probe(ctx, loc.Root, loc.Rel)
		if errors.Is(err, media.ErrNoFFmpeg) || offline(err) || ctx.Err() != nil {
			return err
		}
		if err == nil {
			raw, err := json.Marshal(probe)
			if err != nil {
				return err
			}
			// The player needs this. The scanner leaves it out for photo libraries.
			if _, err := s.db.ExecContext(ctx, `UPDATE files SET probe = ?, probed = 1 WHERE id = ?`, string(raw), file); err != nil {
				return err
			}
			duration = probe.DurationMs
			if probe.Video != nil {
				d.Width, d.Height = probe.Video.Width, probe.Video.Height
			}
		}
	}

	if err := s.forget(id); err != nil {
		return err
	}
	state, color := 1, 0
	var hash *int64
	img, err := s.decode(ctx, loc, video, duration, boxesFor["small"])
	switch {
	case err == nil:
		if err := saveJPEG(s.thumbPath(id, "small"), img, 82); err != nil {
			return err
		}
		v, average, ok := fingerprint(img)
		color = average
		if ok && !video {
			n := int64(v)
			hash = &n
		}
		b := img.Bounds()
		if d.Width == 0 || d.Height == 0 {
			d.Width, d.Height = b.Dx(), b.Dy()
		} else if (d.Width > d.Height) != (b.Dx() > b.Dy()) && b.Dx() != b.Dy() {
			d.Width, d.Height = d.Height, d.Width // it was turned
		}
	case errors.Is(err, media.ErrNoFFmpeg) || offline(err) || ctx.Err() != nil:
		return err
	default:
		s.log.Info("could not make a picture", "file", loc.Rel, "error", err)
		state = 2
	}

	dated := !d.Taken.IsZero()
	if !dated {
		if d.Taken, dated = dateInName(loc.Rel); !dated {
			d.Taken = wall(time.UnixMilli(modified))
		}
	}
	return s.saveDetails(ctx, id, lib, loc.Rel, state, color, hash, duration, dated, d)
}

func (s *service) saveDetails(ctx context.Context, id, lib int64, rel string, state, color int, hash *int64, duration int64, dated bool, d details) error {
	exif, err := json.Marshal(d.Exif)
	if err != nil {
		return err
	}
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE photos_items SET state = ?, taken_at = coalesce(fixed_taken, ?), dated = ?, width = ?, height = ?, duration_ms = ?, motion_at = ?,
			lat = coalesce(fixed_lat, ?), lon = coalesce(fixed_lon, ?), camera = ?, exif = ?, color = ?, dhash = ? WHERE item_id = ?`,
			state, d.Taken.UnixMilli(), dated, d.Width, d.Height, duration, d.MotionAt, d.Lat, d.Lon, d.Camera(), string(exif), color, hash, id); err != nil {
			return err
		}
		if err := applyNote(ctx, tx, id, lib, rel, dated, d.Lat != nil); err != nil {
			return err
		}
		return s.settle(ctx, tx, id)
	})
}

// settle updates what follows from the date and place.
func (s *service) settle(ctx context.Context, tx *sql.Tx, id int64) error {
	var lat, lon *float64
	if err := tx.QueryRowContext(ctx, `SELECT lat, lon FROM photos_items WHERE item_id = ?`, id).Scan(&lat, &lon); err != nil {
		return err
	}
	country, city := "", ""
	if lat != nil && lon != nil {
		a, err := s.atlas()
		if err != nil {
			return err
		}
		country, city = a.near(*lat, *lon)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE photos_items SET country = ?, city = ? WHERE item_id = ?`, country, city, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE items SET released = strftime('%Y-%m-%d', p.taken_at / 1000, 'unixepoch'), year = CAST(strftime('%Y', p.taken_at / 1000, 'unixepoch') AS INTEGER),
		duration_ms = p.duration_ms FROM photos_items p WHERE p.item_id = items.id AND items.id = ?`, id)
	return err
}

func applyNote(ctx context.Context, tx *sql.Tx, id, lib int64, rel string, dated, placed bool) error {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT note FROM photos_notes WHERE library_id = ? AND rel = ?`, lib, rel).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var n note
	if err := json.Unmarshal([]byte(raw), &n); err != nil {
		return err
	}
	if n.Taken != 0 && !dated {
		if _, err := tx.ExecContext(ctx, `UPDATE photos_items SET taken_at = ?1, fixed_taken = ?1 WHERE item_id = ?2 AND fixed_taken IS NULL`, n.Taken, id); err != nil {
			return err
		}
	}
	if (n.Lat != 0 || n.Lon != 0) && !placed {
		if _, err := tx.ExecContext(ctx, `UPDATE photos_items SET lat = ?1, lon = ?2, fixed_lat = ?1, fixed_lon = ?2 WHERE item_id = ?3 AND fixed_lat IS NULL`, n.Lat, n.Lon, id); err != nil {
			return err
		}
	}
	if n.Description != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE photos_items SET description = ? WHERE item_id = ? AND description = ''`, n.Description, id); err != nil {
			return err
		}
	}
	if n.Favorite != 0 {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO photos_favorites (user_id, item_id) SELECT id, ? FROM users WHERE id = ?`, id, n.Favorite); err != nil {
			return err
		}
	}
	for _, a := range n.Albums {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO photos_album_items (album_id, item_id, added_by, added_at) SELECT id, ?, (SELECT id FROM users WHERE id = ?), ? FROM photos_albums WHERE id = ?`, id, n.AddedBy, db.Now(), a); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM photos_notes WHERE library_id = ? AND rel = ?`, lib, rel)
	return err
}

// hashFile tells exact copies apart from files that happen to be equally large.
func (s *service) hashFile(ctx context.Context, id int64) error {
	var loc nodes.Location
	if err := s.db.QueryRowContext(ctx, `SELECT f.node_id, f.root, f.rel FROM photos_items p JOIN files f ON f.id = p.file_id WHERE p.item_id = ?`, id).Scan(&loc.Node, &loc.Root, &loc.Rel); err != nil {
		return ignoreMissing(err)
	}
	f, _, err := s.nodes.Open(ctx, loc)
	if err != nil {
		if offline(err) || ctx.Err() != nil {
			return err
		}
		return nil // gone or not readable; the next scan reports it
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	_, err = s.db.ExecContext(ctx, `UPDATE photos_items SET sha256 = ? WHERE item_id = ?`, hex.EncodeToString(h.Sum(nil)), id)
	return err
}

func ignoreMissing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

const maxLarge = 2 << 30

// prune keeps the large pictures, which are only made for photos that someone
// opened, below 2 GB by removing the oldest.
func (s *service) prune() error {
	type cached struct {
		path string
		size int64
		at   time.Time
	}
	var all []cached
	var total int64
	err := filepath.WalkDir(filepath.Join(s.cache, "large"), func(p string, e os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info, err := e.Info(); err == nil && !e.IsDir() {
			all = append(all, cached{p, info.Size(), info.ModTime()})
			total += info.Size()
		}
		return nil
	})
	if err != nil || total <= maxLarge {
		return err
	}
	slices.SortFunc(all, func(a, b cached) int { return a.at.Compare(b.at) })
	for _, c := range all {
		if total <= maxLarge*3/4 {
			break
		}
		if err := os.Remove(c.path); err != nil {
			return fmt.Errorf("tidy cached photos: %w", err)
		}
		total -= c.size
	}
	return nil
}
