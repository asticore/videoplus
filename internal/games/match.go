package games

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/settings"
)

const configKey = "games.config"

type options struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	NoThumbnails bool   `json:"noThumbnails"`
}

func (s *service) config(ctx context.Context) (options, error) {
	return settings.Get(ctx, s.db, configKey, options{})
}

type matchPayload struct {
	LibraryID int64 `json:"libraryId"`
}

func (s *service) queue(ctx context.Context, lib int64) error {
	return s.jobs.Add(ctx, "games.match", strconv.FormatInt(lib, 10), matchPayload{lib})
}

func (s *service) queueAll(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM libraries WHERE kind = 'games'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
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
	return rows.Err()
}

type pending struct {
	id    int64
	title string
	extra extra
	ref   string // its id on IGDB, when it was found before
}

func (s *service) runMatch(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p matchPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	c, err := s.config(ctx)
	if err != nil {
		return err
	}
	if c.ClientID == "" && c.NoThumbnails {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.title, i.extra, coalesce((SELECT e.value FROM item_external_ids e WHERE e.item_id = i.id AND e.source = 'igdb'), '') FROM items i LEFT JOIN games_state g ON g.item_id = i.id
		WHERE i.library_id = ? AND i.type = 'game' AND i.available = 1 AND g.item_id IS NULL ORDER BY i.id`, p.LibraryID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var todo []pending
	for rows.Next() {
		var g pending
		var x string
		if err := rows.Scan(&g.id, &g.title, &x, &g.ref); err != nil {
			return err
		}
		if json.Unmarshal([]byte(x), &g.extra) == nil {
			todo = append(todo, g)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for n, g := range todo {
		report(float64(n)/float64(len(todo)), g.title)
		status := "unmatched"
		if c.ClientID != "" {
			var found []igdbGame
			var err error
			if _, bad := strconv.ParseInt(g.ref, 10, 64); bad == nil {
				found, err = s.igdb(ctx, c, igdbFields+` where id = `+g.ref+`;`)
			} else {
				found, err = s.search(ctx, c, g.extra.Platform, g.title)
			}
			if err != nil {
				return err
			}
			for _, f := range found {
				if g.ref != "" || normal(f.Name) == normal(g.title) {
					if err := s.apply(ctx, g.id, f); err != nil {
						return err
					}
					status = "matched"
					break
				}
			}
		}
		if pl, ok := byID(g.extra.Platform); ok && !c.NoThumbnails && pl.libretro != "" {
			name := strings.Map(func(r rune) rune {
				if strings.ContainsRune(`&*/:<>?\|"`+"`", r) {
					return '_'
				}
				return r
			}, g.extra.File)
			address := s.thumbs + "/" + url.PathEscape(pl.libretro) + "/Named_Boxarts/" + url.PathEscape(name) + ".png"
			if err := s.picture(ctx, g.id, "poster", address, false); err != nil {
				return err
			}
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO games_state (item_id, status, checked_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, g.id, status, db.Now()); err != nil {
			return err
		}
	}
	if len(todo) > 0 {
		s.hub.Publish(events.Event{Type: "games.matched", Audience: events.Everyone, Data: map[string]int64{"libraryId": p.LibraryID}})
	}
	return ctx.Err()
}

func normal(t string) string {
	t = strings.ReplaceAll(strings.ToLower(t), "&", "and")
	t = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, t)
	return strings.TrimPrefix(t, "the")
}

type igdbGame struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Summary   string `json:"summary"`
	Date      int64  `json:"first_release_date"`
	Platforms []int  `json:"platforms"`
	Cover     struct {
		Image string `json:"image_id"`
	} `json:"cover"`
	Artworks []struct {
		Image string `json:"image_id"`
	} `json:"artworks"`
	Genres []struct {
		Name string `json:"name"`
	} `json:"genres"`
}

const igdbFields = `fields name,summary,first_release_date,platforms,cover.image_id,artworks.image_id,genres.name;`

var errKey = errors.New("IGDB did not accept the client ID and secret")

func (s *service) igdbAccess(ctx context.Context, c options) (string, error) {
	s.token.Lock()
	defer s.token.Unlock()
	key := c.ClientID + "\x00" + c.ClientSecret
	if s.igdbKeyUsed == key && time.Now().Before(s.igdbExpires) {
		return s.igdbToken, nil
	}
	form := url.Values{"client_id": {c.ClientID}, "client_secret": {c.ClientSecret}, "grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, "POST", s.igdbAuth, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var out struct {
		Token   string `json:"access_token"`
		Expires int64  `json:"expires_in"`
	}
	if err := s.ask(req, &out); err != nil {
		return "", err
	}
	s.igdbToken, s.igdbKeyUsed, s.igdbExpires = out.Token, key, time.Now().Add(time.Duration(out.Expires)*time.Second-time.Minute)
	return out.Token, nil
}

// ask sends a request and reads a JSON answer. Errors never carry the address,
// which can hold a key.
func (s *service) ask(req *http.Request, out any) error {
	res, err := s.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("could not reach %s: %w", req.URL.Host, err)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusBadRequest:
		return errKey
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("%s answered %d", req.URL.Host, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(out)
}

// igdb sends one query. IGDB allows four a second.
func (s *service) igdb(ctx context.Context, c options, query string) ([]igdbGame, error) {
	token, err := s.igdbAccess(ctx, c)
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(260 * time.Millisecond):
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.igdbAPI+"/games", strings.NewReader(query))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Client-ID", c.ClientID)
	req.Header.Set("Authorization", "Bearer "+token)
	var out []igdbGame
	return out, s.ask(req, &out)
}

func (s *service) search(ctx context.Context, c options, platformID, text string) ([]igdbGame, error) {
	p, _ := byID(platformID)
	text = strings.NewReplacer(`"`, " ", `\`, " ", " - ", ": ").Replace(text)
	q := `search "` + text + `"; ` + igdbFields + ` limit 10;`
	if p.igdb > 0 {
		q += ` where platforms = (` + strconv.Itoa(p.igdb) + `);`
	}
	return s.igdb(ctx, c, q)
}

func (s *service) apply(ctx context.Context, item int64, g igdbGame) error {
	released, year := "", 0
	if g.Date != 0 {
		t := time.Unix(g.Date, 0).UTC()
		released, year = t.Format(time.DateOnly), t.Year()
	}
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE items SET title = ?, sort_title = ?, overview = ?, released = ?, year = ? WHERE id = ?`,
			g.Name, library.SortTitle(g.Name), g.Summary, released, year, item); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM item_tags WHERE item_id = ? AND kind = 'genre'`, item); err != nil {
			return err
		}
		for _, genre := range g.Genres {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO item_tags (item_id, kind, value) VALUES (?, 'genre', ?)`, item, genre.Name); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO item_external_ids (item_id, source, value) VALUES (?, 'igdb', ?)
			ON CONFLICT DO UPDATE SET value = excluded.value`, item, strconv.FormatInt(g.ID, 10))
		return err
	})
	if err != nil {
		return err
	}
	if g.Cover.Image != "" {
		if err := s.picture(ctx, item, "poster", s.igdbImages+"/t_cover_big_2x/"+url.PathEscape(g.Cover.Image)+".jpg", true); err != nil {
			return err
		}
	}
	if len(g.Artworks) > 0 {
		return s.picture(ctx, item, "backdrop", s.igdbImages+"/t_1080p/"+url.PathEscape(g.Artworks[0].Image)+".jpg", true)
	}
	return nil
}

