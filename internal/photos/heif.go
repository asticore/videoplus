package photos

import (
	"bytes"
	"encoding/binary"
	"io"
)

// FFmpeg reads the video codec inside HEIC files, but older versions only show
// one tile of an iPhone photo. So the container is read here, and FFmpeg gets
// the tiles as if they were the frames of a video, which it lays out in a grid.

type heif struct {
	r       bytesAt
	idat    box
	primary uint32
	kinds   map[uint32]string
	places  map[uint32][]extent
	refs    map[string]map[uint32][]uint32
	props   map[uint32][]box
}

type extent struct {
	off, len int64
	idat     bool
}

const maxItems = 4096

func openHEIF(r bytesAt) (*heif, error) {
	top, err := boxes(r, 0, r.length())
	meta, ok := find(top, "meta")
	if !ok {
		return nil, max2(err, errDamaged)
	}
	list, err := boxes(r, meta.start+4, meta.end)
	if err != nil {
		return nil, err
	}
	h := &heif{r: r, kinds: map[uint32]string{}, places: map[uint32][]extent{}, refs: map[string]map[uint32][]uint32{}, props: map[uint32][]box{}}
	h.idat, _ = find(list, "idat")
	for kind, fn := range map[string]func(*cursor) error{"pitm": h.readPrimary, "iinf": h.readItems, "iloc": h.readPlaces, "iref": h.readRefs} {
		if b, ok := find(list, kind); ok {
			raw, err := r.read(b.start, b.end-b.start, 4<<20)
			if err != nil {
				return nil, err
			}
			c := &cursor{b: raw}
			if err := fn(c); err != nil {
				return nil, err
			}
		}
	}
	if b, ok := find(list, "iprp"); ok {
		if err := h.readProps(b); err != nil {
			return nil, err
		}
	}
	return h, nil
}

// cursor reads numbers one after another. After a read past the end, bad is
// set and every number is 0.
type cursor struct {
	b   []byte
	bad bool
}

func (c *cursor) take(n int) []byte {
	if n < 0 || n > len(c.b) {
		c.bad = true
		c.b = nil
		return nil
	}
	out := c.b[:n]
	c.b = c.b[n:]
	return out
}

func (c *cursor) num(n int) (v uint64) {
	for _, b := range c.take(n) {
		v = v<<8 | uint64(b)
	}
	return v
}

func (c *cursor) err() error {
	if c.bad {
		return errDamaged
	}
	return nil
}

func wide(yes bool) int {
	if yes {
		return 4
	}
	return 2
}

func (h *heif) readPrimary(c *cursor) error {
	v := c.num(4) >> 24
	h.primary = uint32(c.num(wide(v > 0)))
	return c.err()
}

func (h *heif) readItems(c *cursor) error {
	v := c.num(4) >> 24
	n := c.num(wide(v > 0))
	for ; n > 0 && !c.bad && len(h.kinds) < maxItems; n-- {
		size := int(c.num(4))
		c.take(4)
		e := &cursor{b: c.take(size - 8)}
		ver := e.num(4) >> 24
		if ver < 2 {
			continue
		}
		id := uint32(e.num(wide(ver > 2)))
		e.take(2)
		h.kinds[id] = string(e.take(4))
	}
	return c.err()
}

func (h *heif) readPlaces(c *cursor) error {
	v := c.num(4) >> 24
	s := c.num(2)
	offSize, lenSize, baseSize, idxSize := int(s>>12), int(s>>8&15), int(s>>4&15), int(s&15)
	if v == 0 {
		idxSize = 0
	}
	n := c.num(wide(v == 2))
	for ; n > 0 && !c.bad && len(h.places) < maxItems; n-- {
		id := uint32(c.num(wide(v == 2)))
		method := uint64(0)
		if v > 0 {
			method = c.num(2) & 15
		}
		c.take(2)
		base := c.num(baseSize)
		for k := c.num(2); k > 0 && !c.bad; k-- {
			c.take(idxSize)
			e := extent{off: int64(base + c.num(offSize)), len: int64(c.num(lenSize)), idat: method == 1}
			if method < 2 {
				h.places[id] = append(h.places[id], e)
			}
		}
	}
	return c.err()
}

func (h *heif) readRefs(c *cursor) error {
	size := wide(c.num(4)>>24 > 0)
	for len(c.b) >= 8 && !c.bad {
		n := int(c.num(4))
		kind := string(c.take(4))
		e := &cursor{b: c.take(n - 8)}
		from := uint32(e.num(size))
		if h.refs[kind] == nil {
			h.refs[kind] = map[uint32][]uint32{}
		}
		for k := e.num(2); k > 0 && !e.bad; k-- {
			h.refs[kind][from] = append(h.refs[kind][from], uint32(e.num(size)))
		}
	}
	return c.err()
}

