package arr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
)

// This file takes over who watched what from Plex and Jellyfin, with their
// ratings and collections. It matches videos by the name and size of the file,
// so both servers have to point at the same files. It changes nothing there.

// WatchedFrom is the server to read.
type WatchedFrom struct {
	Server string `json:"server"` // plex or jellyfin
	URL    string `json:"url"`
	Token  string `json:"token"` // a Plex token, or a Jellyfin API key
}

// TheirPerson is somebody on the other server.
type TheirPerson struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Suggest is the user of ours with the same name, or 0.
	Suggest int64 `json:"suggest"`
}

// WatchedPlan is what was found. Nothing has been changed yet.
type WatchedPlan struct {
	ID          string        `json:"id"`
	People      []TheirPerson `json:"people"`
	Videos      int           `json:"videos"`  // on their server
	Matched     int           `json:"matched"` // of those, found here
	Collections int           `json:"collections"`
	Notes       []string      `json:"notes"`
}

// PersonMap says where one person's history goes.
type PersonMap struct {
	From string `json:"from"`
	// To is a user of ours. 0 makes a new one with Name and Password.
	To       int64  `json:"to"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

// WatchedRun starts the import. People who are left out are skipped.
type WatchedRun struct {
	ID          string      `json:"id"`
	People      []PersonMap `json:"people"`
	History     bool        `json:"history"`
	Ratings     bool        `json:"ratings"`
	Collections bool        `json:"collections"`
}

type play struct {
	item, at, position, length int64
	plays                      int
	done                       bool
}

type score struct {
	item   int64
	rating float64
}

type watched struct {
	made        time.Time
	plays       map[string][]play // by their person
	ratings     map[string][]score
	collections map[string][]int64
	people      []TheirPerson
	videos      int
	matched     int
	run         WatchedRun
}

// localItem finds the video here that has the same file.
func (s *Service) localItem(ctx context.Context, file string, size int64) (int64, int64, error) {
	name := path.Base(slashed(file))
	if name == "." || name == "/" || size <= 0 {
		return 0, 0, nil
	}
	var id, length int64
	err := s.db.QueryRowContext(ctx, `SELECT i.id, i.duration_ms FROM files c JOIN item_files x ON x.file_id = c.id JOIN items i ON i.id = x.item_id
		WHERE c.size = ?1 AND c.missing_at IS NULL AND (c.rel = ?2 OR substr(c.rel, -length(?2) - 1) = '/' || ?2) LIMIT 1`, size, name).Scan(&id, &length)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return id, length, err
}

type plexMeta struct {
	Key      string  `json:"ratingKey"`
	Title    string  `json:"title"`
	Views    int     `json:"viewCount"`
	Offset   int64   `json:"viewOffset"`
	Length   int64   `json:"duration"`
	Seen     int64   `json:"lastViewedAt"`
	Rating   float64 `json:"userRating"`
	ViewedAt int64   `json:"viewedAt"`
	Account  int64   `json:"accountID"`
	Media    []struct {
		Part []struct {
			File string `json:"file"`
			Size int64  `json:"size"`
		}
	}
}

type plexBox struct {
	Container struct {
		Total     int `json:"totalSize"`
		Size      int `json:"size"`
		Metadata  []plexMeta
		Directory []struct{ Key, Type, Title string }
		Account   []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}
	} `json:"MediaContainer"`
}

func (s *Service) readPlex(ctx context.Context, base, token string, w *watched) error {
	get := func(p string, start int) (plexBox, error) {
		var out plexBox
		err := fetch.JSON(ctx, s.http, "GET", base+p, nil, &out, "X-Plex-Token", token, "X-Plex-Container-Start", strconv.Itoa(start), "X-Plex-Container-Size", "500")
		return out, err
	}
	all := func(p string) ([]plexMeta, error) {
		var out []plexMeta
		for len(out) < 200_000 {
			r, err := get(p, len(out))
			if err != nil {
				return nil, err
			}
			out = append(out, r.Container.Metadata...)
			if len(r.Container.Metadata) == 0 || len(out) >= r.Container.Total {
				break
			}
		}
		return out, nil
	}
	sections, err := get("/library/sections", 0)
	if err != nil {
		return err
	}
	accounts, err := get("/accounts", 0)
	if err != nil {
		return fmt.Errorf("use the token of the owner of the Plex server: %w", err)
	}
	owner := ""
	for _, a := range accounts.Container.Account {
		if a.Name == "" {
			continue
		}
		id := strconv.FormatInt(a.ID, 10)
		if a.ID == 1 {
			owner = id
		}
		w.people = append(w.people, TheirPerson{ID: id, Name: a.Name})
	}
	items := map[string]play{} // by their key
	collections := map[string][]string{}
	for _, d := range sections.Container.Directory {
		kind := map[string]string{"movie": "1", "show": "4"}[d.Type]
		if kind == "" {
			continue
		}
		list, err := all("/library/sections/" + url.PathEscape(d.Key) + "/all?type=" + kind)
		if err != nil {
			return err
		}
		for _, m := range list {
			w.videos++
			var id, length int64
			for _, md := range m.Media {
				for _, p := range md.Part {
					if id, length, err = s.localItem(ctx, p.File, p.Size); err != nil {
						return err
					}
					if id != 0 {
						break
					}
				}
				if id != 0 {
					break
				}
			}
			if id == 0 {
				continue
			}
			w.matched++
			x := play{item: id, length: max(length, m.Length), position: m.Offset, at: m.Seen * 1000, plays: m.Views, done: m.Views > 0}
			items[m.Key] = x
			// Only the owner of the token is known to have these.
			if owner != "" && (x.done || x.position > 0) {
				w.plays[owner] = append(w.plays[owner], x)
			}
			if owner != "" && m.Rating > 0 {
				w.ratings[owner] = append(w.ratings[owner], score{id, m.Rating})
			}
		}
		cols, err := all("/library/sections/" + url.PathEscape(d.Key) + "/collections")
		if fetch.Status(err) == http.StatusNotFound {
			continue
		} else if err != nil {
			return err
		}
		for _, c := range cols {
			kids, err := all("/library/collections/" + url.PathEscape(c.Key) + "/children")
			if err != nil {
				return err
			}
			for _, k := range kids {
				collections[c.Title] = append(collections[c.Title], k.Key)
			}
		}
	}
	for name, keys := range collections {
		for _, k := range keys {
			if p, ok := items[k]; ok {
				w.collections[name] = append(w.collections[name], p.item)
			}
		}
	}
	// What everybody else finished comes from the server's history.
	history, err := all("/status/sessions/history/all?sort=viewedAt:asc")
	if err != nil {
		return err
	}
	seen := map[string]int{} // person and item
	for _, h := range history {
		p, ok := items[h.Key]
		who := strconv.FormatInt(h.Account, 10)
		if !ok || who == owner {
			continue
		}
		key := who + "/" + strconv.FormatInt(p.item, 10)
		x := play{item: p.item, length: p.length, at: h.ViewedAt * 1000, plays: 1, done: true}
		if i, ok := seen[key]; ok {
			x.plays = w.plays[who][i].plays + 1
			w.plays[who][i] = x
			continue
		}
		seen[key] = len(w.plays[who])
		w.plays[who] = append(w.plays[who], x)
	}
	return nil
}

type jellyItem struct {
	ID      string `json:"Id"`
	Name    string
	Path    string
	Type    string
	Ticks   int64 `json:"RunTimeTicks"`
	Sources []struct {
		Path string
		Size int64
	} `json:"MediaSources"`
	User struct {
		Played   bool
		Position int64     `json:"PlaybackPositionTicks"`
		Plays    int       `json:"PlayCount"`
		Last     time.Time `json:"LastPlayedDate"`
		Rating   float64
		Favorite bool `json:"IsFavorite"`
	} `json:"UserData"`
}

func (s *Service) readJellyfin(ctx context.Context, base, token string, w *watched) error {
	auth := `MediaBrowser Token="` + token + `"`
	get := func(p string, out any) error {
		return fetch.JSON(ctx, s.http, "GET", base+p, nil, out, "Authorization", auth, "X-Emby-Token", token)
	}
	items := func(who, more string) ([]jellyItem, error) {
		var res struct{ Items []jellyItem }
		err := get("/Users/"+url.PathEscape(who)+"/Items?Recursive=true&"+more, &res)
		return res.Items, err
	}
	var users []struct {
		ID   string `json:"Id"`
		Name string
	}
	if err := get("/Users", &users); err != nil {
		return err
	}
	ids := map[string]int64{} // their video to ours
	for n, u := range users {
		w.people = append(w.people, TheirPerson{ID: u.ID, Name: u.Name})
		list, err := items(u.ID, "IncludeItemTypes=Movie,Episode&Fields=Path,MediaSources")
		if err != nil {
			return err
		}
		for _, m := range list {
			id, ok := ids[m.ID]
			var length int64
			if !ok {
				for _, src := range m.Sources {
					if id, length, err = s.localItem(ctx, src.Path, src.Size); err != nil {
						return err
					}
					if id != 0 {
						break
					}
				}
				ids[m.ID] = id
			}
			if n == 0 {
				w.videos++
				if id != 0 {
					w.matched++
				}
			}
			if id == 0 {
				continue
			}
			d := m.User
			if d.Played || d.Position > 0 {
				x := play{item: id, length: max(length, m.Ticks/10_000), position: d.Position / 10_000, plays: d.Plays, done: d.Played}
				if !d.Last.IsZero() {
					x.at = d.Last.UnixMilli()
				}
				w.plays[u.ID] = append(w.plays[u.ID], x)
			}
			if d.Rating > 0 {
				w.ratings[u.ID] = append(w.ratings[u.ID], score{id, d.Rating})
			} else if d.Favorite {
				w.ratings[u.ID] = append(w.ratings[u.ID], score{id, 10})
			}
		}
	}
	if len(users) == 0 {
		return nil
	}
	boxes, err := items(users[0].ID, "IncludeItemTypes=BoxSet")
	if err != nil {
		return err
	}
	for _, b := range boxes {
		var res struct{ Items []jellyItem }
		if err := get("/Users/"+url.PathEscape(users[0].ID)+"/Items?ParentId="+url.QueryEscape(b.ID), &res); err != nil {
			return err
		}
		for _, k := range res.Items {
			if id := ids[k.ID]; id != 0 {
				w.collections[b.Name] = append(w.collections[b.Name], id)
			}
		}
	}
	return nil
}

func (s *Service) planWatched(ctx context.Context, from WatchedFrom) (WatchedPlan, error) {
	base, err := fetch.Base(from.URL)
	if err != nil {
		return WatchedPlan{}, httpx.BadRequest("%s", sentence(err))
	}
	if from.Token = strings.TrimSpace(from.Token); from.Token == "" || strings.ContainsAny(from.Token, "\"\r\n") {
		return WatchedPlan{}, httpx.BadRequest("Fill in the token or API key.")
	}
	w := &watched{made: time.Now(), plays: map[string][]play{}, ratings: map[string][]score{}, collections: map[string][]int64{}, people: []TheirPerson{}}
	switch from.Server {
	case "plex":
		err = s.readPlex(ctx, base, from.Token, w)
	case "jellyfin":
		err = s.readJellyfin(ctx, base, from.Token, w)
	default:
		err = httpx.BadRequest("Choose Plex or Jellyfin.")
	}
	if err != nil {
		return WatchedPlan{}, unavailable(ctx, err)
	}
	p := WatchedPlan{ID: strconv.FormatInt(w.made.UnixNano(), 36), Videos: w.videos, Matched: w.matched, Collections: len(w.collections), Notes: []string{}}
	for i := range w.people {
		x := &w.people[i]
		err := s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE name = ?`, x.Name).Scan(&x.Suggest)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return p, err
		}
	}
	p.People = w.people
	if w.matched < w.videos {
		p.Notes = append(p.Notes, fmt.Sprintf("%d videos there have no file with the same name and size here. Add those folders to a library and let it scan, then read again.", w.videos-w.matched))
	}
	if from.Server == "plex" {
		p.Notes = append(p.Notes, "Plex only tells how far the owner got and how they rated things. For other people it tells what they finished. A Plex watchlist can be added under Lists.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, old := range s.watched {
		if time.Since(old.made) > 2*time.Hour {
			delete(s.watched, id)
		}
	}
	s.watched[p.ID] = w
	return p, nil
}

