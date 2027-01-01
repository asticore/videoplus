package arr_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
)

// Two kinds that are not video: albums, which are sets, and books by one author.
func init() {
	place := func(f library.File) (library.Placement, bool) {
		p := strings.Split(f.Rel, "/")
		if len(p) < 3 {
			return library.Placement{}, false
		}
		return library.Placement{Parents: []library.Spec{{Type: "artist", Key: p[0], Title: p[0]}, {Type: "album", Key: p[1], Title: p[1]}}, Items: []library.Spec{{Type: "track", Key: f.Rel, Title: p[len(p)-1]}}}, true
	}
	book := func(f library.File) (library.Placement, bool) {
		return library.Placement{Items: []library.Spec{{Type: "book", Key: f.Rel, Title: strings.TrimSuffix(path.Base(f.Rel), path.Ext(f.Rel))}}}, true
	}
	module.Register(module.Module{ID: "arrtest", Name: "Test", Default: true, Init: func(module.Deps) (module.Parts, error) {
		return module.Parts{Kinds: []library.Kind{
			{ID: "testalbums", Name: "Albums", Extensions: []string{".flac", ".mp3"}, Identify: place},
			{ID: "testbooks", Name: "Books", Extensions: []string{".epub"}, Identify: book},
		}}, nil
	}})
	parse := func(name string) release.Release {
		artist, album, _ := strings.Cut(name, " - ")
		q := release.Quality{Name: release.Unknown}
		if strings.Contains(name, "FLAC") {
			q.Name = "FLAC"
		} else if strings.Contains(name, "MP3") {
			q.Name = "MP3"
		}
		return release.Release{Raw: name, Title: artist, Titles: []string{artist}, Group: strings.Fields(album + " x")[0], Quality: q, Revision: 1}
	}
	lookup := func(context.Context, *arr.Service, string) ([]arr.Info, error) { return nil, nil }
	arr.RegisterKind(arr.Kind{
		ID: "testalbums", Name: "Albums", One: "artist", Unit: "album", Verb: "play", Many: true, ByName: true,
		Categories: []int{3000}, Qualities: []release.Quality{{Name: release.Unknown}, {Name: "MP3"}, {Name: "FLAC"}}, Extensions: []string{".flac", ".mp3"},
		Parse: parse, ParseFile: parse, Lookup: lookup,
		Fetch: func(context.Context, *arr.Service, map[string]string) (arr.Info, []arr.Unit, error) {
			u := func(n int, title string) arr.Unit {
				return arr.Unit{Season: 1, Number: n, Title: title, Released: "2020-01-01", Extra: map[string]string{"files": "3"}}
			}
			return arr.Info{Title: "The Testers", IDs: map[string]string{"mb": "1"}}, []arr.Unit{u(1, "First Light"), u(2, "Second Wind")}, nil
		},
		Queries: func(t arr.Title, units []arr.Unit) []indexer.Query {
			return []indexer.Query{{Kind: "search", Term: t.Title + " " + units[0].Title}}
		},
		Match: func(_ arr.Title, units []arr.Unit, r release.Release) ([]arr.Unit, string) {
			for _, u := range units {
				if strings.Contains(r.Raw, u.Title) {
					return []arr.Unit{u}, ""
				}
			}
			return nil, "It is another album"
		},
		Read: func(_ context.Context, _ *arr.Service, full string) (arr.Look, error) {
			raw, err := os.ReadFile(full)
			if err != nil || string(raw) == "broken" {
				return arr.Look{}, errors.New("broken")
			}
			disc := 1
			if strings.HasPrefix(path.Base(path.Dir(filepath.ToSlash(full))), "CD2") {
				disc = 2
			}
			n, _ := strconv.Atoi(filepath.Base(full)[:2])
			return arr.Look{Quality: strings.ToUpper(filepath.Ext(full)[1:]), Tokens: map[string]any{"track": n, "medium": disc, "tracktitle": "Song"}}, nil
		},
		FileTokens: map[string]any{"track": 1, "medium": 1, "tracktitle": "Song"},
		Adopt: func(units []arr.Unit, it arr.Item) *arr.Unit {
			i := slices.IndexFunc(units, func(u arr.Unit) bool { return u.Title == it.Parent })
			if i < 0 {
				return nil
			}
			return &units[i]
		},
		Naming: arr.Naming{Folder: "{Artist Title}", Season: "{Unit Title}", File: "{medium}-{track:00} {Track Title}"},
	})
	arr.RegisterKind(arr.Kind{
		ID: "testbooks", Name: "Books", One: "book", Unit: "book", Verb: "read", Single: true, ByName: true,
		Categories: []int{7000}, Qualities: []release.Quality{{Name: release.Unknown}, {Name: "EPUB"}}, Extensions: []string{".epub"},
		Parse: func(name string) release.Release {
			by, title, _ := strings.Cut(name, " - ")
			return release.Release{Raw: name, Title: title, Titles: []string{title}, Group: by, Quality: release.Quality{Name: "EPUB"}, Revision: 1}
		},
		Read: arr.NoProbe, Lookup: lookup,
		Fetch: func(_ context.Context, _ *arr.Service, ids map[string]string) (arr.Info, []arr.Unit, error) {
			return arr.Info{Title: ids["name"], By: "Pat Writer", Year: 1990, IDs: ids}, []arr.Unit{{Title: ids["name"], Released: "1990-01-01"}}, nil
		},
		Queries: func(t arr.Title, _ []arr.Unit) []indexer.Query {
			return []indexer.Query{{Kind: "search", Term: t.Title}}
		},
		Match:  func(_ arr.Title, units []arr.Unit, _ release.Release) ([]arr.Unit, string) { return units, "" },
		Adopt:  func(units []arr.Unit, _ arr.Item) *arr.Unit { return &units[0] },
		Naming: arr.Naming{Folder: "{By}", File: "{Title} ({Release Year})"},
	})
}

