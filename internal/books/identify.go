package books

import (
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/library"
)

var (
	discFolder = regexp.MustCompile(`(?i)^(cd|disc|disk|part)[ _.-]*\d+$`)
	numbered   = regexp.MustCompile(`(?i)(?:\bv|\bvol\.?|\bvolume|#|\bc|\bch\.?|\bchapter)[ _.]*(\d+(?:\.\d+)?)\b`)
	yearTag    = regexp.MustCompile(`\s*[(\[]((?:19|20)\d\d)[)\]]`)
)

func tidy(name string) (string, int) {
	year := 0
	if m := yearTag.FindStringSubmatch(name); m != nil {
		year, _ = strconv.Atoi(m[1])
		name = yearTag.ReplaceAllString(name, "")
	}
	return strings.TrimSpace(strings.ReplaceAll(name, "_", " ")), year
}

func stem(name string) string { return strings.TrimSuffix(name, path.Ext(name)) }

// seriesNumber reads a volume or chapter number from a comic's file name.
func seriesNumber(name string) float64 {
	all := numbered.FindAllStringSubmatch(name, -1)
	if len(all) == 0 {
		return 0
	}
	n, _ := strconv.ParseFloat(all[len(all)-1][1], 64)
	return n
}

func book(key, title string, year int) (library.Placement, bool) {
	return library.Placement{Items: []library.Spec{{Type: "book", Key: key, Title: title, Year: year}}}, true
}

// Each file is one book. Details from inside it are read later.
func identifyBook(f library.File) (library.Placement, bool) {
	title, year := tidy(stem(path.Base(f.Rel)))
	if title == "" {
		return library.Placement{}, false
	}
	return book(f.Rel, title, year)
}

// An audiobook is one file, or a folder of tracks, possibly split into discs.
func identifyAudio(f library.File) (library.Placement, bool) {
	dir, name := path.Split(f.Rel)
	dir = strings.TrimSuffix(dir, "/")
	if dir != "" && discFolder.MatchString(path.Base(dir)) && path.Dir(dir) != "." {
		dir = path.Dir(dir)
	} else {
		tracks := 0
		var names []string
		if dir != "" { // the library folder itself can be very large
			names = f.Siblings(dir)
		}
		for _, n := range names {
			if slices.Contains(audioTypes, strings.ToLower(path.Ext(n))) {
				tracks++
			}
		}
		// Several m4b files side by side are usually separate books.
		if dir == "" || tracks < 2 || strings.EqualFold(path.Ext(name), ".m4b") {
			title, year := tidy(stem(name))
			if title == "" {
				return library.Placement{}, false
			}
			return book(f.Rel, title, year)
		}
	}
	title, year := tidy(path.Base(dir))
	return book(dir+"/", title, year)
}

// guess reads an author or series from the folders, when the file itself says
// nothing. rel is below the library folder, which is root.
func guess(root, rel string, audio, several bool) (author, series string, number float64) {
	dir := path.Dir(rel)
	for dir != "." && discFolder.MatchString(path.Base(dir)) {
		dir = path.Dir(dir)
	}
	if audio && several && dir != "." {
		dir = path.Dir(dir) // the folder is the book itself
	}
	parent := ""
	if dir != "." {
		parent, _ = tidy(path.Base(dir))
	}
	ext := strings.ToLower(path.Ext(rel))
	if ext == ".cbz" || ext == ".cbr" {
		if parent == "" {
			parent, _ = tidy(filepath.Base(root))
		}
		return "", parent, seriesNumber(stem(path.Base(rel)))
	}
	return parent, "", 0
}
