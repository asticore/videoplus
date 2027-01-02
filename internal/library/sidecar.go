package library

// Saves each title's pictures and details into its own folder, so they move
// with the files and other programs show them too. The database keeps what is
// needed to browse and search.
//
// A file that is already there is left alone, unless Video Plus wrote it and
// nobody has changed it since. A joined computer only gets files it lacks.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

// sidecarMarker is the same one package arr uses on the files it writes.
const sidecarMarker = "<!-- written by Video Plus -->"

// splitFolder is a folder that holds only part of a show or an album.
var splitFolder = regexp.MustCompile(`(?i)^((season|disc|disk|cd)[ ._-]*\d+|s\d+|specials)$`)

var pictureTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/gif": ".gif"}

// writer is a joined computer that can save a file it does not have yet.
type writer interface {
	Add(ctx context.Context, root, rel string, data []byte) error
}

// RunSidecars saves details into media folders until ctx ends.
func (s *Service) RunSidecars(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := s.WriteSidecars(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("could not save details into media folders", "error", err)
		}
	}
}

// WriteSidecars brings the folders of all changed titles up to date.
func (s *Service) WriteSidecars(ctx context.Context) error {
	// The switch is on the movie and show details page.
	c, err := settings.Get(ctx, s.db, "metadata.config", struct {
		NoFolders bool `json:"noFolders"`
	}{})
	if err != nil || c.NoFolders {
		return err
	}
	var failed error
	for last := int64(0); ctx.Err() == nil; {
		ids, err := s.ids(ctx, `SELECT item_id FROM sidecar_dirty WHERE item_id > ? ORDER BY item_id LIMIT 200`, last)
		if err != nil || len(ids) == 0 {
			return errors.Join(failed, err)
		}
		for _, id := range ids {
			last = id
			// Removed first, so a change made while writing queues it again.
			if _, err := s.db.ExecContext(ctx, `DELETE FROM sidecar_dirty WHERE item_id = ?`, id); err != nil {
				return err
			}
			err := s.writeSidecar(ctx, id)
			switch {
			case errors.Is(err, nodes.ErrOffline) || ctx.Err() != nil:
				_, err = s.db.ExecContext(context.WithoutCancel(ctx), `INSERT OR IGNORE INTO sidecar_dirty VALUES (?)`, id)
				if err != nil {
					return err
				}
			case err != nil && failed == nil:
				failed = err // a read-only folder must not stop the others
			}
		}
	}
	return ctx.Err()
}

func (s *Service) ids(ctx context.Context, q string, args ...any) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

type sidecarItem struct {
	id, library     int64
	kind, typ       string
	season, episode *int
}

// place is one folder to write to, and how names in it start.
type place struct {
	node        int64
	root, dir   string
	base        string // "" in a title's own folder
	seasonShare bool   // a season's poster in its show's folder
}

func (p place) file(name string) string {
	switch {
	case p.base == "":
		return path.Join(p.dir, name)
	case strings.HasSuffix(name, ".nfo"):
		return path.Join(p.dir, p.base+".nfo")
	}
	return path.Join(p.dir, p.base+"-"+name)
}

func (s *Service) writeSidecar(ctx context.Context, id int64) error {
	it := sidecarItem{id: id}
	err := s.db.QueryRowContext(ctx, `SELECT i.library_id, l.kind, i.type, i.season, i.number FROM items i JOIN libraries l ON l.id = i.library_id
		WHERE i.id = ? AND i.available = 1`, id).Scan(&it.library, &it.kind, &it.typ, &it.season, &it.episode)
	if errors.Is(err, sql.ErrNoRows) || it.kind == "photos" { // a photo is its own picture
		return nil
	}
	if err != nil {
		return err
	}
	pictures := map[string]nodes.Location{}
	for _, kind := range []string{"poster", "backdrop"} {
		l, ok, err := s.Image(ctx, id, kind)
		if err != nil {
			return err
		}
		if ok {
			pictures[kind] = l
		}
	}
	details, err := s.details(ctx, it, len(pictures) > 0)
	if err != nil || (details == nil && len(pictures) == 0) {
		return err
	}
	places, err := s.places(ctx, it)
	if err != nil {
		return err
	}
	var failed error
	for _, p := range places {
		for kind, from := range pictures {
			raw, err := s.readPicture(ctx, from)
			if err != nil {
				continue // it is gone, or its computer is off
			}
			ext := pictureTypes[http.DetectContentType(raw)]
			if ext == "" {
				ext = ".jpg"
			}
			name := map[string]string{"poster": "poster", "backdrop": "fanart"}[kind] + ext
			switch {
			case p.seasonShare:
				if kind != "poster" {
					continue
				}
				n := 0
				if it.season != nil {
					n = *it.season
				}
				name = "season" + pad(n) + "-poster" + ext
			case it.typ == "episode":
				if kind != "poster" {
					continue
				}
				name = "thumb" + ext
			}
			// A picture already in that folder, whatever its name, is enough.
			if from.Node == p.node && from.Root == p.root && path.Dir(from.Rel) == p.dir && p.base == "" && !p.seasonShare {
				continue
			}
			failed = errors.Join(failed, s.put(ctx, p.node, p.root, p.file(name), raw, false))
		}
		if details != nil && !p.seasonShare {
			name := map[string]string{"movie": "movie", "show": "tvshow"}[it.typ]
			if name == "" {
				name = it.typ
			}
			failed = errors.Join(failed, s.put(ctx, p.node, p.root, p.file(name+".nfo"), details, true))
		}
	}
	return failed
}

