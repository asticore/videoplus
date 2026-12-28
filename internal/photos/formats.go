package photos

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	pictureExts = []string{".jpg", ".jpeg", ".jpe", ".png", ".gif", ".webp", ".heic", ".heif", ".hif", ".avif", ".tif", ".tiff", ".bmp"}
	rawExts     = []string{".dng", ".cr2", ".cr3", ".nef", ".nrw", ".arw", ".srf", ".sr2", ".raf", ".orf", ".rw2", ".pef", ".srw", ".3fr", ".erf", ".kdc", ".dcr", ".rwl", ".iiq", ".fff"}
	videoExts   = []string{".mp4", ".mov", ".m4v", ".avi", ".mkv", ".webm", ".3gp", ".mpg", ".mpeg", ".mts", ".m2ts", ".wmv"}
	allExts     = slices.Concat(pictureExts, rawExts, videoExts)
)

func ext(name string) string { return strings.ToLower(path.Ext(name)) }
func stem(name string) string {
	base := path.Base(name)
	return strings.TrimSuffix(base, path.Ext(base))
}
func isVideo(name string) bool { return slices.Contains(videoExts, ext(name)) }
func isRaw(name string) bool   { return slices.Contains(rawExts, ext(name)) }

// read collects the details of a photo or video. What it cannot find stays
// empty, because a photo without details is still worth showing.
func read(r bytesAt, name string) (details, error) {
	d := details{Orientation: 1}
	head, err := r.read(0, min(16, r.length()), 16)
	if err != nil || len(head) < 12 {
		return d, errDamaged
	}
	switch {
	case bytes.HasPrefix(head, []byte{0xff, 0xd8}):
		err = d.readJPEG(r)
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		err = d.readPNG(r)
	case string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		err = d.readWebP(r)
	case string(head[4:8]) == "ftyp" && string(head[8:11]) == "crx":
		err = d.readCR3(r)
	case string(head[4:8]) == "ftyp" && !isVideo(name):
		err = d.readHEIF(r)
	case isVideo(name) && slices.Contains([]string{"ftyp", "moov", "mdat", "wide", "free", "skip"}, string(head[4:8])):
		err = d.readMovie(r)
	case bytes.HasPrefix(head, []byte("FUJIFILMCCD-RAW")):
		if jpg, e := fujiPreview(r); e != nil {
			err = e
		} else {
			err = d.readJPEG(jpg)
			d.Width, d.Height = 0, 0
		}
	case string(head[:2]) == "II" || string(head[:2]) == "MM":
		if err = d.readExif(r); err == nil && ext(name) == ".rw2" && d.Taken.IsZero() {
			if jpg, e := rawPreview(r, name); e == nil {
				_ = d.readJPEG(jpg)
			}
		}
	}
	return d, err
}

func (d *details) readJPEG(r bytesAt) error {
	for off := int64(2); ; {
		h, err := r.read(off, 4, 4)
		if err != nil {
			return err
		}
		if h[0] != 0xff {
			return errDamaged
		}
		if h[1] == 0xff { // filler
			off++
			continue
		}
		kind, n := h[1], int64(binary.BigEndian.Uint16(h[2:]))
		body := off + 4
		switch {
		case kind == 0xda || kind == 0xd9:
			return nil // the picture itself starts here
		case kind == 0xd8 || kind == 0x01 || kind >= 0xd0 && kind <= 0xd7:
			off += 2
			continue
		case n < 2:
			return errDamaged
		case kind == 0xe1:
			raw, err := r.read(body, n-2, 1<<16)
			if err != nil {
				return err
			}
			if tail, ok := bytes.CutPrefix(raw, []byte("Exif\x00")); ok && len(tail) > 1 {
				_ = d.readExif(memory(tail[1:])) // damaged details do not spoil the photo
			} else if tail, ok := bytes.CutPrefix(raw, []byte("http://ns.adobe.com/xap/1.0/\x00")); ok {
				d.readXMP(tail, r.length())
			}
		case kind >= 0xc0 && kind <= 0xcf && kind != 0xc4 && kind != 0xc8 && kind != 0xcc:
			size, err := r.read(body, 5, 5)
			if err != nil {
				return err
			}
			d.Height, d.Width = int(binary.BigEndian.Uint16(size[1:])), int(binary.BigEndian.Uint16(size[3:]))
		}
		off += 2 + n
	}
}

