package metadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
)

const (
	retryAfter = 7 * 24 * time.Hour
	// TMDB does not allow its data to be kept for more than six months.
	refreshAfter = 150 * 24 * time.Hour
)

// title is a movie or show waiting to be looked up.
type title struct {
	id               int64
	tv               bool
	name             string
	year             int
	status, provider string
	ref              string
	own              bool // its text came from an NFO file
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
	list, err := s.due(ctx, p.LibraryID)
	if err != nil {
		return err
	}
	// Titles that failed are still due, so the next batch steps over them.
	list = list[min(p.Skip, len(list)):]
	more := len(list) > batch
	list = list[:min(len(list), batch)]
	skip := p.Skip
	tvProviders, movieProviders := s.providers(c, true), s.providers(c, false)
	changed := false
	var failed error // one bad title must not hold up the rest
	for i, t := range list {
		report(float64(i)/float64(len(list)), "Looking up "+t.name)
		providers := movieProviders
		if t.tv {
			providers = tvProviders
		}
		done, err := s.match(ctx, providers, t)
		if err != nil {
			failed = fmt.Errorf("%s: %w", t.name, err)
			skip++
			if errors.Is(err, errKey) || errors.Is(err, errBusy) || ctx.Err() != nil {
				more = false // the job is tried again later
				break
			}
		}
		changed = changed || done
	}
	if changed {
		s.hub.Publish(events.Event{Type: "metadata.updated", Audience: events.Everyone, Data: map[string]int64{"libraryId": p.LibraryID}})
	}
	if more {
		if err := s.jobs.Add(ctx, "metadata.match", jsonString(p.LibraryID), matchPayload{p.LibraryID, skip}); err != nil {
			return err
		}
	}
	return failed
}

// due lists movies and shows that were never looked up or need it again,
// including shows with new episodes.
func (s *service) due(ctx context.Context, lib int64) ([]title, error) {
	now := db.Now()
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.type = 'show', i.title, i.year, coalesce(m.status, ''), coalesce(m.provider, ''), coalesce(m.ref, ''), coalesce(m.own_text, 0)
		FROM items i LEFT JOIN metadata_state m ON m.item_id = i.id
		WHERE i.library_id = ?1 AND i.available = 1 AND i.type IN ('movie','show') AND (
			m.item_id IS NULL
			OR (m.status = 'unmatched' AND m.checked_at < ?2)
			OR (m.status <> 'unmatched' AND m.checked_at < ?3)
			OR (m.status <> 'unmatched' AND i.type = 'show' AND EXISTS (
				SELECT 1 FROM items sn JOIN items e ON e.parent_id = sn.id LEFT JOIN metadata_state es ON es.item_id = e.id
				WHERE sn.parent_id = i.id AND e.available = 1 AND (es.item_id IS NULL OR (es.status = 'unmatched' AND es.checked_at < ?2)))))
		ORDER BY i.sort_title`, lib, now-retryAfter.Milliseconds(), now-refreshAfter.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []title
	for rows.Next() {
		var t title
		if err := rows.Scan(&t.id, &t.tv, &t.name, &t.year, &t.status, &t.provider, &t.ref, &t.own); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *service) externalIDs(ctx context.Context, item int64) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source, value FROM item_external_ids WHERE item_id = ?`, item)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// batch is how many titles one job looks up. The free services are asked
// slowly, so a big library takes hours, and other jobs must get their turn.
const batch = 25

// identify finds a title's id: from an id in its name or NFO, else by search.
func identify(ctx context.Context, p provider, t title, ids map[string]string) (string, error) {
	if id := ids[p.name()]; validRef(p.name(), id) {
		return id, nil
	}
	if imdb := ids["imdb"]; imdb != "" {
		if id, err := p.find(ctx, t.tv, imdb); err != nil || id != "" {
			return id, err
		}
	}
	if m, ok := p.(*tvmaze); ok && t.tv && digits(ids["tvdb"]) {
		if id, err := m.lookup(ctx, "tvdb", ids["tvdb"]); err != nil || id != "" {
			return id, err
		}
	}
	found, err := p.search(ctx, t.tv, t.name, t.year)
	if err != nil {
		return "", err
	}
	if _, ok := p.(strict); ok {
		c, ok := only(found, t.tv, t.name, t.year)
		if !ok {
			return "", nil
		}
		return c.ID, nil
	}
	if c, ok := pick(found, t.name, t.year); ok {
		return c.ID, nil
	}
	if t.year == 0 {
		return "", nil
	}
	// Release years differ by one between countries.
	if found, err = p.search(ctx, t.tv, t.name, 0); err != nil {
		return "", err
	}
	c, _ := pick(found, t.name, t.year)
	return c.ID, nil
}

// validRef reports whether id looks like one of that source's ids.
func validRef(provider, id string) bool {
	if provider == "wikidata" {
		return isQID(id)
	}
	return digits(id)
}

