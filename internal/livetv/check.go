package livetv

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
)

// Checking is how far a look for dead channels has got.
type Checking struct {
	Done  int `json:"done"`
	Total int `json:"total"`

	cancel context.CancelFunc
}

func (s *service) handleCheck(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.source(r.Context(), id); err != nil {
		return err
	}
	select {
	case s.checks <- id:
	default:
		return httpx.TooMany("Too many checks are waiting.")
	}
	return httpx.NoContent(w)
}

func (s *service) handleStopCheck(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.checking[id]; c != nil {
		c.cancel()
	}
	return httpx.NoContent(w)
}

// runChecks starts checks when asked, and every night when that is switched on.
func (s *service) runChecks(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-s.checks:
			s.startCheck(ctx, id)
		case now := <-tick.C:
			night := time.Date(now.Year(), now.Month(), now.Day(), 4, 0, 0, 0, now.Location())
			if set, err := s.settings(ctx); err != nil || !set.NightlyCheck || now.Before(night) || !last.Before(night) {
				continue
			}
			last = now
			rows, err := s.db.QueryContext(ctx, `SELECT id FROM livetv_sources WHERE kind <> 'xmltv'`)
			if err != nil {
				continue
			}
			var ids []int64
			for rows.Next() {
				var id int64
				if rows.Scan(&id) == nil {
					ids = append(ids, id)
				}
			}
			rows.Close()
			for _, id := range ids {
				s.startCheck(ctx, id)
			}
		}
	}
}

func (s *service) startCheck(ctx context.Context, source int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checking[source] != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	c := &Checking{cancel: cancel}
	s.checking[source] = c
	s.wg.Go(func() {
		err := s.check(ctx, source, c)
		cancel()
		s.mu.Lock()
		delete(s.checking, source)
		s.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			s.log.Error("channel check stopped", "error", err)
		}
		s.changed("channels")
	})
}

// check tries every visible channel of a source, one at a time. It never takes a
// connection that somebody needs.
func (s *service) check(ctx context.Context, source int64, c *Checking) error {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.url, CASE t.user_agent WHEN '' THEN x.user_agent ELSE t.user_agent END, t.referrer, CASE x.max_streams WHEN 0 THEN x.found_max ELSE x.max_streams END
		FROM livetv_streams t JOIN livetv_sources x ON x.id = t.source_id JOIN livetv_channels c ON c.id = t.channel_id JOIN livetv_groups g ON g.id = c.group_id
		WHERE t.source_id = ? AND t.missing_at = 0 AND c.hidden = 0 AND g.hidden = 0 ORDER BY t.tried_at, t.id`, source)
	if err != nil {
		return err
	}
	defer rows.Close()
	var list []stream
	for rows.Next() {
		x := stream{source: source}
		if err := rows.Scan(&x.id, &x.url, &x.agent, &x.referrer, &x.limit); err != nil {
			return err
		}
		list = append(list, x)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	s.mu.Lock()
	c.Total = len(list)
	s.mu.Unlock()
	for i := 0; i < len(list); {
		if ctx.Err() != nil {
			return nil
		}
		x := list[i]
		try, cancel := context.WithTimeout(ctx, 12*time.Second)
		s.mu.Lock()
		free := x.limit == 0 || s.inUse(source) < x.limit
		if free {
			s.probes[source] = cancel
		}
		s.mu.Unlock()
		if !free {
			cancel()
			select {
			case <-ctx.Done():
			case <-time.After(30 * time.Second):
			}
			continue
		}
		err := s.probe(try, x)
		interrupted := errors.Is(try.Err(), context.Canceled)
		cancel()
		s.mu.Lock()
		delete(s.probes, source)
		s.mu.Unlock()
		if interrupted {
			// Somebody started watching. Leave them the connection for a moment.
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
			continue
		}
		s.tried(x.id, err)
		i++
		s.mu.Lock()
		c.Done = i
		s.mu.Unlock()
		if i%10 == 0 || i == len(list) {
			s.changed("check")
		}
		// Providers block accounts that ask for channels too quickly.
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
	return nil
}

// probe reports whether an address sends something that looks like video.
func (s *service) probe(ctx context.Context, x stream) error {
	u, err := url.Parse(x.url)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		bin, err := s.media.FFmpeg()
		if err != nil {
			return err
		}
		stderr := new(tail)
		cmd := exec.CommandContext(ctx, bin, append(append([]string{"-hide_banner", "-loglevel", "error", "-nostdin"}, s.receiveArgs(x.url, x, 3)...), "-t", "1", "-f", "null", "-")...)
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			if msg := lastLine(string(*stderr)); msg != "" {
				return errors.New(msg)
			}
			return errors.New("it sent nothing")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, x.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", defaultAgent)
	if x.agent != "" {
		req.Header.Set("User-Agent", oneLine(x.agent))
	}
	if x.referrer != "" {
		req.Header.Set("Referer", oneLine(x.referrer))
	}
	res, err := s.web.Do(req)
	if err != nil {
		return errors.New("could not reach it")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("it answered " + res.Status)
	}
	head := make([]byte, 188*2+1)
	n, err := io.ReadFull(res.Body, head)
	if n == 0 {
		return errors.New("it sent nothing")
	}
	text := strings.TrimSpace(strings.TrimPrefix(string(head[:n]), "\ufeff"))
	switch {
	case strings.HasPrefix(text, "#EXTM3U"):
		return nil
	case strings.HasPrefix(text, "<!") || strings.HasPrefix(strings.ToLower(text), "<html"):
		return errors.New("it sent a web page instead of video")
	case err != nil:
		return errors.New("it stopped after a moment")
	}
	return nil // containers other than MPEG-TS are allowed too
}