var (
	microVideo  = regexp.MustCompile(`MicroVideoOffset(?:="|>)(\d+)`)
	motionPhoto = regexp.MustCompile(`(?s)Item:Semantic="MotionPhoto"[^>]*?Item:Length="(\d+)"|Item:Length="(\d+)"[^>]*?Item:Semantic="MotionPhoto"`)
	xmpDate     = regexp.MustCompile(`(?:DateTimeOriginal|DateCreated|CreateDate)(?:="|>)(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)`)
)

// readXMP finds the video that Android phones append to a motion photo.
func (d *details) readXMP(raw []byte, size int64) {
	for _, re := range []*regexp.Regexp{motionPhoto, microVideo} {
		for _, g := range re.FindAllSubmatch(raw, 1) {
			for _, v := range g[1:] {
				if n, err := strconv.ParseInt(string(v), 10, 64); err == nil && n > 0 && n < size {
					d.MotionAt = size - n
				}
			}
		}
	}
	if m := xmpDate.FindSubmatch(raw); m != nil && d.Taken.IsZero() {
		if t, ok := exifTime(string(m[1])); ok {
			d.Taken = t
		}
	}
}

func (d *details) readPNG(r bytesAt) error {
	for off := int64(8); ; {
		h, err := r.read(off, 8, 8)
		if err != nil {
			return err
		}
		n, kind := int64(binary.BigEndian.Uint32(h)), string(h[4:])
		switch kind {
		case "IHDR":
			b, err := r.read(off+8, 8, 8)
			if err != nil {
				return err
			}
			d.Width, d.Height = int(binary.BigEndian.Uint32(b)), int(binary.BigEndian.Uint32(b[4:]))
		case "eXIf":
			_ = d.readExif(window{r, off + 8, n})
		case "IEND":
			return nil
		}
		off += 12 + n
	}
}

func (d *details) readWebP(r bytesAt) error {
	for off := int64(12); off+8 <= r.length(); {
		h, err := r.read(off, 8, 8)
		if err != nil {
			return err
		}
		n := int64(binary.LittleEndian.Uint32(h[4:]))
		if string(h[:4]) == "EXIF" {
			w := window{r, off + 8, n}
			if p, err := w.read(0, 6, 6); err == nil && string(p) == "Exif\x00\x00" {
				w = window{r, off + 14, n - 6}
			}
			_ = d.readExif(w)
		}
		off += 8 + n + n%2
	}
	return nil
}

// readMovie reads the date and place from an MP4 or MOV file. The rest comes
// from ffprobe.
func (d *details) readMovie(r bytesAt) error {
	top, err := boxes(r, 0, r.length())
	moov, ok := find(top, "moov")
	if !ok {
		return err
	}
	list, err := boxes(r, moov.start, moov.end)
	if err != nil {
		return err
	}
	if b, ok := find(list, "mvhd"); ok {
		if raw, err := r.read(b.start, 12, 12); err == nil {
			sec := int64(binary.BigEndian.Uint32(raw[4:]))
			if raw[0] == 1 {
				sec = int64(binary.BigEndian.Uint64(raw[4:]))
			}
			// This one is in UTC, so it is shown on the server's clock.
			t := time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(sec) * time.Second)
			if sec > 0 && sec < 1<<33 && t.Year() > 1990 && plausible(t) {
				d.Taken = wall(t.Local())
			}
		}
	}
	if b, ok := find(list, "udta"); ok {
		inside, _ := boxes(r, b.start, b.end)
		if c, ok := find(inside, "\xa9xyz"); ok {
			if raw, err := r.read(c.start, c.end-c.start, 1<<10); err == nil && len(raw) > 4 {
				d.isoPlace(string(raw[4:]))
			}
		}
	}
	if b, ok := find(list, "meta"); ok {
		d.readKeys(r, b)
	}
	return nil
}

