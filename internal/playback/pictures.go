package playback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

var pictureTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}

const maxPicture = 8 << 20

// picture reads the item and kind of a choose or unchoose request.
func (s *Service) picture(r *http.Request) (int64, string, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return 0, "", err
	}
	kind := r.PathValue("kind")
	if kind != "poster" && kind != "backdrop" {
		return 0, "", httpx.NotFound("That was not found.")
	}
	_, err = s.lib.Item(r.Context(), auth.From(r.Context()), id)
	return id, kind, err
}

// handleChoose saves a picture that scans and providers never replace.
func (s *Service) handleChoose(w http.ResponseWriter, r *http.Request) error {
	id, kind, err := s.picture(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.lib.Pictures, 0o750); err != nil {
		return err
	}
	name := fmt.Sprintf("%d-%s-%d", id, kind, time.Now().UnixMilli())
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var in struct {
			Seconds float64 `json:"seconds"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in); err != nil || in.Seconds < 0 {
			return httpx.BadRequest("Choose a moment in the video.")
		}
		loc, probe, ok, err := s.lib.FirstFile(r.Context(), id)
		if err != nil {
			return err
		}
		if !ok || probe.Video == nil || in.Seconds*1000 > float64(probe.DurationMs) {
			return httpx.BadRequest("There is no picture of that moment.")
		}
		input, err := s.nodes.Input(r.Context(), loc)
		if err != nil {
			return offline(err, "this video")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		name += ".jpg"
		if err := s.tools.Run(ctx, "-ss", fmt.Sprintf("%.2f", in.Seconds), "-i", input, "-frames:v", "1", "-q:v", "3", "-f", "mjpeg", "file:"+filepath.Join(s.lib.Pictures, name)); err != nil {
			return httpx.BadRequest("That moment could not be read. Try another.")
		}
	} else {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPicture))
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return httpx.BadRequest("Pictures can be at most 8 MB.")
		} else if err != nil {
			return err
		}
		ext := pictureTypes[http.DetectContentType(data)]
		if ext == "" {
			return httpx.BadRequest("Choose a JPEG, PNG or WebP picture.")
		}
		name += ext
		if err := os.WriteFile(filepath.Join(s.lib.Pictures, name), data, 0o640); err != nil {
			return err
		}
	}
	if err := s.lib.SetPicture(r.Context(), id, kind, name); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *Service) handleUnchoose(w http.ResponseWriter, r *http.Request) error {
	id, kind, err := s.picture(r)
	if err != nil {
		return err
	}
	if err := s.lib.SetPicture(r.Context(), id, kind, ""); err != nil {
		return err
	}
	return httpx.NoContent(w)
}
