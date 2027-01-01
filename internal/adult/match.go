package adult

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
)

// runMatch fills in the details of dated scenes that have none yet. Its progress
// names no title: admins who are not allowed can see the job list.
func (s *service) runMatch(ctx context.Context, _ json.RawMessage, report jobs.Report) error {
	c, err := s.settings(ctx)
	if err != nil || c.APIKey == "" {
		return err
	}
	type scene struct {
		id                       int64
		title, date, extra, name string
	}
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.title, i.released, i.extra, p.title FROM items i JOIN libraries l ON l.id = i.library_id JOIN items p ON p.id = i.parent_id
		WHERE l.kind = 'adult' AND i.type = 'scene' AND i.released <> '' AND json_extract(i.extra, '$.stash') IS NULL LIMIT 500`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var list []scene
	for rows.Next() {
		var x scene
		if err := rows.Scan(&x.id, &x.title, &x.date, &x.extra, &x.name); err != nil {
			return err
		}
		list = append(list, x)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	studios := map[string]*stashStudio{}
	for n, x := range list {
		report(float64(n)/float64(len(list)), "Matching scenes")
		st, seen := studios[x.name]
		if !seen {
			if st, err = s.studio(ctx, "name", x.name); err != nil {
				return err
			}
			studios[x.name] = st
		}
		if st == nil {
			continue
		}
		found, err := s.scenes(ctx, "studios", st.ID, x.date, 1)
		if err != nil {
			return err
		}
		m := pick(found, x.title)
		if m == nil {
			continue
		}
		extra, err := json.Marshal(Extra{Studio: x.name, Performers: m.performers(), Stash: m.ID})
		if err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE items SET title = ?, sort_title = ?, overview = ?, extra = ?, updated_at = ? WHERE id = ?`,
			m.Title, library.SortTitle(m.Title), m.Details, string(extra), db.Now(), x.id); err != nil {
			return err
		}
	}
	return nil
}

// pick chooses among the scenes a studio released on one day: the only one, or
// the one whose title or performers the file name holds.
func pick(found []stashScene, name string) *stashScene {
	if len(found) == 1 {
		return &found[0]
	}
	name = key(name)
	var hit *stashScene
	for i, f := range found {
		ok := f.Title != "" && strings.Contains(name, key(f.Title))
		for _, p := range f.performers() {
			ok = ok || strings.Contains(name, key(p))
		}
		if ok {
			if hit != nil {
				return nil // two fit, so leave it
			}
			hit = &found[i]
		}
	}
	return hit
}

func key(s string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", ".", "", "-", "", "_", "", "'", "").Replace(s))
}
