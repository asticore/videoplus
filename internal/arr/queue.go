package arr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
)

var clients = document[download.Config]{kind: "client", id: func(c *download.Config) *int64 { return &c.ID }, check: func(_ context.Context, _ *Service, c *download.Config) error {
	i := slices.IndexFunc(download.Kinds, func(k download.Kind) bool { return k.ID == c.Kind })
	if i < 0 {
		return httpx.BadRequest("Choose which download program this is.")
	}
	c.Protocol = download.Kinds[i].Protocol
	if c.Name = strings.TrimSpace(c.Name); c.Name == "" {
		c.Name = download.Kinds[i].Name
	}
	if c.Folder = strings.TrimSpace(c.Folder); c.Folder != "" && !filepath.IsAbs(c.Folder) {
		return httpx.BadRequest("Give the whole path of the download folder.")
	}
	c.Category = strings.TrimSpace(c.Category)
	if c.Category == "" && !strings.HasPrefix(c.Kind, "downloadstation") {
		c.Category = "videoplus"
	}
	if c.Priority == 0 {
		c.Priority = 1
	}
	c.Paths = slices.DeleteFunc(c.Paths, func(p download.PathMap) bool { return p.From == "" || p.To == "" })
	if _, err := download.Open(*c); err != nil && c.Kind != download.Builtin {
		return httpx.BadRequest("%s", sentence(err))
	}
	return nil
}, used: func(ctx context.Context, s *Service, id int64) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_grabs WHERE client_id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return httpx.Conflict("%d downloads still use this program. Switch it off, or remove them from the queue first.", n)
	}
	return nil
}}

// Grab is one download in the queue.
type Grab struct {
	ID         int64   `json:"id"`
	TitleID    int64   `json:"titleId"` // 0 when the title was removed
	Units      []int64 `json:"units"`
	ClientID   int64   `json:"clientId"`
	DownloadID string  `json:"downloadId"`
	Release    Pick    `json:"release"`
	// State is a download.State, or importing, imported, or attention when a
	// person has to look at it.
	State     string `json:"state"`
	Message   string `json:"message"`
	Size      int64  `json:"size"`
	Remaining int64  `json:"remaining"`
	ETA       int64  `json:"eta"` // seconds
	Path      string `json:"path"`
	AddedAt   int64  `json:"addedAt"`
	ChangedAt int64  `json:"changedAt"`
	Strikes   int    `json:"strikes"`

	Label  string `json:"label"`
	Kind   string `json:"kind"`
	Client string `json:"client"`
}

const (
	stateImporting = "importing"
	stateImported  = "imported"
	stateAttention = "attention"
)

func (s *Service) grabs(ctx context.Context, where string, args ...any) ([]Grab, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT g.id, coalesce(g.title_id, 0), g.units, g.client_id, g.download_id, g.release, g.state, g.message, g.size, g.remaining, g.eta, g.path, g.added_at, g.changed_at, g.strikes,
		coalesce(json_extract(c.data, '$.name'), '') FROM arr_grabs g LEFT JOIN arr_config c ON c.id = g.client_id WHERE `+where+` ORDER BY g.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grab{}
	for rows.Next() {
		var g Grab
		var units, rel string
		if err := rows.Scan(&g.ID, &g.TitleID, &units, &g.ClientID, &g.DownloadID, &rel, &g.State, &g.Message, &g.Size, &g.Remaining, &g.ETA, &g.Path, &g.AddedAt, &g.ChangedAt, &g.Strikes, &g.Client); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(units), &g.Units), json.Unmarshal([]byte(rel), &g.Release)); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Service) grabByID(ctx context.Context, id int64) (Grab, error) {
	list, err := s.grabs(ctx, `g.id = ?`, id)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return Grab{}, err
	}
	return list[0], nil
}

// open returns the program behind a configuration.
func (s *Service) open(c download.Config) (download.Client, error) {
	if c.Kind == download.Builtin {
		return s.torrents.Client(c), nil
	}
	return download.Open(c)
}

// addBuiltin sets up the built-in downloader, once, so that a new install can
// download without another program. Removing it is remembered.
func (s *Service) addBuiltin(ctx context.Context) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_config WHERE type = 'builtin-added'`).Scan(&n); err != nil || n > 0 {
		return err
	}
	have, err := clients.list(ctx, s.db)
	if err != nil {
		return err
	}
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if len(have) == 0 {
			// Ordered last, so a program the owner adds is used first.
			c := download.Config{Name: "Built into Video Plus", Kind: download.Builtin, Protocol: indexer.Torrent, Category: "videoplus", Priority: 50, Enabled: true, RemoveDone: true, RemoveBad: true}
			if err := clients.save(ctx, tx, &c); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO arr_config (type, data) VALUES ('builtin-added', '{}')`)
		return err
	})
}

