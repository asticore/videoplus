package arr

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/disk"
	"github.com/asticore/videoplus/internal/httpx"
)

// Relocate asks to move the folders of titles.
type Relocate struct {
	IDs    []int64 `json:"ids"`
	Root   string  `json:"root"`   // a folder of their library, or "" to stay in the same one
	Path   string  `json:"path"`   // the new folder below it, for one title
	Rename bool    `json:"rename"` // name the folders by the naming pattern
}

// planFolders shows which files would move with the folders of titles.
func (s *Service) planFolders(ctx context.Context, u auth.User, in Relocate) (*SortPlan, error) {
	titles, err := s.titles(ctx, u, `t.id IN (SELECT value FROM json_each(?))`, toJSON(list(in.IDs)))
	if err != nil {
		return nil, err
	}
	if len(titles) == 0 || in.Path != "" && len(titles) > 1 {
		return nil, httpx.BadRequest("Choose the titles to move. Only one at a time can get a folder of your own choice.")
	}
	targets, err := s.targets(ctx, u)
	if err != nil {
		return nil, err
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	p := &SortPlan{How: "move", Rows: []SortRow{}}
	taken := map[string]bool{}
	for _, t := range titles {
		k, ok := kindOf(t.Kind)
		if !ok || k.Many {
			return nil, httpx.BadRequest("The folder of %s can't be moved from here, because it holds sets of files.", t.Title)
		}
		h := home{Title: t.ID, Root: t.Root, Path: t.Path, From: t.Root}
		if in.Root != "" {
			if !slices.ContainsFunc(targets, func(x target) bool { return x.ID == t.LibraryID && slices.Contains(x.Roots, in.Root) }) {
				return nil, httpx.BadRequest("%s is not a folder of the library of %s. Add it to the library first.", in.Root, t.Title)
			}
			h.Root = in.Root
		}
		if in.Path != "" {
			h.Path = in.Path
		} else if in.Rename || h.Path == "" {
			h.Path = conf.Naming[k.ID].folder(k, t)
		}
		to, err := below(h.Root, h.Path)
		if err != nil || filepath.Clean(to) == filepath.Clean(h.Root) {
			return nil, httpx.BadRequest("Give a folder inside %s.", h.Root)
		}
		h.Path = filepath.ToSlash(strings.TrimPrefix(strings.TrimPrefix(to, filepath.Clean(h.Root)), string(filepath.Separator)))
		if h.Root == t.Root && h.Path == t.Path {
			continue
		}
		files, err := s.files(ctx, t)
		if err != nil {
			return nil, err
		}
		claimed := map[string]bool{}
		add := func(full, rel string, size, id int64) {
			if claimed[full] {
				return
			}
			claimed[full] = true
			for _, x := range siblings(full, mediaExts()) {
				claimed[x] = true // these go along
			}
			row := SortRow{Source: full, Target: filepath.Join(to, filepath.FromSlash(rel)), Kind: t.Kind, Label: t.Label(nil), Size: size, Sure: true, lib: t.LibraryID, fileID: id}
			if key := strings.ToLower(row.Target); taken[key] || exists(row.Target) && !strings.EqualFold(row.Source, row.Target) {
				row.Problem = "There is already a file with that name"
			} else {
				taken[key] = true
			}
			p.Rows = append(p.Rows, row)
		}
		for _, f := range files {
			if f.Node != 1 {
				return nil, httpx.BadRequest("%s has files on another computer. Move those there.", t.Title)
			}
			rel, ok := strings.CutPrefix(f.Rel, t.Path+"/")
			if !ok || t.Path == "" {
				rel = path.Base(f.Rel)
			}
			add(f.full(f.Rel), rel, f.Size, f.ID)
		}
		if old, err := below(t.Root, t.Path); t.Path != "" && err == nil {
			if err := filepath.WalkDir(old, func(full string, d fs.DirEntry, err error) error {
				if err != nil || !d.Type().IsRegular() {
					return nil // what can't be read stays
				}
				rel, err := filepath.Rel(old, full)
				if err != nil {
					return err
				}
				var size int64
				if i, err := d.Info(); err == nil {
					size = i.Size()
				}
				add(full, filepath.ToSlash(rel), size, 0)
				return ctx.Err()
			}); err != nil {
				return nil, err
			}
		}
		p.homes = append(p.homes, h)
	}
	if len(p.homes) == 0 {
		return nil, httpx.BadRequest("They are in that folder already.")
	}
	return s.keepPlan(p), nil
}

// rootOf splits a path on the main server into a library folder and the rest.
func (s *Service) rootOf(ctx context.Context, was, full string) (string, string, error) {
	roots := []string{was}
	all, err := s.targets(ctx, everyone)
	if err != nil {
		return "", "", err
	}
	for _, t := range all {
		roots = append(roots, t.Roots...)
	}
	for _, root := range roots {
		if rel, err := filepath.Rel(root, full); err == nil && filepath.IsLocal(rel) {
			return root, filepath.ToSlash(rel), nil
		}
	}
	return "", "", fmt.Errorf("%s is not in a library", full)
}

// settle makes a folder the home of a title, once all of its files are there.
func (s *Service) settle(ctx context.Context, h home) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE arr_titles SET root = ?2, path = ?3 WHERE id = ?1 AND NOT EXISTS
		(SELECT 1 FROM arr_files f WHERE f.title_id = ?1 AND (f.root <> ?2 OR substr(f.rel, 1, length(?3) + 1) <> ?3 || '/'))`, h.Title, h.Root, h.Path); err != nil {
		return err
	}
	return nil
}

// emptied removes the folders that a move left empty.
func emptied(homes []home, rows []sortJob) {
	for _, r := range rows {
		for _, h := range homes {
			if rel, err := filepath.Rel(h.From, r.Source); err == nil && filepath.IsLocal(rel) {
				pruneDirs(filepath.Clean(h.From), filepath.Dir(r.Source))
			}
		}
	}
}

// RowFix says what a file in a preview is, when the name was not enough.
type RowFix struct {
	Source  string  `json:"source"`
	TitleID int64   `json:"titleId"`
	Units   []int64 `json:"units"`
	Quality string  `json:"quality"` // "" keeps what the name says
}

// fixRow works out the target of one row again, for the title a person chose.
func (s *Service) fixRow(ctx context.Context, u auth.User, id string, in RowFix) (SortRow, error) {
	s.mu.Lock()
	p := s.plans[id]
	s.mu.Unlock()
	if p == nil {
		return SortRow{}, httpx.NotFound("That preview is too old. Make a new one.")
	}
	l, err := s.titles(ctx, u, `t.id = ?`, in.TitleID)
	if err != nil {
		return SortRow{}, err
	}
	if len(l) == 0 {
		return SortRow{}, httpx.NotFound("That title is not on the list.")
	}
	t := l[0]
	k, _ := kindOf(t.Kind)
	ext := strings.ToLower(filepath.Ext(in.Source))
	if k.Many || !slices.Contains(k.Extensions, ext) {
		return SortRow{}, httpx.BadRequest("That file can't be one of %s.", t.Title)
	}
	units, err := s.unitsBare(ctx, s.db, t.ID)
	if err != nil {
		return SortRow{}, err
	}
	if !k.Single {
		if len(in.Units) == 0 {
			return SortRow{}, httpx.BadRequest("Choose which %s it is.", k.Unit)
		}
		units = pickUnits(units, in.Units)
	}
	if len(units) == 0 {
		return SortRow{}, httpx.NotFound("That %s was not found.", k.Unit)
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return SortRow{}, err
	}
	r := k.ParseFile(release.Base(in.Source))
	if in.Quality != "" {
		r.Quality = release.Find(k.Qualities, in.Quality)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(p.Rows, func(x SortRow) bool { return x.Source == in.Source && x.fileID == 0 })
	if i < 0 {
		return SortRow{}, httpx.NotFound("That file is not in the preview.")
	}
	row := SortRow{Source: in.Source, Size: p.Rows[i].Size, Kind: k.ID, Sure: true}
	if err := s.aim(conf, k, t, units, r, &row, ext); err != nil {
		return row, err
	}
	if row.Problem == "" {
		other := slices.ContainsFunc(p.Rows, func(x SortRow) bool {
			return x.Source != row.Source && x.Problem == "" && strings.EqualFold(x.Target, row.Target)
		})
		switch {
		case row.Target == row.Source:
			row.Problem = "It is where it belongs"
		case other:
			row.Problem = "Another file would get the same name"
		case exists(row.Target):
			row.Problem = "There is already a file with that name"
		}
	}
	p.Rows[i] = row
	return row, nil
}

// RootFolder is a folder that titles are kept in.
type RootFolder struct {
	LibraryID int64  `json:"libraryId"`
	Library   string `json:"library"`
	Kind      string `json:"kind"`
	Root      string `json:"root"`
	Free      int64  `json:"free"` // bytes, or -1 when it can't be told
	Titles    int    `json:"titles"`
	Size      int64  `json:"size"`
	OK        bool   `json:"ok"` // it can be opened
}

func (s *Service) rootFolders(ctx context.Context, u auth.User) ([]RootFolder, error) {
	all, err := s.targets(ctx, u)
	if err != nil {
		return nil, err
	}
	out := []RootFolder{}
	for _, t := range all {
		for _, root := range t.Roots {
			x := RootFolder{LibraryID: t.ID, Library: t.Name, Kind: t.Kind, Root: root, Free: -1}
			if f, ok := disk.Free(root); ok {
				x.Free = f
			}
			if d, err := os.Open(root); err == nil {
				x.OK = d.Close() == nil
			}
			if err := s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum((SELECT sum(size) FROM arr_files f WHERE f.title_id = t.id)), 0) FROM arr_titles t WHERE t.library_id = ? AND t.root = ?`, t.ID, root).Scan(&x.Titles, &x.Size); err != nil {
				return nil, err
			}
			out = append(out, x)
		}
	}
	return out, nil
}

