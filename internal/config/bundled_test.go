package config

import (
	"os"
	"path/filepath"
	"testing"
)

// An update runs from the data folder, and still uses what the package installed.
func TestBundledNextToInstalledProgram(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib", "videoplus")
	for _, dir := range []string{lib, filepath.Join(root, "bin")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(lib, "tool"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(HomeEnv, filepath.Join(root, "bin"))
	if got, ok := Bundled("tool"); !ok || got != filepath.Join(lib, "tool") {
		t.Errorf("got %q, %v", got, ok)
	}
}
