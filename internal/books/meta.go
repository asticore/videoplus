package books

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
)

type entry struct {
	id    int64
	kind  string
	stamp string
	files []nodes.Location
}

// stale lists books that are new or whose files changed.
func (s *service) stale(ctx context.Context) ([]entry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, l.kind, f.node_id, f.root, f.rel, f.size, f.modified_at, coalesce(m.stamp, '')
		FROM items i JOIN libraries l ON l.id = i.library_id JOIN item_files x ON x.item_id = i.id JOIN files f ON f.id = x.file_id
		LEFT JOIN books_meta m ON m.item_id = i.id
		WHERE l.kind IN ('books', 'audiobooks') AND f.missing_at IS NULL ORDER BY i.id, f.rel`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []entry
	var had []string
	for rows.Next() {
		var id, size, modified int64
		var kind, stamp string
		var l nodes.Location
		if err := rows.Scan(&id, &kind, &l.Node, &l.Root, &l.Rel, &size, &modified, &stamp); err != nil {
			return nil, err
		}
		if len(all) == 0 || all[len(all)-1].id != id {
			all, had = append(all, entry{id: id, kind: kind}), append(had, stamp)
		}
		e := &all[len(all)-1]
		e.files = append(e.files, l)
		e.stamp += fmt.Sprintf("%d:%d;", size, modified)
	}
	var out []entry
	for i, e := range all {
		if e.stamp != had[i] {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

func (s *service) runRead(ctx context.Context, _ json.RawMessage, report jobs.Report) error {
	list, err := s.stale(ctx)
	if err != nil {
		return err
	}
	for i, e := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		report(float64(i)/float64(len(list)), fmt.Sprintf("%d of %d books", i, len(list)))
		if err := s.readBook(ctx, e); err != nil {
			if errors.Is(err, nodes.ErrOffline) || ctx.Err() != nil {
				continue // tried again after the next scan
			}
			return fmt.Errorf("book %d: %w", e.id, err)
		}
	}
	return nil
}

type details struct {
	title, author, series string
	number                float64
	rtl                   bool
	cover                 []byte
	coverExt              string
}

// readBook saves what the file says about itself. A damaged file keeps the
// details guessed from its name.
func (s *service) readBook(ctx context.Context, e entry) error {
	first := e.files[0]
	audio := e.kind == "audiobooks"
	var d details
	d.author, d.series, d.number = guess(first.Root, first.Rel, audio, len(e.files) > 1)
	var hash string
	var err error
	if audio {
		d.cover, d.coverExt = s.folderCover(ctx, first)
	} else {
		f, _, openErr := s.nodes.Open(ctx, first)
		if openErr != nil {
			return openErr
		}
		hash, err = koHash(f)
		f.Close()
		if err != nil {
			return err
		}
		switch strings.ToLower(path.Ext(first.Rel)) {
		case ".epub":
			err = s.fromEPUB(ctx, first, &d)
		case ".cbz":
			err = s.fromCBZ(ctx, first, &d)
		case ".cbr":
			err = s.fromCBR(ctx, e.id, first, &d)
		}
		if err != nil {
			s.log.Warn("could not read inside a book", "file", first.Rel, "error", err)
		}
	}
	// The row in books_meta marks the book as read, so it is written last.
	if err := s.saveCover(ctx, e.id, d.cover, d.coverExt); err != nil {
		return err
	}
	if d.title != "" {
		if _, err := s.db.ExecContext(ctx, `UPDATE items SET title = ?, sort_title = ? WHERE id = ?`, d.title, library.SortTitle(d.title), e.id); err != nil {
			return err
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO books_meta (item_id, stamp, author, series, number, rtl, ko_hash, ko_name) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET stamp = excluded.stamp, author = excluded.author, series = excluded.series, number = excluded.number,
		rtl = excluded.rtl, ko_hash = excluded.ko_hash, ko_name = excluded.ko_name`,
		e.id, e.stamp, d.author, d.series, d.number, d.rtl, hash, md5Hex(path.Base(first.Rel))); err != nil {
		return err
	}
	return nil
}

