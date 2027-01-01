package download

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// dropped hands files to any program through a folder that it watches, and
// finds finished downloads in another folder. It works with programs that
// Video Plus can't talk to.
type dropped struct {
	base
	ext string // of the files it is given: .torrent or .nzb
}

// drop is one file that was handed over.
type drop struct {
	File  string    `json:"file"`  // its name in the folder
	Names []string  `json:"names"` // what the download may be called
	At    time.Time `json:"at"`
}

// The list of what was handed over is kept next to the files.
const droppedList = ".videoplus.json"

// The list is a file, so only one change is made at a time.
var dropping sync.Mutex

// A finished download is one that has not changed for this long. Shorter in
// tests.
var rest = time.Minute

var badName = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)

func (d *dropped) Test(context.Context) (string, error) {
	for _, dir := range []string{d.c.Folder, d.c.Watch} {
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return "", errors.New("the folder " + dir + " can't be found")
		}
	}
	f, err := os.CreateTemp(d.c.Folder, ".test-*")
	if err != nil {
		return "", errors.New("can't save files in " + d.c.Folder)
	}
	return "a folder", errors.Join(f.Close(), os.Remove(f.Name()))
}

func (d *dropped) read() (map[string]drop, error) {
	out := map[string]drop{}
	raw, err := os.ReadFile(filepath.Join(d.c.Folder, droppedList))
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Stat(d.c.Folder); err != nil {
			return nil, errors.New("the folder " + d.c.Folder + " can't be found")
		}
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(raw, &out)
}

func (d *dropped) write(l map[string]drop) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return write(filepath.Join(d.c.Folder, droppedList), raw)
}

func (d *dropped) Add(_ context.Context, a Add) (string, error) {
	dropping.Lock()
	defer dropping.Unlock()
	l, err := d.read()
	if err != nil {
		return "", err
	}
	name := strings.Trim(strings.Join(strings.Fields(badName.ReplaceAllString(a.Name, " ")), " "), " .")
	if name == "" {
		name = a.Hash
	}
	if name == "" {
		return "", errAdd
	}
	data, ext, names := a.File.Data, d.ext, []string{name}
	if a.File.Magnet != "" {
		data, ext = []byte(a.File.Magnet), ".magnet"
	} else if d.ext == ".torrent" {
		if mi, err := metainfo.Load(strings.NewReader(string(data))); err == nil {
			if info, err := mi.UnmarshalInfo(); err == nil {
				names = append(names, info.BestName())
			}
		}
	}
	// A program may read the file the moment it has its name.
	tmp := filepath.Join(d.c.Folder, "."+name+".tmp")
	if err := os.WriteFile(tmp, data, 0o666); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, filepath.Join(d.c.Folder, name+ext)); err != nil {
		return "", errors.Join(err, os.Remove(tmp))
	}
	l[name] = drop{File: name + ext, Names: names, At: time.Now()}
	return name, d.write(l)
}

// find returns the finished download, or "" when it is not there yet.
func (d *dropped) find(x drop) (string, error) {
	entries, err := os.ReadDir(d.c.Watch)
	if err != nil {
		return "", errors.New("the folder " + d.c.Watch + " can't be read")
	}
	for _, e := range entries {
		name := e.Name()
		for _, want := range x.Names {
			if strings.EqualFold(name, want) || !e.IsDir() && strings.EqualFold(strings.TrimSuffix(name, filepath.Ext(name)), want) && filepath.Ext(name) != d.ext {
				return filepath.Join(d.c.Watch, name), nil
			}
		}
	}
	return "", nil
}

// Names programs give to files that are not finished.
var unfinishedName = regexp.MustCompile(`(?i)\.(part|!qb|!ut|bc!|crdownload|aria2|tmp)$`)

func (d *dropped) List(context.Context) ([]Download, error) {
	dropping.Lock()
	l, err := d.read()
	dropping.Unlock()
	if err != nil {
		return nil, err
	}
	out := []Download{}
	for id, x := range l {
		v := Download{ID: id, Name: id, State: Downloading, AddedAt: x.At.UnixMilli(), SeedDone: true, Message: "Waiting for it to appear in " + d.c.Watch}
		at, err := d.find(x)
		if err != nil {
			return nil, err
		}
		if at != "" {
			newest, busy := time.Time{}, false
			err := filepath.WalkDir(at, func(p string, e fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				fi, err := e.Info()
				if err != nil {
					return err
				}
				if fi.ModTime().After(newest) {
					newest = fi.ModTime()
				}
				if !e.IsDir() {
					v.Size += fi.Size()
					busy = busy || unfinishedName.MatchString(p)
				}
				return nil
			})
			v.Path, v.Message = at, "Waiting until it stops changing"
			if err == nil && !busy && v.Size > 0 && time.Since(newest) > rest {
				v.State, v.Message = Completed, ""
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func (d *dropped) Remove(_ context.Context, id string, files bool) error {
	dropping.Lock()
	defer dropping.Unlock()
	l, err := d.read()
	if err != nil {
		return err
	}
	x, ok := l[id]
	if !ok {
		return nil
	}
	// It may not have been picked up yet.
	if err := os.Remove(filepath.Join(d.c.Folder, x.File)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if files {
		at, err := d.find(x)
		if err != nil {
			return err
		}
		if at != "" {
			if err := os.RemoveAll(at); err != nil {
				return err
			}
		}
	}
	delete(l, id)
	return d.write(l)
}
