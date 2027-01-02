// Package arr finds, downloads, renames and sorts media, the way Sonarr, Radarr
// and Prowlarr do.
//
// One engine serves every kind of media. This package registers movies and TV.
// Another package adds a kind by calling RegisterKind from an init function
// with a Kind that says how names are read, where details come from, and what
// to ask an indexer. Queue, history, profiles, naming, the recycle bin and the
// web pages then work for it without more code. The kind's ID has to be the ID
// of a library kind.
package arr

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module is the Servarr part of Video Plus.
var Module = module.Module{
	ID:          "arr",
	Name:        "Find and download",
	Description: "Follow movies and shows, download them, and sort them into your library.",
	Migrations:  sub(),
	Init:        initModule,
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

// Service is the engine.
type Service struct {
	db    *sql.DB
	log   *slog.Logger
	hub   *events.Hub
	jobs  *jobs.Queue
	lib   *library.Service
	media *media.Tools
	auth  *auth.Service
	data  string // our data folder
	http  *http.Client

	services

	torrents *download.Engine // the built-in downloader

	kick chan struct{} // look at the queue now

	adopting sync.Mutex     // two at once would count files twice
	adding   sync.Mutex     // two at once would follow one title twice
	taking   sync.Mutex     // two at once would download a release twice
	notices  sync.WaitGroup // being sent

	mu         sync.Mutex
	life       context.Context // ends when the server or this feature stops
	clientDown map[int64]down
	searches   map[string]*Candidate // what a person was shown, by id
	searchAge  []string
	plans      map[string]*SortPlan
	guide      *guide
	subs       subsLogin
	moves      map[string]*move
	watched    map[string]*watched
}

// services are the web services used. Tests point them elsewhere.
type services struct {
	tmdbAPI, tvmazeAPI, telegramAPI, pushoverAPI, traktAPI, anilistAPI, malAPI, guides, subtitlesAPI, plexAPI string
}

var online = services{"https://api.themoviedb.org/3", "https://api.tvmaze.com", "https://api.telegram.org", "https://api.pushover.net",
	"https://api.trakt.tv", "https://graphql.anilist.co", "https://api.myanimelist.net/v2", "https://codeload.github.com/TRaSH-Guides/Guides/tar.gz/refs/heads/master",
	"https://api.opensubtitles.com/api/v1", "https://plex.tv/api/v2"}

// Shorter in tests.
var pollEvery, settle = 20 * time.Second, 3 * time.Second

func newService(d module.Deps) *Service {
	return &Service{db: d.DB, log: d.Log, hub: d.Hub, jobs: d.Jobs, lib: d.Library, media: d.Media, auth: d.Auth, data: d.Config.DataDir, http: &http.Client{Timeout: 30 * time.Second},
		services: online,
		torrents: download.NewEngine(filepath.Join(d.Config.DataDir, "torrents"), filepath.Join(d.Config.DataDir, "downloads"), d.Log),
		kick:     make(chan struct{}, 1), clientDown: map[int64]down{}, searches: map[string]*Candidate{}, plans: map[string]*SortPlan{}, moves: map[string]*move{}, watched: map[string]*watched{}}
}

func initModule(d module.Deps) (module.Parts, error) {
	s := newService(d)
	d.Library.OnMove(followMove)
	d.Library.Namer, d.Library.Pattern = s.names, s.pattern
	return module.Parts{
		Jobs: map[string]jobs.Handler{
			"arr.search":  {MaxAttempts: 2, Run: s.runSearch},
			"arr.import":  {MaxAttempts: 1, Run: s.runImport},
			"arr.refresh": {MaxAttempts: 2, Run: s.runRefresh},
			"arr.sort":    {MaxAttempts: 1, Run: s.runSort},
			"arr.follow":  {MaxAttempts: 1, Run: s.runFollow},
			"arr.subs":    {MaxAttempts: 1, Run: s.runSubtitles},
			"arr.move":    {MaxAttempts: 1, Run: s.runMove},
			"arr.watched": {MaxAttempts: 1, Run: s.runWatched},
		},
		Routes: s.routes(),
		Run:    s.run,
	}, nil
}

func (s *Service) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// setup makes the profiles of a new install.
func (s *Service) setup(ctx context.Context) error {
	have, err := profiles.list(ctx, s.db)
	if err != nil {
		return err
	}
	for _, k := range kinds {
		found := false
		for _, p := range have {
			found = found || p.Kind == k.ID
		}
		if found {
			continue
		}
		for _, p := range starters(k) {
			if err := checkProfile(ctx, s, &p); err != nil {
				return err
			}
			if err := profiles.save(ctx, s.db, &p); err != nil {
				return err
			}
		}
	}
	if err := s.addBuiltin(ctx); err != nil {
		return err
	}
	// What was being imported when the server stopped starts over.
	if _, err := s.db.ExecContext(ctx, `UPDATE arr_grabs SET state = 'queued' WHERE state = 'importing' AND NOT EXISTS
		(SELECT 1 FROM jobs j WHERE j.kind = 'arr.import' AND j.status IN ('queued', 'running') AND json_extract(j.payload, '$.grab') = arr_grabs.id)`); err != nil {
		return err
	}
	return nil
}

func (s *Service) run(ctx context.Context) error {
	if err := s.setup(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	s.life = ctx
	s.mu.Unlock()
	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); s.torrents.Run(ctx) }()
	go func() { defer wg.Done(); s.watchLibrary(ctx) }()
	go func() { defer wg.Done(); s.watchQueue(ctx) }()
	go func() { defer wg.Done(); s.clock(ctx) }()
	wg.Wait()
	s.notices.Wait()
	return nil
}