func (s *service) fromEPUB(ctx context.Context, l nodes.Location, d *details) error {
	a, err := s.openZip(ctx, l)
	if err != nil {
		return err
	}
	defer a.Close()
	book, err := readEPUB(a)
	if err != nil {
		return err
	}
	d.title, d.rtl = book.Title, book.RTL
	if book.Author != "" {
		d.author = book.Author
	}
	if book.Series != "" {
		d.series, d.number = book.Series, book.Number
	}
	if ext := strings.ToLower(path.Ext(book.Cover)); imageTypes[ext] != "" {
		if d.cover, err = a.read(book.Cover); err != nil {
			return err
		}
		d.coverExt = ext
	}
	return nil
}

func (s *service) fromCBZ(ctx context.Context, l nodes.Location, d *details) error {
	a, err := s.openZip(ctx, l)
	if err != nil {
		return err
	}
	defer a.Close()
	names := zipNames(a)
	if i := slices.IndexFunc(names, func(n string) bool { return strings.EqualFold(n, "ComicInfo.xml") }); i >= 0 {
		var info comicInfo
		if raw, err := a.read(names[i]); err == nil && xml.Unmarshal(raw, &info) == nil {
			if info.Series != "" {
				d.series = info.Series
			}
			if n, err := strconv.ParseFloat(info.Number, 64); err == nil {
				d.number = n
			}
			d.author, d.title = info.Writer, info.Title
			d.rtl = info.Manga == "YesAndRightToLeft"
		}
	}
	pages := pageNames(names)
	if len(pages) == 0 {
		return errors.New("there are no pictures in it")
	}
	if d.cover, err = a.read(pages[0]); err != nil {
		return err
	}
	d.coverExt = strings.ToLower(path.Ext(pages[0]))
	return nil
}

// folderCover finds a picture lying next to an audiobook.
func (s *service) folderCover(ctx context.Context, l nodes.Location) ([]byte, string) {
	node, err := s.nodes.Get(l.Node)
	if err != nil {
		return nil, ""
	}
	dir := path.Dir(l.Rel)
	if dir == "." {
		return nil, ""
	}
	names, err := node.ReadDir(ctx, l.Root, dir)
	if err != nil {
		return nil, ""
	}
	for _, want := range []string{"cover", "folder", "front", ""} {
		for _, n := range names {
			ext := strings.ToLower(path.Ext(n))
			if imageTypes[ext] == "" || (want != "" && !strings.EqualFold(stem(n), want)) {
				continue
			}
			f, _, err := node.Open(ctx, l.Root, path.Join(dir, n))
			if err != nil {
				return nil, ""
			}
			defer f.Close()
			raw, err := io.ReadAll(io.LimitReader(f, maxEntry))
			if err != nil {
				return nil, ""
			}
			return raw, ext
		}
	}
	return nil, ""
}

func (s *service) saveCover(ctx context.Context, item int64, raw []byte, ext string) error {
	if len(raw) == 0 {
		return nil
	}
	var root string
	err := s.db.QueryRowContext(ctx, `SELECT root FROM item_images WHERE item_id = ? AND kind = 'poster'`, item).Scan(&root)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && root != s.images {
		return nil // someone chose another picture
	}
	if err := os.MkdirAll(s.images, 0o755); err != nil {
		return err
	}
	name := strconv.FormatInt(item, 10) + ext
	if err := os.WriteFile(filepath.Join(s.images, name), raw, 0o644); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO item_images (item_id, kind, node_id, root, rel) VALUES (?, 'poster', 1, ?, ?)
		ON CONFLICT DO UPDATE SET node_id = 1, root = excluded.root, rel = excluded.rel`, item, s.images, name)
	return err
}

// fromCBR takes the first page as the cover.
func (s *service) fromCBR(ctx context.Context, item int64, l nodes.Location, d *details) error {
	f := library.MediaFile{ID: -item, Location: &l}
	dir, err := s.unpacked(ctx, f)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) // reading it unpacks it again
	pages, err := unpackedPages(dir)
	if err != nil || len(pages) == 0 {
		return errors.Join(err, errors.New("there are no pictures in it"))
	}
	d.coverExt = strings.ToLower(path.Ext(pages[0]))
	d.cover, err = os.ReadFile(filepath.Join(dir, pages[0]))
	return err
}
