package photos

import (
	"slices"
	"testing"
)

func TestGroups(t *testing.T) {
	one := func(id int64, hash uint64, taken int64) looks {
		return looks{id: id, hash: hash, hashed: true, taken: taken}
	}
	const far = 1 << 40
	got := groups([]looks{
		one(1, 0, 9*far), one(2, 0, 0), // the same picture
		one(3, 0xff00ff00_ff00ff00, 1*far), one(4, 0xff00ff00_ff00ff07, 2*far), // 3 bits apart
		one(5, 0x0f0f0f0f_0f0f0f0f, 3*far), one(6, 0x0f0f0f0f_0f0f0f70, 3*far+1000), // 7 bits, same minute
		one(7, 0x33333333_33333333, 4*far), one(8, 0x33333333_3333334c, 5*far), // 7 bits, another day
	})
	var ids [][]int64
	for _, g := range got {
		var list []int64
		for _, l := range g {
			list = append(list, l.id)
		}
		ids = append(ids, list)
	}
	if want := [][]int64{{1, 2}, {3, 4}, {5, 6}}; !slices.EqualFunc(ids, want, slices.Equal) {
		t.Fatalf("groups = %v, want %v", ids, want)
	}
}
