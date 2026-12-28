package links

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// pending is a sign-in that waits for the person to allow it on the platform.
type pending struct {
	service, code string
	until         int64
}

var errNotYet = errors.New("not allowed yet")

type account struct {
	user                    int64
	service, token, refresh string
	expires, cursor         int64
}

func (s *Service) accounts(ctx context.Context) ([]account, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, service, token, refresh, expires_at, cursor FROM links_accounts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []account
	for rows.Next() {
		var a account
		if err := rows.Scan(&a.user, &a.service, &a.token, &a.refresh, &a.expires, &a.cursor); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) connect(ctx context.Context, user int64, service, token, refresh string, expires int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO links_accounts (user_id, service, token, refresh, expires_at, cursor) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET token = excluded.token, refresh = excluded.refresh, expires_at = excluded.expires_at, error = ''`,
		user, service, token, refresh, expires, now())
	return err
}

type traktToken struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Expires int64  `json:"expires_in"` // seconds
}

// Link is what the person does to allow a sign-in.
type Link struct {
	URL  string `json:"url"`
	Code string `json:"code"` // to type there; empty for Last.fm
}

func (s *Service) start(ctx context.Context, c Settings, user int64, service string) (Link, error) {
	p := pending{service: service, until: now() + 10*time.Minute.Milliseconds()}
	var l Link
	if service == "trakt" {
		var res struct {
			Device string `json:"device_code"`
			User   string `json:"user_code"`
			URL    string `json:"verification_url"`
		}
		if _, err := call(ctx, "POST", s.Trakt+"/oauth/device/code", map[string]string{"client_id": c.TraktID}, &res); err != nil {
			return l, err
		}
		p.code, l = res.Device, Link{URL: res.URL, Code: res.User}
	} else {
		var res struct {
			Token string `json:"token"`
		}
		if err := s.fm(ctx, c, map[string]string{"method": "auth.getToken"}, &res); err != nil {
			return l, err
		}
		p.code, l = res.Token, Link{URL: "https://www.last.fm/api/auth/?" + url.Values{"api_key": {c.LastfmKey}, "token": {res.Token}}.Encode()}
	}
	s.mu.Lock()
	s.pending[user] = p
	s.mu.Unlock()
	return l, nil
}

// finish completes a sign-in, or returns errNotYet.
func (s *Service) finish(ctx context.Context, c Settings, user int64, service string) error {
	s.mu.Lock()
	p, ok := s.pending[user]
	s.mu.Unlock()
	if !ok || p.service != service || p.until < now() {
		return errors.New("the sign-in has run out; start again")
	}
	if service == "trakt" {
		var t traktToken
		status, err := call(ctx, "POST", s.Trakt+"/oauth/device/token", map[string]string{"code": p.code, "client_id": c.TraktID, "client_secret": c.TraktSecret}, &t)
		if status == 400 || status == 429 {
			return errNotYet
		}
		if err != nil {
			return err
		}
		if err := s.connect(ctx, user, service, t.Access, t.Refresh, now()+t.Expires*1000); err != nil {
			return err
		}
	} else {
		var res struct {
			Session struct {
				Key string `json:"key"`
			} `json:"session"`
		}
		if err := s.fm(ctx, c, map[string]string{"method": "auth.getSession", "token": p.code}, &res); err != nil {
			return errNotYet
		}
		if res.Session.Key == "" {
			return errNotYet
		}
		if err := s.connect(ctx, user, service, res.Session.Key, "", 0); err != nil {
			return err
		}
	}
	s.mu.Lock()
	delete(s.pending, user)
	s.mu.Unlock()
	return nil
}

// fm calls Last.fm, signed as its API asks.
func (s *Service) fm(ctx context.Context, c Settings, params map[string]string, out any) error {
	params["api_key"] = c.LastfmKey
	var sign strings.Builder
	form := url.Values{"format": {"json"}}
	for _, k := range slices.Sorted(maps.Keys(params)) {
		sign.WriteString(k + params[k])
		form.Set(k, params[k])
	}
	sum := md5.Sum([]byte(sign.String() + c.LastfmSecret))
	form.Set("api_sig", hex.EncodeToString(sum[:]))
	var res struct {
		Error   int    `json:"error"`
		Message string `json:"message"`
	}
	raw := &both{out, &res}
	if _, err := call(ctx, "POST", s.Lastfm, form, raw); err != nil {
		return err
	}
	if res.Error != 0 {
		return fmt.Errorf("Last.fm said: %s", res.Message)
	}
	return nil
}

// play is one thing a person finished.
type play struct {
	at, item                 int64
	kind, title              string
	season, number           int
	show                     int64
	artist, album, showTitle string
}

// plays lists what a person finished after the cursor, oldest first. Private
// libraries are left out.
func (s *Service) plays(ctx context.Context, user, after int64, types string) ([]play, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.updated_at, i.id, i.type, i.title, coalesce(i.season, 0), coalesce(i.number, 0),
			coalesce(up.id, 0), coalesce(up.title, ''), coalesce(nullif(json_extract(i.extra, '$.artist'), ''), up.title, ''), coalesce(par.title, '')
		FROM progress p JOIN items i ON i.id = p.item_id JOIN libraries l ON l.id = i.library_id
		LEFT JOIN items par ON par.id = i.parent_id
		LEFT JOIN items up ON up.id = par.parent_id
		WHERE p.user_id = ? AND p.updated_at > ? AND p.completed = 1 AND p.position = 0 AND l.owner_id IS NULL
			AND i.type IN (SELECT value FROM json_each(?)) ORDER BY p.updated_at LIMIT 2000`, user, after, types)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []play
	for rows.Next() {
		var p play
		if err := rows.Scan(&p.at, &p.item, &p.kind, &p.title, &p.season, &p.number, &p.show, &p.showTitle, &p.artist, &p.album); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) ids(ctx context.Context, item int64) (map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source, value FROM item_external_ids WHERE item_id = ? AND source IN ('tmdb', 'tvdb', 'imdb')`, item)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			out[k] = n
		} else {
			out[k] = v
		}
	}
	return out, rows.Err()
}

// Send passes on what each linked person finished since last time.
func (s *Service) Send(ctx context.Context) error {
	c, err := s.settings(ctx)
	if err != nil {
		return err
	}
	all, err := s.accounts(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range all {
		var last int64
		if a.service == "trakt" {
			last, err = s.sendTrakt(ctx, c, a)
		} else {
			last, err = s.sendLastfm(ctx, c, a)
		}
		why := ""
		if err != nil {
			why = err.Error()
			errs = append(errs, err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE links_accounts SET cursor = max(cursor, ?), error = ? WHERE user_id = ? AND service = ?`, last, why, a.user, a.service); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func (s *Service) sendTrakt(ctx context.Context, c Settings, a account) (int64, error) {
	plays, err := s.plays(ctx, a.user, a.cursor, `["movie","episode"]`)
	if err != nil || len(plays) == 0 {
		return 0, err
	}
	if a.expires > 0 && a.expires < now()+time.Hour.Milliseconds() {
		var t traktToken
		if _, err := call(ctx, "POST", s.Trakt+"/oauth/token", map[string]string{"refresh_token": a.refresh, "client_id": c.TraktID, "client_secret": c.TraktSecret,
			"redirect_uri": "urn:ietf:wg:oauth:2.0:oob", "grant_type": "refresh_token"}, &t); err != nil {
			return 0, err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE links_accounts SET token = ?, refresh = ?, expires_at = ? WHERE user_id = ? AND service = 'trakt'`, t.Access, t.Refresh, now()+t.Expires*1000, a.user); err != nil {
			return 0, err
		}
		a.token = t.Access
	}
	movies, shows := []map[string]any{}, []map[string]any{}
	for _, p := range plays {
		at := time.UnixMilli(p.at).UTC().Format(time.RFC3339)
		id := p.item
		if p.kind == "episode" {
			id = p.show
		}
		ids, err := s.ids(ctx, id)
		if err != nil {
			return 0, err
		}
		if len(ids) == 0 {
			continue // Trakt can't tell what it is
		}
		if p.kind == "movie" {
			movies = append(movies, map[string]any{"ids": ids, "watched_at": at})
		} else {
			shows = append(shows, map[string]any{"ids": ids, "seasons": []any{map[string]any{"number": p.season, "episodes": []any{map[string]any{"number": p.number, "watched_at": at}}}}})
		}
	}
	if len(movies)+len(shows) > 0 {
		if _, err := call(ctx, "POST", s.Trakt+"/sync/history", map[string]any{"movies": movies, "shows": shows}, nil,
			"Authorization", "Bearer "+a.token, "trakt-api-version", "2", "trakt-api-key", c.TraktID); err != nil {
			return 0, err
		}
	}
	return plays[len(plays)-1].at, nil
}

func (s *Service) sendLastfm(ctx context.Context, c Settings, a account) (int64, error) {
	plays, err := s.plays(ctx, a.user, a.cursor, `["track"]`)
	if err != nil || len(plays) == 0 {
		return 0, err
	}
	// Last.fm takes 50 at a time.
	for group := range slices.Chunk(plays, 50) {
		params := map[string]string{"method": "track.scrobble", "sk": a.token}
		n := 0
		for _, p := range group {
			if p.artist == "" {
				continue
			}
			i := "[" + strconv.Itoa(n) + "]"
			params["artist"+i], params["track"+i], params["album"+i] = p.artist, p.title, p.album
			params["timestamp"+i] = strconv.FormatInt(p.at/1000, 10)
			n++
		}
		if n > 0 {
			if err := s.fm(ctx, c, params, nil); err != nil {
				return 0, err
			}
		}
	}
	return plays[len(plays)-1].at, nil
}
