package network

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// This file passes copies along a chain of linked servers, one hop at a time.
// Each server only talks to the ones it is linked to. A server in the middle
// keeps nothing: what it receives goes straight on.
//
// The owner at the far end allows it with ShareInput.Onward, and every owner in
// between with ShareInput.Relay. Relayed requests use the peer/passed paths, so
// an older server, which knows neither choice, refuses them.

// maxLinks is the longest chain, counted in links between servers.
const maxLinks = 4

const (
	maxRoutes = 50
	passed    = "peer/passed/"
)

// Route leads from a server to one further away. Path lists the servers after
// it. An empty Path means the server itself.
type Route struct {
	Path []string `json:"path"`
	Name string   `json:"name"`
}

// Reach is a server that can be copied from through a linked one.
type Reach struct {
	ServerID string   `json:"serverId"` // the linked server to ask
	Route    []string `json:"route"`
	Name     string   `json:"name"`
	Through  string   `json:"through"`
}

// routesFrom asks one linked server what it offers and passes on. via lists the
// servers the question already went through.
func (s *service) routesFrom(ctx context.Context, to Server, via []string) ([]Route, error) {
	path := "peer/routes"
	if len(via) > 0 {
		path = passed + "routes"
	}
	got, err := s.send(ctx, to, path, ask{Via: via})
	return got.Routes, err
}

