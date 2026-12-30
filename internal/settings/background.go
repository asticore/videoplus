package settings

import (
	"context"
	"database/sql"
)

// BackgroundKey holds what the server may do on its own.
const BackgroundKey = "server.background"

// Background is off until an admin turns it on: nothing scans, watches or
// analyses by itself. Pausing holds scans that were asked for too.
type Background struct {
	Auto       bool `json:"auto"`
	ScanPaused bool `json:"scanPaused"`
}

// GetBackground reads the setting. On an error everything stays off.
func GetBackground(ctx context.Context, db *sql.DB) Background {
	b, err := Get(ctx, db, BackgroundKey, Background{})
	if err != nil {
		return Background{}
	}
	return b
}

// MayRun reports whether work nobody asked for may start now.
func (b Background) MayRun() bool { return b.Auto && !b.ScanPaused }
