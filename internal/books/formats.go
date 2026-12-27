package books

import (
	"archive/zip"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/nwaples/rardecode/v2"

	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
)

// Limits against archives made to fill memory or disk.
const (
	maxEntry = 64 << 20
	maxBook  = 4 << 30
	maxPages = 5000
)

var imageTypes = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif",
}

// readerAt lets the zip reader work on a file that may be on another computer.
type readerAt struct {
	mu sync.Mutex
	r  io.ReadSeeker
}

func (a *readerAt) ReadAt(p []byte, off int64) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.r.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := io.ReadFull(a.r, p)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = io.EOF
	}
	return n, err
}

type archive struct {
	*zip.Reader
	io.Closer
}

func (s *service) openZip(ctx context.Context, l nodes.Location) (archive, error) {
	f, info, err := s.nodes.Open(ctx, l)
	if err != nil {
		return archive{}, err
	}
	z, err := zip.NewReader(&readerAt{r: f}, info.Size)
	if err != nil {
		f.Close()
		return archive{}, fmt.Errorf("not a readable zip file: %w", err)
	}
	return archive{z, f}, nil
}

func (a archive) entry(name string) *zip.File {
	for _, f := range a.File {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func (a archive) read(name string) ([]byte, error) {
	f := a.entry(name)
	if f == nil {
		return nil, fmt.Errorf("%s is missing", name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, maxEntry+1))
	if len(raw) > maxEntry {
		return nil, fmt.Errorf("%s is too large", name)
	}
	return raw, err
}

// pageNames returns the pictures of a comic in reading order.
func pageNames(names []string) []string {
	names = slices.DeleteFunc(names, func(n string) bool {
		base := path.Base(n)
		return imageTypes[strings.ToLower(path.Ext(n))] == "" || strings.HasPrefix(base, ".") || strings.HasPrefix(n, "__MACOSX/")
	})
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(naturalKey(a), naturalKey(b)) })
	return names[:min(len(names), maxPages)]
}

// naturalKey puts page 2 before page 10.
func naturalKey(name string) string {
	var b strings.Builder
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		digits := ""
		flush := func() {
			if digits != "" {
				b.WriteString(strings.Repeat("0", max(0, 12-len(digits))) + digits)
				digits = ""
			}
		}
		for _, r := range part {
			if r >= '0' && r <= '9' {
				digits += string(r)
				continue
			}
			flush()
			b.WriteRune(r)
		}
		flush()
		b.WriteByte('/')
	}
	return b.String()
}

func zipNames(a archive) []string {
	names := make([]string, 0, len(a.File))
	for _, f := range a.File {
		if !f.FileInfo().IsDir() {
			names = append(names, f.Name)
		}
	}
	return names
}

// unpacked writes the pages of a CBR to disk once, because a RAR file cannot be
// read from the middle. It returns the folder; files are named 0.jpg, 1.png...
func (s *service) unpacked(ctx context.Context, f library.MediaFile) (string, error) {
	s.unpack.Lock()
	defer s.unpack.Unlock()
	dir := filepath.Join(s.pages, fmt.Sprintf("%d-%d", f.ID, f.Size))
	if _, err := os.Stat(dir); err == nil {
		return dir, nil
	}
	body, _, err := s.nodes.Open(ctx, *f.Location)
	if err != nil {
		return "", err
	}
	defer body.Close()
	if err := os.MkdirAll(s.pages, 0o755); err != nil {
		return "", err
	}
	s.prune(10)
	tmp, err := os.MkdirTemp(s.pages, "unpack-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	// Many .cbr files are really zip files with the wrong name.
	magic := make([]byte, 2)
	if _, err := io.ReadFull(body, magic); err != nil {
		return "", err
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	var names []string
	var total int64
	save := func(name string, r io.Reader) error {
		if len(pageNames([]string{name})) == 0 || len(names) >= maxPages {
			return nil
		}
		out, err := os.Create(filepath.Join(tmp, fmt.Sprintf("raw-%d", len(names))))
		if err != nil {
			return err
		}
		n, err := io.Copy(out, io.LimitReader(r, maxEntry+1))
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
		if total += n; n > maxEntry || total > maxBook {
			return errors.New("this comic is too large to unpack")
		}
		names = append(names, name)
		return ctx.Err()
	}
	if string(magic) == "PK" {
		a, err := s.openZip(ctx, *f.Location)
		if err != nil {
			return "", err
		}
		defer a.Close()
		for _, e := range a.File {
			r, err := e.Open()
			if err != nil {
				return "", err
			}
			err = save(e.Name, r)
			r.Close()
			if err != nil {
				return "", err
			}
		}
	} else {
		rr, err := rardecode.NewReader(body)
		if err != nil {
			return "", err
		}
		for {
			h, err := rr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return "", err
			}
			if !h.IsDir {
				if err := save(h.Name, rr); err != nil {
					return "", err
				}
			}
		}
	}
	// Names inside the archive never become paths: pages are numbered in order.
	for i, name := range pageNames(slices.Clone(names)) {
		from := filepath.Join(tmp, fmt.Sprintf("raw-%d", slices.Index(names, name)))
		if err := os.Rename(from, filepath.Join(tmp, strconv.Itoa(i)+strings.ToLower(path.Ext(name)))); err != nil {
			return "", err
		}
	}
	return dir, os.Rename(tmp, dir)
}

// prune keeps the most recently unpacked comics.
func (s *service) prune(keep int) {
	entries, err := os.ReadDir(s.pages)
	if err != nil {
		return
	}
	age := func(e os.DirEntry) int64 {
		info, err := e.Info()
		if err != nil {
			return 0
		}
		return info.ModTime().UnixNano()
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return int(age(b) - age(a)) })
	for i := keep; i < len(entries); i++ {
		os.RemoveAll(filepath.Join(s.pages, entries[i].Name()))
	}
}