// try runs a step of the background work and logs what goes wrong.
func (s *Service) try(ctx context.Context, what string, f func(context.Context) error) {
	if ctx.Err() != nil {
		return
	}
	if err := f(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("could not "+what, "error", err)
	}
}

func (s *Service) watchLibrary(ctx context.Context) {
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-ch:
			switch e.Type {
			case "library.scanned":
				data, _ := e.Data.(map[string]int64)
				lib := data["libraryId"]
				s.try(ctx, "look for removed files", func(ctx context.Context) error { return s.lost(ctx, lib) })
				s.try(ctx, "match files to titles", func(ctx context.Context) error { return s.adopt(ctx, lib, 0) })
			case "library.replace":
				s.try(ctx, "replace a file", func(ctx context.Context) error { return s.replace(ctx, e.Data) })
			}
		}
	}
}

func (s *Service) watchQueue(ctx context.Context) {
	for {
		wait := 15 * time.Minute // nothing to follow
		s.try(ctx, "read the download programs", func(ctx context.Context) error {
			busy, err := s.poll(ctx)
			if busy || err != nil {
				wait = pollEvery
			}
			return err
		})
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
			select { // give the program a moment
			case <-ctx.Done():
				return
			case <-time.After(settle):
			}
		case <-time.After(wait):
		}
	}
}

