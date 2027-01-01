package convert

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/media"
)

// WorkerSettings are an admin's limits for one computer.
type WorkerSettings struct {
	Limit    int    `json:"limit"`    // files at once, 0 for none
	Hardware string `json:"hardware"` // "", nvenc, qsv, vaapi, videotoolbox, amf
	Threads  int    `json:"threads"`  // 0 uses every processor core
	Fast     bool   `json:"fast"`     // quicker, with somewhat bigger files
}

// plan is the work for one file. When skip is set there is none.
type plan struct {
	skip     string
	opt      Options
	probe    media.Probe
	ext      string // with the dot
	video    bool   // convert the picture, or else copy it
	width    int    // of the result
	height   int
	sdr      bool // turn HDR into normal colour
	audio    []track
	subs     []track
	what     []string // what is done, for the preview
	warnings []string
	estimate int64 // bytes
}

type track struct {
	index    int
	codec    string // copy or an encoder
	channels int    // of the result, when converting
	from     int    // channels of the original
}

var newer = map[string]int{"h264": 1, "vp9": 2, "hevc": 2, "av1": 3}

// Typical bits per pixel at balanced quality. Only good enough to spot files
// that are already small, and to guess the result in the preview.
var density = map[string]float64{"h264": 0.10, "hevc": 0.060, "av1": 0.048}

var copyInMP4 = []string{"aac", "ac3", "eac3", "mp3", "alac"}
var pictureSubs = []string{"hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle"}

func mb(bitsPerSecond float64, d time.Duration) int64 { return int64(bitsPerSecond * d.Seconds() / 8) }

// makePlan decides what to do with a file.
func makePlan(r Rule, p media.Probe, size int64, rel string) plan {
	pl := plan{probe: p}
	leave := func(why string) plan { pl.skip = why; return pl }
	v := p.Video
	if v == nil || v.Width < 16 || v.Height < 16 || p.DurationMs < 1000 {
		return leave("There is no video in it, or it could not be read")
	}
	o, ok := r.resolve(p, size, rel)
	pl.opt = o
	if !ok {
		return leave("Left alone by a step in the flow")
	}
	if err := o.check(); err != nil {
		return leave("The flow gives a combination that does not work: " + err.Error())
	}
	if v.HDR && o.HDR == "skip" {
		return leave("HDR videos are left alone")
	}
	length := time.Duration(p.DurationMs) * time.Millisecond
	rate := float64(size) * 8 / length.Seconds()

	// The file type.
	switch {
	case o.Container != "any":
		pl.ext = "." + o.Container
	case p.Container == "mp4" && o.Audio != "opus" && strings.EqualFold(path.Ext(rel), ".mp4"):
		pl.ext = ".mp4"
	default:
		pl.ext = ".mkv"
	}
	mp4 := pl.ext == ".mp4"

	pl.tracks(mp4)

	audioRate := 0.0
	for _, a := range pl.audio {
		if a.codec == "copy" {
			audioRate += 96e3 * float64(max(a.from, 2)) // a guess, the probe does not say
		} else {
			audioRate += float64(bitrate(a))
		}
	}
	audioRate = min(audioRate, rate/2)
	limit := 0.0
	if o.MaxGBPerHour > 0 {
		limit = max(o.MaxGBPerHour*8e9/3600-audioRate, 200e3)
	}

	// The picture.
	pl.width, pl.height = fit(v.Width, v.Height, o.MaxHeight)
	smaller := pl.width < v.Width-1 || pl.height < v.Height-1
	pl.sdr = v.HDR && o.HDR == "sdr"
	must := false
	if o.Codec != "copy" {
		overLimit := limit > 0 && rate-audioRate > limit*1.1
		// Most devices only play H.264 in 8 bit with halved colour detail.
		rare := v.BitDepth > 8 || strings.Contains(v.Profile, "4:2:2") || strings.Contains(v.Profile, "4:4:4")
		must = smaller || pl.sdr || overLimit || o.Codec == "h264" && (v.Codec != "h264" || rare)
		pl.video = must || newer[v.Codec] < newer[o.Codec]
	}
	est := rate - audioRate
	if pl.video {
		fps := v.FPS
		if fps <= 0 || fps > 120 {
			fps = 24
		}
		target := density[o.Codec] * float64(pl.width*pl.height) * fps * map[string]float64{"high": 1.5, "balanced": 1, "small": 0.65}[o.Quality]
		if limit > 0 {
			target = min(target, limit)
		}
		if !must && !o.AnySize && target > est*(1-float64(o.MinSaving)/100) {
			return leave("Already small for its length, so converting would only lose quality")
		}
		est = min(target, est)
		label := map[string]string{"h264": "H.264", "hevc": "HEVC", "av1": "AV1"}[o.Codec]
		what := "Picture to " + label
		if smaller {
			what += fmt.Sprintf(" at %d×%d", pl.width, pl.height)
		}
		pl.what = append([]string{what}, pl.what...)
		if v.HDR && !pl.sdr {
			pl.warnings = append(pl.warnings, "Dolby Vision and HDR10+ details are lost. Basic HDR stays.")
		}
	} else {
		pl.width, pl.height, pl.sdr = v.Width, v.Height, false
	}
	if o.Container != "any" && p.Container != o.Container {
		pl.what = append(pl.what, "File type to "+strings.ToUpper(o.Container))
	}
	if len(pl.what) == 0 {
		return leave("Already the way you want it")
	}
	pl.estimate = min(mb(est+audioRate, length), size)
	if o.AnySize {
		pl.estimate = mb(est+audioRate, length)
	}
	return pl
}

