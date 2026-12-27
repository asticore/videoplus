package jellyfin

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/playback"
)

// Jellyfin apps expect a converted video as one stream of its full length, and
// jump around in it. The core converts from a starting point onwards. A stream
// joins the two: it lists every 4-second part up front, has the core start over
// when someone jumps, and moves the times in each part to where they belong.
//
// The video is always converted, never copied, because only then does every part
// start exactly where the list says.
type stream struct {
	user, item, file int64
	token            string
	audio            *int
	height           int
	duration         int64
	fps              float64

	mu     sync.Mutex
	used   time.Time
	core   string // the core's session, "" before the first part is asked for
	first  int    // the part that session starts with
	last   int    // the furthest part that was asked for
	offset int64  // where it starts, in milliseconds
	init   []byte
	scales map[uint32]uint32 // time units per second of each track
}

const (
	partMs = 4000 // matches the core's segments
	ahead  = 6    // how many parts to wait for rather than start over
)

func parts(duration int64) int {
	n := int((duration + partMs - 1) / partMs)
	if n > 1 && duration%partMs > 0 && duration%partMs < 1000 {
		n-- // a very short last part may have no picture, so it joins the one before
	}
	return max(1, n)
}

// playlist answers both the list of streams and the list of parts.
func (s *service) playlist(c *call, master bool) error {
	_, f, err := s.chosen(c, c.get("mediaSourceId"))
	if err != nil {
		return err
	}
	if f.Probe.DurationMs <= 0 || f.Probe.Container == "" {
		return httpx.Unavailable("This file has to be converted, and its details have not been read. Install FFmpeg on the server and scan the library again.")
	}
	q := url.Values{}
	for _, name := range []string{"MediaSourceId", "PlaySessionId", "AudioStreamIndex", "MaxHeight", "VideoBitRate", "StartTimeTicks"} {
		if v := c.get(name); v != "" {
			q.Set(name, v)
		}
	}
	q.Set("ApiKey", c.token)
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n")
	if master {
		more := ""
		if strings.EqualFold(c.get("subtitleMethod"), "Hls") {
			for _, t := range f.Probe.Subtitles {
				if !t.Convertible() {
					continue
				}
				more = `,SUBTITLES="subs"`
				name := strings.NewReplacer(`"`, "'", "\n", " ", "\r", " ").Replace(label(t.Title, t.Language, strconv.Itoa(t.Index)))
				lang := ""
				if t.Language != "" {
					lang = fmt.Sprintf(`,LANGUAGE="%s"`, strings.NewReplacer(`"`, "", "\n", "", "\r", "").Replace(t.Language))
				}
				fmt.Fprintf(&b, "#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID=\"subs\",NAME=\"%s\"%s,DEFAULT=%s,FORCED=%s,AUTOSELECT=YES,URI=\"%s/Subtitles/%d/subtitles.m3u8?ApiKey=%s\"\n",
					name, lang, yes(t.Default), yes(t.Forced), s.id(idFile, f.ID), t.Index, url.QueryEscape(c.token))
			}
		}
		fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=8000000%s\nmain.m3u8?%s\n", more, q.Encode())
	} else {
		n := parts(f.Probe.DurationMs)
		fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:5\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n#EXT-X-MAP:URI=\"hls1/main/init.mp4?%s\"\n", q.Encode())
		for i := range n {
			ms := int64(partMs)
			if i == n-1 {
				ms = f.Probe.DurationMs - int64(i)*partMs
			}
			fmt.Fprintf(&b, "#EXTINF:%.3f,\nhls1/main/%d.mp4?%s\n", float64(ms)/1000, i, q.Encode())
		}
		b.WriteString("#EXT-X-ENDLIST\n")
	}
	c.w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	c.w.Header().Set("Cache-Control", "no-store")
	_, err = c.w.Write([]byte(b.String()))
	return err
}

func yes(b bool) string {
	if b {
		return "YES"
	}
	return "NO"
}

func streamKey(user int64, session string) string { return fmt.Sprintf("%d/%s", user, session) }

