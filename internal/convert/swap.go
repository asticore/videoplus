package convert

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

// Replacing a file is two renames and a database change, and the power can fail
// between any of them. So swap and undo look at which files exist, do the next
// step, and can be run again at any point without harm.

// later keeps a task open and says why.
func (s *service) later(ctx context.Context, t task, why string) {
	s.save(ctx, t, `run_at = ?, note = ?`, db.Now()+(2*time.Minute).Milliseconds(), why)
	s.changed()
}

func (s *service) watched(ctx context.Context, l nodes.Location) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM progress p JOIN item_files x ON x.item_id = p.item_id JOIN files f ON f.id = x.file_id
		WHERE f.node_id = ? AND f.root = ? AND f.rel = ? AND p.updated_at > ? AND p.completed = 0`, l.Node, l.Root, l.Rel, db.Now()-300_000).Scan(&n)
	return n > 0, err
}

// swap puts a checked file in its place.
func (s *service) swap(ctx context.Context, id int64) error {
	ctx = context.WithoutCancel(ctx)
	s.swapping.Lock()
	defer s.swapping.Unlock()
	t, err := s.task(ctx, id)
	if err != nil || t.status != "ready" {
		return err
	}
	rule, err := t.convertRule()
	if err != nil {
		return err
	}
	if busy, err := s.watched(ctx, t.at); err != nil {
		return err
	} else if busy && !rule.KeepBoth {
		s.later(ctx, t, "Ready. The original is replaced when nobody is watching it.")
		return nil
	}
	m, err := s.mover(t.at.Node)
	if err != nil {
		s.later(ctx, t, "Ready, but it could not be put in place yet. "+sentence(err))
		return nil
	}
	made, old, final := t.newFile(path.Ext(t.out)), t.oldFile(), t.at
	final.Rel = t.out
	names, err := s.names(ctx, t.at)
	if err != nil {
		s.later(ctx, t, "Ready, but it could not be put in place yet. "+sentence(err))
		return nil
	}
	giveUp := func(why string) error {
		if err := s.removeIfThere(ctx, made); err != nil {
			s.log(ctx, "could not remove a temporary file", err)
		}
		s.finish(ctx, t, "failed", why)
		s.changed()
		return nil
	}
	moved := has(names, old.Rel)
	if has(names, made.Rel) {
		if !moved {
			// Nothing has been touched yet, so this is the moment to be sure.
			now, err := s.stat(ctx, t.at)
			if err != nil {
				s.later(ctx, t, "Ready, but the original could not be read. "+sentence(err))
				return nil
			}
			if now.Size != t.size || now.Modified != t.modified {
				return giveUp("The original changed during the conversion, so it was kept.")
			}
			if taken(names, t.out, t.at.Rel) {
				return giveUp(fmt.Sprintf("There is already a file called %s, so the original was kept.", path.Base(t.out)))
			}
			// Asked here, before anything moves. A swap that already began
			// is always finished.
			if !rule.KeepBoth && !rule.AutoReplace {
				var approved bool
				if err := s.DB.QueryRowContext(ctx, `SELECT approved FROM convert_tasks WHERE id = ?`, t.id).Scan(&approved); err != nil {
					return err
				}
				if !approved {
					s.save(ctx, t, `run_at = ?, note = ?`, int64(math.MaxInt64), "Waiting for you: replace the original with the new file, or discard it.")
					s.changed()
					return nil
				}
			}
			if !rule.KeepBoth {
				if err := m.Rename(ctx, t.at.Root, t.at.Rel, old.Rel); err != nil {
					s.later(ctx, t, "Ready, but the original could not be moved. "+sentence(err))
					return nil
				}
				moved = true
			}
		}
		if err := m.Rename(ctx, t.at.Root, made.Rel, t.out); err != nil {
			if moved {
				if back := m.Rename(ctx, t.at.Root, old.Rel, t.at.Rel); back != nil {
					s.Log.Error("could not put the original back, trying again soon", "file", t.at.Rel, "saved as", old.Rel, "error", back)
				}
			}
			s.later(ctx, t, "Ready, but it could not be put in place yet. "+sentence(err))
			return nil
		}
	} else if !has(names, t.out) || !moved && !rule.KeepBoth {
		if moved && !has(names, t.at.Rel) {
			if err := m.Rename(ctx, t.at.Root, old.Rel, t.at.Rel); err != nil {
				s.later(ctx, t, "The new file disappeared, and the original could not be put back yet. "+sentence(err))
				return nil
			}
		}
		return giveUp("The new file disappeared, so nothing was replaced.")
	}
	e, err := s.stat(ctx, final)
	if err != nil {
		return err // the files are in place, so this runs again
	}
	if rule.KeepBoth {
		s.save(ctx, t, `status = 'done', out_modified = ?, finished_at = ?`, e.Modified, db.Now())
		s.changed()
		return s.scanAfter(ctx, t)
	}
	if err := s.point(ctx, t.at, final, e); err != nil {
		return err
	}
	s.save(ctx, t, `status = 'done', old_rel = ?, out_modified = ?, finished_at = ?`, old.Rel, e.Modified, db.Now())
	s.changed()
	s.Hub.Publish(events.Event{Type: "convert.done", Data: map[string]any{"fileId": t.file, "libraryId": t.library, "sizeBefore": t.size, "sizeAfter": e.Size}})
	return nil
}

func (s *service) scanAfter(ctx context.Context, t task) error {
	if t.library == 0 {
		return nil
	}
	return s.Library.QueueScan(ctx, t.library, false)
}

// point makes the library use another file, so watch history and links stay.
func (s *service) point(ctx context.Context, from, to nodes.Location, e nodes.Entry) error {
	node, err := s.Nodes.Get(to.Node)
	if err != nil {
		return err
	}
	probe, err := node.Probe(ctx, to.Root, to.Rel)
	if err != nil {
		if !errors.Is(err, media.ErrNoFFmpeg) {
			return err
		}
	}
	raw, err := json.Marshal(probe)
	if err != nil {
		return err
	}
	var libs []int64 // that need a scan, because one ran at the wrong moment
	err = db.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		if from.Rel != to.Rel {
			if _, err := tx.ExecContext(ctx, `DELETE FROM files AS f WHERE node_id = ? AND root = ? AND rel = ?
				AND EXISTS (SELECT 1 FROM files o WHERE o.library_id = f.library_id AND o.node_id = f.node_id AND o.root = f.root AND o.rel = ?)`, to.Node, to.Root, to.Rel, from.Rel); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT library_id FROM files WHERE node_id = ? AND root = ? AND rel = ? AND missing_at IS NOT NULL`, from.Node, from.Root, from.Rel)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			libs = append(libs, id)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE files SET rel = ?, size = ?, modified_at = ?, probed = ?, probe = ?, missing_at = NULL WHERE node_id = ? AND root = ? AND rel = ?`,
			to.Rel, e.Size, e.Modified, probe.Container != "", string(raw), from.Node, from.Root, from.Rel)
		return err
	})
	for _, id := range libs {
		err = errors.Join(err, s.Library.QueueScan(ctx, id, false))
	}
	return err
}

// undo puts the original back and deletes the converted file.
func (s *service) undo(ctx context.Context, id int64) error {
	ctx = context.WithoutCancel(ctx)
	s.swapping.Lock()
	defer s.swapping.Unlock()
	t, err := s.task(ctx, id)
	if err != nil || t.status != "undoing" {
		return err
	}
	rule, err := t.convertRule()
	if err != nil {
		return err
	}
	fail := func(err error) error {
		s.later(ctx, t, "The original could not be put back yet. "+sentence(err))
		return nil
	}
	m, err := s.mover(t.at.Node)
	if err != nil {
		return fail(err)
	}
	final, made := t.at, t.newFile(path.Ext(t.out))
	final.Rel = t.out
	names, err := s.names(ctx, t.at)
	if err != nil {
		return fail(err)
	}
	// Until the last step, the converted file is only moved out of the way.
	pending := rule.KeepBoth && has(names, t.out) || !rule.KeepBoth && has(names, t.old)
	if pending && has(names, t.out) && !has(names, made.Rel) {
		if err := m.Rename(ctx, t.at.Root, t.out, made.Rel); err != nil {
			return fail(err)
		}
	}
	if !rule.KeepBoth {
		if has(names, t.old) {
			if err := m.Rename(ctx, t.at.Root, t.old, t.at.Rel); err != nil {
				return fail(err)
			}
		}
		e, err := s.stat(ctx, t.at)
		if err != nil {
			return fail(err)
		}
		if err := s.point(ctx, final, t.at, e); err != nil {
			return fail(err)
		}
	}
	if err := s.removeIfThere(ctx, made); err != nil {
		return fail(err)
	}
	s.save(ctx, t, `status = 'undone', old_rel = '', note = '', finished_at = ?`, db.Now())
	s.changed()
	if rule.KeepBoth {
		return s.scanAfter(ctx, t)
	}
	return nil
}

func (s *service) deleteOriginals(ctx context.Context, where string, args ...any) (int, error) {
	s.swapping.Lock()
	defer s.swapping.Unlock()
	list, err := s.tasks(ctx, `status = 'done' AND old_rel <> '' AND `+where, args...)
	if err != nil {
		return 0, err
	}
	n := 0
	var first error
	for _, t := range list {
		old, final := t.at, t.at
		old.Rel, final.Rel = t.old, t.out
		// Never delete the last copy.
		_, err := s.stat(ctx, final)
		if err == nil {
			err = s.removeIfThere(ctx, old)
		}
		if err != nil {
			if first == nil && !errors.Is(err, nodes.ErrOffline) {
				first = fmt.Errorf("%s: %w", old.Rel, err)
			}
			continue
		}
		s.save(ctx, t, `old_rel = ''`)
		n++
	}
	if n > 0 {
		s.changed()
	}
	return n, first
}