// client opens the best enabled program for a protocol, or the one with an id
// that a source asks for.
func (s *Service) client(ctx context.Context, p indexer.Protocol, tags []string, want int64) (download.Config, download.Client, error) {
	list, err := clients.list(ctx, s.db)
	if err != nil {
		return download.Config{}, nil, err
	}
	best := -1
	for i, c := range list {
		if c.Enabled && c.Protocol == p && c.ID == want {
			best = i
			break
		}
		if c.Enabled && c.Protocol == p && tagged(c.Tags, tags) && (best < 0 || c.Priority < list[best].Priority) {
			best = i
		}
	}
	if best < 0 {
		return download.Config{}, nil, httpx.BadRequest("Add a program that downloads %ss first, under Settings, Downloads.", p)
	}
	cl, err := s.open(list[best])
	return list[best], cl, err
}

// grab sends a release to a download program.
func (s *Service) grab(ctx context.Context, t Title, c *Candidate, manual bool) (Grab, error) {
	var g Grab
	source, err := indexers.get(ctx, s.db, c.IndexerID)
	if err != nil {
		return g, missing(err, "source")
	}
	conf, cl, err := s.client(ctx, c.Protocol, t.Tags, source.ClientID)
	if err != nil {
		return g, err
	}
	var file indexer.File
	if err := s.ask(ctx, source, "grab", func(indexer.Caps) (n int, err error) {
		file, err = source.Fetch(ctx, c.Link)
		return 1, err
	}); err != nil {
		return g, fmt.Errorf("could not get it from %s: %w", source.Name, err)
	}
	add := download.Add{Name: c.Title, File: file, SeedRatio: source.SeedRatio, SeedHours: source.SeedHours, Top: manual, Paused: conf.Paused}
	if len(c.Units) > 1 {
		if source.PackRatio > 0 {
			add.SeedRatio = source.PackRatio
		}
		if source.PackHours > 0 {
			add.SeedHours = source.PackHours
		}
	}
	add.SeedRatio = max(add.SeedRatio, c.MinRatio)
	add.SeedHours = max(add.SeedHours, (c.MinSeedTime+3599)/3600)
	pick := c.pick(manual)
	if c.Protocol == indexer.Torrent {
		if add.Hash, err = file.Hash(); err != nil {
			return g, fmt.Errorf("the source sent a torrent that can't be read: %w", err)
		}
		if !manual {
			var why string
			err := s.db.QueryRowContext(ctx, `SELECT reason FROM arr_blocklist WHERE hash = ?`, add.Hash).Scan(&why)
			if err == nil {
				return g, fmt.Errorf("it is on the blocklist: %s", why)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return g, err
			}
		}
		pick.Hash = add.Hash
		if t.Kind != "games" { // whose files are programs
			own, err := s.downloadSettings(ctx)
			if err != nil {
				return g, err
			}
			if bad := own.refuses(file); bad != "" {
				why := fmt.Sprintf("it holds %s, a kind of file you refuse", filepath.Base(bad))
				if !manual { // or it would be found again each time
					if err := s.block(ctx, t.ID, pick, sentenceText(why)); err != nil {
						return g, err
					}
				}
				return g, errors.New(why)
			}
		}
	}
	id, err := cl.Add(ctx, add)
	if err != nil {
		return g, fmt.Errorf("%s did not take the download: %w", conf.Name, err)
	}
	now := db.Now()
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO arr_grabs (title_id, units, client_id, download_id, release, state, size, remaining, added_at, changed_at) VALUES (?,?,?,?,?,?,?,?,?,?) RETURNING id`,
			t.ID, toJSON(c.Units), conf.ID, id, toJSON(pick), download.Queued, c.Size, c.Size, now, now).Scan(&g.ID); err != nil {
			return err
		}
		if err := s.tag(ctx, tx, conf.ID, id, t.LibraryID, private(t.Kind), c.Label); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM arr_pending WHERE title_id = ?1 AND EXISTS (SELECT 1 FROM json_each(units) a JOIN json_each(?2) b ON a.value = b.value)`, t.ID, toJSON(c.Units)); err != nil {
			return err
		}
		units := make([]Unit, 0, len(c.Units))
		all, err := s.unitsBare(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		if len(c.Units) > 0 {
			units = pickUnits(all, c.Units)
		}
		return s.note(ctx, tx, "grabbed", t, units, c.Title, map[string]any{"indexer": c.Indexer, "client": conf.Name, "quality": pick.Quality, "score": pick.Score, "formats": pick.Formats, "size": c.Size, "protocol": c.Protocol, "infoUrl": c.InfoURL, "group": pick.Group, "downloadId": id, "hash": pick.Hash})
	})
	if err != nil {
		return g, err
	}
	s.changed("arr.queue")
	s.tell(Notice{Event: "grabbed", Title: "Downloading " + c.Label, Text: c.Title + " from " + c.Indexer, Poster: t.Poster, Private: private(t.Kind)})
	s.wake()
	return s.grabByID(ctx, g.ID)
}

