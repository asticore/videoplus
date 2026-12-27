package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

// Image finds an item's picture. An episode or season without one does not
// borrow its show's, because the caller can make a better one from the video.
func (s *Service) Image(ctx context.Context, itemID int64, kind string) (nodes.Location, bool, error) {
	var l nodes.Location
	err := s.db.QueryRowContext(ctx, `SELECT node_id, root, rel FROM item_images WHERE item_id = ? AND kind = ?`, itemID, kind).Scan(&l.Node, &l.Root, &l.Rel)
	if errors.Is(err, sql.ErrNoRows) {
		return l, false, nil
	}
	return l, err == nil, err
}

// FirstFile returns the first present file of an item or of anything below it.
func (s *Service) FirstFile(ctx context.Context, itemID int64) (nodes.Location, media.Probe, bool, error) {
	var l nodes.Location
	var p media.Probe
	var raw string
	err := s.db.QueryRowContext(ctx, `WITH RECURSIVE t(id) AS (SELECT ? UNION ALL SELECT i.id FROM items i JOIN t ON i.parent_id = t.id)
		SELECT f.node_id, f.root, f.rel, f.probe FROM t JOIN items i ON i.id = t.id JOIN item_files x ON x.item_id = i.id JOIN files f ON f.id = x.file_id
		WHERE f.missing_at IS NULL ORDER BY i.season, i.number, f.id LIMIT 1`, itemID).Scan(&l.Node, &l.Root, &l.Rel, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return l, p, false, nil
	}
	if err != nil {
		return l, p, false, err
	}
	return l, p, true, json.Unmarshal([]byte(raw), &p)
}
