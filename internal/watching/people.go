package watching

import (
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// Person is someone else who may watch a title.
type Person struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"` // used Video Plus in the last few minutes
}

// Invite asks someone to watch together.
type Invite struct {
	Code  string `json:"code"`
	From  string `json:"from"`
	Title string `json:"title"`
}

type InviteInput struct {
	UserID int64 `json:"userId"`
}

const (
	onlineFor  = 5 * time.Minute
	inviteLife = 30 * time.Minute
)

// Invites live in memory, like the rooms they lead to.
type invites struct {
	mu   sync.Mutex
	list map[int64]map[string]sentInvite // by the person asked, then room
}

type sentInvite struct {
	Invite
	item int64
	at   time.Time
}

func (s *service) peopleRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/watching/people/{id}", Access: httpx.User, Summary: "Who else may watch this title, and who is around", Resp: []Person{}, Handle: s.handlePeople},
		{Method: "POST", Path: "/api/watching/together/{code}/invite", Access: httpx.User, Summary: "Ask someone to join a group", Req: InviteInput{}, Handle: s.handleInvite},
		{Method: "GET", Path: "/api/watching/invites", Access: httpx.User, Summary: "Groups you were asked to join", Resp: []Invite{}, Handle: s.handleInvites},
	}
}

// people lists the accounts that the item's library is open to. A closed
// library says nothing about who may see it.
func (s *service) people(r *http.Request, item int64) ([]Person, error) {
	rows, err := s.DB.QueryContext(r.Context(), `SELECT u.id, u.name, EXISTS (SELECT 1 FROM sessions s WHERE s.user_id = u.id AND s.last_seen_at > ?)
		FROM items i JOIN libraries l ON l.id = i.library_id AND l.closed = 0 JOIN users u ON u.id <> ?
			AND (l.owner_id IS NULL AND (u.role = 'admin' OR u.all_libraries = 1) OR l.owner_id = u.id
				OR EXISTS (SELECT 1 FROM user_libraries x WHERE x.user_id = u.id AND x.library_id = l.id))
		WHERE i.id = ? ORDER BY u.name`, time.Now().Add(-onlineFor).UnixMilli(), auth.From(r.Context()).ID, item)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Person{}
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.ID, &p.Name, &p.Online); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *service) handlePeople(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.Library.Item(r.Context(), auth.From(r.Context()), id); err != nil {
		return err
	}
	out, err := s.people(r, id)
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleInvite(w http.ResponseWriter, r *http.Request) error {
	x, err := s.join(r)
	if err != nil {
		return err
	}
	var in InviteInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	s.rooms.mu.Lock()
	item := x.ItemID
	s.rooms.mu.Unlock()
	u := auth.From(r.Context())
	shown, err := s.Library.Item(r.Context(), u, item)
	if err != nil {
		return err
	}
	may, err := s.people(r, item)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(may, func(p Person) bool { return p.ID == in.UserID }) {
		return httpx.BadRequest("This title is not shared with that person.")
	}
	title := shown.Title
	if shown.ParentTitle != "" {
		title = shown.ParentTitle + " · " + title
	}
	s.invites.mu.Lock()
	defer s.invites.mu.Unlock()
	if s.invites.list == nil {
		s.invites.list = map[int64]map[string]sentInvite{}
	}
	if s.invites.list[in.UserID] == nil {
		s.invites.list[in.UserID] = map[string]sentInvite{}
	}
	s.invites.list[in.UserID][x.Code] = sentInvite{Invite{x.Code, u.Name, title}, item, time.Now()}
	return httpx.NoContent(w)
}

func (s *service) handleInvites(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	s.invites.mu.Lock()
	mine := s.invites.list[u.ID]
	maps.DeleteFunc(mine, func(_ string, i sentInvite) bool { return time.Since(i.at) > inviteLife })
	list := slices.Collect(maps.Values(mine))
	s.invites.mu.Unlock()
	out := []Invite{}
	for _, i := range list {
		// An account's limits still apply to what is named.
		if _, err := s.Library.Item(r.Context(), u, i.item); err == nil {
			out = append(out, i.Invite)
		}
	}
	return httpx.JSON(w, out)
}
