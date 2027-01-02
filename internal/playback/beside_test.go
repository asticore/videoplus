package playback

import (
	"testing"

	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
)

func TestAudioBeside(t *testing.T) {
	f := library.MediaFile{ID: 3, Name: "Heat (1995).mkv", Probe: media.Probe{Video: &media.Video{}}}
	got := audioBeside(f, []string{"Heat (1995).mkv", "heat (1995).FR.dub.m4a", "Heat (1995).de.mp3", "Heat (1995).m4a", "Heat (1995).commentary.m4a", "Heat (1995) 2.fr.m4a"})
	if len(got) != 2 || got[0].Language != "de" || got[1].Language != "fr" || got[1].Title != "dub" || got[1].Index != besideIndex+301 {
		t.Fatalf("got %+v", got)
	}
}