func pad(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func (s *Service) readPicture(ctx context.Context, l nodes.Location) ([]byte, error) {
	var f io.ReadCloser
	var err error
	// Downloaded and chosen pictures are on this computer, connected or not.
	if l.Node == nodes.LocalID {
		f, err = os.Open(filepath.Join(l.Root, filepath.FromSlash(l.Rel)))
	} else {
		f, _, err = s.nodes.Open(ctx, l)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 20<<20))
}

type sidecarFile struct {
	node      int64
	root, rel string
}

// below lists the files of an item and of everything under it.
func (s *Service) below(ctx context.Context, id int64) ([]sidecarFile, error) {
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE t(id) AS (SELECT ? UNION ALL SELECT i.id FROM items i JOIN t ON i.parent_id = t.id)
		SELECT f.node_id, f.root, f.rel FROM t JOIN item_files x ON x.item_id = t.id JOIN files f ON f.id = x.file_id
		WHERE f.missing_at IS NULL ORDER BY f.node_id, f.root, f.rel`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sidecarFile
	for rows.Next() {
		var f sidecarFile
		if err := rows.Scan(&f.node, &f.root, &f.rel); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// own reports whether a folder below a library folder holds only this title.
func (s *Service) own(ctx context.Context, it sidecarItem, node int64, root, dir string) (bool, error) {
	if dir == "." {
		return false, nil
	}
	var shared bool
	// "0" is the character after "/", so the range is everything in dir.
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM files f JOIN item_files x ON x.file_id = f.id
		JOIN items e ON e.id = x.item_id LEFT JOIN items p ON p.id = e.parent_id
		WHERE f.library_id = ?1 AND f.node_id = ?2 AND f.root = ?3 AND f.rel >= ?4 || '/' AND f.rel < ?4 || '0' AND f.missing_at IS NULL
		AND e.id <> ?5 AND coalesce(p.id, 0) <> ?5 AND coalesce(p.parent_id, 0) <> ?5)`,
		it.library, node, root, dir, it.id).Scan(&shared)
	return !shared, err
}

