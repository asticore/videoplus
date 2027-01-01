package watching

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
)

// Play is one sitting.
type Play struct {
	User      string `json:"user"`
	ItemID    int64  `json:"itemId"`
	Title     string `json:"title"`
	StartedAt int64  `json:"startedAt"`
	UpdatedAt int64  `json:"updatedAt"`
	Position  int64  `json:"position"`
	Length    int64  `json:"length"`
	WatchedMs int64  `json:"watchedMs"`
	Completed bool   `json:"completed"`
	// Bytes is worked out from the file's size and the time watched.
	Bytes int64 `json:"bytes"`
}

type Total struct {
	Name      string `json:"name"`
	Plays     int    `json:"plays"`
	WatchedMs int64  `json:"watchedMs"`
	Bytes     int64  `json:"bytes"`
}

type Stats struct {
	Now    []Play  `json:"now"`
	Recent []Play  `json:"recent"`
	People []Total `json:"people"`
	Titles []Total `json:"titles"` // most watched first
	Days   []Total `json:"days"`   // name is YYYY-MM-DD, oldest first
}

const (
	// Players save every ten seconds, and a background tab about once a minute.
	liveFor  = 90 * time.Second
	keepFor  = 2 * 365 * 24 * time.Hour
	maxPlays = 5000
)

func (s *service) statsRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/watching/stats", Access: httpx.Admin, Summary: "Who is watching, history and data sent. Query: days (default 30)", Resp: Stats{}, Handle: s.handleStats},
		{Method: "GET", Path: "/api/watching/history", Access: httpx.User, Summary: "What you have watched. Admins may add user (an id, or all)", Resp: []Play{}, Handle: s.handleHistory},
	}
}

// plays lists sittings the viewer may see, newest first. Titles from libraries
// the viewer cannot see, and from kinds kept out of search, are left out.
func (s *service) plays(ctx context.Context, viewer auth.User, since int64, only int64) ([]Play, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT u.name, p.item_id, p.started_at, p.updated_at, p.position, p.watched_ms, p.completed,
			coalesce((SELECT json_object('size', f.size, 'probe', json(f.probe)) FROM item_files x JOIN files f ON f.id = x.file_id
				WHERE x.item_id = p.item_id AND f.missing_at IS NULL ORDER BY f.size DESC LIMIT 1), '')
		FROM watching_plays p JOIN users u ON u.id = p.user_id
		WHERE p.updated_at >= ? AND (? = 0 OR p.user_id = ?) ORDER BY p.updated_at DESC LIMIT ?`, since, only, only, maxPlays)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []Play
	var list []int64
	for rows.Next() {
		var p Play
		var file string
		if err := rows.Scan(&p.User, &p.ItemID, &p.StartedAt, &p.UpdatedAt, &p.Position, &p.WatchedMs, &p.Completed, &file); err != nil {
			return nil, err
		}
		var f struct {
			Size  int64       `json:"size"`
			Probe media.Probe `json:"probe"`
		}
		if file != "" && json.Unmarshal([]byte(file), &f) == nil && f.Probe.DurationMs > 0 {
			p.Length = f.Probe.DurationMs
			p.Bytes = int64(float64(f.Size) * min(1, float64(p.WatchedMs)/float64(p.Length)))
		}
		all, list = append(all, p), append(list, p.ItemID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	items, err := s.Library.Remembered(ctx, viewer, list)
	if err != nil {
		return nil, err
	}
	titles := map[int64]string{}
	for _, i := range items {
		titles[i.ID] = i.Title
		if i.ParentTitle != "" {
			titles[i.ID] = i.ParentTitle + " · " + i.Title
		}
	}
	out := []Play{}
	for _, p := range all {
		if p.Title = titles[p.ItemID]; p.Title != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *service) handleHistory(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	only := u.ID
	if v := r.URL.Query().Get("user"); v != "" {
		if u.Role != "admin" {
			return httpx.Forbidden("Only an admin can see what other people watched.")
		}
		if v == "all" {
			only = 0
		} else if only, _ = strconv.ParseInt(v, 10, 64); only <= 0 {
			return httpx.BadRequest("That person is not known.")
		}
	}
	out, err := s.plays(r.Context(), u, 0, only)
	if err != nil {
		return err
	}
	return httpx.JSON(w, out[:min(len(out), 200)])
}

func (s *service) handleStats(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	days := httpx.QueryInt(r, "days", 30, 1, 730)
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM watching_plays WHERE updated_at < ?`, db.Now()-keepFor.Milliseconds()); err != nil {
		return err
	}
	list, err := s.plays(ctx, auth.From(ctx), db.Now()-int64(days)*24*time.Hour.Milliseconds(), 0)
	if err != nil {
		return err
	}
	return httpx.JSON(w, summarise(list, db.Now()))
}

func summarise(list []Play, now int64) Stats {
	st := Stats{Now: []Play{}, Recent: list[:min(len(list), 100)], People: []Total{}, Titles: []Total{}, Days: []Total{}}
	group := func(into *[]Total, at map[string]int, name string, p Play) {
		i, ok := at[name]
		if !ok {
			i = len(*into)
			at[name] = i
			*into = append(*into, Total{Name: name})
		}
		t := &(*into)[i]
		t.Plays, t.WatchedMs, t.Bytes = t.Plays+1, t.WatchedMs+p.WatchedMs, t.Bytes+p.Bytes
	}
	people, titles, days, live := map[string]int{}, map[string]int{}, map[string]int{}, map[string]bool{}
	for _, p := range list {
		if now-p.UpdatedAt < liveFor.Milliseconds() && !live[p.User] {
			live[p.User], st.Now = true, append(st.Now, p)
		}
		group(&st.People, people, p.User, p)
		group(&st.Titles, titles, p.Title, p)
		group(&st.Days, days, time.UnixMilli(p.StartedAt).Format(time.DateOnly), p)
	}
	byTime := func(a, b Total) int { return int(b.WatchedMs - a.WatchedMs) }
	slices.SortStableFunc(st.People, byTime)
	slices.SortStableFunc(st.Titles, byTime)
	slices.SortStableFunc(st.Days, func(a, b Total) int { return strings.Compare(a.Name, b.Name) })
	st.Titles = st.Titles[:min(len(st.Titles), 20)]
	return st
}
