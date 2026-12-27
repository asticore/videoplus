package livetv

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
)

const (
	segmentSeconds = 1       // FFmpeg cuts at the first keyframe after this
	maxFeedBytes   = 6 << 30 // of one channel on disk, however long the rewind time is
	stalled        = 20 * time.Second
	// Addresses are written by strangers, so FFmpeg may not open local files.
	protocols = "http,https,httpproxy,tcp,tls,crypto,rtsp,rtmp,rtmps,rtmpt,rtp,udp,srtp,data"
)

// A feed is one channel being received. FFmpeg cuts it into short MPEG-TS files
// without converting it. Players, recordings and other apps all read those
// files, so any number of them use only one connection to the provider.
type feed struct {
	key     string
	dir     string
	window  time.Duration // how much is kept, 0 keeps everything
	heavy   bool          // converts video
	cancel  context.CancelFunc
	stopped chan struct{} // closed when nothing runs any more
	gone    chan struct{} // closed when its files are deleted too

	// Guarded by service.mu.
	users   int
	idle    time.Time
	source  int64 // whose connection it uses, 0 for none
	channel string
	base    *feed // what a converted feed is made from

	mu       sync.Mutex
	segments []segment
	next     int // number of the next segment
	gaps     int // breaks that have left the window
	longest  float64
	bytes    int64
	leftover []string // files that could not be deleted yet
	info     *media.Probe
	ended    bool
	err      error
	update   chan struct{} // closed and replaced at every change
}

type segment struct {
	n       int
	seconds float64
	size    int64
	at      time.Time
	gap     bool // does not continue from the one before
}

func (f *feed) path(n int) string { return filepath.Join(f.dir, strconv.Itoa(n)+".ts") }

func (f *feed) notify() {
	close(f.update)
	f.update = make(chan struct{})
}

func (f *feed) add(seg segment) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now, length, n := time.Now(), time.Duration(seg.seconds*float64(time.Second)), len(f.segments)
	if n > 0 && !seg.gap {
		last := f.segments[n-1]
		seg.at = last.at.Add(time.Duration(last.seconds * float64(time.Second)))
	} else {
		seg.at = now.Add(-length)
	}
	// Many providers begin with a few seconds from before, all at once.
	if early := seg.at.Add(length).Sub(now); early > 0 && f.window > 0 {
		seg.at = seg.at.Add(-early)
		for i := n - 1; i >= 0; i-- {
			f.segments[i].at = f.segments[i].at.Add(-early)
			if f.segments[i].gap {
				break
			}
		}
	}
	f.segments = append(f.segments, seg)
	f.next, f.bytes, f.longest = seg.n+1, f.bytes+seg.size, max(f.longest, seg.seconds)
	total := 0.0
	for _, x := range f.segments {
		total += x.seconds
	}
	for f.window > 0 && len(f.segments) > 8 && (total > f.window.Seconds() || f.bytes > maxFeedBytes) {
		old := f.segments[0]
		f.segments = f.segments[1:]
		total, f.bytes = total-old.seconds, f.bytes-old.size
		if old.gap {
			f.gaps++
		}
		f.leftover = append(f.leftover, f.path(old.n))
	}
	// Windows does not delete a file while somebody reads it.
	f.leftover = slices.DeleteFunc(f.leftover, func(p string) bool {
		err := os.Remove(p)
		return err == nil || errors.Is(err, os.ErrNotExist)
	})
	f.notify()
}

func (f *feed) end(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended, f.err = true, err
	f.notify()
}

// ready waits for the first part and says what the channel is made of.
func (f *feed) ready(ctx context.Context) (media.Probe, error) {
	for {
		f.mu.Lock()
		info, ended, err, update := f.info, f.ended, f.err, f.update
		f.mu.Unlock()
		if info != nil {
			return *info, nil
		}
		if ended {
			if err == nil {
				err = errors.New("the channel sent nothing")
			}
			return media.Probe{}, err
		}
		select {
		case <-ctx.Done():
			return media.Probe{}, ctx.Err()
		case <-update:
		}
	}
}