// segment answers Videos/{id}/hls1/main/{n}.mp4.
func (s *service) segment(c *call) error {
	name, _, _ := strings.Cut(c.path[2], ".")
	n, err := strconv.Atoi(name)
	if err != nil && name != "init" || n < 0 {
		return httpx.NotFound("That was not found.")
	}
	item, f, err := s.chosen(c, c.get("mediaSourceId"))
	if err != nil {
		return err
	}
	if n >= parts(f.Probe.DurationMs) {
		return httpx.NotFound("That was not found.")
	}
	var audio *int
	if i, err := strconv.Atoi(c.get("audioStreamIndex")); err == nil && i >= 0 {
		audio = &i
	}
	tall := c.int("maxHeight", 0)
	if rate, err := strconv.ParseInt(c.get("videoBitRate"), 10, 64); err == nil && height(rate) > 0 && (tall == 0 || height(rate) < tall) {
		tall = height(rate)
	}
	// Different choices make different streams, even if an app reuses its session.
	key := streamKey(c.user.ID, c.get("playSessionId"))
	s.mu.Lock()
	x := s.streams[key]
	var old *stream
	if x == nil || x.item != item.ID || x.file != f.ID || x.height != tall || (x.audio == nil) != (audio == nil) || audio != nil && *x.audio != *audio {
		old = x
		x = &stream{user: c.user.ID, item: item.ID, file: f.ID, token: c.token, audio: audio, height: tall, duration: f.Probe.DurationMs, used: time.Now()}
		if v := f.Probe.Video; v != nil {
			x.fps = v.FPS
		}
		s.streams[key] = x
	}
	s.forget()
	s.mu.Unlock()
	if old != nil {
		old.mu.Lock()
		id := old.core
		old.core = ""
		old.mu.Unlock()
		s.endCore(old.token, id)
	}

	var body []byte
	if name == "init" {
		// Start where the app is about to go, not at the beginning.
		start, _ := strconv.ParseInt(c.get("startTimeTicks"), 10, 64)
		body, err = s.header(c, x, min(int(max(0, start)/ticks/partMs), parts(x.duration)-1))
	} else {
		body, err = s.part(c, x, n)
	}
	if err != nil {
		return err
	}
	c.w.Header().Set("Content-Type", "video/mp4")
	c.w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(c.w, c.r, "", time.Time{}, bytes.NewReader(body))
	return nil
}

// forget drops streams nobody has used for a while. The core has already ended
// their conversions by then. Call it with the lock held.
func (s *service) forget() {
	for key, x := range s.streams {
		if x.mu.TryLock() {
			if time.Since(x.used) > time.Hour {
				delete(s.streams, key)
			}
			x.mu.Unlock()
		}
	}
}

