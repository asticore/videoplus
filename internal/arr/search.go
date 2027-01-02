package arr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

var indexers = document[indexer.Config]{kind: "indexer", id: func(c *indexer.Config) *int64 { return &c.ID }, check: func(ctx context.Context, s *Service, c *indexer.Config) error {
	c.Name, c.URL = strings.TrimSpace(c.Name), strings.TrimSpace(c.URL)
	if c.Name == "" {
		return httpx.BadRequest("Give the source a name.")
	}
	if c.Protocol != indexer.Torrent && c.Protocol != indexer.Usenet {
		return httpx.BadRequest("Choose torrents (Torznab) or Usenet (Newznab).")
	}
	if !strings.Contains(c.URL, "://") {
		c.URL = "http://" + c.URL
	}
	if c.Priority == 0 {
		c.Priority = 25
	}
	switch c.Kind {
	case indexer.Torznab, indexer.Feed:
	case indexer.Archive:
		c.Protocol, c.RSS = indexer.Torrent, false
	default:
		return httpx.BadRequest("Choose what kind of source this is.")
	}
	if _, err := url.ParseQuery(strings.TrimLeft(c.Extra, "?&")); err != nil {
		return httpx.BadRequest("Write the additional parameters as name=value&name=value.")
	}
	if c.PackRatio < 0 || c.PackHours < 0 || c.SeedRatio < 0 || c.SeedHours < 0 {
		return httpx.BadRequest("A sharing goal can't be below 0.")
	}
	if c.Proxy != "" && c.Proxy != secretMask {
		if _, err := fetch.Client(c.Proxy, time.Second); err != nil {
			return httpx.BadRequest("%s", sentence(err))
		}
	}
	return nil
}}

