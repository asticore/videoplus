package update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewer(t *testing.T) {
	order := []string{"0.1.0-beta.1", "0.1.0-beta.2", "0.1.0-beta.10", "0.1.0-rc", "0.1.0", "0.2.0", "0.10.0", "1.0.0"}
	for i, a := range order {
		for j, b := range order {
			if got := Newer(a, b); got != (i > j) {
				t.Errorf("Newer(%s, %s) = %v", a, b, got)
			}
		}
	}
	if Released("dev") || Released("0.0.0-dev") || !Released("1.2.3-beta.1") {
		t.Error("Released is wrong")
	}
}

func put(t *testing.T, data, name, version string) {
	t.Helper()
	dir := filepath.Join(root(data), name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, program()), []byte(version), 0o700); err != nil {
		t.Fatal(err)
	}
}

func holds(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSwitching(t *testing.T) {
	data := t.TempDir()
	pick := func(installed string) string {
		t.Helper()
		use, err := choose(t.Context(), data, installed)
		if err != nil {
			t.Fatal(err)
		}
		if use == "" {
			return ""
		}
		return holds(t, use)
	}
	install := func(version, running string) {
		t.Helper()
		put(t, data, next, version)
		if err := Ready(data, version, running, filepath.Join(data, version+".zip"), nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := pick("1.0.0"); got != "" {
		t.Fatal("never updated, but runs", got)
	}
	install("1.1.0", "1.0.0")
	if got := pick("1.0.0"); got != "1.1.0" {
		t.Fatal("after the first update:", got)
	}
	if err := Started(data, "1.1.0"); err != nil {
		t.Fatal(err)
	}
	install("1.2.0", "1.1.0")
	if got := pick("1.0.0"); got != "1.2.0" {
		t.Fatal("after the second update:", got)
	}
	if err := RollBack(data, "1.2.0"); err != nil {
		t.Fatal(err)
	}
	if got := pick("1.0.0"); got != "1.1.0" {
		t.Fatal("after rolling back:", got)
	}
	if Load(data).CanRollBack("1.1.0") {
		t.Error("only one step back is kept")
	}

	// A version that never comes up is undone after a few starts.
	install("1.3.0", "1.1.0")
	pick("1.0.0")
	s := Load(data)
	s.Trying, s.Backup = attempts+1, ""
	if err := save(data, s); err != nil {
		t.Fatal(err)
	}
	if got := pick("1.0.0"); got != "1.1.0" {
		t.Fatal("after a version that does not start:", got)
	}
	if Load(data).Problem == "" {
		t.Error("the owner is not told")
	}

	// A newer installer wins over what was downloaded.
	if got := pick("2.0.0"); got != "" {
		t.Fatal("runs an old download:", got)
	}
	if _, err := os.Stat(path(data)); !os.IsNotExist(err) {
		t.Error("the old download is still there")
	}
}
