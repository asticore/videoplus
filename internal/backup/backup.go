// Package backup puts everything Video Plus knows in one file, and brings it
// back. Media files are not part of it.
//
// A restore needs a restart. Stage unpacks the backup next to the data, and
// Apply swaps the two before the database opens. The data that was there stays
// in a folder, so that a restore can be undone.
package backup

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/disk"
)

const (
	manifestName = "videoplus-backup.json"
	dbName       = "videoplus.db"

	staged  = "restore"        // unpacked, and swapped in at the next start
	before  = "before-restore" // what the last restore replaced
	failed  = "failed-restore"
	stepTag = ".step"
	spare   = 200 << 20 // room to leave on the disk
)

// Manifest describes a backup, inside it.
type Manifest struct {
	Version   string `json:"version"`
	CreatedAt int64  `json:"createdAt"`
	Bytes     int64  `json:"bytes"` // once unpacked
}

// File is a backup that can be restored.
type File struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"createdAt"`
	Version   string `json:"version"`
	Automatic bool   `json:"automatic"`
}

var nameRE = regexp.MustCompile(`^videoplus-(auto-|upload-)?\d{8}-\d{6}\.zip$`)

// Path returns where the backup with this name is.
func Path(folder, name string) (string, bool) {
	return filepath.Join(folder, name), nameRE.MatchString(name)
}

// left says whether a file in the data folder, by slash path, stays out of
// backups: what can be made or downloaded again, and backups themselves.
func left(rel string) bool {
	parts := strings.Split(rel, "/")
	switch top := parts[0]; {
	case slices.Contains(parts, "cache"),
		slices.Contains([]string{"backups", "updates", "youtube", staged, staged + ".new", before, failed, manifestName}, top),
		strings.HasPrefix(top, dbName), strings.HasPrefix(top, "."), strings.HasSuffix(top, ".log"), strings.HasSuffix(top, ".tmp"):
		return true
	}
	return len(parts) > 1 && (rel+"/" == "books/pages/" || strings.HasPrefix(rel, "books/pages/") || strings.HasPrefix(rel+"/", "games/emulator/"))
}

// Create writes a backup of the data folder into folder and returns its name.
func Create(ctx context.Context, conn *sql.DB, data, folder, version string, automatic bool, report func(float64, string)) (string, error) {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", fmt.Errorf("could not use the backup folder: %w", err)
	}
	type entry struct {
		rel  string
		size int64
	}
	var files []entry
	m := Manifest{Version: version, CreatedAt: time.Now().UnixMilli()}
	err := filepath.WalkDir(data, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed while we looked
			}
			return err
		}
		if p == data {
			return nil
		}
		rel, err := filepath.Rel(data, p)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); left(rel) || filepath.Clean(p) == filepath.Clean(folder) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return ctx.Err()
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		files = append(files, entry{rel, info.Size()})
		m.Bytes += info.Size()
		return ctx.Err()
	})
	if err != nil {
		return "", err
	}
	var dbSize int64
	if st, err := os.Stat(filepath.Join(data, dbName)); err == nil {
		dbSize = st.Size()
	}
	if free, ok := disk.Free(folder); ok && free < m.Bytes+2*dbSize+spare {
		return "", fmt.Errorf("there is not enough space in %s. A backup needs about %d MB", folder, (m.Bytes+2*dbSize)>>20+1)
	}

	name := "videoplus-" + time.Now().Format("20060102-150405") + ".zip"
	if automatic {
		name = strings.Replace(name, "-", "-auto-", 1)
	}
	target := filepath.Join(folder, name)
	if _, err := os.Lstat(target); err == nil {
		return "", errors.New("a backup was made this very second")
	}
	report(0, "Copying the database")
	copied, part := target+".db", target+".part"
	defer os.Remove(copied)
	defer os.Remove(part)
	if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, copied); err != nil {
		return "", fmt.Errorf("could not copy the database: %w", err)
	}
	if err := forget(ctx, copied); err != nil {
		return "", err
	}
	st, err := os.Stat(copied)
	if err != nil {
		return "", err
	}
	m.Bytes += st.Size()

	out, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // it holds passwords and keys
	if err != nil {
		return "", err
	}
	defer out.Close()
	z := zip.NewWriter(out)
	w, err := z.Create(manifestName)
	if err != nil {
		return "", err
	}
	if err := json.NewEncoder(w).Encode(m); err != nil {
		return "", err
	}
	done := int64(0)
	add := func(rel, from string, size int64) error {
		in, err := os.Open(from)
		if errors.Is(err, fs.ErrNotExist) && rel != dbName {
			return nil
		}
		if err != nil {
			return err
		}
		defer in.Close()
		h := &zip.FileHeader{Name: rel, Method: zip.Deflate, Modified: time.Now()}
		if slices.Contains([]string{".jpg", ".jpeg", ".png", ".webp", ".avif", ".zip"}, strings.ToLower(filepath.Ext(rel))) {
			h.Method = zip.Store // packed already
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, reader{ctx, in}); err != nil {
			return err
		}
		done += size
		report(float64(done)/float64(max(m.Bytes, 1)), "Packing")
		return nil
	}
	if err := add(dbName, copied, st.Size()); err != nil {
		return "", err
	}
	for _, f := range files {
		if err := add(f.rel, filepath.Join(data, filepath.FromSlash(f.rel)), f.size); err != nil {
			return "", err
		}
	}
	if err := errors.Join(z.Close(), out.Sync(), out.Close()); err != nil {
		return "", err
	}
	return name, os.Rename(part, target)
}

// forget takes this very job out of the copy, or a restore would start it again.
func forget(ctx context.Context, path string) error {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `DELETE FROM jobs WHERE kind = 'core.backup'`)
	return errors.Join(err, conn.Close())
}

type reader struct {
	ctx context.Context
	r   io.Reader
}

func (r reader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Receive saves an uploaded backup in folder and returns its name.
func Receive(ctx context.Context, body io.Reader, folder string) (string, error) {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	name := "videoplus-upload-" + time.Now().Format("20060102-150405") + ".zip"
	target := filepath.Join(folder, name)
	part := target + ".part"
	defer os.Remove(part)
	out, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, limited{ctx, body, folder})
	if err := errors.Join(err, out.Close()); err != nil {
		return "", err
	}
	if _, err := inspect(part); err != nil {
		return "", err
	}
	return name, os.Rename(part, target)
}

// limited stops an upload that would fill the disk.
type limited struct {
	ctx context.Context
	r   io.Reader
	dir string
}

func (l limited) Read(p []byte) (int, error) {
	if err := l.ctx.Err(); err != nil {
		return 0, err
	}
	if free, ok := disk.Free(l.dir); ok && free < spare {
		return 0, errors.New("the disk is almost full")
	}
	return l.r.Read(p)
}

// ErrNotBackup means that a file is something else, or is damaged.
var ErrNotBackup = errors.New("this is not a Video Plus backup, or it is damaged")

func inspect(path string) (Manifest, error) {
	var m Manifest
	z, err := zip.OpenReader(path)
	if err != nil {
		return m, ErrNotBackup
	}
	defer z.Close()
	f, err := z.Open(manifestName)
	if err != nil {
		return m, ErrNotBackup
	}
	defer f.Close()
	if json.NewDecoder(io.LimitReader(f, 1<<16)).Decode(&m) != nil || m.CreatedAt == 0 {
		return m, ErrNotBackup
	}
	return m, nil
}

// List returns the backups in folder, newest first.
func List(folder string) ([]File, error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return []File{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []File{}
	for _, e := range entries {
		if !nameRE.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		m, err := inspect(filepath.Join(folder, e.Name()))
		if err != nil {
			continue
		}
		out = append(out, File{Name: e.Name(), Size: info.Size(), CreatedAt: m.CreatedAt, Version: m.Version, Automatic: strings.HasPrefix(e.Name(), "videoplus-auto-")})
	}
	slices.SortFunc(out, func(a, b File) int { return int(b.CreatedAt - a.CreatedAt) })
	return out, nil
}

// Prune deletes all but the newest automatic backups.
func Prune(folder string, keep int) error {
	list, err := List(folder)
	if err != nil {
		return err
	}
	for _, f := range list {
		if !f.Automatic {
			continue
		}
		if keep--; keep < 0 {
			err = errors.Join(err, os.Remove(filepath.Join(folder, f.Name)))
		}
	}
	return err
}

// Stage unpacks a backup so that the next start uses it. verify checks its
// database.
func Stage(ctx context.Context, path, data string, verify func(db string) error) error {
	m, err := inspect(path)
	if err != nil {
		return err
	}
	if free, ok := disk.Free(data); ok && free < m.Bytes+spare {
		return fmt.Errorf("there is not enough space in %s. This backup needs %d MB", data, m.Bytes>>20+1)
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return ErrNotBackup
	}
	defer z.Close()
	tmp := filepath.Join(data, staged+".new")
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	room := m.Bytes + 1<<20
	for _, f := range z.File {
		if f.Name == manifestName {
			continue
		}
		// left also keeps a file from bringing programs along.
		if !f.Mode().IsRegular() || !filepath.IsLocal(filepath.FromSlash(f.Name)) || strings.Contains(f.Name, `\`) || f.Name != dbName && left(f.Name) {
			return ErrNotBackup
		}
		to := filepath.Join(tmp, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
			return err
		}
		n, err := unpack(ctx, f, to, room)
		if err != nil {
			return err
		}
		room -= n
	}
	if err := verify(filepath.Join(tmp, dbName)); err != nil {
		return err
	}
	return activate(data, tmp)
}

func unpack(ctx context.Context, f *zip.File, to string, room int64) (int64, error) {
	in, err := f.Open()
	if err != nil {
		return 0, ErrNotBackup
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(reader{ctx, in}, room+1))
	if errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) || n > room {
		err = ErrNotBackup
	}
	return n, errors.Join(err, out.Close())
}

func activate(data, from string) error {
	to := filepath.Join(data, staged)
	if err := os.RemoveAll(to); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// CanUndo reports when the last restore can be undone.
func CanUndo(data string) bool {
	_, err := os.Stat(filepath.Join(data, before, dbName))
	return err == nil
}

// StageUndo makes the next start use what the last restore replaced.
func StageUndo(data string) error {
	if !CanUndo(data) {
		return errors.New("there is nothing to undo")
	}
	return activate(data, filepath.Join(data, before))
}

// Apply swaps a staged backup in. Call it while the database is closed. It
// carries on where it was when the computer stopped halfway. undo puts the old
// data back, and is nil when nothing was staged.
func Apply(data string) (undo func() error, err error) {
	from, old := filepath.Join(data, staged), filepath.Join(data, before)
	if _, err := os.Stat(from); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	tag := filepath.Join(from, stepTag)
	raw, err := os.ReadFile(tag)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	step := string(raw)
	if step == "" {
		if err := errors.Join(os.RemoveAll(old), os.MkdirAll(old, 0o700)); err != nil {
			return nil, err
		}
		if err := os.WriteFile(tag, []byte("1"), 0o600); err != nil {
			return nil, err
		}
		step = "1"
	}
	if step == "1" {
		if err := moveAll(data, old, mine); err != nil {
			return nil, err
		}
		if err := os.WriteFile(tag, []byte("2"), 0o600); err != nil {
			return nil, err
		}
	}
	if err := moveAll(from, data, func(n string) bool { return n != stepTag }); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(from); err != nil {
		return nil, err
	}
	return func() error {
		bad := filepath.Join(data, failed)
		return errors.Join(os.RemoveAll(bad), os.MkdirAll(bad, 0o700), moveAll(data, bad, mine), moveAll(old, data, func(string) bool { return true }), os.RemoveAll(bad))
	}, nil
}

// mine says whether an entry of the data folder is replaced by a restore.
func mine(name string) bool {
	return name == dbName || name == dbName+"-wal" || name == dbName+"-shm" || !left(name)
}

func moveAll(from, to string, which func(name string) bool) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !which(e.Name()) {
			continue
		}
		if err := os.Rename(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
