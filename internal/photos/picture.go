package photos

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math/bits"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/asticore/videoplus/internal/nodes"
)

// Pictures larger than this are left to FFmpeg, which runs in its own process.
const maxPixels = 60e6

// Sizes that are made of every photo. Each fits inside a box of these sides.
var boxesFor = map[string]image.Point{"small": {800, 400}, "large": {2048, 2048}, "ai": {1280, 1280}}

// decode makes an upright picture that fits in box.
func (s *service) decode(ctx context.Context, loc nodes.Location, video bool, durationMs int64, box image.Point) (image.Image, error) {
	if video {
		at := min(durationMs/10, 3000)
		img, err := s.ffmpeg(ctx, loc, box, []string{"-ss", fmt.Sprintf("%.2f", float64(at)/1000)}, "")
		if err != nil && ctx.Err() == nil && at > 0 {
			img, err = s.ffmpeg(ctx, loc, box, nil, "")
		}
		return img, err
	}
	f, info, err := s.nodes.Open(ctx, loc)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src := newSource(f, info.Size)
	d, _ := read(src, loc.Rel)
	var in bytesAt = src
	if isRaw(loc.Rel) {
		if in, err = rawPreview(src, loc.Rel); err != nil {
			return nil, err
		}
	} else if e := ext(loc.Rel); e != ".avif" {
		if h, err := openHEIF(src); err == nil {
			return s.heic(ctx, h, d.Orientation, box)
		}
	}
	r := io.NewSectionReader(readerAt{in}, 0, in.length())
	cfg, _, err := image.DecodeConfig(r)
	if err == nil && cfg.Width*cfg.Height <= maxPixels {
		if _, err = r.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		var img image.Image
		if img, _, err = image.Decode(r); err == nil {
			return shrink(img, d.Orientation, box), nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if isRaw(loc.Rel) {
		return nil, err
	}
	// FFmpeg knows more formats and forgives more damage. It turns the picture.
	return s.ffmpeg(ctx, loc, box, nil, "")
}

type readerAt struct{ r bytesAt }

func (a readerAt) ReadAt(p []byte, off int64) (int, error) {
	n := min(int64(len(p)), a.r.length()-off)
	if n <= 0 {
		return 0, io.EOF
	}
	b, err := a.r.read(off, n, n)
	if err != nil {
		return 0, err
	}
	copy(p, b)
	if n < int64(len(p)) {
		return int(n), io.EOF
	}
	return int(n), nil
}

func fit(box image.Point) string {
	return fmt.Sprintf(`scale='min(iw,%d)':'min(ih,%d)':force_original_aspect_ratio=decrease:force_divisible_by=2`, box.X, box.Y)
}

func (s *service) ffmpeg(ctx context.Context, loc nodes.Location, box image.Point, before []string, filter string) (image.Image, error) {
	in, err := s.nodes.Input(ctx, loc)
	if err != nil {
		return nil, err
	}
	return s.frame(ctx, append(append([]string{}, before...), "-i", in), filter+fit(box))
}

func (s *service) frame(ctx context.Context, input []string, filter string) (image.Image, error) {
	tmp, err := os.MkdirTemp(s.cache, "make-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	out := filepath.Join(tmp, "out.jpg")
	args := append(input, "-map", "0:v:0", "-frames:v", "1", "-vf", filter, "-q:v", "2", "-f", "image2", "-update", "1", "file:"+out)
	if err := s.media.Run(ctx, args...); err != nil {
		return nil, err
	}
	f, err := os.Open(out)
	if err != nil {
		return nil, errDamaged // FFmpeg read the file but found no picture
	}
	defer f.Close()
	return jpeg.Decode(f)
}

func (s *service) heic(ctx context.Context, h *heif, orientation int, box image.Point) (image.Image, error) {
	f, err := os.CreateTemp(s.cache, "tiles-*.hevc")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	t, err := h.writeHEVC(f)
	if err := errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	filter := fmt.Sprintf("crop=%d:%d:0:0,", t.width, t.height)
	if t.cols*t.rows > 1 {
		filter = "tile=" + strconv.Itoa(t.cols) + "x" + strconv.Itoa(t.rows) + "," + filter
	}
	if orientation > 4 {
		box.X, box.Y = box.Y, box.X
	}
	img, err := s.frame(ctx, []string{"-f", "hevc", "-i", "file:" + f.Name()}, filter+fit(box))
	if err != nil {
		return nil, err
	}
	return shrink(img, orientation, image.Pt(1<<20, 1<<20)), nil
}

// shrink scales a picture down to fit in box and turns it upright.
func shrink(img image.Image, orientation int, box image.Point) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if orientation > 4 {
		box.X, box.Y = box.Y, box.X
	}
	scale := min(1, float64(box.X)/float64(w), float64(box.Y)/float64(h))
	w, h = max(1, int(float64(w)*scale+0.5)), max(1, int(float64(h)*scale+0.5))
	small := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(small, small.Rect, image.White, image.Point{}, draw.Src) // behind see-through pictures
	if scale == 1 {
		draw.Draw(small, small.Rect, img, b.Min, draw.Over)
	} else {
		draw.BiLinear.Scale(small, small.Rect, img, b, draw.Over, nil)
	}
	return upright(small, orientation)
}

func upright(in *image.RGBA, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return in
	}
	w, h := in.Rect.Dx(), in.Rect.Dy()
	ow, oh := w, h
	if orientation > 4 {
		ow, oh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := range oh {
		for x := range ow {
			var sx, sy int
			switch orientation {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			copy(out.Pix[y*out.Stride+x*4:][:4], in.Pix[sy*in.Stride+sx*4:][:4])
		}
	}
	return out
}

// fingerprint is a difference hash: each bit says whether the picture gets
// brighter from one of 9 by 8 areas to the next. ok is false for pictures that
// are nearly all one colour, because those all look the same to it.
func fingerprint(img image.Image) (hash uint64, average int, ok bool) {
	small := image.NewRGBA(image.Rect(0, 0, 9, 8))
	draw.BiLinear.Scale(small, small.Rect, img, img.Bounds(), draw.Src, nil)
	var r, g, b, lo, hi int
	lo = 255
	for y := range 8 {
		prev := 0
		for x := range 9 {
			c := small.RGBAAt(x, y)
			r, g, b = r+int(c.R), g+int(c.G), b+int(c.B)
			l := int(color.GrayModel.Convert(c).(color.Gray).Y)
			lo, hi = min(lo, l), max(hi, l)
			if x > 0 {
				hash <<= 1
				if l > prev {
					hash |= 1
				}
			}
			prev = l
		}
	}
	n := bits.OnesCount64(hash)
	return hash, r/72<<16 | g/72<<8 | b/72, hi-lo > 24 && n > 4 && n < 60
}

// thumb returns the path of a cached picture, and makes it first if needed.
func (s *service) thumb(ctx context.Context, p photo, size string) (string, error) {
	box, ok := boxesFor[size]
	if !ok || size == "ai" {
		return "", os.ErrNotExist
	}
	final := s.thumbPath(p.ID, size)
	if _, err := os.Stat(final); err == nil {
		return final, nil
	}
	lock := &s.making[p.ID%int64(len(s.making))]
	lock.Lock()
	defer lock.Unlock()
	if _, err := os.Stat(final); err == nil {
		return final, nil
	}
	select {
	case s.decoding <- struct{}{}:
		defer func() { <-s.decoding }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	img, err := s.decode(ctx, p.file, p.Video, p.DurationMs, box)
	if err != nil {
		return "", err
	}
	return final, saveJPEG(final, img, 82)
}

func (s *service) thumbPath(id int64, size string) string {
	return filepath.Join(s.cache, size, fmt.Sprintf("%03d", id%1000), fmt.Sprintf("%d.jpg", id))
}

func (s *service) forget(id int64) error {
	for _, size := range []string{"small", "large"} {
		if err := os.Remove(s.thumbPath(id, size)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func saveJPEG(final string, img image.Image, quality int) error {
	if err := os.MkdirAll(filepath.Dir(final), 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(final), "tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // does nothing after the rename
	if err := errors.Join(jpeg.Encode(f, img, &jpeg.Options{Quality: quality}), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), final)
}
