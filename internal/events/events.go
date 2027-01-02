// Package events fans live updates out to browsers, webhooks and modules.
package events

import "sync"

// Audience decides which connected users see an event.
type Audience int

const (
	Admins Audience = iota
	Everyone
	// Private is for the server itself: never sent to browsers or webhooks.
	Private
)

// Event is one thing that happened, such as "library.scanned".
type Event struct {
	Type     string   `json:"type"`
	Data     any      `json:"data"`
	Audience Audience `json:"-"`
}

// Notice as an event's Data also sends a notification to the phones and
// computers of the event's audience.
type Notice struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"` // a page of the web app, such as /youtube
	User  int64  `json:"-"`   // with Private, the one account to notify
}

// Hub is safe for concurrent use.
type Hub struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[chan Event]struct{}{}} }

// Publish never blocks. A subscriber that has fallen behind misses events.
func (h *Hub) Publish(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Subscribe returns a channel and a function that ends the subscription.
func (h *Hub) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}
