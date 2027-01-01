package arr

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/disk"
	"github.com/asticore/videoplus/internal/httpx"
)

// crud makes the routes for one kind of document.
func crud[T any](s *Service, d document[T], path, one, many string) []httpx.Route {
	var zero T
	base := "/api/arr/" + path
	save := func(w http.ResponseWriter, r *http.Request, id int64) error {
		var v T
		if err := httpx.Body(w, r, &v); err != nil {
			return err
		}
		if id != 0 {
			old, err := d.get(r.Context(), s.db, id)
			if err != nil {
				return missing(err, one)
			}
			unmask(&v, &old)
		}
		*d.id(&v) = id
		if d.check != nil {
			if err := d.check(r.Context(), s, &v); err != nil {
				return err
			}
		}
		if err := d.save(r.Context(), s.db, &v); err != nil {
			return err
		}
		if d.kind == "indexer" { // the address may have changed, so ask again
			if _, err := s.db.ExecContext(r.Context(), `DELETE FROM arr_indexer_state WHERE indexer_id = ?`, id); err != nil {
				return err
			}
		}
		mask(&v)
		if id == 0 {
			return httpx.Created(w, v)
		}
		return httpx.JSON(w, v)
	}
	return []httpx.Route{
		{Method: "GET", Path: base, Access: httpx.Admin, Summary: "List " + many, Resp: []T{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := d.list(r.Context(), s.db)
			if err != nil {
				return err
			}
			for i := range l {
				mask(&l[i])
			}
			return httpx.JSON(w, l)
		}},
		{Method: "POST", Path: base, Access: httpx.Admin, Summary: "Add " + one, Req: zero, Resp: zero, Handle: func(w http.ResponseWriter, r *http.Request) error { return save(w, r, 0) }},
		{Method: "PUT", Path: base + "/{id}", Access: httpx.Admin, Summary: "Change " + one, Req: zero, Resp: zero, Handle: func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			return save(w, r, id)
		}},
		{Method: "DELETE", Path: base + "/{id}", Access: httpx.Admin, Summary: "Delete " + one, Handle: func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			if d.used != nil {
				if err := d.used(r.Context(), s, id); err != nil {
					return err
				}
			}
			if err := d.remove(r.Context(), s.db, id); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
}

// saved fills in the secrets of a document that a person is testing.
func saved[T any](ctx context.Context, s *Service, d document[T], v *T) error {
	if id := *d.id(v); id != 0 {
		old, err := d.get(ctx, s.db, id)
		if err != nil {
			return missing(err, d.kind)
		}
		unmask(v, &old)
	}
	if d.check != nil {
		return d.check(ctx, s, v)
	}
	return nil
}

// Tested is the outcome of trying a connection.
type Tested struct {
	OK         bool               `json:"ok"`
	Message    string             `json:"message"`
	Categories []indexer.Category `json:"categories"`
}

// Overview is what the pages need to know at the start.
type Overview struct {
	Kinds   []KindInfo      `json:"kinds"`
	Targets []target        `json:"targets"`
	Clients []download.Kind `json:"clients"` // the programs that are supported
	Events  []string        `json:"events"`
	Tags    []string        `json:"tags"`
	Health  []Problem       `json:"health"`
	Ready   bool            `json:"ready"` // there is a source and a download program
	Queue   int             `json:"queue"`
}

// KindInfo describes a kind to the web app.
type KindInfo struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	One       string            `json:"one"`
	Unit      string            `json:"unit"`
	Single    bool              `json:"single"`
	Qualities []release.Quality `json:"qualities"`
}

// Problem is something that needs fixing.
type Problem struct {
	Text string `json:"text"`
	Link string `json:"link"` // page to fix it on
}

// TitleDetail is a title with its units.
type TitleDetail struct {
	Title
	UnitList []Unit `json:"unitList"`
	Folder   string `json:"folder"`
}

// TitleEdit changes titles. Fields that are left out stay as they are.
type TitleEdit struct {
	IDs       []int64   `json:"ids"`
	Monitored *bool     `json:"monitored"`
	New       *bool     `json:"monitorNew"`
	ProfileID *int64    `json:"profileId"`
	Series    *string   `json:"series"`
	Tags      *[]string `json:"tags"`
	AddTags   []string  `json:"addTags"`
	DropTags  []string  `json:"dropTags"`
	Flat      *bool     `json:"flat"`
	Available *string   `json:"available"` // "", cinema or announced
	Path      *string   `json:"path"`      // only for one title. Files are not moved
}

// UnitEdit follows or stops following units.
type UnitEdit struct {
	IDs       []int64 `json:"ids"`
	Monitored bool    `json:"monitored"`
}

// SearchInput starts an automatic search. No units means all wanted ones.
type SearchInput struct {
	Units []int64 `json:"units"`
	Asked bool    `json:"asked"` // also look for the ones that are not followed
}

// GrabInput takes a release from the last manual search.
type GrabInput struct {
	Key string `json:"key"`
	// Units overrides what the release is for.
	Units []int64 `json:"units"`
}

// Shown is a search result with the key to download it. Links hold secrets, so
// they stay on the server.
type Shown struct {
	*Candidate
	Key string `json:"key"`
}

// ShownResults is the answer to a manual search.
type ShownResults struct {
	Releases []Shown       `json:"releases"`
	Problems []SourceError `json:"problems"`
}

// ParseInput is a release name to try.
type ParseInput struct {
	Name string `json:"name"`
}

// ParseResult is what the engine makes of a name.
type ParseResult struct {
	Release release.Release `json:"release"`
	Kind    string          `json:"kind"`
	TitleID int64           `json:"titleId"`
	Label   string          `json:"label"`
	Formats []string        `json:"formats"`
	Score   int             `json:"score"`
}

// Preview shows naming patterns with an example.
type Preview struct {
	Folder string `json:"folder"`
	Season string `json:"season"`
	File   string `json:"file"`
	Daily  string `json:"daily"`
	Anime  string `json:"anime"`
	// Several is a file with more than one episode.
	Several string `json:"several"`
	Error   string `json:"error"`
}

// PreviewInput is a set of patterns to try.
type PreviewInput struct {
	Kind   string `json:"kind"`
	Naming Naming `json:"naming"`
}

// HistoryEntry is one line of the history.
type HistoryEntry struct {
	ID      int64           `json:"id"`
	At      int64           `json:"at"`
	Event   string          `json:"event"`
	TitleID *int64          `json:"titleId"`
	Title   string          `json:"title"`
	Name    string          `json:"name"`
	Data    json.RawMessage `json:"data"`
}

