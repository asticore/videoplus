package music

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func frame(id, body string) string {
	n := len(body)
	return id + string([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n), 0, 0}) + body
}

func TestRewrite(t *testing.T) {
	sound := strings.Repeat("\xff\xfb\x90\x00sound", 500)
	tag := frame("TIT2", "\x00Old") + frame("UFID", "http://musicbrainz.org\x00abc") + frame("TPE1", "\x00Someone") + frame("APIC", "\x00image/png\x00\x03\x00"+strings.Repeat("p", 300))
	id3 := "ID3\x03\x00\x00" + string(unsynchsafe(len(tag)+20)) + tag + strings.Repeat("\x00", 20)
	block := func(kind byte, b string) string {
		return string([]byte{kind, byte(len(b) >> 16), byte(len(b) >> 8), byte(len(b))}) + b
	}
	le := func(s string) string { return string([]byte{byte(len(s)), 0, 0, 0}) + s }
	flac := "fLaC" + block(0, strings.Repeat("i", 34)) + block(4, le("maker")+"\x03\x00\x00\x00"+le("title=Old")+le("ARTIST=Someone")+le("REPLAYGAIN_TRACK_GAIN=-1 dB")) + block(2, "appl cover") + block(0x81, "\x00\x00")

	for name, top := range map[string]string{"a.mp3": id3, "b.flac": flac, "none.mp3": ""} {
		t.Run(name, func(t *testing.T) {
			full := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(full, []byte(top+sound), 0o640); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(full) // Windows has no such modes
			if err != nil {
				t.Fatal(err)
			}
			old := map[string][][]byte{}
			if err := rewrite(full, func(h *header) error {
				for f, v := range map[string]string{"title": "Nyár 夏", "album": "New", "track": "7", "year": "1999"} {
					old[f] = h.replace(f, [][]byte{h.text(f, v)})
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(full)
			if err != nil {
				t.Fatal(err)
			}
			got, err := readTags(bytes.NewReader(raw))
			if err != nil || got.Title != "Nyár 夏" || got.Album != "New" || got.Track != 7 || got.Year != 1999 || top != "" && got.Artist != "Someone" {
				t.Fatalf("tags = %+v, %v", got, err)
			}
			if !bytes.HasSuffix(raw, []byte(sound)) {
				t.Error("the sound changed")
			}
			for _, keep := range []string{"http://musicbrainz.org\x00abc", strings.Repeat("p", 300), "REPLAYGAIN_TRACK_GAIN=-1 dB", "cover"} {
				if strings.Contains(top, keep) && !strings.Contains(string(raw), keep) {
					t.Errorf("%q is gone", keep)
				}
			}
			if info, _ := os.Stat(full); info.Mode() != before.Mode() {
				t.Errorf("mode = %v", info.Mode())
			}
			if err := rewrite(full, func(h *header) error {
				for f, was := range old {
					h.replace(f, was)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			raw, _ = os.ReadFile(full)
			h, err := readHeader(bytes.NewReader(raw), filepath.Ext(name))
			if err != nil {
				t.Fatal(err)
			}
			first, _ := readHeader(strings.NewReader(top+sound), filepath.Ext(name))
			if len(h.tags) != len(first.tags) {
				t.Errorf("%d tags after undoing, want %d", len(h.tags), len(first.tags))
			}
			if left, _ := os.ReadDir(filepath.Dir(full)); len(left) != 1 {
				t.Errorf("files left behind: %v", left)
			}
		})
	}
	for name, bad := range map[string]string{"x.mp3": "ID3\x02\x00\x00\x00\x00\x00\x05aaaaa" + sound, "y.mp3": "ID3\x03\x00\x00\x00\x00\x00\x0eTIT2\x7f\x00\x00\x00\x00\x00aaaa" + sound, "z.flac": "ID3" + flac, "w.m4a": sound} {
		full := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(full, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rewrite(full, func(*header) error { return nil }); err == nil {
			t.Errorf("%s was written", name)
		}
		if raw, _ := os.ReadFile(full); string(raw) != bad {
			t.Errorf("%s changed", name)
		}
	}
}
