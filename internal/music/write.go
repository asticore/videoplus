package music

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
)

// fields are the tags that can be written, with their names in ID3 and in
// FLAC files. The first one is written and the others are taken out.
var fields = map[string]struct{ id3, flac []string }{
	"title":       {[]string{"TIT2"}, []string{"TITLE"}},
	"artist":      {[]string{"TPE1"}, []string{"ARTIST"}},
	"albumArtist": {[]string{"TPE2"}, []string{"ALBUMARTIST", "ALBUM ARTIST"}},
	"album":       {[]string{"TALB"}, []string{"ALBUM"}},
	"year":        {[]string{"TYER", "TDRC", "TDAT"}, []string{"DATE", "YEAR"}},
	"track":       {[]string{"TRCK"}, []string{"TRACKNUMBER"}},
	"disc":        {[]string{"TPOS"}, []string{"DISCNUMBER"}},
	"genre":       {[]string{"TCON"}, []string{"GENRE"}},
}

// one is a single tag: a whole ID3 frame, or "NAME=value" in a FLAC file. Its
// bytes are never changed, so what is not understood is kept as it is.
type one struct {
	key string
	raw []byte
}

// header is the part of a file in front of the sound.
type header struct {
	flac  bool
	ver   byte // of ID3: 3 or 4
	flags byte
	tags  []one
	rest  int64 // where the sound begins

	before, after []byte // FLAC blocks around the tags
	vendor        []byte
}

var (
	errUnusual = errors.New("its tags are written in an unusual way, so they are left alone")
	frameID    = regexp.MustCompile(`^[A-Z0-9]{4}$`)
)

// maxHeader keeps a damaged length from filling the memory. Covers are in there.
const maxHeader = 64 << 20

// readHeader reads the tags of an .mp3 or .flac file.
func readHeader(r io.Reader, ext string) (*header, error) {
	switch strings.ToLower(ext) {
	case ".mp3":
		return readID3(r)
	case ".flac":
		return readFLAC(r)
	}
	return nil, fmt.Errorf("tags can be written to MP3 and FLAC files only")
}

func readID3(r io.Reader) (*header, error) {
	var top [10]byte
	if _, err := io.ReadFull(r, top[:]); err != nil {
		return nil, err
	}
	if string(top[:3]) != "ID3" {
		return &header{ver: 3}, nil
	}
	h := &header{ver: top[3], flags: top[5]}
	size, ok := synchsafe(top[6:10])
	if h.ver != 3 && h.ver != 4 || h.flags&0x7f != 0 || !ok || size > maxHeader {
		return nil, errUnusual
	}
	h.rest = int64(size) + 10
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	if h.ver == 3 && h.flags&0x80 != 0 {
		body, h.flags = bytes.ReplaceAll(body, []byte{0xff, 0}, []byte{0xff}), 0
	}
	for len(body) > 0 && body[0] != 0 {
		if len(body) < 10 || !frameID.Match(body[:4]) {
			return nil, errUnusual
		}
		n, ok := int(binary.BigEndian.Uint32(body[4:8])), true
		if h.ver == 4 {
			n, ok = synchsafe(body[4:8])
		}
		if !ok || n < 0 || n > len(body)-10 {
			return nil, errUnusual
		}
		h.tags = append(h.tags, one{string(body[:4]), body[: 10+n : 10+n]})
		body = body[10+n:]
	}
	if len(bytes.Trim(body, "\x00")) > 0 {
		return nil, errUnusual
	}
	return h, nil
}

func synchsafe(b []byte) (n int, ok bool) {
	for _, x := range b {
		if x&0x80 != 0 {
			return 0, false
		}
		n = n<<7 | int(x)
	}
	return n, true
}

func unsynchsafe(n int) []byte {
	return []byte{byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}
}

func readFLAC(r io.Reader) (*header, error) {
	var top [4]byte
	if _, err := io.ReadFull(r, top[:]); err != nil {
		return nil, err
	}
	if string(top[:]) != "fLaC" {
		return nil, errUnusual
	}
	h := &header{flac: true, rest: 4, vendor: []byte("Video Plus")}
	found := false
	for last := false; !last; {
		if _, err := io.ReadFull(r, top[:]); err != nil {
			return nil, err
		}
		last = top[0]&0x80 != 0
		kind, n := top[0]&0x7f, int(top[1])<<16|int(top[2])<<8|int(top[3])
		if h.rest += int64(4 + n); h.rest > maxHeader {
			return nil, errUnusual
		}
		block := make([]byte, 4+n)
		copy(block, top[:])
		block[0] = kind
		if _, err := io.ReadFull(r, block[4:]); err != nil {
			return nil, err
		}
		switch {
		case kind == 1: // empty space, which is added again at the end
		case kind == 4 && !found:
			found = true
			if !h.comments(block[4:]) {
				return nil, errUnusual
			}
		case found:
			h.after = append(h.after, block...)
		default:
			h.before = append(h.before, block...)
		}
	}
	return h, nil
}