// playlist describes what is on disk as an HLS playlist.
func (f *feed) playlist() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b bytes.Buffer
	first := f.next
	if len(f.segments) > 0 {
		first = f.segments[0].n
	}
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:%d\n", int(math.Ceil(max(f.longest, 1))), first)
	if f.window == 0 {
		b.WriteString("#EXT-X-PLAYLIST-TYPE:EVENT\n")
	} else {
		fmt.Fprintf(&b, "#EXT-X-DISCONTINUITY-SEQUENCE:%d\n", f.gaps)
	}
	for i, x := range f.segments {
		if x.gap {
			b.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		if i == 0 || x.gap {
			fmt.Fprintf(&b, "#EXT-X-PROGRAM-DATE-TIME:%s\n", x.at.UTC().Format("2006-01-02T15:04:05.000Z"))
		}
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n%d.ts\n", x.seconds, x.n)
	}
	if f.ended {
		b.WriteString("#EXT-X-ENDLIST\n")
	}
	return b.Bytes()
}

// cursor reads a feed from some point on, as it grows.
type cursor struct {
	f    *feed
	next int
}

// from starts at a moment, or as early as is kept. The zero time starts near
// the end, for somebody who tunes in.
func (f *feed) from(at time.Time) *cursor {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := &cursor{f, 0}
	if at.IsZero() {
		c.next = max(0, f.next-3)
		return c
	}
	for _, x := range f.segments {
		if x.at.Add(time.Duration(x.seconds * float64(time.Second))).After(at) {
			c.next = x.n
			return c
		}
	}
	c.next = f.next
	return c
}

// copy writes the next segment to w. It waits when there is none yet, and
// returns io.EOF at the end of the feed.
func (c *cursor) copy(ctx context.Context, w io.Writer) (segment, error) {
	for {
		c.f.mu.Lock()
		var seg segment
		found := false
		if n := len(c.f.segments); n > 0 {
			// A reader that fell behind continues with the oldest that is left.
			i := max(0, c.next-c.f.segments[0].n)
			if found = i < n; found {
				seg = c.f.segments[i]
			}
		}
		ended, err, update := c.f.ended, c.f.err, c.f.update
		c.f.mu.Unlock()
		if found {
			c.next = seg.n + 1
			file, err := os.Open(c.f.path(seg.n))
			if errors.Is(err, os.ErrNotExist) {
				continue // it was removed just now
			}
			if err != nil {
				return seg, err
			}
			_, err = io.Copy(w, file)
			file.Close()
			return seg, err
		}
		if ended {
			if err == nil {
				err = io.EOF
			}
			return segment{}, err
		}
		select {
		case <-ctx.Done():
			return segment{}, ctx.Err()
		case <-update:
		}
	}
}

// stream is one address that a feed can use.
type stream struct {
	id, source            int64
	url, agent, referrer  string
	sourceName            string
	limit                 int
	catchup, catchupSrc   string
	catchupDays           int
	key, timeZone, server string
}

