package library

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/settings"
)

func TestSidecars(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	s := &Service{db: conn, log: slog.Default(), Pictures: filepath.Join(dir, "chosen")}
	media, cache := filepath.Join(dir, "media"), filepath.Join(dir, "cache")
	write := func(p, text string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	sync := func() {
		t.Helper()
		if err := s.WriteSidecars(ctx); err != nil {
			t.Fatal(err)
		}
	}
	has := func(rel, want string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(media, filepath.FromSlash(rel)))
		if err != nil || !strings.Contains(string(raw), want) {
			t.Errorf("%s: %q %v, want %q", rel, raw, err, want)
		}
	}
	lacks := func(rel string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(media, filepath.FromSlash(rel))); err == nil {
			t.Errorf("%s should not be there", rel)
		}
	}
	exec(`INSERT INTO libraries (id, name, kind, created_at) VALUES (1, 'Mixed', 'movies', 0)`)
	exec(`INSERT INTO items (id, library_id, parent_id, type, key, title, sort_title, season, number, overview, available, added_at) VALUES
		(1, 1, NULL, 'movie', 'a', 'Alone', 'alone', NULL, NULL, 'A film.', 1, 0),
		(2, 1, NULL, 'movie', 'b', 'Loose', 'loose', NULL, NULL, 'Loose.', 1, 0),
		(3, 1, NULL, 'show', 'c', 'Lost', 'lost', NULL, NULL, 'A show.', 1, 0),
		(4, 1, 3, 'season', 'c/1', 'Season 1', 'season 1', 1, NULL, '', 1, 0),
		(5, 1, 4, 'episode', 'c/1/1', 'Pilot', 'pilot', 1, 1, 'It begins.', 1, 0),
		(6, 1, NULL, 'movie', 'd', 'Unknown', 'unknown', NULL, NULL, '', 1, 0)`)
	for id, rel := range map[int]string{1: "Alone/a.mkv", 2: "b.mkv", 5: "Lost/Season 1/e1.mkv", 6: "c.mkv"} {
		item := id
		write(filepath.Join(media, filepath.FromSlash(rel)), "v")
		exec(`INSERT INTO files (id, library_id, node_id, root, rel, size, modified_at, added_at) VALUES (?, 1, 1, ?, ?, 1, 0, 0)`, id, media, rel)
		exec(`INSERT INTO item_files (item_id, file_id) VALUES (?, ?)`, item, id)
	}
	for _, id := range []int{1, 3, 4} {
		name := string(rune('0'+id)) + ".jpg"
		write(filepath.Join(cache, name), "first")
		exec(`INSERT INTO item_images (item_id, kind, node_id, root, rel) VALUES (?, 'poster', 1, ?, ?)`, id, cache, name)
	}
	sync()
	has("Alone/poster.jpg", "first")
	has("Alone/movie.nfo", "A film.")
	has("b.nfo", "Loose.")
	has("Lost/poster.jpg", "first")
	has("Lost/season01-poster.jpg", "first")
	has("Lost/tvshow.nfo", "A show.")
	has("Lost/Season 1/e1.nfo", "It begins.")
	lacks("c.nfo")
	lacks("movie.nfo")

	// Our copies follow a change. One a person replaced stays.
	write(filepath.Join(media, "Lost", "poster.jpg"), "theirs")
	write(filepath.Join(cache, "1.jpg"), "second")
	write(filepath.Join(cache, "3.jpg"), "second")
	exec(`UPDATE item_images SET rel = rel`)
	exec(`UPDATE items SET overview = 'New text.' WHERE id = 1`)
	sync()
	has("Alone/poster.jpg", "second")
	has("Alone/movie.nfo", "New text.")
	has("Lost/poster.jpg", "theirs")

	if err := settings.Set(ctx, conn, "metadata.config", map[string]bool{"noFolders": true}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE items SET overview = 'Off.' WHERE id = 1`)
	sync()
	has("Alone/movie.nfo", "New text.")
}
