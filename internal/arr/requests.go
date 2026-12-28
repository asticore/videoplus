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

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// RequestLimit says what a person may ask for.
type RequestLimit struct {
	Allowed bool `json:"allowed"`
	Auto    bool `json:"auto"` // download without asking an admin
	// Limits is how many titles of a kind in 7 days. 0 or missing means no limit.
	Limits map[string]int `json:"limits"`
}

// PersonLimit is the limit of one person.
type PersonLimit struct {
	UserID int64         `json:"userId"`
	Name   string        `json:"name"`
	Role   auth.Role     `json:"role"`
	Own    bool          `json:"own"` // false when the general limit counts
	Limit  *RequestLimit `json:"limit"`
}

// RequestSettings is the general limit and the people.
type RequestSettings struct {
	General RequestLimit  `json:"general"`
	People  []PersonLimit `json:"people"`
}

const requestKey = "arr.requests"

func defaultLimit() RequestLimit {
	return RequestLimit{Allowed: true, Limits: map[string]int{"movies": 10, "tv": 5}}
}

// limitOf returns what a person may ask for. Guests need a limit of their own,
// and what a child asks for goes to an admin unless theirs says otherwise.
func (s *Service) limitOf(ctx context.Context, u auth.User) (RequestLimit, bool, error) {
	if u.Role == "admin" {
		return RequestLimit{Allowed: true, Auto: true, Limits: map[string]int{}}, false, nil
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT data FROM arr_request_limits WHERE user_id = ?`, u.ID).Scan(&raw)
	if err == nil {
		l, err := decode[RequestLimit](raw)
		return l, true, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return RequestLimit{}, false, err
	}
	l, err := settings.Get(ctx, s.db, requestKey, defaultLimit())
	l.Allowed = l.Allowed && u.Role != "guest"
	l.Auto = l.Auto && u.Role != "child"
	return l, false, err
}

// Request is something a person asked for.
type Request struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"userId"`
	User      string `json:"user"`
	Kind      string `json:"kind"`
	Info      Info   `json:"info"`
	Seasons   []int  `json:"seasons"` // empty means everything
	Status    string `json:"status"`  // pending, approved or declined
	Answer    string `json:"answer"`
	TitleID   *int64 `json:"titleId"`
	CreatedAt int64  `json:"createdAt"`
	// Units and Have count what was asked for, once approved.
	Units  int   `json:"units"`
	Have   int   `json:"have"`
	ItemID int64 `json:"itemId"`
}

// RequestInput asks for a title.
type RequestInput struct {
	Kind    string            `json:"kind"`
	IDs     map[string]string `json:"ids"`
	Seasons []int             `json:"seasons"`
}

// Answer approves or declines a request.
type Answer struct {
	Approve   bool   `json:"approve"`
	Reason    string `json:"reason"` // shown when declined
	LibraryID int64  `json:"libraryId"`
	ProfileID int64  `json:"profileId"`
}

// Discovered is a title a person may ask for.
type Discovered struct {
	Info
	Kind string `json:"kind"`
	// State is empty, requested, coming, partly or here.
	State  string `json:"state"`
	ItemID int64  `json:"itemId"`
}

// DiscoverPage is one page of titles.
type DiscoverPage struct {
	Titles []Discovered `json:"titles"`
	Pages  int          `json:"pages"`
}

// DiscoverDetail is one title with its seasons.
type DiscoverDetail struct {
	Discovered
	Seasons []SeasonState `json:"seasons"`
}

// SeasonState is a season a person may ask for.
type SeasonState struct {
	Number int  `json:"number"`
	Units  int  `json:"units"`
	Have   int  `json:"have"`
	Coming bool `json:"coming"` // it is followed
}

// RequestHome is what the request page needs to know at the start.
type RequestHome struct {
	Kinds []KindInfo   `json:"kinds"`
	Limit RequestLimit `json:"limit"`
	// Left is how many titles of a kind can still be asked for. Kinds without a
	// limit are left out.
	Left     map[string]int `json:"left"`
	Discover bool           `json:"discover"` // lists of popular titles work
}

// asks returns the kinds a person may ask for: those of libraries they can see.
func (s *Service) asks(ctx context.Context, u auth.User) ([]Kind, error) {
	all, err := s.targets(ctx, u)
	if err != nil {
		return nil, err
	}
	var out []Kind
	for _, k := range kinds {
		// Requests are told to every admin, so private kinds take none.
		if !k.Private && slices.ContainsFunc(all, func(t target) bool { return t.Kind == k.ID }) {
			out = append(out, k)
		}
	}
	return out, nil
}

func (s *Service) askKind(ctx context.Context, u auth.User, id string) (Kind, error) {
	l, err := s.asks(ctx, u)
	if err != nil {
		return Kind{}, err
	}
	i := slices.IndexFunc(l, func(k Kind) bool { return k.ID == id })
	if i < 0 {
		return Kind{}, httpx.BadRequest("There is no library for that.")
	}
	return l[i], nil
}

func (s *Service) used(ctx context.Context, user int64, kind string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_requests WHERE user_id = ? AND kind = ? AND status <> 'declined' AND created_at > ?`, user, kind, db.Now()-7*86_400_000).Scan(&n)
	return n, err
}

// discovered adds whether a title is in the library already.
func (s *Service) discovered(ctx context.Context, u auth.User, kind string, l []Info) ([]Discovered, error) {
	out := []Discovered{}
	filter, args := u.LibraryFilter("i.library_id")
	for _, i := range l {
		d := Discovered{Info: i, Kind: kind}
		t, err := s.byID(ctx, kind, i.IDs)
		switch {
		case err == nil:
			if ok, err := s.visible(ctx, u, t.ID); err != nil {
				return nil, err
			} else if !ok { // what is in a private library stays private
				break
			}
			d.State, d.ItemID = "coming", t.ItemID
			if t.Have > 0 && t.Have >= t.Units {
				d.State = "here"
			} else if t.Have > 0 {
				d.State = "partly"
			} else if !t.Monitored {
				d.State = ""
			}
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		default:
			for src, v := range i.IDs {
				err := s.db.QueryRowContext(ctx, `SELECT i.id FROM item_external_ids e JOIN items i ON i.id = e.item_id JOIN libraries l ON l.id = i.library_id
					WHERE e.source = ? AND e.value = ? AND i.parent_id IS NULL AND l.kind = ? AND `+filter+` LIMIT 1`, append([]any{src, v, kind}, args...)...).Scan(&d.ItemID)
				if err == nil {
					d.State = "here"
					break
				}
				if !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
			}
			if d.State == "" {
				if p, err := s.pending(ctx, kind, i.IDs); err != nil {
					return nil, err
				} else if p {
					d.State = "requested"
				}
			}
		}
		out = append(out, d)
	}
	return out, nil
}

func (s *Service) visible(ctx context.Context, u auth.User, title int64) (bool, error) {
	l, err := s.titles(ctx, u, `t.id = ?`, title)
	return len(l) > 0, err
}

// pending reports whether somebody asked for a title and no answer was given.
func (s *Service) pending(ctx context.Context, kind string, ids map[string]string) (bool, error) {
	for src, v := range ids {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_requests r, json_each(r.ids) j WHERE r.kind = ? AND r.status = 'pending' AND j.key = ? AND j.value = ?`, kind, src, v).Scan(&n); err != nil || n > 0 {
			return n > 0, err
		}
	}
	return false, nil
}

