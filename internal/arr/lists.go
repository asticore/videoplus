package arr

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// List adds the titles of a list somewhere else.
type List struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Source is trakt, tmdb, imdb, plex, anilist, mal or web.
	Source string `json:"source"`
	// Address is the web address or name of the list, by source:
	// trakt: https://trakt.tv/users/me/lists/x or /users/me/watchlist
	// tmdb: list, collection or a chart such as popular
	// plex: the RSS address Plex gives for a watchlist
	// anilist and mal: the user name
	// web: any page or feed that holds IMDb, TMDB or TheTVDB ids
	Address   string   `json:"address"`
	Key       string   `json:"key" secret:"1"` // client id for trakt and mal
	CSV       string   `json:"csv"`            // an IMDb export
	Kind      string   `json:"kind"`           // movies or tv
	LibraryID int64    `json:"libraryId"`
	ProfileID int64    `json:"profileId"`
	Monitor   string   `json:"monitor"`
	Search    bool     `json:"search"`
	Tags      []string `json:"tags"`

	LastRun   int64  `json:"lastRun"`
	LastError string `json:"lastError"`
	LastCount int    `json:"lastCount"`
}

var lists = document[List]{kind: "list", id: func(l *List) *int64 { return &l.ID }, check: func(ctx context.Context, s *Service, l *List) error {
	l.Name, l.Address = strings.TrimSpace(l.Name), strings.TrimSpace(l.Address)
	if l.Name == "" {
		return httpx.BadRequest("Give the list a name.")
	}
	if _, ok := kindOf(l.Kind); !ok {
		return httpx.BadRequest("Choose movies or TV shows.")
	}
	switch l.Source {
	case "trakt", "mal":
		if l.Key == "" {
			return httpx.BadRequest("Fill in the client id. You get one by making an app on the site, for free.")
		}
	case "tmdb", "plex", "anilist", "web":
	case "imdb":
		if l.CSV == "" {
			return httpx.BadRequest("Export the list on IMDb, and choose the file here.")
		}
		if len(l.CSV) > 900_000 {
			return httpx.BadRequest("The file is too large.")
		}
		return nil
	default:
		return httpx.BadRequest("Choose where the list is.")
	}
	if l.Address == "" {
		return httpx.BadRequest("Fill in which list it is.")
	}
	return nil
}}

// entry is one title on a list.
type entry struct {
	ids   map[string]string
	title string
	year  int
}

var (
	traktList = regexp.MustCompile(`(?:trakt\.tv)?/?users/([^/?]+)/(?:lists/([^/?]+)|(watchlist|favorites|collection))`)
	tmdbList  = regexp.MustCompile(`(?:themoviedb\.org/)?(list|collection|person|company|network|keyword)/(\d+)`)
	webID     = regexp.MustCompile(`(?i)(imdb|tmdb|tvdb)(?:://|["']?\s*[:=]\s*["']?)(tt\d+|\d+)|\b(tt\d{7,10})\b|themoviedb\.org/(movie|tv)/(\d+)`)
)

