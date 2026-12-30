package metadata

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// Settings says what is set up. Keys are never sent back.
type Settings struct {
	TMDB     bool   `json:"tmdb"`
	TVDB     bool   `json:"tvdb"`
	TVFirst  string `json:"tvFirst"`
	Language string `json:"language"`
	Folders  bool   `json:"folders"` // copy pictures and details next to the media
	OMDb     bool   `json:"omdb"`
}

// SettingsInput changes what it names. An empty key removes it.
type SettingsInput struct {
	TMDBKey  *string `json:"tmdbKey"`
	TVDBKey  *string `json:"tvdbKey"`
	TVDBPin  *string `json:"tvdbPin"`
	TVFirst  *string `json:"tvFirst"`
	Language *string `json:"language"`
	Folders  *bool   `json:"folders"`
	OMDbKey  *string `json:"omdbKey"`
}

// Title is a movie or show and where its details came from.
type Title struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	Year     int    `json:"year"`
	Status   string `json:"status"` // "", matched, unmatched or manual
	Provider string `json:"provider"`
}

// Choice picks a search result for a title.
type Choice struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/metadata/settings", Access: httpx.Admin, Summary: "Which providers are set up", Resp: Settings{}, Handle: s.handleSettings},
		{Method: "PUT", Path: "/api/metadata/settings", Access: httpx.Admin, Summary: "Change provider keys and language", Req: SettingsInput{}, Resp: Settings{}, Handle: s.handleSave},
		{Method: "GET", Path: "/api/metadata/scores/{id}", Access: httpx.User, Summary: "Rotten Tomatoes and IMDb scores of a movie or show", Resp: Scores{}, Handle: s.handleScores},
		{Method: "GET", Path: "/api/metadata/titles", Access: httpx.Admin, Summary: "Movies and shows without a match, or those matching ?search=", Resp: []Title{}, Handle: s.handleTitles},
		{Method: "GET", Path: "/api/metadata/search", Access: httpx.Admin, Summary: "Search the providers. Query: type (movie or show), title, year", Resp: []Candidate{}, Handle: s.handleSearch},
		{Method: "PUT", Path: "/api/metadata/titles/{id}", Access: httpx.Admin, Summary: "Use a search result for a movie or show", Req: Choice{}, Handle: s.handleChoose},
	}
}

func (s *service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	c, err := s.config(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, Settings{c.TMDBKey != "", c.TVDBKey != "", c.TVFirst, c.Language, !c.NoFolders, c.OMDbKey != ""})
}

