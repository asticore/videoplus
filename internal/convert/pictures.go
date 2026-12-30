package convert

import (
	"context"
	"errors"
	"os/exec"
	"path"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/nodes"
)

// Only formats FFmpeg reads reliably, so a sound photo is never called damaged.
var pictureExts = []string{".jpg", ".jpeg", ".png", ".gif", ".bmp", ".tif", ".tiff"}

const pictureSQL = `(lower(f.rel) LIKE '%.jpg' OR lower(f.rel) LIKE '%.jpeg' OR lower(f.rel) LIKE '%.png' OR lower(f.rel) LIKE '%.gif' OR lower(f.rel) LIKE '%.bmp' OR lower(f.rel) LIKE '%.tif' OR lower(f.rel) LIKE '%.tiff')`

func isPicture(rel string) bool { return slices.Contains(pictureExts, strings.ToLower(path.Ext(rel))) }

// checkable lists the libraries with videos, and the photo libraries that are
// not private. Checking only reads, so photos are safe to include.
func (s *service) checkable(ctx context.Context) ([]Library, error) {
	out, err := s.libraries(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT l.id, l.name, l.kind, count(*), sum(f.size) FROM libraries l JOIN files f ON f.library_id = l.id AND f.missing_at IS NULL AND `+pictureSQL+`
		WHERE l.kind = 'photos' AND l.owner_id IS NULL GROUP BY l.id ORDER BY l.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		l := Library{AudioLanguages: []string{}, SubtitleLanguages: []string{}}
		if err := rows.Scan(&l.ID, &l.Name, &l.Kind, &l.Files, &l.Size); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *service) checkFiles(ctx context.Context, lib int64) ([]libraryFile, error) {
	var kind string
	if err := s.DB.QueryRowContext(ctx, `SELECT kind FROM libraries WHERE id = ?`, lib).Scan(&kind); err != nil {
		return nil, err
	}
	if kind != "photos" {
		return s.libraryFiles(ctx, lib)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT f.id, f.node_id, f.root, f.rel, f.size, f.modified_at FROM files f WHERE f.library_id = ? AND f.missing_at IS NULL AND `+pictureSQL+` ORDER BY f.rel`, lib)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []libraryFile
	for rows.Next() {
		var f libraryFile
		if err := rows.Scan(&f.id, &f.at.Node, &f.at.Root, &f.at.Rel, &f.size, &f.modified); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// pictureDamage decodes a whole picture.
func (s *service) pictureDamage(ctx context.Context, l nodes.Location) (string, error) {
	in, err := s.Nodes.Input(ctx, l)
	if err != nil {
		return "", err
	}
	said, err := s.ffmpeg(ctx, "-loglevel", "error", "-i", in, "-f", "null", "-")
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return "", err
	}
	if err == nil && strings.TrimSpace(said) == "" {
		return "", nil
	}
	if _, serr := s.stat(ctx, l); serr != nil {
		return "", serr // the computer went offline part way
	}
	return "The picture is damaged or cut off.", nil
}