func (s *Service) readList(ctx context.Context, l List) ([]entry, error) {
	movies := l.Kind == "movies"
	get := func(addr string, out any, header ...string) error {
		return fetch.JSON(ctx, s.http, "GET", addr, nil, out, header...)
	}
	switch l.Source {
	case "trakt":
		m := traktList.FindStringSubmatch(l.Address)
		if m == nil {
			return nil, errors.New("give the address of a Trakt list, such as https://trakt.tv/users/me/watchlist")
		}
		what := "shows"
		if movies {
			what = "movies"
		}
		at := s.traktAPI + "/users/" + url.PathEscape(m[1])
		if m[2] != "" {
			at += "/lists/" + url.PathEscape(m[2]) + "/items/" + what
		} else {
			at += "/" + m[3] + "/" + what
		}
		type item struct {
			Title string `json:"title"`
			Year  int    `json:"year"`
			IDs   struct {
				IMDB string `json:"imdb"`
				TMDB int    `json:"tmdb"`
				TVDB int    `json:"tvdb"`
			} `json:"ids"`
		}
		var out []entry
		for page := 1; page <= 20; page++ {
			var res []struct{ Movie, Show *item }
			if err := get(fmt.Sprintf("%s?limit=250&page=%d", at, page), &res, "trakt-api-version", "2", "trakt-api-key", l.Key); err != nil {
				return nil, fmt.Errorf("Trakt: %w", err)
			}
			for _, r := range res {
				i := r.Movie
				if !movies {
					i = r.Show
				}
				if i != nil {
					out = append(out, entry{ids: idsOf("imdb", i.IDs.IMDB, "tmdb", strconv.Itoa(i.IDs.TMDB), "tvdb", strconv.Itoa(i.IDs.TVDB)), title: i.Title, year: i.Year})
				}
			}
			if len(res) < 250 {
				break
			}
		}
		return out, nil
	case "tmdb":
		t, err := s.needTMDB(ctx)
		if err != nil {
			return nil, err
		}
		kind := "/tv"
		if movies {
			kind = "/movie"
		}
		at, q, pages := kind+"/"+url.PathEscape(strings.ToLower(strings.ReplaceAll(l.Address, " ", "_"))), url.Values{}, 2
		if m := tmdbList.FindStringSubmatch(l.Address); m != nil {
			pages = 20
			switch m[1] {
			case "list", "collection":
				at = "/" + m[1] + "/" + m[2]
			default:
				at = "/discover" + kind
				q.Set("with_"+map[string]string{"person": "people", "company": "companies", "network": "networks", "keyword": "keywords"}[m[1]], m[2])
			}
		} else if !slices.Contains([]string{"popular", "top_rated", "upcoming", "now_playing", "on_the_air", "airing_today"}, strings.TrimPrefix(at, kind+"/")) {
			return nil, errors.New("give a TMDB list address, or popular, top rated, upcoming or now playing")
		}
		var out []entry
		for page := 1; page <= pages; page++ {
			q.Set("page", strconv.Itoa(page))
			got, total, err := t.List(ctx, at, q, !movies)
			if err != nil {
				return nil, err
			}
			for _, x := range got {
				if x.TV == !movies {
					out = append(out, entry{ids: x.IDs, title: x.Title, year: x.Year})
				}
			}
			if page >= total {
				break
			}
		}
		return out, nil
	case "imdb":
		rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(l.CSV, "\ufeff"))).ReadAll()
		if err != nil || len(rows) == 0 {
			return nil, errors.New("the file is not an IMDb export")
		}
		id, typ := slices.Index(rows[0], "Const"), slices.Index(rows[0], "Title Type")
		if id < 0 {
			return nil, errors.New("the file is not an IMDb export")
		}
		var out []entry
		for _, r := range rows[1:] {
			if typ >= 0 {
				t := strings.ToLower(r[typ])
				if strings.Contains(t, "episode") || (strings.Contains(t, "series")) == movies {
					continue
				}
			}
			out = append(out, entry{ids: idsOf("imdb", r[id])})
		}
		return out, nil
	case "anilist":
		var res struct {
			Data struct {
				C struct {
					Lists []struct {
						Entries []struct {
							Media struct {
								Format string
								Title  struct{ Romaji, English string }
								Start  struct{ Year int } `json:"startDate"`
							}
						}
					}
				} `json:"MediaListCollection"`
			}
		}
		q := `query($u:String){MediaListCollection(userName:$u,type:ANIME,status_in:[CURRENT,PLANNING]){lists{entries{media{format title{romaji english} startDate{year}}}}}}`
		if err := fetch.JSON(ctx, s.http, "POST", s.anilistAPI, map[string]any{"query": q, "variables": map[string]string{"u": l.Address}}, &res); err != nil {
			return nil, fmt.Errorf("AniList: %w", err)
		}
		var out []entry
		for _, x := range res.Data.C.Lists {
			for _, e := range x.Entries {
				if (e.Media.Format == "MOVIE") != movies {
					continue
				}
				name := e.Media.Title.English
				if name == "" {
					name = e.Media.Title.Romaji
				}
				out = append(out, entry{title: name, year: e.Media.Start.Year})
			}
		}
		return out, nil
	case "mal":
		var out []entry
		for _, status := range []string{"watching", "plan_to_watch"} {
			var res struct {
				Data []struct {
					Node struct {
						Title string
						Alt   struct{ En string } `json:"alternative_titles"`
						Type  string              `json:"media_type"`
						Start string              `json:"start_date"`
					}
				}
			}
			if err := get(s.malAPI+"/users/"+url.PathEscape(l.Address)+"/animelist?limit=1000&fields=alternative_titles,media_type,start_date&status="+status, &res, "X-MAL-CLIENT-ID", l.Key); err != nil {
				return nil, fmt.Errorf("MyAnimeList: %w", err)
			}
			for _, d := range res.Data {
				if (d.Node.Type == "movie") != movies {
					continue
				}
				name := d.Node.Alt.En
				if name == "" {
					name = d.Node.Title
				}
				y := 0
				if len(d.Node.Start) >= 4 {
					y, _ = strconv.Atoi(d.Node.Start[:4])
				}
				out = append(out, entry{title: name, year: y})
			}
		}
		return out, nil
	}
	// plex and web: read whatever ids are there.
	if _, err := fetch.Base(l.Address); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", l.Address, nil)
	if err != nil {
		return nil, errors.New("the web address is not valid")
	}
	raw, _, err := fetch.Do(s.http, req)
	if err != nil {
		return nil, err
	}
	// One feed item can name several ids, so split it into items first.
	parts := regexp.MustCompile(`(?i)<item[ >]|\}\s*,\s*\{`).Split(string(raw), -1)
	var out []entry
	seen := map[string]bool{}
	for _, p := range parts {
		if low := strings.ToLower(p); l.Source == "plex" && (strings.Contains(low, "<category>show") == movies && strings.Contains(low, "<category>")) {
			continue
		}
		all := webID.FindAllStringSubmatch(p, -1)
		one := map[string]string{}
		for _, m := range all {
			src, v := strings.ToLower(m[1]), m[2]
			if m[3] != "" {
				src, v = "imdb", m[3]
			}
			if m[4] != "" {
				if (m[4] == "movie") != movies {
					continue
				}
				src, v = "tmdb", m[5]
			}
			if len(parts) < 3 { // a plain page: every id is a title
				if !seen[src+v] {
					seen[src+v] = true
					out = append(out, entry{ids: map[string]string{src: v}})
				}
				continue
			}
			if one[src] == "" {
				one[src] = v
			}
		}
		if len(one) > 0 && !seen[toJSON(one)] {
			seen[toJSON(one)] = true
			out = append(out, entry{ids: one})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no titles were found at that address")
	}
	return out, nil
}