// backoff is how long a failing source is left alone.
var backoff = []time.Duration{0, time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

type indexerState struct {
	caps     indexer.Caps
	capsAt   int64
	failures int
	until    int64
	err      string
	newest   string
}

func (s *Service) indexerState(ctx context.Context, id int64) (indexerState, error) {
	var st indexerState
	var caps string
	err := s.db.QueryRowContext(ctx, `SELECT caps, caps_at, failures, until, error, newest FROM arr_indexer_state WHERE indexer_id = ?`, id).Scan(&caps, &st.capsAt, &st.failures, &st.until, &st.err, &st.newest)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err == nil && caps != "" {
		err = json.Unmarshal([]byte(caps), &st.caps)
	}
	return st, err
}

// ask runs one request to a source, keeping its limits and its health.
func (s *Service) ask(ctx context.Context, c indexer.Config, action string, f func(indexer.Caps) (int, error)) error {
	st, err := s.indexerState(ctx, c.ID)
	if err != nil {
		return err
	}
	now := db.Now()
	if st.until > now {
		return fmt.Errorf("it is left alone for %s after an error: %s", minutes(time.Duration(st.until-now)*time.Millisecond), st.err)
	}
	limit, count := c.QueryLimit, `action <> 'grab'`
	if action == "grab" {
		limit, count = c.GrabLimit, `action = 'grab'`
	}
	if limit > 0 {
		var used int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_indexer_log WHERE indexer_id = ? AND at > ? AND `+count, c.ID, now-86_400_000).Scan(&used); err != nil {
			return err
		}
		if used >= limit {
			return errors.New("its daily limit is used up")
		}
	}
	started := time.Now()
	n := 0
	var bad error
	if (st.capsAt < now-7*86_400_000 || len(st.caps.Modes) == 0) && action != "grab" {
		if st.caps, bad = c.Capabilities(ctx); bad == nil {
			st.capsAt = now
			if _, err := s.db.ExecContext(ctx, `INSERT INTO arr_indexer_state (indexer_id, caps, caps_at) VALUES (?,?,?) ON CONFLICT DO UPDATE SET caps = excluded.caps, caps_at = excluded.caps_at`, c.ID, toJSON(st.caps), now); err != nil {
				return err
			}
		}
	}
	if bad == nil {
		n, bad = f(st.caps)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO arr_indexer_log (indexer_id, at, action, ok, ms, results) VALUES (?,?,?,?,?,?)`, c.ID, now, action, bad == nil, time.Since(started).Milliseconds(), n); err != nil {
		return err
	}
	if bad == nil {
		if st.failures > 0 {
			_, err = s.db.ExecContext(ctx, `UPDATE arr_indexer_state SET failures = 0, until = 0, error = '' WHERE indexer_id = ?`, c.ID)
		}
		return err
	}
	if action == "grab" && fetch.Status(bad) == http.StatusNotFound {
		return bad // the release is gone, which says nothing about the source
	}
	st.failures++
	wait := backoff[min(st.failures, len(backoff)-1)]
	var status *fetch.StatusError
	if errors.Is(bad, indexer.ErrLimit) {
		wait = max(wait, time.Hour)
	}
	if errors.As(bad, &status) && status.RetryAfter > 0 {
		wait = max(wait, status.RetryAfter)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO arr_indexer_state (indexer_id, failures, until, error) VALUES (?,?,?,?)
		ON CONFLICT DO UPDATE SET failures = excluded.failures, until = excluded.until, error = excluded.error`, c.ID, st.failures, now+wait.Milliseconds(), sentence(bad))
	if err == nil && st.failures == 3 {
		s.tell(Notice{Event: "health", Title: "A source has a problem", Text: c.Name + ": " + sentence(bad)})
	}
	return errors.Join(bad, err)
}

// SourceError says why a source gave no results.
type SourceError struct {
	Indexer string `json:"indexer"`
	Error   string `json:"error"`
}

// find asks every suitable source and returns what they offer, without repeats.
func (s *Service) find(ctx context.Context, list []indexer.Config, action string, queries []indexer.Query) ([]indexer.Result, []SourceError) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	seen := map[string]bool{}
	out, bad := []indexer.Result{}, []SourceError{}
	for _, c := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, q := range queries {
				err := s.ask(ctx, c, action, func(caps indexer.Caps) (int, error) {
					got, err := c.Find(ctx, caps, q)
					mu.Lock()
					defer mu.Unlock()
					for _, r := range got {
						if id := identity(r); !seen[id] {
							seen[id] = true
							out = append(out, r)
						}
					}
					return len(got), err
				})
				if err != nil {
					mu.Lock()
					bad = append(bad, SourceError{c.Name, sentence(err)})
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	return out, bad
}

// Results is the answer to a search a person started.
type Results struct {
	Releases []*Candidate  `json:"releases"`
	Problems []SourceError `json:"problems"`
}

// Search looks for releases for some units of a title, or all of them, and
// judges every one. manual is for a person who will choose, and asked for units
// a person named, which are looked for even when they are not followed.
func (s *Service) Search(ctx context.Context, t Title, ids []int64, manual, asked bool) (Results, error) {
	e, err := s.env(ctx)
	if err != nil {
		return Results{}, err
	}
	r, err := s.round(ctx, e, t)
	if err != nil {
		return Results{}, err
	}
	r.manual, r.asked = manual, asked
	want := pickUnits(r.units, ids)
	if !manual {
		want = slices.DeleteFunc(slices.Clone(want), func(u Unit) bool { return !r.wants(u) })
		if len(want) == 0 {
			return Results{Releases: []*Candidate{}, Problems: []SourceError{}}, nil
		}
	}
	var use []indexer.Config
	for _, c := range r.indexers {
		st, err := s.indexerState(ctx, c.ID)
		if err != nil {
			return Results{}, err
		}
		if c.Enabled && (c.Search || manual) && tagged(c.Tags, t.Tags) && c.Serves(r.kind.ID, r.kind.Categories, st.caps) {
			use = append(use, c)
		}
	}
	if len(use) == 0 {
		return Results{}, httpx.BadRequest("None of your sources has %s. Add one under Settings, Sources.", strings.ToLower(r.kind.Name))
	}
	queries := r.kind.Queries(t, want)
	for i := range queries {
		queries[i].Categories = r.kind.Categories
	}
	found, bad := s.find(ctx, use, "search", queries)
	if ctx.Err() != nil {
		return Results{}, ctx.Err()
	}
	out := Results{Releases: make([]*Candidate, 0, len(found)), Problems: bad}
	for _, x := range found {
		c := r.judge(x)
		if manual && len(ids) > 0 && len(c.Units) > 0 && !slices.ContainsFunc(c.Units, func(u int64) bool { return slices.Contains(ids, u) }) {
			continue // another episode, from a source that searches loosely
		}
		out.Releases = append(out.Releases, c)
	}
	r.sort(out.Releases)
	for _, u := range want {
		if _, err := s.db.ExecContext(ctx, `UPDATE arr_units SET searched_at = ? WHERE id = ?`, db.Now(), u.ID); err != nil {
			return out, err
		}
	}
	return out, nil
}

// wants reports whether a unit should be looked for without being asked.
func (r *round) wants(u Unit) bool {
	if !r.asked && (!r.title.Monitored || !u.Monitored) {
		return false
	}
	if !r.BeforeOut && !r.asked && (u.Released == "" || u.Released > r.now.Format(time.DateOnly)) {
		return false
	}
	return u.File == nil || !r.profile.done(*u.File)
}

// searchAndGrab is the automatic search. It returns how many it took.
func (s *Service) searchAndGrab(ctx context.Context, t Title, ids []int64, asked bool) (int, error) {
	res, err := s.Search(ctx, t, ids, false, asked)
	if err != nil {
		return 0, err
	}
	n, err := s.take(ctx, t, res.Releases)
	if err != nil {
		return n, err
	}
	if n == 0 && len(res.Releases) == 0 && len(res.Problems) > 0 {
		return 0, fmt.Errorf("%s: %s", res.Problems[0].Indexer, res.Problems[0].Error)
	}
	return n, nil
}

// take downloads the best releases, and puts those that have to wait aside.
func (s *Service) take(ctx context.Context, t Title, list []*Candidate) (int, error) {
	// A search and the feed check can run together and choose the same release.
	s.taking.Lock()
	defer s.taking.Unlock()
	n := 0
	done := map[int64]bool{}
	var last error
	// Go on to the next best when one cannot be fetched.
	for tries := 0; tries < 5; tries++ {
		left := slices.DeleteFunc(slices.Clone(list), func(c *Candidate) bool {
			return slices.ContainsFunc(c.Units, func(u int64) bool { return done[u] })
		})
		failed := false
		for _, c := range choose(left) {
			taken, err := s.takenSince(ctx, c)
			if err != nil {
				return n, err
			}
			if taken {
				for _, u := range c.Units {
					done[u] = true
				}
				continue
			}
			if c.waiting {
				err = s.hold(ctx, c)
			} else if _, err = s.grab(ctx, t, c, false); err == nil {
				n++
			}
			if err != nil {
				last = err
				failed = true
				c.Accepted, c.waiting = false, false
				s.log.Warn("could not download a release", "release", c.Title, "error", err)
				continue
			}
			for _, u := range c.Units {
				done[u] = true
			}
		}
		if !failed || ctx.Err() != nil {
			break
		}
	}
	if n == 0 && last != nil {
		return 0, last
	}
	return n, nil
}

// takenSince reports whether something for the same units was sent to a
// download program after c was judged.
func (s *Service) takenSince(ctx context.Context, c *Candidate) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_grabs WHERE title_id = ?1 AND state <> 'failed' AND added_at >= ?2
		AND EXISTS (SELECT 1 FROM json_each(units) a JOIN json_each(?3) b ON a.value = b.value)`, c.TitleID, c.judged, toJSON(c.Units)).Scan(&n)
	return n > 0, err
}

// hold remembers a release until its delay is over.
func (s *Service) hold(ctx context.Context, c *Candidate) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_pending WHERE title_id = ? AND json_extract(release, '$.hash') = ?`, c.TitleID, identity(c.Result)).Scan(&n); err != nil || n > 0 {
		return err
	}
	e, err := s.env(ctx)
	if err != nil {
		return err
	}
	t, err := s.Title(ctx, c.TitleID)
	if err != nil {
		return err
	}
	r := round{env: e, profile: e.profile(t), delay: e.delay(t), now: time.Now()}
	data := struct {
		Pick
		Result indexer.Result `json:"result"`
	}{c.pick(false), c.Result}
	_, err = s.db.ExecContext(ctx, `INSERT INTO arr_pending (title_id, units, release, until, added_at) VALUES (?,?,?,?,?)`,
		c.TitleID, toJSON(c.Units), toJSON(data), time.Now().Add(r.wait(c)).UnixMilli(), db.Now())
	return err
}

// releasePending takes the releases whose delay is over, or a better one that came.
func (s *Service) releasePending(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT title_id, json_extract(release, '$.result') FROM arr_pending WHERE title_id IN (SELECT title_id FROM arr_pending WHERE until <= ?)`, db.Now())
	if err != nil {
		return err
	}
	byTitle := map[int64][]indexer.Result{}
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		r, err := decode[indexer.Result](raw)
		if err != nil {
			rows.Close()
			return err
		}
		byTitle[id] = append(byTitle[id], r)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for id, list := range byTitle {
		t, err := s.Title(ctx, id)
		if err != nil {
			return err
		}
		e, err := s.env(ctx)
		if err != nil {
			return err
		}
		r, err := s.round(ctx, e, t)
		if err != nil {
			return err
		}
		r.delay = Delay{Prefer: r.delay.Prefer} // one is due, so the best of them goes now
		var cands []*Candidate
		for _, x := range list {
			cands = append(cands, r.judge(x))
		}
		r.sort(cands)
		if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_pending WHERE title_id = ?`, id); err != nil {
			return err
		}
		if _, err := s.take(ctx, t, cands); err != nil {
			s.log.Warn("could not take a delayed release", "title", t.Title, "error", err)
		}
	}
	return nil
}

// rss reads the newest releases of every source and takes what is wanted.
func (s *Service) rss(ctx context.Context) error {
	list, err := indexers.list(ctx, s.db)
	if err != nil {
		return err
	}
	titles, err := s.titles(ctx, everyone, `t.monitored = 1`)
	if err != nil || len(titles) == 0 {
		return err
	}
	byKey, byID := map[string][]int{}, map[string]int{}
	var cats []int
	for i, t := range titles {
		for _, n := range append([]string{t.Title, t.Original, fmt.Sprint(t.Title, " ", t.Year)}, t.Aliases...) {
			if k := release.Key(n); k != "" && !slices.Contains(byKey[k], i) {
				byKey[k] = append(byKey[k], i)
			}
		}
		for src, id := range t.IDs {
			byID[t.Kind+src+strings.TrimPrefix(id, "tt")] = i
		}
		k, ok := kindOf(t.Kind)
		if ok && !slices.Contains(cats, k.Categories[0]) {
			cats = append(cats, k.Categories...)
		}
	}
	found := map[int][]indexer.Result{}
	for _, c := range list {
		if !c.Enabled || !c.RSS {
			continue
		}
		st, err := s.indexerState(ctx, c.ID)
		if err != nil {
			return err
		}
		newest := ""
		err = s.ask(ctx, c, "rss", func(caps indexer.Caps) (int, error) {
			total := 0
			for page := range 5 { // further back only until the last known release
				got, err := c.Find(ctx, caps, indexer.Query{Kind: "search", Categories: cats, Offset: page * 100})
				if err != nil {
					return total, err
				}
				total += len(got)
				old := len(got) == 0 || st.newest == ""
				for _, r := range got {
					if newest == "" {
						newest = r.GUID
					}
					if r.GUID == st.newest {
						old = true
						break
					}
					hits := map[int]bool{}
					for _, k := range kinds {
						for src, id := range r.IDs {
							if i, ok := byID[k.ID+src+strings.TrimPrefix(id, "tt")]; ok {
								hits[i] = true
							}
						}
						p := k.Parse(r.Title)
						for _, n := range append([]string{p.Title}, p.Titles...) {
							for _, i := range byKey[release.Key(n)] {
								if titles[i].Kind == k.ID {
									hits[i] = true
								}
							}
						}
					}
					for i := range hits {
						if k, _ := kindOf(titles[i].Kind); c.Serves(k.ID, k.Categories, caps) {
							found[i] = append(found[i], r)
						}
					}
				}
				if old {
					break
				}
			}
			return total, nil
		})
		if err != nil {
			s.log.Warn("could not check a source for new releases", "source", c.Name, "error", err)
			continue
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE arr_indexer_state SET newest = ? WHERE indexer_id = ?`, newest, c.ID); err != nil {
			return err
		}
	}
	if len(found) == 0 {
		return nil
	}
	e, err := s.env(ctx)
	if err != nil {
		return err
	}
	for i, results := range found {
		r, err := s.round(ctx, e, titles[i])
		if err != nil {
			return err
		}
		var cands []*Candidate
		for _, x := range results {
			cands = append(cands, r.judge(x))
		}
		r.sort(cands)
		if _, err := s.take(ctx, titles[i], cands); err != nil {
			s.log.Warn("could not download a new release", "title", titles[i].Title, "error", err)
		}
	}
	return nil
}
