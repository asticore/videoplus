package watching

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
)

// List is a collection, shared by everyone and kept by admins, or a playlist,
// which belongs to one person.
type List struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`  // collection, playlist
	Count int    `json:"count"` // of the titles you can see
	First int64  `json:"first"` // for its picture, 0 when empty
	// Rules choose the titles of a list that fills itself. It is null for a list
	// that people fill.
	Rules *library.Query `json:"rules"`
}

type ListDetail struct {
	List
	Editable bool           `json:"editable"`
	Items    []library.Item `json:"items"`
}

type ListInput struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // cannot be changed later
	// Rules make a list that fills itself. One that people fill cannot get them
	// later, nor lose them.
	Rules *library.Query `json:"rules"`
}

// OrderInput is the whole list in its new order, or the titles to add to it.
type OrderInput struct {
	Items []int64 `json:"items"`
}

// Mine is what you have said about one item.
type Mine struct {
	Watchlist bool    `json:"watchlist"`
	Rating    int     `json:"rating"` // 1 to 10, 0 for none
	Lists     []int64 `json:"lists"`  // that hold it, of those you may change
}

type MineInput struct {
	Watchlist *bool `json:"watchlist"`
	Rating    *int  `json:"rating"`
}

type Home struct {
	Watchlist   []library.Item `json:"watchlist"`
	Recommended []library.Item `json:"recommended"`
}

func (s *service) listRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/watching/home", Access: httpx.User, Summary: "Your watchlist and titles you may like", Resp: Home{}, Handle: s.handleHome},
		{Method: "GET", Path: "/api/watching/lists", Access: httpx.User, Summary: "Collections and your playlists", Resp: []List{}, Handle: s.handleLists},
		{Method: "POST", Path: "/api/watching/lists", Access: httpx.User, Summary: "Make a playlist, or a collection if you are an admin", Req: ListInput{}, Resp: List{}, Handle: s.handleNewList},
		{Method: "GET", Path: "/api/watching/lists/{id}", Access: httpx.User, Summary: "One list and its titles", Resp: ListDetail{}, Handle: s.handleList},
		{Method: "PUT", Path: "/api/watching/lists/{id}", Access: httpx.User, Summary: "Rename a list, or change what a list that fills itself holds", Req: ListInput{}, Handle: s.handleChangeList},
		{Method: "DELETE", Path: "/api/watching/lists/{id}", Access: httpx.User, Summary: "Delete a list. Titles and files are not touched", Handle: s.handleDeleteList},
		{Method: "POST", Path: "/api/watching/lists/{id}/items", Access: httpx.User, Summary: "Add many titles to a list", Req: OrderInput{}, Handle: s.handleAddMany},
		{Method: "PUT", Path: "/api/watching/lists/{id}/order", Access: httpx.User, Summary: "Put a list in a new order", Req: OrderInput{}, Handle: s.handleOrder},
		{Method: "PUT", Path: "/api/watching/lists/{id}/items/{item}", Access: httpx.User, Summary: "Add a title to a list", Handle: s.handleAdd},
		{Method: "DELETE", Path: "/api/watching/lists/{id}/items/{item}", Access: httpx.User, Summary: "Take a title off a list", Handle: s.handleRemove},
		{Method: "GET", Path: "/api/watching/items/{id}", Access: httpx.User, Summary: "Your watchlist, rating and lists for a title", Resp: Mine{}, Handle: s.handleMine},
		{Method: "PUT", Path: "/api/watching/items/{id}", Access: httpx.User, Summary: "Rate a title or put it on your watchlist", Req: MineInput{}, Handle: s.handleSetMine},
	}
}

// reachable is the SQL for lists this user may see: shared ones and their own.
const reachable = `(owner_id IS NULL OR owner_id = ?) AND kind IN ('collection','playlist')`

func editable(u auth.User, owner *int64) bool {
	if owner == nil {
		return u.Admin()
	}
	return *owner == u.ID
}

// list finds a list the user may see, and whether they may change it.
func (s *service) list(ctx context.Context, u auth.User, id int64) (List, bool, error) {
	l := List{ID: id}
	var owner *int64
	var rules string
	err := s.DB.QueryRowContext(ctx, `SELECT name, kind, owner_id, rules FROM collections WHERE id = ? AND `+reachable, id, u.ID).Scan(&l.Name, &l.Kind, &owner, &rules)
	if errors.Is(err, sql.ErrNoRows) {
		return l, false, httpx.NotFound("That list was not found.")
	}
	if err == nil && rules != "" {
		err = json.Unmarshal([]byte(rules), &l.Rules)
	}
	return l, editable(u, owner), err
}

// fill returns the titles of a list. One that fills itself shows each person
// only what they may see, by their own plays and ratings.
func (s *service) fill(ctx context.Context, u auth.User, l List) ([]library.Item, error) {
	if l.Rules != nil {
		return s.Library.Find(ctx, u, *l.Rules, 2000)
	}
	return s.listItems(ctx, u, l.ID)
}

// named checks the name and rules of a list.
func (s *service) named(u auth.User, in *ListInput) (rules string, err error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 200 {
		return "", httpx.BadRequest("Give the list a name.")
	}
	if in.Rules == nil {
		return "", nil
	}
	if in.Kind == "collection" {
		u.Role = auth.RoleMember // everyone sees it, so it cannot use what only admins may see
	}
	if err := s.Library.Check(u, *in.Rules); err != nil {
		return "", err
	}
	raw, err := json.Marshal(in.Rules)
	return string(raw), err
}

func (s *service) listItems(ctx context.Context, u auth.User, id int64) ([]library.Item, error) {
	list, err := ids(ctx, s.DB, `SELECT item_id FROM collection_items WHERE collection_id = ? ORDER BY position LIMIT 2000`, id)
	if err != nil {
		return nil, err
	}
	return s.Library.Select(ctx, u, list)
}

func (s *service) handleLists(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	list, err := ids(ctx, s.DB, `SELECT id FROM collections WHERE `+reachable+` ORDER BY kind, name COLLATE NOCASE`, u.ID)
	if err != nil {
		return err
	}
	out := []List{}
	for _, id := range list {
		l, _, err := s.list(ctx, u, id)
		if err != nil {
			return err
		}
		items, err := s.fill(ctx, u, l)
		if err != nil {
			return err
		}
		if l.Count = len(items); l.Count > 0 {
			l.First = items[0].ID
		}
		out = append(out, l)
	}
	return httpx.JSON(w, out)
}

func (s *service) handleNewList(w http.ResponseWriter, r *http.Request) error {
	var in ListInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u := auth.From(r.Context())
	var owner *int64
	switch in.Kind {
	case "playlist":
		owner = &u.ID
	case "collection":
		if !u.Admin() {
			return httpx.Forbidden("Only an admin can make a collection. Make a playlist instead.")
		}
	default:
		return httpx.BadRequest("Choose a playlist or a collection.")
	}
	rules, err := s.named(u, &in)
	if err != nil {
		return err
	}
	l := List{Name: in.Name, Kind: in.Kind, Rules: in.Rules}
	err = s.DB.QueryRowContext(r.Context(), `INSERT INTO collections (owner_id, name, kind, rules, created_at) VALUES (?, ?, ?, ?, ?) RETURNING id`,
		owner, l.Name, l.Kind, rules, db.Now()).Scan(&l.ID)
	if err != nil {
		return err
	}
	return httpx.Created(w, l)
}

func (s *service) handleList(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	var d ListDetail
	if d.List, d.Editable, err = s.list(ctx, u, id); err != nil {
		return err
	}
	if d.Items, err = s.fill(ctx, u, d.List); err != nil {
		return err
	}
	if d.Count = len(d.Items); d.Count > 0 {
		d.First = d.Items[0].ID
	}
	return httpx.JSON(w, d)
}

// own returns the list in the path if this user may change it.
func (s *service) own(r *http.Request) (List, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return List{}, err
	}
	l, ok, err := s.list(r.Context(), auth.From(r.Context()), id)
	if err == nil && !ok {
		err = httpx.Forbidden("Only an admin can change a collection.")
	}
	return l, err
}

// change is own for changes to what is on the list.
func (s *service) change(r *http.Request) (int64, error) {
	l, err := s.own(r)
	if err == nil && l.Rules != nil {
		err = httpx.BadRequest("This list fills itself. Change its filters instead.")
	}
	return l.ID, err
}

func (s *service) handleChangeList(w http.ResponseWriter, r *http.Request) error {
	l, err := s.own(r)
	if err != nil {
		return err
	}
	var in ListInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	in.Kind = l.Kind
	if l.Rules == nil && in.Rules != nil {
		return httpx.BadRequest("People fill this list, so it cannot have filters. Make a new list instead.")
	}
	if in.Rules == nil {
		in.Rules = l.Rules
	}
	rules, err := s.named(auth.From(r.Context()), &in)
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(r.Context(), `UPDATE collections SET name = ?, rules = ? WHERE id = ?`, in.Name, rules, l.ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleDeleteList(w http.ResponseWriter, r *http.Request) error {
	l, err := s.own(r)
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM collections WHERE id = ?`, l.ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleOrder(w http.ResponseWriter, r *http.Request) error {
	id, err := s.change(r)
	if err != nil {
		return err
	}
	var in OrderInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	err = db.Tx(r.Context(), s.DB, func(tx *sql.Tx) error {
		// Titles not named, such as ones you cannot see, keep their order after these.
		if _, err := tx.ExecContext(r.Context(), `UPDATE collection_items SET position = position + 1000000 WHERE collection_id = ?`, id); err != nil {
			return err
		}
		for n, item := range in.Items {
			if _, err := tx.ExecContext(r.Context(), `UPDATE collection_items SET position = ? WHERE collection_id = ? AND item_id = ?`, n, id, item); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) add(ctx context.Context, list, item int64) error {
	_, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO collection_items (collection_id, item_id, position)
		SELECT ?1, ?2, coalesce(max(position), -1) + 1 FROM collection_items WHERE collection_id = ?1`, list, item)
	return err
}

func (s *service) handleAdd(w http.ResponseWriter, r *http.Request) error {
	id, err := s.change(r)
	if err != nil {
		return err
	}
	item, err := httpx.ID(r, "item")
	if err != nil {
		return err
	}
	if _, err := s.Library.Item(r.Context(), auth.From(r.Context()), item); err != nil {
		return err
	}
	if err := s.add(r.Context(), id, item); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleAddMany(w http.ResponseWriter, r *http.Request) error {
	id, err := s.change(r)
	if err != nil {
		return err
	}
	var in OrderInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if len(in.Items) == 0 || len(in.Items) > 2000 {
		return httpx.BadRequest("Choose from 1 to 2000 titles to add to a list.")
	}
	items, err := s.Library.Select(r.Context(), auth.From(r.Context()), in.Items)
	if err != nil {
		return err
	}
	for _, i := range items {
		if err := s.add(r.Context(), id, i.ID); err != nil {
			return err
		}
	}
	return httpx.NoContent(w)
}

func (s *service) handleRemove(w http.ResponseWriter, r *http.Request) error {
	id, err := s.change(r)
	if err != nil {
		return err
	}
	item, err := httpx.ID(r, "item")
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM collection_items WHERE collection_id = ? AND item_id = ?`, id, item); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// The watchlist is a list of its own kind, one for each person.
func (s *service) watchlist(ctx context.Context, user int64, create bool) (int64, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx, `SELECT id FROM collections WHERE owner_id = ? AND kind = 'watchlist' ORDER BY id LIMIT 1`, user).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		if !create {
			return 0, nil
		}
		err = s.DB.QueryRowContext(ctx, `INSERT INTO collections (owner_id, name, kind, created_at) VALUES (?, 'Watchlist', 'watchlist', ?) RETURNING id`,
			user, db.Now()).Scan(&id)
	}
	return id, err
}

// item returns the title in the path if this user may see it.
func (s *service) item(r *http.Request) (library.Item, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return library.Item{}, err
	}
	return s.Library.Item(r.Context(), auth.From(r.Context()), id)
}

