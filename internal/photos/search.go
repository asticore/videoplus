package photos

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// Found is the answer to a search.
type Found struct {
	Items []Photo `json:"items"`
	AI    bool    `json:"ai"`   // photos were also searched by what is in them
	Note  string  `json:"note"` // why not, when AI is on but could not help
}

const searchLimit = 500

// handleSearch first finds photos by what is written about them, and then by
// what is in them when AI is on. Names of people and years narrow the second.
func (s *service) handleSearch(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	f, err := parseFilter(r)
	if err != nil {
		return err
	}
	if f.Text == "" {
		return httpx.BadRequest("Write what to search for.")
	}
	out := Found{Items: []Photo{}}
	// Not list: counting every match would read all the photos a second time.
	where, args, err := s.where(ctx, u, f)
	if err != nil {
		return err
	}
	first, err := s.newest(ctx, u, where, args, 0, searchLimit)
	if err != nil {
		return err
	}
	out.Items = public(first)
	ready, err := s.ai.ready(ctx)
	if err != nil {
		return err
	}
	if ready {
		g, rest, err := s.understand(ctx, u, f)
		if err != nil {
			return err
		}
		if rest != "" {
			vec, err := s.ai.text(ctx, rest)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.log.Warn("photo search could not use AI", "error", err)
				out.Note = "Search by content is not working right now, so this only shows matching text."
			} else {
				out.AI = true
				more, err := s.byContent(ctx, u, g, vec)
				if err != nil {
					return err
				}
				have := map[int64]bool{}
				for _, p := range out.Items {
					have[p.ID] = true
				}
				for _, p := range more {
					if !have[p.ID] && len(out.Items) < searchLimit {
						out.Items = append(out.Items, p)
					}
				}
			}
		} else if len(out.Items) == 0 {
			page, err := s.list(ctx, u, g, 0, searchLimit)
			if err != nil {
				return err
			}
			out.Items = page.Items
		}
	}
	return httpx.JSON(w, out)
}

// understand takes names and years out of a search and turns them into filters.
func (s *service) understand(ctx context.Context, u auth.User, f Filter) (Filter, string, error) {
	rest := " " + strings.ToLower(strings.Join(strings.Fields(f.Text), " ")) + " "
	f.Text = ""
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM photos_people WHERE name <> '' AND (owner_id = ? OR owner_id = 0 OR owner_id IN (SELECT l.owner_id FROM libraries l JOIN user_libraries x ON x.library_id = l.id WHERE x.user_id = ?))
		ORDER BY length(name) DESC`, u.ID, u.ID)
	if err != nil {
		return f, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return f, "", err
		}
		name = strings.ToLower(name)
		for _, n := range []string{name, strings.Fields(name)[0]} {
			if i := strings.Index(rest, " "+n+" "); i >= 0 {
				f.People = append(f.People, id)
				rest = rest[:i] + rest[i+len(n)+1:]
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		return f, "", err
	}
	words := strings.Fields(rest)
	for i, w := range words {
		if y, err := strconv.Atoi(w); err == nil && y > 1900 && y < 2100 && f.From == "" && f.To == "" {
			f.From, f.To = w+"-01-01", w+"-12-31"
			words = slices.Delete(words, i, i+1)
			if i > 0 && slices.Contains([]string{"in", "from"}, words[i-1]) {
				words = slices.Delete(words, i-1, i)
			}
			break
		}
	}
	for len(words) > 0 && slices.Contains([]string{"in", "at", "on", "with", "and", "of", "from", "the", "a"}, words[0]) {
		words = words[1:]
	}
	return f, strings.Join(words, " "), nil
}

// byContent finds the photos whose vectors are closest to a text's vector.
func (s *service) byContent(ctx context.Context, u auth.User, f Filter, vec []byte) ([]Photo, error) {
	where, args, err := s.where(ctx, u, f)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.item_id, v.vec`+from+`JOIN photos_vectors v ON v.item_id = p.item_id WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type hit struct {
		id    int64
		score float64
	}
	var hits []hit
	best := 0.0
	// The model gives unrelated pictures and texts about 0.18.
	const least, spread, most = 0.215, 0.055, 200
	for rows.Next() {
		var h hit
		var v []byte
		if err := rows.Scan(&h.id, &v); err != nil {
			return nil, err
		}
		if h.score = alike(vec, v); h.score >= least {
			hits, best = append(hits, h), max(best, h.score)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(hits, func(a, b hit) int {
		if a.score > b.score {
			return -1
		}
		return 1
	})
	out := []Photo{}
	for _, h := range hits {
		if h.score < best-spread || len(out) == most {
			break
		}
		list, err := s.query(ctx, u, `WHERE p.item_id = ?`, h.id)
		if err != nil {
			return nil, err
		}
		out = append(out, public(list)...)
	}
	return out, nil
}
