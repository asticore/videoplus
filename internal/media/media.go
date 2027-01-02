// Package media finds and runs FFmpeg.
package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/asticore/videoplus/internal/config"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrNoFFmpeg means FFmpeg is not installed. The web app shows how to fix it.
var ErrNoFFmpeg = errors.New("FFmpeg was not found")

// Tools runs ffmpeg and ffprobe with a limit on how many short tasks overlap.
type Tools struct {
	ffmpegPath, ffprobePath string
	tryHW                   sync.Mutex
	encoder                 H264 // set after hardware was tried

	short chan struct{}
	long  chan struct{}

	mu       sync.Mutex
	version  string
	features map[string]bool
}

// New uses the given paths, or looks next to the program and then in PATH.
func New(ffmpeg, ffprobe string) *Tools {
	return &Tools{ffmpegPath: ffmpeg, ffprobePath: ffprobe, short: make(chan struct{}, 2), long: make(chan struct{}, 1)}
}

func find(set, name string) (string, error) {
	if set != "" {
		return set, nil
	}
	if p, ok := config.Beside(name); ok {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	// FFmpeg from SynoCommunity is built for the NAS and can use its graphics
	// chip, so it comes before the copy in our package. The package's copy comes
	// before PATH, where DSM keeps an FFmpeg of its own that lacks much.
	if p, err := firstFile(synology(name)); err == nil {
		return p, nil
	}
	if p, ok := config.Bundled(name); ok {
		return p, nil
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return firstFile(elsewhere(name))
}

// synology lists where SynoCommunity's FFmpeg packages install themselves.
// Their names carry the version, and some put it in the program's name too.
func synology(name string) []string {
	var paths []string
	for _, v := range []string{"8", "7", "6", "5"} {
		dir := "/var/packages/ffmpeg" + v + "/target/bin/"
		paths = append(paths, dir+name, dir+name+v)
	}
	return paths
}

// elsewhere lists the places FFmpeg installs itself outside PATH.
func elsewhere(name string) []string {
	return []string{"/opt/homebrew/bin/" + name, "/usr/local/bin/" + name, "/usr/bin/" + name}
}

func firstFile(paths []string) (string, error) {
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", ErrNoFFmpeg
}

// FFmpeg returns the path to ffmpeg. It looks again each time until found, so
// installing FFmpeg does not need a restart.
func (t *Tools) FFmpeg() (string, error) { return find(t.ffmpegPath, "ffmpeg") }

// Version returns FFmpeg's version, or "" when it is missing.
func (t *Tools) Version(ctx context.Context) string {
	t.detect(ctx)
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.version
}

// Has reports whether FFmpeg supports an option or filter, such as "zscale".
func (t *Tools) Has(ctx context.Context, feature string) bool {
	t.detect(ctx)
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.features[feature]
}

func (t *Tools) detect(ctx context.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.version != "" {
		return
	}
	path, err := t.FFmpeg()
	if err != nil {
		return
	}
	run := func(args ...string) string {
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		out, _ := exec.CommandContext(c, path, args...).Output()
		return string(out)
	}
	head := run("-hide_banner", "-version")
	f := strings.Fields(head)
	if len(f) < 3 || f[1] != "version" {
		return
	}
	t.features = map[string]bool{}
	help := run("-hide_banner", "-h", "long")
	for _, opt := range []string{"readrate", "readrate_initial_burst"} {
		t.features[opt] = strings.Contains(help, "-"+opt+" ")
	}
	filters := run("-hide_banner", "-filters")
	for _, name := range []string{"zscale", "tonemap"} {
		t.features[name] = strings.Contains(filters, " "+name+" ")
	}
	encoders := run("-hide_banner", "-encoders")
	for _, name := range []string{"libx264", "h264_nvenc", "h264_qsv", "h264_vaapi", "h264_videotoolbox", "h264_amf", "libx265", "libsvtav1"} {
		t.features[name] = strings.Contains(encoders, " "+name+" ")
	}
	t.version = f[2]
}

// H264 describes how this computer encodes H.264.
type H264 struct {
	Encoder string // ffmpeg's name for it
	Label   string // for people
	Input   []string
	Filter  string // goes last in the filter chain
	Output  []string
}

// Software works everywhere.
var Software = H264{Encoder: "libx264", Label: "Processor", Filter: "format=yuv420p", Output: []string{"-preset", "veryfast", "-crf", "22"}}

func hardware() []H264 {
	list := []H264{
		{Encoder: "h264_nvenc", Label: "NVIDIA graphics", Filter: "format=yuv420p", Output: []string{"-preset", "p4", "-forced-idr", "1"}},
		{Encoder: "h264_qsv", Label: "Intel graphics", Filter: "format=nv12", Output: []string{"-preset", "veryfast", "-forced_idr", "1"}},
	}
	switch runtime.GOOS {
	case "darwin":
		return []H264{{Encoder: "h264_videotoolbox", Label: "Apple graphics", Filter: "format=nv12"}}
	case "windows":
		return append(list, H264{Encoder: "h264_amf", Label: "AMD graphics", Filter: "format=nv12", Output: []string{"-forced_idr", "1"}})
	}
	cards, _ := filepath.Glob("/dev/dri/renderD*")
	for _, card := range cards {
		list = append(list, H264{Encoder: "h264_vaapi", Label: "Graphics card", Input: []string{"-vaapi_device", card}, Filter: "format=nv12,hwupload"})
	}
	return list
}

// Encoder returns the graphics hardware that really works here, or Software.
// FFmpeg lists encoders for hardware that is not there, so each one is tried
// once with a few frames.
func (t *Tools) Encoder(ctx context.Context) H264 {
	t.tryHW.Lock()
	defer t.tryHW.Unlock()
	if t.encoder.Encoder != "" {
		return t.encoder
	}
	if t.Version(ctx) == "" {
		return Software
	}
	found := Software
	for _, e := range hardware() {
		if !t.Has(ctx, e.Encoder) {
			continue
		}
		try, cancel := context.WithTimeout(ctx, 10*time.Second)
		args := append(slices.Clone(e.Input), "-f", "lavfi", "-i", "color=black:s=640x360:r=25:d=0.4", "-vf", e.Filter, "-c:v", e.Encoder)
		// Waited for from here: a driver that hangs can leave an FFmpeg that
		// cannot be killed, and waiting for it would never end.
		done := make(chan error, 1)
		args = append(append(args, e.Output...), "-b:v", "1M", "-f", "null", "-")
		go func() { done <- t.Run(try, args...) }()
		var err error
		select {
		case err = <-done:
		case <-try.Done():
			err = try.Err()
		}
		cancel()
		if ctx.Err() != nil {
			return Software // stopped early, so nothing was learned
		}
		if err == nil {
			found = e
			break
		}
	}
	t.encoder = found
	return found
}

// Run runs one short ffmpeg task, such as making a thumbnail.
func (t *Tools) Run(ctx context.Context, args ...string) error {
	path, err := t.FFmpeg()
	if err != nil {
		return err
	}
	_, err = t.run(ctx, t.short, path, append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, args...))
	return err
}

// RunLong is Run for work that reads a whole file, such as pulling out
// subtitles. It has its own queue, so it never holds up thumbnails or scans.
func (t *Tools) RunLong(ctx context.Context, args ...string) error {
	path, err := t.FFmpeg()
	if err != nil {
		return err
	}
	_, err = t.run(ctx, t.long, path, append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, args...))
	return err
}

