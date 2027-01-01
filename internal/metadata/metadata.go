// Package metadata fills in movies and TV shows. Without any key it uses TVmaze
// for shows and Wikidata with Wikipedia for movies. With a key, TMDB and TheTVDB
// are asked first. Details and pictures already next to a file (NFO, poster.jpg)
// win over all of them.
package metadata

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/arr/meta"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/settings"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module looks titles up online.
var Module = module.Module{
	ID:          "metadata",
	Name:        "Movie and show details",
	Description: "Get titles, descriptions and pictures from TVmaze, Wikipedia, TMDB and TheTVDB.",
	Default:     true,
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

const configKey = "metadata.config"

type options struct {
	TMDBKey  string `json:"tmdbKey"`
	TVDBKey  string `json:"tvdbKey"`
	TVDBPin  string `json:"tvdbPin"`
	TVFirst  string `json:"tvFirst"` // which to ask first about shows
	Language string `json:"language"`
	// NoFolders stops pictures and details being copied next to the media.
	NoFolders bool `json:"noFolders"`
	// OMDbKey is free and adds Rotten Tomatoes and IMDb scores.
	OMDbKey string `json:"omdbKey"`
}

type service struct {
	db     *sql.DB
	log    *slog.Logger
	hub    *events.Hub
	jobs   *jobs.Queue
	lib    *library.Service
	client *http.Client
	images string // folder for downloaded pictures

	tmdbAPI, tmdbImages, tvdbAPI string
	omdbAPI                      string

	scores                               sync.Map // IMDb id or title to scored
	tvmazeAPI, wikidataAPI, wikipediaAPI string
}

func newService(d module.Deps) (*service, error) {
	images, err := filepath.Abs(filepath.Join(d.Config.DataDir, "metadata", "images"))
	if err != nil {
		return nil, err
	}
	s := &service{db: d.DB, log: d.Log, hub: d.Hub, jobs: d.Jobs, lib: d.Library, images: images,
		client:    &http.Client{Timeout: 30 * time.Second, Transport: &polite{next: map[string]time.Time{}}},
		tvmazeAPI: "https://api.tvmaze.com", wikidataAPI: "https://www.wikidata.org/w/api.php", wikipediaAPI: "https://{lang}.wikipedia.org/api/rest_v1",
		tmdbAPI: "https://api.themoviedb.org/3", tmdbImages: "https://image.tmdb.org/t/p", tvdbAPI: "https://api4.thetvdb.com/v4",
		omdbAPI: "https://www.omdbapi.com/"}
	// The keyless services would answer any test that scans a library, and write
	// pictures beside its files. Tests of this package set their own addresses.
	if testing.Testing() {
		s.tvmazeAPI, s.wikidataAPI, s.wikipediaAPI = "http://127.0.0.1:1", "http://127.0.0.1:1", "http://127.0.0.1:1"
	}
	return s, nil
}

func initModule(d module.Deps) (module.Parts, error) {
	s, err := newService(d)
	if err != nil {
		return module.Parts{}, err
	}
	for _, kind := range []string{"movies", "tv", "anime"} {
		d.Library.OnRefresh(kind, s.again)
	}
	return module.Parts{
		Jobs:   map[string]jobs.Handler{"metadata.match": {MaxAttempts: 8, Run: s.runMatch}},
		Routes: s.routes(),
		Run:    s.run,
	}, nil
}

func (s *service) config(ctx context.Context) (options, error) {
	c, err := settings.Get(ctx, s.db, configKey, options{})
	if c.Language == "" {
		c.Language = "en-US"
	}
	// TheTVDB is the better source for shows, so it is asked first once it has
	// a key, unless someone chose otherwise.
	if c.TVFirst == "" {
		c.TVFirst = "tmdb"
		if c.TVDBKey != "" {
			c.TVFirst = "tvdb"
		}
	}
	return c, err
}

// providers lists the sources to ask, best first: those with a key, then the
// one that needs none.
func (s *service) providers(c options, tv bool) []provider {
	var out []provider
	if c.TMDBKey != "" {
		out = append(out, &tmdb{client: s.client, base: s.tmdbAPI, images: s.tmdbImages, key: c.TMDBKey, lang: c.Language})
	}
	if c.TVDBKey != "" {
		t := &tvdb{client: s.client, base: s.tvdbAPI, key: c.TVDBKey, pin: c.TVDBPin, lang: c.Language, region: region(c.Language)}
		if tv && c.TVFirst == "tvdb" {
			out = append([]provider{t}, out...)
		} else {
			out = append(out, t)
		}
	}
	if tv {
		return append(out, &tvmaze{meta.TVmaze{Base: s.tvmazeAPI, Client: s.client}})
	}
	return append(out, &wikidata{client: s.client, api: s.wikidataAPI, wiki: s.wikipediaAPI, lang: language(c.Language), region: region(c.Language)})
}

// run looks up new titles after each scan.
func (s *service) run(ctx context.Context) error {
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	// A restored or moved data folder keeps its pictures.
	if _, err := s.db.ExecContext(ctx, `UPDATE item_images SET root = ?1 WHERE node_id = 1 AND root <> ?1 AND root LIKE ?2`,
		s.images, "%"+filepath.Join("metadata", "images")); err != nil {
		return err
	}
	if !settings.GetBackground(ctx, s.db).Auto {
		// lookups follow each scan that is asked for
	} else if err := s.queueAll(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("could not queue lookups", "error", err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-ch:
			data, ok := e.Data.(map[string]int64)
			if !ok || e.Type != "library.scanned" {
				continue
			}
			if err := s.queue(ctx, data["libraryId"]); err != nil && ctx.Err() == nil {
				s.log.Error("could not queue lookups", "error", err)
			}
		}
	}
}

type matchPayload struct {
	LibraryID int64 `json:"libraryId"`
	Skip      int   `json:"skip,omitempty"` // titles that failed earlier in this run
}

func (s *service) queue(ctx context.Context, lib int64) error {
	return s.jobs.Add(ctx, "metadata.match", jsonString(lib), matchPayload{LibraryID: lib})
}

// again looks titles up anew. An episode or season counts as its show. forget
// also drops what they were matched with.
func (s *service) again(ctx context.Context, ids []int64, forget bool) error {
	libs := map[int64]bool{}
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, id := range ids {
			var top, lib int64
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(g.id, p.id, i.id), i.library_id FROM items i LEFT JOIN items p ON p.id = i.parent_id LEFT JOIN items g ON g.id = p.parent_id WHERE i.id = ?`, id).Scan(&top, &lib); err != nil {
				return err
			}
			libs[lib] = true
			queries := []string{`UPDATE metadata_state SET checked_at = 0 WHERE item_id = ?`}
			if forget {
				const family = `(SELECT ?1 UNION ALL SELECT id FROM items WHERE parent_id = ?1 UNION ALL SELECT e.id FROM items s JOIN items e ON e.parent_id = s.id WHERE s.parent_id = ?1)`
				queries = []string{`DELETE FROM metadata_state WHERE item_id IN ` + family, `DELETE FROM item_external_ids WHERE item_id IN ` + family}
			}
			for _, q := range queries {
				if _, err := tx.ExecContext(ctx, q, top); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for lib := range libs {
		if err := s.queue(ctx, lib); err != nil {
			return err
		}
	}
	return nil
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (s *service) queueAll(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM libraries WHERE kind IN ('movies','tv')`)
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
		if err := s.queue(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) setState(ctx context.Context, item int64, status, prov, ref string, own bool) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO metadata_state (item_id, status, provider, ref, own_text, checked_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET status = excluded.status, provider = excluded.provider, ref = excluded.ref, own_text = excluded.own_text, checked_at = excluded.checked_at`,
		item, status, prov, ref, own, db.Now())
	return err
}

// download saves a picture and makes it the item's, unless the item has one of
// its own next to the files. A picture that cannot be fetched is skipped.
func (s *service) download(ctx context.Context, item int64, kind, address string) error {
	if address == "" {
		return nil
	}
	var root string
	err := s.db.QueryRowContext(ctx, `SELECT root FROM item_images WHERE item_id = ? AND kind = ?`, item, kind).Scan(&root)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	name := jsonString(item) + "-" + kind + ".jpg"
	if err == nil && root != s.images {
		// The user's own picture wins. A copy of ours does not count as one.
		var rel string
		if err := s.db.QueryRowContext(ctx, `SELECT rel FROM item_images WHERE item_id = ? AND kind = ? AND node_id = 1`, item, kind).Scan(&rel); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if !ourPicture(filepath.Join(root, filepath.FromSlash(rel)), filepath.Join(s.images, name)) {
			return nil
		}
	}
	if err := s.save(ctx, address, filepath.Join(s.images, name)); err != nil {
		if errors.Is(err, errBusy) {
			return err // so the title is tried again
		}
		if ctx.Err() == nil {
			s.log.Warn("could not get a picture", "item", item, "error", err)
		}
		return nil
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO item_images (item_id, kind, node_id, root, rel) VALUES (?, ?, 1, ?, ?)
		ON CONFLICT DO UPDATE SET node_id = 1, root = excluded.root, rel = excluded.rel`, item, kind, s.images, name)
	return err
}
