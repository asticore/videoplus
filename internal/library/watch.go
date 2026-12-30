package library

import (
	"context"
	"github.com/asticore/videoplus/internal/settings"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/asticore/videoplus/internal/nodes"
)

var (
	// watchQuiet lets a copy finish before the scan. A folder that never goes
	// quiet is scanned after watchLongest.
	watchQuiet   = 15 * time.Second
	watchLongest = 5 * time.Minute
	watchRefresh = 10 * time.Second
)

// Watch scans a library soon after its folders change. It only covers folders
// on this computer. The regular scan catches whatever this misses, such as
// changes made to a network drive by another computer.
func (s *Service) Watch(ctx context.Context) {
	if runtime.GOOS == "darwin" {
		return // watching there keeps every single file open
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		s.log.Warn("cannot watch folders for changes; regular scans still run", "error", err)
		return
	}
	defer w.Close()
	f := &follower{Service: s, w: w, roots: map[string][]int64{}, first: map[int64]time.Time{}, last: map[int64]time.Time{}}
	refresh, tick := time.NewTicker(watchRefresh), time.NewTicker(watchQuiet/5)
	defer refresh.Stop()
	defer tick.Stop()
	f.refresh(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-refresh.C:
			f.refresh(ctx)
		case <-tick.C:
			f.scanQuiet(ctx)
		case e := <-w.Events:
			f.changed(ctx, e)
		case err := <-w.Errors:
			s.log.Warn("missed some folder changes; the next regular scan finds them", "error", err)
		}
	}
}

type follower struct {
	*Service
	w           *fsnotify.Watcher
	roots       map[string][]int64 // folder to libraries
	first, last map[int64]time.Time
	full        bool // the system allows no more watches
	started     bool // the folders known at start-up have been added
}

// refresh follows changes to the libraries themselves.
func (f *follower) refresh(ctx context.Context) {
	if !settings.GetBackground(ctx, f.db).Auto {
		return
	}
	rows, err := f.db.QueryContext(ctx, `SELECT path, library_id FROM library_paths WHERE node_id = ?`, nodes.LocalID)
	if err != nil {
		if ctx.Err() == nil {
			f.log.Error("could not read the library folders", "error", err)
		}
		return
	}
	now := map[string][]int64{}
	for rows.Next() {
		var path string
		var lib int64
		if rows.Scan(&path, &lib) == nil {
			path = filepath.Clean(path)
			now[path] = append(now[path], lib)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return
	}
	old := f.roots
	f.roots = now
	for root := range old {
		if now[root] != nil {
			continue
		}
		for _, dir := range f.w.WatchList() {
			if len(f.libraries(dir)) == 0 {
				_ = f.w.Remove(dir)
			}
		}
	}
	for root := range now {
		if old[root] == nil {
			f.add(ctx, root)
			// Files may have arrived before the folder was watched. At start-up
			// the regular scan covers that.
			if f.started {
				now := time.Now()
				for _, lib := range f.roots[root] {
					f.first[lib], f.last[lib] = now, now
				}
			}
		}
	}
	f.started = true
}

// add watches a folder and everything below it.
func (f *follower) add(ctx context.Context, dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil || f.full {
			return fs.SkipAll
		}
		if err != nil || !d.IsDir() {
			return nil
		}
		if p != dir && hidden(d.Name()) {
			return fs.SkipDir
		}
		if err := f.w.Add(p); err != nil && !os.IsNotExist(err) && !os.IsPermission(err) {
			f.full = true
			f.log.Warn("cannot watch every folder for changes; regular scans still run", "error", err)
		}
		return nil
	})
}

func hidden(name string) bool { return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") }

func (f *follower) libraries(path string) []int64 {
	var out []int64
	for root, libs := range f.roots {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
			out = append(out, libs...)
		}
	}
	return out
}

func (f *follower) changed(ctx context.Context, e fsnotify.Event) {
	if e.Op == fsnotify.Chmod || hidden(filepath.Base(e.Name)) {
		return
	}
	if e.Has(fsnotify.Create) {
		if st, err := os.Stat(e.Name); err == nil && st.IsDir() {
			f.add(ctx, e.Name)
		}
	}
	now := time.Now()
	for _, lib := range f.libraries(e.Name) {
		if _, ok := f.first[lib]; !ok {
			f.first[lib] = now
		}
		f.last[lib] = now
	}
}

func (f *follower) scanQuiet(ctx context.Context) {
	if !settings.GetBackground(ctx, f.db).Auto {
		clear(f.first)
		clear(f.last)
		return
	}
	for lib, last := range f.last {
		if time.Since(last) < watchQuiet && time.Since(f.first[lib]) < watchLongest {
			continue
		}
		delete(f.first, lib)
		delete(f.last, lib)
		if err := f.QueueScan(ctx, lib, false); err != nil && ctx.Err() == nil {
			f.log.Error("could not queue a scan", "error", err)
		}
	}
}