// readKeys reads the metadata list that iPhones write.
func (d *details) readKeys(r bytesAt, meta box) {
	list, _ := boxes(r, meta.start, meta.end)
	keys, ok1 := find(list, "keys")
	ilst, ok2 := find(list, "ilst")
	if !ok1 || !ok2 {
		return
	}
	names, _ := boxes(r, keys.start+8, keys.end)
	values, _ := boxes(r, ilst.start, ilst.end)
	for _, v := range values {
		n := int(binary.BigEndian.Uint32([]byte(v.kind)))
		if n < 1 || n > len(names) {
			continue
		}
		key, err := r.read(names[n-1].start, names[n-1].end-names[n-1].start, 1<<10)
		if err != nil {
			continue
		}
		inside, _ := boxes(r, v.start, v.end)
		data, ok := find(inside, "data")
		if !ok || data.end-data.start < 8 {
			continue
		}
		raw, err := r.read(data.start+8, data.end-data.start-8, 1<<12)
		if err != nil {
			continue
		}
		switch strings.TrimPrefix(string(key), "com.apple.quicktime.") {
		case "creationdate":
			for _, f := range []string{"2006-01-02T15:04:05-0700", time.RFC3339} {
				if t, err := time.Parse(f, string(raw)); err == nil && plausible(t) {
					d.Taken = wall(t)
				}
			}
		case "location.ISO6709":
			d.isoPlace(string(raw))
		case "make":
			d.Make = string(raw)
		case "model":
			d.Model = string(raw)
		}
	}
}

var iso6709 = regexp.MustCompile(`^([+-]\d+(?:\.\d+)?)([+-]\d+(?:\.\d+)?)`)

func (d *details) isoPlace(s string) {
	if m := iso6709.FindStringSubmatch(s); m != nil {
		lat, _ := strconv.ParseFloat(m[1], 64)
		lon, _ := strconv.ParseFloat(m[2], 64)
		d.place(lat, lon)
	}
}

// wall keeps the hands of the clock and drops the time zone.
func wall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}

// readCR3 reads Canon's newest raw format, which keeps its details in four
// small TIFF files.
func (d *details) readCR3(r bytesAt) error {
	parts, err := canonBoxes(r)
	if err != nil {
		return err
	}
	for i, fn := range []func(map[uint16]entry){d.readMain, d.readCamera, nil, d.readGPS} {
		b, ok := find(parts, fmt.Sprintf("CMT%d", i+1))
		if fn == nil || !ok {
			continue
		}
		t, err := openTIFF(window{r, b.start, b.end - b.start})
		if err != nil {
			continue
		}
		if m, _, err := t.dir(t.first); err == nil {
			fn(m)
		}
	}
	return nil
}

func canonBoxes(r bytesAt) ([]box, error) {
	top, err := boxes(r, 0, r.length())
	moov, ok := find(top, "moov")
	if !ok {
		return nil, max2(err, errDamaged)
	}
	list, err := boxes(r, moov.start, moov.end)
	if err != nil {
		return nil, err
	}
	u, ok := find(list, "uuid")
	if !ok || u.end-u.start < 16 {
		return nil, errDamaged
	}
	return boxes(r, u.start+16, u.end)
}

