package arr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// This file lines subtitles up with the speech in a video. It compares when
// there is sound at the pitch of voices with when lines are on the screen, for
// every shift up to a minute and for the usual mix-ups of frame rate.

const (
	syncHz  = 50 // steps per second
	maxLag  = 60 * syncHz
	minPeak = 7.0 // how far the best shift stands out, in standard deviations
)

// rates are how subtitles made for one frame rate run at another.
var rates = []float64{1, 25 / 23.976, 23.976 / 25, 24 / 23.976, 23.976 / 24, 25.0 / 24, 24.0 / 25}

// cue is when one line is shown, in milliseconds.
type cue struct{ from, to int64 }

var (
	srtTime = regexp.MustCompile(`(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})\s*-->\s*(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})`)
	assTime = regexp.MustCompile(`(?m)^(Dialogue:\s*[^,]*,)(\d{1,2}):(\d{2}):(\d{2})\.(\d{2}),(\d{1,2}):(\d{2}):(\d{2})\.(\d{2})`)
)

func clock(p []string, frac int64) int64 {
	n := func(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }
	return ((n(p[0])*60+n(p[1]))*60+n(p[2]))*1000 + n(p[3])*frac
}

// srtCue reads a line with two SRT times. The last part can have fewer digits.
func srtCue(m []string) cue {
	at := func(p []string) int64 {
		return clock([]string{p[0], p[1], p[2], (p[3] + "00")[:3]}, 1)
	}
	return cue{at(m[1:5]), at(m[5:9])}
}

// cues reads the times of an SRT, WebVTT or ASS file.
func cues(text string) []cue {
	var out []cue
	for _, m := range srtTime.FindAllStringSubmatch(text, -1) {
		out = append(out, srtCue(m))
	}
	for _, m := range assTime.FindAllStringSubmatch(text, -1) {
		out = append(out, cue{clock(m[2:6], 10), clock(m[6:10], 10)})
	}
	return out
}

// retime changes every time to at*rate + shift.
func retime(text string, rate float64, shift int64) string {
	move := func(ms int64) int64 { return max(0, int64(math.Round(float64(ms)*rate))+shift) }
	text = srtTime.ReplaceAllStringFunc(text, func(s string) string {
		c := srtCue(srtTime.FindStringSubmatch(s))
		sep := ","
		if strings.Contains(s, ".") {
			sep = "."
		}
		f := func(ms int64) string {
			return fmt.Sprintf("%02d:%02d:%02d%s%03d", ms/3_600_000, ms/60_000%60, ms/1000%60, sep, ms%1000)
		}
		return f(move(c.from)) + " --> " + f(move(c.to))
	})
	return assTime.ReplaceAllStringFunc(text, func(s string) string {
		m := assTime.FindStringSubmatch(s)
		f := func(ms int64) string {
			return fmt.Sprintf("%d:%02d:%02d.%02d", ms/3_600_000, ms/60_000%60, ms/1000%60, ms%1000/10)
		}
		return m[1] + f(move(clock(m[2:6], 10))) + "," + f(move(clock(m[6:10], 10)))
	})
}

// plainText makes subtitles UTF-8, which players expect.
func plainText(raw []byte) string {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if utf8.Valid(raw) {
		return string(raw)
	}
	out := make([]rune, len(raw)) // most old files are in the Western encoding
	for i, b := range raw {
		out[i] = rune(b)
	}
	return string(out)
}

// loudness measures the sound at the pitch of voices, 50 times a second.
func (s *Service) loudness(ctx context.Context, video string) ([]float64, error) {
	dir, err := os.MkdirTemp("", "videoplus-sync")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "a.raw")
	if err := s.media.RunLong(ctx, "-i", video, "-map", "0:a:0", "-vn", "-sn", "-dn", "-ac", "1", "-af",
		fmt.Sprintf("aresample=8000,highpass=f=250,lowpass=f=3500,aeval=abs(val(0)),aresample=%d", syncHz), "-f", "s16le", out); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	l := make([]float64, len(raw)/2)
	for i := range l {
		l[i] = math.Log1p(math.Abs(float64(int16(binary.LittleEndian.Uint16(raw[2*i:])))))
	}
	return l, nil
}

