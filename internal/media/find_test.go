package media

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSynologyFFmpegPlaces(t *testing.T) {
	for _, p := range []string{"/var/packages/ffmpeg8/target/bin/ffprobe", "/var/packages/ffmpeg7/target/bin/ffprobe7"} {
		if !slices.Contains(synology("ffprobe"), p) {
			t.Errorf("%s is not searched", p)
		}
	}
	p := filepath.Join(t.TempDir(), "ffmpeg7")
	if err := os.WriteFile(p, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := firstFile([]string{p + "-missing", p}); got != p || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
}
