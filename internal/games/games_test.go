package games

import (
	"testing"

	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
)

func TestIdentify(t *testing.T) {
	for _, c := range []struct{ root, rel, key string }{
		{"/g", "Legend of Zelda, The (USA) [!].sfc", "snes/"},
		{"/g", "psx/Some Game (Disc 1).chd", "psx/"},
		{"/g", "Mega Drive/Sonic.zip", "genesis/"},
		{"/roms/arcade", "pacman.zip", "arcade/"},
		{"/g", "psx/Some Game.bin", ""},
		{"/g", "bios/psx/scph1001.zip", ""},
		{"/g", "Sonic.zip", ""},
	} {
		f := library.File{Location: nodes.Location{Root: c.root, Rel: c.rel}, Siblings: func(string) []string { return nil }}
		p, ok := identify(f)
		got := ""
		if ok {
			got = p.Items[0].Key[:len(p.Items[0].Key)-len(library.SortTitle(p.Items[0].Title))]
		}
		if got != c.key {
			t.Errorf("%s: got %q, want %q", c.rel, got, c.key)
		}
	}
	if got := title("Legend_of_Zelda, The - A Link to the Past (USA)"); got != "The Legend of Zelda - A Link to the Past" {
		t.Error(got)
	}
}

func TestParseList(t *testing.T) {
	for _, text := range []string{
		"\ufeffName;Source\nPortal;Steam\nWitcher;GOG\n",
		`[{"Name":"Portal","Source":{"Name":"Steam"}},{"Name":"Witcher","Source":"GOG"}]`,
	} {
		got, err := parseList(text, "epic")
		if err != nil || len(got) != 2 || got[0].Store != "steam" || got[1].Store != "gog" {
			t.Errorf("%q: %v %v", text, got, err)
		}
	}
	got, err := parseList("Alan Wake\n\nControl", "epic")
	if err != nil || len(got) != 2 || got[1].Title != "Control" || got[1].Store != "epic" {
		t.Error(got, err)
	}
}
