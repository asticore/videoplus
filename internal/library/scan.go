package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/asticore/videoplus/internal/settings"
	"io"
	"slices"
	"strings"
	"unicode"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

type scanPayload struct {
	LibraryID int64 `json:"libraryId"`
	// Full reads every file again, for example after NFO files changed.
	Full bool `json:"full"`
}

// QueueScan asks for a scan. Asking twice does no harm.
func (s *Service) QueueScan(ctx context.Context, libraryID int64, full bool) error {
	return s.queue.Add(ctx, "library.scan", fmt.Sprintf("%d", libraryID), scanPayload{libraryID, full})
}

// QueueDue queues every library not scanned within the last maxAge milliseconds.
func (s *Service) QueueDue(ctx context.Context, maxAge int64) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind FROM libraries WHERE coalesce(last_scanned_at, 0) < ?`, db.Now()-maxAge)
	if err != nil {
		return err
	}
	var due []int64
	for rows.Next() {
		var id int64
		var kind string
		if err := rows.Scan(&id, &kind); err != nil {
			rows.Close()
			return err
		}
		if s.kindEnabled(kind) {
			due = append(due, id)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range due {
		if err := s.QueueScan(ctx, id, false); err != nil {
			return err
		}
	}
	return nil
}

type fileKey struct {
	node      int64
	root, rel string
}

type known struct {
	id, size, modified int64
	probed, missing    bool
	pinned             bool // renamed by hand, see rename.go
}

func (s *Service) runScan(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p scanPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	lib, err := s.library(ctx, p.LibraryID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // deleted since the scan was queued
	}
	if err != nil {
		return err
	}
	kind, ok := s.kinds[lib.Kind]
	if !ok || !s.Enabled(kind.Module) {
		return nil
	}
	s.scanning.RLock()
	defer s.scanning.RUnlock()
	problems, err := s.scan(ctx, lib, kind, p.Full, report)
	if err != nil {
		return err
	}
	if len(problems) > 5 {
		problems = append(problems[:5], fmt.Sprintf("and %d more", len(problems)-5))
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE libraries SET last_scanned_at = ?, last_error = ? WHERE id = ?`, db.Now(), strings.Join(problems, "\n"), lib.ID); err != nil {
		return err
	}
	s.hub.Publish(events.Event{Type: "library.scanned", Audience: events.Everyone, Data: map[string]int64{"libraryId": lib.ID}})
	return nil
}

// scan returns problems worth showing to an admin. It never removes anything:
// files that are gone are marked missing and come back when they reappear.
func (s *Service) scan(ctx context.Context, lib Library, kind Kind, full bool, report jobs.Report) ([]string, error) {
	have, err := s.knownFiles(ctx, lib.ID)
	if err != nil {
		return nil, err
	}
	var problems []string
	type found struct {
		folder *source
		nodes.Entry
	}
	var files []found
	var unreadable []fileKey // folders whose files must not be marked missing
	for _, f := range lib.Folders {
		skip := func(rel string) { unreadable = append(unreadable, fileKey{f.NodeID, f.Path, rel}) }
		node, err := s.nodes.Get(f.NodeID)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s was skipped: %v", f.Path, err))
			skip("")
			continue
		}
		res, err := node.Walk(ctx, f.Path, kind.Extensions)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("Could not read %s: %v", f.Path, err))
			skip("")
			continue
		}
		for _, rel := range res.Unreadable {
			problems = append(problems, fmt.Sprintf("Could not read %s in %s", rel, f.Path))
			skip(rel)
		}
		// An empty folder that used to have files is usually a drive that is not
		// connected, so nothing is marked missing.
		if len(res.Entries) == 0 && hasUnder(have, f) {
			problems = append(problems, fmt.Sprintf("%s is empty. If it is on another drive, check that the drive is connected.", f.Path))
			skip("")
		}
		src := &source{ctx: ctx, node: node, folder: f, dirs: map[string][]string{}, lower: map[string]map[string]string{}}
		for _, e := range res.Entries {
			files = append(files, found{src, e})
		}
	}

	seen := map[fileKey]bool{}
	noProbe := false
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		report(float64(i)/float64(len(files)), fmt.Sprintf("%d of %d files", i, len(files)))
		key := fileKey{f.folder.folder.NodeID, f.folder.folder.Path, f.Rel}
		seen[key] = true
		old, exists := have[key]
		if exists && !full && !old.missing && old.size == f.Size && old.modified == f.Modified && (old.probed || !kind.Probe || noProbe) {
			continue
		}
		if settings.GetBackground(ctx, s.db).ScanPaused {
			return nil, jobs.ErrPaused // carries on from here: read files are skipped
		}
		in := File{Location: nodes.Location{Node: key.node, Root: key.root, Rel: key.rel}, Siblings: f.folder.siblings, Read: f.folder.read, index: f.folder.index}
		probed := false
		if kind.Probe && !noProbe {
			in.Probe, err = f.folder.node.Probe(ctx, key.root, key.rel)
			switch {
			case err == nil:
				probed = true
			case ctx.Err() != nil:
				return nil, ctx.Err()
			case errors.Is(err, media.ErrNoFFmpeg):
				noProbe = true
				problems = append(problems, "FFmpeg is not installed, so file details could not be read.")
			case errors.Is(err, nodes.ErrOffline):
				problems = append(problems, fmt.Sprintf("Lost the connection while reading %s.", f.Rel))
				continue
			default:
				// A damaged file is still listed. It is tried again if it changes.
				probed = true
				problems = append(problems, fmt.Sprintf("Could not read %s. The file may be damaged.", f.Rel))
			}
		}
		// A renamed file stays with its items, whatever its name says now.
		if old.pinned {
			probe, err := json.Marshal(in.Probe)
			if err != nil {
				return nil, err
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE files SET size = ?, modified_at = ?, probed = ?, probe = ?, missing_at = NULL WHERE id = ?`, f.Size, f.Modified, probed, string(probe), old.id); err != nil {
				return nil, err
			}
			continue
		}
		place, ok := kind.Identify(in)
		if !ok {
			problems = append(problems, fmt.Sprintf("Could not tell what %s is from its name.", in.Rel))
			continue
		}
		if err := s.save(ctx, lib.ID, in, f.Size, f.Modified, probed, place); err != nil {
			return nil, fmt.Errorf("save %s: %w", f.Rel, err)
		}
	}

	now := db.Now()
	for key, k := range have {
		if seen[key] || k.missing || slices.ContainsFunc(unreadable, func(dir fileKey) bool {
			return dir.node == key.node && dir.root == key.root && (dir.rel == "" || key.rel == dir.rel || strings.HasPrefix(key.rel, dir.rel+"/"))
		}) {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE files SET missing_at = ? WHERE id = ?`, now, k.id); err != nil {
			return nil, err
		}
	}
	return problems, s.refreshAvailable(ctx, lib.ID)
}

