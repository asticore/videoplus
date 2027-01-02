package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/settings"
	"github.com/asticore/videoplus/internal/update"
)

const statusKey = "server.update.status"

const (
	nightHours = 3                // how long after the chosen hour an install may start
	longWait   = 72 * time.Hour   // after this, any quiet moment will do
	quietFor   = 15 * time.Minute // without use before "nobody is watching"
)

// updateStatus is what automatic updates remember.
type updateStatus struct {
	CheckedAt int64  `json:"checkedAt"`
	Result    string `json:"result"`
	Since     int64  `json:"since"` // when an update first waited, 0 for none
	Tried     string `json:"tried"` // the last version an install got to
}

func (s *Server) updateStatus(ctx context.Context) (updateStatus, error) {
	return settings.Get(ctx, s.db, statusKey, updateStatus{})
}

// note changes the stored status. It only informs the page, so a failure is
// logged and nothing stops.
func (s *Server) note(ctx context.Context, change func(*updateStatus)) {
	s.updates.noting.Lock()
	defer s.updates.noting.Unlock()
	st, err := s.updateStatus(ctx)
	if err == nil {
		change(&st)
		err = settings.Set(ctx, s.db, statusKey, st)
	}
	if err != nil && ctx.Err() == nil {
		s.log.Error("could not save the update status", "error", err)
	}
}

func (s *Server) result(ctx context.Context, text string) {
	s.note(ctx, func(st *updateStatus) { st.Result = text })
}

// watchUse remembers whether anyone is using the server.
func (s *Server) watchUse(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The first two stay open for as long as a page or a joined computer does.
		// The updates page asks every second while an install runs.
		if r.URL.Path == "/api/events" || r.URL.Path == "/api/computers/connect" || r.Method == http.MethodGet && r.URL.Path == "/api/updates" {
			next.ServeHTTP(w, r)
			return
		}
		s.updates.open.Add(1)
		defer func() {
			s.updates.open.Add(-1)
			// Playing, downloading, and anything that writes, such as saving
			// the place in a video or uploading a photo.
			kind := w.Header().Get("Content-Type")
			if r.Method != http.MethodGet && r.Method != http.MethodHead || r.Header.Get("Range") != "" ||
				strings.HasPrefix(kind, "video/") || strings.HasPrefix(kind, "audio/") || strings.Contains(kind, "mpegurl") ||
				w.Header().Get("Content-Disposition") != "" {
				s.updates.lastUsed.Store(time.Now().UnixNano())
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// busyWith says why a restart would interrupt something now, or "".
func (s *Server) busyWith(ctx context.Context, now time.Time) (string, error) {
	if s.updates.open.Load() > 0 || now.Sub(time.Unix(0, s.updates.lastUsed.Load())) < quietFor {
		return "Video Plus is in use", nil
	}
	ms := now.UnixMilli()
	for _, c := range []struct {
		module, why, query string
		args               []any
	}{
		{"", "a background job is running", `SELECT 1 FROM jobs WHERE status = 'running'`, nil},
		{"livetv", "a recording is running or about to start", `SELECT 1 FROM livetv_recordings WHERE status IN ('recording', 'saving')
			OR status = 'scheduled' AND start - pad_before * 60000 <= ? AND stop + pad_after * 60000 > ?`, []any{ms + 30*60_000, ms}},
		{"convert", "a file is being converted or checked", `SELECT 1 FROM convert_tasks WHERE status IN ('running', 'undoing')`, nil},
		{"watching", "an offline copy is being made", `SELECT 1 FROM watching_copies WHERE status = 'working'`, nil},
		{"youtube", "a video is downloading", `SELECT 1 FROM youtube_videos WHERE status = 'downloading' UNION ALL SELECT 1 FROM youtube_links WHERE status = 'downloading'`, nil},
		// A stalled download must not hold updates back for ever.
		{"arr", "a download is running or being imported", `SELECT 1 FROM arr_grabs WHERE state = 'importing' OR state = 'downloading' AND changed_at > ?`, []any{ms - 10*60_000}},
	} {
		if c.module != "" && !s.modules.Enabled(c.module) {
			continue
		}
		var found bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (`+c.query+`)`, c.args...).Scan(&found); err != nil {
			return "", err
		}
		if found {
			return c.why, nil
		}
	}
	return "", nil
}

func night(now time.Time, hour int) bool { return (now.Hour()-hour+24)%24 < nightHours }

// autoUpdate checks daily, and installs what it finds when that disturbs nobody.
func (s *Server) autoUpdate(ctx context.Context) {
	if !update.Released(Version) {
		return
	}
	if st, err := s.updateStatus(ctx); err == nil {
		switch {
		case st.Tried == Version:
			s.result(ctx, "Version "+Version+" was installed.")
		case update.Newer(st.Tried, Version):
			s.result(ctx, "Version "+st.Tried+" was undone, so it is not installed automatically again.")
		}
	}
	wait := time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = 5 * time.Minute
		if err := s.autoStep(ctx, time.Now()); err != nil && ctx.Err() == nil {
			s.log.Error("the automatic update failed", "error", err)
			s.result(ctx, sentence(err))
		}
	}
}

var errInUse = errors.New("something started, so the update waits")

func (s *Server) autoStep(ctx context.Context, now time.Time) error {
	_, c, err := s.client(ctx)
	if err != nil || !c.auto() {
		return err
	}
	st, err := s.updateStatus(ctx)
	if err != nil {
		return err
	}
	u := &s.updates
	u.mu.Lock()
	checked, failed := u.checked, u.checkErr != ""
	u.mu.Unlock()
	age := now.Sub(time.UnixMilli(st.CheckedAt))
	// Once after each start, then daily, and sooner after a failure.
	if !checked || age >= 24*time.Hour || failed && age >= time.Hour {
		if _, err := s.check(ctx); err != nil {
			return nil // the page shows it
		}
		if st, err = s.updateStatus(ctx); err != nil {
			return err
		}
	}
	u.mu.Lock()
	latest := u.latest
	u.mu.Unlock()
	if latest == nil || !update.Newer(latest.Version, Version) || !latest.Has() || latest.Version == st.Tried {
		return nil
	}
	if !night(now, c.hour()) && now.Sub(time.UnixMilli(st.Since)) < longWait {
		s.result(ctx, "Version "+latest.Version+" is installed at the next quiet time.")
		return nil
	}
	still := func() error {
		// Not the clock: a long download may pass the end of the night.
		why, err := s.busyWith(ctx, time.Now())
		if err == nil && why != "" {
			err = errInUse
		}
		return err
	}
	why, err := s.busyWith(ctx, now)
	if err != nil {
		return err
	}
	if why != "" {
		s.result(ctx, "Version "+latest.Version+" waits because "+why+".")
		return nil
	}
	if !s.claim("Looking for the newest version") {
		return nil
	}
	s.result(ctx, "Installing version "+latest.Version+".")
	if err := s.install(ctx, still); err != nil {
		if errors.Is(err, errInUse) {
			s.release("")
			s.result(ctx, "Version "+latest.Version+" waits because Video Plus is in use.")
			return nil
		}
		s.release(sentence(err))
		return err
	}
	s.log.Info("installing an update", "version", latest.Version)
	s.end(ErrUpdate)
	return nil
}