func (t *Tools) run(ctx context.Context, slots chan struct{}, path string, args []string) ([]byte, error) {
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	cmd := exec.CommandContext(ctx, path, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 500 {
			msg = msg[len(msg)-500:]
		}
		return nil, fmt.Errorf("%s: %w: %s", filepath.Base(path), err, msg)
	}
	return out, nil
}

// Probe is what we keep about a media file.
type Probe struct {
	Container  string    `json:"container"` // mp4, mkv, webm, mp3 and so on
	DurationMs int64     `json:"durationMs"`
	Bitrate    int64     `json:"bitrate"`
	Video      *Video    `json:"video"`
	Audio      []Audio   `json:"audio"`
	Subtitles  []Text    `json:"subtitles"`
	Chapters   []Chapter `json:"chapters"`
}

// Fill makes the lists empty instead of missing, as web pages expect. A file
// that FFmpeg has not read has none.
func (p *Probe) Fill() {
	if p.Audio == nil {
		p.Audio = []Audio{}
	}
	if p.Subtitles == nil {
		p.Subtitles = []Text{}
	}
	if p.Chapters == nil {
		p.Chapters = []Chapter{}
	}
}

type Video struct {
	Index    int     `json:"index"`
	Codec    string  `json:"codec"`
	Profile  string  `json:"profile"`
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	BitDepth int     `json:"bitDepth"`
	HDR      bool    `json:"hdr"`
	FPS      float64 `json:"fps"`
}

type Audio struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec"`
	Channels int    `json:"channels"`
	Language string `json:"language"`
	Title    string `json:"title"`
	Default  bool   `json:"default"`
	// File is the name of a track saved beside the video, "" for one inside it.
	File string `json:"-"`
}

// Text is a subtitle track inside the file.
type Text struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec"`
	Language string `json:"language"`
	Title    string `json:"title"`
	Default  bool   `json:"default"`
	Forced   bool   `json:"forced"`
}

// Convertible reports whether the track is text, not pictures of text.
func (t Text) Convertible() bool {
	switch t.Codec {
	case "subrip", "ass", "ssa", "webvtt", "mov_text", "text":
		return true
	}
	return false
}

type Chapter struct {
	StartMs int64  `json:"startMs"`
	Title   string `json:"title"`
}