// source reads files next to the media in one library folder.
type source struct {
	ctx    context.Context
	node   nodes.Node
	folder Folder
	dirs   map[string][]string
	lower  map[string]map[string]string
}

func (s *source) index(dir string) map[string]string {
	if m, ok := s.lower[dir]; ok {
		return m
	}
	names := s.siblings(dir)
	m := make(map[string]string, len(names))
	for _, n := range names {
		m[strings.ToLower(n)] = n
	}
	s.lower[dir] = m
	return m
}

func (s *source) siblings(dir string) []string {
	if names, ok := s.dirs[dir]; ok {
		return names
	}
	names, err := s.node.ReadDir(s.ctx, s.folder.Path, dir)
	if err != nil {
		names = nil // artwork and NFO files are optional
	}
	s.dirs[dir] = names
	return names
}

func (s *source) read(rel string) ([]byte, error) {
	f, _, err := s.node.Open(s.ctx, s.folder.Path, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

func hasUnder(have map[fileKey]known, f Folder) bool {
	for key, k := range have {
		if !k.missing && key.node == f.NodeID && key.root == f.Path {
			return true
		}
	}
	return false
}

func (s *Service) knownFiles(ctx context.Context, lib int64) (map[fileKey]known, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, node_id, root, rel, size, modified_at, probed, missing_at IS NOT NULL, pinned FROM files WHERE library_id = ?`, lib)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[fileKey]known{}
	for rows.Next() {
		var k known
		var key fileKey
		if err := rows.Scan(&k.id, &key.node, &key.root, &key.rel, &k.size, &k.modified, &k.probed, &k.missing, &k.pinned); err != nil {
			return nil, err
		}
		out[key] = k
	}
	return out, rows.Err()
}

func (s *Service) save(ctx context.Context, lib int64, f File, size, mod int64, probed bool, place Placement) error {
	probe, err := json.Marshal(f.Probe)
	if err != nil {
		return err
	}
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var fileID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO files (library_id, node_id, root, rel, size, modified_at, probed, probe, added_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (library_id, node_id, root, rel) DO UPDATE SET size = excluded.size, modified_at = excluded.modified_at, probed = excluded.probed, probe = excluded.probe, missing_at = NULL
			RETURNING id`, lib, f.Node, f.Root, f.Rel, size, mod, probed, string(probe), db.Now()).Scan(&fileID); err != nil {
			return err
		}
		var parent *int64
		key := ""
		for _, spec := range place.Parents {
			key += "/" + spec.Key
			id, err := upsertItem(ctx, tx, lib, f, parent, key, spec, 0, false)
			if err != nil {
				return err
			}
			parent = &id
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM item_files WHERE file_id = ?`, fileID); err != nil {
			return err
		}
		for _, spec := range place.Items {
			id, err := upsertItem(ctx, tx, lib, f, parent, key+"/"+spec.Key, spec, f.Probe.DurationMs, true)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO item_files (item_id, file_id) VALUES (?, ?)`, id, fileID); err != nil {
				return err
			}
		}
		return nil
	})
}

