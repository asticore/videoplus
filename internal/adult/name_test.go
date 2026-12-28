package adult

import (
	"testing"

	"github.com/asticore/videoplus/internal/arr"
)

func TestNames(t *testing.T) {
	for _, name := range []string{"Sample.Studio.24.03.15.Some.Title.XXX.1080p.WEB", "Sample Studio - 2024-03-15 - Some Title [WEBDL-1080p]-GRP.mkv"} {
		r := parseRelease(name)
		if r.Title != "Sample Studio" || r.Date != "2024-03-15" {
			t.Errorf("%s: %q %q", name, r.Title, r.Date)
		}
		if p, _ := parseName("Sample.Studio.24.03.15.Some.Title.XXX.1080p.WEB"); p.title != "Some Title" {
			t.Errorf("title %q", p.title)
		}
	}
	u := units([]stashScene{{ID: "b", Title: "Second", Date: "2024-03-15"}, {ID: "a", Title: "First", Date: "2024-03-15"}})
	if u[0].Number == u[1].Number {
		t.Fatal("two scenes of a day share a number")
	}
	got, why := match(arr.Title{}, u, parseRelease("Sample.Studio.24.03.15.Second.XXX"))
	if len(got) != 1 || got[0].Title != "Second" {
		t.Errorf("match: %v %s", got, why)
	}
	if got, _ := match(arr.Title{}, u, parseRelease("Sample.Studio.24.03.15.XXX")); got != nil {
		t.Error("an unclear release was matched")
	}
}
