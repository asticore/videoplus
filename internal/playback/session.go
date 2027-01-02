package playback

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
)

const (
	segmentSeconds = 4
	// Browsers slow down timers in background tabs to about one a minute.
	idleLimit = 3 * time.Minute
)

// session is one running conversion. Its files are deleted when it ends.
type session struct {
	id      string
	user    int64
	name    string // of the user, for the dashboard
	item    int64
	started int64
	dir     string
	heavy   bool // converts video, which is what the limit is about
	cancel  context.CancelFunc
	done    chan struct{} // closed when ffmpeg has stopped
	err     error         // read only after done
	touched atomic.Int64
}

func (s *session) touch() { s.touched.Store(time.Now().UnixNano()) }

func (s *session) idle() time.Duration { return time.Since(time.Unix(0, s.touched.Load())) }

// Run removes abandoned sessions, and all of them when ctx ends.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.endWhere(func(*session) bool { return true })
			return
		case <-tick.C:
			s.endWhere(func(x *session) bool { return x.idle() > idleLimit })
		}
	}
}

func (s *Service) endWhere(match func(*session) bool) {
	s.mu.Lock()
	var ending []*session
	for id, x := range s.sessions {
		if match(x) {
			delete(s.sessions, id)
			ending = append(ending, x)
		}
	}
	s.mu.Unlock()
	for _, x := range ending {
		x.cancel()
		<-x.done
		if err := os.RemoveAll(x.dir); err != nil {
			s.log.Warn("could not delete temporary video", "error", err)
		}
	}
}

func (s *Service) get(id string, user int64) (*session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, ok := s.sessions[id]
	if !ok || x.user != user {
		return nil, httpx.NotFound("This stream has ended. Press play to start it again.")
	}
	x.touch()
	return x, nil
}

// start runs ffmpeg and returns once it is running.
func (s *Service) start(ctx context.Context, user auth.User, item int64, input string, pl plan, at time.Duration) (*session, error) {
	bin, err := s.tools.FFmpeg()
	if err != nil {
		return nil, httpx.Unavailable("This file has to be converted, and FFmpeg is not installed on the server.")
	}
	x := &session{id: rand.Text(), user: user.ID, name: user.Name, item: item, started: time.Now().UnixMilli(), heavy: pl.video != nil && !pl.copyVideo, done: make(chan struct{})}
	x.dir = filepath.Join(s.streams, x.id)
	x.touch()

	enc := media.Software
	if x.heavy {
		enc = s.encoder(ctx)
	}
	run, cancel := context.WithCancel(context.Background())
	x.cancel = cancel
	var stderr *tail
	command := func(enc media.H264) *exec.Cmd {
		stderr = new(tail)
		cmd := exec.CommandContext(run, bin, s.args(ctx, input, pl, at, enc)...)
		cmd.Dir, cmd.Stderr = x.dir, stderr
		return cmd
	}
	cmd := command(enc)

	s.mu.Lock()
	heavy := 0
	for _, o := range s.sessions {
		if o.heavy && !closed(o.done) {
			heavy++
		}
	}
	limit := s.maxHeavy
	if enc.Encoder != media.Software.Encoder {
		limit = max(limit, 4)
	}
	if x.heavy && heavy >= limit {
		s.mu.Unlock()
		cancel()
		return nil, httpx.Unavailable("The server is already converting %d videos. Try again when someone has finished watching.", heavy)
	}
	s.sessions[x.id] = x
	s.mu.Unlock()

	fail := func(err error) (*session, error) {
		close(x.done)
		s.endWhere(func(o *session) bool { return o == x })
		return nil, err
	}
	if err := os.MkdirAll(x.dir, 0o750); err != nil {
		return fail(err)
	}
	if err := cmd.Start(); err != nil {
		return fail(fmt.Errorf("start ffmpeg: %w", err))
	}
	go func() {
		defer close(x.done)
		defer cancel()
		err := cmd.Wait()
		if err != nil && run.Err() == nil && x.heavy && enc.Encoder != media.Software.Encoder && !x.begun() {
			// Some files are too large or unusual for graphics hardware.
			s.log.Warn("graphics hardware could not convert this file; using the processor", "encoder", enc.Encoder, "error", strings.TrimSpace(string(*stderr)))
			cmd = command(media.Software)
			if err = cmd.Start(); err == nil {
				err = cmd.Wait()
			}
		}
		if err == nil {
			// Windows may have refused the last update because a player was
			// reading. Without it the player waits for more at the end.
			_ = os.Rename(filepath.Join(x.dir, "index.m3u8.tmp"), filepath.Join(x.dir, "index.m3u8"))
		}
		if err != nil && run.Err() == nil {
			x.err = fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(string(*stderr)))
			s.log.Error("conversion failed", "error", x.err)
		}
	}()
	return x, nil
}

// begun reports whether a player may already have part of the stream.
func (x *session) begun() bool {
	_, err := os.Stat(filepath.Join(x.dir, "index.m3u8"))
	return err == nil
}