func (s *service) handleMine(w http.ResponseWriter, r *http.Request) error {
	it, err := s.item(r)
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	m := Mine{Lists: []int64{}}
	list, err := s.watchlist(ctx, u.ID, false)
	if err != nil {
		return err
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM collection_items WHERE collection_id = ? AND item_id = ?),
		coalesce((SELECT rating FROM watching_ratings WHERE user_id = ? AND item_id = ?), 0)`, list, it.ID, u.ID, it.ID).Scan(&m.Watchlist, &m.Rating); err != nil {
		return err
	}
	holding, err := ids(ctx, s.DB, `SELECT c.id FROM collections c JOIN collection_items x ON x.collection_id = c.id
		WHERE x.item_id = ? AND `+reachable, it.ID, u.ID)
	if err != nil {
		return err
	}
	for _, id := range holding {
		if _, ok, err := s.list(ctx, u, id); err != nil {
			return err
		} else if ok {
			m.Lists = append(m.Lists, id)
		}
	}
	return httpx.JSON(w, m)
}

func (s *service) handleSetMine(w http.ResponseWriter, r *http.Request) error {
	it, err := s.item(r)
	if err != nil {
		return err
	}
	var in MineInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if in.Rating != nil {
		switch n := *in.Rating; {
		case n == 0:
			_, err = s.DB.ExecContext(ctx, `DELETE FROM watching_ratings WHERE user_id = ? AND item_id = ?`, u.ID, it.ID)
		case n >= 1 && n <= 10:
			_, err = s.DB.ExecContext(ctx, `INSERT INTO watching_ratings (user_id, item_id, rating) VALUES (?, ?, ?)
				ON CONFLICT DO UPDATE SET rating = excluded.rating`, u.ID, it.ID, n)
		default:
			return httpx.BadRequest("A rating is from 1 to 10.")
		}
		if err != nil {
			return err
		}
	}
	if in.Watchlist != nil {
		list, err := s.watchlist(ctx, u.ID, true)
		if err != nil {
			return err
		}
		if *in.Watchlist {
			err = s.add(ctx, list, it.ID)
		} else {
			_, err = s.DB.ExecContext(ctx, `DELETE FROM collection_items WHERE collection_id = ? AND item_id = ?`, list, it.ID)
		}
		if err != nil {
			return err
		}
	}
	return httpx.NoContent(w)
}

// recommend picks unwatched titles whose genres match what this person finished
// or rated well. A low rating counts against its genres.
const recommend = `WITH liked(id, weight) AS (
	SELECT coalesce(g.id, p.id, i.id), 1.0 FROM progress pr JOIN items i ON i.id = pr.item_id
		LEFT JOIN items p ON p.id = i.parent_id LEFT JOIN items g ON g.id = p.parent_id
		WHERE pr.user_id = ?1 AND pr.completed = 1
	UNION ALL SELECT item_id, (rating - 5) / 2.0 FROM watching_ratings WHERE user_id = ?1),
taste(genre, weight) AS (
	SELECT t.value, sum(l.weight) FROM (SELECT id, max(min(sum(weight), 3), -3) AS weight FROM liked GROUP BY id) l
		JOIN item_tags t ON t.item_id = l.id AND t.kind = 'genre' GROUP BY t.value)
SELECT i.id FROM items i JOIN item_tags t ON t.item_id = i.id AND t.kind = 'genre' JOIN taste ON taste.genre = t.value
WHERE i.parent_id IS NULL AND i.available = 1 AND i.id NOT IN (SELECT id FROM liked)
	AND NOT EXISTS (SELECT 1 FROM progress pr WHERE pr.user_id = ?1 AND pr.item_id = i.id)
GROUP BY i.id HAVING sum(taste.weight) > 0
ORDER BY sum(taste.weight) / sqrt(count(*)) DESC, i.added_at DESC, i.id LIMIT 200`

func (s *service) handleHome(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	var h Home
	list, err := s.watchlist(ctx, u.ID, false)
	if err != nil {
		return err
	}
	if h.Watchlist, err = s.listItems(ctx, u, list); err != nil {
		return err
	}
	like, err := ids(ctx, s.DB, recommend, u.ID)
	if err != nil {
		return err
	}
	if h.Recommended, err = s.Library.Mixed(ctx, u, like); err != nil {
		return err
	}
	h.Recommended = h.Recommended[:min(len(h.Recommended), 20)]
	return httpx.JSON(w, h)
}