// keyUser signs in an app that can only put its key in the address.
func (s *Service) keyUser(r *http.Request) (auth.User, error) {
	if k := r.URL.Query().Get("apikey"); k != "" && r.Header.Get("X-Api-Key") == "" {
		r.Header.Set("X-Api-Key", k)
	}
	u, ok, err := s.auth.Authenticate(r)
	switch {
	case err != nil:
		return u, err
	case !ok:
		return u, httpx.Unauthorized("Use an API key from Your account.")
	case !u.Admin():
		return u, httpx.Forbidden("Only an admin can manage downloads.")
	}
	return u, nil
}

var icsText = strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r", "", "\n", `\n`)

// feed writes the calendar for phones and calendar programs. Private kinds stay
// out of it, since a calendar is often shared.
func (s *Service) feed(ctx context.Context, u auth.User, kind string, all bool) (string, error) {
	now := time.Now()
	l, err := s.calendar(ctx, u, now.AddDate(0, 0, -14).Format(time.DateOnly), now.AddDate(0, 3, 0).Format(time.DateOnly))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	line := func(format string, a ...any) {
		text := fmt.Sprintf(format, a...)
		for len(text) > 73 { // longer lines go on after a space
			n := 73
			for n > 0 && text[n]&0xC0 == 0x80 {
				n--
			}
			b.WriteString(text[:n] + "\r\n ")
			text = text[n:]
		}
		b.WriteString(text + "\r\n")
	}
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//Video Plus//Calendar//EN")
	line("X-WR-CALNAME:Video Plus")
	what := map[string]string{"cinema": " (in cinemas)", "digital": " (online)", "physical": " (on disc)"}
	for _, x := range l {
		if private(x.Kind) || kind != "" && x.Kind != kind || !all && !x.Monitored {
			continue
		}
		day, err := time.Parse(time.DateOnly, x.Released)
		if err != nil {
			continue
		}
		name := x.Label
		if k, _ := kindOf(x.Kind); !k.Single && k.Unit == "episode" && x.Title != "" {
			name += " " + x.Title
		}
		line("BEGIN:VEVENT")
		line("UID:videoplus-%d-%s", x.ID, x.What)
		line("DTSTAMP:%s", now.UTC().Format("20060102T150405Z"))
		line("DTSTART;VALUE=DATE:%s", day.Format("20060102"))
		line("DTEND;VALUE=DATE:%s", day.AddDate(0, 0, 1).Format("20060102"))
		line("SUMMARY:%s", icsText.Replace(name+what[x.What]))
		if x.Overview != "" {
			line("DESCRIPTION:%s", icsText.Replace(x.Overview))
		}
		line("END:VEVENT")
	}
	line("END:VCALENDAR")
	return b.String(), nil
}