func (s *Service) args(ctx context.Context, input string, pl plan, at time.Duration, enc media.H264) []string {
	var t Tune
	if s.tune != nil {
		t = s.tune(ctx)
	}
	if pl.small {
		t.Data = "low"
	}
	enc = t.encoderFor(enc)
	a := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}
	// Stay a little ahead of the viewer instead of converting the whole file.
	if s.tools.Has(ctx, "readrate_initial_burst") {
		a = append(a, "-readrate", "2", "-readrate_initial_burst", "60")
	}
	if at > 0 {
		if pl.copyVideo {
			a = append(a, "-noaccurate_seek") // keeps sound and picture together
		}
		a = append(a, "-ss", fmt.Sprintf("%.3f", at.Seconds()))
	}
	if pl.video != nil && !pl.copyVideo && enc.Encoder != media.Software.Encoder {
		// Falls back to the processor for formats the hardware cannot read.
		a = append(append(a, enc.Input...), "-hwaccel", "auto")
	}
	a = append(a, "-i", input)
	if pl.beside != "" {
		if at > 0 {
			a = append(a, "-ss", fmt.Sprintf("%.3f", at.Seconds()))
		}
		a = append(a, "-i", pl.beside)
	}
	a = append(a, "-sn", "-dn", "-map_metadata", "-1", "-map_chapters", "-1")
	if v := pl.video; v != nil {
		a = append(a, "-map", "0:"+strconv.Itoa(v.Index))
		if pl.copyVideo {
			a = append(a, "-c:v", "copy")
			if v.Codec == "hevc" {
				a = append(a, "-tag:v", "hvc1")
			}
		} else {
			var f []string
			if v.HDR && s.tools.Has(ctx, "zscale") && s.tools.Has(ctx, "tonemap") {
				f = append(f, "zscale=t=linear:npl=100", "format=gbrpf32le", "zscale=p=bt709", "tonemap=hable:desat=0", "zscale=t=bt709:m=bt709:r=tv")
			}
			if pl.height > 0 {
				f = append(f, fmt.Sprintf("scale=-2:%d", pl.height))
			} else {
				f = append(f, "scale=trunc(iw/2)*2:trunc(ih/2)*2") // H.264 needs even sizes
			}
			f = append(f, enc.Filter)
			a = append(a, "-vf", strings.Join(f, ","), "-c:v", enc.Encoder)
			a = append(a, enc.Output...)
			if enc.Encoder != media.Software.Encoder {
				a = append(a, "-b:v", t.rate(rate(pl)))
			}
			a = append(a, "-maxrate", t.rate(rate(pl)), "-bufsize", "16M", "-force_key_frames", fmt.Sprintf("expr:gte(t,n_forced*%d)", segmentSeconds))
		}
	}
	if pl.audio != nil {
		if pl.beside != "" {
			a = append(a, "-map", "1:a:0")
		} else {
			a = append(a, "-map", "0:"+strconv.Itoa(pl.audio.Index))
		}
		if pl.copyAudio {
			a = append(a, "-c:a", "copy")
		} else {
			a = append(a, "-c:a", "aac", "-ac", "2", "-b:a", "192k")
			if pl.delayMs != 0 {
				a = append(a, "-af", audioFilter(pl.delayMs))
			}
		}
	}
	return append(a, "-max_muxing_queue_size", "2048", "-f", "hls", "-hls_time", strconv.Itoa(segmentSeconds), "-hls_playlist_type", "event",
		"-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", "init.mp4", "-hls_flags", "independent_segments+temp_file",
		"-hls_segment_filename", "%05d.m4s", "index.m3u8")
}

func rate(pl plan) string {
	h := pl.video.Height
	if pl.height > 0 {
		h = pl.height
	}
	switch {
	case h <= 360:
		return "1M"
	case h <= 480:
		return "2M"
	case h <= 720:
		return "4M"
	case h <= 1080:
		return "8M"
	}
	return "20M"
}

// playlist waits for the start of the stream and returns the current playlist.
// It holds out briefly for a few segments, because a player that gets only one
// runs out before it asks again.
func (x *session) playlist(ctx context.Context) ([]byte, error) {
	begun := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// On Windows a file opened through a root can still be replaced, which
	// FFmpeg does to this one every few seconds.
	dir, err := os.OpenRoot(x.dir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	for {
		stopped := closed(x.done)
		raw, err := dir.ReadFile("index.m3u8")
		if n := strings.Count(string(raw), "#EXTINF"); err == nil && n > 0 && (n >= 4 || stopped || time.Since(begun) > 3*time.Second) {
			// Without this, some players join near the end as if it were live.
			return []byte(strings.Replace(string(raw), "#EXT-X-PLAYLIST-TYPE:EVENT\n", "#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-START:TIME-OFFSET=0,PRECISE=YES\n", 1)), nil
		}
		// Windows refuses access for the moment in which the file is replaced.
		if stopped && err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if stopped {
			return nil, httpx.Unavailable("This file could not be converted. It may be damaged. The server log has the details.")
		}
		select {
		case <-ctx.Done():
			return nil, httpx.Unavailable("The server took too long to convert this file.")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// tail keeps the last part of what is written to it.
type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	*t = append(*t, p...)
	if len(*t) > 2000 {
		*t = append(tail(nil), (*t)[len(*t)-1000:]...)
	}
	return len(p), nil
}
