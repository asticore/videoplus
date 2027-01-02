package network

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Watched is where someone is in one title. Keys name the title in ways that
// another server can look up.
type Watched struct {
	Keys      []string `json:"keys"`
	Position  int64    `json:"position"`
	Length    int64    `json:"length"`
	Completed bool     `json:"completed"`
	UpdatedAt int64    `json:"updatedAt"`
}

// batch is how many titles one exchange carries.
const batch = 500

// shared leaves out private and closed libraries, which holds the adult area:
// what is watched there never leaves this server.
const shared = ` FROM items i JOIN libraries l ON l.id = i.library_id AND l.closed = 0 AND l.owner_id IS NULL`

// history lists what an account watched after since, oldest first.
// A limit of -1 lists everything.
func (s *service) history(ctx context.Context, user, since int64, limit int) ([]Watched, error) {
	return s.list(ctx, `p.updated_at > ? ORDER BY p.updated_at LIMIT ?`, user, since, limit)
}

// watchedItem is one title of that history, or nothing if it is not shared.
func (s *service) watchedItem(ctx context.Context, user, item int64) ([]Watched, error) {
	return s.list(ctx, `i.id = ?`, user, item)
}

func (s *service) list(ctx context.Context, where string, user int64, args ...any) ([]Watched, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.id, p.position, p.length, p.completed, p.updated_at`+shared+`
		JOIN progress p ON p.item_id = i.id AND p.user_id = ? WHERE i.type IN ('movie', 'episode') AND `+where, append([]any{user}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, ids := []Watched{}, []int64{}
	for rows.Next() {
		var w Watched
		var id int64
		if err := rows.Scan(&id, &w.Position, &w.Length, &w.Completed, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out, ids = append(out, w), append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, id := range ids {
		if out[i].Keys, err = s.keys(ctx, id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// keys names a movie, or an episode by its show and numbers.
func (s *service) keys(ctx context.Context, id int64) ([]string, error) {
	var kind, title string
	var year, show int64
	var season, number sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT i.type, i.title, i.year, i.season, i.number, coalesce(up.parent_id, i.parent_id, i.id)
		FROM items i LEFT JOIN items up ON up.id = i.parent_id WHERE i.id = ?`, id).Scan(&kind, &title, &year, &season, &number, &show)
	if err != nil {
		return nil, err
	}
	suffix := ""
	if kind == "episode" {
		suffix = "|" + strconv.FormatInt(season.Int64, 10) + "|" + strconv.FormatInt(number.Int64, 10)
		if err := s.DB.QueryRowContext(ctx, `SELECT title, year FROM items WHERE id = ?`, show).Scan(&title, &year); err != nil {
			return nil, err
		}
	} else {
		show = id
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT source, value FROM item_external_ids WHERE item_id = ? ORDER BY source`, show)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var source, value string
		if err := rows.Scan(&source, &value); err != nil {
			return nil, err
		}
		out = append(out, kind+"|"+source+"|"+value+suffix)
	}
	return append(out, kind+"|name|"+strings.ToLower(title)+"|"+strconv.FormatInt(year, 10)+suffix), rows.Err()
}

// find looks up a title here by one of its keys.
func (s *service) find(ctx context.Context, key string) (int64, error) {
	f := strings.Split(key, "|")
	if len(f) < 4 && !(len(f) == 3 && f[0] == "movie") {
		return 0, sql.ErrNoRows
	}
	var by string
	var args []any
	if f[1] == "name" {
		by, args = `lower(t.title) = ? AND t.year = ?`, []any{f[2], f[3]}
	} else {
		by, args = `t.id IN (SELECT item_id FROM item_external_ids WHERE source = ? AND value = ?)`, []any{f[1], f[2]}
	}
	var query string
	switch {
	case f[0] == "movie":
		query = `SELECT i.id` + shared + ` JOIN items t ON t.id = i.id WHERE i.type = 'movie' AND ` + by
	case f[0] == "episode" && len(f) >= 5:
		query = `SELECT i.id` + shared + ` LEFT JOIN items up ON up.id = i.parent_id JOIN items t ON t.id = coalesce(up.parent_id, i.parent_id)
			WHERE i.type = 'episode' AND i.season = ? AND i.number = ? AND ` + by
		args = append([]any{f[len(f)-2], f[len(f)-1]}, args...)
	default:
		return 0, sql.ErrNoRows
	}
	var id int64
	err := s.DB.QueryRowContext(ctx, query+` LIMIT 1`, args...).Scan(&id)
	return id, err
}

// keep stores history from another server until its titles are here.
func (s *service) keep(ctx context.Context, profile string, list []Watched) error {
	for _, w := range list[:min(len(list), batch)] {
		if len(w.Keys) == 0 || len(w.Keys) > 12 {
			continue
		}
		raw, err := json.Marshal(w.Keys)
		if err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO network_history (profile_id, key, keys, position, length, completed, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET position = excluded.position, length = excluded.length, completed = excluded.completed, updated_at = excluded.updated_at
			WHERE excluded.updated_at > network_history.updated_at`, profile, w.Keys[0], string(raw), w.Position, w.Length, w.Completed, w.UpdatedAt); err != nil {
			return err
		}
	}
	return nil
}

// apply moves kept history onto the titles that are here. A newer position that
// was saved here stays.
func (s *service) apply(ctx context.Context, user int64, profile string) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT keys, position, length, completed, updated_at FROM network_history WHERE profile_id = ?`, profile)
	if err != nil {
		return err
	}
	var list []Watched
	for rows.Next() {
		var w Watched
		var raw string
		if err := rows.Scan(&raw, &w.Position, &w.Length, &w.Completed, &w.UpdatedAt); err != nil {
			rows.Close()
			return err
		}
		if json.Unmarshal([]byte(raw), &w.Keys) == nil {
			list = append(list, w)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	return s.place(ctx, user, list)
}

// place saves history against the titles here that it belongs to.
func (s *service) place(ctx context.Context, user int64, list []Watched) error {
	for _, w := range list {
		for _, k := range w.Keys {
			id, err := s.find(ctx, k)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			res, err := s.DB.ExecContext(ctx, `INSERT INTO progress (user_id, item_id, position, length, completed, plays, updated_at) VALUES (?1, ?2, ?3, ?4, ?5, ?5, ?6)
				ON CONFLICT DO UPDATE SET position = excluded.position, length = excluded.length, completed = excluded.completed,
				plays = max(progress.plays, excluded.plays), updated_at = excluded.updated_at WHERE excluded.updated_at > progress.updated_at`,
				user, id, w.Position, w.Length, w.Completed, w.UpdatedAt)
			if err != nil {
				return err
			}
			// Where it came from has it already, so it is not sent on.
			if n, err := res.RowsAffected(); err != nil {
				return err
			} else if n > 0 {
				if _, err := s.DB.ExecContext(ctx, `DELETE FROM network_changed WHERE user_id = ? AND item_id = ?`, user, id); err != nil {
					return err
				}
			}
			break
		}
	}
	return nil
}