// searchUnits looks for chosen units, whatever titles they belong to.
func (s *Service) searchUnits(ctx context.Context, u auth.User, ids []int64) error {
	filter, args := u.LibraryFilter("t.library_id")
	rows, err := s.db.QueryContext(ctx, `SELECT u.title_id, json_group_array(u.id) FROM arr_units u JOIN arr_titles t ON t.id = u.title_id WHERE u.id IN (SELECT value FROM json_each(?)) AND `+filter+` GROUP BY u.title_id`, append([]any{toJSON(list(ids))}, args...)...)
	if err != nil {
		return err
	}
	by := map[int64][]int64{}
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		if by[id], err = decode[[]int64](raw); err != nil {
			rows.Close()
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(by) == 0 {
		return httpx.BadRequest("Choose something to look for.")
	}
	for id, units := range by {
		slices.Sort(units)
		if err := s.queueAsked(ctx, id, units); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) manageRoutes() []httpx.Route {
	out := []httpx.Route{
		act("PUT", "/api/arr/files", "Correct the quality, languages, group or edition of files", s.editFiles),
		act("PUT", "/api/arr/files/units", "Say which episodes files hold", s.placeFiles),
		act("POST", "/api/arr/files/delete", "Move several files to the recycle bin", func(ctx context.Context, u auth.User, in FileIDs) error { return s.deleteFiles(ctx, u, in.IDs) }),
		act("POST", "/api/arr/titles/bulk", "Refresh, search, follow or delete several titles", s.bulk),
		act("POST", "/api/arr/units/search", "Look for chosen episodes or movies, followed or not", func(ctx context.Context, u auth.User, in FileIDs) error { return s.searchUnits(ctx, u, in.IDs) }),
		act("POST", "/api/arr/loose", "Follow titles that are in a library already, in the background", s.followItems),
		act("POST", "/api/arr/tags", "Rename a tag everywhere, or take it away", func(ctx context.Context, _ auth.User, in TagEdit) error { return s.renameTag(ctx, in) }),
		{Method: "GET", Path: "/api/arr/loose", Access: httpx.Admin, Summary: "What is in the libraries and not followed. Query: kind", Resp: []Loose{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := s.loose(r.Context(), auth.From(r.Context()), r.URL.Query().Get("kind"), nil)
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "GET", Path: "/api/arr/tags", Access: httpx.Admin, Summary: "Tags and how often they are used", Resp: []TagUse{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := s.tagUses(r.Context())
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "POST", Path: "/api/arr/autotags/run", Access: httpx.Admin, Summary: "Give the automatic tags to every title now", Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := s.titles(r.Context(), auth.From(r.Context()), `1`)
			if err != nil {
				return err
			}
			if err := s.tagAll(r.Context(), l); err != nil {
				return err
			}
			s.changed("arr.titles")
			return httpx.NoContent(w)
		}},
		{Method: "GET", Path: "/api/arr/roots", Access: httpx.Admin, Summary: "The folders titles are kept in, with their free space", Resp: []RootFolder{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := s.rootFolders(r.Context(), auth.From(r.Context()))
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "POST", Path: "/api/arr/titles/{id}/match", Access: httpx.Admin, Summary: "Say that a title is another one. Its files stay", Req: MatchInput{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			var in MatchInput
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			l, err := s.titles(r.Context(), auth.From(r.Context()), `t.id = ?`, id)
			if err != nil {
				return err
			}
			if len(l) == 0 {
				return httpx.NotFound("That title is not on the list.")
			}
			if err := s.match(r.Context(), l[0], in.IDs); err != nil {
				return unavailable(r.Context(), err)
			}
			return httpx.NoContent(w)
		}},
		{Method: "POST", Path: "/api/arr/folders/preview", Access: httpx.Admin, Summary: "Show what moving the folders of titles would do. Start it like a sort", Req: Relocate{}, Resp: SortPlan{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in Relocate
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			p, err := s.planFolders(r.Context(), auth.From(r.Context()), in)
			if err != nil {
				return err
			}
			return httpx.JSON(w, p)
		}},
		{Method: "POST", Path: "/api/arr/sort/{id}/fix", Access: httpx.Admin, Summary: "Say what a file in a preview is", Req: RowFix{}, Resp: SortRow{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in RowFix
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			row, err := s.fixRow(r.Context(), auth.From(r.Context()), r.PathValue("id"), in)
			if err != nil {
				return err
			}
			return httpx.JSON(w, row)
		}},
		{Method: "GET", Path: "/api/arr/collections", Access: httpx.Admin, Summary: "Movie collections you have a movie of", Resp: []Collection{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := s.collections(r.Context(), auth.From(r.Context()))
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "GET", Path: "/api/arr/collections/{id}", Access: httpx.Admin, Summary: "Every movie of a collection", Resp: []CollectionPart{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			l, err := s.collection(r.Context(), auth.From(r.Context()), fmt.Sprint(id))
			if err != nil {
				return unavailable(r.Context(), err)
			}
			return httpx.JSON(w, l)
		}},
		{Method: "POST", Path: "/api/arr/formats/import", Access: httpx.Admin, Summary: "Add custom formats exported by Sonarr, Radarr or Video Plus", Req: FormatImport{}, Resp: []string{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in FormatImport
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			l, err := s.importFormats(r.Context(), in)
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "GET", Path: "/api/arr/calendar.ics", Access: httpx.Public, Summary: "The calendar for phones and calendar programs. Query: apikey, kind, all", Handle: func(w http.ResponseWriter, r *http.Request) error {
			u, err := s.keyUser(r)
			if err != nil {
				return err
			}
			text, err := s.feed(r.Context(), u, r.URL.Query().Get("kind"), r.URL.Query().Get("all") == "1")
			if err != nil {
				return err
			}
			w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
			w.Header().Set("Cache-Control", "private, no-store")
			_, err = w.Write([]byte(text))
			return err
		}},
	}
	return slices.Concat(out, crud(s, filters, "filters", "a saved filter", "saved filters"), crud(s, autoTags, "autotags", "an automatic tag", "automatic tags"))
}

// act makes a route that reads a body, does something and has no answer.
func act[T any](method, path, summary string, f func(ctx context.Context, u auth.User, in T) error) httpx.Route {
	var zero T
	return httpx.Route{Method: method, Path: path, Access: httpx.Admin, Summary: summary, Req: zero, Handle: func(w http.ResponseWriter, r *http.Request) error {
		var in T
		if err := httpx.Body(w, r, &in); err != nil {
			return err
		}
		if err := f(r.Context(), auth.From(r.Context()), in); err != nil {
			return err
		}
		return httpx.NoContent(w)
	}}
}

// redate puts the day a movie may be looked for in its unit, after a change of
// when that is.
func (s *Service) redate(ctx context.Context, q db.Querier, t Title) error {
	if k, _ := kindOf(t.Kind); !k.Single || !k.video() {
		return nil
	}
	_, err := q.ExecContext(ctx, `UPDATE arr_units SET released = ? WHERE title_id = ?`, t.from(), t.ID)
	return err
}
