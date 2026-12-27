package photos

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// Uploaded says what happened to a file.
type Uploaded struct {
	Status string `json:"status"` // saved, or already when it was here before
	SHA256 string `json:"sha256"`
}

type CheckFile struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type CheckInput struct {
	Files []CheckFile `json:"files"`
}

// Checked is the state of one file in your personal space. Only "here" means
// that the complete file is on the server's disk, so the phone's copy can go.
type Checked struct {
	SHA256 string `json:"sha256"`
	State  string `json:"state"` // here, deleted (in the bin, or removed here) or missing
}

var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *service) handleCheck(w http.ResponseWriter, r *http.Request) error {
	var in CheckInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	lib, _, err := s.personal(r.Context(), auth.From(r.Context()))
	if err != nil {
		return err
	}
	out := []Checked{}
	for _, f := range in.Files {
		state, _, err := s.uploaded(r.Context(), lib, strings.ToLower(f.SHA256), f.Size)
		if err != nil {
			return err
		}
		out = append(out, Checked{f.SHA256, state})
	}
	return httpx.JSON(w, out)
}

func (s *service) uploaded(ctx context.Context, lib int64, sum string, size int64) (state, rel string, err error) {
	var root string
	var saved int64
	var deleted bool
	err = s.db.QueryRowContext(ctx, `SELECT root, rel, size, deleted FROM photos_uploads WHERE library_id = ? AND sha256 = ?`, lib, sum).Scan(&root, &rel, &saved, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return "missing", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if deleted {
		return "deleted", rel, nil
	}
	if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil || info.Size() != saved || size != saved {
		return "missing", "", nil
	}
	return "here", rel, nil
}

func (s *service) handleUpload(w http.ResponseWriter, r *http.Request) error {
	ctx, u := r.Context(), auth.From(r.Context())
	q := r.URL.Query()
	n := note{AddedBy: &u.ID}
	if raw := q.Get("album"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return httpx.NotFound("That album was not found.")
		}
		a, err := s.album(ctx, u, id)
		if err != nil {
			return err
		}
		if !a.CanAdd {
			return httpx.Forbidden("You cannot add photos to this album.")
		}
		n.Albums = []int64{id}
	}
	lib, root, err := s.personal(ctx, u)
	if err != nil {
		return err
	}
	modified, _ := strconv.ParseInt(q.Get("modified"), 10, 64)
	res, err := s.store(ctx, incoming{lib: lib, root: root, name: q.Get("name"), modified: modified, body: r.Body, size: r.ContentLength, note: n, again: q.Get("again") == "1"})
	if err != nil {
		return err
	}
	return httpx.JSON(w, res)
}

// incoming is a file on its way into a personal space.
type incoming struct {
	lib      int64
	root     string
	name     string
	modified int64 // Unix milliseconds, or 0
	body     io.Reader
	size     int64  // -1 when not known
	limit    int64  // 0 for none
	rel      string // where to put it, or "" for a folder for each month
	note     note
	again    bool // save it even when it was deleted here before
}

