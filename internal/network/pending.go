package network

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
)

// RetryEvery is how often a change waits for a server that is off. Nothing runs
// while no change is waiting.
var RetryEvery = time.Minute

// deliver sends an account change, and forgets it once the other server has it
// or refuses it.
func (s *service) deliver(ctx context.Context, to Server, profile string, m Signed) {
	err := s.call(ctx, to, "peer/profile", m, nil)
	var said *httpx.Error
	if err != nil && (!errors.As(err, &said) || said.Status == http.StatusServiceUnavailable || said.Status == http.StatusTooManyRequests) {
		s.Log.Debug("a server will get an account change later", "error", err)
		select {
		case s.retry <- struct{}{}:
		default:
		}
		return
	}
	// A newer change may be waiting by now, and that one stays.
	if now, _, err := s.read(ctx, `SELECT doc FROM network_profiles WHERE id = ?`, profile); err == nil {
		if sent, err := profileAt(m); err == nil && now.Seq > sent {
			return
		}
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM network_pending WHERE profile_id = ? AND server_id = ?`, profile, to.ID); err != nil {
		s.Log.Error("could not forget a sent account change", "error", err)
	}
}

func profileAt(m Signed) (int64, error) {
	var p Profile
	err := json.Unmarshal(m.Body, &p)
	return p.Seq, err
}

// resend tries every waiting change and reports whether any is left.
func (s *service) resend(ctx context.Context) (bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT q.profile_id, q.server_id, p.doc FROM network_pending q JOIN network_profiles p ON p.id = q.profile_id`)
	if err != nil {
		return false, err
	}
	type waiting struct{ profile, server, doc string }
	var list []waiting
	for rows.Next() {
		var w waiting
		if err := rows.Scan(&w.profile, &w.server, &w.doc); err != nil {
			rows.Close()
			return false, err
		}
		list = append(list, w)
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	for _, w := range list {
		var m Signed
		if err := json.Unmarshal([]byte(w.doc), &m); err != nil {
			return false, err
		}
		to, _, err := s.known(ctx, w.server)
		if err != nil {
			// A server known only from the account itself.
			p, e := profile(m)
			if e != nil {
				return false, e
			}
			for _, r := range p.Servers {
				if v, e := server(r); e == nil && v.ID == w.server {
					to, err = v, nil
				}
			}
		}
		if err == nil {
			s.deliver(ctx, to, w.profile, m)
		}
	}
	var left bool
	err = s.DB.QueryRowContext(ctx, `SELECT count(*) > 0 FROM network_pending`).Scan(&left)
	return left, err
}
