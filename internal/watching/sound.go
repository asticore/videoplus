package watching

// Finding an intro or credits: two episodes of a season share the music, so the
// longest stretch that sounds the same in both is the thing to skip.

import (
	"math"
	"math/bits"
)

const (
	rate   = 8000 // samples a second
	window = 2048
	hop    = 256
	bands  = 33
	// frameMs is the time between two fingerprints.
	frameMs = hop * 1000 / rate
)

// fingerprint turns sound into one number for every 32 ms. Each bit says
// whether the difference in loudness between two neighbouring pitches grew or
// shrank, which survives re-encoding and changes of volume. 0 means silence.
func fingerprint(pcm []int16) []uint32 {
	if len(pcm) < window {
		return nil
	}
	var edges [bands + 1]int
	for i := range edges { // evenly spaced pitches from 300 Hz to 2000 Hz
		f := 300 * math.Pow(2000.0/300, float64(i)/bands)
		edges[i] = int(f * window / rate)
	}
	var hann [window]float64
	for i := range hann {
		hann[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/(window-1))
	}
	out := make([]uint32, 0, len(pcm)/hop)
	var prev [bands]float64
	re, im := make([]float64, window), make([]float64, window)
	for at := 0; at+window <= len(pcm); at += hop {
		loud := 0.0
		for i := range re {
			v := float64(pcm[at+i])
			loud += v * v
			re[i], im[i] = v*hann[i], 0
		}
		fft(re, im)
		var now [bands]float64
		for b := range now {
			for k := edges[b]; k < max(edges[b+1], edges[b]+1); k++ {
				now[b] += re[k]*re[k] + im[k]*im[k]
			}
		}
		var code uint32
		for b := range 32 {
			if now[b]-now[b+1]-(prev[b]-prev[b+1]) > 0 {
				code |= 1 << b
			}
		}
		prev = now
		if math.Sqrt(loud/window) < 60 {
			code = 0
		}
		out = append(out, code)
	}
	return out
}

// fft is the usual in-place transform for a length that is a power of two.
func fft(re, im []float64) {
	n := len(re)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j |= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for length := 2; length <= n; length <<= 1 {
		ang := -2 * math.Pi / float64(length)
		wr, wi := math.Cos(ang), math.Sin(ang)
		for i := 0; i < n; i += length {
			cr, ci := 1.0, 0.0
			for k := i; k < i+length/2; k++ {
				j := k + length/2
				tr, ti := re[j]*cr-im[j]*ci, re[j]*ci+im[j]*cr
				re[j], im[j] = re[k]-tr, im[k]-ti
				re[k], im[k] = re[k]+tr, im[k]+ti
				cr, ci = cr*wr-ci*wi, cr*wi+ci*wr
			}
		}
	}
}

// common finds the longest stretch that two fingerprints share, at any offset.
// It returns where it starts in each and how long it is, in frames.
func common(a, b []uint32) (atA, atB, length int) {
	const (
		smooth = 32         // frames judged together, about a second
		limit  = 9 * smooth // differing bits; unrelated sound differs in 16 of 32
	)
	var diff []int
	for shift := -len(a) + smooth; shift < len(b)-smooth; shift++ {
		from, to := max(0, -shift), min(len(a), len(b)-shift)
		if to-from <= max(length, smooth) {
			continue
		}
		diff = diff[:0]
		sum, start := 0, -1
		for i := from; i < to; i++ {
			d := 16 // silence matches nothing
			if x, y := a[i], b[i+shift]; x != 0 && y != 0 {
				d = bits.OnesCount32(x ^ y)
			}
			diff = append(diff, d)
			sum += d
			n := len(diff)
			if n > smooth {
				sum -= diff[n-1-smooth]
			}
			switch {
			case n >= smooth && sum <= limit:
				if start < 0 {
					start = i - smooth + 1
				}
				// The middle of the window is where the match really ends.
				if got := i - smooth/2 - start; got > length {
					atA, atB, length = start+smooth/4, start+shift+smooth/4, got
				}
			case n >= smooth:
				start = -1
			}
		}
	}
	return atA, atB, length
}
