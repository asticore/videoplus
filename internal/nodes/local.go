package nodes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/media"
)

// Local reads files on the computer this program runs on. A joined computer
// uses it too, to answer requests from the main host.
type Local struct{ tools *media.Tools }

// NewLocal is for a joined computer. The main host gets one from NewRegistry.
func NewLocal(tools *media.Tools) *Local { return &Local{tools: tools} }

// Folders that NAS systems and downloaders create, and extras that would
// otherwise show up as separate items.
var skipDirs = map[string]bool{
	"@eadir": true, "#recycle": true, "$recycle.bin": true, "system volume information": true, "lost+found": true,
	"sample": true, "samples": true, "extras": true, "featurettes": true, "behind the scenes": true,
	"deleted scenes": true, "interviews": true, "trailers": true,
}

func resolve(root, rel string) (string, error) {
	if rel == "" {
		return root, nil
	}
	p := filepath.FromSlash(rel)
	if !filepath.IsLocal(p) {
		return "", fmt.Errorf("%q is outside the folder", rel)
	}
	return filepath.Join(root, p), nil
}

func (l *Local) Walk(ctx context.Context, root string, extensions []string) (WalkResult, error) {
	out := WalkResult{Entries: []Entry{}, Unreadable: []string{}}
	rel := func(p string) string {
		r, err := filepath.Rel(root, p)
		if err != nil || r == "." {
			return ""
		}
		return filepath.ToSlash(r)
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if p == root {
				return plain(err)
			}
			out.Unreadable = append(out.Unreadable, rel(p))
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || skipDirs[strings.ToLower(name)]) {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") || !slices.Contains(extensions, strings.ToLower(filepath.Ext(name))) {
			return nil
		}
		info, err := os.Stat(p) // follows links to files
		if err != nil {
			out.Unreadable = append(out.Unreadable, rel(p))
			return nil
		}
		if info.Mode().IsRegular() {
			out.Entries = append(out.Entries, Entry{rel(p), info.Size(), info.ModTime().UnixMilli()})
		}
		return nil
	})
	return out, err
}

// plain drops the path from an error, because the caller already says it.
func plain(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func (l *Local) ReadDir(_ context.Context, root, rel string) ([]string, error) {
	p, err := resolve(root, rel)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, nil
}

func (l *Local) Open(_ context.Context, root, rel string) (io.ReadSeekCloser, Entry, error) {
	p, err := resolve(root, rel)
	if err != nil {
		return nil, Entry{}, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, Entry{}, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a file", rel)
	}
	if err != nil {
		f.Close()
		return nil, Entry{}, err
	}
	return f, Entry{rel, info.Size(), info.ModTime().UnixMilli()}, nil
}

func (l *Local) Probe(ctx context.Context, root, rel string) (media.Probe, error) {
	in, err := l.Input(ctx, root, rel)
	if err != nil {
		return media.Probe{}, err
	}
	return l.tools.Probe(ctx, in, rel)
}

func (l *Local) Input(_ context.Context, root, rel string) (string, error) {
	p, err := resolve(root, rel)
	return "file:" + p, err
}

func (l *Local) Browse(_ context.Context, path string) (Listing, error) {
	out := Listing{Folders: []Folder{}}
	if path == "" {
		if runtime.GOOS == "windows" {
			for c := 'A'; c <= 'Z'; c++ {
				drive := string(c) + `:\`
				if _, err := os.Stat(drive); err == nil {
					out.Folders = append(out.Folders, Folder{drive, drive})
				}
			}
			return out, nil
		}
		path = "/"
	}
	if !filepath.IsAbs(path) {
		return out, errors.New("enter the full path of a folder")
	}
	path = filepath.Clean(path)
	entries, err := os.ReadDir(path)
	if err != nil {
		return out, plain(err)
	}
	out.Path = path
	if up := filepath.Dir(path); up != path {
		out.Parent = &up
	} else if runtime.GOOS == "windows" {
		out.Parent = new(string)
	}
	for _, e := range entries {
		p := filepath.Join(path, e.Name())
		if strings.HasPrefix(e.Name(), ".") || skipDirs[strings.ToLower(e.Name())] {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			out.Folders = append(out.Folders, Folder{e.Name(), p})
		}
	}
	return out, nil
}

// Convert writes to a temporary file beside the output and renames it at the
// end. Both files must be on this computer.
func (l *Local) Convert(ctx context.Context, t Task, report func(time.Duration)) error {
	if t.Input.Node != LocalID || t.Output.Node != LocalID {
		return errors.New("this computer can only convert its own files")
	}
	bin, err := l.tools.FFmpeg()
	if err != nil {
		return err
	}
	in, err := l.Input(ctx, t.Input.Root, t.Input.Rel)
	if err != nil {
		return err
	}
	out, err := resolve(t.Output.Root, t.Output.Rel)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(out); err == nil {
		return fmt.Errorf("%s already exists", t.Output.Rel)
	}
	// The extension stays last because ffmpeg picks the format from it.
	tmp := filepath.Join(filepath.Dir(out), ".videoplus-"+filepath.Base(out))
	args := append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-progress", "pipe:1", "-i", in}, t.Args...)
	cmd := exec.CommandContext(ctx, bin, append(args, "file:"+tmp)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer os.Remove(tmp) // does nothing after the rename
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		if v, ok := strings.CutPrefix(sc.Text(), "out_time_us="); ok {
			if us, err := strconv.ParseInt(v, 10, 64); err == nil {
				report(time.Duration(us) * time.Microsecond)
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		return fmt.Errorf("ffmpeg: %w: %s", err, msg[max(0, len(msg)-500):])
	}
	return os.Rename(tmp, out)
}
