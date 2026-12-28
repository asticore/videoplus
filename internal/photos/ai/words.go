package ai

import (
	"image"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/image/draw"
)

// read finds text in a picture and reads it (PaddleOCR). It knows the languages
// that use the Latin alphabet.
func (e *engine) read(img *image.RGBA) (string, error) {
	boxes, err := e.lines(img)
	if err != nil || len(boxes) == 0 {
		return "", err
	}
	if e.letters == nil {
		if e.letters, err = readLines(filepath.Join(e.dir, "letters.txt")); err != nil {
			return "", err
		}
	}
	var out []string
	for _, b := range boxes {
		line, err := e.line(img, b)
		if err != nil {
			return "", err
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n"), nil
}

func (e *engine) lines(img *image.RGBA) ([]image.Rectangle, error) {
	s, err := e.model("lines.onnx")
	if err != nil {
		return nil, err
	}
	const longest = 960
	b := img.Rect
	scale := min(1, longest/float64(max(b.Dx(), b.Dy())))
	w, h := max(32, int(math.Round(float64(b.Dx())*scale/32))*32), max(32, int(math.Round(float64(b.Dy())*scale/32))*32)
	small := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(small, small.Rect, img, b, draw.Src, nil)
	mean, std := scaled([3]float32{0.485, 0.456, 0.406}, [3]float32{0.229, 0.224, 0.225})
	out, err := s.run("x", []int64{1, 3, int64(h), int64(w)}, planes(small, true, mean, std), nil, "sigmoid_0.tmp_0")
	if err != nil {
		return nil, err
	}
	var found []image.Rectangle
	for _, r := range blobs(out[0].data, w, h) {
		fx, fy := float64(b.Dx())/float64(w), float64(b.Dy())/float64(h)
		r = image.Rect(int(float64(r.Min.X)*fx), int(float64(r.Min.Y)*fy), int(math.Ceil(float64(r.Max.X)*fx)), int(math.Ceil(float64(r.Max.Y)*fy))).Intersect(b)
		if r.Dy() >= 8 && r.Dx() >= 8 {
			found = append(found, r)
		}
	}
	slices.SortFunc(found, func(a, b image.Rectangle) int {
		if d := a.Min.Y - b.Min.Y; d > a.Dy()/2 || -d > a.Dy()/2 {
			return d
		}
		return a.Min.X - b.Min.X
	})
	return found[:min(len(found), 80)], nil
}

// blobs returns boxes around connected areas that are likely to be text. The
// model draws them narrower than the text, so they are made larger again.
func blobs(p []float32, w, h int) []image.Rectangle {
	seen := make([]bool, w*h)
	var out []image.Rectangle
	var stack []int
	for start, v := range p {
		if v < 0.3 || seen[start] {
			continue
		}
		seen[start] = true
		stack = append(stack[:0], start)
		r := image.Rectangle{Min: image.Pt(w, h)}
		var sum float64
		n := 0
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := i%w, i/w
			r.Min.X, r.Min.Y, r.Max.X, r.Max.Y = min(r.Min.X, x), min(r.Min.Y, y), max(r.Max.X, x+1), max(r.Max.Y, y+1)
			sum += float64(p[i])
			n++
			for _, next := range [4]struct {
				i  int
				ok bool
			}{{i - 1, x > 0}, {i + 1, x < w-1}, {i - w, y > 0}, {i + w, y < h-1}} {
				if next.ok && !seen[next.i] && p[next.i] >= 0.3 {
					seen[next.i] = true
					stack = append(stack, next.i)
				}
			}
		}
		if n < 16 || sum/float64(n) < 0.6 {
			continue
		}
		grow := int(math.Ceil(float64(r.Dx()*r.Dy()) * 1.6 / float64(2*(r.Dx()+r.Dy()))))
		out = append(out, r.Inset(-grow))
	}
	return out
}

func (e *engine) line(img *image.RGBA, r image.Rectangle) (string, error) {
	s, err := e.model("read.onnx")
	if err != nil {
		return "", err
	}
	part := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(part, part.Rect, img, r.Min, draw.Src)
	if r.Dy() > r.Dx()*3/2 { // on its side
		turned := image.NewRGBA(image.Rect(0, 0, r.Dy(), r.Dx()))
		for y := range r.Dy() {
			for x := range r.Dx() {
				turned.SetRGBA(y, r.Dx()-1-x, part.RGBAAt(x, y))
			}
		}
		part = turned
	}
	const height, widest = 48, 2400
	w := min(widest, max(8, part.Rect.Dx()*height/part.Rect.Dy()))
	in := image.NewRGBA(image.Rect(0, 0, max(320, w), height))
	draw.Draw(in, in.Rect, image.Black, image.Point{}, draw.Src)
	draw.BiLinear.Scale(in, image.Rect(0, 0, w, height), part, part.Rect, draw.Src, nil)
	half := [3]float32{127.5, 127.5, 127.5}
	data := planes(in, true, half, half)
	for i := range data { // empty space is 0 for the model, not black
		if i%in.Rect.Dx() >= w {
			data[i] = 0
		}
	}
	out, err := s.run("x", []int64{1, 3, height, int64(in.Rect.Dx())}, data, nil, "fetch_name_0")
	if err != nil {
		return "", err
	}
	return decode(out[0], e.letters), nil
}

// decode picks the likeliest letter at each step. 0 stands for no new letter,
// and a letter that stays is written once.
func decode(t tensor, letters []string) string {
	if len(t.shape) != 3 {
		return ""
	}
	n := int(t.shape[2])
	var out strings.Builder
	var sum float64
	count, last := 0, 0
	for step := range int(t.shape[1]) {
		row := t.data[step*n : (step+1)*n]
		best := 0
		for i, v := range row {
			if v > row[best] {
				best = i
			}
		}
		if best != 0 && best != last {
			if best <= len(letters) {
				out.WriteString(letters[best-1])
			} else {
				out.WriteByte(' ')
			}
			sum += float64(row[best])
			count++
		}
		last = best
	}
	text := strings.TrimSpace(out.String())
	if count == 0 || sum/float64(count) < 0.75 || len([]rune(text)) < 2 {
		return ""
	}
	return text
}