// level takes the average of the 20 seconds around off every value, so that a
// loud scene counts as much as a quiet one.
func level(l []float64) []float64 {
	const half = 10 * syncHz
	sum := make([]float64, len(l)+1)
	for i, v := range l {
		sum[i+1] = sum[i] + v
	}
	out := make([]float64, len(l))
	for i, v := range l {
		a, b := max(0, i-half), min(len(l), i+half)
		out[i] = v - (sum[b]-sum[a])/float64(b-a)
	}
	return out
}

// fft is the fast Fourier transform, in place. len(a) is a power of two.
func fft(a []complex128, back bool) {
	n := len(a)
	shift := 64 - bits.Len(uint(n-1))
	for i := range a {
		if j := int(bits.Reverse64(uint64(i)) >> shift); j > i {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size *= 2 {
		turn := -2 * math.Pi / float64(size)
		if back {
			turn = -turn
		}
		w := make([]complex128, size/2)
		for k := range w {
			w[k] = complex(math.Cos(turn*float64(k)), math.Sin(turn*float64(k)))
		}
		for i := 0; i < n; i += size {
			for k, t := range w {
				u, v := a[i+k], a[i+k+size/2]*t
				a[i+k], a[i+k+size/2] = u+v, u-v
			}
		}
	}
}

// align finds the rate and shift that fit the sound best. peak says how much
// better than the other shifts it is.
func align(sound []float64, c []cue) (rate float64, shift int64, peak float64) {
	sound = level(sound)
	n := 1 << bits.Len(uint(len(sound)+2*maxLag))
	a := make([]complex128, n)
	for i, v := range sound {
		a[i] = complex(v, 0)
	}
	fft(a, false)
	rate = 1
	for _, r := range rates {
		lines := make([]float64, len(sound))
		for _, x := range c {
			from, to := int(float64(x.from)*r*syncHz/1000), int(float64(x.to)*r*syncHz/1000)
			for i := max(0, from); i < min(to, len(lines)); i++ {
				lines[i] = 1
			}
		}
		b := make([]complex128, n)
		for i, v := range level(lines) {
			b[i] = complex(v, 0)
		}
		fft(b, false)
		for i := range b {
			b[i] = a[i] * complex(real(b[i]), -imag(b[i]))
		}
		fft(b, true)
		at := func(lag int) float64 { return real(b[(lag+n)%n]) }
		var sum, square float64
		best := 0
		for lag := -maxLag; lag <= maxLag; lag++ {
			v := at(lag)
			sum, square = sum+v, square+v*v
			if v > at(best) {
				best = lag
			}
		}
		count := float64(2*maxLag + 1)
		mean := sum / count
		if dev := math.Sqrt(square/count - mean*mean); dev > 0 {
			if p := (at(best) - mean) / dev; p > peak*1.02 { // prefer the simpler rate
				rate, shift, peak = r, int64(best)*1000/syncHz, p
			}
		}
	}
	return rate, shift, peak
}

var errUnsure = errors.New("the speech could not be matched to the lines, so the times were left as they are")

// synced returns subtitles with times that fit the video, and the shift.
func (s *Service) synced(ctx context.Context, video, text string) (string, int64, error) {
	c := cues(text)
	if len(c) < 10 {
		return text, 0, errUnsure
	}
	sound, err := s.loudness(ctx, video)
	if err != nil {
		return text, 0, err
	}
	// Credits of the translator before the start or after the end say nothing.
	c = slices.DeleteFunc(c, func(x cue) bool { return x.to <= x.from })
	rate, shift, peak := align(sound, c)
	if peak < minPeak {
		return text, 0, errUnsure
	}
	if rate == 1 && shift > -120 && shift < 120 { // good enough, and people line them up better
		return text, 0, nil
	}
	return retime(text, rate, shift), shift, nil
}
