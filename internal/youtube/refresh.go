package youtube

import (
	"context"
	"fmt"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
)

func (s *service) checkDue(ctx context.Context) {
	if err := s.check(ctx, db.Now()-checkEvery.Milliseconds()); err != nil && ctx.Err() == nil {
		s.log.Error("could not check YouTube", "error", err)
	}
}

// check looks for new videos in every source last checked before the given time.
func (s *service) check(ctx context.Context, before int64) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, ext_id, title, kids, auto_download, keep_last, only_words, not_words, no_shorts, since FROM youtube_sources WHERE kind <> 'saved' AND checked_at < ?`, before)
	if err != nil {
		return err
	}
	type due struct {
		id               int64
		kind, ext, title string
		kids, auto       bool
		keep             int
		rules            Rules
	}
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.kind, &d.ext, &d.title, &d.kids, &d.auto, &d.keep, &d.rules.OnlyWords, &d.rules.NotWords, &d.rules.NoShorts, &d.rules.Since); err != nil {
			rows.Close()
			return err
		}
		list = append(list, d)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, d := range list {
		f, err := s.feed(ctx, d.kind, d.ext)
		if ctx.Err() != nil {
			return nil
		}
		problem := ""
		if err != nil {
			problem = err.Error()
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE youtube_sources SET checked_at = ?, last_error = ? WHERE id = ?`, db.Now(), problem, d.id); err != nil {
			return err
		}
		status, fresh, first := "", 0, ""
		if d.auto {
			status = "queued"
		}
		kept := 0
		for _, e := range f.Entries {
			// With "keep the last N", older videos would only be removed again.
			st := status
			if !d.rules.wants(e) || d.keep > 0 && kept >= d.keep {
				st = ""
			} else {
				kept++
			}
			res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO youtube_videos (source_id, video_id, title, published, found_at, status, short) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				d.id, e.ID, e.Title, e.Published, db.Now(), st, e.Short)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				if fresh++; first == "" {
					first = e.Title
				}
			}
		}
		if fresh > 0 {
			if fresh > 1 {
				first = fmt.Sprintf("%s and %d more", first, fresh-1)
			}
			s.announce(events.Notice{Title: d.title, Body: first, URL: fmt.Sprintf("/youtube?source=%d", d.id)}, d.kids)
			s.signal()
		}
	}
	return nil
}
