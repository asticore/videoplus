package network

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/asticore/videoplus/internal/db"
)

// PushAfter is how long a change of place waits, so that a film being played
// is sent now and then and not at every report.
var PushAfter = 30 * time.Second

const (
	// perSend keeps one request well under the size a server accepts.
	perSend = 200
	// giveUp is how long history waits for a server that never takes it.
	giveUp = 90 * 24 * time.Hour
)

// played says that a place changed. It never blocks.
func (s *service) played() {
	select {
	case s.watched <- struct{}{}:
	default:
	}
}

// others are the servers on an account except this one.
func (s *service) others(ctx context.Context, p Profile) ([]Server, error) {
	me, err := s.me(ctx)
	if err != nil {
		return nil, err
	}
	var out []Server
	for _, r := range p.Servers {
		to, err := server(r)
		if err != nil || to.ID == me {
			continue
		}
		if newer, _, err := s.known(ctx, to.ID); err == nil && newer.Seq > to.Seq {
			to = newer
		}
		out = append(out, to)
	}
	return out, nil
}

// queue keeps titles for other servers until they take them.
func (s *service) queue(ctx context.Context, profile string, to []Server, list []Watched) error {
	for _, w := range list {
		raw, err := json.Marshal(w.Keys)
		if err != nil {
			return err
		}
		for _, v := range to {
			if _, err := s.DB.ExecContext(ctx, `INSERT INTO network_outbox (profile_id, server_id, key, keys, position, length, completed, updated_at, queued_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT DO UPDATE SET keys = excluded.keys, position = excluded.position, length = excluded.length, completed = excluded.completed, updated_at = excluded.updated_at, queued_at = excluded.queued_at
				WHERE excluded.updated_at >= network_outbox.updated_at`,
				profile, v.ID, w.Keys[0], string(raw), w.Position, w.Length, w.Completed, w.UpdatedAt, db.Now()); err != nil {
				return err
			}
		}
	}
	return nil
}

// queueAll queues everything an account watched here, for all its other
// servers or for one of them.
func (s *service) queueAll(ctx context.Context, user int64, only string) error {
	p, _, err := s.profileOf(ctx, user)
	if noRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	to, err := s.others(ctx, p)
	if err != nil {
		return err
	}
	if only != "" {
		for _, v := range to {
			if v.ID == only {
				to = []Server{v}
			}
		}
	}
	list, err := s.history(ctx, user, 0, -1)
	if err != nil {
		return err
	}
	return s.queue(ctx, p.ID, to, list)
}

// removing runs before an admin deletes an account, so that the person keeps
// their history on their other servers.
func (s *service) removing(ctx context.Context, user int64) {
	if err := s.queueAll(ctx, user, ""); err != nil {
		s.Log.Error("could not keep the history of a removed account for the other servers", "error", err)
	}
	s.played()
}

// collect moves changed places into the queue.
func (s *service) collect(ctx context.Context) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT user_id, item_id FROM network_changed`)
	if err != nil {
		return err
	}
	var list [][2]int64
	for rows.Next() {
		var c [2]int64
		if err := rows.Scan(&c[0], &c[1]); err != nil {
			rows.Close()
			return err
		}
		list = append(list, c)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, c := range list {
		// Forgotten first, so that a change made meanwhile is noted again.
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM network_changed WHERE user_id = ? AND item_id = ?`, c[0], c[1]); err != nil {
			return err
		}
		p, _, err := s.profileOf(ctx, c[0])
		if noRows(err) {
			continue
		}
		if err != nil {
			return err
		}
		to, err := s.others(ctx, p)
		if err != nil {
			return err
		}
		w, err := s.watchedItem(ctx, c[0], c[1])
		if err != nil {
			return err
		}
		if err := s.queue(ctx, p.ID, to, w); err != nil {
			return err
		}
	}
	return nil
}

// push sends what is queued and reports whether any is left.
func (s *service) push(ctx context.Context) (bool, error) {
	if err := s.collect(ctx); err != nil {
		return true, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT profile_id, server_id FROM network_outbox`)
	if err != nil {
		return true, err
	}
	var pairs [][2]string
	for rows.Next() {
		var v [2]string
		if err := rows.Scan(&v[0], &v[1]); err != nil {
			rows.Close()
			return true, err
		}
		pairs = append(pairs, v)
	}
	if err := rows.Close(); err != nil {
		return true, err
	}
	var failed error
	for _, v := range pairs {
		failed = errors.Join(failed, s.pushTo(ctx, v[0], v[1]))
	}
	var left bool
	err = s.DB.QueryRowContext(ctx, `SELECT count(*) > 0 FROM network_outbox`).Scan(&left)
	return left, errors.Join(failed, err)
}

func (s *service) pushTo(ctx context.Context, profileID, serverID string) error {
	drop := func() error {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM network_outbox WHERE profile_id = ? AND server_id = ?`, profileID, serverID)
		return err
	}
	p, m, err := s.read(ctx, `SELECT doc FROM network_profiles WHERE id = ?`, profileID)
	if noRows(err) || err == nil && p.Deleted {
		return drop()
	}
	if err != nil {
		return err
	}
	all, err := s.others(ctx, p)
	if err != nil {
		return err
	}
	var to *Server
	for i := range all {
		if all[i].ID == serverID {
			to = &all[i]
		}
	}
	if to == nil {
		return drop()
	}
	for {
		list, err := s.queued(ctx, profileID, serverID)
		if err != nil || len(list) == 0 {
			return err
		}
		// Since is the end of time, so the answer carries no history back.
		if _, err := s.send(ctx, *to, "peer/sync", ask{Profile: profileID, Since: math.MaxInt64, Doc: &m, History: list}); err != nil {
			_, e := s.DB.ExecContext(ctx, `DELETE FROM network_outbox WHERE profile_id = ? AND server_id = ? AND queued_at < ?`, profileID, serverID, db.Now()-giveUp.Milliseconds())
			return errors.Join(err, e)
		}
		for _, w := range list {
			// A newer place may have been queued while this one was on its way.
			if _, err := s.DB.ExecContext(ctx, `DELETE FROM network_outbox WHERE profile_id = ? AND server_id = ? AND key = ? AND updated_at <= ?`, profileID, serverID, w.Keys[0], w.UpdatedAt); err != nil {
				return err
			}
		}
	}
}

func (s *service) queued(ctx context.Context, profileID, serverID string) ([]Watched, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT keys, position, length, completed, updated_at FROM network_outbox
		WHERE profile_id = ? AND server_id = ? ORDER BY updated_at LIMIT ?`, profileID, serverID, perSend)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Watched
	for rows.Next() {
		var w Watched
		var raw string
		if err := rows.Scan(&raw, &w.Position, &w.Length, &w.Completed, &w.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &w.Keys); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