type watchedPayload struct {
	ID string `json:"id"`
}

func (s *Service) startWatched(ctx context.Context, in WatchedRun) error {
	s.mu.Lock()
	w := s.watched[in.ID]
	s.mu.Unlock()
	if w == nil {
		return httpx.NotFound("That took too long. Read the server again.")
	}
	// Make the new people now, so that a problem shows right away.
	for i := range in.People {
		p := &in.People[i]
		if !slices.ContainsFunc(w.people, func(x TheirPerson) bool { return x.ID == p.From }) {
			return httpx.BadRequest("That person was not on the list.")
		}
		if p.To != 0 {
			continue
		}
		u, err := s.auth.Create(ctx, auth.UserInput{Name: p.Name, Password: p.Password, Role: "member", AllLibraries: true})
		if err != nil {
			return err
		}
		p.To, p.Password = u.ID, ""
	}
	s.mu.Lock()
	w.run = in
	s.mu.Unlock()
	return s.jobs.Add(ctx, "arr.watched", in.ID, watchedPayload{in.ID})
}

func (s *Service) runWatched(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p watchedPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	s.mu.Lock()
	w := s.watched[p.ID]
	s.mu.Unlock()
	if w == nil {
		return errors.New("the server restarted in between. Start again")
	}
	in := w.run
	plays, ratings, cols := 0, 0, 0
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, who := range in.People {
			if in.History {
				for _, x := range w.plays[who.From] {
					at := x.at
					if at == 0 {
						at = db.Now()
					}
					position := x.position
					if x.done {
						position = 0
					}
					// What was watched here later counts.
					res, err := tx.ExecContext(ctx, `INSERT INTO progress (user_id, item_id, position, length, completed, plays, updated_at)
						SELECT u.id, i.id, ?, ?, ?, ?, ? FROM users u, items i WHERE u.id = ? AND i.id = ?
						ON CONFLICT DO UPDATE SET position = excluded.position, length = excluded.length, completed = max(progress.completed, excluded.completed),
							plays = max(progress.plays, excluded.plays), updated_at = excluded.updated_at WHERE excluded.updated_at > progress.updated_at`,
						position, x.length, x.done, max(x.plays, boolInt(x.done)), at, who.To, x.item)
					if err != nil {
						return err
					}
					n, err := res.RowsAffected()
					if err != nil {
						return err
					}
					plays += int(n)
				}
			}
			if in.Ratings {
				for _, x := range w.ratings[who.From] {
					res, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO arr_ratings (user_id, item_id, rating) SELECT u.id, i.id, ? FROM users u, items i WHERE u.id = ? AND i.id = ?`, x.rating, who.To, x.item)
					if err != nil {
						return err
					}
					n, err := res.RowsAffected()
					if err != nil {
						return err
					}
					ratings += int(n)
				}
			}
		}
		if !in.Collections {
			return nil
		}
		for name, items := range w.collections {
			var id int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM collections WHERE name = ? AND kind = 'collection' AND owner_id IS NULL`, name).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				err = tx.QueryRowContext(ctx, `INSERT INTO collections (name, kind, created_at) VALUES (?, 'collection', ?) RETURNING id`, name, db.Now()).Scan(&id)
			}
			if err != nil {
				return err
			}
			for _, item := range items {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO collection_items (collection_id, item_id, position)
					SELECT ?1, id, (SELECT coalesce(max(position), 0) + 1 FROM collection_items WHERE collection_id = ?1) FROM items WHERE id = ?2`, id, item); err != nil {
					return err
				}
			}
			cols++
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.watched, p.ID)
	s.mu.Unlock()
	report(1, fmt.Sprintf("Took over %d watched videos, %d ratings and %d collections.", plays, ratings, cols))
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Service) watchedRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/arr/watched/preview", Access: httpx.Admin, Summary: "Read who watched what on a Plex or Jellyfin server. Nothing is changed", Req: WatchedFrom{}, Resp: WatchedPlan{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in WatchedFrom
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			p, err := s.planWatched(r.Context(), in)
			if err != nil {
				return err
			}
			return httpx.JSON(w, p)
		}},
		{Method: "POST", Path: "/api/arr/watched", Access: httpx.Admin, Summary: "Take over watch history, ratings and collections of a preview", Req: WatchedRun{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in WatchedRun
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			if err := s.startWatched(r.Context(), in); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
}