func (h *header) comments(b []byte) bool {
	next := func() ([]byte, bool) {
		if len(b) < 4 {
			return nil, false
		}
		n := binary.LittleEndian.Uint32(b)
		if b = b[4:]; uint64(n) > uint64(len(b)) {
			return nil, false
		}
		v := b[:n:n]
		b = b[n:]
		return v, true
	}
	var ok bool
	if h.vendor, ok = next(); !ok || len(b) < 4 {
		return false
	}
	count := binary.LittleEndian.Uint32(b)
	b = b[4:]
	for range count {
		v, ok := next()
		if !ok {
			return false
		}
		name, _, _ := strings.Cut(string(v), "=")
		h.tags = append(h.tags, one{strings.ToUpper(name), v})
	}
	return true
}

func (h *header) names(field string) []string {
	if h.flac {
		return fields[field].flac
	}
	return fields[field].id3
}

// replace puts tags in the place of a field's tags and returns those.
func (h *header) replace(field string, with [][]byte) (old [][]byte) {
	var keep []one
	at := -1
	for _, t := range h.tags {
		mine := false
		for _, n := range h.names(field) {
			mine = mine || t.key == n
		}
		if !mine {
			keep = append(keep, t)
			continue
		}
		if at < 0 {
			at = len(keep)
		}
		old = append(old, t.raw)
	}
	if at < 0 {
		at = len(keep)
	}
	var put []one
	for _, raw := range with {
		k := string(raw[:min(4, len(raw))])
		if h.flac {
			k, _, _ = strings.Cut(string(raw), "=")
			k = strings.ToUpper(k)
		}
		put = append(put, one{k, raw})
	}
	h.tags = append(keep[:at:at], append(put, keep[at:]...)...)
	return old
}

// text makes the tag of a field.
func (h *header) text(field, value string) []byte {
	name := h.names(field)[0]
	if h.flac {
		return []byte(name + "=" + value)
	}
	if field == "year" && h.ver == 4 {
		name = "TDRC"
	}
	body := append([]byte{3}, value...) // UTF-8, which version 4 has
	if h.ver == 3 {
		body = append([]byte{0}, value...)
		if strings.ContainsFunc(value, func(r rune) bool { return r > 0x7e }) {
			body = []byte{1, 0xff, 0xfe}
			for _, u := range utf16.Encode([]rune(value)) {
				body = append(body, byte(u), byte(u>>8))
			}
		}
	}
	size := unsynchsafe(len(body))
	if h.ver == 3 {
		size = binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	}
	return append(append(append([]byte(name), size...), 0, 0), body...)
}

// bytes is the header as it goes into a file, with some room to grow.
func (h *header) bytes() ([]byte, error) {
	var body []byte
	if !h.flac {
		for _, t := range h.tags {
			body = append(body, t.raw...)
		}
		body = append(body, make([]byte, 1024)...)
		if len(body) > maxHeader {
			return nil, errUnusual
		}
		return append(append([]byte{'I', 'D', '3', h.ver, 0, h.flags}, unsynchsafe(len(body))...), body...), nil
	}
	add := func(b []byte) { body = append(binary.LittleEndian.AppendUint32(body, uint32(len(b))), b...) }
	add(h.vendor)
	body = binary.LittleEndian.AppendUint32(body, uint32(len(h.tags)))
	for _, t := range h.tags {
		add(t.raw)
	}
	n := len(body)
	if n >= 1<<24 {
		return nil, errUnusual
	}
	out := append([]byte("fLaC"), h.before...)
	out = append(append(out, 4, byte(n>>16), byte(n>>8), byte(n)), body...)
	out = append(out, h.after...)
	return append(append(out, 0x80|1, 0, 4, 0), make([]byte, 1024)...), nil
}

// rewrite changes the tags of a file. The sound is copied as it is into a new
// file, which takes the place of the old one only once it is complete. Nothing is
// written when edit fails.
func rewrite(full string, edit func(h *header) error) (err error) {
	was, err := os.Lstat(full)
	if err != nil {
		return err
	}
	if !was.Mode().IsRegular() {
		return errors.New("it is a link to another file")
	}
	in, err := os.Open(full)
	if err != nil {
		return err
	}
	defer in.Close()
	h, err := readHeader(in, filepath.Ext(full))
	if err != nil {
		return err
	}
	if err := edit(h); err != nil {
		return err
	}
	top, err := h.bytes()
	if err != nil {
		return err
	}
	if _, err := in.Seek(h.rest, io.SeekStart); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(full), ".vp-tags-*"+filepath.Ext(full)) // scans leave out hidden files
	if err != nil {
		return err
	}
	defer func() {
		out.Close()
		if err != nil {
			os.Remove(out.Name())
		}
	}()
	if _, err := out.Write(top); err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if err != nil {
		return err
	}
	if n != was.Size()-h.rest {
		return errors.New("the file changed while it was read")
	}
	if err := out.Chmod(was.Mode().Perm()); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	// Read it back before it replaces anything.
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return err
	}
	again, err := readHeader(out, filepath.Ext(full))
	if err != nil {
		return err
	}
	if len(again.tags) != len(h.tags) || again.rest != int64(len(top)) {
		return errUnusual
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := readTags(out); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	now, err := os.Lstat(full)
	if err != nil {
		return err
	}
	if now.Size() != was.Size() || !now.ModTime().Equal(was.ModTime()) {
		return errors.New("the file changed while it was read")
	}
	in.Close() // Windows does not replace a file that is open
	return os.Rename(out.Name(), full)
}
