package db

import "testing"

func TestAge(t *testing.T) {
	for in, want := range map[string]int64{"G": 0, "pg-13": 13, "TV-MA": 18, "12A": 12, "FSK 16": 16, "MA15+": 15, "R": 17, "": -1, "NR": -1, "Unrated": -1} {
		if got := Age(in); got != want {
			t.Errorf("Age(%q) = %d, want %d", in, got, want)
		}
	}
}
