package arr

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// Cleanup removes titles that meet every one of its conditions, some days after
// they show up on the list of what is leaving.
type Cleanup struct {
	ID         int64       `json:"id"`
	Name       string      `json:"name"`
	Enabled    bool        `json:"enabled"`
	Kind       string      `json:"kind"`
	Conditions []CleanupIf `json:"conditions"`
	// Action is delete (files and title), files (keep the title, unfollowed) or
	// unfollow (keep the files).
	Action string `json:"action"`
	Days   int    `json:"days"` // on the leaving list first
}

// CleanupIf is one condition. See cleanupFields.
type CleanupIf struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

// cleanupFields are the conditions, and whether their value is a number.
var cleanupFields = map[string]bool{
	"watched":     true, // everything was watched, the last time over N days ago
	"never":       true, // nobody started it, and it is here for over N days
	"idle":        true, // nobody watched any of it for N days
	"added":       true, // it is here for over N days
	"larger":      true, // than N gigabytes
	"scored":      true, // below N out of 10
	"older":       true, // than the year N
	"tag":         false,
	"nottag":      false,
	"unrequested": false,
	"ended":       false,
}

var cleanups = document[Cleanup]{kind: "cleanup", id: func(c *Cleanup) *int64 { return &c.ID }, check: checkCleanup}

func checkCleanup(ctx context.Context, s *Service, c *Cleanup) error {
	if c.Name = strings.TrimSpace(c.Name); c.Name == "" {
		return httpx.BadRequest("Give the rule a name.")
	}
	if _, ok := kindOf(c.Kind); !ok {
		return httpx.BadRequest("Choose what the rule is for.")
	}
	if !slices.Contains([]string{"delete", "files", "unfollow"}, c.Action) {
		return httpx.BadRequest("Choose what the rule does.")
	}
	if len(c.Conditions) == 0 {
		return httpx.BadRequest("Add a condition. Without one, the rule would remove everything.")
	}
	for i := range c.Conditions {
		x := &c.Conditions[i]
		number, ok := cleanupFields[x.Field]
		if !ok {
			return httpx.BadRequest("Choose a condition.")
		}
		x.Value = strings.ToLower(strings.TrimSpace(x.Value))
		if number {
			if n, err := strconv.ParseFloat(x.Value, 64); err != nil || n < 0 {
				return httpx.BadRequest("Fill in a number for every condition.")
			}
		} else if strings.HasSuffix(x.Field, "tag") && x.Value == "" {
			return httpx.BadRequest("Fill in a tag.")
		}
	}
	if c.Days < 1 || c.Days > 365 {
		return httpx.BadRequest("Show titles as leaving for 1 to 365 days, so there is time to keep one.")
	}
	return nil
}

