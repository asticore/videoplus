package arr

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nwaples/rardecode/v2"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/disk"
	"github.com/asticore/videoplus/internal/httpx"
)

// Folders and files that start with a dot are left alone by the library scan.
const (
	recycleDir = ".videoplus-recycle"
	unpackDir  = ".videoplus-unpack"
	partPrefix = ".videoplus-part-"
)

// below joins a slash path to a folder and refuses to leave it.
func below(root, rel string) (string, error) {
	p := filepath.FromSlash(rel)
	if rel == "" || !filepath.IsLocal(p) {
		return "", fmt.Errorf("%q is outside the folder", rel)
	}
	return filepath.Join(root, p), nil
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// place puts src at dst, by hard link, copy or move. Nothing half written ever
// has the final name. It fails when dst exists.
func (s *Service) place(ctx context.Context, conf Settings, src, dst, how string) (string, error) {
	if exists(dst) {
		return "", fmt.Errorf("%s already exists", filepath.Base(dst))
	}
	if err := s.mkdir(conf, filepath.Dir(dst)); err != nil {
		return "", err
	}
	if how == "hardlink" {
		if err := os.Link(src, dst); err == nil {
			return how, nil
		}
		how = "copy" // another disk, or one without hard links
	}
	if how == "move" {
		if err := rename(src, dst); err == nil {
			s.chmod(conf, dst)
			return how, nil
		}
	}
	tmp := filepath.Join(filepath.Dir(dst), partPrefix+filepath.Base(dst))
	if err := copyFile(ctx, src, tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return "", err
	}
	s.chmod(conf, dst)
	if how == "move" {
		if err := os.Remove(src); err != nil {
			s.log.Warn("could not remove the original after moving it", "error", err)
		}
	}
	return how, nil
}

func (s *Service) mkdir(conf Settings, dir string) error {
	if exists(dir) {
		return nil
	}
	if err := s.mkdir(conf, filepath.Dir(dir)); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o777); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if m, _ := mode(conf.FolderMode); m != 0 {
		return os.Chmod(dir, fs.FileMode(m))
	}
	return nil
}

// chmod sets the chosen permissions. A hard link shares them with the
// download, so linked files are left alone.
func (s *Service) chmod(conf Settings, p string) {
	if m, _ := mode(conf.FileMode); m != 0 {
		if err := os.Chmod(p, fs.FileMode(m)); err != nil {
			s.log.Warn("could not set permissions", "error", err)
		}
	}
}

func copyFile(ctx context.Context, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if free, ok := disk.Free(filepath.Dir(dst)); ok && free < st.Size()+100<<20 {
		return errors.New("there is not enough space on the disk")
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, reader{ctx, in})
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	return os.Chtimes(dst, time.Time{}, st.ModTime())
}

// reader stops when the work is cancelled.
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

// unpack extracts the archives in dir into a hidden folder below root.
func (s *Service) unpack(ctx context.Context, dir, root string) (string, error) {
	var archives []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name := strings.ToLower(d.Name())
		switch filepath.Ext(name) {
		case ".zip":
			archives = append(archives, p)
		case ".rar":
			if m := partRE.FindStringSubmatch(name); m == nil || strings.TrimLeft(m[1], "0") == "1" {
				archives = append(archives, p)
			}
		}
		return nil
	})
	if err != nil || len(archives) == 0 {
		return "", err
	}
	if len(archives) > 200 {
		return "", errors.New("there are too many archives in it")
	}
	hidden := filepath.Join(root, unpackDir)
	if err := os.MkdirAll(hidden, 0o755); err != nil {
		return "", err
	}
	out, err := os.MkdirTemp(hidden, "")
	if err != nil {
		return "", err
	}
	for _, a := range archives {
		if err := s.extract(ctx, a, out); err != nil {
			os.RemoveAll(out)
			return "", fmt.Errorf("could not unpack %s: %w", filepath.Base(a), err)
		}
	}
	return out, nil
}

