package arr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
)

// SortInput asks what sorting a messy folder would do.
type SortInput struct {
	Path string `json:"path"` // a folder on the main server
	How  string `json:"how"`  // move, copy or hardlink
	// Targets picks the library folder by kind, when there are several.
	Targets map[string]string `json:"targets"`
}

// SortRow is one file and where it would go.
type SortRow struct {
	Source  string `json:"source"`
	Target  string `json:"target"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	Size    int64  `json:"size"`
	Problem string `json:"problem"`
	// Sure is false when the title was only taken from the name.
	Sure   bool `json:"sure"`
	Season int  `json:"season"`

	lib    int64
	fileID int64 // when renaming
}

// SortPlan is a dry run. Nothing has been touched yet.
type SortPlan struct {
	ID   string    `json:"id"`
	How  string    `json:"how"`
	Rows []SortRow `json:"rows"`
	made time.Time
	// homes are the new folders of titles, once their files are there.
	homes []home
}

// home is the folder of a title.
type home struct {
	Title int64  `json:"title"`
	Root  string `json:"root"`
	Path  string `json:"path"`
	From  string `json:"from"` // the library folder it was in
}

// SortRun starts a plan. Sources names the rows to do.
type SortRun struct {
	ID      string   `json:"id"`
	Sources []string `json:"sources"`
}

// Batch is an earlier sort or rename.
type Batch struct {
	ID     int64 `json:"id"` // the time it started
	Files  int   `json:"files"`
	Undone bool  `json:"undone"`
}

func (s *Service) keepPlan(p *SortPlan) *SortPlan {
	p.made = time.Now()
	p.ID = fmt.Sprint(p.made.UnixNano())
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, old := range s.plans {
		if time.Since(old.made) > 6*time.Hour {
			delete(s.plans, id)
		}
	}
	s.plans[p.ID] = p
	return p
}

// mediaExts are the extensions of every kind of media file.
func mediaExts() []string {
	var out []string
	for _, k := range kinds {
		out = append(out, k.Extensions...)
	}
	return out
}

// planSort works out where everything in a folder belongs.
func (s *Service) planSort(ctx context.Context, u auth.User, in SortInput) (*SortPlan, error) {
	if !slices.Contains([]string{"move", "copy", "hardlink"}, in.How) {
		return nil, httpx.BadRequest("Choose move, copy or hard link.")
	}
	if !filepath.IsAbs(in.Path) {
		return nil, httpx.BadRequest("Choose a folder.")
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	titles, err := s.titles(ctx, u, `1`)
	if err != nil {
		return nil, err
	}
	p := &SortPlan{How: in.How, Rows: []SortRow{}}
	guessed := map[string]*Title{}
	units := map[int64][]Unit{}
	dests := map[string]string{}
	err = filepath.WalkDir(in.Path, func(full string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if full == in.Path {
				return httpx.BadRequest("That folder can't be opened.")
			}
			return nil
		}
		if d.IsDir() {
			if full != in.Path && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if len(p.Rows) >= 20_000 {
			return httpx.BadRequest("There are more than 20,000 files in there. Sort it in parts.")
		}
		ext := strings.ToLower(filepath.Ext(full))
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") || !slices.ContainsFunc(kinds, func(k Kind) bool { return slices.Contains(k.Extensions, ext) }) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		row := SortRow{Source: full, Size: info.Size()}
		if err := s.planFile(ctx, u, conf, in, &row, ext, titles, guessed, units); err != nil {
			return err
		}
		if row.Problem == "" {
			low := strings.ToLower(row.Target)
			switch {
			case row.Target == full:
				return nil // it is where it belongs
			case dests[low] != "":
				row.Problem = "Another file would get the same name: " + filepath.Base(dests[low])
			case exists(row.Target):
				row.Problem = "There is already a file with that name"
			}
			dests[low] = full
		}
		p.Rows = append(p.Rows, row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.keepPlan(p), nil
}

func (s *Service) planFile(ctx context.Context, u auth.User, conf Settings, in SortInput, row *SortRow, ext string, titles []Title, guessed map[string]*Title, units map[int64][]Unit) error {
	name := release.Base(row.Source)
	folder := filepath.Base(filepath.Dir(row.Source))
	if sampleRE.MatchString(name) && row.Size < 300<<20 {
		row.Problem = "It looks like a sample or trailer"
		return nil
	}
	var k Kind
	var r release.Release
	for _, c := range kinds {
		if !slices.Contains(c.Extensions, ext) {
			continue
		}
		r = c.ParseFile(name)
		numbered := len(r.Episodes)+len(r.Absolute) > 0 || r.Date != ""
		if c.Single == !numbered || !c.video() {
			k = c
			break
		}
	}
	if k.ID == "" {
		row.Problem = "It is not clear what it is"
		return nil
	}
	if up := k.Parse(folder); k.Single && r.Year == 0 && up.Year > 0 || !k.Single && release.Key(r.Title) == "" {
		if up.Title != "" {
			r.Title, r.Year, r.Titles = up.Title, up.Year, up.Titles
		}
		if r.Quality.Name == release.Unknown {
			r.Quality = up.Quality
		}
	}
	if !k.Single && release.Key(r.Title) == "" { // Show/Season 1/01.mkv
		up := k.Parse(filepath.Base(filepath.Dir(filepath.Dir(row.Source))))
		r.Title, r.Year, r.Titles = up.Title, up.Year, up.Titles
	}
	if release.Key(r.Title) == "" {
		row.Problem = "The name does not say what it is"
		return nil
	}
	row.Kind = k.ID
	if k.Many && k.Loose == nil {
		row.Problem = "A " + k.Unit + " is a folder of files. Move the whole folder into the library instead"
		return nil
	}
	var extra map[string]string
	if k.Loose != nil {
		var why string
		if r.Title, extra, why = k.Loose(row.Source); why != "" {
			row.Problem = why
			return nil
		}
		r.Titles, r.Year = nil, 0
	}
	agrees := func(have map[string]string) bool {
		for key, v := range extra {
			if have[key] != v {
				return false
			}
		}
		return true
	}
	var t *Title
	for i := range titles {
		if titles[i].Kind == k.ID && agrees(titles[i].Extra) && titles[i].isTitle(r) && (r.Year == 0 || abs(r.Year-titles[i].Year) <= 1) {
			t = &titles[i]
		}
	}
	row.Sure = t != nil
	if t == nil && !k.Single && !k.video() {
		row.Problem = "Follow the " + k.One + " first, so it is clear where this goes"
		return nil
	}
	if t == nil {
		key := fmt.Sprint(k.ID, release.Key(r.Title), r.Year, extra)
		if guessed[key] == nil {
			lib, root, err := s.target(ctx, u, k.ID, 0, in.Targets[k.ID])
			if err != nil {
				row.Problem = "There is no " + strings.ToLower(k.Name) + " library to put it in"
				return nil
			}
			g := &Title{Kind: k.ID, LibraryID: lib, Root: root, Info: Info{Title: r.Title, Year: r.Year, Extra: extra}}
			// The internet knows the right spelling and year. Without it, the name will do.
			if found, err := k.Lookup(ctx, s, strings.TrimSpace(r.Title)); err == nil {
				for _, f := range found {
					x := Title{Info: f}
					if agrees(f.Extra) && x.isTitle(r) && (r.Year == 0 || f.Year == 0 || abs(f.Year-r.Year) <= 1) {
						g.Info, g.ProfileID = f, -1 // marks it as found
						break
					}
				}
			} else if ctx.Err() != nil {
				return ctx.Err()
			}
			g.Path = conf.Naming[k.ID].folder(k, *g)
			guessed[key] = g
		}
		t = guessed[key]
		row.Sure = t.ProfileID == -1
	}
	var mine []Unit
	switch {
	case k.Single:
		mine = []Unit{{Title: t.Title}}
	case t.ID != 0:
		if units[t.ID] == nil {
			all, err := s.unitsBare(ctx, s.db, t.ID)
			if err != nil {
				return err
			}
			units[t.ID] = all
		}
		var why string
		if mine, why = k.Match(*t, units[t.ID], r); len(mine) == 0 {
			row.Problem = why
			return nil
		}
	default:
		season := 1
		if len(r.Seasons) > 0 {
			season = r.Seasons[0]
		}
		nums := r.Episodes
		if len(nums) == 0 {
			nums = r.Absolute
		}
		for _, n := range nums {
			mine = append(mine, Unit{Season: season, Number: n, Absolute: n, Released: r.Date})
		}
		if len(mine) == 0 {
			row.Problem = "It needs a season and episode number"
			return nil
		}
	}
	return s.aim(conf, k, *t, mine, r, row, ext)
}

// aim fills in where a file of these units goes.
func (s *Service) aim(conf Settings, k Kind, t Title, mine []Unit, r release.Release, row *SortRow, ext string) error {
	name := release.Base(row.Source)
	f := File{Quality: r.Quality.Name, Revision: r.Revision, Group: r.Group, Edition: r.Edition, Languages: r.Languages, Scene: name}
	if f.Quality == release.Unknown || f.Quality == "" {
		f.Quality = "" // better no quality in the name than a wrong one
	}
	at := t.Path
	if at == "" {
		at = conf.Naming[k.ID].folder(k, t)
	}
	file := ""
	if k.Loose != nil {
		file = path.Join(at, filepath.Base(row.Source))
	} else {
		file = path.Join(at, conf.Naming[k.ID].target(k, t, mine, f)) + ext
	}
	to, err := below(t.Root, file)
	if err != nil {
		row.Problem = sentence(err)
		return nil
	}
	row.Target, row.Label, row.lib = to, t.Label(mine), t.LibraryID
	if len(mine) > 0 {
		row.Season = mine[0].Season
	}
	return nil
}

// planRename shows what the naming patterns would change for titles.
func (s *Service) planRename(ctx context.Context, titles []Title) (*SortPlan, error) {
	conf, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	p := &SortPlan{How: "move", Rows: []SortRow{}}
	for _, t := range titles {
		k, ok := kindOf(t.Kind)
		if !ok || t.Path == "" || k.Many { // a set keeps the names it came with
			continue
		}
		units, err := s.Units(ctx, t)
		if err != nil {
			return nil, err
		}
		done := map[int64]bool{}
		for _, u := range units {
			if u.File == nil || done[u.File.ID] || u.File.Node != 1 {
				continue
			}
			done[u.File.ID] = true
			var mine []Unit
			for _, o := range units {
				if o.FileID != nil && *o.FileID == u.File.ID {
					mine = append(mine, o)
				}
			}
			ext := strings.ToLower(path.Ext(u.File.Rel))
			to := path.Join(t.Path, conf.Naming[k.ID].target(k, t, mine, *u.File)) + ext
			if to == u.File.Rel {
				continue
			}
			row := SortRow{Source: filepath.Join(u.File.Root, filepath.FromSlash(u.File.Rel)), Target: filepath.Join(u.File.Root, filepath.FromSlash(to)), Kind: t.Kind, Label: t.Label(mine), Size: u.File.Size, Sure: true, Season: u.Season, lib: t.LibraryID, fileID: u.File.ID}
			if exists(row.Target) && !strings.EqualFold(row.Source, row.Target) {
				row.Problem = "There is already a file with that name"
			}
			p.Rows = append(p.Rows, row)
		}
	}
	return s.keepPlan(p), nil
}

type sortPayload struct {
	How   string    `json:"how"`
	Rows  []sortJob `json:"rows"`
	Homes []home    `json:"homes"`
}

type sortJob struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Lib    int64  `json:"lib"`
	File   int64  `json:"file"`
}

// startSort queues the chosen rows of a plan.
func (s *Service) startSort(ctx context.Context, in SortRun) error {
	s.mu.Lock()
	p := s.plans[in.ID]
	s.mu.Unlock()
	if p == nil {
		return httpx.NotFound("That preview is too old. Make a new one.")
	}
	out := sortPayload{How: p.How, Homes: p.homes}
	for _, r := range p.Rows {
		if r.Problem == "" && slices.Contains(in.Sources, r.Source) {
			out.Rows = append(out.Rows, sortJob{r.Source, r.Target, r.lib, r.fileID})
		}
	}
	if len(out.Rows) == 0 && len(out.Homes) == 0 {
		return httpx.BadRequest("Choose at least one file.")
	}
	return s.jobs.Add(ctx, "arr.sort", in.ID, out)
}

func (s *Service) runSort(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p sortPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	batch := db.Now()
	libs := map[int64]bool{}
	bad := 0
	var last error
	for i, r := range p.Rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		report(float64(i)/float64(len(p.Rows)), "Sorting "+filepath.Base(r.Target))
		if err := s.sortOne(ctx, conf, batch, p.How, r); err != nil {
			bad, last = bad+1, err
			s.log.Warn("could not sort a file", "file", r.Source, "error", err)
			continue
		}
		libs[r.Lib] = true
	}
	emptied(p.Homes, p.Rows)
	for _, h := range p.Homes {
		if err := s.settle(ctx, h); err != nil {
			return err
		}
	}
	for id := range libs {
		if err := s.scan(ctx, id); err != nil {
			return err
		}
	}
	s.changed("arr.titles")
	if bad > 0 {
		return fmt.Errorf("%d of %d files could not be sorted. The last problem was: %w", bad, len(p.Rows), last)
	}
	report(1, fmt.Sprintf("Sorted %d files", len(p.Rows)))
	return nil
}

func (s *Service) sortOne(ctx context.Context, conf Settings, batch int64, how string, r sortJob) error {
	if r.Source == r.Target {
		return nil
	}
	if !exists(r.Source) {
		return errors.New("it is no longer there")
	}
	put := func(from, to string) error {
		// Only the case of a name changes on a disk that ignores case.
		if how == "move" && strings.EqualFold(from, to) {
			if err := rename(from, to); err != nil {
				return err
			}
		} else if used, err := s.place(ctx, conf, from, to, how); err != nil {
			return err
		} else {
			how = used
		}
		_, err := s.db.ExecContext(ctx, `INSERT INTO arr_moves (batch, source, target, how) VALUES (?,?,?,?)`, batch, from, to, how)
		return err
	}
	side := siblings(r.Source, mediaExts())
	if err := put(r.Source, r.Target); err != nil {
		return err
	}
	stem, to := strings.TrimSuffix(r.Source, filepath.Ext(r.Source)), strings.TrimSuffix(r.Target, filepath.Ext(r.Target))
	for _, x := range side {
		dst := to + strings.TrimPrefix(x, stem)
		if exists(dst) && !strings.EqualFold(x, dst) {
			continue
		}
		if err := put(x, dst); err != nil {
			return err
		}
	}
	if r.File != 0 {
		f, err := scanFile(s.db.QueryRowContext(ctx, `SELECT `+fileColumns+` FROM arr_files f WHERE f.id = ?`, r.File))
		if err != nil {
			return err
		}
		root, rel, err := s.rootOf(ctx, f.Root, r.Target)
		if err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE arr_files SET root = ?, rel = ? WHERE id = ?`, root, rel, r.File); err != nil {
			return err
		}
		pruneDirs(f.Root, filepath.Dir(r.Source))
	}
	return nil
}

