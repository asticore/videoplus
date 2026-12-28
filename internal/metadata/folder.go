package metadata

// Copies pictures and details into the media folders, so other programs show
// them too and they move with the files.
//
// Only folders on this computer are written. A file that is already there is
// left alone unless Video Plus wrote it.

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// marker is the same one package arr uses on the files it writes.
const marker = "<!-- written by Video Plus -->"

type nfoFile struct {
	XMLName   xml.Name
	Title     string   `xml:"title"`
	Year      int      `xml:"year,omitempty"`
	Season    *int     `xml:"season,omitempty"`
	Episode   *int     `xml:"episode,omitempty"`
	Plot      string   `xml:"plot,omitempty"`
	MPAA      string   `xml:"mpaa,omitempty"`
	Premiered string   `xml:"premiered,omitempty"`
	Genres    []string `xml:"genre,omitempty"`
	IDs       []nfoID  `xml:"uniqueid"`
}

type nfoID struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

var seasonDir = regexp.MustCompile(`(?i)^(season[ ._-]*\d+|s\d+|specials)$`)

// otherShow reports whether a folder also holds another show's episodes.
func (s *service) otherShow(ctx context.Context, show int64, root, dir string) (bool, error) {
	var other bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM files f JOIN item_files l ON l.file_id = f.id
		JOIN items e ON e.id = l.item_id JOIN items sn ON sn.id = e.parent_id
		WHERE f.node_id = 1 AND f.root = ?1 AND f.missing_at IS NULL AND substr(f.rel, 1, length(?2) + 1) = ?2 || '/' AND sn.parent_id <> ?3)`,
		root, dir, show).Scan(&other)
	return other, err
}

type mediaFile struct {
	item         int64
	season       *int
	number       *int
	root, rel    string
	sharedFolder bool // the folder also holds another movie
}

// ourPicture reports whether the file at p is a copy of the one downloaded for
// this item, which makes it safe to replace.
func ourPicture(p, cache string) bool {
	a, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	b, err := os.ReadFile(cache)
	return err == nil && bytes.Equal(a, b)
}

// put writes a file that is missing, or replaces one that mine accepts.
func (s *service) put(p string, raw []byte, mine func(old []byte) bool) {
	old, err := os.ReadFile(p)
	switch {
	case err == nil && (bytes.Equal(old, raw) || !mine(old)):
		return
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		s.log.Warn("could not read", "file", p, "error", err)
		return
	}
	// A temporary file and a rename, so a symbolic link is replaced, not followed.
	f, err := os.CreateTemp(filepath.Dir(p), ".videoplus-*")
	if err == nil {
		defer os.Remove(f.Name())
		_, err = f.Write(raw)
		err = errors.Join(err, f.Chmod(0o644), f.Close())
		if err == nil {
			err = os.Rename(f.Name(), p)
		}
	}
	if err != nil {
		s.log.Warn("could not save next to the media", "file", p, "error", err)
	}
}

func (s *service) putPicture(p string, item int64, kind string, old []byte) {
	raw, err := os.ReadFile(filepath.Join(s.images, fmt.Sprintf("%d-%s.jpg", item, kind)))
	if err != nil {
		return // there is no picture
	}
	s.put(p, raw, func(have []byte) bool { return old != nil && bytes.Equal(have, old) })
}

func (s *service) putNFO(ctx context.Context, p, root string, item int64, season, number *int) error {
	n := nfoFile{XMLName: xml.Name{Local: root}, Season: season, Episode: number}
	err := s.db.QueryRowContext(ctx, `SELECT title, year, overview, rating, released FROM items WHERE id = ?`, item).
		Scan(&n.Title, &n.Year, &n.Plot, &n.MPAA, &n.Premiered)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT 'id', source, value FROM item_external_ids WHERE item_id = ?1
		UNION ALL SELECT 'genre', '', value FROM item_tags WHERE item_id = ?1 AND kind = 'genre' ORDER BY 1, 2, 3`, item)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var what, source, value string
		if err := rows.Scan(&what, &source, &value); err != nil {
			return err
		}
		if what == "genre" {
			n.Genres = append(n.Genres, value)
		} else {
			n.IDs = append(n.IDs, nfoID{source, value})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	raw, err := xml.MarshalIndent(n, "", "  ")
	if err != nil {
		return err
	}
	s.put(p, append([]byte(xml.Header+marker+"\n"), append(raw, '\n')...), func(old []byte) bool { return bytes.Contains(old, []byte(marker)) })
	return nil
}

