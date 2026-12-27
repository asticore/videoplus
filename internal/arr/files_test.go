package arr

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSiblings(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"A S01E01.mkv", "A S01E01.en.srt", "A S01E01-thumb.jpg", "A S01E01-E02.mkv", "A S01E01-E02.en.srt", "A S01E01.4K.mp4", "A S01E01.4K.nfo", "A S01E03.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := siblings(filepath.Join(dir, "A S01E01.mkv"), videoExtensions)
	want := []string{filepath.Join(dir, "A S01E01-thumb.jpg"), filepath.Join(dir, "A S01E01.en.srt")}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