func digits(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

func normal(t string) string {
	t = strings.ReplaceAll(t, "&", " and ")
	return strings.Join(strings.Fields(library.SortTitle(t)), "")
}

// pick takes the first result, which providers order by popularity, with the
// same name and a year no more than one out. A guess is worse than no match.
func pick(found []Candidate, name string, year int) (Candidate, bool) {
	want := normal(name)
	best, gap := Candidate{}, 2
	for _, c := range found {
		if normal(c.Title) != want && normal(c.Original) != want {
			continue
		}
		d := 0
		if year > 0 && c.Year > 0 {
			d = max(year-c.Year, c.Year-year)
		}
		if d < gap {
			best, gap = c, d
		}
	}
	return best, gap < 2
}

// match looks one title up and reports whether it was found.
func (s *service) match(ctx context.Context, providers []provider, t title) (bool, error) {
	// A title already matched stays with its provider and id.
	if t.ref != "" {
		// A movie whose key was removed keeps what it has.
		if !t.tv && !slices.ContainsFunc(providers, func(p provider) bool { return p.name() == t.provider }) {
			return false, s.setState(ctx, t.id, t.status, t.provider, t.ref, t.own)
		}
		for _, p := range providers {
			if p.name() != t.provider {
				continue
			}
			err := s.apply(ctx, p, t, t.ref, false)
			if errors.Is(err, errNotFound) {
				break // withdrawn by the provider, so search again
			}
			return err == nil, err
		}
	}
	ids, err := s.externalIDs(ctx, t.id)
	if err != nil {
		return false, err
	}
	for _, p := range providers {
		ref, err := identify(ctx, p, t, ids)
		if err == nil && ref != "" {
			err = s.apply(ctx, p, t, ref, false)
			if err == nil {
				return true, nil
			}
		}
		if err != nil && !errors.Is(err, errNotFound) {
			return false, err
		}
	}
	return false, s.setState(ctx, t.id, "unmatched", "", "", false)
}

// apply writes what the provider knows. Text from an NFO file is kept, unless
// replace is set because a person chose the match.
func (s *service) apply(ctx context.Context, p provider, t title, ref string, replace bool) error {
	d, err := p.details(ctx, t.tv, ref)
	if err != nil {
		return err
	}
	status := "matched"
	if replace || t.status == "manual" {
		status = "manual"
	}
	own := t.own && !replace
	if !replace && (t.status == "" || t.status == "unmatched") {
		if own, err = s.hasText(ctx, t.id); err != nil {
			return err
		}
	}
	// Details that came from a provider are refreshed; an NFO's are not.
	overwrite := replace || !own && (t.status == "matched" || t.status == "manual")
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if replace {
			for _, q := range []string{`DELETE FROM item_external_ids WHERE item_id = ?`, `DELETE FROM item_tags WHERE item_id = ?1 AND kind IN ('genre','studio','country')`} {
				if _, err := tx.ExecContext(ctx, q, t.id); err != nil {
					return err
				}
			}
		}
		if err := write(ctx, tx, t.id, overwrite, d.Title, d.Year, d.Released, d.Overview, d.Rating); err != nil {
			return err
		}
		if d.Original != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE items SET original_title = ?, tagline = ? WHERE id = ?`, d.Original, d.Tagline, t.id); err != nil {
				return err
			}
		}
		for source, value := range d.External {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO item_external_ids (item_id, source, value) VALUES (?, ?, ?)`, t.id, source, value); err != nil {
				return err
			}
		}
		for kind, values := range map[string][]string{"genre": d.Genres, "studio": d.Studios, "country": d.Countries} {
			var have int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM item_tags WHERE item_id = ? AND kind = ?`, t.id, kind).Scan(&have); err != nil {
				return err
			}
			if have > 0 {
				continue
			}
			for _, v := range values {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO item_tags (item_id, kind, value) VALUES (?, ?, ?)`, t.id, kind, v); err != nil {
					return err
				}
			}
		}
		return setPeople(ctx, tx, t.id, d.People)
	})
	if err != nil {
		return err
	}
	conf, err := s.config(ctx)
	if err != nil {
		return err
	}
	old := map[string][]byte{} // the pictures from the last match, if any
	for _, kind := range []string{"poster", "backdrop"} {
		if raw, err := os.ReadFile(filepath.Join(s.images, fmt.Sprintf("%d-%s.jpg", t.id, kind))); err == nil {
			old[kind] = raw
		}
	}
	if err := s.download(ctx, t.id, "poster", d.Poster); err != nil {
		return err
	}
	if err := s.download(ctx, t.id, "backdrop", d.Backdrop); err != nil {
		return err
	}
	if t.tv {
		if err := s.applyEpisodes(ctx, p, t.id, ref, replace); err != nil {
			return err
		}
	}
	if !conf.NoFolders {
		if err := s.saveToFolders(ctx, t, old); err != nil {
			return err
		}
	}
	return s.setState(ctx, t.id, status, p.name(), ref, own)
}

