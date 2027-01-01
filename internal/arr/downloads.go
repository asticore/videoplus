package arr

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// Transfer is one download in a program. It may be in the library already, or
// have been added in the program itself.
type Transfer struct {
	download.Download
	ClientID int64  `json:"clientId"`
	Label    string `json:"label"` // what it is for
	// Grab is its place in the queue, until its files are in the library and
	// the program is done with it.
	Grab *Grab `json:"grab"`
}

// Program is a download program and how it is doing.
type Program struct {
	ID       int64            `json:"id"`
	Name     string           `json:"name"`
	Kind     string           `json:"kind"`
	Protocol indexer.Protocol `json:"protocol"`
	Can      []string         `json:"can"`
	Status   download.Status  `json:"status"`
	Error    string           `json:"error"`
}

// DownloadsView is the downloads page.
type DownloadsView struct {
	Programs  []Program  `json:"programs"`
	Downloads []Transfer `json:"downloads"`
	Waiting   []Waiting  `json:"waiting"`
}

// Act does one thing to several downloads.
type Act struct {
	Items []TransferID `json:"items"`
	// Do is pause, resume, top, up, down, bottom, check, announce or remove.
	Do string `json:"do"`
	// The rest is for remove.
	Files  bool `json:"files"`  // delete what was downloaded as well
	Block  bool `json:"block"`  // never take these releases again
	Search bool `json:"search"` // look for others
}

// TransferID names a download in a program.
type TransferID struct {
	ClientID int64  `json:"clientId"`
	ID       string `json:"id"`
}

// Acted lists what did not work.
type Acted struct {
	Problems []string `json:"problems"`
}

// DownloadSettings are choices for downloads that are not about one program.
type DownloadSettings struct {
	// Watch is a folder where a person leaves torrents and NZB files to be
	// downloaded. Empty switches it off.
	Watch   string `json:"watch"`
	To      string `json:"to"` // a library kind, or other
	Library int64  `json:"library"`
	// Refuse lists file types that a torrent may not hold, such as exe.
	Refuse string `json:"refuse"`
	// MinAge is how many minutes a Usenet post has to be out, so that all of it
	// has arrived everywhere.
	MinAge int `json:"minAge"`
}

const downloadSettingsKey = "arr.downloads"

func (s *Service) downloadSettings(ctx context.Context) (DownloadSettings, error) {
	return settings.Get(ctx, s.db, downloadSettingsKey, DownloadSettings{To: "other", Refuse: "exe,scr,lnk,bat,cmd,com,msi,vbs,js,ps1,zipx,arj"})
}

func (s *Service) downloadRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/arr/downloads", Access: httpx.Admin, Summary: "Everything in the download programs right now", Resp: DownloadsView{}, Handle: s.handleDownloads},
		{Method: "POST", Path: "/api/arr/downloads/act", Access: httpx.Admin, Summary: "Pause, resume, move, check or remove downloads", Req: Act{}, Resp: Acted{}, Handle: s.handleAct},
		{Method: "GET", Path: "/api/arr/downloads/settings", Access: httpx.Admin, Summary: "Settings for downloads", Resp: DownloadSettings{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			c, err := s.downloadSettings(r.Context())
			if err != nil {
				return err
			}
			return httpx.JSON(w, c)
		}},
		{Method: "PUT", Path: "/api/arr/downloads/settings", Access: httpx.Admin, Summary: "Change the settings for downloads", Req: DownloadSettings{}, Resp: DownloadSettings{}, Handle: s.handleSaveDownloadSettings},
		{Method: "GET", Path: "/api/arr/downloads/{client}/{id}", Access: httpx.Admin, Summary: "The files, peers, trackers and limits of a download", Resp: download.Detail{}, Handle: s.transfer(func(w http.ResponseWriter, r *http.Request, cl download.Client, id string) error {
			d, err := cl.Detail(r.Context(), id)
			if err != nil {
				return httpx.Unavailable("%s", sentence(err))
			}
			return httpx.JSON(w, d)
		})},
		{Method: "PUT", Path: "/api/arr/downloads/{client}/{id}", Access: httpx.Admin, Summary: "Choose files, add trackers, or change the limits of a download", Req: download.Change{}, Handle: s.transfer(handleChange)},
		{Method: "PUT", Path: "/api/arr/clients/{id}/speed", Access: httpx.Admin, Summary: "Limit the speed of a download program", Req: download.Speed{}, Handle: s.handleSpeed},
		{Method: "GET", Path: "/api/arr/engine", Access: httpx.Admin, Summary: "Settings of the built-in downloader", Resp: download.EngineOptions{}, Handle: func(w http.ResponseWriter, _ *http.Request) error {
			return httpx.JSON(w, s.torrents.Options())
		}},
		{Method: "PUT", Path: "/api/arr/engine", Access: httpx.Admin, Summary: "Change the built-in downloader", Req: download.EngineOptions{}, Resp: download.EngineOptions{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			o := s.torrents.Options()
			if err := httpx.Body(w, r, &o); err != nil {
				return err
			}
			if err := o.Check(); err != nil {
				return httpx.BadRequest("%s", sentence(err))
			}
			if err := s.torrents.SetOptions(o); err != nil {
				return err
			}
			return httpx.JSON(w, s.torrents.Options())
		}},
		{Method: "POST", Path: "/api/arr/waiting/{id}/grab", Access: httpx.Admin, Summary: "Download a release that waits now", Handle: s.handleGrabWaiting},
	}
}

