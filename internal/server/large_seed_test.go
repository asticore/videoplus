package server_test

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
)

// TestSeedLarge makes a data folder with a very large library in it, for
// scripts/large-test.sh: 100,000 movies and episodes and 500,000 photos. The
// files themselves do not exist, only what a scan would have saved about them.
func TestSeedLarge(t *testing.T) {
	dir := os.Getenv("VIDEOPLUS_SEED")
	if dir == "" {
		t.Skip("run scripts/large-test.sh")
	}
	s, err := server.New(t.Context(), config.Config{DataDir: dir, Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(io.Discard, nil)), module.All())
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(s.Handler())
	var in auth.Login
	(&app{t, web.URL, dir}).do("POST", "/api/setup", "", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	web.Close()
	s.Close()

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, "videoplus.db"))+"?_pragma=journal_mode(WAL)&_pragma=synchronous(OFF)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range seed {
		if _, err := db.ExecContext(context.Background(), q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
}

// Library 1 has 20,000 movies, library 2 has 1,000 shows of 4 seasons of 20
// episodes, and library 3 has the photos. Item n and file n go together.
var seed = []string{
	`INSERT INTO libraries (id, name, kind, created_at, last_scanned_at) SELECT column1, column2, column3, 0, 9999999999999
		FROM (VALUES (1, 'Movies', 'movies'), (2, 'Shows', 'tv'), (3, 'Photos', 'photos'))`,
	`INSERT INTO library_paths (library_id, node_id, path) VALUES (1, 1, '/large/movies'), (2, 1, '/large/tv'), (3, 1, '/large/photos')`,

	`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM n WHERE x < 20000)
		INSERT INTO items (id, library_id, type, key, title, sort_title, year, overview, duration_ms, playable, available, added_at)
		SELECT x, 1, 'movie', '/m' || x, 'Film ' || x, 'film ' || printf('%06d', x), 1950 + x % 75, 'Something happens to someone, and it takes a while to sort out.', 5400000, 1, 1, 1600000000000 + x * 1000 FROM n`,
	`WITH RECURSIVE n(x) AS (SELECT 0 UNION ALL SELECT x + 1 FROM n WHERE x < 999)
		INSERT INTO items (id, library_id, type, key, title, sort_title, year, available, added_at)
		SELECT 20001 + x, 2, 'show', '/s' || x, 'Show ' || x, 'show ' || printf('%06d', x), 1990 + x % 35, 1, 1600000000000 + x FROM n`,
	`WITH RECURSIVE n(x) AS (SELECT 0 UNION ALL SELECT x + 1 FROM n WHERE x < 3999)
		INSERT INTO items (id, library_id, parent_id, type, key, title, sort_title, season, available, added_at)
		SELECT 21001 + x, 2, 20001 + x / 4, 'season', '/s' || (x / 4) || '/' || (x % 4 + 1), 'Season ' || (x % 4 + 1), 'season', x % 4 + 1, 1, 1600000000000 + x FROM n`,
	`WITH RECURSIVE n(x) AS (SELECT 0 UNION ALL SELECT x + 1 FROM n WHERE x < 79999)
		INSERT INTO items (id, library_id, parent_id, type, key, title, sort_title, season, number, duration_ms, playable, available, added_at)
		SELECT 25001 + x, 2, 21001 + x / 20, 'episode', '/e' || x, 'Episode ' || (x % 20 + 1), 'episode', x / 20 % 4 + 1, x % 20 + 1, 2700000, 1, 1, 1600000000000 + x FROM n`,
	`INSERT INTO files (id, library_id, node_id, root, rel, size, modified_at, probed, added_at)
		SELECT id, library_id, 1, CASE library_id WHEN 1 THEN '/large/movies' ELSE '/large/tv' END, 'f' || id || '.mkv', 1000000000 + id, 1600000000000, 1, added_at FROM items WHERE playable = 1`,
	`INSERT INTO item_files (item_id, file_id) SELECT id, id FROM items WHERE playable = 1`,
	`INSERT INTO item_tags (item_id, kind, value) SELECT id, 'genre', CASE id % 4 WHEN 0 THEN 'Drama' WHEN 1 THEN 'Comedy' WHEN 2 THEN 'Action' ELSE 'Horror' END FROM items WHERE type IN ('movie', 'show')`,
	`INSERT INTO progress (user_id, item_id, position, length, completed, plays, updated_at) SELECT 1, id, 0, 2700000, 1, 1, 1600000000000 + id FROM items WHERE type = 'episode' AND id % 7 = 0`,

	// Photos: one every 10 minutes over about ten years, three in four with a place.
	`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM n WHERE x < 500000)
		INSERT INTO items (id, library_id, type, key, title, sort_title, year, playable, available, added_at)
		SELECT 200000 + x, 3, 'photo', 'p' || x, 'IMG_' || x || '.jpg', 'img_' || printf('%06d', x), CAST(strftime('%Y', 1400000000 + x * 600, 'unixepoch') AS INTEGER), 1, 1, 1600000000000 + x FROM n`,
	`INSERT INTO files (id, library_id, node_id, root, rel, size, modified_at, added_at)
		SELECT id, 3, 1, '/large/photos', (id % 500) || '/' || title, 1000000 + id, 1400000000000 + (id - 200000) * 600000, added_at FROM items WHERE library_id = 3`,
	`INSERT INTO item_files (item_id, file_id) SELECT id, id FROM items WHERE library_id = 3`,
	`INSERT INTO photos_items (item_id, file_id, sig, state, taken_at, dated, width, height, lat, lon, country, city, camera, exif, color, dhash)
		SELECT id, id, id || ':' || size || ':' || modified_at || ' ', 1, modified_at, 1, 4032, 3024,
			CASE WHEN id % 4 > 0 THEN (abs(random()) % 1200000) / 10000.0 - 60 END, CASE WHEN id % 4 > 0 THEN (abs(random()) % 3600000) / 10000.0 - 180 END,
			CASE WHEN id % 4 > 0 THEN CASE id % 3 WHEN 0 THEN 'AU' WHEN 1 THEN 'FR' ELSE 'US' END ELSE '' END, CASE WHEN id % 4 > 0 THEN 'Town ' || (id % 2000) ELSE '' END,
			'Camera ' || (id % 5), '{"make":"Maker","model":"Camera","iso":100}', id % 16777216, random() FROM files WHERE library_id = 3`,
	`INSERT INTO photos_tags (item_id, tag, score) SELECT item_id, CASE item_id % 6 WHEN 0 THEN 'beach' WHEN 1 THEN 'dog' WHEN 2 THEN 'food' WHEN 3 THEN 'car' WHEN 4 THEN 'snow' ELSE 'party' END, 0.5 FROM photos_items`,
	`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM n WHERE x < 500) INSERT INTO photos_people (id, owner_id, name) SELECT x, 0, 'Person ' || x FROM n`,
	`INSERT INTO photos_faces (item_id, owner_id, person_id, grouped, x, y, w, h, score, vec) SELECT item_id, 0, item_id % 500 + 1, 1, 0.1, 0.1, 0.2, 0.2, 0.9, zeroblob(512) FROM photos_items WHERE item_id % 5 = 0`,
	`INSERT INTO photos_albums (id, owner_id, name, rule, created_at) VALUES (1, 1, 'Big', '', 1), (2, 1, 'Dogs', '{"tag":"dog"}', 2)`,
	`INSERT INTO photos_album_items (album_id, item_id, added_at) SELECT 1, item_id, 0 FROM photos_items WHERE item_id % 10 = 0`,
	`INSERT INTO photos_favorites (user_id, item_id) SELECT 1, item_id FROM photos_items WHERE item_id % 100 = 0`,
}
