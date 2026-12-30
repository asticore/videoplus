package watching

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

// The part of an episode that is searched, and how long a find may be.
var searches = []struct {
	kind            string
	tail            bool
	within, atLeast time.Duration
	atMost          time.Duration
}{
	{"intro", false, 10 * time.Minute, 15 * time.Second, 3 * time.Minute},
	{"credits", true, 7 * time.Minute, 15 * time.Second, 6 * time.Minute},
}

type episodeFile struct {
	id, size int64
	at       nodes.Location
	duration int64
	done     bool
}

// nextSeason compares the episodes of one season that has new files.
func (s *service) nextSeason(ctx context.Context) (bool, error) {
	on, err := settings.Get(ctx, s.DB, detectKey, false)
	if err != nil || !on {
		return false, err
	}
	if !settings.GetBackground(ctx, s.DB).MayRun() {
		return false, nil
	}
	if _, err := s.Media.FFmpeg(); err != nil {
		return false, nil
	}
	var season int64
	err = s.DB.QueryRowContext(ctx, `SELECT e.parent_id FROM items e JOIN item_files x ON x.item_id = e.id JOIN files f ON f.id = x.file_id
		JOIN libraries l ON l.id = e.library_id
		WHERE e.type = 'episode' AND e.parent_id IS NOT NULL AND f.missing_at IS NULL AND f.probed = 1 AND l.owner_id IS NULL
			AND NOT EXISTS (SELECT 1 FROM watching_analysed a WHERE a.file_id = f.id AND a.size = f.size)
		GROUP BY e.parent_id
		HAVING (SELECT count(*) FROM items n WHERE n.parent_id = e.parent_id AND n.type = 'episode' AND n.available = 1) > 1
		LIMIT 1`).Scan(&season)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, s.compare(ctx, season)
}

func (s *service) seasonFiles(ctx context.Context, season int64) ([]episodeFile, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT f.id, f.size, f.node_id, f.root, f.rel, f.probe,
			EXISTS (SELECT 1 FROM watching_analysed a WHERE a.file_id = f.id AND a.size = f.size)
		FROM items e JOIN item_files x ON x.item_id = e.id JOIN files f ON f.id = x.file_id
		WHERE e.parent_id = ? AND e.type = 'episode' AND f.missing_at IS NULL AND f.probed = 1
		GROUP BY f.id ORDER BY min(e.number), f.id`, season)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []episodeFile
	for rows.Next() {
		var f episodeFile
		var probe string
		if err := rows.Scan(&f.id, &f.size, &f.at.Node, &f.at.Root, &f.at.Rel, &probe, &f.done); err != nil {
			return nil, err
		}
		var p media.Probe
		if err := json.Unmarshal([]byte(probe), &p); err != nil {
			return nil, err
		}
		f.duration = p.DurationMs
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *service) compare(ctx context.Context, season int64) error {
	files, err := s.seasonFiles(ctx, season)
	if err != nil {
		return err
	}
	for _, search := range searches {
		prints := map[int64][]uint32{}
		begins := map[int64]int64{}
		read := func(f episodeFile) []uint32 {
			if p, ok := prints[f.id]; ok {
				return p
			}
			// Short videos get the first or last third searched.
			span := min(search.within.Milliseconds(), f.duration/3)
			if search.tail {
				begins[f.id] = f.duration - span
			}
			p, err := s.listen(ctx, f.at, begins[f.id], span)
			if err != nil && ctx.Err() == nil {
				s.Log.Debug("could not read the sound", "file", f.at.Rel, "error", err)
			}
			prints[f.id] = p
			return p
		}
		for i, f := range files {
			if f.done || f.duration <= 0 || len(files) < 2 {
				continue
			}
			var best Marker
			// The neighbours are the likeliest to share the same music.
			for _, j := range []int{i + 1, i - 1, i + 2} {
				if j < 0 || j >= len(files) || files[j].id == f.id {
					continue
				}
				at, _, n := common(read(f), read(files[j]))
				length := int64(n * frameMs)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if length >= search.atLeast.Milliseconds() && length <= search.atMost.Milliseconds() && length > best.EndMs-best.StartMs {
					start := begins[f.id] + int64(at*frameMs)
					best = Marker{search.kind, start, start + length}
				}
				if best.EndMs > 0 {
					break
				}
			}
			if best.EndMs == 0 {
				continue
			}
			if _, err := s.DB.ExecContext(ctx, `INSERT INTO watching_markers (file_id, kind, start_ms, end_ms, source) VALUES (?, ?, ?, ?, 'audio')
				ON CONFLICT DO UPDATE SET start_ms = excluded.start_ms, end_ms = excluded.end_ms WHERE source = 'audio'`,
				f.id, best.Kind, best.StartMs, best.EndMs); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return db.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		for _, f := range files {
			if _, err := tx.ExecContext(ctx, `INSERT INTO watching_analysed (file_id, size) VALUES (?, ?)
				ON CONFLICT DO UPDATE SET size = excluded.size`, f.id, f.size); err != nil {
				return err
			}
		}
		return nil
	})
}

// listen fingerprints part of a file's first sound track.
func (s *service) listen(ctx context.Context, at nodes.Location, fromMs, spanMs int64) ([]uint32, error) {
	input, err := s.Nodes.Input(ctx, at)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "videoplus-sound-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "sound.raw")
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := s.Media.RunLong(ctx, "-ss", fmt.Sprintf("%.3f", float64(fromMs)/1000), "-t", fmt.Sprintf("%.3f", float64(spanMs)/1000),
		"-i", input, "-map", "0:a:0", "-ac", "1", "-ar", fmt.Sprint(rate), "-f", "s16le", "file:"+out); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	pcm := make([]int16, len(raw)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(raw[2*i:]))
	}
	return fingerprint(pcm), nil
}
