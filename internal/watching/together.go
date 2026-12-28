package watching

import (
	"crypto/rand"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// Room is a group watching the same thing. Rooms live in memory, so a restart
// ends them.
type Room struct {
	Code    string `json:"code"`
	ItemID  int64  `json:"itemId"`
	Playing bool   `json:"playing"`
	// Position is where the video is now, in milliseconds.
	Position int64    `json:"position"`
	Revision int64    `json:"revision"`
	People   []string `json:"people"`
}

type RoomInput struct {
	ItemID   int64 `json:"itemId"`
	Playing  bool  `json:"playing"`
	Position int64 `json:"position"`
}

type room struct {
	Room
	at      time.Time // when Position was set
	seen    map[string]time.Time
	changed chan struct{} // closed and replaced on every change
}

type rooms struct {
	mu   sync.Mutex
	list map[string]*room
}

func newRooms() *rooms { return &rooms{list: map[string]*room{}} }

const (
	roomIdle   = 6 * time.Hour
	personIdle = time.Minute
	maxRooms   = 200
	longPoll   = 25 * time.Second
)

// view is the room as of now. Call it with the lock held.
func (x *room) view() Room {
	v := x.Room
	if v.Playing {
		v.Position += time.Since(x.at).Milliseconds()
	}
	maps.DeleteFunc(x.seen, func(_ string, t time.Time) bool { return time.Since(t) > personIdle })
	v.People = slices.Sorted(maps.Keys(x.seen))
	return v
}

func (s *service) togetherRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/watching/together", Access: httpx.User, Summary: "Start watching together. Share the code", Req: RoomInput{}, Resp: Room{}, Handle: s.handleNewRoom},
		{Method: "GET", Path: "/api/watching/together/{code}", Access: httpx.User, Summary: "The room. With ?revision=, waits for a change", Resp: Room{}, Handle: s.handleRoom},
		{Method: "PUT", Path: "/api/watching/together/{code}", Access: httpx.User, Summary: "Play, pause, seek or change title for everyone", Req: RoomInput{}, Resp: Room{}, Handle: s.handleSetRoom},
	}
}

func (s *service) handleNewRoom(w http.ResponseWriter, r *http.Request) error {
	var in RoomInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u := auth.From(r.Context())
	if _, err := s.Library.Item(r.Context(), u, in.ItemID); err != nil {
		return err
	}
	s.rooms.mu.Lock()
	defer s.rooms.mu.Unlock()
	maps.DeleteFunc(s.rooms.list, func(_ string, x *room) bool { return time.Since(x.at) > roomIdle })
	if len(s.rooms.list) >= maxRooms {
		return httpx.TooMany("Too many groups are watching. Try again later.")
	}
	x := &room{Room: Room{Code: rand.Text()[:6], ItemID: in.ItemID, Playing: in.Playing, Position: max(0, in.Position), Revision: 1},
		at: time.Now(), seen: map[string]time.Time{u.Name: time.Now()}, changed: make(chan struct{})}
	s.rooms.list[x.Code] = x
	return httpx.Created(w, x.view())
}

// join finds the room and checks that this user may watch what it shows.
func (s *service) join(r *http.Request) (*room, error) {
	u := auth.From(r.Context())
	s.rooms.mu.Lock()
	x, ok := s.rooms.list[r.PathValue("code")]
	var item int64
	if ok {
		item = x.ItemID
	}
	s.rooms.mu.Unlock()
	if !ok {
		return nil, httpx.NotFound("That group has ended. Start a new one.")
	}
	if _, err := s.Library.Item(r.Context(), u, item); err != nil {
		return nil, httpx.Forbidden("The group is watching something that is not shared with you.")
	}
	s.rooms.mu.Lock()
	x.seen[u.Name] = time.Now()
	s.rooms.mu.Unlock()
	return x, nil
}

func (s *service) handleRoom(w http.ResponseWriter, r *http.Request) error {
	x, err := s.join(r)
	if err != nil {
		return err
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	s.rooms.mu.Lock()
	changed, revision := x.changed, x.Revision
	s.rooms.mu.Unlock()
	if since == revision {
		select {
		case <-changed:
		case <-r.Context().Done():
			return nil
		case <-time.After(longPoll):
		}
	}
	if _, err := s.join(r); err != nil {
		return err
	}
	s.rooms.mu.Lock()
	defer s.rooms.mu.Unlock()
	return httpx.JSON(w, x.view())
}

func (s *service) handleSetRoom(w http.ResponseWriter, r *http.Request) error {
	x, err := s.join(r)
	if err != nil {
		return err
	}
	var in RoomInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if _, err := s.Library.Item(r.Context(), auth.From(r.Context()), in.ItemID); err != nil {
		return err
	}
	s.rooms.mu.Lock()
	defer s.rooms.mu.Unlock()
	x.ItemID, x.Playing, x.Position, x.at = in.ItemID, in.Playing, max(0, in.Position), time.Now()
	x.Revision++
	close(x.changed)
	x.changed = make(chan struct{})
	return httpx.JSON(w, x.view())
}
