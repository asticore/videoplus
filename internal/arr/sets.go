package arr

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/media"
)

// Part is one file of a set, such as a track of an album.
type Part struct {
	Rel  string `json:"rel"`
	Size int64  `json:"size"`
}

// Look is what a kind reads from a file itself.
type Look struct {
	Media Media
	// Quality corrects what the release name said. Leave it empty to believe the name.
	Quality string
	// Tokens are naming tokens for this one file, such as track and tracktitle.
	Tokens map[string]any
}

// NoProbe is a Kind.Read for files that FFmpeg can't open and that need no
// other check.
func NoProbe(context.Context, *Service, string) (Look, error) { return Look{}, nil }

// Probe reads the streams of a file on the main server with FFmpeg. It returns
// media.ErrNoFFmpeg when that is not installed.
func (s *Service) Probe(ctx context.Context, full string) (media.Probe, error) {
	if s.media == nil {
		return media.Probe{}, media.ErrNoFFmpeg
	}
	return s.media.Probe(ctx, full, filepath.Base(full))
}

// all lists the files that make up f.
func (f File) all() []string {
	if len(f.Parts) == 0 {
		return []string{f.Rel}
	}
	out := make([]string, len(f.Parts))
	for i, p := range f.Parts {
		out[i] = p.Rel
	}
	return out
}

func (f File) full(rel string) string { return filepath.Join(f.Root, filepath.FromSlash(rel)) }

// setParts makes f a set of these files.
func (f *File) setParts(parts []Part) {
	slices.SortFunc(parts, func(a, b Part) int { return strings.Compare(a.Rel, b.Rel) })
	f.Parts, f.Rel, f.Size = parts, parts[0].Rel, 0
	for _, p := range parts {
		f.Size += p.Size
	}
}

// common is the deepest folder that holds all of these files.
func common(rels []string) string {
	dir := path.Dir(rels[0])
	for _, r := range rels {
		for dir != "." && !strings.HasPrefix(r, dir+"/") {
			dir = path.Dir(dir)
		}
	}
	return dir
}

var discRE = regexp.MustCompile(`(?i)^(?:cd|disc|disk|part)[ _.-]*\d+\b`)

// setFolder is the folder of the set a file belongs to: its own folder, or the
// one above when that is only one disc of it.
func setFolder(rel string) string {
	dir := path.Dir(rel)
	if discRE.MatchString(path.Base(dir)) {
		return path.Dir(dir)
	}
	return dir
}

// leftovers lists the pictures and notes in the folders of a set, when no other
// media is there.
func leftovers(k Kind, files []string) []string {
	dirs := map[string]bool{}
	mine := map[string]bool{}
	for _, f := range files {
		dirs[filepath.Dir(f)], mine[f] = true, true
	}
	var out []string
	for d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		var here []string
		for _, e := range entries {
			full, ext := filepath.Join(d, e.Name()), strings.ToLower(filepath.Ext(e.Name()))
			switch {
			case mine[full] || !e.Type().IsRegular():
			case slices.Contains(k.Extensions, ext):
				here = nil
				goto next
			case slices.Contains(setExtras, ext):
				here = append(here, full)
			}
		}
	next:
		out = append(out, here...)
	}
	return out
}

var setExtras = []string{".jpg", ".jpeg", ".png", ".webp", ".cue", ".log", ".nfo", ".txt", ".m3u", ".m3u8", ".pdf", ".lrc", ".opf"}

// Item is a library item that may stand for a unit.
type Item struct {
	Type   string // movie, episode, track, book and so on
	Title  string
	Year   int
	Season int
	Number int
	Parent string // the title of the album or season above it, if any
	Top    string // the title at the top: the show, artist or the item itself
	By     string // its author or artist, when Kind.By knows
	// IDs and ParentIDs are the ids of the item and of the one above it, by
	// source, such as musicbrainz.
	IDs        map[string]string
	ParentIDs  map[string]string
	ParentYear int
	Named      bool   // it was matched by name, not by an id or folder
	Extra      string // the item's own extra fields, as JSON
}

func nameWords(s string) []string {
	return strings.FieldsFunc(release.Key(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, s)), func(r rune) bool { return r == ' ' })
}

// samePerson compares names, whatever the order: Herbert, Frank is Frank
// Herbert, and J.R.R. Tolkien is J R R Tolkien. One may name more people.
func samePerson(a, b string) bool {
	x, y := nameWords(a), nameWords(b)
	if len(x) == 0 || len(y) == 0 {
		return false
	}
	if len(x) > len(y) {
		x, y = y, x
	}
	return !slices.ContainsFunc(x, func(w string) bool { return !slices.Contains(y, w) })
}