// places works out where a title's files belong. A film alone in its folder
// uses it, as do shows, artists and the like. Anything else is named after its
// own file.
func (s *Service) places(ctx context.Context, it sidecarItem) ([]place, error) {
	files, err := s.below(ctx, it.id)
	if err != nil || len(files) == 0 {
		return nil, err
	}
	var direct bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM item_files WHERE item_id = ?)`, it.id).Scan(&direct); err != nil {
		return nil, err
	}
	var out []place
	if direct {
		for _, f := range files {
			p := place{node: f.node, root: f.root, dir: path.Dir(f.rel), base: strings.TrimSuffix(path.Base(f.rel), path.Ext(f.rel))}
			if it.typ == "movie" {
				if ok, err := s.own(ctx, it, f.node, f.root, p.dir); err != nil {
					return nil, err
				} else if ok {
					p.base = ""
				}
			}
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
		return out, nil
	}
	// A container: the folder that holds all its files, in each library folder.
	type at struct {
		node int64
		root string
	}
	common := map[at]string{}
	var order []at
	for _, f := range files {
		k, dir := at{f.node, f.root}, path.Dir(f.rel)
		if splitFolder.MatchString(path.Base(dir)) {
			dir = path.Dir(dir)
		}
		have, ok := common[k]
		if !ok {
			order = append(order, k)
			common[k] = dir
			continue
		}
		for have != "." && dir != have && !strings.HasPrefix(dir, have+"/") {
			have = path.Dir(have)
		}
		common[k] = have
	}
	for _, k := range order {
		owner, p := it, place{node: k.node, root: k.root, dir: common[k]}
		if it.typ == "season" { // its poster goes beside the show's
			if err := s.db.QueryRowContext(ctx, `SELECT parent_id FROM items WHERE id = ?`, it.id).Scan(&owner.id); err != nil {
				return nil, err
			}
			p.seasonShare = true
		}
		ok, err := s.own(ctx, owner, k.node, k.root, p.dir)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, p)
		}
	}
	return out, nil
}

type detailsFile struct {
	XMLName   xml.Name
	Title     string          `xml:"title"`
	Original  string          `xml:"originaltitle,omitempty"`
	Year      int             `xml:"year,omitempty"`
	Season    *int            `xml:"season,omitempty"`
	Episode   *int            `xml:"episode,omitempty"`
	Tagline   string          `xml:"tagline,omitempty"`
	Plot      string          `xml:"plot,omitempty"`
	MPAA      string          `xml:"mpaa,omitempty"`
	Premiered string          `xml:"premiered,omitempty"`
	Genres    []string        `xml:"genre,omitempty"`
	Studios   []string        `xml:"studio,omitempty"`
	Countries []string        `xml:"country,omitempty"`
	Directors []string        `xml:"director,omitempty"`
	Authors   []string        `xml:"author,omitempty"`
	Actors    []detailsPerson `xml:"actor,omitempty"`
	IDs       []detailsID     `xml:"uniqueid"`
}

type detailsPerson struct {
	Name string `xml:"name"`
	Role string `xml:"role,omitempty"`
}

type detailsID struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

// details writes an NFO, or nothing for a title nothing is known about.
func (s *Service) details(ctx context.Context, it sidecarItem, pictured bool) ([]byte, error) {
	if it.typ == "season" {
		return nil, nil
	}
	root := map[string]string{"movie": "movie", "show": "tvshow", "episode": "episodedetails"}[it.typ]
	if root == "" {
		root = it.typ
	}
	n := detailsFile{XMLName: xml.Name{Local: root}}
	if it.typ == "episode" {
		n.Season, n.Episode = it.season, it.episode
	}
	err := s.db.QueryRowContext(ctx, `SELECT title, original_title, year, tagline, overview, rating, released FROM items WHERE id = ?`, it.id).
		Scan(&n.Title, &n.Original, &n.Year, &n.Tagline, &n.Plot, &n.MPAA, &n.Premiered)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT what, a, b FROM (
		SELECT 'id' what, source a, value b, 0 pos FROM item_external_ids WHERE item_id = ?1
		UNION ALL SELECT kind, value, '', 0 FROM item_tags WHERE item_id = ?1
		UNION ALL SELECT role, p.name, ip.character, ip.position FROM item_people ip JOIN people p ON p.id = ip.person_id WHERE ip.item_id = ?1)
		ORDER BY what, pos, a, b`, it.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var what, a, b string
		if err := rows.Scan(&what, &a, &b); err != nil {
			return nil, err
		}
		switch what {
		case "id":
			n.IDs = append(n.IDs, detailsID{a, b})
		case "genre":
			n.Genres = append(n.Genres, a)
		case "studio":
			n.Studios = append(n.Studios, a)
		case "country":
			n.Countries = append(n.Countries, a)
		case "director":
			n.Directors = append(n.Directors, a)
		case "author":
			n.Authors = append(n.Authors, a)
		case "actor":
			n.Actors = append(n.Actors, detailsPerson{a, b})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if n.Plot == "" && len(n.IDs) == 0 && !pictured {
		return nil, nil
	}
	raw, err := xml.MarshalIndent(n, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header+sidecarMarker+"\n"), append(raw, '\n')...), nil
}

// put writes a file that is missing, or replaces one Video Plus wrote.
func (s *Service) put(ctx context.Context, node int64, root, rel string, raw []byte, details bool) error {
	sum := sha256.Sum256(raw)
	if node != nodes.LocalID {
		return s.add(ctx, node, root, rel, raw, sum[:])
	}
	p := filepath.Join(root, filepath.FromSlash(rel))
	old, err := os.ReadFile(p)
	switch {
	case err == nil && bytes.Equal(old, raw):
		return s.wrote(ctx, node, root, rel, sum[:])
	case err == nil:
		var have []byte
		err := s.db.QueryRowContext(ctx, `SELECT sha FROM sidecar_files WHERE node_id = ? AND root = ? AND rel = ?`, node, root, rel).Scan(&have)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		was := sha256.Sum256(old)
		// The mark in an NFO says who wrote it, also before this record was kept.
		if !bytes.Equal(have, was[:]) && !(details && bytes.Contains(old, []byte(sidecarMarker))) {
			return nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	// A temporary file and a rename, so a symbolic link is replaced, not followed.
	f, err := os.CreateTemp(filepath.Dir(p), ".videoplus-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Chmod(0o644), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), p); err != nil {
		return err
	}
	return s.wrote(ctx, node, root, rel, sum[:])
}

func (s *Service) add(ctx context.Context, node int64, root, rel string, raw, sum []byte) error {
	n, err := s.nodes.Get(node)
	if err != nil {
		return err
	}
	w, ok := n.(writer)
	if !ok {
		return nil
	}
	names, err := n.ReadDir(ctx, root, path.Dir(rel))
	if err != nil || slices.Contains(names, path.Base(rel)) {
		return err
	}
	if err := w.Add(ctx, root, rel, raw); err != nil {
		return err
	}
	return s.wrote(ctx, node, root, rel, sum)
}

func (s *Service) wrote(ctx context.Context, node int64, root, rel string, sum []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sidecar_files (node_id, root, rel, sha) VALUES (?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET sha = excluded.sha`, node, root, rel, sum)
	return err
}
