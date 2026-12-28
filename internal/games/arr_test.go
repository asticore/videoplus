package games

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/asticore/videoplus/internal/arr"
)

func TestReleaseNames(t *testing.T) {
	for name, want := range map[string]string{
		"Super Mario World (USA)":             "Super Mario World",
		"Legend of Zelda, The (Europe).sfc":   "The Legend of Zelda",
		"Elden.Ring-CODEX":                    "Elden Ring",
		"Metroid.Dread.NSW-GROUP":             "Metroid Dread",
		"Gran.Turismo.4.PS2.PAL.MULTI5-GROUP": "Gran Turismo 4",
	} {
		if got := parseRelease(name).Title; got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
}

func TestMatchGame(t *testing.T) {
	for _, c := range []struct {
		platform, name string
		ok             bool
	}{
		{"switch", "Metroid.Dread.NSW-GROUP", true},
		{"switch", "Metroid.Dread.PS4-GROUP", false},
		{"switch", "Metroid.Dread-GROUP", false},
		{"snes", "Super Mario World (USA)", true},
		{"pc", "Elden.Ring-CODEX", true},
		{"pc", "Elden.Ring.PS5-GROUP", false},
	} {
		title := arr.Title{Info: arr.Info{Extra: map[string]string{"platform": c.platform}}}
		got, _ := matchGame(title, []arr.Unit{{}}, parseRelease(c.name))
		if (len(got) == 1) != c.ok {
			t.Errorf("%s %q: matched %v", c.platform, c.name, len(got) == 1)
		}
	}
}

func TestAdoptGame(t *testing.T) {
	units := []arr.Unit{{Title: "Tetris", Extra: map[string]string{"platform": "gb"}}}
	item := arr.Item{Type: "game", Title: "Tetris", Extra: `{"platform":"gb"}`}
	if adoptGame(units, item) == nil {
		t.Error("the game was not linked")
	}
	item.Extra = `{"platform":"nes"}`
	if adoptGame(units, item) != nil {
		t.Error("another console's game was linked")
	}
	item.Extra, item.Title = `{"platform":"gb"}`, "Kirby"
	if adoptGame(units, item) != nil {
		t.Error("another game was linked")
	}
}

func TestLoose(t *testing.T) {
	dir := t.TempDir()
	put := func(rel, data string) string {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}
	name, extra, why := loose(put("dump/Tetris (World).gb", "x\x00"))
	if name != "Tetris" || extra["platform"] != "gb" || why != "" {
		t.Errorf("got %q %v %q", name, extra, why)
	}
	put("psx/Game/Game.cue", "x")
	for _, rel := range []string{"psx/Game/Game.bin", "psx/Game/Game.cue", "loose/README.md", "loose/thing.zip"} {
		if _, _, why := loose(put(rel, "words")); why == "" {
			t.Errorf("%s would be moved", rel)
		}
	}
}