func (s *Service) requests(ctx context.Context, where string, args ...any) ([]Request, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.user_id, u.name, r.kind, r.info, r.seasons, r.status, r.answer, r.title_id, r.created_at,
		(SELECT count(*) FROM arr_units x WHERE x.title_id = r.title_id AND x.released <> '' AND x.released <= date('now') AND (r.seasons = '[]' AND (x.season > 0 OR x.monitored = 1) OR x.season IN (SELECT value FROM json_each(r.seasons)))),
		(SELECT count(*) FROM arr_units x WHERE x.title_id = r.title_id AND x.file_id IS NOT NULL AND (r.seasons = '[]' OR x.season IN (SELECT value FROM json_each(r.seasons))))
		FROM arr_requests r JOIN users u ON u.id = r.user_id WHERE `+where+` ORDER BY r.status <> 'pending', r.created_at DESC LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		var x Request
		var info, seasons string
		if err := rows.Scan(&x.ID, &x.UserID, &x.User, &x.Kind, &info, &seasons, &x.Status, &x.Answer, &x.TitleID, &x.CreatedAt, &x.Units, &x.Have); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(info), &x.Info), json.Unmarshal([]byte(seasons), &x.Seasons)); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Service) request(ctx context.Context, id int64) (Request, error) {
	l, err := s.requests(ctx, `r.id = ?`, id)
	if err == nil && len(l) == 0 {
		err = httpx.NotFound("That request was not found.")
	}
	if err != nil {
		return Request{}, err
	}
	return l[0], nil
}

