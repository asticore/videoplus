package library

// Cleaning up: what takes the space and whether anyone plays it. Files go to
// the same bin as removed duplicates, so nothing is deleted in one step.

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// CleanupFile is one file and what is known about its use.
type CleanupFile struct {
	FileID  int64    `json:"fileId"`
	ItemID  int64    `json:"itemId"`
	Title   string   `json:"title"`
	Library string   `json:"library"`
	Path    string   `json:"path"`
	Size    int64    `json:"size"`
	Added   int64    `json:"added"`
	Played  int64    `json:"played"` // last time anyone played or marked it, 0 for never
	People  []string `json:"people"` // who did
}

type CleanupList struct {
	Total int           `json:"total"`
	Bytes int64         `json:"bytes"`
	Files []CleanupFile `json:"files"` // the first of Total
}

type CleanupInput struct {
	Files []int64 `json:"files"`
}

const cleanupShown = 200

type use struct {
	added, played int64
	people        []string
}

// uses reads when each file was added, and who has played it.
func (s *Service) uses(ctx context.Context) (map[int64]*use, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT f.id, f.added_at, coalesce(p.updated_at, 0), coalesce(u.name, '')
		FROM files f LEFT JOIN item_files x ON x.file_id = f.id
		LEFT JOIN progress p ON p.item_id = x.item_id AND (p.completed = 1 OR p.position > 0 OR p.plays > 0)
		LEFT JOIN users u ON u.id = p.user_id
		WHERE f.missing_at IS NULL ORDER BY u.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*use{}
	for rows.Next() {
		var id, added, played int64
		var name string
		if err := rows.Scan(&id, &added, &played, &name); err != nil {
			return nil, err
		}
		x := out[id]
		if x == nil {
			x = &use{added: added, people: []string{}}
			out[id] = x
		}
		x.played = max(x.played, played)
		if name != "" && !slices.Contains(x.people, name) {
			x.people = append(x.people, name)
		}
	}
	return out, rows.Err()
}

func (s *Service) handleCleanupList(w http.ResponseWriter, r *http.Request) error {
	ctx, q := r.Context(), r.URL.Query()
	all, err := s.copies(ctx, auth.From(ctx))
	if err != nil {
		return err
	}
	uses, err := s.uses(ctx)
	if err != nil {
		return err
	}
	// A file holding two episodes is one file.
	files, at := []CleanupFile{}, map[int64]int{}
	for _, c := range all {
		if i, ok := at[c.FileID]; ok {
			if !strings.Contains(files[i].Title, c.Title) {
				files[i].Title += ", " + c.Title
			}
			continue
		}
		u := uses[c.FileID]
		if u == nil {
			continue
		}
		at[c.FileID] = len(files)
		files = append(files, CleanupFile{c.FileID, c.ItemID, c.Title, c.Library, c.Path, c.Size, u.added, u.played, u.people})
	}
	library, show := q.Get("library"), q.Get("show")
	idle := httpx.QueryInt(r, "idle", 0, 0, 36500)
	before := db.Now() - int64(idle)*24*time.Hour.Milliseconds()
	files = slices.DeleteFunc(files, func(f CleanupFile) bool {
		return library != "" && f.Library != library ||
			show == "never" && f.Played != 0 ||
			show == "watched" && f.Played == 0 ||
			// Never played counts from when it was added.
			idle > 0 && cmp.Or(f.Played, f.Added) > before
	})
	switch q.Get("sort") {
	case "added":
		slices.SortStableFunc(files, func(a, b CleanupFile) int { return cmp.Compare(a.Added, b.Added) })
	case "played":
		slices.SortStableFunc(files, func(a, b CleanupFile) int { return cmp.Compare(a.Played, b.Played) })
	default:
		slices.SortStableFunc(files, func(a, b CleanupFile) int { return cmp.Compare(b.Size, a.Size) })
	}
	out := CleanupList{Total: len(files)}
	for _, f := range files {
		out.Bytes += f.Size
	}
	out.Files = files[:min(len(files), cleanupShown)]
	return httpx.JSON(w, out)
}

func (s *Service) handleCleanupRemove(w http.ResponseWriter, r *http.Request) error {
	var in CleanupInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if len(in.Files) == 0 {
		return httpx.BadRequest("Choose at least one file.")
	}
	if !s.scanning.TryLock() {
		return httpx.Conflict("A library is being scanned. Try again when it has finished.")
	}
	defer s.scanning.Unlock()
	all, err := s.copies(ctx, auth.From(ctx))
	if err != nil {
		return err
	}
	files := map[int64]Copy{}
	for _, c := range all {
		files[c.FileID] = c
	}
	for _, id := range in.Files {
		if _, ok := files[id]; !ok {
			return httpx.Conflict("The list has changed, so nothing was removed. Look again.")
		}
	}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(in.Files))) {
		if err := s.setAside(ctx, files[id]); err != nil {
			return err
		}
		if err := s.refreshFile(ctx, id); err != nil {
			return err
		}
	}
	return httpx.NoContent(w)
}
