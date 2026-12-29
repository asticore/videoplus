// Package logbuf keeps the latest log lines in memory, with secrets taken out,
// so that an admin can read them in the web app.
package logbuf

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const keep = 500

// Handler passes records on to another handler and remembers them.
type Handler struct {
	next, mine slog.Handler
	ring       *ring
}

type ring struct {
	mu    sync.Mutex
	lines []string
}

// New wraps next. The kept lines follow the same level as next.
func New(next slog.Handler) *Handler {
	r := &ring{}
	return &Handler{next: next, ring: r, mine: slog.NewTextHandler(r, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: redactAttr})}
}

// Lines returns the kept lines, oldest first.
func (h *Handler) Lines() []string {
	h.ring.mu.Lock()
	defer h.ring.mu.Unlock()
	return append([]string{}, h.ring.lines...)
}

func (h *Handler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	return errors.Join(h.next.Handle(ctx, r), h.mine.Handle(ctx, r.Clone()))
}

func (h *Handler) WithAttrs(a []slog.Attr) slog.Handler {
	return &Handler{next: h.next.WithAttrs(a), mine: h.mine.WithAttrs(a), ring: h.ring}
}

func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{next: h.next.WithGroup(name), mine: h.mine.WithGroup(name), ring: h.ring}
}

// Write takes one finished line from the text handler.
func (r *ring) Write(p []byte) (int, error) {
	line := redact(strings.TrimRight(string(p), "\n"))
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lines = append(r.lines, line); len(r.lines) > keep {
		r.lines = slices.Delete(r.lines, 0, len(r.lines)-keep)
	}
	return len(p), nil
}

var secretKey = regexp.MustCompile(`(?i)password|passwd|token|secret|api_?key|passkey|setup code|cookie|authorization|^pin$|^key$`)

func redactAttr(_ []string, a slog.Attr) slog.Attr {
	if secretKey.MatchString(a.Key) {
		return slog.String(a.Key, hidden)
	}
	return a
}

const hidden = "[hidden]"

var secretText = []struct {
	find *regexp.Regexp
	with string
}{
	// A name and password in an address.
	{regexp.MustCompile(`(://)[^/\s"\\]*@`), "${1}" + hidden + "@"},
	// Everything after the ? of an address, where keys usually are.
	{regexp.MustCompile(`((?:https?|wss?|udp)://[^\s"\\?]*\?|magnet:\?)[^\s"\\]*`), "${1}" + hidden},
	// Long codes in the path of an address, such as a tracker passkey.
	{regexp.MustCompile(`((?:https?|udp)://[^\s"\\]*/)[A-Za-z0-9_-]{20,}`), "${1}" + hidden},
	{regexp.MustCompile(`(?i)\b(api_?key|token|passkey|password|secret|pin|sid)(=|%3D)[^\s&"\\]+`), "${1}${2}" + hidden},
	{regexp.MustCompile(`(?i)\b(bearer) [^\s"\\]+`), "${1} " + hidden},
}

func redact(s string) string {
	for _, r := range secretText {
		s = r.find.ReplaceAllString(s, r.with)
	}
	return s
}
