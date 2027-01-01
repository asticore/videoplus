package music

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
)

// RetagInput picks the songs, albums or artists whose files get the tags that
// the library shows.
type RetagInput struct {
	IDs []int64 `json:"ids"`
	// Fields are title, artist, albumArtist, album, year, track, disc and
	// genre. Empty means all but genre.
	Fields []string `json:"fields"`
}

// RetagFiles names files of a preview.
type RetagFiles struct {
	Files  []int64  `json:"files"`
	Fields []string `json:"fields"`
}

// RetagChange is one tag of a file that changes.
type RetagChange struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// Retag is what happens to one file.
type Retag struct {
	ID      int64         `json:"id"`
	Rel     string        `json:"rel"`
	Changes []RetagChange `json:"changes"`
	Problem string        `json:"problem"`
	Done    bool          `json:"done"`

	node int64
	root string
}

// Retags is a preview.
type Retags struct {
	Files []Retag `json:"files"`
	Same  int     `json:"same"` // files whose tags are right already
	More  bool    `json:"more"` // there are more files than are shown
}

const (
	mostRetags = 1000 // in one preview, because every file is opened
	atOnce     = 50
)

var usualFields = []string{"title", "artist", "albumArtist", "album", "year", "track", "disc"}

func wanted(in []string) ([]string, error) {
	if len(in) == 0 {
		return usualFields, nil
	}
	for _, f := range in {
		if _, ok := fields[f]; !ok {
			return nil, httpx.BadRequest("Choose from title, artist, albumArtist, album, year, track, disc and genre.")
		}
	}
	return in, nil
}