// Blocked is a release that is not downloaded again.
type Blocked struct {
	ID      int64  `json:"id"`
	TitleID *int64 `json:"titleId"`
	Title   string `json:"title"`
	Name    string `json:"name"`
	Indexer string `json:"indexer"`
	Reason  string `json:"reason"`
	At      int64  `json:"at"`
}

// Waiting is a release held back by a delay.
type Waiting struct {
	ID      int64  `json:"id"`
	TitleID int64  `json:"titleId"`
	Label   string `json:"label"`
	Release Pick   `json:"release"`
	Until   int64  `json:"until"`
}

// QueueView is the queue page.
type QueueView struct {
	Downloads []Grab    `json:"downloads"`
	Waiting   []Waiting `json:"waiting"`
}

// UnitRow is a unit with its title, for the calendar and wanted lists.
type UnitRow struct {
	Unit
	Kind      string `json:"kind"`
	TitleName string `json:"titleName"`
	Label     string `json:"label"`
	Poster    string `json:"poster"`
	What      string `json:"what"`    // cinema, digital, physical or "" for the usual date
	Quality   string `json:"quality"` // of the file it has
	Queued    bool   `json:"queued"`
}

// RemoveInput says how to take something out of the queue.
type RemoveInput struct {
	Block  bool `json:"block"`  // never take this release again
	Search bool `json:"search"` // look for another one
	Keep   bool `json:"keep"`   // leave it in the download program
}

// ImportInput finishes an import by hand.
type ImportInput struct {
	Files []Choice `json:"files"`
}

// ImportView is what is in a download that needs a person.
type ImportView struct {
	Files []Found `json:"files"`
	Error string  `json:"error"`
	Units []Unit  `json:"units"`
}

// Stats says how a source is doing.
type Stats struct {
	IndexerID int64  `json:"indexerId"`
	Name      string `json:"name"`
	Searches  int    `json:"searches"`
	Grabs     int    `json:"grabs"`
	Errors    int    `json:"errors"`
	Millis    int    `json:"millis"` // average answer time
	Results   int    `json:"results"`
	Until     int64  `json:"until"` // left alone until then
	Error     string `json:"error"`
	Imported  int    `json:"imported"`
	Failed    int    `json:"failed"`
}