// tag remembers what a download is for.
func (s *Service) tag(ctx context.Context, q db.Querier, client int64, id string, library int64, private bool, label string) error {
	_, err := q.ExecContext(ctx, `INSERT INTO arr_downloads (client_id, download_id, library_id, private, label, at) VALUES (?, lower(?), nullif(?, 0), ?, ?, ?)
		ON CONFLICT DO UPDATE SET library_id = excluded.library_id, private = excluded.private, label = excluded.label, at = excluded.at`, client, id, library, private, label, db.Now())
	return err
}

// known is a row of arr_downloads and whether this account may see it.
type known struct {
	label string
	seen  bool
}

func key(client int64, id string) string { return fmt.Sprint(client, " ", strings.ToLower(id)) }

// labels returns what each download is for.
func (s *Service) labels(ctx context.Context) (map[string]known, error) {
	filter, args := auth.From(ctx).LibraryFilter("d.library_id")
	// A library that is gone hides nothing, unless it was for adults.
	rows, err := s.db.QueryContext(ctx, `SELECT d.client_id, d.download_id, d.label, d.library_id IS NULL AND d.private = 0 OR `+filter+` OR d.private = 0 AND NOT EXISTS (SELECT 1 FROM libraries l WHERE l.id = d.library_id) FROM arr_downloads d`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]known{}
	for rows.Next() {
		var client int64
		var id string
		var k known
		var seen sql.NullBool
		if err := rows.Scan(&client, &id, &k.label, &seen); err != nil {
			return nil, err
		}
		k.seen = seen.Bool
		out[key(client, id)] = k
	}
	return out, rows.Err()
}

// mayTouch refuses a download this account may not know about.
func (s *Service) mayTouch(ctx context.Context, client int64, id string) error {
	all, err := s.labels(ctx)
	if err != nil {
		return err
	}
	if k, ok := all[key(client, id)]; ok && !k.seen {
		return httpx.NotFound("That download is not there any more.")
	}
	return nil
}

// queue returns the queue entries this account may see, with their labels.
func (s *Service) queue(ctx context.Context, where string) ([]Grab, error) {
	list, err := s.grabs(ctx, where)
	if err != nil {
		return nil, err
	}
	titles, err := s.titles(ctx, auth.From(ctx), `t.id IN (SELECT title_id FROM arr_grabs)`)
	if err != nil {
		return nil, err
	}
	seen, err := s.labels(ctx)
	if err != nil {
		return nil, err
	}
	out := []Grab{}
	for _, g := range list {
		k, ok := seen[key(g.ClientID, g.DownloadID)]
		if ok && !k.seen {
			continue
		}
		g.Label, g.Kind = g.Release.Name, g.Release.To
		if g.TitleID != 0 {
			i := slices.IndexFunc(titles, func(t Title) bool { return t.ID == g.TitleID })
			if i < 0 {
				continue
			}
			all, err := s.unitsBare(ctx, s.db, g.TitleID)
			if err != nil {
				return nil, err
			}
			g.Label, g.Kind = titles[i].Label(pickUnits(all, g.Units)), titles[i].Kind
		}
		out = append(out, g)
	}
	return out, nil
}

