package arr

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/asticore/videoplus/internal/db"
)

// The daily tidy up must never empty the recycle bin, however old a file is,
// also with settings saved by a version that kept files for some days only.
func TestTidyKeepsTheRecycleBin(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"), db.Source{Name: "arr", FS: sub()})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	root := t.TempDir()
	kept := filepath.Join(root, recycleDir, "1-1", "film.mkv")
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(t.Context(), `INSERT INTO settings (key, value) VALUES (?, '{"recycleDays":1}')`, settingsKey); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(t.Context(), `INSERT INTO arr_recycled (root, rel, kept, size, title, reason, file, units, at)
		VALUES (?, 'film.mkv', '.videoplus-recycle/1-1', 1, 'Film', '', '{}', '[]', 1)`, root); err != nil {
		t.Fatal(err)
	}
	s := &Service{db: d, log: slog.Default()}
	if err := s.tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatal("the recycle bin was emptied:", err)
	}
}