func (s *Service) extract(ctx context.Context, archive, dir string) error {
	write := func(name string, r io.Reader) error {
		dst, err := below(dir, strings.ReplaceAll(name, `\`, "/"))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = io.Copy(f, limited{ctx, r, dir})
		return errors.Join(err, f.Close())
	}
	if strings.EqualFold(filepath.Ext(archive), ".zip") {
		z, err := zip.OpenReader(archive)
		if err != nil {
			return err
		}
		defer z.Close()
		for _, f := range z.File {
			if !f.Mode().IsRegular() {
				continue
			}
			r, err := f.Open()
			if err != nil {
				return err
			}
			if err := errors.Join(write(f.Name, r), r.Close()); err != nil {
				return err
			}
		}
		return nil
	}
	r, err := rardecode.OpenReader(archive)
	if err != nil {
		return err
	}
	defer r.Close()
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.IsDir || !h.Mode().IsRegular() {
			continue
		}
		if err := write(h.Name, r); err != nil {
			return err
		}
	}
}

// limited stops an archive that would fill the disk.
type limited struct {
	ctx context.Context
	r   io.Reader
	dir string
}

func (l limited) Read(p []byte) (int, error) {
	if err := l.ctx.Err(); err != nil {
		return 0, err
	}
	if free, ok := disk.Free(l.dir); ok && free < 500<<20 {
		return 0, errors.New("the disk is almost full")
	}
	return l.r.Read(p)
}

// Recycled is a file that was replaced or deleted and can still be restored.
type Recycled struct {
	ID        int64  `json:"id"`
	Root      string `json:"root"`
	Rel       string `json:"rel"`
	Size      int64  `json:"size"`
	Title     string `json:"title"`
	Reason    string `json:"reason"`
	At        int64  `json:"at"`
	RemovedAt int64  `json:"removedAt"` // when it will be deleted for good

	kept, file, units string
}

// siblings lists the files that belong to a media file: subtitles, details and
// pictures with the same name. media are the extensions of media files. Those,
// and what belongs to one with a longer name such as S01E01-E02, are left alone.
func siblings(full string, media []string) []string {
	dir, stem := filepath.Dir(full), strings.TrimSuffix(filepath.Base(full), filepath.Ext(full))
	isMedia := func(n string) bool { return slices.Contains(media, strings.ToLower(filepath.Ext(n))) }
	mine := func(n, stem string) bool { return strings.HasPrefix(n, stem+".") || strings.HasPrefix(n, stem+"-") }
	list, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var others []string
	for _, e := range list {
		if n := e.Name(); isMedia(n) && mine(n, stem) && n != filepath.Base(full) {
			others = append(others, strings.TrimSuffix(n, filepath.Ext(n)))
		}
	}
	var out []string
	for _, e := range list {
		n := e.Name()
		if e.Type().IsRegular() && !isMedia(n) && mine(n, stem) &&
			!slices.ContainsFunc(others, func(o string) bool { return mine(n, o) }) {
			out = append(out, filepath.Join(dir, n))
		}
	}
	return out
}

// discard takes a file out of the library. It goes to the recycle folder, or
// for good when the owner switched that off.
func (s *Service) discard(ctx context.Context, conf Settings, t Title, f File, units []Unit, why string) error {
	if f.Node != 1 {
		return errors.New("the file is on another computer, so delete it there")
	}
	k, _ := kindOf(t.Kind)
	var all []string
	for _, rel := range f.all() {
		full, err := below(f.Root, rel)
		if err != nil {
			return err
		}
		if exists(full) {
			all = append(all, full)
		}
		for _, x := range siblings(full, k.Extensions) {
			if !slices.Contains(all, x) {
				all = append(all, x)
			}
		}
	}
	base := filepath.Dir(f.full(f.Rel))
	if len(f.Parts) > 0 { // keep the folders of the discs apart
		base = f.full(common(f.all()))
		for _, x := range leftovers(k, all) {
			if !slices.Contains(all, x) {
				all = append(all, x)
			}
		}
	}
	if conf.RecycleDays > 0 && len(all) > 0 {
		kept := path.Join(recycleDir, fmt.Sprintf("%d-%d", time.Now().UnixNano(), f.ID))
		dir := filepath.Join(f.Root, filepath.FromSlash(kept))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		for i, p := range all {
			rel, err := filepath.Rel(base, p)
			if err == nil {
				err = os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0o755)
			}
			if err == nil {
				err = rename(p, filepath.Join(dir, rel))
			}
			if err != nil {
				for _, back := range all[:i] { // leave things as they were
					rel, _ := filepath.Rel(base, back)
					err = errors.Join(err, rename(filepath.Join(dir, rel), back))
				}
				return err
			}
		}
		var ids []int64
		for _, u := range units {
			if u.FileID != nil && *u.FileID == f.ID {
				ids = append(ids, u.ID)
			}
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO arr_recycled (root, rel, kept, size, title, reason, file, units, at) VALUES (?,?,?,?,?,?,?,?,?)`,
			f.Root, f.Rel, kept, f.Size, t.Label(pickUnits(units, ids)), why, toJSON(f), toJSON(ids), db.Now()); err != nil {
			return err
		}
	} else {
		for _, p := range all {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_files WHERE id = ?`, f.ID); err != nil {
		return err
	}
	pruneDirs(f.Root, base)
	for _, p := range all {
		pruneDirs(f.Root, filepath.Dir(p))
	}
	return nil
}

// pruneDirs removes empty folders from dir up to, but not including, root.
func pruneDirs(root, dir string) {
	for dir != root && strings.HasPrefix(dir, root) {
		if os.Remove(dir) != nil { // refuses when something is in it
			return
		}
		dir = filepath.Dir(dir)
	}
}

func (s *Service) recycled(ctx context.Context, where string, args ...any) ([]Recycled, error) {
	conf, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, root, rel, kept, size, title, reason, file, units, at FROM arr_recycled WHERE `+where+` ORDER BY id DESC LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Recycled{}
	for rows.Next() {
		var r Recycled
		if err := rows.Scan(&r.ID, &r.Root, &r.Rel, &r.kept, &r.Size, &r.Title, &r.Reason, &r.file, &r.units, &r.At); err != nil {
			return nil, err
		}
		r.RemovedAt = r.At + int64(max(1, conf.RecycleDays))*86_400_000
		out = append(out, r)
	}
	return out, rows.Err()
}

// restore puts a recycled file back where it was. A file that took its place
// is recycled in turn.
func (s *Service) restore(ctx context.Context, id int64) error {
	list, err := s.recycled(ctx, `id = ?`, id)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return httpx.NotFound("That file is no longer in the recycle bin.")
	}
	r := list[0]
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	f, err := decode[File](r.file)
	if err != nil {
		return err
	}
	unitIDs, err := decode[[]int64](r.units)
	if err != nil {
		return err
	}
	dir := filepath.Join(r.Root, filepath.FromSlash(r.kept))
	target, err := below(r.Root, r.Rel)
	if err != nil {
		return err
	}
	base := filepath.Dir(target)
	if len(f.Parts) > 0 {
		if base, err = below(r.Root, common(f.all())); err != nil {
			return err
		}
	}
	first, err := filepath.Rel(base, target)
	if err != nil {
		return err
	}
	if !exists(filepath.Join(dir, first)) {
		return httpx.NotFound("The file is no longer in the recycle folder.")
	}
	t, err := s.Title(ctx, f.TitleID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if t.ID != 0 {
		units, err := s.Units(ctx, t)
		if err != nil {
			return err
		}
		for _, u := range pickUnits(units, unitIDs) {
			if u.File != nil && len(unitIDs) > 0 && exists(filepath.Join(u.File.Root, filepath.FromSlash(u.File.Rel))) {
				if err := s.discard(ctx, conf, t, *u.File, units, "The older one was restored"); err != nil {
					return err
				}
			}
		}
	}
	if exists(target) {
		return httpx.Conflict("There is another file in its place now.")
	}
	if err := s.mkdir(conf, filepath.Dir(target)); err != nil {
		return err
	}
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		to := filepath.Join(base, rel)
		if exists(to) {
			return nil
		}
		if err := s.mkdir(conf, filepath.Dir(to)); err != nil {
			return err
		}
		return rename(p, to)
	}); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if t.ID != 0 {
		f.ID = 0
		if err := s.saveFile(ctx, s.db, &f); err != nil {
			return err
		}
		for _, u := range unitIDs {
			if _, err := s.db.ExecContext(ctx, `UPDATE arr_units SET file_id = ? WHERE id = ?`, f.ID, u); err != nil {
				return err
			}
		}
		if err := s.scan(ctx, t.LibraryID); err != nil {
			return err
		}
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM arr_recycled WHERE id = ?`, id)
	return err
}

// emptyRecycled deletes recycled files for good, those older than before.
func (s *Service) emptyRecycled(ctx context.Context, before int64) error {
	list, err := s.recycled(ctx, `at <= ?`, before)
	if err != nil {
		return err
	}
	for _, r := range list {
		if !exists(r.Root) {
			continue // the disk is not connected
		}
		if !strings.HasPrefix(r.kept, recycleDir+"/") {
			continue
		}
		if err := os.RemoveAll(filepath.Join(r.Root, filepath.FromSlash(r.kept))); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM arr_recycled WHERE id = ?`, r.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) scan(ctx context.Context, lib int64) error { return s.lib.QueueScan(ctx, lib, false) }

// list keeps an empty list from becoming null in JSON.
func list[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return slices.Clip(v)
}

// rename is os.Rename that waits a moment when Windows says that the file is in
// use, for example because it is being scanned.
func rename(from, to string) error {
	err := os.Rename(from, to)
	for i := 0; i < 30 && err != nil && runtime.GOOS == "windows" && !errors.Is(err, fs.ErrNotExist); i++ {
		time.Sleep(100 * time.Millisecond)
		err = os.Rename(from, to)
	}
	return err
}
