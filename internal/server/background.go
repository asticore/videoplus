package server

import (
	"net/http"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// holdScans keeps queued scans and the lookups that follow them waiting.
func (s *Server) holdScans(paused bool) {
	if paused {
		s.jobs.Hold("library.scan", "metadata.match", "games.match", "books.read")
		return
	}
	s.jobs.Hold()
}

func (s *Server) handleBackground(w http.ResponseWriter, r *http.Request) error {
	return httpx.JSON(w, settings.GetBackground(r.Context(), s.db))
}

func (s *Server) handleSaveBackground(w http.ResponseWriter, r *http.Request) error {
	var in settings.Background
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	s.holdScans(in.ScanPaused)
	if err := settings.Set(r.Context(), s.db, settings.BackgroundKey, in); err != nil {
		return err
	}
	return httpx.JSON(w, in)
}