// streams lists a channel's addresses with the most promising first.
func (s *service) streams(ctx context.Context, channel int64) ([]stream, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.source_id, t.url, CASE t.user_agent WHEN '' THEN x.user_agent ELSE t.user_agent END, t.referrer, x.name,
		CASE x.max_streams WHEN 0 THEN x.found_max ELSE x.max_streams END, t.catchup, t.catchup_source, t.catchup_days, t.key, x.time_zone, x.url
		FROM livetv_streams t JOIN livetv_sources x ON x.id = t.source_id WHERE t.channel_id = ? ORDER BY t.missing_at > 0, t.fails >= 2, t.position, t.id`, channel)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stream
	for rows.Next() {
		var x stream
		if err := rows.Scan(&x.id, &x.source, &x.url, &x.agent, &x.referrer, &x.sourceName, &x.limit, &x.catchup, &x.catchupSrc, &x.catchupDays, &x.key, &x.timeZone, &x.server); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *service) tried(id int64, err error) {
	msg, n := "", 0
	if err != nil {
		msg, n = redact(err.Error()), 1
	}
	if _, e := s.db.Exec(`UPDATE livetv_streams SET fails = CASE ? WHEN 0 THEN 0 ELSE fails + 1 END, error = ?, tried_at = ? WHERE id = ?`, n, msg, db.Now(), id); e != nil {
		s.log.Error("could not save the state of a channel", "error", e)
	}
}

// inUse counts connections to a source. The caller holds s.mu.
func (s *service) inUse(source int64) int {
	n := 0
	for _, f := range s.feeds {
		if f.source == source {
			n++
		}
	}
	return n
}

// connect reserves one of a source's connections for a feed. It ends feeds that
// nobody watches any more, and a running channel check, to make room.
func (s *service) connect(f *feed, x stream) bool {
	for {
		s.mu.Lock()
		if x.limit == 0 || s.inUse(x.source) < x.limit && s.probes[x.source] == nil {
			f.source = x.source
			s.mu.Unlock()
			return true
		}
		if s.inUse(x.source) < x.limit {
			stop := s.probes[x.source]
			s.mu.Unlock()
			stop()
			time.Sleep(20 * time.Millisecond) // until the check has let go
			continue
		}
		var spare *feed
		for _, o := range s.feeds {
			if o != f && o.source == x.source && s.unused(o) && (spare == nil || o.idle.Before(spare.idle)) {
				spare = o
			}
		}
		if spare == nil {
			s.mu.Unlock()
			return false
		}
		s.drop(spare)
		s.mu.Unlock()
		<-spare.stopped
	}
}

// unused reports whether nobody watches a feed, or a feed converted from it. The
// caller holds s.mu.
func (s *service) unused(f *feed) bool {
	n := f.users
	for _, o := range s.feeds {
		if o.base == f && o.users == 0 {
			n--
		}
	}
	return n <= 0
}

func (s *service) disconnect(f *feed) {
	s.mu.Lock()
	f.source = 0
	s.mu.Unlock()
}

// drop stops a feed. The caller holds s.mu.
func (s *service) drop(f *feed) {
	if s.feeds[f.key] == f {
		delete(s.feeds, f.key)
	}
	f.cancel()
	for _, o := range s.feeds {
		if o.base == f {
			s.drop(o)
		}
	}
}

// hold returns the running feed with this key, or starts one. The caller must
// let go of it later. It returns nil while the module is being switched off.
func (s *service) hold(key, channel string, window time.Duration, heavy bool, run func(ctx context.Context, f *feed) error) (*feed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.ctx == nil {
		return nil, httpx.Unavailable("Live TV is being switched off.")
	}
	if f := s.feeds[key]; f != nil {
		f.mu.Lock()
		ended := f.ended && f.window > 0
		f.mu.Unlock()
		if !ended {
			f.users++
			return f, nil
		}
		s.drop(f)
	}
	if heavy {
		n := 0
		for _, f := range s.feeds {
			if f.heavy && f.users == 0 {
				s.drop(f)
			} else if f.heavy {
				n++
			}
		}
		if limit := s.maxHeavy; n >= limit {
			return nil, httpx.Unavailable("The server is already converting %d channels. Try again when someone has finished watching.", n)
		}
	}
	dir := filepath.Join(s.streamDir(), fmt.Sprintf("%d", time.Now().UnixNano()))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	f := &feed{key: key, dir: dir, window: window, heavy: heavy, cancel: cancel, stopped: make(chan struct{}), gone: make(chan struct{}), users: 1, channel: channel, update: make(chan struct{})}
	s.feeds[key] = f
	go func() {
		defer close(f.gone)
		err := run(ctx, f)
		if ctx.Err() != nil {
			err = errors.New("the stream was stopped")
		}
		f.end(err)
		s.disconnect(f)
		close(f.stopped)
		// What was received stays until nobody uses it.
		<-ctx.Done()
		for range 20 {
			if err = os.RemoveAll(f.dir); err == nil {
				break
			}
			time.Sleep(250 * time.Millisecond) // Windows: somebody is still reading
		}
		if err != nil {
			s.log.Warn("could not delete temporary video", "error", err)
		}
	}()
	return f, nil
}

func (s *service) letGo(f *feed) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f.users--
	f.idle = time.Now()
}

// tidy ends feeds and sessions that nobody uses.
func (s *service) tidy(context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, x := range s.sessions {
		if time.Since(x.touched) > sessionIdle {
			s.endSession(id)
		}
	}
	for _, f := range s.feeds {
		if f.users == 0 && time.Since(f.idle) > s.linger {
			s.drop(f)
		}
	}
}

func (s *service) stopAll() {
	s.mu.Lock()
	s.closing = true
	clear(s.sessions)
	var all []*feed
	for _, f := range s.feeds {
		all = append(all, f)
		s.drop(f)
	}
	s.mu.Unlock()
	for _, f := range all {
		<-f.gone
	}
}

// live is the feed of a channel as it is on now.
func (s *service) live(ctx context.Context, channel int64, name string) (*feed, error) {
	set, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	return s.hold(fmt.Sprintf("live:%d", channel), name, time.Duration(max(1, set.RewindMinutes))*time.Minute, false, func(ctx context.Context, f *feed) error {
		return s.receive(ctx, f, channel)
	})
}

var errBusy = errors.New("busy")

// receive keeps a channel going. When an address fails it tries the next.
func (s *service) receive(ctx context.Context, f *feed, channel int64) error {
	last := time.Now() // when it last worked
	var problem error
	for ctx.Err() == nil {
		list, err := s.streams(ctx, channel)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return httpx.NotFound("That channel was not found.")
		}
		busy, names, sources := 0, []string{}, []int64{}
		for _, x := range list {
			if !s.connect(f, x) {
				if busy++; !slices.Contains(names, x.sourceName) {
					names, sources = append(names, x.sourceName), append(sources, x.source)
				}
				continue
			}
			begun, had := time.Now(), f.count()
			err := s.pull(ctx, f, s.receiveArgs(x.url, x, 1), nil)
			if err != nil && ctx.Err() == nil && f.count() == had && unclearRe.MatchString(err.Error()) {
				err = s.pull(ctx, f, s.receiveArgs(x.url, x, 6), nil)
			}
			s.disconnect(f)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if f.count() > had {
				s.tried(x.id, nil)
				last = time.Now()
				if time.Since(begun) > 30*time.Second {
					break // it worked for a while, so start with the best again
				}
				continue
			}
			if err == nil {
				err = errors.New("the channel sent nothing")
			}
			problem = err
			s.tried(x.id, err)
		}
		if busy == len(list) && f.count() == 0 {
			return httpx.Unavailable("All connections of %s are in use: %s. Stop one of them first.", strings.Join(names, " and "), s.watching(sources))
		}
		if time.Since(last) > s.giveUp || f.count() == 0 {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	if problem != nil {
		s.log.Info("channel does not work", "channel", f.channel, "error", redact(problem.Error()))
	}
	return httpx.Unavailable("%s is not working right now.", f.channel)
}

// watching names the channels that use the connections of these sources.
func (s *service) watching(sources []int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, f := range s.feeds {
		if slices.Contains(sources, f.source) && !slices.Contains(out, f.channel) {
			out = append(out, f.channel)
		}
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

func (f *feed) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.next
}

// What FFmpeg says when it looked at too little of a channel to understand it.
var unclearRe = regexp.MustCompile(`(?i)codec parameters|dimensions not set|unspecified|does not contain any stream|matches no streams`)

// receiveArgs reads an address without converting anything. FFmpeg first looks at
// this many seconds, which is most of what changing the channel takes.
func (s *service) receiveArgs(address string, x stream, seconds int) []string {
	args := []string{"-protocol_whitelist", protocols}
	switch scheme, _, _ := strings.Cut(strings.ToLower(address), ":"); scheme {
	case "http", "https":
		agent := x.agent
		if agent == "" {
			agent = defaultAgent
		}
		args = append(args, "-user_agent", oneLine(agent), "-rw_timeout", "15000000")
		if x.referrer != "" {
			args = append(args, "-headers", "Referer: "+oneLine(x.referrer)+"\r\n")
		}
	case "rtsp", "rtsps":
		args = append(args, "-rtsp_transport", "tcp")
	}
	return append(args, "-fflags", "+genpts", "-analyzeduration", strconv.Itoa(seconds*1e6), "-probesize", strconv.Itoa(seconds*4e6), "-i", address, "-map", "0:v:0?", "-map", "0:a?", "-c", "copy")
}

func oneLine(s string) string { return strings.NewReplacer("\r", "", "\n", "").Replace(s) }

// pull runs FFmpeg once and adds what it writes to the feed. args hold the
// input and codecs.
func (s *service) pull(ctx context.Context, f *feed, args []string, stdin io.Reader) error {
	bin, err := s.media.FFmpeg()
	if err != nil {
		return httpx.Unavailable("FFmpeg is not installed on the server. Live TV needs it.")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	start := f.count()
	args = append(append([]string{"-hide_banner", "-loglevel", "error", "-nostdin"}, args...), "-sn", "-dn", "-max_muxing_queue_size", "2048",
		"-f", "segment", "-segment_format", "mpegts", "-segment_time", strconv.Itoa(segmentSeconds), "-segment_start_number", strconv.Itoa(start),
		"-segment_list", "pipe:1", "-segment_list_type", "csv", "%d.ts")
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir, cmd.Stdin, cmd.WaitDelay = f.dir, stdin, 5*time.Second
	stderr := new(tail)
	cmd.Stderr = stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	var quiet atomic.Bool
	watch := time.AfterFunc(stalled+10*time.Second, func() { quiet.Store(true); cancel() })
	defer watch.Stop()
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		watch.Reset(stalled)
		p := strings.Split(lines.Text(), ",")
		if len(p) != 3 {
			continue
		}
		n, err1 := strconv.Atoi(strings.TrimSuffix(p[0], ".ts"))
		from, err2 := strconv.ParseFloat(p[1], 64)
		to, err3 := strconv.ParseFloat(p[2], 64)
		if errors.Join(err1, err2, err3) != nil {
			continue
		}
		st, err := os.Stat(f.path(n))
		if err != nil || st.Size() == 0 {
			continue
		}
		f.mu.Lock()
		known := f.info != nil
		f.mu.Unlock()
		if !known {
			// Looking at the file does not cost a second connection.
			info, err := s.media.Probe(ctx, "file:"+f.path(n), "")
			if err != nil || info.Video == nil && len(info.Audio) == 0 {
				continue
			}
			f.mu.Lock()
			f.info = &info
			f.mu.Unlock()
		}
		seconds := to - from
		if seconds <= 0 || seconds > 120 { // clocks of some channels jump
			seconds = segmentSeconds
		}
		f.add(segment{n: n, seconds: seconds, size: st.Size(), gap: n == start && start > 0})
	}
	err = cmd.Wait()
	switch {
	case quiet.Load():
		return errors.New("the channel stopped sending")
	case err != nil && ctx.Err() == nil:
		if msg := lastLine(string(*stderr)); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndexByte(s, '\n')+1:])
}

// tail keeps the last part of what is written to it.
type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	*t = append(*t, p...)
	if len(*t) > 4000 {
		*t = append(tail(nil), (*t)[len(*t)-2000:]...)
	}
	return len(p), nil
}

// converted is a feed that players without the right codecs can use.
func (s *service) converted(base *feed, copyVideo bool, height int) (*feed, error) {
	name := fmt.Sprintf("%s/h264-%d", base.key, height)
	if copyVideo {
		name = base.key + "/aac"
	}
	return s.hold(name, base.channel, base.window, !copyVideo, func(ctx context.Context, f *feed) error {
		s.mu.Lock()
		base.users++
		f.base = base
		s.mu.Unlock()
		defer s.letGo(base)
		run := func(enc media.H264) error {
			in, out := io.Pipe()
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			c := base.from(time.Time{})
			if base.window == 0 {
				c.next = 0
			}
			go func() {
				for {
					if _, err := c.copy(ctx, out); err != nil {
						out.CloseWithError(io.EOF) // FFmpeg then finishes what it has
						return
					}
				}
			}()
			defer in.Close()
			return s.pull(ctx, f, convertArgs(copyVideo, height, enc), in)
		}
		enc := media.Software
		if !copyVideo {
			enc = s.media.Encoder(ctx)
		}
		err := run(enc)
		if err != nil && ctx.Err() == nil && f.count() == 0 && enc.Encoder != media.Software.Encoder {
			s.log.Warn("graphics hardware could not convert this channel; using the processor", "encoder", enc.Encoder, "error", err)
			err = run(media.Software)
		}
		if err != nil && ctx.Err() == nil {
			s.log.Error("could not convert a channel", "channel", f.channel, "error", redact(err.Error()))
			return httpx.Unavailable("%s could not be converted for this device.", f.channel)
		}
		return nil
	})
}

func convertArgs(copyVideo bool, height int, enc media.H264) []string {
	args := []string{"-fflags", "+genpts", "-analyzeduration", "2000000", "-probesize", "3000000"}
	if !copyVideo && enc.Encoder != media.Software.Encoder {
		args = append(append(args, enc.Input...), "-hwaccel", "auto")
	}
	args = append(args, "-f", "mpegts", "-i", "pipe:0", "-map", "0:v:0?", "-map", "0:a:0?")
	if copyVideo {
		args = append(args, "-c:v", "copy")
	} else {
		scale := "scale=trunc(iw/2)*2:trunc(ih/2)*2"
		if height > 0 {
			scale = fmt.Sprintf("scale=-2:min(%d\\,trunc(ih/2)*2)", height)
		}
		args = append(args, "-vf", "yadif=deint=interlaced,"+scale+","+enc.Filter, "-c:v", enc.Encoder)
		args = append(args, enc.Output...)
		rate := map[bool]string{true: "4M", false: "8M"}[height > 0 && height <= 720]
		if enc.Encoder != media.Software.Encoder {
			args = append(args, "-b:v", rate)
		}
		args = append(args, "-maxrate", rate, "-bufsize", "16M", "-force_key_frames", "expr:gte(t,n_forced)")
	}
	return append(args, "-c:a", "aac", "-ac", "2", "-b:a", "192k")
}
