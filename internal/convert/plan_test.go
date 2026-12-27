package convert

import (
	"slices"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/media"
)

func film(codec string, w, h int) media.Probe {
	return media.Probe{Container: "mkv", DurationMs: 3_600_000,
		Video:     &media.Video{Codec: codec, Width: w, Height: h, BitDepth: 8, FPS: 24},
		Audio:     []media.Audio{{Index: 1, Codec: "dts", Channels: 6, Language: "eng"}, {Index: 2, Codec: "aac", Channels: 2, Language: "jpn"}},
		Subtitles: []media.Text{{Index: 3, Codec: "subrip", Language: "eng"}, {Index: 4, Codec: "hdmv_pgs_subtitle", Language: "fre"}}}
}

func preset(id string) Rule {
	for _, p := range presets {
		if p.ID == id {
			return Rule{Options: p.Options}.clean()
		}
	}
	panic(id)
}

func TestPresetsAreValid(t *testing.T) {
	for _, p := range presets {
		if err := (Rule{Options: p.Options}).check(); err != nil {
			t.Errorf("%s: %v", p.ID, err)
		}
	}
}

func TestPlan(t *testing.T) {
	const gb = 1e9
	hdr := film("hevc", 3840, 2160)
	hdr.Video.HDR, hdr.Video.BitDepth = true, 10
	limited := preset("save-space")
	limited.MaxGBPerHour = 1
	english := preset("save-space")
	english.AudioLanguages, english.SubtitleLanguages = []string{"en"}, []string{"en"}
	german := preset("save-space")
	german.AudioLanguages = []string{"de"}
	for _, c := range []struct {
		name string
		rule Rule
		p    media.Probe
		size int64
		skip string // part of the reason, or "" when it is converted
		what string
	}{
		{"big h264 is compressed", preset("save-space"), film("h264", 1920, 1080), 8 * gb, "", "Picture to HEVC"},
		{"small h264 is left alone", preset("save-space"), film("h264", 1920, 1080), 1 * gb, "Already small", ""},
		{"hevc is left alone", preset("save-space"), film("hevc", 1920, 1080), 8 * gb, "Already the way", ""},
		{"av1 is newer than hevc", preset("save-space"), film("av1", 1920, 1080), 8 * gb, "Already the way", ""},
		{"hevc over the limit", limited, film("hevc", 1920, 1080), 8 * gb, "", "Picture to HEVC"},
		{"hdr is left alone", preset("save-space"), hdr, 30 * gb, "HDR", ""},
		{"hdr to normal", preset("plays-everywhere"), hdr, 30 * gb, "", "H.264 at 1920×1080"},
		{"unwanted tracks go", english, film("hevc", 1920, 1080), 8 * gb, "", "1 sound track removed"},
		{"never without sound", german, film("hevc", 1920, 1080), 8 * gb, "Already the way", ""},
	} {
		pl := makePlan(c.rule, c.p, c.size, "A/B.mkv")
		if c.skip == "" != (pl.skip == "") || !strings.Contains(pl.skip, c.skip) {
			t.Errorf("%s: skip = %q", c.name, pl.skip)
		}
		if c.what != "" && !strings.Contains(strings.Join(pl.what, ";"), c.what) {
			t.Errorf("%s: what = %q", c.name, pl.what)
		}
	}
}

func TestPlaysEverywhereTracks(t *testing.T) {
	pl := makePlan(preset("plays-everywhere"), film("h264", 1920, 800), 4e9, "x.mkv")
	if pl.ext != ".mp4" || pl.video || len(pl.warnings) != 1 {
		t.Fatalf("plan = %+v", pl)
	}
	args := strings.Join(pl.args(WorkerSettings{}), " ")
	for _, want := range []string{"-c:v copy", "-c:a:0 aac", "-c:a:1 copy", "-c:s:0 mov_text"} {
		if !strings.Contains(args, want) {
			t.Errorf("no %q in %s", want, args)
		}
	}
	if strings.Contains(args, "0:4") {
		t.Error("a picture subtitle cannot go in an MP4")
	}
}

func TestFlow(t *testing.T) {
	r := preset("save-space")
	r.Steps = []Step{
		{When: []Condition{{"name", "contains", "keep"}}, Do: "skip"},
		{When: []Condition{{"height", "over", "1500"}, {"codec", "is", "H264"}}, Do: "codec", Value: "av1"},
	}
	if err := r.check(); err != nil {
		t.Fatal(err)
	}
	if pl := makePlan(r, film("h264", 1920, 1080), 8e9, "Keep/a.mkv"); pl.skip == "" {
		t.Error("the first step did not skip")
	}
	if pl := makePlan(r, film("h264", 3840, 2160), 30e9, "a.mkv"); pl.opt.Codec != "av1" {
		t.Error("the second step did not choose AV1")
	}
	if pl := makePlan(r, film("h264", 1920, 1080), 8e9, "a.mkv"); pl.opt.Codec != "hevc" {
		t.Error("a step ran although a condition was false")
	}
	for _, bad := range []Step{
		{Do: "codec", Value: "mpeg2"}, {Do: "launch"}, {When: []Condition{{"height", "over", "tall"}}, Do: "skip"}, {When: []Condition{{"mood", "is", "x"}}, Do: "skip"},
	} {
		r.Steps = []Step{bad}
		if r.check() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestHours(t *testing.T) {
	for _, c := range []struct {
		now, from, to string
		want          bool
	}{{"02:00", "23:00", "07:00", true}, {"12:00", "23:00", "07:00", false}, {"12:00", "09:00", "17:00", true}, {"17:00", "09:00", "17:00", false}} {
		if within(c.now, c.from, c.to) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

func TestKeyIgnoresAuto(t *testing.T) {
	a, b := preset("save-space"), preset("save-space")
	b.Auto = true
	if a.key() != b.key() {
		t.Error("switching Auto on would convert everything again")
	}
	b.Quality = "high"
	if a.key() == b.key() || slices.Equal([]string{a.key()}, []string{""}) {
		t.Error("a real change must count")
	}
}