func (s *Service) routes() []httpx.Route {
	id := func(f func(w http.ResponseWriter, r *http.Request, id int64) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			n, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			return f(w, r, n)
		}
	}
	title := func(f func(w http.ResponseWriter, r *http.Request, t Title) error) func(http.ResponseWriter, *http.Request) error {
		return id(func(w http.ResponseWriter, r *http.Request, n int64) error {
			l, err := s.titles(r.Context(), auth.From(r.Context()), `t.id = ?`, n)
			if err != nil {
				return err
			}
			if len(l) == 0 {
				return httpx.NotFound("That title is not on the list.")
			}
			return f(w, r, l[0])
		})
	}
	out := []httpx.Route{
		{Method: "GET", Path: "/api/arr/overview", Access: httpx.Admin, Summary: "What is set up, and problems to fix", Resp: Overview{}, Handle: s.handleOverview},
		{Method: "GET", Path: "/api/arr/settings", Access: httpx.Admin, Summary: "Download and import settings", Resp: Settings{}, Handle: s.handleSettings},
		{Method: "PUT", Path: "/api/arr/settings", Access: httpx.Admin, Summary: "Change download and import settings", Req: Settings{}, Resp: Settings{}, Handle: s.handleSaveSettings},
		{Method: "POST", Path: "/api/arr/naming/preview", Access: httpx.Admin, Summary: "Try naming patterns on an example", Req: PreviewInput{}, Resp: Preview{}, Handle: s.handlePreview},
		{Method: "POST", Path: "/api/arr/parse", Access: httpx.Admin, Summary: "Read a release name", Req: ParseInput{}, Resp: ParseResult{}, Handle: s.handleParse},

		{Method: "POST", Path: "/api/arr/indexers/test", Access: httpx.Admin, Summary: "Try a source", Req: indexer.Config{}, Resp: Tested{}, Handle: s.handleTestIndexer},
		{Method: "GET", Path: "/api/arr/indexers/stats", Access: httpx.Admin, Summary: "How each source did in the last 30 days", Resp: []Stats{}, Handle: s.handleStats},
		{Method: "POST", Path: "/api/arr/clients/test", Access: httpx.Admin, Summary: "Try a download program", Req: download.Config{}, Resp: Tested{}, Handle: s.handleTestClient},
		{Method: "POST", Path: "/api/arr/notifiers/test", Access: httpx.Admin, Summary: "Send a test notification", Req: Notifier{}, Resp: Tested{}, Handle: s.handleTestNotifier},

		{Method: "GET", Path: "/api/arr/lookup", Access: httpx.Admin, Summary: "Find titles to add. Query: kind, term", Resp: []Lookup{}, Handle: s.handleLookup},
		{Method: "GET", Path: "/api/arr/titles", Access: httpx.Admin, Summary: "Followed titles. Query: kind", Resp: []TitleRow{}, Handle: s.handleTitles},
		{Method: "POST", Path: "/api/arr/titles", Access: httpx.Admin, Summary: "Follow a title", Req: NewTitle{}, Resp: Title{}, Handle: s.handleAdd},
		{Method: "PUT", Path: "/api/arr/titles", Access: httpx.Admin, Summary: "Change several titles", Req: TitleEdit{}, Handle: s.handleEdit},
		{Method: "GET", Path: "/api/arr/titles/{id}", Access: httpx.Admin, Summary: "One title with its episodes and files", Resp: TitleDetail{}, Handle: title(s.handleTitle)},
		{Method: "DELETE", Path: "/api/arr/titles/{id}", Access: httpx.Admin, Summary: "Stop following a title. ?files=1 also moves its files to the recycle bin", Handle: title(func(w http.ResponseWriter, r *http.Request, t Title) error {
			if err := s.deleteTitle(r.Context(), t, r.URL.Query().Get("files") == "1", "You deleted it."); err != nil {
				return err
			}
			return httpx.NoContent(w)
		})},
		{Method: "POST", Path: "/api/arr/titles/{id}/refresh", Access: httpx.Admin, Summary: "Read a title's details again", Handle: title(func(w http.ResponseWriter, r *http.Request, t Title) error {
			if err := s.Refresh(r.Context(), t.ID); err != nil {
				return httpx.Unavailable("%s", sentence(err))
			}
			if err := s.adopt(r.Context(), t.LibraryID, t.ID); err != nil {
				return err
			}
			return httpx.NoContent(w)
		})},
		{Method: "POST", Path: "/api/arr/titles/{id}/search", Access: httpx.Admin, Summary: "Search and download the best release in the background", Req: SearchInput{}, Handle: title(func(w http.ResponseWriter, r *http.Request, t Title) error {
			var in SearchInput
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			queue := s.QueueSearch
			if in.Asked {
				queue = s.queueAsked
			}
			if err := queue(r.Context(), t.ID, in.Units); err != nil {
				return err
			}
			return httpx.NoContent(w)
		})},
		{Method: "GET", Path: "/api/arr/titles/{id}/releases", Access: httpx.Admin, Summary: "Search now and show every release with the reasons against it. Query: units", Resp: ShownResults{}, Handle: title(s.handleReleases)},
		{Method: "POST", Path: "/api/arr/titles/{id}/grab", Access: httpx.Admin, Summary: "Download a release from the last search", Req: GrabInput{}, Resp: Grab{}, Handle: title(s.handleGrab)},
		{Method: "PUT", Path: "/api/arr/units", Access: httpx.Admin, Summary: "Follow or stop following episodes", Req: UnitEdit{}, Handle: s.handleUnits},
		{Method: "DELETE", Path: "/api/arr/files/{id}", Access: httpx.Admin, Summary: "Move a file to the recycle bin. ?replace=1 keeps it and looks for a better release", Handle: id(s.handleDeleteFile)},

		{Method: "GET", Path: "/api/arr/queue", Access: httpx.Admin, Summary: "Downloads and releases that wait", Resp: QueueView{}, Handle: s.handleQueue},
		{Method: "POST", Path: "/api/arr/queue/paste", Access: httpx.Admin, Summary: "Download a pasted magnet link, .torrent or .nzb", Req: PasteInput{}, Handle: s.handlePaste},
		{Method: "POST", Path: "/api/arr/queue/{id}/remove", Access: httpx.Admin, Summary: "Take a download out of the queue", Req: RemoveInput{}, Handle: id(s.handleRemove)},
		{Method: "GET", Path: "/api/arr/queue/{id}/files", Access: httpx.Admin, Summary: "The files of a download that needs a person", Resp: ImportView{}, Handle: id(s.handleImportFiles)},
		{Method: "POST", Path: "/api/arr/queue/{id}/import", Access: httpx.Admin, Summary: "Import chosen files. An empty list tries again", Req: ImportInput{}, Handle: id(s.handleImport)},
		{Method: "DELETE", Path: "/api/arr/waiting/{id}", Access: httpx.Admin, Summary: "Forget a release that waits", Handle: id(func(w http.ResponseWriter, r *http.Request, n int64) error {
			if _, err := s.db.ExecContext(r.Context(), `DELETE FROM arr_pending WHERE id = ?`, n); err != nil {
				return err
			}
			return httpx.NoContent(w)
		})},

		{Method: "GET", Path: "/api/arr/history", Access: httpx.Admin, Summary: "What happened. Query: title, event, kind, q, before (id), limit", Resp: []HistoryEntry{}, Handle: s.handleHistory},
		{Method: "POST", Path: "/api/arr/history/{id}/failed", Access: httpx.Admin, Summary: "Say that a downloaded release was bad: it is blocked and another one is looked for", Handle: id(s.handleMarkFailed)},
		{Method: "GET", Path: "/api/arr/blocklist", Access: httpx.Admin, Summary: "Releases that are not downloaded again", Resp: []Blocked{}, Handle: s.handleBlocklist},
		{Method: "DELETE", Path: "/api/arr/blocklist/{id}", Access: httpx.Admin, Summary: "Allow a release again. 0 clears the list", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if _, err := s.db.ExecContext(r.Context(), `DELETE FROM arr_blocklist WHERE id = ?1 OR ?1 = '0'`, r.PathValue("id")); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
		{Method: "GET", Path: "/api/arr/calendar", Access: httpx.Admin, Summary: "What comes out between ?from= and ?to= (YYYY-MM-DD)", Resp: []UnitRow{}, Handle: s.handleCalendar},
		{Method: "GET", Path: "/api/arr/wanted", Access: httpx.Admin, Summary: "What is missing, or with ?upgrade=1 below the profile's goal. ?paused=1 is for what is not followed", Resp: []UnitRow{}, Handle: s.handleWanted},
		{Method: "POST", Path: "/api/arr/wanted/search", Access: httpx.Admin, Summary: "Search for everything that is missing", Handle: s.handleSearchWanted},
		{Method: "POST", Path: "/api/arr/rss", Access: httpx.Admin, Summary: "Check for new releases now", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if err := s.rss(r.Context()); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},

		{Method: "GET", Path: "/api/arr/recycled", Access: httpx.Admin, Summary: "The recycle bin", Resp: []Recycled{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := s.recycled(r.Context(), `1`)
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "POST", Path: "/api/arr/recycled/{id}/restore", Access: httpx.Admin, Summary: "Put a file back", Handle: id(func(w http.ResponseWriter, r *http.Request, n int64) error {
			if err := s.restore(r.Context(), n); err != nil {
				return err
			}
			return httpx.NoContent(w)
		})},
		{Method: "DELETE", Path: "/api/arr/recycled", Access: httpx.Admin, Summary: "Empty the recycle bin for good", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if err := s.emptyRecycled(r.Context(), db.Now()); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
	return slices.Concat(out, s.manageRoutes(), s.downloadRoutes(), s.finderRoutes(), s.sourceRoutes(), s.sortRoutes(), s.listRoutes(), s.requestRoutes(), s.cleanupRoutes(), s.guideRoutes(), s.subtitleRoutes(), s.moveRoutes(), s.watchedRoutes(), s.compatRoutes(),
		crud(s, indexers, "indexers", "a source", "sources"),
		crud(s, clients, "clients", "a download program", "download programs"),
		crud(s, profiles, "profiles", "a quality profile", "quality profiles"),
		crud(s, formats, "formats", "a custom format", "custom formats"),
		crud(s, delays, "delays", "a delay", "delays"),
		crud(s, rules, "rules", "a release rule", "release rules"),
		crud(s, notifiers, "notifiers", "a notification", "notifications"),
		crud(s, lists, "lists", "a list", "lists"),
		crud(s, cleanups, "cleanups", "a cleanup rule", "cleanup rules"),
	)
}

func (s *Service) handleOverview(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	o := Overview{Kinds: []KindInfo{}, Clients: download.Kinds, Events: noticeEvents, Tags: []string{}}
	var err error
	for _, k := range kinds {
		if !s.shows(ctx, k) {
			continue
		}
		o.Kinds = append(o.Kinds, KindInfo{k.ID, k.Name, k.One, k.Unit, k.Single, k.Qualities})
	}
	if o.Targets, err = s.targets(ctx, auth.From(ctx)); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT j.value FROM arr_titles t, json_each(t.tags) j WHERE j.type = 'text' UNION SELECT DISTINCT j.value FROM arr_config c, json_each(c.data, '$.tags') j WHERE j.type = 'text' ORDER BY 1`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return err
		}
		o.Tags = append(o.Tags, t)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if o.Health, o.Ready, err = s.health(ctx); err != nil {
		return err
	}
	queue, err := s.queue(ctx, `g.state <> 'imported'`)
	if err != nil {
		return err
	}
	o.Queue = len(queue)
	return httpx.JSON(w, o)
}

// shows reports whether the signed-in user may know about a kind.
func (s *Service) shows(ctx context.Context, k Kind) bool {
	if !k.Private {
		return true
	}
	filter, args := auth.From(ctx).LibraryFilter("id")
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM libraries WHERE kind = ? AND `+filter, append([]any{k.ID}, args...)...).Scan(&n)
	return err == nil && n > 0
}

// health lists what keeps the engine from working well.
func (s *Service) health(ctx context.Context) ([]Problem, bool, error) {
	out := []Problem{}
	all, err := indexers.list(ctx, s.db)
	if err != nil {
		return nil, false, err
	}
	progs, err := clients.list(ctx, s.db)
	if err != nil {
		return nil, false, err
	}
	use := map[indexer.Protocol]bool{}
	for _, x := range all {
		if !x.Enabled {
			continue
		}
		use[x.Protocol] = true
		st, err := s.indexerState(ctx, x.ID)
		if err != nil {
			return nil, false, err
		}
		if st.failures >= 2 {
			out = append(out, Problem{x.Name + " does not work: " + st.err, "sources"})
		}
	}
	have := map[indexer.Protocol]bool{}
	s.mu.Lock()
	for _, c := range progs {
		if !c.Enabled {
			continue
		}
		have[c.Protocol] = true
		if d := s.clientDown[c.ID]; d.count > 1 {
			out = append(out, Problem{c.Name + " can't be reached: " + d.err, "downloads"})
		}
	}
	s.mu.Unlock()
	if len(use) == 0 {
		out = append(out, Problem{"Add a source to search for releases.", "sources"})
	}
	if len(have) == 0 {
		out = append(out, Problem{"Add the program that does the downloading.", "downloads"})
	}
	ready := false
	for p := range use {
		ready = ready || have[p]
		if !have[p] && len(have) > 0 {
			out = append(out, Problem{fmt.Sprintf("You have %s sources, but no %s program to download with.", p, p), "downloads"})
		}
	}
	if len(use) > 0 {
		cover, err := s.coverage(ctx)
		if err != nil {
			return nil, false, err
		}
		for _, c := range cover {
			if c.Libraries > 0 && len(c.Sources) == 0 {
				out = append(out, Problem{"None of your sources has " + strings.ToLower(c.Name) + ".", "sources"})
			}
		}
	}
	targets, err := s.targets(ctx, everyone)
	if err != nil {
		return nil, false, err
	}
	if len(targets) == 0 {
		out = append(out, Problem{"Add a movie or TV library with a folder on the main server.", "libraries"})
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return nil, false, err
	}
	seenRoot := map[string]bool{}
	for _, t := range targets {
		for _, root := range t.Roots {
			if seenRoot[root] {
				continue
			}
			seenRoot[root] = true
			f, err := os.CreateTemp(root, partPrefix)
			if err != nil {
				out = append(out, Problem{"Video Plus can't write to " + root + ".", "libraries"})
				continue
			}
			if err := errors.Join(f.Close(), os.Remove(f.Name())); err != nil {
				return nil, false, err
			}
			if free, ok := disk.Free(root); ok && free < int64(conf.MinFreeGB)<<30 {
				out = append(out, Problem{fmt.Sprintf("The disk of %s is almost full.", root), "libraries"})
			}
		}
	}
	if t, err := s.TMDB(ctx); err != nil {
		return nil, false, err
	} else if t == nil && slices.ContainsFunc(targets, func(t target) bool { return t.Kind == "movies" }) {
		out = append(out, Problem{"Add a free TMDB key to find movies.", "imports"})
	}
	return out, ready, nil
}

func (s *Service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	c, err := s.Settings(r.Context())
	if err != nil {
		return err
	}
	mask(&c)
	return httpx.JSON(w, c)
}

func (s *Service) handleSaveSettings(w http.ResponseWriter, r *http.Request) error {
	old, err := s.Settings(r.Context())
	if err != nil {
		return err
	}
	in := old
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	unmask(&in, &old)
	if err := s.saveSettings(r.Context(), in); err != nil {
		return err
	}
	return s.handleSettings(w, r)
}

func (s *Service) handlePreview(w http.ResponseWriter, r *http.Request) error {
	var in PreviewInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	k, ok := kindOf(in.Kind)
	if !ok {
		return httpx.BadRequest("Choose a kind of library.")
	}
	t, units, f := sample(k)
	ext := k.Extensions[0]
	n := in.Naming
	p := Preview{Folder: n.folder(k, t), File: n.render(k, n.File, t, units[:1], f) + ext}
	if !k.Single {
		p.Season = n.render(k, n.Season, t, units, f)
		p.Several = n.render(k, n.File, t, units, f) + ext
	}
	if n.Daily != "" {
		p.Daily = n.render(k, n.Daily, t, units[:1], f) + ext
	}
	if n.Anime != "" {
		p.Anime = n.render(k, n.Anime, t, units[:1], f) + ext
	}
	if err := n.check(k); err != nil {
		p.Error = sentence(err)
	}
	return httpx.JSON(w, p)
}

func (s *Service) handleParse(w http.ResponseWriter, r *http.Request) error {
	var in ParseInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	out := ParseResult{Release: release.Parse(in.Name), Formats: []string{}}
	titles, err := s.titles(r.Context(), auth.From(r.Context()), `1`)
	if err != nil {
		return err
	}
	e, err := s.env(r.Context())
	if err != nil {
		return err
	}
	x := subject{Release: out.Release, Units: 1}
	var p Profile
	for _, t := range titles {
		k, ok := kindOf(t.Kind)
		if !ok {
			continue
		}
		rel := k.Parse(in.Name)
		if !t.isTitle(rel) {
			continue
		}
		units, err := s.unitsBare(r.Context(), s.db, t.ID)
		if err != nil {
			return err
		}
		if got, _ := k.Match(t, units, rel); len(got) > 0 {
			out.Release, out.Kind, out.TitleID, out.Label = rel, t.Kind, t.ID, t.Label(got)
			x = subject{Release: rel, Original: t.Language, Year: t.Year, Units: len(got)}
			p = e.profile(t)
			break
		}
	}
	out.Score, out.Formats = e.score(p, x)
	return httpx.JSON(w, out)
}

func (s *Service) handleTestIndexer(w http.ResponseWriter, r *http.Request) error {
	var c indexer.Config
	if err := httpx.Body(w, r, &c); err != nil {
		return err
	}
	if err := saved(r.Context(), s, indexers, &c); err != nil {
		return err
	}
	out := Tested{Categories: []indexer.Category{}}
	caps, err := c.Capabilities(r.Context())
	if err == nil {
		out.Categories = list(caps.Categories)
		var got []indexer.Result
		if got, err = c.Find(r.Context(), caps, indexer.Query{Kind: "search"}); err == nil {
			out.OK, out.Message = true, fmt.Sprintf("It works. It showed %d new releases.", len(got))
			if len(got) == 0 {
				out.Message = "It answers, but has no new releases to show."
			}
		}
	}
	if err != nil {
		out.Message = sentence(err)
	} else if c.ID != 0 { // it works again, so use it again
		if _, err := s.db.ExecContext(r.Context(), `INSERT INTO arr_indexer_state (indexer_id, caps, caps_at) VALUES (?,?,?)
			ON CONFLICT DO UPDATE SET failures = 0, until = 0, error = '', caps = excluded.caps, caps_at = excluded.caps_at`, c.ID, toJSON(caps), db.Now()); err != nil {
			return err
		}
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleTestClient(w http.ResponseWriter, r *http.Request) error {
	var c download.Config
	if err := httpx.Body(w, r, &c); err != nil {
		return err
	}
	if err := saved(r.Context(), s, clients, &c); err != nil {
		return err
	}
	out := Tested{Categories: []indexer.Category{}}
	cl, err := s.open(c)
	if err != nil {
		return err
	}
	version, err := cl.Test(r.Context())
	if err == nil {
		_, err = cl.List(r.Context())
	}
	if err != nil {
		out.Message = sentence(err)
	} else {
		out.OK, out.Message = true, "It works."
		if c.Kind != download.Builtin {
			out.Message += " Version " + strings.TrimPrefix(version, "v") + "."
		}
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleTestNotifier(w http.ResponseWriter, r *http.Request) error {
	var n Notifier
	if err := httpx.Body(w, r, &n); err != nil {
		return err
	}
	if err := saved(r.Context(), s, notifiers, &n); err != nil {
		return err
	}
	out := Tested{OK: true, Message: "Sent. Check that it arrived.", Categories: []indexer.Category{}}
	if err := s.send(r.Context(), n, Notice{Event: "imported", Title: "Video Plus test", Text: "Notifications work."}); err != nil {
		out.OK, out.Message = false, sentence(err)
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleStats(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	all, err := indexers.list(ctx, s.db)
	if err != nil {
		return err
	}
	out := []Stats{}
	for _, c := range all {
		x := Stats{IndexerID: c.ID, Name: c.Name}
		var ms float64
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE action <> 'grab'), count(*) FILTER (WHERE action = 'grab' AND ok), count(*) FILTER (WHERE NOT ok), coalesce(avg(ms), 0), coalesce(sum(results), 0)
			FROM arr_indexer_log WHERE indexer_id = ? AND at > ?`, c.ID, db.Now()-30*86_400_000).Scan(&x.Searches, &x.Grabs, &x.Errors, &ms, &x.Results); err != nil {
			return err
		}
		x.Millis = int(ms)
		st, err := s.indexerState(ctx, c.ID)
		if err != nil {
			return err
		}
		if st.until > db.Now() {
			x.Until = st.until
		}
		x.Error = st.err
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_history WHERE event = 'failed' AND json_extract(data, '$.indexer') = ? AND at > ?`, c.Name, db.Now()-30*86_400_000).Scan(&x.Failed); err != nil {
			return err
		}
		x.Imported = max(0, x.Grabs-x.Failed)
		out = append(out, x)
	}
	return httpx.JSON(w, out)
}

// Lookup is a title that can be added.
type Lookup struct {
	Info
	TitleID int64 `json:"titleId"` // when it is on the list already
}

func (s *Service) handleLookup(w http.ResponseWriter, r *http.Request) error {
	k, ok := kindOf(r.URL.Query().Get("kind"))
	term := strings.TrimSpace(r.URL.Query().Get("term"))
	if !ok || term == "" || !s.shows(r.Context(), k) {
		return httpx.BadRequest("Say what to look for.")
	}
	found, err := k.Lookup(r.Context(), s, term)
	if err != nil {
		var known *httpx.Error
		if errors.As(err, &known) {
			return err
		}
		return httpx.Unavailable("%s", sentence(err))
	}
	out := []Lookup{}
	for _, i := range found {
		l := Lookup{Info: i}
		if t, err := s.byID(r.Context(), k.ID, i.IDs); err == nil {
			l.TitleID = t.ID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		out = append(out, l)
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleTitles(w http.ResponseWriter, r *http.Request) error {
	kind := r.URL.Query().Get("kind")
	l, err := s.titles(r.Context(), auth.From(r.Context()), `? = '' OR t.kind = ?`, kind, kind)
	if err != nil {
		return err
	}
	out, err := s.titleRows(r.Context(), l)
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleAdd(w http.ResponseWriter, r *http.Request) error {
	var in NewTitle
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	t, err := s.Add(r.Context(), auth.From(r.Context()), in)
	if err != nil {
		var known *httpx.Error
		if errors.As(err, &known) || r.Context().Err() != nil {
			return err
		}
		return httpx.Unavailable("%s", sentence(err))
	}
	return httpx.Created(w, t)
}

func (s *Service) handleEdit(w http.ResponseWriter, r *http.Request) error {
	var in TitleEdit
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	titles, err := s.titles(r.Context(), auth.From(r.Context()), `t.id IN (SELECT value FROM json_each(?))`, toJSON(list(in.IDs)))
	if err != nil {
		return err
	}
	if in.Path != nil && len(titles) != 1 {
		return httpx.BadRequest("Change the folder of one title at a time.")
	}
	var p Profile
	if in.ProfileID != nil {
		if p, err = profiles.get(r.Context(), s.db, *in.ProfileID); err != nil {
			return missing(err, "profile")
		}
	}
	for i := range titles {
		t := &titles[i]
		if in.ProfileID != nil {
			if p.Kind != t.Kind {
				return httpx.BadRequest("That profile is for something else than %s.", t.Title)
			}
			t.ProfileID = p.ID
		}
		if in.Monitored != nil {
			t.Monitored = *in.Monitored
		}
		if in.New != nil {
			t.MonitorNew = *in.New
		}
		if in.Series != nil {
			if !slices.Contains([]string{"standard", "daily", "anime"}, *in.Series) {
				return httpx.BadRequest("Choose standard, daily or anime.")
			}
			t.Series = *in.Series
		}
		if in.Flat != nil {
			t.Flat = *in.Flat
		}
		if in.Available != nil {
			if !slices.Contains(availability, *in.Available) {
				return httpx.BadRequest("Choose released, in cinemas or announced.")
			}
			t.Available = *in.Available
		}
		tags := slices.Concat(t.Tags, in.AddTags)
		if in.Tags != nil {
			tags = *in.Tags
		}
		t.Tags = []string{}
		for _, x := range tags {
			if x = strings.ToLower(strings.TrimSpace(x)); x != "" && !slices.Contains(t.Tags, x) && !slices.Contains(in.DropTags, x) {
				t.Tags = append(t.Tags, x)
			}
		}
		if in.Path != nil {
			if _, err := below(t.Root, *in.Path); err != nil {
				return httpx.BadRequest("Give a folder inside %s.", t.Root)
			}
			t.Path = filepath.ToSlash(filepath.Clean(*in.Path))
		}
	}
	if err := db.Tx(r.Context(), s.db, func(tx *sql.Tx) error {
		for i := range titles {
			if err := s.saveTitle(r.Context(), tx, &titles[i]); err != nil {
				return err
			}
			if in.Available != nil {
				if err := s.redate(r.Context(), tx, titles[i]); err != nil {
					return err
				}
			}
			if k, _ := kindOf(titles[i].Kind); k.Single && in.Monitored != nil && *in.Monitored {
				if _, err := tx.ExecContext(r.Context(), `UPDATE arr_units SET monitored = 1 WHERE title_id = ?`, titles[i].ID); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.changed("arr.titles")
	return httpx.NoContent(w)
}

func (s *Service) handleTitle(w http.ResponseWriter, r *http.Request, t Title) error {
	units, err := s.Units(r.Context(), t)
	if err != nil {
		return err
	}
	return httpx.JSON(w, TitleDetail{Title: t, UnitList: units, Folder: filepath.Join(t.Root, filepath.FromSlash(t.Path))})
}

func queryIDs(r *http.Request, name string) ([]int64, error) {
	var out []int64
	for _, x := range strings.FieldsFunc(r.URL.Query().Get(name), func(r rune) bool { return r == ',' }) {
		n, err := strconv.ParseInt(x, 10, 64)
		if err != nil {
			return nil, httpx.BadRequest("%q is not an id.", x)
		}
		out = append(out, n)
	}
	return out, nil
}

func (s *Service) handleReleases(w http.ResponseWriter, r *http.Request, t Title) error {
	units, err := queryIDs(r, "units")
	if err != nil {
		return err
	}
	res, err := s.Search(r.Context(), t, units, true, false)
	if err != nil {
		return err
	}
	out := ShownResults{Releases: []Shown{}, Problems: res.Problems}
	for _, c := range res.Releases {
		out.Releases = append(out.Releases, s.show(c))
	}
	return httpx.JSON(w, out)
}

// show remembers a release a person may pick, and hides its link.
func (s *Service) show(c *Candidate) Shown {
	key := fmt.Sprintf("%d:%s", c.TitleID, identity(c.Result))
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.searches[key]; !ok {
		s.searchAge = append(s.searchAge, key)
	}
	s.searches[key] = c
	for len(s.searchAge) > 2000 {
		delete(s.searches, s.searchAge[0])
		s.searchAge = s.searchAge[1:]
	}
	v := *c
	v.Link = ""
	return Shown{&v, key}
}

func (s *Service) handleGrab(w http.ResponseWriter, r *http.Request, t Title) error {
	var in GrabInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	s.mu.Lock()
	c, ok := s.searches[in.Key]
	s.mu.Unlock()
	if !ok || c.TitleID != t.ID {
		return httpx.NotFound("That search is too old. Search again.")
	}
	v := *c
	if len(in.Units) > 0 {
		v.Units = in.Units
	}
	if len(v.Units) == 0 {
		return httpx.BadRequest("Choose what this release is for.")
	}
	g, err := s.grab(r.Context(), t, &v, true)
	if err != nil {
		var known *httpx.Error
		if errors.As(err, &known) {
			return err
		}
		return httpx.Unavailable("%s", sentence(err))
	}
	return httpx.JSON(w, g)
}

func (s *Service) handleUnits(w http.ResponseWriter, r *http.Request) error {
	var in UnitEdit
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	filter, args := auth.From(r.Context()).LibraryFilter("library_id")
	if _, err := s.db.ExecContext(r.Context(), `UPDATE arr_units SET monitored = ? WHERE id IN (SELECT value FROM json_each(?)) AND title_id IN (SELECT id FROM arr_titles WHERE `+filter+`)`,
		append([]any{in.Monitored, toJSON(list(in.IDs))}, args...)...); err != nil {
		return err
	}
	s.changed("arr.titles")
	return httpx.NoContent(w)
}

func (s *Service) handleDeleteFile(w http.ResponseWriter, r *http.Request, id int64) error {
	ctx := r.Context()
	f, err := scanFile(s.db.QueryRowContext(ctx, `SELECT `+fileColumns+` FROM arr_files f WHERE f.id = ?`, id))
	if err != nil {
		return missing(err, "file")
	}
	l, err := s.titles(ctx, auth.From(ctx), `t.id = ?`, f.TitleID)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return httpx.NotFound("That file was not found.")
	}
	if r.URL.Query().Get("replace") == "1" {
		if err := s.replaceFile(ctx, f, "You asked for another one"); err != nil {
			return err
		}
		return httpx.NoContent(w)
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	units, err := s.Units(ctx, l[0])
	if err != nil {
		return err
	}
	if err := s.discard(ctx, conf, l[0], f, units, "You deleted it"); err != nil {
		return httpx.BadRequest("%s", sentence(err))
	}
	mine := slices.DeleteFunc(units, func(u Unit) bool { return u.FileID == nil || *u.FileID != f.ID })
	if _, err := s.db.ExecContext(ctx, `UPDATE arr_units SET monitored = 0 WHERE id IN (SELECT value FROM json_each(?))`, toJSON(unitIDs(mine))); err != nil {
		return err
	}
	if err := s.note(ctx, s.db, "deleted", l[0], mine, filepath.Base(f.Rel), map[string]any{"reason": "You deleted it."}); err != nil {
		return err
	}
	s.changed("arr.titles")
	if err := s.scan(ctx, l[0].LibraryID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *Service) handleQueue(w http.ResponseWriter, r *http.Request) error {
	var out QueueView
	var err error
	if out.Downloads, err = s.queue(r.Context(), `g.state <> 'imported'`); err != nil {
		return err
	}
	if out.Waiting, err = s.waiting(r.Context()); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleRemove(w http.ResponseWriter, r *http.Request, id int64) error {
	var in RemoveInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if err := s.removeGrab(r.Context(), id, in); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *Service) removeGrab(ctx context.Context, id int64, in RemoveInput) error {
	g, err := s.grabByID(ctx, id)
	if err != nil {
		return missing(err, "download")
	}
	if err := s.mayTouch(ctx, g.ClientID, g.DownloadID); err != nil {
		return err
	}
	if !in.Keep {
		c, err := clients.get(ctx, s.db, g.ClientID)
		if err == nil {
			var cl download.Client
			if cl, err = s.open(c); err == nil {
				err = cl.Remove(ctx, g.DownloadID, g.State != stateImported)
			}
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, download.ErrFilesStay) {
			return httpx.Unavailable("Could not remove it from %s: %s", g.Client, sentence(err))
		}
	}
	if in.Block {
		if err := s.block(ctx, g.TitleID, g.Release, "You removed it from the queue"); err != nil {
			return err
		}
	}
	t, units, err := s.about(ctx, g)
	if err != nil {
		return err
	}
	if err := s.note(ctx, s.db, "removed", t, units, g.Release.Name, map[string]any{"reason": "You removed it from the queue."}); err != nil {
		return err
	}
	if err := s.forget(ctx, g); err != nil {
		return err
	}
	s.changed("arr.queue")
	if in.Search && g.TitleID != 0 {
		return s.QueueSearch(ctx, g.TitleID, g.Units)
	}
	return nil
}

func (s *Service) handleImportFiles(w http.ResponseWriter, r *http.Request, id int64) error {
	ctx := r.Context()
	g, err := s.grabByID(ctx, id)
	if err != nil {
		return missing(err, "download")
	}
	if err := s.mayTouch(ctx, g.ClientID, g.DownloadID); err != nil {
		return err
	}
	t, _, err := s.about(ctx, g)
	if err != nil {
		return err
	}
	if t.ID == 0 {
		return httpx.NotFound("The title it was for is gone. Remove it from the queue.")
	}
	k, _ := kindOf(t.Kind)
	units, err := s.Units(ctx, t)
	if err != nil {
		return err
	}
	out := ImportView{Units: units}
	found, tmp, err := s.inspect(ctx, k, g, t, units, t.Root)
	if tmp != "" {
		os.RemoveAll(tmp)
	}
	out.Files = list(found)
	if err != nil {
		out.Error = sentence(err)
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleImport(w http.ResponseWriter, r *http.Request, id int64) error {
	var in ImportInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	g, err := s.grabByID(r.Context(), id)
	if err != nil {
		return missing(err, "download")
	}
	if err := s.mayTouch(r.Context(), g.ClientID, g.DownloadID); err != nil {
		return err
	}
	var choices []Choice
	if len(in.Files) > 0 {
		choices = in.Files
	}
	if err := s.importNow(r.Context(), id, choices); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *Service) handleHistory(w http.ResponseWriter, r *http.Request) error {
	title, before := httpx.QueryInt(r, "title", 0, 0, math.MaxInt32), httpx.QueryInt(r, "before", 0, 0, math.MaxInt32)
	event, kind, term := r.URL.Query().Get("event"), r.URL.Query().Get("kind"), strings.TrimSpace(r.URL.Query().Get("q"))
	filter, args := auth.From(r.Context()).LibraryFilter("t.library_id")
	rows, err := s.db.QueryContext(r.Context(), `SELECT h.id, h.at, h.event, h.title_id, h.title, h.name, h.data FROM arr_history h LEFT JOIN arr_titles t ON t.id = h.title_id
		WHERE (? = 0 OR h.title_id = ?) AND (? = 0 OR h.id < ?) AND (? = '' OR h.event = ?) AND (? = '' OR t.kind = ?) AND (instr(lower(h.title || ' ' || h.name), lower(?)) > 0 OR ? = '') AND (t.id IS NULL OR `+filter+`) ORDER BY h.id DESC LIMIT ?`,
		append(append([]any{title, title, before, before, event, event, kind, kind, term, term}, args...), httpx.QueryInt(r, "limit", 50, 1, 500))...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []HistoryEntry{}
	for rows.Next() {
		var h HistoryEntry
		var data string
		if err := rows.Scan(&h.ID, &h.At, &h.Event, &h.TitleID, &h.Title, &h.Name, &data); err != nil {
			return err
		}
		h.Data = json.RawMessage(data)
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// handleMarkFailed blocks a release that turned out to be bad and looks for
// another one. The file that came from it stays until the new one is in.
func (s *Service) handleMarkFailed(w http.ResponseWriter, r *http.Request, id int64) error {
	ctx := r.Context()
	var title sql.NullInt64
	var units, name, data, event string
	if err := s.db.QueryRowContext(ctx, `SELECT title_id, units, name, data, event FROM arr_history WHERE id = ?`, id).Scan(&title, &units, &name, &data, &event); err != nil {
		return missing(err, "entry")
	}
	l, err := s.titles(ctx, auth.From(ctx), `t.id = ?`, title.Int64)
	if err != nil {
		return err
	}
	if len(l) == 0 || event != "grabbed" {
		return httpx.BadRequest("Only a download of a title on the list can be marked as failed.")
	}
	d, err := decode[struct{ Indexer, Hash, DownloadID string }](data)
	if err != nil {
		return err
	}
	ids, err := decode[[]int64](units)
	if err != nil {
		return err
	}
	all, err := s.unitsBare(ctx, s.db, l[0].ID)
	if err != nil {
		return err
	}
	why := "You marked it as failed."
	if err := s.block(ctx, l[0].ID, Pick{Name: name, Indexer: d.Indexer, Hash: cmp.Or(d.Hash, strings.ToLower(d.DownloadID))}, why); err != nil {
		return err
	}
	// A quality of Unknown lets any allowed release take the file's place.
	if _, err := s.db.ExecContext(ctx, `UPDATE arr_files SET quality = 'Unknown', revision = 1, hash = '' WHERE title_id = ? AND scene = ?`, l[0].ID, name); err != nil {
		return err
	}
	if err := s.note(ctx, s.db, "failed", l[0], pickUnits(all, ids), name, map[string]any{"reason": why, "indexer": d.Indexer}); err != nil {
		return err
	}
	if err := s.QueueSearch(ctx, l[0].ID, ids); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *Service) handleBlocklist(w http.ResponseWriter, r *http.Request) error {
	filter, args := auth.From(r.Context()).LibraryFilter("t.library_id")
	rows, err := s.db.QueryContext(r.Context(), `SELECT b.id, b.title_id, coalesce(t.title, ''), b.name, b.indexer, b.reason, b.at FROM arr_blocklist b LEFT JOIN arr_titles t ON t.id = b.title_id WHERE b.title_id IS NULL OR `+filter+` ORDER BY b.id DESC LIMIT 500`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Blocked{}
	for rows.Next() {
		var b Blocked
		if err := rows.Scan(&b.ID, &b.TitleID, &b.Title, &b.Name, &b.Indexer, &b.Reason, &b.At); err != nil {
			return err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// unitRows reads units with their titles.
func (s *Service) unitRows(ctx context.Context, u auth.User, where string, args ...any) ([]UnitRow, error) {
	filter, more := u.LibraryFilter("t.library_id")
	rows, err := s.db.QueryContext(ctx, `SELECT u.id, u.title_id, u.season, u.number, u.absolute, u.title, u.released, u.runtime, u.overview, u.monitored AND t.monitored, u.file_id,
		t.kind, t.title, t.year, t.info, coalesce(f.quality, ''), EXISTS (SELECT 1 FROM arr_grabs g, json_each(g.units) j WHERE g.title_id = t.id AND j.value = u.id AND g.state <> 'imported')
		FROM arr_units u JOIN arr_titles t ON t.id = u.title_id LEFT JOIN arr_files f ON f.id = u.file_id WHERE `+filter+` AND `+where, append(more, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UnitRow{}
	for rows.Next() {
		var x UnitRow
		var t Title
		var info string
		if err := rows.Scan(&x.ID, &x.TitleID, &x.Season, &x.Number, &x.Absolute, &x.Title, &x.Released, &x.Runtime, &x.Overview, &x.Monitored, &x.FileID,
			&t.Kind, &t.Title, &t.Year, &info, &x.Quality, &x.Queued); err != nil {
			return nil, err
		}
		i, err := decode[Info](info)
		if err != nil {
			return nil, err
		}
		x.Kind, x.TitleName, x.Label, x.Poster = t.Kind, t.Title, t.Label([]Unit{x.Unit}), i.Poster
		x.Extra = map[string]string{"cinema": i.Cinema, "digital": i.Digital, "physical": i.Physical}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Service) handleCalendar(w http.ResponseWriter, r *http.Request) error {
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	for _, d := range []string{from, to} {
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			return httpx.BadRequest("Give from and to as YYYY-MM-DD.")
		}
	}
	out, err := s.calendar(r.Context(), auth.From(r.Context()), from, to)
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) calendar(ctx context.Context, u auth.User, from, to string) ([]UnitRow, error) {
	in := `BETWEEN ? AND ?`
	l, err := s.unitRows(ctx, u, `(u.released `+in+` OR json_extract(t.info, '$.cinema') `+in+` OR json_extract(t.info, '$.digital') `+in+` OR json_extract(t.info, '$.physical') `+in+`) ORDER BY u.released, t.sort_title, u.season, u.number LIMIT 2000`,
		from, to, from, to, from, to, from, to)
	if err != nil {
		return nil, err
	}
	out := []UnitRow{}
	for _, x := range l {
		dated := false
		if k, _ := kindOf(x.Kind); k.Single { // a movie has several dates
			for _, what := range []string{"cinema", "digital", "physical"} {
				if d := x.Extra[what]; d >= from && d <= to {
					y := x
					y.Released, y.What, dated = d, what, true
					out = append(out, y)
				}
			}
		}
		if !dated && x.Released >= from && x.Released <= to {
			out = append(out, x)
		}
	}
	slices.SortStableFunc(out, func(a, b UnitRow) int { return strings.Compare(a.Released, b.Released) })
	return out, nil
}

func (s *Service) handleWanted(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	follow := `t.monitored = 1 AND u.monitored = 1 AND u.released <> '' AND u.released <= date('now') `
	if r.URL.Query().Get("paused") == "1" { // what is not followed, in place of what is
		follow = `(t.monitored = 0 OR u.monitored = 0) AND (u.season > 0 OR u.number = 0) AND u.released <> '' AND u.released <= date('now') `
	}
	if r.URL.Query().Get("upgrade") != "1" {
		out, err := s.unitRows(ctx, u, follow+`AND u.file_id IS NULL ORDER BY u.released DESC, t.sort_title LIMIT 5000`)
		if err != nil {
			return err
		}
		return httpx.JSON(w, out)
	}
	rows, err := s.unitRows(ctx, u, follow+`AND u.file_id IS NOT NULL ORDER BY u.released DESC, t.sort_title LIMIT 20000`)
	if err != nil {
		return err
	}
	e, err := s.env(ctx)
	if err != nil {
		return err
	}
	titles, err := s.titles(ctx, u, `1`)
	if err != nil {
		return err
	}
	byID := map[int64]Profile{}
	for _, t := range titles {
		byID[t.ID] = e.profile(t)
	}
	out := []UnitRow{}
	for _, x := range rows {
		p := byID[x.TitleID]
		if p.Upgrades && p.step(x.Quality) < p.step(p.Cutoff) && len(out) < 5000 {
			out = append(out, x)
		}
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleSearchWanted(w http.ResponseWriter, r *http.Request) error {
	titles, err := s.titles(r.Context(), auth.From(r.Context()), `t.monitored = 1 AND EXISTS (SELECT 1 FROM arr_units u WHERE u.title_id = t.id AND u.monitored = 1 AND u.file_id IS NULL AND u.released <> '' AND u.released <= date('now'))`)
	if err != nil {
		return err
	}
	for _, t := range titles {
		if err := s.QueueSearch(r.Context(), t.ID, nil); err != nil {
			return err
		}
	}
	return httpx.NoContent(w)
}
