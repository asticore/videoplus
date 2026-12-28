package livetv

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

const maxLogo = 3 << 20

func (s *service) handleLogo(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.channel(r.Context(), auth.From(r.Context()), id); err != nil {
		return err
	}
	return s.sendLogo(w, r, id)
}

// sendLogo passes a logo on. Browsers block plain http pictures on a secure
// page, and the logo's website does not need to know who is watching.
func (s *service) sendLogo(w http.ResponseWriter, r *http.Request, channel int64) error {
	var address string
	if err := s.db.QueryRowContext(r.Context(), `SELECT logo FROM livetv_channels WHERE id = ?`, channel).Scan(&address); err != nil {
		return err
	}
	none := httpx.NotFound("There is no logo for this channel.")
	if address == "" {
		return none
	}
	dir := filepath.Join(s.cache, "logos")
	file := filepath.Join(dir, version(address)+version("2"+address))
	if !freshLogo(file) {
		if err := s.fetchLogo(r.Context(), address, dir, file); err != nil {
			if r.Context().Err() == nil {
				s.log.Debug("could not get a channel logo", "channel", channel, "error", redact(err.Error()))
			}
			return none
		}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return none // it failed lately
	}
	w.Header().Set("Content-Type", http.DetectContentType(raw))
	w.Header().Set("Cache-Control", "private, max-age=604800")
	_, err = w.Write(raw)
	return err
}

// freshLogo reports whether a saved logo can still be used. An empty file means
// that it could not be fetched, which is tried again after a day.
func freshLogo(file string) bool {
	st, err := os.Stat(file)
	return err == nil && (time.Since(st.ModTime()) < 24*time.Hour || st.Size() > 0 && time.Since(st.ModTime()) < 30*24*time.Hour)
}

func (s *service) fetchLogo(ctx context.Context, address, dir, file string) error {
	select {
	case s.logos <- struct{}{}:
		defer func() { <-s.logos }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if freshLogo(file) {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	raw, err := s.getLogo(ctx, address)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		raw = nil // an empty file stops it from being asked for on every page
	}
	return errors.Join(err, os.WriteFile(file, raw, 0o600))
}

func (s *service) getLogo(ctx context.Context, address string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", defaultAgent)
	res, err := s.pics.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New(res.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxLogo+1))
	if err != nil {
		return nil, err
	}
	// SVG is left out on purpose, because it can carry scripts.
	if len(raw) > maxLogo || !strings.HasPrefix(http.DetectContentType(raw), "image/") {
		return nil, errors.New("not a picture")
	}
	return raw, nil
}