func (w *world) library(kind string) (int64, string) {
	w.t.Helper()
	dir := w.t.TempDir()
	var l library.Library
	w.do("POST", "/api/libraries", library.LibraryInput{Name: kind, Kind: kind, Folders: []library.Folder{{Path: dir}}}, 201, &l)
	w.scannedSince(l.ID, 0) // the scan that adding it starts
	return l.ID, dir
}

// scannedSince waits for a scan that finished after at, and returns its library.
func (w *world) scannedSince(lib, at int64) (out library.Library) {
	w.t.Helper()
	w.until("the scan is done", func() bool {
		var all []library.Library
		w.do("GET", "/api/libraries", nil, 200, &all)
		i := slices.IndexFunc(all, func(l library.Library) bool { return l.ID == lib && l.LastScannedAt != nil && *l.LastScannedAt > at })
		if i >= 0 {
			out = all[i]
		}
		return i >= 0
	})
	return out
}

func (w *world) write(dir string, files ...string) {
	w.t.Helper()
	for _, f := range files {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			w.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *world) scanned(lib int64) {
	w.t.Helper()
	// Items appear while a scan is still running, so wait for it to finish.
	before := *w.scannedSince(lib, 0).LastScannedAt
	time.Sleep(2 * time.Millisecond) // times are milliseconds
	w.do("POST", fmt.Sprintf("/api/libraries/%d/scan", lib), nil, 204, nil)
	if w.scannedSince(lib, before).Items == 0 {
		w.t.Fatal("the scan found nothing")
	}
}

func TestAlbum(t *testing.T) {
	w := newWorld(t)
	lib, dir := w.library("testalbums")
	// The first album is there already, in folders the engine did not make.
	w.write(dir, "Testers, The/First Light/01.mp3", "Testers, The/First Light/02.mp3", "Testers, The/First Light/CD2/01.mp3")
	w.scanned(lib)
	const flac = "The Testers - Second Wind FLAC"
	w.offer(flac+"|0.4", "The Testers - First Light MP3|0.1")
	var a arr.Title
	w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "testalbums", IDs: map[string]string{"mb": "1"}, Search: true}, 201, &a)
	owned := w.title(a.ID).UnitList[0].File
	if owned == nil || len(owned.Parts) != 3 || owned.Quality != "MP3" {
		t.Fatalf("the album that was there is not used: %+v", owned)
	}

	w.finish(flac, map[string][]byte{"CD1/01 a.flac": []byte("a"), "CD1/02 b.flac": []byte("b"), "CD2/01 c.flac": []byte("c"), "CD1/cover.jpg": []byte("pic")})
	w.until("the album is imported", func() bool { return w.title(a.ID).Have == 2 })
	f := w.title(a.ID).UnitList[1].File
	if f.Quality != "FLAC" || len(f.Parts) != 3 || f.Size != 3 {
		t.Fatalf("%+v", f)
	}
	base := path.Dir(f.Rel)
	for _, n := range []string{"1-01 Song.flac", "1-02 Song.flac", "2-01 Song.flac", "cover.jpg"} {
		if !exists(dir, base, n) {
			t.Errorf("%s is missing from %v", n, w.files(dir))
		}
	}
	for _, x := range w.files(w.dl) {
		if strings.Contains(x, "First Light") {
			t.Error("it downloaded an album that was there")
		}
	}

	// Deleting takes the whole set, and restoring brings all of it back.
	w.do("DELETE", fmt.Sprintf("/api/arr/files/%d", f.ID), nil, 204, nil)
	if exists(dir, base) {
		t.Error("something was left behind", w.files(dir))
	}
	var bin []arr.Recycled
	w.do("GET", "/api/arr/recycled", nil, 200, &bin)
	w.do("POST", fmt.Sprintf("/api/arr/recycled/%d/restore", bin[0].ID), nil, 204, nil)
	if !exists(dir, base, "2-01 Song.flac") || !exists(dir, base, "cover.jpg") || w.title(a.ID).Have != 2 {
		t.Error("it was not restored", w.files(dir))
	}

	// An upgrade with fewer files waits for a person.
	const short = "The Testers - First Light FLAC"
	w.offer(short + "|0.4")
	w.do("POST", "/api/arr/rss", nil, 204, nil)
	w.finish(short, map[string][]byte{"01 a.flac": []byte("a"), "02 b.flac": []byte("b")})
	w.until("it asks", func() bool {
		var q arr.QueueView
		w.do("GET", "/api/arr/queue", nil, 200, &q)
		return slices.ContainsFunc(q.Downloads, func(g arr.Grab) bool { return strings.Contains(g.Message, "Only 2 of 3") })
	})
	if !exists(dir, "Testers, The/First Light/CD2/01.mp3") {
		t.Error("the old album is gone")
	}
}

func TestBook(t *testing.T) {
	w := newWorld(t)
	lib, dir := w.library("testbooks")
	w.write(dir, "The Quiet Lake.epub")
	w.scanned(lib)
	add := func(name string) arr.Title {
		var b arr.Title
		w.do("POST", "/api/arr/titles", arr.NewTitle{Kind: "testbooks", IDs: map[string]string{"name": name}, Search: true}, 201, &b)
		return b
	}
	w.offer("Pat Writer - Loud Hills|0.01")
	if b := add("The Quiet Lake"); b.Have != 1 {
		t.Errorf("the book that was there is not used: %+v", b)
	}
	b := add("Loud Hills")
	w.finish("Pat Writer - Loud Hills", map[string][]byte{"x.epub": []byte("not a video")})
	w.until("the book is imported", func() bool { return w.title(b.ID).Have == 1 })
	if !exists(dir, "Pat Writer/Loud Hills (1990).epub") {
		t.Error(w.files(dir))
	}
}