// unitsBare reads units without files, for use inside a transaction.
func (s *Service) unitsBare(ctx context.Context, q db.Querier, title int64) ([]Unit, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, title_id, season, number, absolute, title, released, runtime, extra, monitored, file_id FROM arr_units WHERE title_id = ? ORDER BY season, number`, title)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Unit{}
	for rows.Next() {
		var u Unit
		var extra string
		if err := rows.Scan(&u.ID, &u.TitleID, &u.Season, &u.Number, &u.Absolute, &u.Title, &u.Released, &u.Runtime, &extra, &u.Monitored, &u.FileID); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(extra), &u.Extra); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Service) changed(kind string) {
	s.hub.Publish(events.Event{Type: kind, Data: map[string]any{}, Audience: events.Admins})
}

// poll reads the state of every download. It reports whether any are left.
func (s *Service) poll(ctx context.Context) (bool, error) {
	list, err := s.grabs(ctx, `g.state <> 'failed'`)
	if err != nil || len(list) == 0 {
		return false, err
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return true, err
	}
	byClient := map[int64][]Grab{}
	for _, g := range list {
		byClient[g.ClientID] = append(byClient[g.ClientID], g)
	}
	changed := false
	for id, mine := range byClient {
		c, err := clients.get(ctx, s.db, id)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_grabs WHERE client_id = ?`, id); err != nil {
				return true, err
			}
			continue
		}
		if err != nil {
			return true, err
		}
		cl, err := s.open(c)
		if err != nil {
			return true, err
		}
		have, err := cl.List(ctx)
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		s.clientHealth(c, err)
		if err != nil {
			continue
		}
		for _, g := range mine {
			i := slices.IndexFunc(have, func(d download.Download) bool { return strings.EqualFold(d.ID, g.DownloadID) })
			var d *download.Download
			if i >= 0 {
				d = &have[i]
			}
			ch, err := s.follow(ctx, conf, c, cl, g, d)
			if err != nil {
				s.log.Error("could not update a download", "release", g.Release.Name, "error", err)
			}
			changed = changed || ch
		}
	}
	if changed {
		s.changed("arr.queue")
	}
	return true, nil
}

// follow brings one queue entry up to date with its download, d, which is nil
// when the program no longer has it.
func (s *Service) follow(ctx context.Context, conf Settings, c download.Config, cl download.Client, g Grab, d *download.Download) (bool, error) {
	now := db.Now()
	if g.Release.To != "" {
		return s.followPasted(ctx, c, g, d)
	}
	if d == nil {
		if g.State == stateImporting {
			return false, nil
		}
		if g.State == stateImported {
			return true, s.forget(ctx, g)
		}
		if g.Strikes < 6 { // it can take a moment to show up
			_, err := s.db.ExecContext(ctx, `UPDATE arr_grabs SET strikes = strikes + 1 WHERE id = ?`, g.ID)
			return false, err
		}
		if t, units, err := s.about(ctx, g); err != nil {
			return false, err
		} else if err := s.note(ctx, s.db, "removed", t, units, g.Release.Name, map[string]any{"reason": "It was removed in " + c.Name + "."}); err != nil {
			return false, err
		}
		return true, s.forget(ctx, g)
	}
	switch g.State {
	case stateImporting, stateAttention:
		return false, nil
	case stateImported:
		if !c.RemoveDone || d.SeedDone {
			if c.RemoveDone {
				// Off the program's list only: nothing downloaded is deleted unasked.
				if err := cl.Remove(ctx, g.DownloadID, false); err != nil {
					return false, err
				}
			}
			return true, s.forget(ctx, g)
		}
		return false, nil
	}
	if d.State == download.Completed {
		_, err := s.db.ExecContext(ctx, `UPDATE arr_grabs SET state = ?, message = '', remaining = 0, eta = 0, size = ?, path = ?, changed_at = ?, strikes = 0 WHERE id = ?`,
			stateImporting, d.Size, c.Local(d.Path), now, g.ID)
		if err != nil {
			return false, err
		}
		return true, s.jobs.Add(ctx, "arr.import", fmt.Sprint(g.ID), importPayload{Grab: g.ID})
	}
	if d.State == download.Failed {
		why := d.Message
		if why == "" {
			why = "The download failed"
		}
		return true, s.fail(ctx, g, why, true)
	}
	moved := g.ChangedAt
	if d.Left != g.Remaining || d.State == download.Paused || string(d.State) != g.State && d.State == download.Queued {
		moved = now
	}
	if conf.StalledHours > 0 && d.State != download.Paused && now-moved > int64(conf.StalledHours)*3_600_000 && c.Protocol == indexer.Torrent {
		return true, s.fail(ctx, g, fmt.Sprintf("Nothing arrived for %d hours", conf.StalledHours), true)
	}
	if string(d.State) == g.State && d.Left == g.Remaining && d.Message == g.Message && d.Size == g.Size {
		return false, nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE arr_grabs SET state = ?, message = ?, size = ?, remaining = ?, eta = ?, path = ?, changed_at = ?, strikes = 0 WHERE id = ?`,
		d.State, d.Message, d.Size, d.Left, d.ETA, c.Local(d.Path), moved, g.ID)
	return true, err
}

func (s *Service) forget(ctx context.Context, g Grab) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM arr_grabs WHERE id = ?`, g.ID)
	return err
}

