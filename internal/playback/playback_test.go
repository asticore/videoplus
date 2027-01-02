package playback

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/media"
)

var browser = Client{Containers: []string{"mp4", "webm"}, Video: []string{"h264", "vp9"}, Audio: []string{"aac", "opus"}}

func probe(container, video string, depth int, audio ...string) media.Probe {
	p := media.Probe{Container: container, DurationMs: 60000, Video: &media.Video{Codec: video, Height: 1080, BitDepth: depth}}
	for i, a := range audio {
		p.Audio = append(p.Audio, media.Audio{Index: i + 1, Codec: a})
	}
	return p
}

func TestDecide(t *testing.T) {
	second := 2
	for name, c := range map[string]struct {
		p                      media.Probe
		audio                  *int
		height                 int
		direct, video, copyAac bool
	}{
		"plays as it is":        {p: probe("mp4", "h264", 8, "aac"), direct: true},
		"wrong container":       {p: probe("mkv", "h264", 8, "aac"), video: true, copyAac: true},
		"wrong sound":           {p: probe("mp4", "h264", 8, "ac3"), video: true},
		"wrong video":           {p: probe("mp4", "hevc", 8, "aac"), copyAac: true},
		"10-bit h264":           {p: probe("mp4", "h264", 10, "aac"), copyAac: true},
		"vp9 cannot be in HLS":  {p: probe("mkv", "vp9", 8, "opus")},
		"other audio track":     {p: probe("mp4", "h264", 8, "aac", "aac"), audio: &second, video: true, copyAac: true},
		"smaller picture":       {p: probe("mp4", "h264", 8, "aac"), height: 720, copyAac: true},
		"already small enough":  {p: probe("mp4", "h264", 8, "aac"), height: 1080, direct: true},
		"no sound":              {p: probe("mp4", "h264", 8), direct: true},
		"scanned before FFmpeg": {p: media.Probe{}, direct: true},
	} {
		got := decide(c.p, browser, c.audio, c.height)
		if got.direct != c.direct || got.copyVideo != c.video || got.copyAudio != c.copyAac {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}

func TestSidecars(t *testing.T) {
	got := Sidecars([]string{"Heat.mkv", "Heat.srt", "Heat.en.forced.srt", "Heat 2.srt", "heat.fr.ASS", "Heat.nfo"}, "Heat.mkv")
	if want := []string{"Heat.en.forced.srt", "Heat.srt", "heat.fr.ASS"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Graphics hardware that fails on a file must not stop it from playing.
func TestHardwareFallsBack(t *testing.T) {
	tools := media.New("", "")
	if _, err := tools.FFmpeg(); err != nil {
		t.Skip("FFmpeg is not installed")
	}
	s, err := New(slog.New(slog.DiscardHandler), t.TempDir(), nil, nil, tools)
	if err != nil {
		t.Fatal(err)
	}
	s.encoder = func(context.Context) media.H264 { return media.H264{Encoder: "not_an_encoder", Filter: "format=nv12"} }
	defer s.endWhere(func(*session) bool { return true })
	file := filepath.Join(t.TempDir(), "clip.mkv")
	if err := tools.Run(t.Context(), "-f", "lavfi", "-i", "testsrc=s=320x240:d=5", "-c:v", "mpeg4", file); err != nil {
		t.Fatal(err)
	}
	x, err := s.start(t.Context(), auth.User{ID: 1}, 1, file, plan{video: &media.Video{Codec: "mpeg4", Height: 240}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := x.playlist(t.Context()); err != nil || !strings.Contains(string(list), "00000.m4s") {
		t.Errorf("got %q, %v", list, err)
	}
}

func TestAdjust(t *testing.T) {
	p := media.Probe{Container: "mp4", Video: &media.Video{Codec: "h264"}, Audio: []media.Audio{{Codec: "aac"}}}
	direct := decide(p, browser, nil, 0)
	if got := adjust(direct, p, 0, false); !got.direct {
		t.Error("nothing was chosen", got)
	}
	if got := adjust(direct, p, 99_000, false); got.direct || !got.copyVideo || got.copyAudio || got.delayMs != maxDelayMs {
		t.Error("moving the sound", got)
	}
	if got := adjust(direct, p, 0, true); got.direct || got.copyVideo || !got.copyAudio || !got.small {
		t.Error("a smaller stream", got)
	}
	if got := audioFilter(-500); got != "aresample=48000,atrim=start_sample=24000,asetpts=PTS-0.500/TB" {
		t.Error(got)
	}
}