// waiting returns the releases that wait and that this account may see.
func (s *Service) waiting(ctx context.Context) ([]Waiting, error) {
	titles, err := s.titles(ctx, auth.From(ctx), `t.id IN (SELECT title_id FROM arr_pending)`)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, title_id, units, release, until FROM arr_pending ORDER BY until`)
	if err != nil {
		return nil, err
	}
	out, units := []Waiting{}, []string{}
	for rows.Next() {
		var x Waiting
		var u, rel string
		if err := rows.Scan(&x.ID, &x.TitleID, &u, &rel, &x.Until); err != nil {
			rows.Close()
			return nil, err
		}
		if x.Release, err = decode[Pick](rel); err != nil {
			rows.Close()
			return nil, err
		}
		if slices.ContainsFunc(titles, func(t Title) bool { return t.ID == x.TitleID }) {
			out, units = append(out, x), append(units, u)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range out {
		ids, err := decode[[]int64](units[i])
		if err != nil {
			return nil, err
		}
		all, err := s.unitsBare(ctx, s.db, out[i].TitleID)
		if err != nil {
			return nil, err
		}
		t := titles[slices.IndexFunc(titles, func(t Title) bool { return t.ID == out[i].TitleID })]
		out[i].Label = t.Label(pickUnits(all, ids))
	}
	return out, nil
}

// patience is how long the downloads page waits for one program.
const patience = 8 * time.Second

func (s *Service) handleDownloads(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	progs, err := clients.list(ctx, s.db)
	if err != nil {
		return err
	}
	out := DownloadsView{Programs: []Program{}, Downloads: []Transfer{}}
	queue, err := s.queue(ctx, `1`)
	if err != nil {
		return err
	}
	seen, err := s.labels(ctx)
	if err != nil {
		return err
	}
	if out.Waiting, err = s.waiting(ctx); err != nil {
		return err
	}
	busy := map[int64]bool{}
	for _, g := range queue {
		busy[g.ClientID] = true
	}
	progs = slices.DeleteFunc(progs, func(c download.Config) bool { return !c.Enabled && !busy[c.ID] })
	lists := make([][]download.Download, len(progs))
	out.Programs = make([]Program, len(progs))
	var wg sync.WaitGroup
	for i, c := range progs {
		wg.Go(func() {
			p := Program{ID: c.ID, Name: c.Name, Kind: c.Kind, Protocol: c.Protocol, Can: []string{}}
			ctx, stop := context.WithTimeout(ctx, patience)
			defer stop()
			cl, err := s.open(c)
			if err == nil {
				p.Can = cl.Can()
				if lists[i], err = cl.List(ctx); err == nil {
					p.Status, err = cl.Status(ctx)
				}
			}
			if err != nil {
				p.Error = sentence(err)
			}
			out.Programs[i] = p
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	for i, c := range progs {
		for _, d := range lists[i] {
			t := Transfer{Download: d, ClientID: c.ID, Label: d.Name}
			t.Path = c.Local(d.Path)
			if k, ok := seen[key(c.ID, d.ID)]; ok {
				if !k.seen {
					continue
				}
				if k.label != "" {
					t.Label = k.label
				}
			}
			if j := slices.IndexFunc(queue, func(g Grab) bool { return g.ClientID == c.ID && strings.EqualFold(g.DownloadID, d.ID) }); j >= 0 {
				g := queue[j]
				t.Grab, t.Label = &g, g.Label
				queue = slices.Delete(queue, j, j+1)
				if d.Name == "" || strings.EqualFold(d.Name, d.ID) {
					t.Name = g.Release.Name
				}
			}
			out.Downloads = append(out.Downloads, t)
		}
	}
	// What the program does not show, such as one that can't be reached.
	for _, g := range queue {
		if g.State == stateImported {
			continue
		}
		state := download.State(g.State)
		if g.State == stateImporting || g.State == stateAttention {
			state = download.Completed
		}
		out.Downloads = append(out.Downloads, Transfer{ClientID: g.ClientID, Label: g.Label, Grab: &g, Download: download.Download{ID: g.DownloadID, Name: g.Release.Name, State: state, Size: g.Size, Left: g.Remaining, ETA: g.ETA, Path: g.Path, Message: g.Message, AddedAt: g.AddedAt}})
	}
	return httpx.JSON(w, out)
}

// program opens a download program by id.
func (s *Service) program(ctx context.Context, id int64) (download.Config, download.Client, error) {
	c, err := clients.get(ctx, s.db, id)
	if err != nil {
		return c, nil, missing(err, "download program")
	}
	cl, err := s.open(c)
	return c, cl, err
}

func (s *Service) transfer(f func(w http.ResponseWriter, r *http.Request, cl download.Client, id string) error) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		n, err := httpx.ID(r, "client")
		if err != nil {
			return err
		}
		id := r.PathValue("id")
		if err := s.mayTouch(r.Context(), n, id); err != nil {
			return err
		}
		_, cl, err := s.program(r.Context(), n)
		if err != nil {
			return err
		}
		return f(w, r, cl, id)
	}
}

func handleChange(w http.ResponseWriter, r *http.Request, cl download.Client, id string) error {
	var c download.Change
	if err := httpx.Body(w, r, &c); err != nil {
		return err
	}
	for i, t := range c.Trackers {
		c.Trackers[i] = strings.TrimSpace(t)
		u, err := url.Parse(c.Trackers[i])
		if err != nil || u.Host == "" || !slices.Contains([]string{"http", "https", "udp", "ws", "wss"}, u.Scheme) {
			return httpx.BadRequest("A tracker is an address such as udp://tracker.example.org:1337/announce.")
		}
	}
	for _, p := range c.Files {
		if p < download.Skip || p > download.High {
			return httpx.BadRequest("Choose skip, normal or first for a file.")
		}
	}
	if o := c.Options; o != nil && (o.Down < 0 || o.Up < 0 || o.Ratio < 0 || o.Hours < 0) {
		return httpx.BadRequest("A limit can't be below 0.")
	}
	if err := cl.Change(r.Context(), id, c); err != nil {
		return httpx.Unavailable("%s", sentence(err))
	}
	return httpx.NoContent(w)
}

func (s *Service) handleSpeed(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var v download.Speed
	if err := httpx.Body(w, r, &v); err != nil {
		return err
	}
	if v.Down < 0 || v.Up < 0 {
		return httpx.BadRequest("A speed limit can't be below 0. Use 0 for no limit.")
	}
	_, cl, err := s.program(r.Context(), id)
	if err != nil {
		return err
	}
	if err := cl.SetSpeed(r.Context(), v); err != nil {
		return httpx.Unavailable("%s", sentence(err))
	}
	return httpx.NoContent(w)
}

func (s *Service) handleAct(w http.ResponseWriter, r *http.Request) error {
	var in Act
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	var do func(cl download.Client, id string) error
	switch in.Do {
	case "pause", "resume":
		do = func(cl download.Client, id string) error { return cl.Pause(ctx, id, in.Do == "pause") }
	case "top", "up", "down", "bottom":
		do = func(cl download.Client, id string) error { return cl.Order(ctx, id, in.Do) }
		if in.Do == "top" || in.Do == "down" { // so that they keep their order
			slices.Reverse(in.Items)
		}
	case "check":
		do = func(cl download.Client, id string) error { return cl.Check(ctx, id) }
	case "announce":
		do = func(cl download.Client, id string) error { return cl.Announce(ctx, id) }
	case "remove":
		do = func(cl download.Client, id string) error { return cl.Remove(ctx, id, in.Files) }
	default:
		return httpx.BadRequest("Choose what to do with the downloads.")
	}
	all, err := s.labels(ctx)
	if err != nil {
		return err
	}
	out := Acted{Problems: []string{}}
	open := map[int64]download.Client{}
	names := map[int64]string{}
	for _, x := range in.Items {
		if k, ok := all[key(x.ClientID, x.ID)]; ok && !k.seen {
			return httpx.NotFound("That download is not there any more.")
		}
		cl, ok := open[x.ClientID]
		if !ok {
			c, got, err := s.program(ctx, x.ClientID)
			if err != nil {
				return err
			}
			cl, open[x.ClientID], names[x.ClientID] = got, got, c.Name
		}
		err := do(cl, x.ID)
		if err != nil {
			if p := names[x.ClientID] + ": " + sentence(err); !slices.Contains(out.Problems, p) {
				out.Problems = append(out.Problems, p)
			}
		}
		if in.Do != "remove" || err != nil && !errors.Is(err, download.ErrFilesStay) {
			continue
		}
		grabs, err := s.grabs(ctx, `g.client_id = ? AND lower(g.download_id) = lower(?)`, x.ClientID, x.ID)
		if err != nil {
			return err
		}
		for _, g := range grabs {
			if g.State == stateImported {
				if err := s.forget(ctx, g); err != nil {
					return err
				}
			} else if err := s.removeGrab(ctx, g.ID, RemoveInput{Keep: true, Block: in.Block, Search: in.Search}); err != nil {
				return err
			}
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_downloads WHERE client_id = ? AND download_id = lower(?)`, x.ClientID, x.ID); err != nil {
			return err
		}
	}
	s.changed("arr.queue")
	s.wake()
	return httpx.JSON(w, out)
}