func upsertItem(ctx context.Context, tx *sql.Tx, lib int64, f File, parent *int64, key string, sp Spec, duration int64, playable bool) (int64, error) {
	extra := "{}"
	if len(sp.Extra) > 0 {
		extra = string(sp.Extra)
	}
	var id int64
	// A scan fills in blanks but never erases details added by a metadata provider.
	err := tx.QueryRowContext(ctx, `INSERT INTO items (library_id, parent_id, type, key, title, sort_title, year, season, number, released, overview, rating, duration_ms, playable, extra, added_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (library_id, key) DO UPDATE SET
			parent_id = excluded.parent_id, season = excluded.season, number = excluded.number,
			title = CASE WHEN excluded.overview <> '' OR items.overview = '' THEN excluded.title ELSE items.title END,
			sort_title = CASE WHEN excluded.overview <> '' OR items.overview = '' THEN excluded.sort_title ELSE items.sort_title END,
			year = CASE WHEN excluded.year > 0 THEN excluded.year ELSE items.year END,
			released = coalesce(nullif(excluded.released, ''), items.released),
			overview = coalesce(nullif(excluded.overview, ''), items.overview),
			rating = coalesce(nullif(excluded.rating, ''), items.rating),
			duration_ms = CASE WHEN excluded.duration_ms > 0 THEN excluded.duration_ms ELSE items.duration_ms END,
			extra = CASE WHEN excluded.extra <> '{}' THEN excluded.extra ELSE items.extra END
		RETURNING id`,
		lib, parent, sp.Type, key, sp.Title, SortTitle(sp.Title), sp.Year, sp.Season, sp.Number, sp.Released, sp.Overview, sp.Rating, duration, playable, extra, db.Now()).Scan(&id)
	if err != nil {
		return 0, err
	}
	for source, value := range sp.External {
		if _, err := tx.ExecContext(ctx, `INSERT INTO item_external_ids (item_id, source, value) VALUES (?, ?, ?)
			ON CONFLICT DO UPDATE SET value = excluded.value`, id, source, value); err != nil {
			return 0, err
		}
	}
	for kind, rel := range sp.Images {
		if _, err := tx.ExecContext(ctx, `INSERT INTO item_images (item_id, kind, node_id, root, rel) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET node_id = excluded.node_id, root = excluded.root, rel = excluded.rel`, id, kind, f.Node, f.Root, rel); err != nil {
			return 0, err
		}
	}
	for _, g := range sp.Genres {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO item_tags (item_id, kind, value) VALUES (?, 'genre', ?)`, id, g); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// refreshAvailable shows items that have a file on disk and hides the rest.
func (s *Service) refreshAvailable(ctx context.Context, lib int64) error {
	_, err := s.db.ExecContext(ctx, `WITH RECURSIVE present(id) AS (
			SELECT i.id FROM items i JOIN item_files x ON x.item_id = i.id JOIN files f ON f.id = x.file_id
				WHERE i.library_id = ?1 AND f.missing_at IS NULL
			UNION SELECT i.parent_id FROM items i JOIN present p ON p.id = i.id WHERE i.parent_id IS NOT NULL)
		UPDATE items SET available = (id IN (SELECT id FROM present))
		WHERE library_id = ?1 AND available <> (id IN (SELECT id FROM present))`, lib)
	return err
}

// SortTitle ignores a leading article and pads numbers, so Part 2 comes before
// Part 10.
func SortTitle(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	for _, a := range []string{"the ", "a ", "an "} {
		if rest, ok := strings.CutPrefix(t, a); ok && rest != "" {
			t = rest
			break
		}
	}
	var b strings.Builder
	digits := ""
	flush := func() {
		if digits != "" {
			b.WriteString(strings.Repeat("0", max(0, 6-len(digits))) + digits)
			digits = ""
		}
	}
	for _, r := range t {
		if r >= '0' && r <= '9' {
			digits += string(r)
			continue
		}
		flush()
		if !unicode.IsPunct(r) {
			b.WriteRune(r)
		}
	}
	flush()
	return b.String()
}
