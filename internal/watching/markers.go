package watching

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/settings"
)

// Marker is a part of a video that can be skipped.
type Marker struct {
	Kind    string `json:"kind"` // intro, credits, adverts
	StartMs int64  `json:"startMs"`
	EndMs   int64  `json:"endMs"`
}

// MarkerInput sets one marker by hand. An end of 0 removes it.
type MarkerInput struct {
	Kind    string `json:"kind"` // intro, credits
	StartMs int64  `json:"startMs"`
	EndMs   int64  `json:"endMs"`
}

type Settings struct {
	// Detect finds intros and credits by comparing the sound of episodes.
	Detect bool `json:"detect"`
}

const detectKey = "watching.detect"

func (s *service) markerRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/watching/files/{id}/markers", Access: httpx.User, Summary: "Intro, credits and adverts in a file", Resp: []Marker{}, Handle: s.handleMarkers},
		{Method: "PUT", Path: "/api/watching/files/{id}/markers", Access: httpx.Admin, Summary: "Set or remove an intro or credits by hand", Req: MarkerInput{}, Handle: s.handleSetMarker},
		{Method: "GET", Path: "/api/watching/settings", Access: httpx.Admin, Summary: "Watching settings", Resp: Settings{}, Handle: s.handleSettings},
		{Method: "PUT", Path: "/api/watching/settings", Access: httpx.Admin, Summary: "Change watching settings", Req: Settings{}, Handle: s.handleSaveSettings},
	}
}

var chapterKinds = []struct {
	kind  string
	title *regexp.Regexp
}{
	{"intro", regexp.MustCompile(`(?i)^(intro|opening|opening credits|opening titles|title sequence|main titles|op)$`)},
	{"credits", regexp.MustCompile(`(?i)^(credits|end credits|ending|ending credits|closing credits|outro|end titles|ed)$`)},
	{"adverts", regexp.MustCompile(`(?i)^(adverts?|commercials?)$`)},
}

// fromChapters reads markers from chapter names, which cost nothing to use.
func fromChapters(chapters []media.Chapter, duration int64) []Marker {
	out := []Marker{}
	for i, c := range chapters {
		end := duration
		if i+1 < len(chapters) {
			end = chapters[i+1].StartMs
		}
		for _, k := range chapterKinds {
			if k.title.MatchString(strings.TrimSpace(c.Title)) && end > c.StartMs {
				out = append(out, Marker{k.kind, c.StartMs, end})
			}
		}
	}
	return out
}

// markers merges what was set by hand, chapter names and compared sound, in
// that order of trust.
func (s *service) markers(ctx context.Context, file int64, probe media.Probe) ([]Marker, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT kind, start_ms, end_ms, source FROM watching_markers WHERE file_id = ?`, file)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	manual, found := map[string]Marker{}, []Marker{}
	for rows.Next() {
		var m Marker
		var source string
		if err := rows.Scan(&m.Kind, &m.StartMs, &m.EndMs, &source); err != nil {
			return nil, err
		}
		if source == "manual" {
			manual[m.Kind] = m
		} else {
			found = append(found, m)
		}
	}
	out, have := []Marker{}, map[string]bool{}
	for kind, m := range manual {
		have[kind] = true
		if m.EndMs > m.StartMs {
			out = append(out, m)
		}
	}
	chapters := fromChapters(probe.Chapters, probe.DurationMs)
	for _, m := range chapters {
		if _, ok := manual[m.Kind]; !ok {
			out, have[m.Kind] = append(out, m), true
		}
	}
	for _, m := range found {
		if !have[m.Kind] {
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

func (s *service) handleMarkers(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	f, err := s.Library.File(r.Context(), auth.From(r.Context()), id)
	if err != nil {
		return err
	}
	out, err := s.markers(r.Context(), id, f.Probe)
	if err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleSetMarker(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in MarkerInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.Kind != "intro" && in.Kind != "credits" {
		return httpx.BadRequest("Choose intro or credits.")
	}
	if in.EndMs == 0 {
		in.StartMs = 0
	} else if in.StartMs < 0 || in.EndMs <= in.StartMs {
		return httpx.BadRequest("The end has to come after the start.")
	}
	if _, err := s.Library.File(r.Context(), auth.From(r.Context()), id); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(r.Context(), `INSERT INTO watching_markers (file_id, kind, start_ms, end_ms, source) VALUES (?, ?, ?, ?, 'manual')
		ON CONFLICT DO UPDATE SET start_ms = excluded.start_ms, end_ms = excluded.end_ms, source = 'manual'`, id, in.Kind, in.StartMs, in.EndMs); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	on, err := settings.Get(r.Context(), s.DB, detectKey, true)
	if err != nil {
		return err
	}
	return httpx.JSON(w, Settings{Detect: on})
}

func (s *service) handleSaveSettings(w http.ResponseWriter, r *http.Request) error {
	var in Settings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if err := settings.Set(r.Context(), s.DB, detectKey, in.Detect); err != nil {
		return err
	}
	s.poke()
	return httpx.NoContent(w)
}
