package watching

import (
	"math"
	"math/rand/v2"
	"testing"
)

// tune is a few seconds of changing notes, different for every seed.
func tune(seed uint64, seconds int) []int16 {
	r := rand.New(rand.NewPCG(seed, 1))
	out := make([]int16, seconds*rate)
	var f1, f2 float64
	for i := range out {
		if i%(rate/4) == 0 {
			f1, f2 = 320+r.Float64()*1600, 320+r.Float64()*1600
		}
		t := float64(i) / rate
		out[i] = int16(6000*math.Sin(2*math.Pi*f1*t) + 4000*math.Sin(2*math.Pi*f2*t) + 500*(r.Float64()-0.5))
	}
	return out
}

func TestCommonFindsTheSharedMusic(t *testing.T) {
	theme := tune(1, 30)
	// The same theme at a different point in two episodes, not on a frame edge.
	a := append(append(tune(2, 20), theme...), tune(3, 20)...)
	b := append(append(tune(4, 41)[:40*rate+123], theme...), tune(5, 10)...)
	atA, atB, n := common(fingerprint(a), fingerprint(b))
	near := func(name string, frames int, want float64) {
		t.Helper()
		if got := float64(frames*frameMs) / 1000; math.Abs(got-want) > 2 {
			t.Errorf("%s = %.1f s, want about %.1f", name, got, want)
		}
	}
	near("start in a", atA, 20)
	near("start in b", atB, 40)
	near("length", n, 30)
	if _, _, n := common(fingerprint(tune(6, 40)), fingerprint(tune(7, 40))); n*frameMs > 3000 {
		t.Errorf("unrelated sound matched for %d ms", n*frameMs)
	}
	if _, _, n := common(fingerprint(make([]int16, 40*rate)), fingerprint(make([]int16, 40*rate))); n != 0 {
		t.Errorf("silence matched for %d frames", n)
	}
}
