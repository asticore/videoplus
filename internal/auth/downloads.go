package auth

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

const (
	day = 24 * 60 * 60 * 1000
	// GB is how the limits count, and how disks are sold.
	GB = 1_000_000_000
)

// Downloaded is how much an account downloaded in the last 7 days.
type Downloaded struct {
	UserID int64 `json:"userId"`
	Bytes  int64 `json:"bytes"`
}

// Download counts a file that someone is about to take away, and refuses it when
// their limits say so. key names the file. A download that is resumed within a
// day counts once. Playing is not a download.
func (s *Service) Download(ctx context.Context, u User, key string, size int64) error {
	if u.Limits.NoDownloads {
		return httpx.Forbidden("Downloads are off for your account.")
	}
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		now := db.Now()
		if _, err := tx.ExecContext(ctx, `DELETE FROM downloads WHERE at <= ?`, now-7*day); err != nil {
			return err
		}
		var used, again int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(bytes), 0), coalesce(sum(key = ? AND at > ?), 0) FROM downloads WHERE user_id = ?`,
			key, now-day, u.ID).Scan(&used, &again); err != nil || again > 0 {
			return err
		}
		if limit := int64(u.Limits.DownloadGB) * GB; limit > 0 && used+size > limit {
			return httpx.TooMany("This is %.1f GB. You have %.1f GB left of the %d GB you can download in 7 days.",
				float64(size)/GB, float64(max(0, limit-used))/GB, u.Limits.DownloadGB)
		}
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO downloads (user_id, key, bytes, at) VALUES (?, ?, ?, ?)`, u.ID, key, size, now)
		return err
	})
}

func (s *Service) handleDownloads(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.db.QueryContext(r.Context(), `SELECT user_id, sum(bytes) FROM downloads WHERE at > ? GROUP BY user_id`, db.Now()-7*day)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Downloaded{}
	for rows.Next() {
		var d Downloaded
		if err := rows.Scan(&d.UserID, &d.Bytes); err != nil {
			return err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}
