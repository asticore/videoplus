package voice

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// message is what a screen is told.
type message struct {
	Action string `json:"action"`
	ItemID int64  `json:"itemId,omitempty"`
}

// screen is one browser or app that is listening.
type screen struct {
	name string
	ch   chan message
}

// send passes a command to one screen of an account: the named one, or else
// the one that started listening last.
func (s *service) send(user int64, name string, m message) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.screens[user]
	for i := len(list) - 1; i >= 0; i-- {
		if name != "" && !strings.EqualFold(list[i].name, name) {
			continue
		}
		select {
		case list[i].ch <- m:
			return true
		default:
		}
	}
	return false
}

func (s *service) join(user int64, c *screen) (leave func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.screens[user] = append(s.screens[user], c)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.screens[user] = slices.DeleteFunc(s.screens[user], func(x *screen) bool { return x == c })
		if len(s.screens[user]) == 0 {
			delete(s.screens, user)
		}
	}
}

func (s *service) handleListen(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	name := strings.TrimSpace(r.URL.Query().Get("screen"))
	if name == "" || len(name) > 60 {
		return httpx.BadRequest("Give this screen a name of up to 60 characters.")
	}
	c := &screen{name: name, ch: make(chan message, 8)}
	defer s.join(u.ID, c)()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	flush := http.NewResponseController(w)
	fmt.Fprint(w, ": connected\n\n")
	if err := flush.Flush(); err != nil {
		return err
	}
	tick := time.NewTicker(ping)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-tick.C:
			// The session may have ended since the stream opened.
			if _, ok, err := s.Auth.Authenticate(r); err != nil || !ok {
				return nil
			}
			fmt.Fprint(w, ": ping\n\n")
		case m := <-c.ch:
			raw, err := json.Marshal(m)
			if err != nil {
				return err
			}
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if flush.Flush() != nil {
			return nil
		}
	}
}
