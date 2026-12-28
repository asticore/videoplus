package photos

import (
	"encoding/binary"
	"errors"
	"io"
)

// source reads small pieces of a file that may be on another computer. It
// fetches 64 KB at a time and remembers a few blocks, because the details of a
// photo are spread over many small reads.
type source struct {
	f      io.ReadSeeker
	size   int64
	blocks map[int64][]byte
}

const blockSize = 64 << 10

var errDamaged = errors.New("the file is damaged or not in a known format")

func newSource(f io.ReadSeeker, size int64) *source {
	return &source{f: f, size: size, blocks: map[int64][]byte{}}
}

func (s *source) block(n int64) ([]byte, error) {
	if b, ok := s.blocks[n]; ok {
		return b, nil
	}
	if _, err := s.f.Seek(n*blockSize, io.SeekStart); err != nil {
		return nil, err
	}
	b := make([]byte, min(blockSize, s.size-n*blockSize))
	if _, err := io.ReadFull(s.f, b); err != nil {
		return nil, err
	}
	if len(s.blocks) >= 16 {
		clear(s.blocks)
	}
	s.blocks[n] = b
	return b, nil
}

// read returns n bytes at off. Asking for more than there is, or for more than
// limit, fails, so a damaged length cannot use up the memory.
func (s *source) read(off, n, limit int64) ([]byte, error) {
	if off < 0 || n < 0 || n > limit || off+n > s.size || off+n < off {
		return nil, errDamaged
	}
	if n > blockSize {
		out := make([]byte, n)
		if _, err := s.f.Seek(off, io.SeekStart); err != nil {
			return nil, err
		}
		_, err := io.ReadFull(s.f, out)
		return out, err
	}
	out := make([]byte, 0, n)
	for int64(len(out)) < n {
		at := off + int64(len(out))
		b, err := s.block(at / blockSize)
		if err != nil {
			return nil, err
		}
		b = b[at%blockSize:]
		out = append(out, b[:min(int64(len(b)), n-int64(len(out)))]...)
	}
	return out, nil
}

// bytesAt is a window on part of a file or on bytes in memory.
type bytesAt interface {
	read(off, n, limit int64) ([]byte, error)
	length() int64
}

func (s *source) length() int64 { return s.size }

type memory []byte

func (m memory) length() int64 { return int64(len(m)) }
func (m memory) read(off, n, limit int64) ([]byte, error) {
	if off < 0 || n < 0 || n > limit || off+n > int64(len(m)) || off+n < off {
		return nil, errDamaged
	}
	return m[off : off+n], nil
}

// window shifts every read, for a file inside another file.
type window struct {
	in       bytesAt
	off, len int64
}

func (w window) length() int64 { return w.len }
func (w window) read(off, n, limit int64) ([]byte, error) {
	if off < 0 || n < 0 || off+n > w.len || off+n < off {
		return nil, errDamaged
	}
	return w.in.read(w.off+off, n, limit)
}

// box is a piece of an MP4, MOV, HEIC or CR3 file.
type box struct {
	kind       string
	start, end int64 // of the contents
}

// boxes lists the boxes between start and end.
func boxes(r bytesAt, start, end int64) ([]box, error) {
	var out []box
	for start+8 <= end {
		h, err := r.read(start, 8, 8)
		if err != nil {
			return out, err
		}
		size, head := int64(binary.BigEndian.Uint32(h)), int64(8)
		switch size {
		case 0:
			size = end - start
		case 1:
			big, err := r.read(start+8, 8, 8)
			if err != nil {
				return out, err
			}
			size, head = int64(binary.BigEndian.Uint64(big)), 16
		}
		if size < head || start+size > end || len(out) > 10000 {
			return out, errDamaged
		}
		out = append(out, box{string(h[4:8]), start + head, start + size})
		start += size
	}
	return out, nil
}

func find(list []box, kind string) (box, bool) {
	for _, b := range list {
		if b.kind == kind {
			return b, true
		}
	}
	return box{}, false
}
