package music

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

// Playing without gaps needs every song in the same form, with exact lengths.
// MP3 and AAC pad the ends of a song, and players leave that in. So a song is
// turned into FLAC inside MP4 once, which has no padding, and the web player
// joins the pieces of one song to the next. A FLAC file is only repacked.

// Parts is a song in pieces of a few seconds.
type Parts struct {
	URL   string `json:"url"`   // ask for a byte range
	Type  string `json:"type"`  // for MediaSource
	Init  int64  `json:"init"`  // the first bytes, needed before any piece
	Parts []Part `json:"parts"` // in order
}

type Part struct {
	At   float64 `json:"at"` // seconds from the start of the song
	From int64   `json:"from"`
	To   int64   `json:"to"` // the last byte
}

const (
	mimeType     = `audio/mp4; codecs="flac"`
	maxPrepared  = 1 << 30 // bytes kept in the cache
	prepareLimit = 10 * time.Minute
)

// prepared returns the MP4 of a song, making it first when needed.
func (s *service) prepared(ctx context.Context, f library.MediaFile) (string, error) {
	if len(f.Probe.Audio) == 0 && f.Probe.Container != "" {
		return "", httpx.BadRequest("There is no sound in %s.", f.Name)
	}
	src, info, err := s.nodes.Open(ctx, *f.Location)
	if err != nil {
		return "", offline(err, f.Name)
	}
	rate := flacRate(src)
	src.Close()
	final := filepath.Join(s.cache, fmt.Sprintf("%d-%d-%d.mp4", f.ID, info.Size, info.Modified))
	h := fnv.New32a()
	h.Write([]byte(final))
	lock := &s.making[h.Sum32()%uint32(len(s.making))]
	lock.Lock()
	defer lock.Unlock()
	if _, err := os.Stat(final); err == nil {
		now := time.Now()
		return final, os.Chtimes(final, now, now) // the oldest is removed first
	}
	if err := os.MkdirAll(s.cache, 0o750); err != nil {
		return "", err
	}
	in, err := s.nodes.Input(ctx, *f.Location)
	if err != nil {
		return "", offline(err, f.Name)
	}
	args := []string{"-i", in, "-map", "0:a:0", "-map_metadata", "-1", "-map_chapters", "-1"}
	if rate > 0 && rate <= 48000 {
		args = append(args, "-c:a", "copy")
	} else {
		// Browsers play at most 48 kHz as it is. Songs that lost data before do
		// not gain anything from more than 16 bits.
		format := "aformat=sample_rates=48000|44100|32000|24000|22050|16000|11025|8000:channel_layouts=mono|stereo"
		if !lossless(f) {
			format += ":sample_fmts=s16"
		}
		args = append(args, "-af", format, "-c:a", "flac", "-compression_level", "3")
	}
	tmp := final + ".tmp"
	defer os.Remove(tmp)
	run, cancel := context.WithTimeout(ctx, prepareLimit)
	defer cancel()
	args = append(args, "-strict", "-2", "-f", "mp4", "-movflags", "+empty_moov+default_base_moof", "-frag_duration", "4000000", "file:"+tmp)
	if err := s.media.Run(run, args...); err != nil {
		if errors.Is(err, media.ErrNoFFmpeg) {
			return "", httpx.Unavailable("FFmpeg is needed to play this. Settings, Health says how to install it.")
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		s.log.Warn("could not prepare a song", "file", f.Location.Rel, "error", err)
		return "", httpx.BadRequest("%s can't be played. It may be damaged.", f.Name)
	}
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	s.trim(final)
	return final, nil
}

func offline(err error, what string) error {
	switch {
	case errors.Is(err, nodes.ErrOffline):
		return httpx.Unavailable("The computer that has %s is offline.", what)
	case errors.Is(err, fs.ErrNotExist):
		return httpx.NotFound("%s is no longer there. Scan the library again.", what)
	}
	return err
}

func lossless(f library.MediaFile) bool {
	if len(f.Probe.Audio) == 0 {
		return false
	}
	c := f.Probe.Audio[0].Codec
	return slices.Contains([]string{"flac", "alac", "ape", "wavpack", "tta", "wmalossless"}, c) || strings.HasPrefix(c, "pcm_")
}

// flacRate returns the sample rate of a FLAC file, or 0 for anything else.
func flacRate(r io.Reader) int {
	b := make([]byte, 22)
	if _, err := io.ReadFull(r, b); err != nil || string(b[:4]) != "fLaC" {
		return 0
	}
	return int(b[18])<<12 | int(b[19])<<4 | int(b[20])>>4
}

// trim removes what was played longest ago once the cache is full.
func (s *service) trim(keep string) {
	entries, err := os.ReadDir(s.cache)
	if err != nil {
		return
	}
	var list []fs.FileInfo
	total := int64(0)
	for _, e := range entries {
		if i, err := e.Info(); err == nil {
			list, total = append(list, i), total+i.Size()
		}
	}
	slices.SortFunc(list, func(a, b fs.FileInfo) int { return cmp.Compare(a.ModTime().UnixNano(), b.ModTime().UnixNano()) })
	for _, i := range list {
		if total <= maxPrepared {
			return
		}
		if p := filepath.Join(s.cache, i.Name()); p != keep && os.Remove(p) == nil {
			total -= i.Size()
		}
	}
}

type box struct {
	kind      string
	from, end int64 // with its header
	body      int64
}

// boxes lists the MP4 boxes between two places.
func boxes(r io.ReaderAt, from, end int64) ([]box, error) {
	var out []box
	for from+8 <= end {
		var h [16]byte
		if _, err := r.ReadAt(h[:8], from); err != nil {
			return nil, err
		}
		size, head := int64(binary.BigEndian.Uint32(h[:4])), int64(8)
		switch size {
		case 0:
			size = end - from
		case 1:
			if _, err := r.ReadAt(h[8:], from+8); err != nil {
				return nil, err
			}
			size, head = int64(binary.BigEndian.Uint64(h[8:])), 16
		}
		if size < head || from+size > end {
			return nil, errors.New("the prepared song is damaged")
		}
		out = append(out, box{string(h[4:8]), from, from + size, from + head})
		from += size
	}
	return out, nil
}

// inside walks down a path of boxes and returns the last one.
func inside(r io.ReaderAt, b box, path ...string) (box, error) {
	for _, want := range path {
		list, err := boxes(r, b.body, b.end)
		if err != nil {
			return b, err
		}
		i := slices.IndexFunc(list, func(x box) bool { return x.kind == want })
		if i < 0 {
			return b, fmt.Errorf("the prepared song has no %s", want)
		}
		b = list[i]
	}
	return b, nil
}

// versioned reads a number whose place and size depend on the box's version.
func versioned(r io.ReaderAt, b box, skip32, skip64 int64, wide bool) (uint64, error) {
	var h [1]byte
	if _, err := r.ReadAt(h[:], b.body); err != nil {
		return 0, err
	}
	at, size := b.body+4+skip32, 4
	if h[0] == 1 {
		at = b.body + 4 + skip64
		if wide {
			size = 8
		}
	}
	buf := make([]byte, 8)
	if _, err := r.ReadAt(buf[8-size:], at); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(buf), nil
}

// parts finds the pieces of a prepared song.
func parts(file string) (Parts, error) {
	p := Parts{Type: mimeType, Parts: []Part{}}
	f, err := os.Open(file)
	if err != nil {
		return p, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return p, err
	}
	list, err := boxes(f, 0, st.Size())
	if err != nil {
		return p, err
	}
	scale := uint64(0)
	for i, b := range list {
		switch b.kind {
		case "moov":
			h, err := inside(f, b, "trak", "mdia", "mdhd")
			if err != nil {
				return p, err
			}
			if scale, err = versioned(f, h, 8, 16, false); err != nil {
				return p, err
			}
		case "moof":
			if scale == 0 || i+1 >= len(list) {
				return p, errors.New("the prepared song is damaged")
			}
			if len(p.Parts) == 0 {
				p.Init = b.from
			}
			t, err := inside(f, b, "traf", "tfdt")
			if err != nil {
				return p, err
			}
			at, err := versioned(f, t, 0, 0, true)
			if err != nil {
				return p, err
			}
			p.Parts = append(p.Parts, Part{At: float64(at) / float64(scale), From: b.from, To: list[i+1].end - 1})
		}
	}
	if len(p.Parts) == 0 {
		return p, httpx.BadRequest("There is no sound in this file.")
	}
	return p, nil
}
