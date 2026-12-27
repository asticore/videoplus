package convert

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

// task is a row of convert_tasks.
type task struct {
	id, library, file int64
	kind, status      string
	at                nodes.Location // the original
	out, old          string
	rule              json.RawMessage
	size, modified    int64
	outSize           int64
	outModified       int64
	score             *float64
	note              string
	attempts          int
}

const taskColumns = `id, coalesce(library_id, 0), coalesce(file_id, 0), kind, status, node_id, root, rel, out_rel, old_rel, rule, size_before, modified, size_after, out_modified, score, note, attempts`

func scanTask(row interface{ Scan(...any) error }) (task, error) {
	var t task
	var rule string
	err := row.Scan(&t.id, &t.library, &t.file, &t.kind, &t.status, &t.at.Node, &t.at.Root, &t.at.Rel, &t.out, &t.old, &rule, &t.size, &t.modified, &t.outSize, &t.outModified, &t.score, &t.note, &t.attempts)
	t.rule = json.RawMessage(rule)
	return t, err
}

func (s *service) task(ctx context.Context, id int64) (task, error) {
	return scanTask(s.DB.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM convert_tasks WHERE id = ?`, id))
}

// tasks reads every row before returning, so the connection is free again.
func (s *service) tasks(ctx context.Context, where string, args ...any) ([]task, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+taskColumns+` FROM convert_tasks WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (t task) beside(name string) nodes.Location {
	l := t.at
	l.Rel = path.Join(path.Dir(l.Rel), name)
	return l
}

// The files we make start with a dot, so scans skip them.
func (t task) newFile(ext string) nodes.Location {
	return t.beside(fmt.Sprintf(".videoplus-new-%d%s", t.id, ext))
}
func (t task) oldFile() nodes.Location {
	return t.beside(fmt.Sprintf(".videoplus-old-%d%s", t.id, path.Ext(t.at.Rel)))
}

func (t task) convertRule() (Rule, error) {
	var r Rule
	return r, json.Unmarshal(t.rule, &r)
}

type libraryFile struct {
	id, size, modified int64
	at                 nodes.Location
	probe              media.Probe
}

func (s *service) libraryFiles(ctx context.Context, lib int64) ([]libraryFile, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, node_id, root, rel, size, modified_at, probe FROM files WHERE library_id = ? AND missing_at IS NULL AND probed = 1 ORDER BY rel`, lib)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []libraryFile
	for rows.Next() {
		var f libraryFile
		var probe string
		if err := rows.Scan(&f.id, &f.at.Node, &f.at.Root, &f.at.Rel, &f.size, &f.modified, &probe); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(probe), &f.probe); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Preview shows what a rule would do, before anything is changed.
type Preview struct {
	Total    int           `json:"total"`
	Convert  int           `json:"convert"`
	SizeNow  int64         `json:"sizeNow"`  // of the files to convert
	Estimate int64         `json:"estimate"` // of the same files afterwards, a rough guess
	Skipped  []SkipReason  `json:"skipped"`
	Files    []PreviewFile `json:"files"` // the 100 with the biggest saving
	// Tdarr is how many files would be sent to Tdarr.
	Tdarr int `json:"tdarr"`

	picked []libraryFile
}

type SkipReason struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type PreviewFile struct {
	Name     string   `json:"name"`
	Size     int64    `json:"size"`
	Estimate int64    `json:"estimate"`
	What     []string `json:"what"`
	Warnings []string `json:"warnings"`
}

// history remembers what was done with the files of a library.
type history struct {
	undone map[nodes.Location]bool
	active map[nodes.Location]bool
	copies map[nodes.Location]bool
	seen   map[string]string
	// damaged files are not converted, because that would hide the damage.
	damaged map[int64]bool
}

func fingerprint(l nodes.Location, size, modified int64, key string) string {
	return fmt.Sprint(l.Node, "\x00", l.Root, "\x00", l.Rel, "\x00", size, "\x00", modified, "\x00", key)
}

func (s *service) history(ctx context.Context) (history, error) {
	h := history{map[nodes.Location]bool{}, map[nodes.Location]bool{}, map[nodes.Location]bool{}, map[string]string{}, map[int64]bool{}}
	rows, err := s.DB.QueryContext(ctx, `SELECT status, node_id, root, rel, out_rel, rule_key, size_before, modified, size_after, out_modified, coalesce(json_extract(rule, '$.keepBoth'), 0) FROM convert_tasks WHERE kind = 'convert'`)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for rows.Next() {
		var status, out, key string
		var l nodes.Location
		var size, mod, outSize, outMod int64
		var both bool
		if err := rows.Scan(&status, &l.Node, &l.Root, &l.Rel, &out, &key, &size, &mod, &outSize, &outMod, &both); err != nil {
			return h, err
		}
		result := nodes.Location{Node: l.Node, Root: l.Root, Rel: out}
		switch status {
		case "undone":
			h.undone[l] = true
		case "done":
			if both {
				h.copies[result] = true
				h.seen[fingerprint(l, size, mod, key)] = "Already converted"
			}
			h.seen[fingerprint(result, outSize, outMod, key)] = "Already converted"
		case "kept", "failed":
			h.seen[fingerprint(l, size, mod, key)] = "Tried before, and the original was kept"
		default:
			h.active[l] = true
		}
	}
	if err := rows.Close(); err != nil {
		return h, err
	}
	bad, err := s.DB.QueryContext(ctx, `SELECT h.file_id`+healthFrom+` WHERE h.problem <> ''`)
	if err != nil {
		return h, err
	}
	defer bad.Close()
	for bad.Next() {
		var id int64
		if err := bad.Scan(&id); err != nil {
			return h, err
		}
		h.damaged[id] = true
	}
	return h, bad.Err()
}

func (h history) reason(f libraryFile, key string) string {
	switch {
	case h.active[f.at]:
		return "Already in the queue"
	case h.damaged[f.id]:
		return "Damaged, see Damaged files"
	case h.undone[f.at]:
		return "You put the original back"
	case h.copies[f.at]:
		return "A converted copy"
	}
	return h.seen[fingerprint(f.at, f.size, f.modified, key)]
}

func (s *service) preview(ctx context.Context, lib int64, r Rule) (Preview, error) {
	p := Preview{Skipped: []SkipReason{}, Files: []PreviewFile{}}
	files, err := s.libraryFiles(ctx, lib)
	if err != nil {
		return p, err
	}
	p.Total = len(files)
	if r.TdarrLibrary != "" {
		unsent, err := s.unsent(ctx, lib)
		p.Tdarr = len(unsent)
		return p, err
	}
	h, err := s.history(ctx)
	if err != nil {
		return p, err
	}
	reasons, key := map[string]int{}, r.key()
	place := map[nodes.Location]bool{}
	for _, f := range files {
		place[f.at] = true
	}
	for _, f := range files {
		why := h.reason(f, key)
		var pl plan
		if why == "" {
			pl = makePlan(r, f.probe, f.size, f.at.Rel)
			why = pl.skip
		}
		if why == "" {
			if _, err := s.mover(f.at.Node); err != nil {
				why = sentence(err)
			}
		}
		if why == "" && !r.KeepBoth && pl.ext != path.Ext(f.at.Rel) {
			other := f.at
			if other.Rel = withExt(f.at.Rel, pl.ext); place[other] {
				why = "There is already a file with the new name"
			}
		}
		if why != "" {
			reasons[why]++
			continue
		}
		p.Convert++
		p.SizeNow += f.size
		p.Estimate += pl.estimate
		p.picked = append(p.picked, f)
		if pl.warnings == nil {
			pl.warnings = []string{}
		}
		p.Files = append(p.Files, PreviewFile{f.at.Rel, f.size, pl.estimate, pl.what, pl.warnings})
	}
	for why, n := range reasons {
		p.Skipped = append(p.Skipped, SkipReason{why, n})
	}
	slices.SortFunc(p.Skipped, func(a, b SkipReason) int {
		return cmp.Or(b.Count-a.Count, cmp.Compare(a.Reason, b.Reason))
	})
	slices.SortStableFunc(p.Files, func(a, b PreviewFile) int { return cmp.Compare(b.Size-b.Estimate, a.Size-a.Estimate) })
	p.Files = p.Files[:min(len(p.Files), 100)]
	return p, nil
}

// queue adds every file the rule applies to. minAge leaves out files that may
// still be copied into the folder.
func (s *service) queue(ctx context.Context, lib int64, r Rule, minAge int64) (int, error) {
	if r.TdarrLibrary != "" {
		return s.sendToTdarr(ctx, lib, r.TdarrLibrary, minAge)
	}
	p, err := s.preview(ctx, lib, r)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return 0, err
	}
	n, now := 0, db.Now()
	for _, f := range p.picked {
		if f.modified > now-minAge {
			continue
		}
		if err := s.add(ctx, "convert", lib, f, string(raw), r.key()); err != nil {
			return n, err
		}
		n++
	}
	if n > 0 {
		s.changed()
		s.signal()
	}
	return n, nil
}

func (s *service) add(ctx context.Context, kind string, lib int64, f libraryFile, rule, key string) error {
	now := db.Now()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO convert_tasks (kind, status, library_id, file_id, node_id, root, rel, rule, rule_key, size_before, modified, run_at, created_at)
		VALUES (?, 'queued', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		kind, lib, f.id, f.at.Node, f.at.Root, f.at.Rel, rule, key, f.size, f.modified, now, now)
	return err
}

func (s *service) rule(ctx context.Context, lib int64) (Rule, error) {
	var raw string
	r := defaultRule()
	rows, err := s.DB.QueryContext(ctx, `SELECT rule FROM convert_rules WHERE library_id = ?`, lib)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	if !rows.Next() {
		return r, rows.Err()
	}
	if err := rows.Scan(&raw); err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return r, err
	}
	return r.clean(), rows.Close()
}

// planAll queues new files for the libraries that are switched on.
func (s *service) planAll(ctx context.Context) error {
	set, err := s.settings(ctx)
	if err != nil {
		return err
	}
	libs, err := s.libraries(ctx)
	if err != nil {
		return err
	}
	const settled = 5 * 60_000
	for _, l := range libs {
		if l.Rule.Auto {
			if _, err := s.queue(ctx, l.ID, l.Rule, settled); err != nil {
				s.log(ctx, "could not plan conversions for "+l.Name, err)
			}
		}
		if set.CheckNew != "" {
			if _, err := s.queueChecks(ctx, l.ID, set.CheckNew == "thorough", true, settled); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// Library is a library that has videos, and its rule.
type Library struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Files int    `json:"files"`
	Size  int64  `json:"size"`
	Saved bool   `json:"saved"` // someone set this rule up
	Rule  Rule   `json:"rule"`
	// Languages found in the files, for choosing tracks.
	AudioLanguages    []string `json:"audioLanguages"`
	SubtitleLanguages []string `json:"subtitleLanguages"`
}

// libraries leaves out photos, which are people's own memories, and private
// libraries, which an admin may not look into.
func (s *service) libraries(ctx context.Context) ([]Library, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT l.id, l.name, l.kind, count(*), sum(f.size), EXISTS (SELECT 1 FROM convert_rules r WHERE r.library_id = l.id)
		FROM libraries l JOIN files f ON f.library_id = l.id AND f.missing_at IS NULL AND json_extract(f.probe, '$.video.codec') IS NOT NULL
		WHERE l.kind <> 'photos' AND l.owner_id IS NULL GROUP BY l.id ORDER BY l.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Library{}
	for rows.Next() {
		l := Library{AudioLanguages: []string{}, SubtitleLanguages: []string{}}
		if err := rows.Scan(&l.ID, &l.Name, &l.Kind, &l.Files, &l.Size, &l.Saved); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Rule, err = s.rule(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *service) library(ctx context.Context, id int64) (Library, error) {
	all, err := s.libraries(ctx)
	if err != nil {
		return Library{}, err
	}
	if i := slices.IndexFunc(all, func(l Library) bool { return l.ID == id }); i >= 0 {
		return all[i], nil
	}
	return Library{}, errNoLibrary
}

// tracksIn lists the languages that a library's tracks use.
func (s *service) tracksIn(ctx context.Context, lib int64, kind string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT json_extract(t.value, '$.language') FROM files f, json_each(f.probe, '$.'||?) t WHERE f.library_id = ? AND f.missing_at IS NULL`, kind, lib)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var l *string
		if err := rows.Scan(&l); err != nil {
			return nil, err
		}
		if l != nil {
			found = append(found, *l)
		}
	}
	found = codes(found)
	slices.Sort(found)
	return found, rows.Err()
}