func max2(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func fujiPreview(r bytesAt) (bytesAt, error) {
	h, err := r.read(84, 8, 8)
	if err != nil {
		return nil, err
	}
	w := window{r, int64(binary.BigEndian.Uint32(h)), int64(binary.BigEndian.Uint32(h[4:]))}
	if b, err := w.read(0, 2, 2); err != nil || b[0] != 0xff || b[1] != 0xd8 {
		return nil, errDamaged
	}
	return w, nil
}

// rawPreview finds the largest JPEG inside a raw file. Every camera saves one,
// and it looks the way the photographer saw it on the camera's screen.
func rawPreview(r bytesAt, name string) (jpg bytesAt, err error) {
	head, err := r.read(0, 16, 16)
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(head, []byte("FUJIFILMCCD-RAW")) {
		return fujiPreview(r)
	}
	if string(head[4:8]) == "ftyp" {
		return canonPreview(r)
	}
	t, err := openTIFF(r)
	if err != nil {
		return nil, err
	}
	var best window
	try := func(off, n float64) {
		w := window{r, int64(off), int64(n)}
		if w.len <= best.len {
			return
		}
		// Lossless JPEG is the raw picture itself, which is of no use here.
		var d details
		if b, err := w.read(0, 3, 3); err != nil || b[0] != 0xff || b[1] != 0xd8 || b[2] != 0xff || d.readJPEG(w) != nil || d.Width < 300 || lossless(w) {
			return
		}
		best = w
	}
	seen := map[int64]bool{}
	var walk func(off int64, depth int)
	walk = func(off int64, depth int) {
		for off > 0 && !seen[off] && len(seen) < 50 && depth < 4 {
			seen[off] = true
			m, next, err := t.dir(off)
			if err != nil {
				return
			}
			try(m[0x201].number(), m[0x202].number())
			if e := m[0x2e]; ext(name) == ".rw2" && e.count > 4 {
				try(float64(t.order.Uint32(e.value)), float64(e.count))
			}
			if c := m[0x103].number(); c == 6 || c == 7 {
				if a, n := m[0x111].numbers(), m[0x117].numbers(); len(a) == 1 && len(n) == 1 {
					try(a[0], n[0])
				}
			}
			for _, tag := range []uint16{0x14a, 0x8769} {
				for _, sub := range m[tag].numbers() {
					walk(int64(sub), depth+1)
				}
			}
			off = next
		}
	}
	walk(t.first, 0)
	if best.len == 0 {
		return nil, errDamaged
	}
	return best, nil
}

func lossless(r bytesAt) bool {
	for off := int64(2); ; {
		h, err := r.read(off, 4, 4)
		if err != nil || h[0] != 0xff {
			return true
		}
		if h[1] == 0xc3 {
			return true
		}
		if h[1] >= 0xc0 && h[1] <= 0xc2 || h[1] == 0xda {
			return false
		}
		off += 2 + int64(binary.BigEndian.Uint16(h[2:]))
	}
}

// canonPreview returns the first track of a CR3 file, a full-size JPEG.
func canonPreview(r bytesAt) (bytesAt, error) {
	top, err := boxes(r, 0, r.length())
	moov, ok := find(top, "moov")
	if !ok {
		return nil, max2(err, errDamaged)
	}
	at := moov
	for _, kind := range []string{"trak", "mdia", "minf", "stbl"} {
		list, err := boxes(r, at.start, at.end)
		if at, ok = find(list, kind); !ok {
			return nil, max2(err, errDamaged)
		}
	}
	list, _ := boxes(r, at.start, at.end)
	stsz, ok1 := find(list, "stsz")
	co64, ok2 := find(list, "co64")
	if !ok1 || !ok2 {
		return nil, errDamaged
	}
	a, err1 := r.read(stsz.start, 16, 16)
	b, err2 := r.read(co64.start, 16, 16)
	if err := max2(err1, err2); err != nil {
		return nil, err
	}
	n := int64(binary.BigEndian.Uint32(a[4:]))
	if n == 0 {
		n = int64(binary.BigEndian.Uint32(a[12:]))
	}
	w := window{r, int64(binary.BigEndian.Uint64(b[8:])), n}
	if h, err := w.read(0, 2, 2); err != nil || h[0] != 0xff || h[1] != 0xd8 {
		return nil, errDamaged
	}
	return w, nil
}

var nameDate = regexp.MustCompile(`(?:^|\D)((?:19|20)\d\d)[-_. ]?(0[1-9]|1[0-2])[-_. ]?(0[1-9]|[12]\d|3[01])(?:[-_. T]*(?:at )?([01]\d|2[0-3])[-_.:h ]?([0-5]\d)(?:[-_.:m ]?([0-5]\d))?)?`)

// dateInName understands names such as IMG_20240131_142530.jpg and
// IMG-20240131-WA0007.jpg, which is all that some apps leave behind.
func dateInName(name string) (time.Time, bool) {
	m := nameDate.FindStringSubmatch(stem(name))
	if m == nil {
		return time.Time{}, false
	}
	n := make([]int, 7)
	for i := 1; i < 7; i++ {
		n[i], _ = strconv.Atoi(m[i])
	}
	if m[4] == "" {
		n[4] = 12 // the middle of the day keeps it on that day
	}
	t := time.Date(n[1], time.Month(n[2]), n[3], n[4], n[5], n[6], 0, time.UTC)
	return t, t.Day() == n[3] && plausible(t)
}

func distance(lat1, lon1, lat2, lon2 float64) float64 {
	const rad = math.Pi / 180
	a := math.Pow(math.Sin((lat2-lat1)*rad/2), 2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Pow(math.Sin((lon2-lon1)*rad/2), 2)
	return 12742 * math.Asin(math.Min(1, math.Sqrt(a)))
}