func unpackedPages(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "raw-") {
			out = append(out, e.Name())
		}
	}
	return pageNames(out), nil
}

// Chapter is one part of an EPUB, in reading order.
type Chapter struct {
	Path string `json:"path"` // inside the book
	Size int64  `json:"size"`
}

type epub struct {
	Title, Author, Series string
	Number                float64
	RTL                   bool
	Cover                 string // inside the book
	Chapters              []Chapter
}

func readEPUB(a archive) (epub, error) {
	var out epub
	raw, err := a.read("META-INF/container.xml")
	if err != nil {
		return out, err
	}
	var container struct {
		Roots []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := xml.Unmarshal(raw, &container); err != nil || len(container.Roots) == 0 {
		return out, errors.New("the book does not say where its contents are")
	}
	opf := container.Roots[0].Path
	if raw, err = a.read(opf); err != nil {
		return out, err
	}
	var pkg struct {
		Title   []string `xml:"metadata>title"`
		Creator []string `xml:"metadata>creator"`
		Meta    []struct {
			Name     string `xml:"name,attr"`
			Content  string `xml:"content,attr"`
			Property string `xml:"property,attr"`
			Value    string `xml:",chardata"`
		} `xml:"metadata>meta"`
		Items []struct {
			ID         string `xml:"id,attr"`
			Href       string `xml:"href,attr"`
			Type       string `xml:"media-type,attr"`
			Properties string `xml:"properties,attr"`
		} `xml:"manifest>item"`
		Spine struct {
			Direction string `xml:"page-progression-direction,attr"`
			Refs      []struct {
				ID string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(raw, &pkg); err != nil {
		return out, fmt.Errorf("the book's contents list is damaged: %w", err)
	}
	full := func(href string) string {
		if p, err := url.PathUnescape(href); err == nil {
			href = p
		}
		return path.Join(path.Dir(opf), href)
	}
	if len(pkg.Title) > 0 {
		out.Title = strings.TrimSpace(pkg.Title[0])
	}
	if len(pkg.Creator) > 0 {
		out.Author = strings.TrimSpace(pkg.Creator[0])
	}
	out.RTL = pkg.Spine.Direction == "rtl"
	coverID := ""
	for _, m := range pkg.Meta {
		switch {
		case m.Name == "cover":
			coverID = m.Content
		case m.Name == "calibre:series":
			out.Series = m.Content
		case m.Name == "calibre:series_index":
			out.Number, _ = strconv.ParseFloat(m.Content, 64)
		case m.Property == "belongs-to-collection" && out.Series == "":
			out.Series = strings.TrimSpace(m.Value)
		case m.Property == "group-position" && out.Number == 0:
			out.Number, _ = strconv.ParseFloat(strings.TrimSpace(m.Value), 64)
		}
	}
	paths := map[string]string{}
	for _, i := range pkg.Items {
		paths[i.ID] = full(i.Href)
		if strings.HasPrefix(i.Type, "image/") && (i.ID == coverID || slices.Contains(strings.Fields(i.Properties), "cover-image")) {
			out.Cover = full(i.Href)
		}
	}
	for _, r := range pkg.Spine.Refs {
		if f := a.entry(paths[r.ID]); f != nil {
			out.Chapters = append(out.Chapters, Chapter{f.Name, int64(f.UncompressedSize64)})
		}
	}
	if len(out.Chapters) == 0 {
		return out, errors.New("the book has no chapters")
	}
	return out, nil
}

type comicInfo struct {
	Title, Series, Writer, Manga string
	Number                       string
}

// koHash is how KOReader names a file by default: a hash of samples of it.
func koHash(r io.ReadSeeker) (string, error) {
	sum := md5.New()
	buf := make([]byte, 1024)
	for i := -1; i <= 10; i++ {
		var at int64
		if i >= 0 {
			at = 1024 << (2 * i)
		}
		if _, err := r.Seek(at, io.SeekStart); err != nil {
			return "", err
		}
		n, err := io.ReadFull(r, buf)
		if n == 0 {
			break
		}
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return "", err
		}
		sum.Write(buf[:n])
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