func (s *service) handlePreviewTags(w http.ResponseWriter, r *http.Request) error {
	var in RetagInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	which, err := wanted(in.Fields)
	if err != nil {
		return err
	}
	if len(in.IDs) == 0 {
		return httpx.BadRequest("Choose at least one song, album or artist.")
	}
	ctx := r.Context()
	ids, err := json.Marshal(in.IDs)
	if err != nil {
		return err
	}
	filter, args := auth.From(ctx).LibraryFilter("f.library_id")
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE t(id) AS (SELECT value FROM json_each(?) UNION SELECT i.id FROM items i JOIN t ON i.parent_id = t.id)
		SELECT DISTINCT f.id FROM t JOIN item_files x ON x.item_id = t.id JOIN files f ON f.id = x.file_id WHERE f.missing_at IS NULL AND `+filter+` ORDER BY f.rel LIMIT ?`,
		append(append([]any{string(ids)}, args...), mostRetags+1)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var files []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		files = append(files, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	out := Retags{Files: []Retag{}}
	if len(files) > mostRetags {
		files, out.More = files[:mostRetags], true
	}
	for _, id := range files {
		p, err := s.planTags(ctx, id, which)
		if err != nil {
			return err
		}
		if len(p.Changes) == 0 && p.Problem == "" {
			out.Same++
			continue
		}
		out.Files = append(out.Files, p)
	}
	return httpx.JSON(w, out)
}

// planTags compares the tags of a file with what the library shows.
func (s *service) planTags(ctx context.Context, id int64, which []string) (Retag, error) {
	p := Retag{ID: id, Changes: []RetagChange{}}
	var title, extra, album, artist, genre string
	var year, disc, track, songs int
	filter, args := auth.From(ctx).LibraryFilter("f.library_id")
	err := s.db.QueryRowContext(ctx, `SELECT f.node_id, f.root, f.rel, t.title, t.extra, coalesce(t.season, 0), coalesce(t.number, 0), a.title, a.year, p.title,
		coalesce((SELECT group_concat(g.value, '; ') FROM item_tags g WHERE g.item_id = a.id AND g.kind = 'genre'), ''), (SELECT count(*) FROM item_files y WHERE y.file_id = f.id)
		FROM files f JOIN item_files x ON x.file_id = f.id JOIN items t ON t.id = x.item_id AND t.type = 'track' JOIN items a ON a.id = t.parent_id JOIN items p ON p.id = a.parent_id
		WHERE f.id = ? AND f.missing_at IS NULL AND `+filter+` LIMIT 1`, append([]any{id}, args...)...).
		Scan(&p.node, &p.root, &p.Rel, &title, &extra, &disc, &track, &album, &year, &artist, &genre, &songs)
	if err != nil {
		return p, err
	}
	if p.node != nodes.LocalID {
		p.Problem = "Only files on the main server can be changed."
		return p, nil
	}
	if songs > 1 {
		p.Problem = "This file holds several songs, so its tags are left alone."
		return p, nil
	}
	f, err := os.Open(filepath.Join(p.root, filepath.FromSlash(p.Rel)))
	if err != nil {
		p.Problem = "The file could not be opened."
		return p, nil
	}
	defer f.Close()
	if _, err := readHeader(f, filepath.Ext(p.Rel)); err != nil {
		p.Problem = capital(err.Error()) + "."
		return p, nil
	}
	if _, err := f.Seek(0, 0); err != nil {
		return p, err
	}
	have, _ := readTags(f) // no tags yet means that all are new

	var own trackExtra
	_ = json.Unmarshal([]byte(extra), &own) // an empty one means the artist of the album
	singer := own.Artist
	if singer == "" && artist != variousName {
		singer = artist
	}
	if artist == unknownArtist {
		artist, singer = "", own.Artist
	}
	if album == looseAlbum {
		album, year = "", 0
	}
	if disc == 1 && have.Disc == 0 {
		disc = 0 // an only disc needs no number
	}
	num := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	from := map[string]string{"title": have.Title, "artist": have.Artist, "albumArtist": have.AlbumArtist, "album": have.Album, "year": num(have.Year), "track": num(have.Track), "disc": num(have.Disc), "genre": have.Genre}
	to := map[string]string{"title": title, "artist": singer, "albumArtist": artist, "album": album, "year": num(year), "track": num(track), "disc": num(disc), "genre": genre}
	for _, k := range which {
		if to[k] == "" || to[k] == from[k] || k == "genre" && sameGenres(from[k], to[k]) {
			continue
		}
		p.Changes = append(p.Changes, RetagChange{k, from[k], to[k]})
	}
	return p, nil
}

func sameGenres(a, b string) bool {
	set := func(s string) []string {
		l := genres(strings.ToLower(s))
		slices.Sort(l)
		return l
	}
	return slices.Equal(set(a), set(b))
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func (s *service) handleWriteTags(w http.ResponseWriter, r *http.Request) error {
	return s.eachFile(w, r, func(ctx context.Context, id int64, which []string) (Retag, error) {
		p, err := s.planTags(ctx, id, which)
		if err != nil || p.Problem != "" || len(p.Changes) == 0 {
			return p, err
		}
		old, err := s.oldTags(ctx, id)
		if err != nil {
			return p, err
		}
		if old == nil {
			old = map[string][][]byte{}
		}
		return p, s.writeTags(ctx, &p, func(h *header) map[string][][]byte {
			for _, c := range p.Changes {
				was := h.replace(c.Field, [][]byte{h.text(c.Field, c.To)})
				if _, ok := old[c.Field]; !ok { // the very first state is the one to go back to
					old[c.Field] = was
				}
			}
			return old
		})
	})
}

func (s *service) handleUndoTags(w http.ResponseWriter, r *http.Request) error {
	return s.eachFile(w, r, func(ctx context.Context, id int64, _ []string) (Retag, error) {
		p, err := s.planTags(ctx, id, nil)
		if err != nil || p.Problem != "" {
			return p, err
		}
		old, err := s.oldTags(ctx, id)
		if err != nil {
			return p, err
		}
		if old == nil {
			p.Problem = "Video Plus has not changed the tags of this file."
			return p, nil
		}
		return p, s.writeTags(ctx, &p, func(h *header) map[string][][]byte {
			for field, was := range old {
				h.replace(field, was)
			}
			return nil
		})
	})
}

func (s *service) eachFile(w http.ResponseWriter, r *http.Request, do func(ctx context.Context, id int64, which []string) (Retag, error)) error {
	var in RetagFiles
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	which, err := wanted(in.Fields)
	if err != nil {
		return err
	}
	if len(in.Files) == 0 || len(in.Files) > atOnce {
		return httpx.BadRequest("Name from 1 to %d files.", atOnce)
	}
	out := []Retag{}
	for _, id := range in.Files {
		p, err := do(r.Context(), id, which)
		if err != nil {
			return err
		}
		out = append(out, p)
	}
	return httpx.JSON(w, out)
}

// oldTags are the tags a file had before the first change, or nil.
func (s *service) oldTags(ctx context.Context, id int64) (map[string][][]byte, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT tags FROM music_old_tags WHERE file_id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out map[string][][]byte
	return out, json.Unmarshal([]byte(raw), &out)
}

// writeTags changes a file. edit returns what to remember for going back, or
// nil when nothing is left to go back to.
func (s *service) writeTags(ctx context.Context, p *Retag, edit func(h *header) map[string][][]byte) error {
	// The database is ready before the file changes. The song stays where it is
	// in the library, whatever its tags say from now on.
	ctx = context.WithoutCancel(ctx)
	full := filepath.Join(p.root, filepath.FromSlash(p.Rel))
	var old map[string][][]byte
	err := rewrite(full, func(h *header) error {
		if old = edit(h); old == nil {
			return nil
		}
		raw, err := json.Marshal(old)
		if err != nil {
			return err
		}
		if _, err = s.db.ExecContext(ctx, `INSERT INTO music_old_tags (file_id, tags, changed_at) VALUES (?, ?, ?) ON CONFLICT (file_id) DO UPDATE SET tags = excluded.tags, changed_at = excluded.changed_at`, p.ID, string(raw), db.Now()); err != nil {
			return err
		}
		_, err = s.db.ExecContext(ctx, `UPDATE files SET pinned = 1 WHERE node_id = ? AND root = ? AND rel = ?`, nodes.LocalID, p.root, p.Rel)
		return err
	})
	if err != nil {
		s.log.Warn("could not write tags", "file", p.Rel, "error", err)
		p.Problem = "Could not write its tags: " + err.Error() + "."
		return nil
	}
	p.Done = true
	if old == nil {
		_, err = s.db.ExecContext(ctx, `DELETE FROM music_old_tags WHERE file_id = ?`, p.ID)
	}
	return err
}
