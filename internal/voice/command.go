package voice

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
)

func watchPath(item int64) string { return "/watch/" + strconv.FormatInt(item, 10) }

// run does one command for an account.
func (s *service) run(ctx context.Context, u auth.User, in CommandInput) (Result, error) {
	switch in.Action {
	case "pause", "resume", "stop":
		if !s.send(u.ID, in.Screen, message{Action: in.Action}) {
			return Result{Spoken: "No screen is listening."}, nil
		}
		return Result{Spoken: "OK."}, nil
	case "play":
	default:
		return Result{}, httpx.BadRequest("The action is play, pause, resume or stop.")
	}
	if strings.TrimSpace(in.Title) == "" {
		// "Play" on its own carries on with what is paused.
		in.Action = "resume"
		return s.run(ctx, u, in)
	}
	item, name, err := s.find(ctx, u, in.Title)
	if err != nil {
		return Result{}, err
	}
	if item == 0 {
		return Result{Spoken: "I could not find " + in.Title + " in your libraries."}, nil
	}
	if s.send(u.ID, in.Screen, message{Action: "play", ItemID: item}) {
		return Result{Spoken: "Playing " + name + ".", ItemID: item}, nil
	}
	s.notify(u, name, item)
	return Result{Spoken: "No screen is listening. If notifications are on, tap the one for " + name + ".", ItemID: item}, nil
}

// words reduces a title to what survives being said out loud.
func words(title string) []string {
	title = strings.NewReplacer("&", " and ", "'", "", "’", "").Replace(strings.ToLower(title))
	list := strings.FieldsFunc(title, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(list) > 1 && (list[0] == "the" || list[0] == "a" || list[0] == "an") {
		list = list[1:]
	}
	return list
}

// score says how well a title answers what was said. Zero is not at all.
func score(said, title []string) int {
	a, b := strings.Join(said, " "), strings.Join(title, " ")
	switch {
	case a == b:
		return 3
	case strings.HasPrefix(b, a+" "):
		return 2
	case strings.Contains(" "+b+" ", " "+a+" "):
		return 1
	}
	return 0
}

// find picks the movie, or the episode of a show, that a spoken title means.
// The item is 0 when nothing matches.
func (s *service) find(ctx context.Context, u auth.User, said string) (int64, string, error) {
	want := words(said)
	if len(want) == 0 {
		return 0, "", nil
	}
	// The longest word narrows the search best. The rest is compared here,
	// where punctuation can be ignored.
	longest := slices.MaxFunc(want, func(a, b string) int { return len(a) - len(b) })
	list, err := s.Library.Titled(ctx, u, longest)
	if err != nil {
		return 0, "", err
	}
	var best library.Item
	top := 0
	for _, item := range list {
		n := score(want, words(item.Title))
		// Between equals the shorter title wins, then the newer.
		if n > top || n == top && n > 0 && len(item.Title) == len(best.Title) && item.Year > best.Year {
			best, top = item, n
		}
	}
	if top == 0 {
		return 0, "", nil
	}
	if best.Type != "show" {
		return best.ID, best.Title, nil
	}
	episode, err := s.episode(ctx, u, best.ID)
	return episode, best.Title, err
}

// episode is the one that was left part way, or else the first one not watched.
func (s *service) episode(ctx context.Context, u auth.User, show int64) (int64, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx, `SELECT e.id FROM items season JOIN items e ON e.parent_id = season.id
		LEFT JOIN progress p ON p.item_id = e.id AND p.user_id = ?
		WHERE season.parent_id = ? AND e.type = 'episode' AND e.playable = 1 AND e.available = 1
		ORDER BY CASE WHEN p.position > 0 AND p.completed = 0 THEN 0 WHEN coalesce(p.completed, 0) = 0 THEN 1 ELSE 2 END,
			CASE WHEN p.position > 0 AND p.completed = 0 THEN -p.updated_at ELSE 0 END,
			e.season = 0, e.season, e.number LIMIT 1`, u.ID, show).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// An age or genre limit can hide one episode of a show.
	if _, err := s.Library.Item(ctx, u, id); errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	return id, nil
}