// suits reports whether the account's age limit and hidden genres allow a title.
func suits(u auth.User, i Info) bool {
	l := u.Limits
	for _, g := range i.Genres {
		if slices.ContainsFunc(l.BlockedGenres, func(b string) bool { return strings.EqualFold(b, g) }) {
			return false
		}
	}
	if l.MaxAge == 0 {
		return true
	}
	if age := db.Age(i.Rating); age >= 0 {
		return age <= int64(l.MaxAge)
	}
	return !l.HideUnrated
}

// suitable drops the titles of a list that the account's limits rule out. Lists
// carry no age ratings, so a limited account costs one TMDB call per title. A
// title that can't be checked is left out.
func (s *Service) suitable(ctx context.Context, u auth.User, kind string, found []Info) ([]Info, error) {
	if !u.Restricted() || kind != "movies" && kind != "tv" {
		return found, nil
	}
	t, err := s.TMDB(ctx)
	if err != nil {
		return nil, err
	}
	keep := make([]bool, len(found))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for n, i := range found {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if id := i.IDs["tmdb"]; t != nil && id != "" {
				full, err := t.Brief(ctx, kind == "tv", id)
				if err != nil {
					return
				}
				i = toInfo(full)
			}
			keep[n] = suits(u, i)
		})
	}
	wg.Wait()
	out := []Info{}
	for n, i := range found {
		if keep[n] {
			out = append(out, i)
		}
	}
	return out, nil
}

// requestTitle stores a request, and starts it when the person needs no approval.
func (s *Service) requestTitle(ctx context.Context, u auth.User, in RequestInput) (Request, error) {
	k, err := s.askKind(ctx, u, in.Kind)
	if err != nil {
		return Request{}, err
	}
	limit, _, err := s.limitOf(ctx, u)
	if err != nil {
		return Request{}, err
	}
	if !limit.Allowed {
		return Request{}, httpx.Forbidden("You can't ask for titles here. Ask the owner of this server.")
	}
	if len(in.IDs) == 0 {
		return Request{}, httpx.BadRequest("Choose a title.")
	}
	if n := limit.Limits[k.ID]; n > 0 {
		used, err := s.used(ctx, u.ID, k.ID)
		if err != nil {
			return Request{}, err
		}
		if used >= n {
			return Request{}, httpx.TooMany("You can ask for %d in 7 days, and you have. Try again later.", n)
		}
	}
	if p, err := s.pending(ctx, k.ID, in.IDs); err != nil {
		return Request{}, err
	} else if p {
		return Request{}, httpx.Conflict("Somebody already asked for this. An admin still has to answer.")
	}
	info, units, err := k.Fetch(ctx, s, in.IDs)
	if err != nil {
		return Request{}, unavailable(ctx, err)
	}
	if !suits(u, info) {
		return Request{}, httpx.Forbidden("Your account's limits don't allow %s.", info.Title)
	}
	slices.Sort(in.Seasons)
	in.Seasons = list(slices.Compact(in.Seasons))
	for _, n := range in.Seasons {
		if !slices.ContainsFunc(units, func(u Unit) bool { return u.Season == n }) {
			return Request{}, httpx.BadRequest("There is no season %d.", n)
		}
	}
	var id int64
	if err := s.db.QueryRowContext(ctx, `INSERT INTO arr_requests (user_id, kind, ids, info, seasons, status, created_at) VALUES (?,?,?,?,?,'pending',?) RETURNING id`,
		u.ID, k.ID, toJSON(info.IDs), toJSON(info), toJSON(in.Seasons), db.Now()).Scan(&id); err != nil {
		return Request{}, err
	}
	r, err := s.request(ctx, id)
	if err != nil {
		return r, err
	}
	if limit.Auto {
		lib, _, err := s.target(ctx, u, k.ID, 0, "")
		if err == nil {
			err = s.answer(ctx, r, Answer{Approve: true, LibraryID: lib})
		}
		if err != nil { // it stays open for an admin
			s.log.Warn("could not start a request", "title", info.Title, "error", err)
		}
		return s.request(ctx, id)
	}
	n := Notice{Event: "requested", Title: u.Name + " asks for " + (Title{Info: info}).Label(nil), Text: "Approve or decline it in Video Plus.", Poster: info.Poster}
	s.tell(n)
	s.hub.Publish(events.Event{Type: "arr.requested", Audience: events.Admins, Data: events.Notice{Title: n.Title, Body: n.Text, URL: "/arr/requests"}})
	s.asked()
	return r, nil
}

