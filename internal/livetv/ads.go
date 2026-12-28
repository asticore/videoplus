package livetv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"time"
)

// span is a part of a recording in seconds.
type span struct{ from, to float64 }

var (
	blackRe   = regexp.MustCompile(`black_start:([\d.]+) black_end:([\d.]+)`)
	silenceRe = regexp.MustCompile(`silence_(start|end): (-?[\d.]+)`)
	lengthRe  = regexp.MustCompile(`Duration: (\d+):(\d+):([\d.]+)`)
)

// findAds looks for advert breaks. Channels put a moment of black and silence
// between adverts, so several of those close together mean a break. It is a
// guess, which is why the recording is only marked and never cut.
func (s *service) findAds(ctx context.Context, file string) ([]span, float64, error) {
	bin, err := s.media.FFmpeg()
	if err != nil {
		return nil, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-hide_banner", "-nostats", "-nostdin", "-fflags", "+genpts", "-i", "file:"+file, "-map", "0:v:0", "-map", "0:a:0",
		"-vf", "blackdetect=d=0.05:pix_th=0.12", "-af", "silencedetect=n=-45dB:d=0.05", "-f", "null", "-")
	var out bytes.Buffer
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return nil, 0, errors.New(lastLine(out.String()))
	}
	number := func(b []byte) float64 {
		n, _ := strconv.ParseFloat(string(b), 64)
		return n
	}
	length := 0.0
	if m := lengthRe.FindSubmatch(out.Bytes()); m != nil {
		length = number(m[1])*3600 + number(m[2])*60 + number(m[3])
	}
	var black, silent []span
	for _, m := range blackRe.FindAllSubmatch(out.Bytes(), -1) {
		black = append(black, span{number(m[1]), number(m[2])})
	}
	from := -1.0
	for _, m := range silenceRe.FindAllSubmatch(out.Bytes(), -1) {
		if string(m[1]) == "start" {
			from = number(m[2])
		} else if from >= 0 {
			silent = append(silent, span{from, number(m[2])})
			from = -1
		}
	}
	return breaks(black, silent), length, nil
}

// breaks groups moments that are both black and silent.
func breaks(black, silent []span) []span {
	const (
		near    = 0.4 // sound and picture are not cut at exactly the same time
		advert  = 65  // the longest single advert
		atLeast = 45
		atMost  = 10 * 60
	)
	var cuts []float64
	j := 0
	for _, b := range black {
		for j < len(silent) && silent[j].to < b.from-near {
			j++
		}
		if j < len(silent) && silent[j].from <= b.to+near {
			cuts = append(cuts, (b.from+b.to)/2)
		}
	}
	var out []span
	for i := 0; i < len(cuts); {
		k := i
		for k+1 < len(cuts) && cuts[k+1]-cuts[k] <= advert {
			k++
		}
		if n := cuts[k] - cuts[i]; k-i >= 2 && n >= atLeast && n <= atMost {
			out = append(out, span{cuts[i], cuts[k]})
		}
		i = k + 1
	}
	return out
}

// chapters writes the breaks as FFmpeg metadata.
func chapters(list []span, length float64) []byte {
	var b bytes.Buffer
	b.WriteString(";FFMETADATA1\n")
	add := func(from, to float64, title string) {
		if to-from >= 1 {
			fmt.Fprintf(&b, "[CHAPTER]\nTIMEBASE=1/1000\nSTART=%d\nEND=%d\ntitle=%s\n", int64(from*1000), int64(to*1000), title)
		}
	}
	at := 0.0
	for i, x := range list {
		add(at, x.from, fmt.Sprintf("Part %d", i+1))
		add(x.from, x.to, "Adverts")
		at = x.to
	}
	add(at, max(length, at+1), fmt.Sprintf("Part %d", len(list)+1))
	return b.Bytes()
}