func (s *service) header(c *call, x *stream, start int) ([]byte, error) {
	x.mu.Lock()
	raw := x.init
	x.mu.Unlock()
	if raw != nil {
		return raw, nil
	}
	if _, err := s.part(c, x, start); err != nil {
		return nil, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.init, nil
}

// begin has the core convert from part n. Call it with the stream's lock held.
func (s *service) begin(c *call, x *stream, n int) error {
	// The core does not start within the last 5 seconds.
	n = min(n, int(max(0, x.duration-5000)/partMs))
	at := int64(n) * partMs
	if x.fps > 0 {
		// Starting on a frame makes the parts that follow line up.
		at = int64(math.Floor(math.Ceil(float64(at)/1000*x.fps-1e-6) / x.fps * 1000))
	}
	var out playback.Playback
	// A client that can play nothing gets everything converted.
	if err := s.core(c.r.Context(), c.r, x.token, "POST", fmt.Sprintf("/api/items/%d/playback", x.item),
		playback.Request{FileID: x.file, StartMs: at, AudioIndex: x.audio, MaxHeight: x.height, Replaces: x.core}, &out); err != nil {
		return err
	}
	if out.SessionID == "" {
		return httpx.Unavailable("This file could not be converted.")
	}
	x.core, x.first, x.last, x.offset = out.SessionID, n, n, out.StartMs
	return nil
}

// part returns part n, starting or restarting the conversion if it is not on its way.
func (s *service) part(c *call, x *stream, n int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(c.r.Context(), 40*time.Second)
	defer cancel()
	begun, restarts := time.Now(), 0
	restart := func() error {
		if restarts++; restarts > 2 {
			return httpx.Unavailable("This part of the video could not be converted.")
		}
		begun = time.Now()
		return s.begin(c, x, n)
	}
	x.mu.Lock()
	x.used = time.Now()
	if x.core == "" || n < x.first || n > x.last+ahead {
		if err := restart(); err != nil {
			x.mu.Unlock()
			return nil, err
		}
	}
	x.mu.Unlock()
	for {
		x.mu.Lock()
		id, first, offset := x.core, x.first, x.offset
		x.mu.Unlock()
		if id == "" || n < first {
			return nil, httpx.NotFound("The app has moved to another part of the video.")
		}
		a, err := s.raw(ctx, c.r, x.token, "GET", fmt.Sprintf("/api/streams/%s/%05d.m4s", id, n-first), nil)
		if err != nil {
			return nil, err
		}
		if a.status == http.StatusOK {
			raw, aligned, err := s.place(ctx, c, x, id, a.Bytes(), int64(n-first)*partMs, offset)
			if err != nil {
				return nil, err
			}
			if aligned || n == first {
				x.mu.Lock()
				if x.core == id {
					x.last = max(x.last, n)
				}
				x.mu.Unlock()
				return raw, nil
			}
		} else if time.Since(begun) < 3*time.Second {
			if err := wait(ctx); err != nil {
				return nil, err
			}
			continue
		} else {
			// It is taking long. Ask the core whether it is still at it.
			list, err := s.raw(ctx, c.r, x.token, "GET", "/api/streams/"+id+"/index.m3u8", nil)
			if err != nil {
				return nil, err
			}
			if list.status == http.StatusOK {
				if strings.Contains(list.String(), "#EXT-X-ENDLIST") && !strings.Contains(list.String(), fmt.Sprintf("%05d.m4s", n-first)) {
					// The picture ended before the sound did. An empty part ends it quietly.
					return []byte{}, nil
				}
				if err := wait(ctx); err != nil {
					return nil, err
				}
				continue
			}
			if list.status != http.StatusNotFound {
				return nil, httpx.Unavailable("This file could not be converted. It may be damaged. The server log has the details.")
			}
		}
		// The session ended while paused, or its parts do not line up.
		x.mu.Lock()
		if x.core == id {
			err = restart()
		}
		x.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
}

func wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return httpx.Unavailable("The server took too long to convert this file.")
	case <-time.After(100 * time.Millisecond):
		return nil
	}
}

// place moves a part to its time in the whole video. aligned is false when the
// part does not start where it should.
func (s *service) place(ctx context.Context, c *call, x *stream, id string, raw []byte, expect, offset int64) ([]byte, bool, error) {
	x.mu.Lock()
	scales := x.scales
	x.mu.Unlock()
	if scales == nil {
		// The first part is there, so the header is complete.
		a, err := s.raw(ctx, c.r, x.token, "GET", "/api/streams/"+id+"/init.mp4", nil)
		if err != nil {
			return nil, false, err
		}
		if scales = timescales(a.Bytes()); a.status != http.StatusOK || len(scales) == 0 {
			return nil, false, httpx.Unavailable("This file could not be converted.")
		}
		x.mu.Lock()
		x.init, x.scales = a.Bytes(), scales
		x.mu.Unlock()
	}
	start, found := shift(raw, scales, offset)
	return raw, found && start > expect-1000 && start < expect+1000, nil
}