// onward lists what this server can offer to from.
func (s *service) onward(ctx context.Context, from Server, via []string, in ShareInput) ([]Route, error) {
	var out []Route
	if len(via) > 0 && in.Onward && len(in.Libraries) > 0 {
		out = append(out, Route{Path: []string{}})
	}
	trail := append(slices.Clone(via), from.ID)
	if !in.Relay || len(trail) >= maxLinks {
		return out, nil
	}
	links, err := s.links(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, l := range links {
		if slices.Contains(trail, l.ID) {
			continue
		}
		to, _, err := s.known(ctx, l.ID)
		if err != nil {
			return nil, err
		}
		further, err := s.routesFrom(ctx, to, trail)
		if err != nil {
			s.Log.Debug("could not ask a server what it passes on", "error", err)
			continue
		}
		for _, r := range further {
			next := Route{Path: append([]string{l.ID}, r.Path...), Name: r.Name}
			if len(r.Path) == 0 {
				next.Name = l.Name
			}
			// Keep the shortest way to each server.
			end := next.Path[len(next.Path)-1]
			if !seen[end] && len(out) < maxRoutes {
				seen[end] = true
				out = append(out, next)
			}
		}
	}
	return out, nil
}

func (s *service) handlePeerRoutes(w http.ResponseWriter, r *http.Request) error {
	from, a, in, err := s.giving(w, r, "routes")
	if err != nil {
		return err
	}
	var out answer
	if out.Routes, err = s.onward(r.Context(), from, a.Via, in); err != nil {
		return err
	}
	return s.reply(w, r, out)
}

// handleReach lists the servers behind the linked ones.
func (s *service) handleReach(w http.ResponseWriter, r *http.Request) error {
	if _, err := copier(r); err != nil {
		return err
	}
	ctx := r.Context()
	links, err := s.links(ctx)
	if err != nil {
		return err
	}
	out := []Reach{}
	at := map[string]int{}
	for _, l := range links {
		to, _, err := s.known(ctx, l.ID)
		if err != nil {
			return err
		}
		routes, err := s.routesFrom(ctx, to, nil)
		if err != nil {
			s.Log.Debug("could not ask a server what it passes on", "error", err)
			continue
		}
		for _, x := range routes {
			if len(x.Path) == 0 {
				continue
			}
			reach := Reach{ServerID: l.ID, Route: x.Path, Name: x.Name, Through: l.Name}
			end := x.Path[len(x.Path)-1]
			if i, ok := at[end]; !ok {
				at[end] = len(out)
				out = append(out, reach)
			} else if len(x.Path) < len(out[i].Route) {
				out[i] = reach
			}
		}
	}
	return httpx.JSON(w, out)
}

// next checks that a request may go one server further, and readies it.
func (s *service) next(ctx context.Context, from Server, a ask, in ShareInput) (Server, ask, error) {
	refused := httpx.Forbidden("The owner does not pass that on to your server.")
	if !in.Relay || len(a.Via)+1+len(a.Route) > maxLinks {
		return Server{}, a, refused
	}
	id := a.Route[0]
	me, err := s.me(ctx)
	if err != nil {
		return Server{}, a, err
	}
	via := append(slices.Clone(a.Via), from.ID)
	if id == me || slices.Contains(via, id) {
		return Server{}, a, refused
	}
	to, linked, err := s.known(ctx, id)
	if noRows(err) || err == nil && !linked {
		return to, a, refused
	}
	if err != nil {
		return to, a, err
	}
	a.Route, a.Via = a.Route[1:], via
	return to, a, nil
}

// passOn asks the next server for titles or files and hands its answer back.
func (s *service) passOn(w http.ResponseWriter, r *http.Request, what string, from Server, a ask, in ShareInput) error {
	ctx := r.Context()
	to, a, err := s.next(ctx, from, a, in)
	if err != nil {
		return err
	}
	got, err := s.send(ctx, to, passed+what, a)
	if err != nil {
		return err
	}
	out := answer{Titles: got.Titles, Total: got.Total, Files: got.Files, Source: got.Source}
	if out.Source == "" {
		v, err := server(got.Record)
		if err != nil {
			return err
		}
		out.Source = v.Name
	}
	return s.reply(w, r, out)
}

// passFile fetches a file from the next server and sends it on at once. This
// server's limits apply to it as they do to its own files.
func (s *service) passFile(w http.ResponseWriter, r *http.Request, from Server, a ask, in ShareInput) error {
	if a.File == nil || a.Offset < 0 {
		return httpx.NotFound("That file is no longer there.")
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	to, onward, err := s.next(ctx, from, a, in)
	if err != nil {
		return err
	}
	done, err := s.one(from.ID)
	if err != nil {
		return err
	}
	defer done()
	signed, err := s.envelope(ctx, to, passed+"file", onward)
	if err != nil {
		return err
	}
	res, err := s.open(ctx, s.files, to, passed+"file", signed)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	left := res.ContentLength
	if left < 0 || a.File.Sub != "" && left > maxSub {
		return httpx.BadRequest("%s sent something else than that file.", to.Name)
	}
	quiet := time.AfterFunc(time.Minute, cancel)
	defer quiet.Stop()
	body := reading(func(p []byte) (int, error) {
		n, err := res.Body.Read(p)
		if n > 0 {
			quiet.Reset(time.Minute)
		}
		return n, err
	})
	name := a.File.Rel
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	return s.give(ctx, w, body, name, a.Offset+left, left, in, from.ID, func(now ShareInput) bool { return now.Relay })
}

type reading func([]byte) (int, error)

func (f reading) Read(p []byte) (int, error) { return f(p) }

// one lets each linked server fetch one file at a time, so the limits hold.
func (s *service) one(id string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sending[id] {
		return nil, httpx.Unavailable("Your server is already copying a file from here.")
	}
	s.sending[id] = true
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.sending, id)
	}, nil
}

// give sends the rest of a file within the limits, if it is still allowed.
func (s *service) give(ctx context.Context, w http.ResponseWriter, body io.Reader, name string, size, left int64, in ShareInput, to string, allowed func(ShareInput) bool) error {
	if limit := int64(in.WeekGB) * auth.GB; limit > 0 {
		used, err := s.sent(ctx, to)
		if err != nil {
			return err
		}
		if size > limit {
			return httpx.Forbidden("That file is larger than the %d GB your server may copy in 7 days.", in.WeekGB)
		}
		if used+left > limit {
			return httpx.TooMany("Your server has reached the %d GB it may copy in 7 days.", in.WeekGB)
		}
	}
	row, err := s.startSent(ctx, to, name)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(left, 10))
	if err := s.pour(ctx, w, body, left, in.Mbps, row, to, allowed); err != nil && !errors.Is(err, context.Canceled) {
		s.Log.Debug("a copy to a linked server stopped", "error", err)
	}
	return nil // it has started, so the other side notices a short file itself
}
