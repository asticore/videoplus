package livetv

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
)

// Browsers slow down timers in background tabs to about one a minute.
const sessionIdle = 2 * time.Minute

// session is one person watching.
type session struct {
	user    int64
	feed    *feed
	touched time.Time // guarded by service.mu
}

// PlayInput asks to watch a channel.
type PlayInput struct {
	// Codecs that the player understands, such as h264, hevc, aac and ac3.
	Video     []string `json:"video"`
	Audio     []string `json:"audio"`
	MaxHeight int      `json:"maxHeight"` // 0 keeps the original
	Replaces  string   `json:"replaces"`  // a session to end first
	// ProgrammeID plays an earlier programme, or the one that is on from its
	// beginning. 0 plays live.
	ProgrammeID int64 `json:"programmeId"`
}

// Play is a running stream. Fetch the playlist at least once a minute.
type Play struct {
	SessionID string     `json:"sessionId"`
	URL       string     `json:"url"` // an HLS playlist
	Live      bool       `json:"live"`
	Height    int        `json:"height"` // of the original, 0 for radio
	Reason    string     `json:"reason"` // why it is converted
	Programme *Programme `json:"programme"`
}

func (s *service) handlePlay(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in PlayInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.MaxHeight != 0 && (in.MaxHeight < 144 || in.MaxHeight > 2160) {
		return httpx.BadRequest("Choose a quality from the list.")
	}
	ctx, u := r.Context(), auth.From(r.Context())
	c, err := s.channel(ctx, u, id)
	if err != nil {
		return err
	}
	// First, because the person's old channel may use the only connection.
	s.stop(in.Replaces, u.ID)
	out := Play{Live: in.ProgrammeID == 0}
	var f *feed
	if out.Live {
		f, err = s.live(ctx, c.ID, c.Name)
	} else {
		var p Programme
		if p, err = s.programme(ctx, c, in.ProgrammeID); err != nil {
			return err
		}
		out.Programme = &p
		f, err = s.earlier(ctx, c, p)
	}
	if err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, s.giveUp+20*time.Second)
	defer cancel()
	info, err := f.ready(wait)
	if err != nil {
		s.letGo(f)
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			err = httpx.Unavailable("%s took too long to start.", c.Name)
		}
		return err
	}
	if info.Video != nil {
		out.Height = info.Video.Height
	}
	if copyVideo, reason := suits(info, in); reason != "" {
		base := f
		f, err = s.converted(base, copyVideo, in.MaxHeight)
		if err == nil {
			_, err = f.ready(wait)
			if err != nil {
				s.letGo(f)
			}
		}
		s.letGo(base) // the converted feed holds it now
		if err != nil {
			return err
		}
		out.Reason = reason
	}
	out.SessionID = rand.Text()
	out.URL = "/api/livetv/play/" + out.SessionID + "/index.m3u8"
	s.mu.Lock()
	s.sessions[out.SessionID] = &session{user: u.ID, feed: f, touched: time.Now()}
	s.mu.Unlock()
	return httpx.JSON(w, out)
}

// suits decides whether a player can use a channel as it is. The reason is
// empty when it can.
func suits(p media.Probe, in PlayInput) (copyVideo bool, reason string) {
	copyVideo = true
	if v := p.Video; v != nil {
		switch {
		case !slices.Contains(in.Video, v.Codec):
			copyVideo, reason = false, "This device cannot play "+v.Codec+" video, so it is converted."
		case in.MaxHeight > 0 && v.Height > in.MaxHeight:
			copyVideo, reason = false, "Converted to a lower quality."
		}
	}
	if reason == "" && len(p.Audio) > 0 && !slices.Contains(in.Audio, p.Audio[0].Codec) {
		reason = "This device cannot play " + p.Audio[0].Codec + " sound, so the sound is converted."
	}
	return copyVideo, reason
}

// endSession forgets a viewer. The caller holds s.mu.
func (s *service) endSession(id string) {
	if x := s.sessions[id]; x != nil {
		delete(s.sessions, id)
		x.feed.users--
		x.feed.idle = time.Now()
	}
}

func (s *service) stop(id string, user int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x := s.sessions[id]; x != nil && x.user == user {
		s.endSession(id)
	}
}

func (s *service) handleStop(w http.ResponseWriter, r *http.Request) error {
	s.stop(r.PathValue("session"), auth.From(r.Context()).ID)
	return httpx.NoContent(w)
}

var segmentRe = regexp.MustCompile(`^\d{1,9}\.ts$`)

func (s *service) handleSegment(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	x := s.sessions[r.PathValue("session")]
	if x != nil && x.user == auth.From(r.Context()).ID {
		x.touched = time.Now()
	} else {
		x = nil
	}
	s.mu.Unlock()
	if x == nil {
		return httpx.NotFound("This stream has ended. Press play to start it again.")
	}
	w.Header().Set("Cache-Control", "no-store")
	name := r.PathValue("file")
	if name == "index.m3u8" {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, err := w.Write(x.feed.playlist())
		return err
	}
	if !segmentRe.MatchString(name) {
		return httpx.NotFound("That was not found.")
	}
	return sendSegment(w, r, x.feed.dir+string(os.PathSeparator)+name)
}

func sendSegment(w http.ResponseWriter, r *http.Request, path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return httpx.NotFound("That part is no longer kept.")
	}
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp2t")
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}