// boxes calls fn for each box of an MP4 file. body shares memory with raw.
func boxes(raw []byte, fn func(kind string, body []byte)) {
	for len(raw) >= 8 {
		size, head := uint64(binary.BigEndian.Uint32(raw)), uint64(8)
		if size == 1 && len(raw) >= 16 {
			size, head = binary.BigEndian.Uint64(raw[8:]), 16
		}
		if size < head || size > uint64(len(raw)) {
			return
		}
		fn(string(raw[4:8]), raw[head:size])
		raw = raw[size:]
	}
}

func timescales(raw []byte) map[uint32]uint32 {
	out := map[uint32]uint32{}
	boxes(raw, func(kind string, moov []byte) {
		if kind != "moov" {
			return
		}
		boxes(moov, func(kind string, trak []byte) {
			if kind != "trak" {
				return
			}
			var id, scale uint32
			boxes(trak, func(kind string, b []byte) {
				if kind == "tkhd" {
					id = field(b, 12, 20)
				}
				if kind == "mdia" {
					boxes(b, func(kind string, b []byte) {
						if kind == "mdhd" {
							scale = field(b, 12, 20)
						}
					})
				}
			})
			if id != 0 && scale != 0 {
				out[id] = scale
			}
		})
	})
	return out
}

// field reads a number whose place depends on the version of the box.
func field(b []byte, v0, v1 int) uint32 {
	at := v0
	if len(b) > 0 && b[0] == 1 {
		at = v1
	}
	if len(b) < at+4 {
		return 0
	}
	return binary.BigEndian.Uint32(b[at:])
}

// shift adds an offset to every time in a part, and returns when the part
// started before that, in milliseconds.
func shift(raw []byte, scales map[uint32]uint32, offset int64) (start int64, found bool) {
	add := func(b []byte, at int, scale uint32) int64 {
		by := uint64(offset) * uint64(scale) / 1000
		if b[0] == 1 && len(b) >= at+8 {
			t := binary.BigEndian.Uint64(b[at:])
			binary.BigEndian.PutUint64(b[at:], t+by)
			return int64(t * 1000 / uint64(scale))
		}
		if b[0] == 0 && len(b) >= at+4 {
			t := binary.BigEndian.Uint32(b[at:])
			binary.BigEndian.PutUint32(b[at:], t+uint32(by))
			return int64(uint64(t) * 1000 / uint64(scale))
		}
		return 0
	}
	boxes(raw, func(kind string, b []byte) {
		switch kind {
		case "sidx":
			if len(b) >= 16 {
				if scale := binary.BigEndian.Uint32(b[8:]); scale > 0 {
					add(b, 12, scale)
				}
			}
		case "moof":
			boxes(b, func(kind string, traf []byte) {
				if kind != "traf" {
					return
				}
				var scale uint32
				boxes(traf, func(kind string, b []byte) {
					if kind == "tfhd" && len(b) >= 8 {
						scale = scales[binary.BigEndian.Uint32(b[4:])]
					}
					if kind == "tfdt" && scale > 0 && len(b) >= 8 {
						if t := add(b, 4, scale); !found {
							start, found = t, true
						}
					}
				})
			})
		}
	})
	return start, found
}

func (s *service) running(c *call, session string) *stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams[streamKey(c.user.ID, session)]
}

// touch keeps a conversion alive while the app is paused.
func (s *service) touch(c *call, session string) {
	x := s.running(c, session)
	if x == nil {
		return
	}
	x.mu.Lock()
	x.used = time.Now()
	id := x.core
	x.mu.Unlock()
	if id == "" {
		return
	}
	if err := s.core(c.r.Context(), c.r, x.token, "POST", "/api/streams/"+id+"/ping", nil, nil); err != nil {
		s.Log.Debug("a converted stream had already ended", "error", err)
	}
}

func (s *service) endStream(c *call, session string) {
	x := s.running(c, session)
	if x == nil {
		return
	}
	s.mu.Lock()
	delete(s.streams, streamKey(c.user.ID, session))
	s.mu.Unlock()
	x.mu.Lock()
	id := x.core
	x.core = ""
	x.mu.Unlock()
	s.endCore(x.token, id)
}