// picture saves a picture and makes it the item's. A picture next to the files
// always wins, and replace says whether to overwrite one downloaded earlier. A
// picture that cannot be fetched is skipped.
func (s *service) picture(ctx context.Context, item int64, kind, address string, replace bool) error {
	var root string
	err := s.db.QueryRowContext(ctx, `SELECT root FROM item_images WHERE item_id = ? AND kind = ?`, item, kind).Scan(&root)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case root != s.images || !replace:
		return nil
	}
	name := fmt.Sprintf("%d-%s%s", item, kind, filepath.Ext(address))
	if err := s.save(ctx, address, filepath.Join(s.images, name)); err != nil {
		s.log.Debug("no picture", "item", item, "error", err)
		return ctx.Err()
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO item_images (item_id, kind, node_id, root, rel) VALUES (?, ?, 1, ?, ?)
		ON CONFLICT DO UPDATE SET rel = excluded.rel`, item, kind, s.images, name)
	return err
}

func (s *service) save(ctx context.Context, address, to string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "image/") {
		return fmt.Errorf("no picture at %s (%d)", address, res.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(to), "part-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, io.LimitReader(res.Body, 20<<20))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), to)
}

// again looks games up anew. forget also drops what they were matched with.
func (s *service) again(ctx context.Context, ids []int64, forget bool) error {
	libs := map[int64]bool{}
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, id := range ids {
			var lib int64
			if err := tx.QueryRowContext(ctx, `SELECT library_id FROM items WHERE id = ?`, id).Scan(&lib); err != nil {
				return err
			}
			libs[lib] = true
			if _, err := tx.ExecContext(ctx, `DELETE FROM games_state WHERE item_id = ?`, id); err != nil {
				return err
			}
			if forget {
				if _, err := tx.ExecContext(ctx, `DELETE FROM item_external_ids WHERE item_id = ? AND source = 'igdb'`, id); err != nil {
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

// platformName is SQL for the name of a game's platform.
func platformName() string {
	sql := "CASE json_extract(i.extra, '$.platform')"
	for _, p := range platforms {
		sql += " WHEN '" + p.id + "' THEN '" + strings.ReplaceAll(p.name, "'", "''") + "'"
	}
	return sql + " END"
}
