package photos

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"time"
)

// Exif is what the camera wrote down.
type Exif struct {
	Make     string  `json:"make,omitempty"`
	Model    string  `json:"model,omitempty"`
	Lens     string  `json:"lens,omitempty"`
	Exposure string  `json:"exposure,omitempty"` // 1/250
	Aperture float64 `json:"aperture,omitempty"`
	ISO      int     `json:"iso,omitempty"`
	Focal    float64 `json:"focal,omitempty"` // millimetres
}

// Camera is the make and model without saying the make twice.
func (e Exif) Camera() string {
	if e.Model == "" || e.Make == "" || strings.HasPrefix(strings.ToLower(e.Model), strings.ToLower(strings.Fields(e.Make)[0])) {
		return strings.TrimSpace(e.Model)
	}
	return e.Make + " " + e.Model
}

// details is everything read from a photo or video file.
type details struct {
	Exif
	Taken       time.Time // on the camera's clock, in UTC
	Lat, Lon    *float64
	Orientation int // 1 to 8, as in EXIF
	Width       int
	Height      int
	MotionAt    int64 // where the video in an Android motion photo starts
}

func (d *details) place(lat, lon float64) {
	if math.IsNaN(lat) || math.IsNaN(lon) || math.Abs(lat) > 90 || math.Abs(lon) > 180 || (lat == 0 && lon == 0) {
		return // 0, 0 is in the sea and means that the camera had no signal
	}
	d.Lat, d.Lon = &lat, &lon
}

// tiff reads the format used inside EXIF and by most raw files.
type tiff struct {
	r     bytesAt
	order binary.ByteOrder
	first int64
}

func openTIFF(r bytesAt) (*tiff, error) {
	h, err := r.read(0, 8, 8)
	if err != nil {
		return nil, err
	}
	t := &tiff{r: r}
	switch string(h[:2]) {
	case "II":
		t.order = binary.LittleEndian
	case "MM":
		t.order = binary.BigEndian
	default:
		return nil, errDamaged
	}
	switch t.order.Uint16(h[2:]) {
	case 42, 0x55, 0x4f52, 0x5352: // the last three are Panasonic and Olympus raw
	default:
		return nil, errDamaged
	}
	t.first = int64(t.order.Uint32(h[4:]))
	return t, nil
}

type entry struct {
	kind  uint16
	count int64
	value []byte // the four bytes in the entry
	t     *tiff
}

var sizes = map[uint16]int64{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8, 13: 4}

// dir reads one directory and returns where the next one is.
func (t *tiff) dir(off int64) (map[uint16]entry, int64, error) {
	h, err := t.r.read(off, 2, 2)
	if err != nil {
		return nil, 0, err
	}
	n := int64(t.order.Uint16(h))
	raw, err := t.r.read(off+2, n*12, 1<<20)
	if err != nil {
		return nil, 0, err
	}
	out := map[uint16]entry{}
	for ; len(raw) >= 12; raw = raw[12:] {
		out[t.order.Uint16(raw)] = entry{t.order.Uint16(raw[2:]), int64(t.order.Uint32(raw[4:])), raw[8:12], t}
	}
	next := int64(0)
	if raw, err := t.r.read(off+2+n*12, 4, 4); err == nil {
		next = int64(t.order.Uint32(raw))
	}
	return out, next, nil
}

func (e entry) bytes() []byte {
	n := sizes[e.kind] * e.count
	if n <= 0 || e.t == nil {
		return nil
	}
	if n <= 4 {
		return e.value[:n]
	}
	b, err := e.t.r.read(int64(e.t.order.Uint32(e.value)), n, 1<<20)
	if err != nil {
		return nil
	}
	return b
}

func (e entry) text() string {
	b, _, _ := bytes.Cut(e.bytes(), []byte{0})
	return strings.TrimSpace(strings.ToValidUTF8(string(b), ""))
}

