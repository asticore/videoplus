package nodes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/media"
)

// runFFmpeg runs ffmpeg <args...> out in dir and reports how much is written.
func runFFmpeg(ctx context.Context, tools *media.Tools, dir string, args []string, out string, report func(time.Duration)) error {
	bin, err := tools.FFmpeg()
	if err != nil {
		return err
	}
	args = append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-progress", "pipe:1"}, args...)
	cmd := exec.CommandContext(ctx, bin, append(args, "file:"+out)...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		if v, ok := strings.CutPrefix(sc.Text(), "out_time_us="); ok {
			if us, err := strconv.ParseInt(v, 10, 64); err == nil {
				report(time.Duration(us) * time.Microsecond)
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		return fmt.Errorf("ffmpeg: %w: %s", err, msg[max(0, len(msg)-500):])
	}
	return nil
}

// convertVia converts into a private temporary folder and then saves the result
// somewhere this program cannot write to directly.
func convertVia(ctx context.Context, tools *media.Tools, workDir string, before []string, in string, args []string, name string, report func(time.Duration), save func(*os.File, int64) error) error {
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(workDir, "convert-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "output"+filepath.Ext(name))
	all := append(append(append([]string{}, before...), "-i", in), args...)
	if err := runFFmpeg(ctx, tools, dir, all, out, report); err != nil {
		return err
	}
	f, err := os.Open(out)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	return save(f, st.Size())
}

// A joined computer runs ffmpeg with options chosen by the main host. FFmpeg can
// read and write any file when told to, so only the options below are accepted.
// Add to these lists when a conversion needs more, but never an option that takes
// the name of a file.

// safeInput stops a file that is really a playlist from pulling in other files.
func safeInput(protocols string) []string {
	return []string{"-protocol_whitelist", protocols, "-format_whitelist",
		"matroska,webm,mov,mp4,avi,mpegts,mpeg,asf,flv,ogg,wav,flac,mp3,aac,ac3,eac3,dts,truehd,m4v,hevc,h264,rm,mxf,dv,aiff,ape,wv,tta,caf,amr,w64,au,dsf"}
}

var (
	flagOptions = words(`sn an vn dn shortest copyts start_at_zero autorotate noautorotate`)

	valueOptions = words(`map map_metadata map_chapters c codec vcodec acodec scodec b maxrate minrate bufsize crf qp qp_i qp_p cq q qscale
		global_quality preset tune profile level tier pix_fmt g keyint_min bf refs rc rc-lookahead look_ahead look_ahead_depth
		spatial-aq temporal-aq aq-strength aq-mode multipass b_ref_mode b_strategy sc_threshold forced-idr force_key_frames
		quality usage allow_sw realtime low_power async_depth compression_level cpu-used row-mt tiles tile-columns tile-rows
		ac ar ab sample_fmt channel_layout vbr application frame_duration cutoff vf af filter r fps_mode vsync s aspect
		color_primaries color_trc colorspace color_range chroma_sample_location field_order
		movflags tag vtag atag metadata disposition f threads filter_threads max_muxing_queue_size max_interleave_delta
		avoid_negative_ts fflags flags strict ss t to bsf init_hw_device filter_hw_device vaapi_device
		x264-params x265-params svtav1-params aom-params x264opts`)

	filters = words(`scale scale_cuda scale_npp scale_qsv scale_vaapi scale_vt scale_vulkan zscale libplacebo
		format hwupload hwupload_cuda hwdownload hwmap tonemap tonemap_cuda tonemap_vaapi tonemap_opencl tonemap_videotoolbox
		yadif yadif_cuda yadif_videotoolbox bwdif bwdif_cuda deinterlace_vaapi deinterlace_qsv vpp_qsv idet fieldmatch decimate
		fps crop pad setsar setdar setpts setparams null transpose hflip vflip hqdn3d nlmeans atadenoise unsharp deband
		anull aformat aresample asetpts volume loudnorm dynaudnorm pan atempo channelmap acompressor alimiter highpass lowpass`)

	muxers  = words(`matroska webm mp4 mov ipod mp3 flac ogg opus adts wav null`)
	outputs = words(`.mkv .mka .webm .mp4 .m4v .m4a .m4b .mov .mp3 .flac .ogg .opus .aac .wav`)
	// sidecars are the pictures and details saved beside media.
	sidecars = words(`.jpg .png .webp .gif .nfo`)

	device     = regexp.MustCompile(`^(/dev/dri/[A-Za-z0-9]+|[A-Za-z0-9_]+([=:@,]([A-Za-z0-9_]+|/dev/dri/[A-Za-z0-9]+)?)*)$`)
	bitstreams = regexp.MustCompile(`^[a-z0-9_]+(=[A-Za-z0-9_=:.-]*)?(,[a-z0-9_]+(=[A-Za-z0-9_=:.-]*)?)*$`)
)

func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[w] = true
	}
	return out
}

func checkArgs(args []string, output string) error {
	if !outputs[strings.ToLower(filepath.Ext(output))] {
		return fmt.Errorf("this computer does not make %s files", filepath.Ext(output))
	}
	for i := 0; i < len(args); i++ {
		opt, ok := strings.CutPrefix(args[i], "-")
		if !ok {
			return fmt.Errorf("this computer does not accept %q in a conversion", args[i])
		}
		name, _, _ := strings.Cut(opt, ":")
		if flagOptions[name] {
			continue
		}
		i++
		if !valueOptions[name] || i >= len(args) {
			return fmt.Errorf("this computer does not accept the option -%s", opt)
		}
		if err := checkValue(name, args[i]); err != nil {
			return fmt.Errorf("this computer does not accept -%s %s: %w", opt, args[i], err)
		}
	}
	return nil
}

func checkValue(name, v string) error {
	ok := true
	switch name {
	case "vf", "af", "filter":
		return checkFilters(v)
	case "f":
		ok = muxers[v]
	case "bsf":
		ok = bitstreams.MatchString(v)
	case "init_hw_device", "filter_hw_device", "vaapi_device":
		ok = device.MatchString(v)
	case "x264-params", "x265-params", "svtav1-params", "aom-params", "x264opts":
		// Some of these name files. Without a separator they stay in the
		// temporary folder that ffmpeg runs in.
		ok = !strings.ContainsAny(v, `/\`)
	}
	if !ok {
		return errors.New("it is not on the list of safe values")
	}
	return nil
}

// checkFilters reads a filter chain with ffmpeg's own quoting rules.
func checkFilters(v string) error {
	var name strings.Builder
	naming, quoted := true, false
	done := func() error {
		n, _, _ := strings.Cut(strings.TrimSpace(name.String()), "@")
		if !filters[n] {
			return fmt.Errorf("the filter %q is not on the list of safe filters", n)
		}
		name.Reset()
		return nil
	}
	rs := []rune(v)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case naming && (c == '\'' || c == '\\' || c == '[' || c == ';'):
			return errors.New("only a simple chain of filters is allowed")
		case quoted:
			quoted = c != '\''
		case c == '\'':
			quoted = true
		case c == '\\':
			i++
		case c == ';' || c == '[':
			return errors.New("only a simple chain of filters is allowed")
		case c == ',':
			if naming {
				if err := done(); err != nil {
					return err
				}
			}
			naming = true
		case naming && c == '=':
			if err := done(); err != nil {
				return err
			}
			naming = false
		case naming:
			name.WriteRune(c)
		}
		// "/option=name" reads the option's value from a file.
		if c == '/' && i > 0 && strings.ContainsRune("=:'\\ \t\n", rs[i-1]) {
			return errors.New("a filter may not read files")
		}
	}
	if low := strings.ToLower(v); strings.Contains(low, "file") || strings.Contains(low, "path") || strings.Contains(low, "shader") {
		return errors.New("a filter may not read files")
	}
	if naming {
		return done()
	}
	return nil
}
