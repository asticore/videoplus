package network

import "testing"

func TestSafeRel(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "../x.mkv", "a/../../x.mkv", "/etc/x.mkv", "a//x.mkv", ".hidden/x.mkv", "a/.x.mkv", "a/x\n.mkv"} {
		if got, ok := safeRel(bad, false); ok {
			t.Errorf("%q was accepted as %q", bad, got)
		}
	}
	for _, bad := range []string{`..\x.mkv`, `C:\x.mkv`} {
		if got, ok := safeRel(bad, true); ok && (got == bad || got[0] == '.') {
			t.Errorf("%q was accepted as %q", bad, got)
		}
	}
	if got, ok := safeRel("Heat (1995)/Heat: Cut.mkv", true); !ok || got != "Heat (1995)/Heat_ Cut.mkv" {
		t.Errorf("got %q, %v", got, ok)
	}
}