// store saves a file under a temporary name, and gives it its real name only
// when it is complete. It never replaces a file.
func (s *service) store(ctx context.Context, in incoming) (Uploaded, error) {
	name := tidyName(path.Base(strings.ReplaceAll(in.name, `\`, "/")))
	if !slices.Contains(allExts, ext(name)) || stem(name) == "" {
		return Uploaded{}, httpx.BadRequest("%s is not a photo or video.", in.name)
	}
	if len(name) > 200 {
		name = strings.ToValidUTF8(stem(name)[:150], "") + ext(name)
	}
	if err := os.MkdirAll(in.root, 0o750); err != nil {
		return Uploaded{}, err
	}
	tmp, err := os.CreateTemp(in.root, ".videoplus-upload-*"+ext(name))
	if err != nil {
		return Uploaded{}, err
	}
	defer os.Remove(tmp.Name()) // does nothing after the rename
	defer tmp.Close()
	h := sha256.New()
	limit := in.limit
	if limit == 0 {
		limit = math.MaxInt64 - 1
	}
	size, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(in.body, limit+1))
	if err != nil {
		return Uploaded{}, httpx.BadRequest("The file did not arrive completely. Try again.")
	}
	if size > limit {
		return Uploaded{}, httpx.BadRequest("That file is too large.")
	}
	if size == 0 || in.size >= 0 && size != in.size {
		return Uploaded{}, httpx.BadRequest("The file did not arrive completely. Try again.")
	}
	res := Uploaded{"saved", hex.EncodeToString(h.Sum(nil))}

	lock := &s.making[1+in.lib%int64(len(s.making)-1)]
	lock.Lock()
	defer lock.Unlock()
	state, rel, err := s.uploaded(ctx, in.lib, res.SHA256, size)
	if err != nil {
		return res, err
	}
	if state == "here" || state == "deleted" && !in.again {
		res.Status = "already"
		if state == "deleted" {
			return res, nil
		}
		return res, s.annotate(ctx, in.lib, rel, in.note)
	}

	d, _ := read(newSource(tmp, size), name)
	if in.rel == "" {
		taken := d.Taken
		if taken.IsZero() && in.note.Taken != 0 {
			taken = time.UnixMilli(in.note.Taken).UTC()
		}
		if taken.IsZero() {
			taken, _ = dateInName(name)
		}
		if taken.IsZero() && in.modified > 0 {
			taken = time.UnixMilli(in.modified)
		}
		if taken.IsZero() {
			taken = time.Now()
		}
		in.rel = path.Join(taken.Format("2006/01"), name)
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return res, err
	}
	if in.modified > 0 {
		t := time.UnixMilli(in.modified)
		if err := os.Chtimes(tmp.Name(), t, t); err != nil {
			return res, err
		}
	}
	if err := os.Chmod(tmp.Name(), 0o640); err != nil {
		return res, err
	}
	dir := filepath.Join(in.root, filepath.FromSlash(path.Dir(in.rel)))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return res, err
	}
	final, err := freeName(dir, path.Base(in.rel), d.Taken)
	if err != nil {
		return res, err
	}
	in.rel = path.Join(path.Dir(in.rel), final)
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO photos_uploads (library_id, sha256, size, root, rel, created_at) VALUES (?, ?, ?, ?, ?, ?)`, in.lib, res.SHA256, size, in.root, in.rel, db.Now()); err != nil {
			return err
		}
		return putNote(ctx, tx, in.lib, in.rel, in.note)
	}); err != nil {
		return res, err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, final)); err != nil {
		return res, err
	}
	s.touch(ctx, in.lib)
	return res, nil
}

func putNote(ctx context.Context, tx *sql.Tx, lib int64, rel string, n note) error {
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO photos_notes (library_id, rel, note) VALUES (?, ?, ?)`, lib, rel, string(raw))
	return err
}

// annotate adds what a second copy knows, such as its album, to a file that is
// already here.
func (s *service) annotate(ctx context.Context, lib int64, rel string, n note) error {
	return db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var id int64
		var dated, placed bool
		err := tx.QueryRowContext(ctx, `SELECT p.item_id, p.dated, p.lat IS NOT NULL FROM photos_items p JOIN item_files x ON x.item_id = p.item_id JOIN files f ON f.id = x.file_id
			WHERE f.library_id = ? AND f.rel = ? AND p.state > 0 LIMIT 1`, lib, rel).Scan(&id, &dated, &placed)
		if errors.Is(err, sql.ErrNoRows) { // not scanned yet
			var raw string
			if err := tx.QueryRowContext(ctx, `SELECT note FROM photos_notes WHERE library_id = ? AND rel = ?`, lib, rel).Scan(&raw); err == nil {
				var old note
				if err := json.Unmarshal([]byte(raw), &old); err != nil {
					return err
				}
				old.Albums = append(old.Albums, n.Albums...)
				old.Taken = cmp.Or(old.Taken, n.Taken)
				old.Lat, old.Lon = cmp.Or(old.Lat, n.Lat), cmp.Or(old.Lon, n.Lon)
				old.Description = cmp.Or(old.Description, n.Description)
				old.Favorite = cmp.Or(old.Favorite, n.Favorite)
				n = old
			}
			return putNote(ctx, tx, lib, rel, n)
		}
		if err != nil {
			return err
		}
		if err := putNote(ctx, tx, lib, rel, n); err != nil {
			return err
		}
		if err := applyNote(ctx, tx, id, lib, rel, dated, placed); err != nil {
			return err
		}
		return s.settle(ctx, tx, id)
	})
}

// freeName finds a name that is not in use. Files with the same name but
// another ending belong together, so they only share a name when they were
// taken at the same moment, as the two halves of a Live Photo are.
func freeName(dir, name string, taken time.Time) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	base, e := stem(name), path.Ext(name)
	for n := 1; ; n++ {
		try := base
		if n > 1 {
			try = fmt.Sprintf("%s (%d)", base, n)
		}
		free := true
		for _, x := range entries {
			if !strings.EqualFold(stem(x.Name()), try) {
				continue
			}
			if strings.EqualFold(path.Ext(x.Name()), e) || !sameMoment(filepath.Join(dir, x.Name()), taken) {
				free = false
				break
			}
		}
		if free {
			return try + e, nil
		}
	}
}

func sameMoment(file string, taken time.Time) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	d, _ := read(newSource(f, info.Size()), file)
	return !taken.IsZero() && d.Taken.Sub(taken).Abs() < 5*time.Second
}