// asked tells the open pages that a request changed.
func (s *Service) asked() {
	s.hub.Publish(events.Event{Type: "arr.requests", Data: map[string]any{}, Audience: events.Everyone})
}

// unavailable passes on a plain error of a web service.
func unavailable(ctx context.Context, err error) error {
	var known *httpx.Error
	if errors.As(err, &known) || ctx.Err() != nil {
		return err
	}
	return httpx.Unavailable("%s", sentence(err))
}

func (s *Service) answer(ctx context.Context, r Request, in Answer) error {
	if r.Status != "pending" {
		return httpx.Conflict("That request has an answer already.")
	}
	what := (Title{Info: r.Info}).Label(nil)
	if !in.Approve {
		if _, err := s.db.ExecContext(ctx, `UPDATE arr_requests SET status = 'declined', answer = ?, answered_at = ? WHERE id = ?`, strings.TrimSpace(in.Reason), db.Now(), r.ID); err != nil {
			return err
		}
		s.tell(Notice{Event: "answered", Title: "Declined: " + what, Text: strings.TrimSpace("Asked for by " + r.User + ". " + in.Reason), Poster: r.Info.Poster})
		s.asked()
		return nil
	}
	t, err := s.byID(ctx, r.Kind, r.Info.IDs)
	if errors.Is(err, sql.ErrNoRows) {
		t, err = s.Add(ctx, everyone, NewTitle{Kind: r.Kind, IDs: r.Info.IDs, LibraryID: in.LibraryID, ProfileID: in.ProfileID, Monitor: "all"})
		if err == nil && len(r.Seasons) > 0 {
			t.MonitorNew = false
			_, err = s.db.ExecContext(ctx, `UPDATE arr_units SET monitored = 0 WHERE title_id = ?`, t.ID)
		}
	}
	if err != nil {
		return unavailable(ctx, err)
	}
	t.Monitored = true
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.saveTitle(ctx, tx, &t); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE arr_units SET monitored = 1 WHERE title_id = ?1 AND file_id IS NULL AND
			(?2 = '[]' AND (season > 0 OR NOT EXISTS (SELECT 1 FROM arr_units o WHERE o.title_id = ?1 AND o.season > 0)) OR season IN (SELECT value FROM json_each(?2)))`, t.ID, toJSON(list(r.Seasons))); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE arr_requests SET status = 'approved', title_id = ?, answered_at = ? WHERE id = ?`, t.ID, db.Now(), r.ID)
		return err
	}); err != nil {
		return err
	}
	if err := s.QueueSearch(ctx, t.ID, nil); err != nil {
		return err
	}
	s.tell(Notice{Event: "answered", Title: "Approved: " + what, Text: "Asked for by " + r.User + ".", Poster: r.Info.Poster})
	s.changed("arr.titles")
	s.asked()
	return nil
}

// discoverLists are the TMDB lists people can look through.
var discoverLists = map[string]map[string]string{
	"trending": {"movies": "/trending/movie/week", "tv": "/trending/tv/week"},
	"popular":  {"movies": "/movie/popular", "tv": "/tv/popular"},
	"top":      {"movies": "/movie/top_rated", "tv": "/tv/top_rated"},
	"soon":     {"movies": "/movie/upcoming", "tv": "/tv/on_the_air"},
}