// ownedByName finds the title that an item belongs to when neither an id nor a
// folder tells: by its name, and its author or artist.
func ownedByName(titles []Title, units map[int64][]Unit, it Item) (int64, bool) {
	keys := []string{}
	for _, n := range []string{it.Title, it.Parent, it.Top} {
		if k := release.Key(n); k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	found, sure := int64(0), false
	for _, t := range titles {
		by := t.By
		if by == "" {
			by = t.Title // the title is the author or artist
		}
		person := it.By
		if person == "" && it.Top != it.Title {
			person = it.Top
		}
		known := person != ""
		if known && !samePerson(person, by) {
			continue
		}
		if !known && t.By != "" && t.Year > 0 && it.Year > 0 && abs(t.Year-it.Year) > 1 {
			continue
		}
		ok := false
		if t.By != "" {
			ok = slices.ContainsFunc(append([]string{t.Title, t.Original}, t.Aliases...), func(n string) bool { return n != "" && slices.Contains(keys, release.Key(n)) })
		} else {
			ok = slices.ContainsFunc(units[t.ID], func(u Unit) bool { return u.Title != "" && slices.Contains(keys, release.Key(u.Title)) })
		}
		if !ok {
			continue
		}
		if found != 0 && known == sure { // two could be it
			return 0, false
		}
		if found == 0 || known {
			found, sure = t.ID, known
		}
	}
	return found, found != 0
}

// adoptedFiles is a common table of the library files that are in use here.
const adoptedFiles = `taken AS MATERIALIZED (
	SELECT a.node_id, a.root, a.rel FROM arr_files a WHERE EXISTS (SELECT 1 FROM arr_units u WHERE u.file_id = a.id)
	UNION SELECT a.node_id, a.root, json_extract(p.value, '$.rel') FROM arr_files a, json_each(a.parts) p WHERE EXISTS (SELECT 1 FROM arr_units u WHERE u.file_id = a.id))`

// candidate is a library file that nothing uses yet.
type candidate struct {
	title, node, item, parent, size int64
	root, rel, probe                string
	Item
}

// itemIDs returns the ids of a library item at other places.
func (s *Service) itemIDs(ctx context.Context, item int64) (map[string]string, error) {
	out := map[string]string{}
	if item == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT source, value FROM item_external_ids WHERE item_id = ?`, item)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var source, value string
		if err := rows.Scan(&source, &value); err != nil {
			return nil, err
		}
		out[source] = value
	}
	return out, rows.Err()
}

// byName finds candidates for kinds that match by name.
func (s *Service) byName(ctx context.Context, k Kind, lib, only int64, skip func(candidate) bool) ([]candidate, error) {
	rows, err := s.db.QueryContext(ctx, `WITH `+adoptedFiles+`
		SELECT c.node_id, c.root, c.rel, c.size, c.probe, i.id, i.type, i.title, i.year, coalesce(i.season, 0), coalesce(i.number, 0), coalesce(p.title, ''), coalesce(p.year, 0), coalesce(p.id, 0), coalesce(g.title, p.title, i.title)
		FROM files c JOIN item_files x ON x.file_id = c.id JOIN items i ON i.id = x.item_id LEFT JOIN items p ON p.id = i.parent_id LEFT JOIN items g ON g.id = p.parent_id
		WHERE c.library_id = ? AND c.missing_at IS NULL AND NOT EXISTS (SELECT 1 FROM taken a WHERE a.node_id = c.node_id AND a.root = c.root AND a.rel = c.rel) ORDER BY c.rel`, lib)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.node, &c.root, &c.rel, &c.size, &c.probe, &c.item, &c.Type, &c.Item.Title, &c.Year, &c.Season, &c.Number, &c.Parent, &c.ParentYear, &c.parent, &c.Top); err != nil {
			return nil, err
		}
		if !skip(c) {
			all = append(all, c)
		}
	}
	if err := rows.Err(); err != nil || len(all) == 0 {
		return nil, err
	}
	rows.Close()
	titles, err := s.titles(ctx, everyone, `t.library_id = ?`, lib)
	if err != nil {
		return nil, err
	}
	units := map[int64][]Unit{}
	for _, t := range titles {
		if units[t.ID], err = s.unitsBare(ctx, s.db, t.ID); err != nil {
			return nil, err
		}
	}
	people := map[int64]string{}
	var out []candidate
	for _, c := range all {
		if k.By != nil {
			by, ok := people[c.item]
			if !ok {
				if by, err = k.By(ctx, s.db, c.item); err != nil {
					return nil, err
				}
				people[c.item] = by
			}
			c.By = by
		}
		c.Named = true
		if id, ok := ownedByName(titles, units, c.Item); ok && (only == 0 || id == only) {
			c.title = id
			out = append(out, c)
		}
	}
	return out, nil
}

// By asks a kind who made a library item.
type By func(ctx context.Context, q db.Querier, item int64) (string, error)
