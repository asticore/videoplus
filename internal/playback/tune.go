package playback

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/settings"
)

// Tune is how converted streams are made.
type Tune struct {
	// Speed is light (least processor), balanced or small (smallest picture
	// for the data, most processor).
	Speed string `json:"speed"`
	// Data is low, normal or high: how much of the connection a stream may use.
	Data string `json:"data"`
}

const tuneKey = "playback.tune"

var presets = map[string]string{"light": "superfast", "balanced": "veryfast", "small": "medium"}

// UseSettings lets an admin choose how streams are compressed.
func (s *Service) UseSettings(db *sql.DB) []httpx.Route {
	get := func(ctx context.Context) (Tune, error) {
		return settings.Get(ctx, db, tuneKey, Tune{Speed: "balanced", Data: "normal"})
	}
	s.tune = func(ctx context.Context) Tune {
		t, err := get(ctx)
		if err != nil {
			s.log.Warn("could not read the streaming settings", "error", err)
		}
		return t
	}
	return []httpx.Route{
		{Method: "GET", Path: "/api/playback/settings", Access: httpx.Admin, Summary: "How converted streams are compressed", Resp: Tune{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			t, err := get(r.Context())
			if err != nil {
				return err
			}
			return httpx.JSON(w, t)
		}},
		{Method: "PUT", Path: "/api/playback/settings", Access: httpx.Admin, Summary: "Change how converted streams are compressed", Req: Tune{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in Tune
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			if presets[in.Speed] == "" || !slices.Contains([]string{"low", "normal", "high"}, in.Data) {
				return httpx.BadRequest("Choose one of the offered settings.")
			}
			if err := settings.Set(r.Context(), db, tuneKey, in); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
}

// encoderFor applies the speed choice. Graphics hardware keeps its own.
func (t Tune) encoderFor(enc media.H264) media.H264 {
	if enc.Encoder == media.Software.Encoder && presets[t.Speed] != "" {
		enc.Output = []string{"-preset", presets[t.Speed], "-crf", "22"}
	}
	return enc
}

// rate applies the data choice to the usual limit, such as "8M".
func (t Tune) rate(usual string) string {
	n, err := strconv.Atoi(strings.TrimSuffix(usual, "M"))
	if err != nil {
		return usual
	}
	switch t.Data {
	case "low":
		return strconv.Itoa(n*500) + "k"
	case "high":
		return strconv.Itoa(n*3/2) + "M"
	}
	return usual
}