// Leaving is a title a rule wants to remove.
type Leaving struct {
	TitleID int64  `json:"titleId"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Poster  string `json:"poster"`
	Size    int64  `json:"size"`
	Why     string `json:"why"`
	RuleID  int64  `json:"ruleId"`
	Rule    string `json:"rule"`
	Action  string `json:"action"`
	At      int64  `json:"at"`   // when it goes
	Keep    bool   `json:"keep"` // a person said no
}

// use is how a title was watched.
type use struct {
	files, watched      int
	last, middle, added int64
	requested           bool
}

func (s *Service) uses(ctx context.Context, kind string) (map[int64]use, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, count(DISTINCT f.id), count(DISTINCT CASE WHEN p.completed = 1 THEN f.id END), coalesce(max(p.updated_at), 0),
		coalesce(max(CASE WHEN p.completed = 0 AND p.position > 0 THEN p.updated_at END), 0), coalesce(max(f.added_at), 0), EXISTS (SELECT 1 FROM arr_requests r WHERE r.title_id = t.id)
		FROM arr_titles t JOIN arr_files f ON f.title_id = t.id
		LEFT JOIN files c ON c.library_id = t.library_id AND c.node_id = f.node_id AND c.root = f.root AND c.rel = f.rel
		LEFT JOIN item_files x ON x.file_id = c.id LEFT JOIN progress p ON p.item_id = x.item_id
		WHERE t.kind = ? GROUP BY t.id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]use{}
	for rows.Next() {
		var id int64
		var u use
		if err := rows.Scan(&id, &u.files, &u.watched, &u.last, &u.middle, &u.added, &u.requested); err != nil {
			return nil, err
		}
		out[id] = u
	}
	return out, rows.Err()
}

func daysAgo(ms int64) float64 { return time.Since(time.UnixMilli(ms)).Hours() / 24 }

// holds reports whether a condition is met, and says so in words.
func (c CleanupIf) holds(t Title, u use) (bool, string) {
	n, _ := strconv.ParseFloat(c.Value, 64)
	ago := func(ms int64) string { return fmt.Sprintf("%.0f days ago", daysAgo(ms)) }
	switch c.Field {
	case "watched":
		return u.watched == u.files && daysAgo(u.last) > n, "watched, last " + ago(u.last)
	case "never":
		return u.last == 0 && daysAgo(u.added) > n, "never watched since it came " + ago(u.added)
	case "idle":
		return daysAgo(max(u.last, u.added)) > n, "not used since " + ago(max(u.last, u.added))
	case "added":
		return daysAgo(u.added) > n, "added " + ago(u.added)
	case "larger":
		return float64(t.Size)/(1<<30) > n, fmt.Sprintf("%.1f GB", float64(t.Size)/(1<<30))
	case "scored":
		return t.Score > 0 && t.Score < n, fmt.Sprintf("scored %.1f", t.Score)
	case "older":
		return t.Year > 0 && float64(t.Year) < n, fmt.Sprintf("from %d", t.Year)
	case "tag":
		return slices.Contains(t.Tags, c.Value), "tagged " + c.Value
	case "nottag":
		return !slices.Contains(t.Tags, c.Value), "not tagged " + c.Value
	case "unrequested":
		return !u.requested, "nobody asked for it"
	case "ended":
		return t.Status == "ended" || t.Status == "released", "nothing new will come"
	}
	return false, ""
}

// matches lists what a rule would remove now. It never picks what somebody is
// in the middle of.
func (s *Service) matches(ctx context.Context, u auth.User, c Cleanup) ([]Leaving, error) {
	titles, err := s.titles(ctx, u, `t.kind = ?`, c.Kind)
	if err != nil {
		return nil, err
	}
	uses, err := s.uses(ctx, c.Kind)
	if err != nil {
		return nil, err
	}
	out := []Leaving{}
	for _, t := range titles {
		x := uses[t.ID]
		if x.files == 0 || x.middle > 0 && daysAgo(x.middle) < 30 || c.Action == "unfollow" && !t.Monitored {
			continue
		}
		var why []string
		for _, i := range c.Conditions {
			ok, text := i.holds(t, x)
			if !ok {
				why = nil
				break
			}
			why = append(why, text)
		}
		if why != nil {
			out = append(out, Leaving{TitleID: t.ID, Title: t.Label(nil), Kind: t.Kind, Poster: t.Poster, Size: t.Size, Why: sentenceText(strings.Join(why, ", ")), RuleID: c.ID, Rule: c.Name, Action: c.Action})
		}
	}
	return out, nil
}

// leaving lists what the rules picked, with when it goes.
func (s *Service) leaving(ctx context.Context, u auth.User) ([]Leaving, error) {
	all, err := cleanups.list(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := []Leaving{}
	for _, c := range all {
		if !c.Enabled {
			continue
		}
		l, err := s.matches(ctx, u, c)
		if err != nil {
			return nil, err
		}
		type mark struct {
			since int64
			keep  bool
		}
		marks := map[int64]mark{}
		rows, err := s.db.QueryContext(ctx, `SELECT title_id, since, keep FROM arr_leaving WHERE rule_id = ?`, c.ID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var m mark
			if err := rows.Scan(&id, &m.since, &m.keep); err != nil {
				rows.Close()
				return nil, err
			}
			marks[id] = m
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		for _, x := range l {
			if m, ok := marks[x.TitleID]; ok {
				x.At, x.Keep = m.since+int64(c.Days)*86_400_000, m.keep
				out = append(out, x)
			}
		}
	}
	return out, nil
}

// LeavingRef names one entry of the leaving list.
type LeavingRef struct {
	TitleID int64 `json:"titleId"`
	RuleID  int64 `json:"ruleId"`
}

// runCleanups puts new matches on the leaving list and takes off what no longer
// matches. It never removes files: a person confirms that with cleanUp.
func (s *Service) runCleanups(ctx context.Context) error { return s.cleanUp(ctx, nil) }

// cleanUp is runCleanups that also removes the confirmed entries that are due.
// Rules that only stop following remove no files and need no confirmation.
func (s *Service) cleanUp(ctx context.Context, confirmed []LeavingRef) error {
	all, err := cleanups.list(ctx, s.db)
	if err != nil || len(all) == 0 {
		return err
	}
	for _, c := range all {
		var l []Leaving
		if c.Enabled {
			if l, err = s.matches(ctx, everyone, c); err != nil {
				return err
			}
		}
		ids := make([]int64, len(l))
		for i, x := range l {
			ids[i] = x.TitleID
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_leaving WHERE rule_id = ? AND keep = 0 AND title_id NOT IN (SELECT value FROM json_each(?))`, c.ID, toJSON(ids)); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO arr_leaving (title_id, rule_id, since) SELECT value, ?, ? FROM json_each(?)`, c.ID, db.Now(), toJSON(ids)); err != nil {
			return err
		}
	}
	// Read the list again, so that a title is only removed when it still matches.
	list, err := s.leaving(ctx, everyone)
	if err != nil {
		return err
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	done := map[int64]bool{}
	var names []string
	var freed int64
	for _, x := range list {
		if x.Keep || x.At > db.Now() || done[x.TitleID] || x.Action != "unfollow" && !slices.Contains(confirmed, LeavingRef{x.TitleID, x.RuleID}) {
			continue
		}
		done[x.TitleID] = true
		t, err := s.Title(ctx, x.TitleID)
		if err != nil {
			return err
		}
		if err := s.cleanOne(ctx, conf, t, x); err != nil {
			s.log.Warn("could not clean up a title", "title", t.Title, "error", err)
			continue
		}
		if x.Action != "unfollow" && !private(t.Kind) {
			names, freed = append(names, x.Title), freed+x.Size
		}
	}
	if len(names) > 0 {
		text := strings.Join(names[:min(5, len(names))], ", ")
		if len(names) > 5 {
			text += fmt.Sprintf(" and %d more", len(names)-5)
		}
		s.tell(Notice{Event: "deleted", Title: fmt.Sprintf("Cleaned up %.1f GB", float64(freed)/(1<<30)), Text: text + ". The recycle bin keeps the files for now."})
	}
	return nil
}

func (s *Service) cleanOne(ctx context.Context, conf Settings, t Title, x Leaving) error {
	why := "Cleanup rule " + x.Rule + ": " + x.Why
	if x.Action == "delete" {
		return s.deleteTitle(ctx, t, true, why)
	}
	// Unfollow first, or the next search brings it back.
	if _, err := s.db.ExecContext(ctx, `UPDATE arr_titles SET monitored = 0 WHERE id = ?`, t.ID); err != nil {
		return err
	}
	if x.Action == "files" {
		units, err := s.Units(ctx, t)
		if err != nil {
			return err
		}
		files, err := s.files(ctx, t)
		if err != nil {
			return err
		}
		for _, f := range files {
			if f.Node != 1 {
				continue
			}
			if err := s.discard(ctx, conf, t, f, units, why); err != nil {
				return err
			}
		}
		if err := s.note(ctx, s.db, "deleted", t, nil, t.Title, map[string]any{"reason": why, "files": len(files)}); err != nil {
			return err
		}
		if err := s.scan(ctx, t.LibraryID); err != nil {
			return err
		}
	}
	s.changed("arr.titles")
	return nil
}

// KeepInput keeps a title from a cleanup rule, or allows it again.
type KeepInput struct {
	RuleID int64 `json:"ruleId"`
	Keep   bool  `json:"keep"`
}

func (s *Service) cleanupRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/arr/cleanups/preview", Access: httpx.Admin, Summary: "Show what a cleanup rule would remove now. Nothing is touched", Req: Cleanup{}, Resp: []Leaving{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var c Cleanup
			if err := httpx.Body(w, r, &c); err != nil {
				return err
			}
			if err := checkCleanup(r.Context(), s, &c); err != nil {
				return err
			}
			l, err := s.matches(r.Context(), auth.From(r.Context()), c)
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "GET", Path: "/api/arr/leaving", Access: httpx.Admin, Summary: "What the cleanup rules will remove, and when", Resp: []Leaving{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := s.leaving(r.Context(), auth.From(r.Context()))
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "PUT", Path: "/api/arr/leaving/{id}", Access: httpx.Admin, Summary: "Keep a title that a rule wants to remove", Req: KeepInput{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in KeepInput
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			if _, err := s.db.ExecContext(r.Context(), `UPDATE arr_leaving SET keep = ?, since = ? WHERE title_id = ? AND rule_id = ?`, in.Keep, db.Now(), r.PathValue("id"), in.RuleID); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
		{Method: "POST", Path: "/api/arr/leaving/remove", Access: httpx.Admin, Summary: "Remove the confirmed titles that are due on the leaving list. Their files go to the recycle bin", Req: []LeavingRef{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in []LeavingRef
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			if err := s.cleanUp(r.Context(), in); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
		{Method: "POST", Path: "/api/arr/cleanups/run", Access: httpx.Admin, Summary: "Check the cleanup rules now", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if err := s.runCleanups(r.Context()); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
}