func (s *Service) handleDiscover(w http.ResponseWriter, r *http.Request) error {
	ctx, u, q := r.Context(), auth.From(r.Context()), r.URL.Query()
	k, err := s.askKind(ctx, u, q.Get("kind"))
	if err != nil {
		return err
	}
	out := DiscoverPage{Pages: 1}
	var found []Info
	if term := strings.TrimSpace(q.Get("term")); term != "" {
		found, err = k.Lookup(ctx, s, term)
	} else {
		at := discoverLists[q.Get("list")][k.ID]
		if at == "" {
			return httpx.BadRequest("There is no such list. Search by name instead.")
		}
		t, e := s.needTMDB(ctx)
		if e != nil {
			return e
		}
		page := httpx.QueryInt(r, "page", 1, 1, 500)
		l, pages, e := t.List(ctx, at, url.Values{"page": {fmt.Sprint(page)}, "region": {t.Region}}, k.ID == "tv")
		found, err, out.Pages = infos(l), e, min(pages, 500)
	}
	if err != nil {
		return unavailable(ctx, err)
	}
	if found, err = s.suitable(ctx, u, k.ID, found); err != nil {
		return err
	}
	if out.Titles, err = s.discovered(ctx, u, k.ID, found); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleDiscoverTitle(w http.ResponseWriter, r *http.Request) error {
	ctx, u, q := r.Context(), auth.From(r.Context()), r.URL.Query()
	k, err := s.askKind(ctx, u, q.Get("kind"))
	if err != nil {
		return err
	}
	if q.Get("source") == "" || q.Get("id") == "" {
		return httpx.BadRequest("Choose a title.")
	}
	info, units, err := k.Fetch(ctx, s, map[string]string{q.Get("source"): q.Get("id")})
	if err != nil {
		return unavailable(ctx, err)
	}
	if !suits(u, info) {
		return httpx.NotFound("That title was not found.")
	}
	d, err := s.discovered(ctx, u, k.ID, []Info{info})
	if err != nil {
		return err
	}
	out := DiscoverDetail{Discovered: d[0], Seasons: []SeasonState{}}
	var mine []Unit
	if t, err := s.byID(ctx, k.ID, info.IDs); err == nil {
		if mine, err = s.unitsBare(ctx, s.db, t.ID); err != nil {
			return err
		}
		if !t.Monitored {
			for i := range mine {
				mine[i].Monitored = false
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if k.Unit == "episode" {
		at := map[int]int{}
		for _, x := range units {
			i, ok := at[x.Season]
			if !ok {
				i = len(out.Seasons)
				at[x.Season], out.Seasons = i, append(out.Seasons, SeasonState{Number: x.Season})
			}
			out.Seasons[i].Units++
		}
		for _, m := range mine {
			if i, ok := at[m.Season]; ok {
				if m.FileID != nil {
					out.Seasons[i].Have++
				} else if m.Monitored {
					out.Seasons[i].Coming = true
				}
			}
		}
		slices.SortFunc(out.Seasons, func(a, b SeasonState) int { return a.Number - b.Number })
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleRequestHome(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	l, err := s.asks(ctx, u)
	if err != nil {
		return err
	}
	out := RequestHome{Kinds: []KindInfo{}, Left: map[string]int{}}
	if out.Limit, _, err = s.limitOf(ctx, u); err != nil {
		return err
	}
	for _, k := range l {
		out.Kinds = append(out.Kinds, KindInfo{k.ID, k.Name, k.One, k.Unit, k.Single, []release.Quality{}})
		if n := out.Limit.Limits[k.ID]; n > 0 {
			used, err := s.used(ctx, u.ID, k.ID)
			if err != nil {
				return err
			}
			out.Left[k.ID] = max(0, n-used)
		}
	}
	t, err := s.TMDB(ctx)
	if err != nil {
		return err
	}
	out.Discover = t != nil
	return httpx.JSON(w, out)
}

func (s *Service) requestSettings(ctx context.Context) (RequestSettings, error) {
	out := RequestSettings{People: []PersonLimit{}}
	var err error
	if out.General, err = settings.Get(ctx, s.db, requestKey, defaultLimit()); err != nil {
		return out, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT u.id, u.name, u.role, coalesce(l.data, '') FROM users u LEFT JOIN arr_request_limits l ON l.user_id = u.id WHERE u.role <> 'admin' ORDER BY u.name`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p PersonLimit
		var raw string
		if err := rows.Scan(&p.UserID, &p.Name, &p.Role, &raw); err != nil {
			return out, err
		}
		if raw != "" {
			l, err := decode[RequestLimit](raw)
			if err != nil {
				return out, err
			}
			p.Own, p.Limit = true, &l
		}
		out.People = append(out.People, p)
	}
	return out, rows.Err()
}

func (s *Service) requestRoutes() []httpx.Route {
	mine := func(r *http.Request) (Request, error) {
		id, err := httpx.ID(r, "id")
		if err != nil {
			return Request{}, err
		}
		x, err := s.request(r.Context(), id)
		if u := auth.From(r.Context()); err == nil && u.Role != "admin" && x.UserID != u.ID {
			return Request{}, httpx.NotFound("That request was not found.")
		}
		return x, err
	}
	return []httpx.Route{
		{Method: "GET", Path: "/api/arr/discover/home", Access: httpx.User, Summary: "What you may ask for", Resp: RequestHome{}, Handle: s.handleRequestHome},
		{Method: "GET", Path: "/api/arr/discover", Access: httpx.User, Summary: "Titles to ask for. Query: kind, and term or list (trending, popular, top, soon) with page", Resp: DiscoverPage{}, Handle: s.handleDiscover},
		{Method: "GET", Path: "/api/arr/discover/title", Access: httpx.User, Summary: "One title to ask for, with its seasons. Query: kind, source (tmdb), id", Resp: DiscoverDetail{}, Handle: s.handleDiscoverTitle},
		{Method: "GET", Path: "/api/arr/requests", Access: httpx.User, Summary: "Your requests. Admins see everybody's", Resp: []Request{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			u := auth.From(r.Context())
			l, err := s.requests(r.Context(), `? OR r.user_id = ?`, u.Role == "admin", u.ID)
			if err != nil {
				return err
			}
			for i := range l {
				if l[i].TitleID == nil {
					continue
				}
				t, err := s.titles(r.Context(), u, `t.id = ?`, *l[i].TitleID)
				if err != nil {
					return err
				}
				if len(t) > 0 {
					l[i].ItemID = t[0].ItemID
				}
			}
			return httpx.JSON(w, l)
		}},
		{Method: "POST", Path: "/api/arr/requests", Access: httpx.User, Summary: "Ask for a title", Req: RequestInput{}, Resp: Request{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in RequestInput
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			x, err := s.requestTitle(r.Context(), auth.From(r.Context()), in)
			if err != nil {
				return err
			}
			return httpx.Created(w, x)
		}},
		{Method: "POST", Path: "/api/arr/requests/{id}/answer", Access: httpx.Admin, Summary: "Approve or decline a request", Req: Answer{}, Resp: Request{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in Answer
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			x, err := mine(r)
			if err != nil {
				return err
			}
			if err := s.answer(r.Context(), x, in); err != nil {
				return err
			}
			if x, err = s.request(r.Context(), x.ID); err != nil {
				return err
			}
			return httpx.JSON(w, x)
		}},
		{Method: "DELETE", Path: "/api/arr/requests/{id}", Access: httpx.User, Summary: "Take back a request, or as an admin forget one. The title stays", Handle: func(w http.ResponseWriter, r *http.Request) error {
			x, err := mine(r)
			if err != nil {
				return err
			}
			if auth.From(r.Context()).Role != "admin" && x.Status != "pending" {
				return httpx.Conflict("It has an answer already.")
			}
			if _, err := s.db.ExecContext(r.Context(), `DELETE FROM arr_requests WHERE id = ?`, x.ID); err != nil {
				return err
			}
			s.asked()
			return httpx.NoContent(w)
		}},
		{Method: "GET", Path: "/api/arr/request-limits", Access: httpx.Admin, Summary: "What people may ask for", Resp: RequestSettings{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			c, err := s.requestSettings(r.Context())
			if err != nil {
				return err
			}
			return httpx.JSON(w, c)
		}},
		{Method: "PUT", Path: "/api/arr/request-limits/{user}", Access: httpx.Admin, Summary: "Change what a person may ask for. 0 is everybody without a limit of their own", Req: RequestLimit{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in RequestLimit
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			for _, n := range in.Limits {
				if n < 0 {
					return httpx.BadRequest("Use 0 or a higher number.")
				}
			}
			noNulls(&in)
			ctx := r.Context()
			if r.PathValue("user") == "0" {
				if err := settings.Set(ctx, s.db, requestKey, in); err != nil {
					return err
				}
				return httpx.NoContent(w)
			}
			res, err := s.db.ExecContext(ctx, `INSERT INTO arr_request_limits (user_id, data) SELECT id, ? FROM users WHERE id = ? ON CONFLICT DO UPDATE SET data = excluded.data`, toJSON(in), r.PathValue("user"))
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				return errors.Join(err, httpx.NotFound("That person was not found."))
			}
			return httpx.NoContent(w)
		}},
		{Method: "DELETE", Path: "/api/arr/request-limits/{user}", Access: httpx.Admin, Summary: "Give a person the general limit again", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if _, err := s.db.ExecContext(r.Context(), `DELETE FROM arr_request_limits WHERE user_id = ?`, r.PathValue("user")); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
}