// handleGrabWaiting takes a release that a delay holds back.
func (s *Service) handleGrabWaiting(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx := r.Context()
	var title int64
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT title_id, json_extract(release, '$.result') FROM arr_pending WHERE id = ?`, id).Scan(&title, &raw); err != nil {
		return missing(err, "release")
	}
	l, err := s.titles(ctx, auth.From(ctx), `t.id = ?`, title)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return httpx.NotFound("That release was not found.")
	}
	res, err := decode[indexer.Result](raw)
	if err != nil {
		return err
	}
	c, err := s.judgeOne(ctx, l[0], res)
	if err != nil {
		return err
	}
	if _, err := s.grab(ctx, l[0], c, true); err != nil {
		var known *httpx.Error
		if errors.As(err, &known) {
			return err
		}
		return httpx.Unavailable("%s", sentence(err))
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_pending WHERE id = ?`, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// judgeOne judges one release for a person who already chose it.
func (s *Service) judgeOne(ctx context.Context, t Title, res indexer.Result) (*Candidate, error) {
	e, err := s.env(ctx)
	if err != nil {
		return nil, err
	}
	rd, err := s.round(ctx, e, t)
	if err != nil {
		return nil, err
	}
	rd.manual = true
	return rd.judge(res), nil
}

func (s *Service) handleSaveDownloadSettings(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c, err := s.downloadSettings(ctx)
	if err != nil {
		return err
	}
	if err := httpx.Body(w, r, &c); err != nil {
		return err
	}
	if c.Watch = strings.TrimSpace(c.Watch); c.Watch != "" {
		if fi, err := os.Stat(c.Watch); err != nil || !fi.IsDir() || !filepath.IsAbs(c.Watch) {
			return httpx.BadRequest("Give the whole path of a folder that exists.")
		}
		if c.To != "other" {
			if _, ok := kindOf(c.To); !ok {
				return httpx.BadRequest("Choose what the downloads from the folder are.")
			}
			if c.Library, _, err = s.target(ctx, auth.From(ctx), c.To, c.Library, ""); err != nil {
				return err
			}
		}
	}
	if c.MinAge < 0 {
		return httpx.BadRequest("The age can't be below 0 minutes.")
	}
	if err := settings.Set(ctx, s.db, downloadSettingsKey, c); err != nil {
		return err
	}
	return httpx.JSON(w, c)
}

// refuses returns a file in a torrent that has no place in a library, or "".
func (c DownloadSettings) refuses(f indexer.File) string {
	no := strings.FieldsFunc(strings.ToLower(c.Refuse), func(r rune) bool { return strings.ContainsRune(" ,.;", r) })
	for _, name := range f.Names() {
		if slices.Contains(no, strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")) {
			return name
		}
	}
	return ""
}

// watchFolder downloads what a person left in the folder for it. What was taken
// gets a name that ends in .added, and what does not work in .failed.
func (s *Service) watchFolder(ctx context.Context) error {
	c, err := s.downloadSettings(ctx)
	if err != nil || c.Watch == "" {
		return err
	}
	entries, err := os.ReadDir(c.Watch)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("the folder for torrents and NZB files is gone", "folder", c.Watch)
			return nil
		}
		return err
	}
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if e.IsDir() || ext != ".torrent" && ext != ".nzb" && ext != ".magnet" {
			continue
		}
		full := filepath.Join(c.Watch, e.Name())
		fi, err := e.Info()
		if err != nil || time.Since(fi.ModTime()) < settle || fi.Size() > 16<<20 {
			continue // still being written
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		in := PasteInput{Name: e.Name(), File: raw, Category: c.To, Library: c.Library}
		if ext == ".magnet" {
			in.File, in.Link = nil, strings.TrimSpace(string(raw))
		}
		end := ".added"
		if err := s.paste(ctx, everyone, in); err != nil {
			end = ".failed"
			s.log.Warn("could not download a file from the folder", "file", e.Name(), "error", err)
		}
		if err := os.Rename(full, full+end); err != nil {
			return err // or it would be added again and again
		}
	}
	return nil
}