func (h *heif) readProps(b box) error {
	list, err := boxes(h.r, b.start, b.end)
	ipco, ok := find(list, "ipco")
	if !ok {
		return max2(err, errDamaged)
	}
	all, err := boxes(h.r, ipco.start, ipco.end)
	if err != nil {
		return err
	}
	for _, b := range list {
		if b.kind != "ipma" {
			continue
		}
		raw, err := h.r.read(b.start, b.end-b.start, 4<<20)
		if err != nil {
			return err
		}
		c := &cursor{b: raw}
		flags := c.num(4)
		for n := c.num(4); n > 0 && !c.bad; n-- {
			id := uint32(c.num(wide(flags>>24 > 0)))
			for k := c.num(1); k > 0 && !c.bad; k-- {
				var i int
				if flags&1 != 0 {
					i = int(c.num(2) & 0x7fff)
				} else {
					i = int(c.num(1) & 0x7f)
				}
				if i > 0 && i <= len(all) {
					h.props[id] = append(h.props[id], all[i-1])
				}
			}
		}
		if c.bad {
			return errDamaged
		}
	}
	return nil
}

func (h *heif) prop(id uint32, kind string) *cursor {
	b, ok := find(h.props[id], kind)
	if !ok {
		return nil
	}
	raw, err := h.r.read(b.start, b.end-b.start, 1<<20)
	if err != nil {
		return nil
	}
	return &cursor{b: raw}
}

func (h *heif) data(id uint32) ([]byte, error) {
	var out []byte
	for _, e := range h.places[id] {
		off := e.off
		if e.idat {
			off += h.idat.start
		}
		if e.len == 0 {
			e.len = h.r.length() - off
		}
		b, err := h.r.read(off, e.len, 64<<20)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
	if out == nil {
		return nil, errDamaged
	}
	return out, nil
}

func (h *heif) size(id uint32) (w, hh int) {
	if c := h.prop(id, "ispe"); c != nil {
		c.take(4)
		w, hh = int(c.num(4)), int(c.num(4))
	}
	return
}

// turn returns the orientation as an EXIF number.
func (h *heif) turn() int {
	turns, mirror := 0, 0
	if c := h.prop(h.primary, "irot"); c != nil {
		turns = int(c.num(1) & 3) // quarter turns to the left
	}
	if c := h.prop(h.primary, "imir"); c != nil {
		mirror = 1 + int(c.num(1)&1)
	}
	switch mirror {
	case 1: // top and bottom change places, after turning
		return []int{4, 7, 2, 5}[turns]
	case 2: // left and right
		return []int{2, 5, 4, 7}[turns]
	}
	return []int{1, 8, 3, 6}[turns]
}

func (d *details) readHEIF(r bytesAt) error {
	h, err := openHEIF(r)
	if err != nil {
		return err
	}
	for id, kind := range h.kinds {
		if kind != "Exif" {
			continue
		}
		raw, err := h.data(id)
		if err != nil || len(raw) < 8 {
			continue
		}
		skip := int64(binary.BigEndian.Uint32(raw)) + 4
		if skip < int64(len(raw)) {
			_ = d.readExif(memory(raw[skip:]))
		}
	}
	// The container turns the picture itself, so what EXIF says is left out.
	d.Width, d.Height = h.size(h.primary)
	d.Orientation = h.turn()
	return nil
}

// tiles describes a HEIC picture as a video of equally large frames.
type tiles struct {
	cols, rows    int
	width, height int
}

// writeHEVC writes the frames of the primary picture. It fails for pictures
// that use another codec, such as AVIF.
func (h *heif) writeHEVC(w io.Writer) (tiles, error) {
	t := tiles{cols: 1, rows: 1}
	t.width, t.height = h.size(h.primary)
	parts := []uint32{h.primary}
	switch h.kinds[h.primary] {
	case "hvc1":
	case "grid":
		raw, err := h.data(h.primary)
		if err != nil {
			return t, err
		}
		c := &cursor{b: raw}
		flags := c.num(2)
		t.rows, t.cols = int(c.num(1))+1, int(c.num(1))+1
		t.width, t.height = int(c.num(wide(flags&1 != 0))), int(c.num(wide(flags&1 != 0)))
		parts = h.refs["dimg"][h.primary]
		if c.bad || len(parts) != t.rows*t.cols {
			return t, errDamaged
		}
	default:
		return t, errDamaged
	}
	if t.width <= 0 || t.height <= 0 || t.width*t.height > 400e6 {
		return t, errDamaged
	}
	start := []byte{0, 0, 0, 1}
	var last []byte
	for _, id := range parts {
		c := h.prop(id, "hvcC")
		if h.kinds[id] != "hvc1" || c == nil {
			return t, errDamaged
		}
		c.take(21)
		size := int(c.num(1)&3) + 1
		var sets bytes.Buffer
		for n := c.num(1); n > 0 && !c.bad; n-- {
			c.take(1)
			for k := c.num(2); k > 0 && !c.bad; k-- {
				sets.Write(start)
				sets.Write(c.take(int(c.num(2))))
			}
		}
		if c.bad {
			return t, errDamaged
		}
		if !bytes.Equal(last, sets.Bytes()) {
			last = sets.Bytes()
			if _, err := w.Write(last); err != nil {
				return t, err
			}
		}
		raw, err := h.data(id)
		if err != nil {
			return t, err
		}
		for d := (&cursor{b: raw}); len(d.b) > size; {
			nal := d.take(int(d.num(size)))
			if d.bad {
				return t, errDamaged
			}
			if _, err := w.Write(start); err != nil {
				return t, err
			}
			if _, err := w.Write(nal); err != nil {
				return t, err
			}
		}
	}
	return t, nil
}