// clock does what is due, once a minute.
func (s *Service) clock(ctx context.Context) {
	due := map[string]time.Time{}
	every := func(name string, d time.Duration, f func(context.Context) error) {
		last, err := s.lastRun(ctx, name)
		if err != nil || d == 0 || time.Since(last) < d || time.Now().Before(due[name]) {
			return
		}
		due[name] = time.Now().Add(min(d, 10*time.Minute)) // not at once again after an error
		s.try(ctx, name, func(ctx context.Context) error {
			if err := f(ctx); err != nil {
				return err
			}
			return s.markRun(ctx, name)
		})
	}
	for {
		conf, err := s.Settings(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Error("could not read the settings", "error", err)
		}
		if err == nil {
			every("check for new releases", time.Duration(conf.RSSMinutes)*time.Minute, s.rss)
			every("look in the folder for downloads", time.Minute, s.watchFolder)
			every("take delayed releases", time.Minute, s.releasePending)
			every("refresh titles", time.Hour, s.refreshDue)
			every("search for what is missing", 6*time.Hour, s.searchMissing)
			every("tidy up", 24*time.Hour, s.tidy)
			every("read the lists", 6*time.Hour, s.runLists)
			every("look for subtitles", time.Hour, s.queueSubtitles)
			every("clean up", 6*time.Hour, s.runCleanups)
			every("update the guides", 24*time.Hour, s.syncGuides)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

func (s *Service) lastRun(ctx context.Context, name string) (time.Time, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT coalesce((SELECT CAST(value AS INTEGER) FROM settings WHERE key = ?), 0)`, "arr.run."+name).Scan(&at)
	return time.UnixMilli(at), err
}

func (s *Service) markRun(ctx context.Context, name string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, "arr.run."+name, db.Now())
	return err
}

// searchMissing looks for a few wanted units that have waited longest. New
// releases come in by themselves, so this only fills gaps.
func (s *Service) searchMissing(ctx context.Context) error {
	list, err := indexers.list(ctx, s.db)
	if err != nil || len(list) == 0 {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id FROM arr_titles t JOIN arr_units u ON u.title_id = t.id
		WHERE t.monitored = 1 AND u.monitored = 1 AND u.file_id IS NULL AND u.released <> '' AND u.released <= date('now') AND u.searched_at < ?
		GROUP BY t.id ORDER BY min(u.searched_at) LIMIT 10`, db.Now()-7*86_400_000)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.QueueSearch(ctx, id, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) tidy(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_indexer_log WHERE at < ?`, db.Now()-90*86_400_000); err != nil {
		return err
	}
	// An import that was interrupted leaves what it unpacked behind.
	roots, err := s.targets(ctx, everyone)
	if err != nil {
		return err
	}
	for _, t := range roots {
		for _, root := range t.Roots {
			hidden := filepath.Join(root, unpackDir)
			entries, err := os.ReadDir(hidden)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if st, err := e.Info(); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
					if err := os.RemoveAll(filepath.Join(hidden, e.Name())); err != nil {
						s.log.Warn("could not remove an old unpack folder", "error", err)
					}
				}
			}
			os.Remove(hidden) // only when it is empty
		}
	}
	return nil // the recycle bin is only emptied when a person asks
}

// replace looks for another release of a file that turned out to be damaged.
func (s *Service) replace(ctx context.Context, data any) error {
	raw, err := decode[struct {
		FileID int64  `json:"fileId"`
		Reason string `json:"reason"`
	}](toJSON(data))
	if err != nil {
		return err
	}
	var id int64
	err = s.db.QueryRowContext(ctx, `SELECT a.id FROM files c JOIN arr_files a ON a.node_id = c.node_id AND a.root = c.root AND (a.rel = c.rel OR EXISTS (SELECT 1 FROM json_each(a.parts) p WHERE json_extract(p.value, '$.rel') = c.rel)) WHERE c.id = ?`, raw.FileID).Scan(&id)
	if err == sql.ErrNoRows {
		return nil // not something we follow
	}
	if err != nil {
		return err
	}
	f, err := scanFile(s.db.QueryRowContext(ctx, `SELECT `+fileColumns+` FROM arr_files f WHERE f.id = ?`, id))
	if err != nil {
		return err
	}
	return s.replaceFile(ctx, f, raw.Reason)
}

// replaceFile blocks the release a file came from and looks for another. The
// file stays until the new one is there.
func (s *Service) replaceFile(ctx context.Context, f File, why string) error {
	t, err := s.Title(ctx, f.TitleID)
	if err != nil {
		return err
	}
	if why == "" {
		why = "The file is damaged"
	}
	if f.Hash != "" || f.Scene != "" {
		if err := s.block(ctx, t.ID, Pick{Name: f.Scene, Hash: f.Hash}, why); err != nil {
			return err
		}
	}
	units, err := s.unitsBare(ctx, s.db, t.ID)
	if err != nil {
		return err
	}
	var ids []int64
	for _, u := range units {
		if u.FileID != nil && *u.FileID == f.ID {
			ids = append(ids, u.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	// A quality of Unknown lets any allowed release take its place.
	if _, err := s.db.ExecContext(ctx, `UPDATE arr_files SET quality = 'Unknown', revision = 1, hash = '' WHERE id = ?`, f.ID); err != nil {
		return err
	}
	if err := s.note(ctx, s.db, "failed", t, pickUnits(units, ids), f.Scene, map[string]any{"reason": sentenceText(why)}); err != nil {
		return err
	}
	return s.QueueSearch(ctx, t.ID, ids)
}

// followMove keeps the files and subtitles known here in step with a rename in
// the library.
func followMove(ctx context.Context, tx *sql.Tx, root, from, to string) error {
	for _, q := range []string{
		`UPDATE OR IGNORE arr_files SET rel = ?3 WHERE node_id = 1 AND root = ?1 AND rel = ?2`,
		`UPDATE arr_files SET parts = (SELECT json_group_array(json(CASE WHEN json_extract(value, '$.rel') = ?2 THEN json_set(value, '$.rel', ?3) ELSE value END)) FROM json_each(parts))
			WHERE node_id = 1 AND root = ?1 AND parts <> '[]'`,
		`UPDATE arr_subtitles SET path = ?3 WHERE path = ?2 AND file_id IN (SELECT id FROM arr_files WHERE node_id = 1 AND root = ?1)`,
	} {
		if _, err := tx.ExecContext(ctx, q, root, from, to); err != nil {
			return err
		}
	}
	return nil
}