func idsOf(kv ...string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		if kv[i+1] != "" && kv[i+1] != "0" {
			out[kv[i]] = kv[i+1]
		}
	}
	return out
}

func (s *Service) excluded(ctx context.Context, kind string, ids map[string]string) (bool, error) {
	for src, v := range ids {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_excluded WHERE kind = ? AND source = ? AND value = ?`, kind, src, v).Scan(&n); err != nil || n > 0 {
			return n > 0, err
		}
	}
	return false, nil
}

// runList adds what is new on a list.
func (s *Service) runList(ctx context.Context, l List) (int, error) {
	k, ok := kindOf(l.Kind)
	if !ok {
		return 0, nil
	}
	all, err := s.readList(ctx, l)
	if err != nil {
		return 0, err
	}
	n := 0
	var last error
	for _, e := range all {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		if len(e.ids) == 0 {
			found, err := k.Lookup(ctx, s, e.title)
			if err != nil {
				return n, err
			}
			i := slices.IndexFunc(found, func(f Info) bool {
				return (e.year == 0 || abs(f.Year-e.year) <= 1) && (Title{Info: f}).isTitle(release.Release{Title: e.title})
			})
			if i < 0 {
				continue
			}
			e.ids = found[i].IDs
		}
		if _, err := s.byID(ctx, k.ID, e.ids); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return n, err
		}
		if no, err := s.excluded(ctx, k.ID, e.ids); err != nil {
			return n, err
		} else if no {
			continue
		}
		_, err := s.Add(ctx, everyone, NewTitle{Kind: k.ID, IDs: e.ids, LibraryID: l.LibraryID, ProfileID: l.ProfileID, Monitor: l.Monitor, Search: l.Search, Tags: l.Tags})
		var known *httpx.Error
		if errors.As(err, &known) && known.Status == http.StatusConflict {
			continue
		}
		if err != nil { // one bad title does not stop the rest
			last = err
			s.log.Warn("could not add a title from a list", "list", l.Name, "title", e.title, "error", err)
			continue
		}
		n++
	}
	if n == 0 && last != nil {
		return 0, last
	}
	return n, nil
}

func (s *Service) runLists(ctx context.Context) error {
	all, err := lists.list(ctx, s.db)
	if err != nil {
		return err
	}
	for _, l := range all {
		if l.Enabled {
			if _, err := s.updateList(ctx, l); err != nil {
				return err
			}
		}
	}
	return nil
}

// updateList runs a list and remembers how it went.
func (s *Service) updateList(ctx context.Context, l List) (List, error) {
	n, err := s.runList(ctx, l)
	if ctx.Err() != nil {
		return l, ctx.Err()
	}
	l, now := lists.get(ctx, s.db, l.ID) // it may have been changed meanwhile
	if errors.Is(now, sql.ErrNoRows) {
		return l, nil
	} else if now != nil {
		return l, now
	}
	l.LastRun, l.LastCount, l.LastError = time.Now().UnixMilli(), n, ""
	if err != nil {
		l.LastError = sentence(err)
	}
	return l, lists.save(ctx, s.db, &l)
}

// Excluded is a title that lists do not add again.
type Excluded struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	At    int64  `json:"at"`
}

func (s *Service) exclude(ctx context.Context, t Title) error {
	for src, v := range t.IDs {
		if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO arr_excluded (kind, source, value, title, at) VALUES (?,?,?,?,?)`, t.Kind, src, v, t.Title, db.Now()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) listRoutes() []httpx.Route {
	return []httpx.Route{{Method: "POST", Path: "/api/arr/lists/{id}/run", Access: httpx.Admin, Summary: "Read a list now and add what is new", Resp: List{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
		id, err := httpx.ID(r, "id")
		if err != nil {
			return err
		}
		l, err := lists.get(r.Context(), s.db, id)
		if err != nil {
			return missing(err, "list")
		}
		if l, err = s.updateList(r.Context(), l); err != nil {
			return err
		}
		mask(&l)
		return httpx.JSON(w, l)
	}},
		{Method: "GET", Path: "/api/arr/excluded", Access: httpx.Admin, Summary: "Deleted titles that lists do not add again", Resp: []Excluded{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			rows, err := s.db.QueryContext(r.Context(), `SELECT kind, title, max(at) FROM arr_excluded GROUP BY kind, title ORDER BY title`)
			if err != nil {
				return err
			}
			defer rows.Close()
			out := []Excluded{}
			for rows.Next() {
				var e Excluded
				if err := rows.Scan(&e.Kind, &e.Title, &e.At); err != nil {
					return err
				}
				out = append(out, e)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			return httpx.JSON(w, out)
		}},
		{Method: "DELETE", Path: "/api/arr/excluded", Access: httpx.Admin, Summary: "Let lists add a title again. Query: kind, title", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if _, err := s.db.ExecContext(r.Context(), `DELETE FROM arr_excluded WHERE kind = ? AND title = ?`, r.URL.Query().Get("kind"), r.URL.Query().Get("title")); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
}