func (s *service) hasText(ctx context.Context, item int64) (bool, error) {
	var has bool
	err := s.db.QueryRowContext(ctx, `SELECT overview <> '' FROM items WHERE id = ?`, item).Scan(&has)
	return has, err
}

func write(ctx context.Context, tx *sql.Tx, item int64, overwrite bool, name string, year int, released, overview, rating string) error {
	// ?2 says whether to replace what is there.
	_, err := tx.ExecContext(ctx, `UPDATE items SET
		title = CASE WHEN ?3 <> '' AND (?2 OR overview = '') THEN ?3 ELSE title END,
		sort_title = CASE WHEN ?3 <> '' AND (?2 OR overview = '') THEN ?4 ELSE sort_title END,
		year = CASE WHEN ?5 > 0 AND (?2 OR year = 0) THEN ?5 ELSE year END,
		released = CASE WHEN ?6 <> '' AND (?2 OR released = '') THEN ?6 ELSE released END,
		overview = CASE WHEN ?7 <> '' AND (?2 OR overview = '') THEN ?7 ELSE overview END,
		rating = CASE WHEN ?8 <> '' AND (?2 OR rating = '') THEN ?8 ELSE rating END
		WHERE id = ?1`, item, overwrite, name, library.SortTitle(name), year, released, overview, rating)
	return err
}

func setPeople(ctx context.Context, tx *sql.Tx, item int64, people []person) error {
	if len(people) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM item_people WHERE item_id = ?`, item); err != nil {
		return err
	}
	for i, p := range people {
		if p.Name == "" {
			continue
		}
		var id int64
		// people has no index on name; this stays quick for a home library.
		err := tx.QueryRowContext(ctx, `SELECT id FROM people WHERE name = ?`, p.Name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, `INSERT INTO people (name) VALUES (?) RETURNING id`, p.Name).Scan(&id)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO item_people (item_id, person_id, role, character, position) VALUES (?, ?, ?, ?, ?)`,
			item, id, p.Role, p.Character, i); err != nil {
			return err
		}
	}
	return nil
}

type local struct {
	id, season   int64
	seasonNumber int
	number       int
	released     string
	status       string
	own          bool
}

func (s *service) applyEpisodes(ctx context.Context, p provider, showID int64, ref string, replace bool) error {
	rows, err := s.db.QueryContext(ctx, `SELECT e.id, sn.id, coalesce(e.season, 0), coalesce(e.number, 0), e.released, coalesce(m.status, ''), coalesce(m.own_text, 0)
		FROM items sn JOIN items e ON e.parent_id = sn.id LEFT JOIN metadata_state m ON m.item_id = e.id
		WHERE sn.parent_id = ? AND e.available = 1 AND e.type = 'episode'`, showID)
	if err != nil {
		return err
	}
	var have []local
	var seasons []int
	for rows.Next() {
		var l local
		if err := rows.Scan(&l.id, &l.season, &l.seasonNumber, &l.number, &l.released, &l.status, &l.own); err != nil {
			rows.Close()
			return err
		}
		have = append(have, l)
		if !slices.Contains(seasons, l.seasonNumber) {
			seasons = append(seasons, l.seasonNumber)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(have) == 0 {
		return nil
	}
	all, err := p.episodes(ctx, ref, seasons)
	if err != nil {
		return err
	}
	posters := map[int64]int{}
	for _, l := range have {
		posters[l.season] = l.seasonNumber
		i := slices.IndexFunc(all.episodes, func(e episode) bool {
			if l.seasonNumber >= 1900 && l.released != "" { // filed by air date
				return e.Released == l.released
			}
			return e.Season == l.seasonNumber && e.Number == l.number
		})
		if i < 0 {
			if err := s.setState(ctx, l.id, "unmatched", "", "", false); err != nil {
				return err
			}
			continue
		}
		e := all.episodes[i]
		own := l.own && !replace
		if !replace && l.status != "matched" {
			if own, err = s.hasText(ctx, l.id); err != nil {
				return err
			}
		}
		// Only a refresh or a person's choice replaces text already there.
		err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
			return write(ctx, tx, l.id, replace || !own && l.status == "matched", e.Title, yearOf(e.Released), e.Released, e.Overview, "")
		})
		if err != nil {
			return err
		}
		if err := s.download(ctx, l.id, "poster", e.Still); err != nil {
			return err
		}
		if err := s.setState(ctx, l.id, "matched", p.name(), "", own); err != nil {
			return err
		}
	}
	for id, n := range posters {
		if err := s.download(ctx, id, "poster", all.posters[n]); err != nil {
			return err
		}
	}
	return nil
}

// save fetches a picture into a file, replacing it in one step.
func (s *service) save(ctx context.Context, address, file string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return err
	}
	res, err := send(ctx, s.client, req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "image/") {
		return fmt.Errorf("%s did not send a picture", req.URL.Host)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(file), "download-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, io.LimitReader(res.Body, 20<<20))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}