func (s *service) handleSave(w http.ResponseWriter, r *http.Request) error {
	var in SettingsInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	// Read what was saved, so that a default is not stored as a choice.
	c, err := settings.Get(r.Context(), s.db, configKey, options{})
	if err != nil {
		return err
	}
	for _, f := range []struct{ to, from *string }{{&c.TMDBKey, in.TMDBKey}, {&c.TVDBKey, in.TVDBKey}, {&c.TVDBPin, in.TVDBPin}, {&c.TVFirst, in.TVFirst}, {&c.Language, in.Language}, {&c.OMDbKey, in.OMDbKey}} {
		if f.from != nil {
			*f.to = strings.TrimSpace(*f.from)
		}
	}
	if in.Folders != nil {
		c.NoFolders = !*in.Folders
	}
	if err := settings.Set(r.Context(), s.db, configKey, c); err != nil {
		return err
	}
	// Titles that found nothing are worth another try with the new setup.
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM metadata_state WHERE status = 'unmatched'`); err != nil {
		return err
	}
	if err := s.queueAll(r.Context()); err != nil {
		return err
	}
	return s.handleSettings(w, r)
}

func (s *service) handleTitles(w http.ResponseWriter, r *http.Request) error {
	where, args := auth.From(r.Context()).LibraryFilter("i.library_id")
	if text := strings.TrimSpace(r.URL.Query().Get("search")); text != "" {
		where += ` AND i.title LIKE ? ESCAPE '\'`
		args = append(args, "%"+strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text)+"%")
	} else {
		where += ` AND m.status = 'unmatched'`
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT i.id, i.type, i.title, i.year, coalesce(m.status, ''), coalesce(m.provider, '')
		FROM items i LEFT JOIN metadata_state m ON m.item_id = i.id
		WHERE i.available = 1 AND i.type IN ('movie','show') AND `+where+` ORDER BY i.sort_title LIMIT 100`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Title{}
	for rows.Next() {
		var t Title
		if err := rows.Scan(&t.ID, &t.Type, &t.Title, &t.Year, &t.Status, &t.Provider); err != nil {
			return err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

// problem turns a provider error into one the person can act on.
func problem(err error) error {
	if errors.Is(err, errKey) {
		return httpx.BadRequest("The provider did not accept the key. Check it above.")
	}
	return httpx.Unavailable("Could not get an answer from the provider: %v.", err)
}

func (s *service) handleSearch(w http.ResponseWriter, r *http.Request) error {
	c, err := s.config(r.Context())
	if err != nil {
		return err
	}
	tv := r.URL.Query().Get("type") == "show"
	text := strings.TrimSpace(r.URL.Query().Get("title"))
	providers := s.providers(c, tv)
	if text == "" {
		return httpx.BadRequest("Type a title to search for.")
	}
	out := []Candidate{}
	var failed error
	for _, p := range providers {
		found, err := p.search(r.Context(), tv, text, httpx.QueryInt(r, "year", 0, 0, 3000))
		if errors.Is(err, errKey) {
			return problem(err)
		}
		if err != nil {
			failed = err // another source may still answer
			continue
		}
		out = append(out, found[:min(len(found), 10)]...)
	}
	if len(out) == 0 && failed != nil {
		return problem(failed)
	}
	return httpx.JSON(w, out)
}

func (s *service) handleChoose(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in Choice
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	item, err := s.lib.Item(ctx, auth.From(ctx), id)
	if err != nil {
		return err
	}
	if item.Type != "movie" && item.Type != "show" {
		return httpx.BadRequest("Only movies and shows can be matched.")
	}
	c, err := s.config(ctx)
	if err != nil {
		return err
	}
	for _, p := range s.providers(c, item.Type == "show") {
		if p.name() != in.Provider || !validRef(in.Provider, in.ID) {
			continue
		}
		// Make sure the provider answers before anything is removed.
		if _, err := p.details(ctx, item.Type == "show", in.ID); err != nil {
			return problem(err)
		}
		// The old match's pictures and episode details must not linger.
		const below = `WITH RECURSIVE t(id) AS (SELECT ?1 UNION ALL SELECT i.id FROM items i JOIN t ON i.parent_id = t.id) `
		if _, err := s.db.ExecContext(ctx, below+`DELETE FROM item_images WHERE root = ?2 AND item_id IN (SELECT id FROM t)`, id, s.images); err != nil {
			return err
		}
		// Episodes marked as matched are overwritten; NFO text there gives way to the person's choice.
		if _, err := s.db.ExecContext(ctx, below+`INSERT INTO metadata_state (item_id, status, checked_at) SELECT i.id, 'matched', 0 FROM items i JOIN t ON t.id = i.id WHERE i.type = 'episode'
			ON CONFLICT DO UPDATE SET status = 'matched'`, id); err != nil {
			return err
		}
		err := s.apply(ctx, p, title{id: id, tv: item.Type == "show", name: item.Title}, in.ID, true)
		if errors.Is(err, errNotFound) || errors.Is(err, errKey) || errors.Is(err, sql.ErrNoRows) {
			return problem(err)
		}
		if err != nil {
			return err
		}
		return httpx.NoContent(w)
	}
	return httpx.BadRequest("Choose one of the search results.")
}