// about returns the title and units of a download. Both are empty when the
// title was removed.
func (s *Service) about(ctx context.Context, g Grab) (Title, []Unit, error) {
	if g.TitleID == 0 {
		return Title{Info: Info{Title: g.Release.Name}}, nil, nil
	}
	t, err := s.Title(ctx, g.TitleID)
	if err != nil {
		return t, nil, err
	}
	all, err := s.unitsBare(ctx, s.db, t.ID)
	if err != nil || len(g.Units) == 0 {
		return t, nil, err
	}
	return t, pickUnits(all, g.Units), nil
}

// fail gives up on a download, blocks the release, and looks for another one.
func (s *Service) fail(ctx context.Context, g Grab, why string, retry bool) error {
	t, units, err := s.about(ctx, g)
	if err != nil {
		return err
	}
	if err := s.block(ctx, g.TitleID, g.Release, why); err != nil {
		return err
	}
	if err := s.note(ctx, s.db, "failed", t, units, g.Release.Name, map[string]any{"reason": sentenceText(why), "indexer": g.Release.Indexer, "client": g.Client, "quality": g.Release.Quality}); err != nil {
		return err
	}
	c, err := clients.get(ctx, s.db, g.ClientID)
	if err == nil && c.RemoveBad {
		cl, err := s.open(c)
		if err == nil {
			err = cl.Remove(ctx, g.DownloadID, false) // keeps what was downloaded
		}
		if err != nil {
			s.log.Warn("could not remove a failed download", "release", g.Release.Name, "error", err)
		}
	}
	if err := s.forget(ctx, g); err != nil {
		return err
	}
	s.changed("arr.queue")
	s.tell(Notice{Event: "failed", Title: "Download failed: " + t.Label(units), Text: g.Release.Name + ". " + sentenceText(why), Poster: t.Poster, Private: private(t.Kind)})
	conf, err := s.Settings(ctx)
	if err != nil || !retry || !conf.Retry || t.ID == 0 {
		return err
	}
	return s.QueueSearch(ctx, t.ID, g.Units)
}

func (s *Service) block(ctx context.Context, title int64, p Pick, why string) error {
	var id any
	if title != 0 {
		id = title
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO arr_blocklist (title_id, name, hash, indexer, reason, at) VALUES (?,?,?,?,?,?)`, id, p.Name, p.Hash, p.Indexer, why, db.Now())
	return err
}

type searchPayload struct {
	Title int64   `json:"title"`
	Units []int64 `json:"units"`
	Asked bool    `json:"asked"` // also when they are not followed
}

// QueueSearch looks for units in the background. No units means all wanted ones.
func (s *Service) QueueSearch(ctx context.Context, title int64, units []int64) error {
	return s.jobs.Add(ctx, "arr.search", fmt.Sprint(title, units), searchPayload{title, units, false})
}

// queueAsked looks for units a person named, followed or not.
func (s *Service) queueAsked(ctx context.Context, title int64, units []int64) error {
	return s.jobs.Add(ctx, "arr.search", fmt.Sprint(title, units, " asked"), searchPayload{title, units, len(units) > 0})
}

func (s *Service) runSearch(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p searchPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	t, err := s.Title(ctx, p.Title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	name := t.Title
	if private(t.Kind) { // admins who are not allowed see the job list
		name = "a title"
	}
	report(0, "Searching for "+name)
	n, err := s.searchAndGrab(ctx, t, p.Units, p.Asked)
	if err != nil {
		return err
	}
	report(1, fmt.Sprintf("%s: %d downloads started", name, n))
	return nil
}

func (s *Service) clientHealth(c download.Config, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.clientDown, c.ID)
		return
	}
	d := s.clientDown[c.ID]
	d.count++
	d.err = sentence(err)
	if d.count == 1 {
		d.since = time.Now()
	}
	s.clientDown[c.ID] = d
	if d.count == 10 {
		go s.tell(Notice{Event: "health", Title: c.Name + " can't be reached", Text: d.err})
	}
}

type down struct {
	count int
	since time.Time
	err   string
}
