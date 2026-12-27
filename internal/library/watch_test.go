package library

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestFollowsNewFolders(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("folders are not watched on macOS")
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	root := t.TempDir()
	f := &follower{Service: &Service{log: slog.New(slog.DiscardHandler)}, w: w, roots: map[string][]int64{root: {7}}, first: map[int64]time.Time{}, last: map[int64]time.Time{}}
	f.add(t.Context(), root)

	sub := filepath.Join(root, "Heat (1995)")
	wait := func(name string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for {
			select {
			case e := <-w.Events:
				f.changed(ctx, e)
				if e.Name == name {
					return
				}
			case <-ctx.Done():
				t.Fatalf("no event for %s", name)
			}
		}
	}
	if err := os.Mkdir(filepath.Join(root, "@eaDir"), 0o755); err != nil {
		t.Fatal(err)
	}
	wait(filepath.Join(root, "@eaDir"))
	if len(f.last) != 0 {
		t.Error("a hidden system folder caused a scan")
	}
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	wait(sub)
	film := filepath.Join(sub, "Heat.mkv")
	if err := os.WriteFile(film, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	wait(film)
	if _, ok := f.last[7]; !ok {
		t.Error("a new film did not mark its library as changed")
	}
	if got := f.libraries(filepath.Dir(root)); len(got) != 0 {
		t.Errorf("a folder outside belongs to %v", got)
	}
}