func (e entry) numbers() []float64 {
	b, size := e.bytes(), int(sizes[e.kind])
	var out []float64
	for ; size > 0 && len(b) >= size; b = b[size:] {
		var v float64
		switch e.kind {
		case 1, 7:
			v = float64(b[0])
		case 3:
			v = float64(e.t.order.Uint16(b))
		case 4, 13:
			v = float64(e.t.order.Uint32(b))
		case 5:
			v = float64(e.t.order.Uint32(b)) / float64(e.t.order.Uint32(b[4:]))
		case 9:
			v = float64(int32(e.t.order.Uint32(b)))
		case 10:
			v = float64(int32(e.t.order.Uint32(b))) / float64(int32(e.t.order.Uint32(b[4:])))
		default:
			return nil
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			v = 0
		}
		out = append(out, v)
	}
	return out
}

func (e entry) number() float64 {
	if n := e.numbers(); len(n) > 0 {
		return n[0]
	}
	return 0
}

// readExif fills d from the first directory and those it points to.
func (d *details) readExif(r bytesAt) error {
	t, err := openTIFF(r)
	if err != nil {
		return err
	}
	main, _, err := t.dir(t.first)
	if err != nil {
		return err
	}
	d.readMain(main)
	if e, ok := main[0x8769]; ok {
		if sub, _, err := t.dir(int64(e.number())); err == nil {
			d.readCamera(sub)
		}
	}
	if e, ok := main[0x8825]; ok {
		if gps, _, err := t.dir(int64(e.number())); err == nil {
			d.readGPS(gps)
		}
	}
	return nil
}

func (d *details) readMain(m map[uint16]entry) {
	d.Make, d.Model = m[0x10f].text(), m[0x110].text()
	if o := int(m[0x112].number()); o >= 1 && o <= 8 {
		d.Orientation = o
	}
	if t, ok := exifTime(m[0x132].text()); ok && d.Taken.IsZero() {
		d.Taken = t
	}
}

func (d *details) readCamera(m map[uint16]entry) {
	for _, tag := range []uint16{0x9003, 0x9004} {
		if t, ok := exifTime(m[tag].text()); ok {
			d.Taken = t
			break
		}
	}
	d.Lens = m[0xa434].text()
	d.Aperture = math.Round(m[0x829d].number()*10) / 10
	d.ISO = int(m[0x8827].number())
	d.Focal = math.Round(m[0x920a].number()*10) / 10
	if v := m[0x829a].number(); v >= 0.3 {
		d.Exposure = strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0")
	} else if v > 0 {
		d.Exposure = fmt.Sprintf("1/%.0f", 1/v)
	}
	// Some cameras leave the size of the whole photo only here.
	if w, h := int(m[0xa002].number()), int(m[0xa003].number()); w > 0 && h > 0 && d.Width == 0 {
		d.Width, d.Height = w, h
	}
}

func (d *details) readGPS(m map[uint16]entry) {
	degrees := func(ref, value uint16, negative string) float64 {
		n := m[value].numbers()
		if len(n) == 0 {
			return math.NaN()
		}
		v := n[0]
		if len(n) > 1 {
			v += n[1] / 60
		}
		if len(n) > 2 {
			v += n[2] / 3600
		}
		if strings.EqualFold(m[ref].text(), negative) {
			v = -v
		}
		return v
	}
	d.place(degrees(1, 2, "S"), degrees(3, 4, "W"))
}

func exifTime(s string) (time.Time, bool) {
	if len(s) < 19 {
		return time.Time{}, false
	}
	for _, f := range []string{"2006:01:02 15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(f, s[:19]); err == nil && plausible(t) {
			return t, true
		}
	}
	return time.Time{}, false
}

// plausible leaves out the dates of cameras whose clock was never set.
func plausible(t time.Time) bool {
	return t.Year() >= 1826 && t.Before(time.Now().Add(48*time.Hour)) && !(t.Year() == 1904 || t.Year() == 1970 && t.YearDay() == 1)
}