// saveToFolders puts a matched movie's or show's pictures and details next to
// its files. old holds the pictures as they were before this match.
func (s *service) saveToFolders(ctx context.Context, t title, old map[string][]byte) error {
	q := `SELECT i.id, i.season, i.number, f.root, f.rel,
			EXISTS (SELECT 1 FROM files o JOIN item_files x ON x.file_id = o.id JOIN items m ON m.id = x.item_id
				WHERE m.type = 'movie' AND m.id <> i.id AND o.node_id = f.node_id AND o.root = f.root AND o.missing_at IS NULL
				AND rtrim(o.rel, replace(o.rel, '/', '')) = rtrim(f.rel, replace(f.rel, '/', '')))
		FROM items i JOIN item_files l ON l.item_id = i.id JOIN files f ON f.id = l.file_id
		WHERE f.node_id = 1 AND f.missing_at IS NULL AND `
	if t.tv {
		q += `i.parent_id IN (SELECT id FROM items WHERE parent_id = ?)`
	} else {
		q += `i.id = ?`
	}
	rows, err := s.db.QueryContext(ctx, q, t.id)
	if err != nil {
		return err
	}
	var files []mediaFile
	for rows.Next() {
		var m mediaFile
		if err := rows.Scan(&m.item, &m.season, &m.number, &m.root, &m.rel, &m.sharedFolder); err != nil {
			rows.Close()
			return err
		}
		files = append(files, m)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, m := range files {
		full := filepath.Join(m.root, filepath.FromSlash(m.rel))
		dir, base := filepath.Dir(full), strings.TrimSuffix(full, filepath.Ext(full))
		if !t.tv {
			poster, fanart, nfo := filepath.Join(dir, "poster.jpg"), filepath.Join(dir, "fanart.jpg"), filepath.Join(dir, "movie.nfo")
			if path.Dir(m.rel) == "." || m.sharedFolder {
				poster, fanart, nfo = base+"-poster.jpg", base+"-fanart.jpg", base+".nfo"
			}
			s.putPicture(poster, t.id, "poster", old["poster"])
			s.putPicture(fanart, t.id, "backdrop", old["backdrop"])
			if err := s.putNFO(ctx, nfo, "movie", t.id, nil, nil); err != nil {
				return err
			}
			continue
		}
		s.putPicture(base+"-thumb.jpg", m.item, "poster", nil)
		if err := s.putNFO(ctx, base+".nfo", "episodedetails", m.item, m.season, m.number); err != nil {
			return err
		}
		showDir := path.Dir(m.rel)
		if seasonDir.MatchString(path.Base(showDir)) {
			showDir = path.Dir(showDir)
		}
		if showDir == "." {
			continue
		}
		if shared, err := s.otherShow(ctx, t.id, m.root, showDir); err != nil {
			return err
		} else if shared {
			continue
		}
		top := filepath.Join(m.root, filepath.FromSlash(showDir))
		s.putPicture(filepath.Join(top, "poster.jpg"), t.id, "poster", old["poster"])
		s.putPicture(filepath.Join(top, "fanart.jpg"), t.id, "backdrop", old["backdrop"])
		if err := s.putNFO(ctx, filepath.Join(top, "tvshow.nfo"), "tvshow", t.id, nil, nil); err != nil {
			return err
		}
		if m.season != nil {
			var season int64
			if err := s.db.QueryRowContext(ctx, `SELECT parent_id FROM items WHERE id = ?`, m.item).Scan(&season); err != nil {
				return err
			}
			s.putPicture(filepath.Join(top, fmt.Sprintf("season%02d-poster.jpg", *m.season)), season, "poster", nil)
		}
	}
	return nil
}