type ffprobeOut struct {
	Format struct {
		Name     string `json:"format_name"`
		Duration string `json:"duration"`
		BitRate  string `json:"bit_rate"`
	} `json:"format"`
	Streams []struct {
		Index         int               `json:"index"`
		CodecType     string            `json:"codec_type"`
		CodecName     string            `json:"codec_name"`
		Profile       string            `json:"profile"`
		Width         int               `json:"width"`
		Height        int               `json:"height"`
		PixFmt        string            `json:"pix_fmt"`
		ColorTransfer string            `json:"color_transfer"`
		FrameRate     string            `json:"avg_frame_rate"`
		Channels      int               `json:"channels"`
		Tags          map[string]string `json:"tags"`
		Disposition   map[string]int    `json:"disposition"`
	} `json:"streams"`
	Chapters []struct {
		Start string            `json:"start_time"`
		Tags  map[string]string `json:"tags"`
	} `json:"chapters"`
}

// Probe reads a file's streams. input is a value from nodes.Node.Input, and
// name is the file's name. It fails with ErrNoFFmpeg when not installed.
func (t *Tools) Probe(ctx context.Context, input, name string) (Probe, error) {
	var p Probe
	path, err := find(t.ffprobePath, "ffprobe")
	if err != nil {
		return p, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	raw, err := t.run(ctx, t.short, path, []string{"-v", "error", "-print_format", "json", "-show_format", "-show_streams", "-show_chapters", "-i", input})
	if err != nil {
		return p, err
	}
	var o ffprobeOut
	if err := json.Unmarshal(raw, &o); err != nil {
		return p, fmt.Errorf("read ffprobe output: %w", err)
	}
	return convert(o, name), nil
}

// KeyframeBefore returns the time of the last video keyframe at or before at.
// A stream that is copied rather than converted can only start on one.
func (t *Tools) KeyframeBefore(ctx context.Context, input string, at time.Duration) (time.Duration, error) {
	path, err := find(t.ffprobePath, "ffprobe")
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := t.run(ctx, t.short, path, []string{"-v", "error", "-select_streams", "v:0", "-read_intervals", fmt.Sprintf("%.3f%%+#1", at.Seconds()),
		"-show_entries", "packet=pts_time", "-of", "csv=p=0", "-i", input})
	if err != nil {
		return 0, err
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	sec, err := strconv.ParseFloat(strings.Trim(first, ", \r"), 64)
	if err != nil {
		return 0, fmt.Errorf("no keyframe near %s", at)
	}
	return time.Duration(sec * float64(time.Second)), nil
}

func convert(o ffprobeOut, name string) Probe {
	p := Probe{DurationMs: millis(o.Format.Duration), Audio: []Audio{}, Subtitles: []Text{}, Chapters: []Chapter{}}
	p.Bitrate, _ = strconv.ParseInt(o.Format.BitRate, 10, 64)
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
	switch {
	case strings.Contains(o.Format.Name, "mp4"):
		p.Container = "mp4"
	case strings.Contains(o.Format.Name, "matroska"):
		p.Container = "mkv"
		if ext == "webm" {
			p.Container = "webm"
		}
	default:
		p.Container, _, _ = strings.Cut(o.Format.Name, ",")
	}
	for _, s := range o.Streams {
		lang, title := s.Tags["language"], s.Tags["title"]
		if lang == "und" {
			lang = ""
		}
		switch s.CodecType {
		case "video":
			if p.Video != nil || s.Disposition["attached_pic"] == 1 {
				continue // cover art
			}
			v := Video{Index: s.Index, Codec: s.CodecName, Profile: s.Profile, Width: s.Width, Height: s.Height, BitDepth: 8}
			if strings.Contains(s.PixFmt, "p10") || strings.Contains(s.PixFmt, "p010") {
				v.BitDepth = 10
			} else if strings.Contains(s.PixFmt, "p12") {
				v.BitDepth = 12
			}
			v.HDR = s.ColorTransfer == "smpte2084" || s.ColorTransfer == "arib-std-b67"
			if n, d, ok := strings.Cut(s.FrameRate, "/"); ok {
				num, _ := strconv.ParseFloat(n, 64)
				if den, _ := strconv.ParseFloat(d, 64); den > 0 {
					v.FPS = num / den
				}
			}
			p.Video = &v
		case "audio":
			p.Audio = append(p.Audio, Audio{Index: s.Index, Codec: s.CodecName, Channels: s.Channels, Language: lang, Title: title, Default: s.Disposition["default"] == 1})
		case "subtitle":
			p.Subtitles = append(p.Subtitles, Text{Index: s.Index, Codec: s.CodecName, Language: lang, Title: title, Default: s.Disposition["default"] == 1, Forced: s.Disposition["forced"] == 1})
		}
	}
	for _, c := range o.Chapters {
		p.Chapters = append(p.Chapters, Chapter{StartMs: millis(c.Start), Title: c.Tags["title"]})
	}
	return p
}

func millis(sec string) int64 {
	f, _ := strconv.ParseFloat(sec, 64)
	return int64(f * 1000)
}