// tracks chooses the sound and subtitle tracks.
func (pl *plan) tracks(mp4 bool) {
	o, p := pl.opt, pl.probe
	wanted := func(lang string, only []string) bool {
		return len(only) == 0 || lang == "" || slices.Contains(only, langCode(lang))
	}
	audio := slices.DeleteFunc(slices.Clone(p.Audio), func(a media.Audio) bool { return !wanted(a.Language, o.AudioLanguages) })
	if len(audio) == 0 {
		audio = p.Audio
	}
	changed := 0
	for _, a := range audio {
		t := track{index: a.Index, codec: "copy", from: a.Channels, channels: a.Channels}
		if o.MaxChannels > 0 && (a.Channels > o.MaxChannels) {
			t.channels = o.MaxChannels
			if t.channels != 1 && t.channels < 6 {
				t.channels = 2
			} else if t.channels == 7 {
				t.channels = 6
			}
		}
		format := map[string]string{"aac": "aac", "opus": "libopus"}[o.Audio]
		switch {
		case o.Audio != "keep" && (a.Codec != o.Audio || t.channels != a.Channels):
			t.codec = format
		case t.channels != a.Channels, mp4 && !slices.Contains(copyInMP4, a.Codec):
			t.codec = "aac"
		case !mp4 && (a.Codec == "pcm_bluray" || a.Codec == "pcm_dvd"):
			t.codec = "flac" // Matroska cannot hold these
		}
		if t.codec != "copy" {
			changed++
		}
		pl.audio = append(pl.audio, t)
	}
	if o.Audio != "keep" && changed > 0 || o.MaxChannels > 0 && changed > 0 {
		pl.what = append(pl.what, "Sound to "+map[string]string{"aac": "AAC", "opus": "Opus", "keep": "fewer channels"}[o.Audio])
	}
	if n := len(p.Audio) - len(audio); n > 0 {
		pl.what = append(pl.what, count(n, "sound track")+" removed")
	}

	dropped, unusable := 0, 0
	for _, s := range p.Subtitles {
		t := track{index: s.Index, codec: "copy"}
		picture := slices.Contains(pictureSubs, s.Codec)
		switch {
		case o.Subtitles == "none" || !wanted(s.Language, o.SubtitleLanguages):
			dropped++
			continue
		case !picture && !s.Convertible(), mp4 && picture:
			unusable++
			continue
		case mp4 && s.Codec != "mov_text":
			t.codec = "mov_text"
		case !mp4 && (s.Codec == "mov_text" || s.Codec == "webvtt" || s.Codec == "text"):
			t.codec = "srt"
		}
		pl.subs = append(pl.subs, t)
	}
	if dropped > 0 {
		pl.what = append(pl.what, count(dropped, "subtitle track")+" removed")
	}
	if unusable > 0 {
		pl.warnings = append(pl.warnings, count(unusable, "subtitle track")+" cannot be stored in the new file type and will be lost.")
	}
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// fit keeps the shape, inside a 16:9 frame of the given height.
func fit(w, h, limit int) (int, int) {
	r := 1.0
	if limit > 0 {
		r = min(1, float64(limit)*16/9/float64(w), float64(limit)/float64(h))
		if r > 0.97 {
			r = 1 // 1088 lines is still 1080p
		}
	}
	even := func(n int) int { return max(2, int(float64(n)*r+0.5)/2*2) }
	return even(w), even(h)
}

func bitrate(t track) int {
	if t.codec == "flac" {
		return 500e3 * max(t.channels, 1) / 2
	}
	per := 80e3
	if t.codec == "libopus" {
		per = 64e3
	}
	return int(per) * max(t.channels, 1)
}

// interlaced is true for sources that may be. Only frames marked so are changed.
func (pl plan) interlaced() bool {
	c := pl.probe.Video.Codec
	return c == "mpeg2video" || c == "vc1" || pl.probe.Container == "mpegts"
}

// indexed is true for the newer file types, which hold exact frame times.
func (pl plan) indexed() bool {
	c := pl.probe.Container
	return c == "mkv" || c == "mp4" || c == "webm"
}

// filters gives the picture its final size, shape and colour.
func (pl plan) filters(pixels string) string {
	var f []string
	v := pl.probe.Video
	if pl.interlaced() {
		f = append(f, "bwdif=mode=send_frame:deint=interlaced")
	}
	if pl.sdr {
		f = append(f, "zscale=t=linear:npl=100", "format=gbrpf32le", "zscale=p=bt709", "tonemap=hable:desat=0", "zscale=t=bt709:m=bt709:r=tv")
	}
	if pl.width != v.Width || pl.height != v.Height {
		f = append(f, fmt.Sprintf("scale=%d:%d", pl.width, pl.height))
	}
	return strings.Join(append(f, "format="+pixels), ",")
}

func (pl plan) deep() bool { return pl.opt.Codec != "h264" && pl.probe.Video.BitDepth > 8 && !pl.sdr }

// Lower numbers are better quality.
var levels = map[string][3]int{ // high, balanced, small
	"libx264": {18, 21, 24}, "libx265": {20, 23, 26}, "libsvtav1": {24, 30, 36},
	"h264_nvenc": {20, 24, 28}, "hevc_nvenc": {23, 27, 31}, "av1_nvenc": {27, 32, 38},
	"h264_qsv": {20, 23, 27}, "hevc_qsv": {21, 25, 29}, "av1_qsv": {24, 29, 34},
	"h264_vaapi": {20, 23, 27}, "hevc_vaapi": {22, 26, 30}, "av1_vaapi": {90, 120, 150},
	"h264_amf": {20, 23, 27}, "hevc_amf": {22, 26, 30}, "av1_amf": {80, 110, 140},
	"h264_videotoolbox": {68, 58, 48}, "hevc_videotoolbox": {65, 55, 45}, // higher is better here
}

// args are the FFmpeg options between the input and the output.
func (pl plan) args(w WorkerSettings) []string {
	a := []string{"-map", "0:" + strconv.Itoa(pl.probe.Video.Index)}
	for _, t := range append(slices.Clone(pl.audio), pl.subs...) {
		a = append(a, "-map", "0:"+strconv.Itoa(t.index))
	}
	if pl.ext == ".mkv" {
		a = append(a, "-map", "0:t?", "-c:t", "copy") // fonts for the subtitles
	}
	a = append(a, "-map_metadata", "0", "-map_chapters", "0", "-dn", "-max_muxing_queue_size", "4096")
	if pl.video {
		a = append(a, pl.picture(w)...)
	} else {
		a = append(a, "-c:v", "copy")
	}
	for i, t := range pl.audio {
		n := strconv.Itoa(i)
		a = append(a, "-c:a:"+n, t.codec)
		if t.codec == "copy" {
			continue
		}
		if t.codec != "flac" {
			a = append(a, "-b:a:"+n, strconv.Itoa(bitrate(t)))
		}
		// The encoders accept fewer channel layouts than files have.
		layout := map[int]string{1: "mono", 2: "stereo", 6: "5.1", 8: "7.1"}[t.channels]
		if layout == "" {
			layout = "7.1|5.1|stereo"
		}
		a = append(a, "-filter:a:"+n, "aformat=channel_layouts="+layout)
	}
	for i, t := range pl.subs {
		a = append(a, "-c:s:"+strconv.Itoa(i), t.codec)
	}
	if pl.ext == ".mp4" {
		if pl.video && pl.opt.Codec == "hevc" || !pl.video && pl.probe.Video.Codec == "hevc" {
			a = append(a, "-tag:v", "hvc1")
		}
		a = append(a, "-movflags", "+faststart")
	}
	return a
}

func (pl plan) picture(w WorkerSettings) []string {
	o := pl.opt
	hw := w.Hardware
	if hw == "videotoolbox" && o.Codec == "av1" {
		hw = "" // Apple hardware does not make AV1
	}
	enc := map[string]string{"h264": "libx264", "hevc": "libx265", "av1": "libsvtav1"}[o.Codec]
	if hw != "" {
		enc = o.Codec + "_" + hw
	}
	level := strconv.Itoa(levels[enc][map[string]int{"high": 0, "balanced": 1, "small": 2}[o.Quality]])
	pixels := "yuv420p"
	if pl.deep() {
		pixels = "yuv420p10le"
	}
	if hw != "" {
		pixels = "nv12"
		if pl.deep() {
			pixels = "p010le"
		}
	}
	filters := pl.filters(pixels)
	var a []string
	if hw == "vaapi" {
		a = append(a, "-vaapi_device", "/dev/dri/renderD128")
		filters += ",hwupload"
	}
	a = append(a, "-vf", filters, "-c:v", enc)
	if pl.ext == ".mp4" && pl.indexed() {
		// MP4 would otherwise repeat frames to even out a varying frame rate,
		// and the comparison with the original would then fail. Older types
		// keep the default, or their first picture would move by a frame.
		a = append(a, "-fps_mode:v", "vfr")
	}
	limit := 0
	if o.MaxGBPerHour > 0 {
		sound := 0
		for _, t := range pl.audio {
			sound += bitrate(t)
		}
		limit = max(int(o.MaxGBPerHour*8e9/3600)-sound, 200e3)
	}
	capped := func() {
		if limit > 0 {
			a = append(a, "-maxrate", strconv.Itoa(limit), "-bufsize", strconv.Itoa(limit*2))
		}
	}
	threads := strconv.Itoa(w.Threads)
	speed := func(normal, fast string) string {
		if w.Fast {
			return fast
		}
		return normal
	}
	switch {
	case hw == "":
		a = append(a, "-crf", level)
		switch enc {
		case "libsvtav1":
			a = append(a, "-preset", speed("6", "9"), "-g", "240")
			if w.Threads > 0 {
				a = append(a, "-svtav1-params", "lp="+threads)
			}
		case "libx265":
			params := "log-level=error"
			if w.Threads > 0 {
				params += ":pools=" + threads
			}
			a = append(a, "-preset", speed("medium", "veryfast"), "-x265-params", params)
		default:
			a = append(a, "-preset", speed("medium", "veryfast"))
			if w.Threads > 0 {
				a = append(a, "-threads", threads)
			}
		}
		capped()
	case hw == "nvenc":
		a = append(a, "-preset", speed("p5", "p3"), "-rc", "vbr", "-cq", level, "-b:v", "0")
		capped()
	case limit > 0: // the others do not combine a quality with a limit
		a = append(a, "-b:v", strconv.Itoa(limit*8/10), "-maxrate", strconv.Itoa(limit), "-bufsize", strconv.Itoa(limit*2))
	case hw == "qsv":
		a = append(a, "-preset", speed("medium", "veryfast"), "-global_quality", level)
	case hw == "vaapi":
		a = append(a, "-qp", level)
	case hw == "amf":
		a = append(a, "-rc", "cqp", "-qp_i", level, "-qp_p", level)
	case hw == "videotoolbox":
		a = append(a, "-q:v", level)
	}
	if pl.sdr {
		a = append(a, "-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709")
	}
	return a
}