func (s *Service) batches(ctx context.Context) ([]Batch, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT batch, count(*), min(undone_at) > 0 FROM arr_moves GROUP BY batch ORDER BY batch DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Batch{}
	for rows.Next() {
		var b Batch
		if err := rows.Scan(&b.ID, &b.Files, &b.Undone); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// undo puts the files of a batch back. A copy or link is recycled by deleting
// it only while the original is still there.
func (s *Service) undo(ctx context.Context, batch int64) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, source, target, how FROM arr_moves WHERE batch = ? AND undone_at = 0 ORDER BY id DESC`, batch)
	if err != nil {
		return err
	}
	type move struct {
		id                  int64
		source, target, how string
	}
	var list []move
	for rows.Next() {
		var m move
		if err := rows.Scan(&m.id, &m.source, &m.target, &m.how); err != nil {
			rows.Close()
			return err
		}
		list = append(list, m)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(list) == 0 {
		return httpx.Conflict("That was undone already.")
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	all, err := s.targets(ctx, everyone)
	if err != nil {
		return err
	}
	left := 0
	libs := map[int64]bool{}
	for _, m := range list {
		var err error
		switch {
		case !exists(m.target):
			err = errors.New("the file is gone")
		case m.how == "move" && strings.EqualFold(m.source, m.target):
			err = rename(m.target, m.source)
		case m.how == "move":
			_, err = s.place(ctx, conf, m.target, m.source, "move")
		case !exists(m.source):
			err = errors.New("the original is gone, so this copy is kept")
		default:
			err = os.Remove(m.target)
		}
		if err != nil {
			left++
			s.log.Warn("could not undo a move", "file", m.target, "error", err)
			continue
		}
		for _, t := range all {
			for _, root := range t.Roots {
				if rel, e := filepath.Rel(root, m.target); e == nil && filepath.IsLocal(rel) {
					libs[t.ID] = true
					pruneDirs(root, filepath.Dir(m.target))
					if back, e := filepath.Rel(root, m.source); e == nil && filepath.IsLocal(back) {
						if _, err := s.db.ExecContext(ctx, `UPDATE OR IGNORE arr_files SET rel = ? WHERE node_id = 1 AND root = ? AND rel = ?`, filepath.ToSlash(back), root, filepath.ToSlash(rel)); err != nil {
							return err
						}
					} else if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_files WHERE node_id = 1 AND root = ? AND rel = ?`, root, filepath.ToSlash(rel)); err != nil {
						return err
					}
				}
			}
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE arr_moves SET undone_at = ? WHERE id = ?`, db.Now(), m.id); err != nil {
			return err
		}
	}
	for id := range libs {
		if err := s.scan(ctx, id); err != nil {
			return err
		}
	}
	s.changed("arr.titles")
	if left > 0 {
		return httpx.Conflict("%d files could not be put back, because they were changed since.", left)
	}
	return nil
}

func (s *Service) sortRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/arr/sort/preview", Access: httpx.Admin, Summary: "Show how a messy folder would be sorted. Nothing is touched", Req: SortInput{}, Resp: SortPlan{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in SortInput
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			p, err := s.planSort(r.Context(), auth.From(r.Context()), in)
			if err != nil {
				return err
			}
			return httpx.JSON(w, p)
		}},
		{Method: "GET", Path: "/api/arr/rename/preview", Access: httpx.Admin, Summary: "Show which files the naming patterns would rename. Query: titles (ids, or none for all), season", Resp: SortPlan{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			ids, err := queryIDs(r, "titles")
			if err != nil {
				return err
			}
			l, err := s.titles(r.Context(), auth.From(r.Context()), `? = 0 OR t.id IN (SELECT value FROM json_each(?))`, len(ids), toJSON(list(ids)))
			if err != nil {
				return err
			}
			p, err := s.planRename(r.Context(), l)
			if err != nil {
				return err
			}
			if n, err := strconv.Atoi(r.URL.Query().Get("season")); err == nil {
				p.Rows = slices.DeleteFunc(p.Rows, func(x SortRow) bool { return x.Season != n })
			}
			return httpx.JSON(w, p)
		}},
		{Method: "POST", Path: "/api/arr/sort", Access: httpx.Admin, Summary: "Do the chosen rows of a preview", Req: SortRun{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in SortRun
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			if err := s.startSort(r.Context(), in); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
		{Method: "GET", Path: "/api/arr/sort", Access: httpx.Admin, Summary: "Earlier sorts and renames", Resp: []Batch{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := s.batches(r.Context())
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "POST", Path: "/api/arr/sort/{id}/undo", Access: httpx.Admin, Summary: "Put the files of an earlier sort back", Handle: func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			if err := s.undo(r.Context(), id); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
}
