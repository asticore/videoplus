package arr

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func TestAlign(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, rate := range []float64{1, 25 / 23.976} {
		for _, shift := range []int64{0, 2300, -11_000} {
			var c []cue // as in the subtitle file
			for at := int64(20_000); at < 40*60_000; at += 1500 + r.Int64N(9000) {
				c = append(c, cue{at, at + 800 + r.Int64N(2500)})
			}
			sound := make([]float64, 45*60*syncHz)
			for i := range sound { // noise, music, and speech louder than both
				sound[i] = 3 + r.Float64()*2
				if i/4000%3 == 0 {
					sound[i] += 2 * r.Float64()
				}
			}
			for _, x := range c {
				if r.IntN(5) == 0 { // not every line is spoken aloud
					continue
				}
				for i := (float64(x.from)*rate + float64(shift)) * syncHz / 1000; i < (float64(x.to)*rate+float64(shift))*syncHz/1000; i++ {
					if i >= 0 && int(i) < len(sound) {
						sound[int(i)] += 3 * r.Float64()
					}
				}
			}
			gotRate, got, peak := align(sound, c)
			if gotRate != rate || got-shift > 60 || shift-got > 60 || peak < minPeak {
				t.Errorf("rate %.3f shift %d: got %.3f %d, peak %.1f", rate, shift, gotRate, got, peak)
			}
		}
	}
	// Subtitles of something else do not fit anywhere.
	var other []cue
	sound := make([]float64, 45*60*syncHz)
	for i := range sound {
		sound[i] = 3 + r.Float64()
		if (i/70)%5 < r.IntN(4) {
			sound[i] += 2
		}
	}
	for at := int64(5000); at < 40*60_000; at += 1500 + r.Int64N(9000) {
		other = append(other, cue{at, at + 2000})
	}
	if _, shift, peak := align(sound, other); peak >= minPeak {
		t.Errorf("found a match that is not there: %d, %.1f", shift, peak)
	}
}

func TestRetime(t *testing.T) {
	in := "1\r\n00:00:01,500 --> 00:00:02,000\r\nHi. 00:01\r\n\r\n2\r\n01:00:00,000 --> 01:00:01,000\r\nBye\r\n"
	want := "1\r\n00:00:00,500 --> 00:00:01,000\r\nHi. 00:01\r\n\r\n2\r\n00:59:59,000 --> 01:00:00,000\r\nBye\r\n"
	if got := retime(in, 1, -1000); got != want {
		t.Errorf("%q", got)
	}
	ass := "Dialogue: 0,0:00:01.50,0:00:02.00,Default,,0,0,0,,Hi\n"
	if got := retime(ass, 1, 500); got != "Dialogue: 0,0:00:02.00,0:00:02.50,Default,,0,0,0,,Hi\n" {
		t.Errorf("%q", got)
	}
	if got := plainText([]byte("caf\xe9")); got != "café" {
		t.Errorf("%q", got)
	}
}

func TestVideoHash(t *testing.T) {
	p := filepath.Join(t.TempDir(), "v")
	raw := make([]byte, 200_000)
	raw[1], raw[200_000-8] = 1, 2 // 256 at the start and 2 in the last number
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := videoHash(p); err != nil || got != "0000000000030e42" { // 200000 + 256 + 2
		t.Error(got, err)
	}
}
