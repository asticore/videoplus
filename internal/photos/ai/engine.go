package ai

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/image/draw"
)

type engine struct {
	dir string
	gpu bool // the main model runs on the graphics card

	mu       sync.Mutex // one picture at a time
	o        *ort
	wantGPU  bool
	sessions map[string]*session
	words    *vocabulary
	letters  []string
	labels   [][]float32
}

func open(dir string, gpu bool) (*engine, error) {
	if !Installed(dir, gpu) {
		return nil, errors.New("the AI models are not complete")
	}
	o, err := openRuntime(dir, gpu)
	if err != nil {
		return nil, err
	}
	e := &engine{dir: dir, o: o, wantGPU: gpu, sessions: map[string]*session{}}
	// Load the largest model now, so problems show up at the start.
	if _, err := e.scene(); err != nil {
		return nil, err
	}
	return e, nil
}

func (e *engine) scene() (*session, error) {
	if e.wantGPU {
		return e.model("scene-gpu.onnx")
	}
	return e.model("scene.onnx")
}

// model loads a model the first time it is needed.
func (e *engine) model(name string) (*session, error) {
	if s := e.sessions[name]; s != nil {
		return s, nil
	}
	// The small models are quick on any processor.
	s, onCard, err := e.o.open(filepath.Join(e.dir, name), e.wantGPU && strings.HasPrefix(name, "scene"))
	if err != nil {
		return nil, err
	}
	e.gpu = e.gpu || onCard
	e.sessions[name] = s
	return s, nil
}

// pack turns a vector into whole numbers from -127 to 127, to save room. Only
// its direction matters.
func pack(v []float32) []byte {
	top := 1e-9
	for _, x := range v {
		top = max(top, math.Abs(float64(x)))
	}
	out := make([]byte, len(v))
	for i, x := range v {
		out[i] = byte(int8(math.Round(float64(x) / top * 127)))
	}
	return out
}

func unit(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	n := float32(math.Sqrt(max(sum, 1e-12)))
	for i := range v {
		v[i] /= n
	}
	return v
}

func (e *engine) analyze(r io.Reader) (Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	res := Result{Tags: []Tag{}, Faces: []Face{}}
	src, err := jpeg.Decode(r)
	if err != nil {
		return res, err
	}
	img := image.NewRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	draw.Draw(img, img.Rect, src, src.Bounds().Min, draw.Src)
	if img.Rect.Dx() > 4096 || img.Rect.Dy() > 4096 {
		return res, errors.New("the picture is too large")
	}
	vec, err := e.see(img)
	if err != nil {
		return res, err
	}
	res.Vector = pack(vec)
	if res.Tags, err = e.tags(vec); err != nil {
		return res, err
	}
	if res.Faces, err = e.faces(img); err != nil {
		return res, err
	}
	res.Words, err = e.read(img)
	return res, err
}

// planes turns pixels into the numbers that a model wants, one colour after
// the other.
func planes(img *image.RGBA, blueFirst bool, mean, std [3]float32) []float32 {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	out := make([]float32, 3*w*h)
	for c := range 3 {
		from := c
		if blueFirst {
			from = 2 - c
		}
		for y := range h {
			row := img.Pix[y*img.Stride:]
			for x := range w {
				out[(c*h+y)*w+x] = (float32(row[x*4+from]) - mean[c]) / std[c]
			}
		}
	}
	return out
}

func scaled(mean, std [3]float32) ([3]float32, [3]float32) {
	for i := range 3 {
		mean[i], std[i] = mean[i]*255, std[i]*255
	}
	return mean, std
}

// see describes a picture as a vector (CLIP).
func (e *engine) see(img *image.RGBA) ([]float32, error) {
	const side = 224
	s, err := e.scene()
	if err != nil {
		return nil, err
	}
	b := img.Rect
	n := min(b.Dx(), b.Dy())
	middle := image.Rect((b.Dx()-n)/2, (b.Dy()-n)/2, (b.Dx()+n)/2, (b.Dy()+n)/2)
	small := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.CatmullRom.Scale(small, small.Rect, img, middle, draw.Src, nil)
	mean, std := scaled([3]float32{0.48145466, 0.4578275, 0.40821073}, [3]float32{0.26862954, 0.26130258, 0.27577711})
	out, err := s.run("pixel_values", []int64{1, 3, side, side}, planes(small, false, mean, std), nil, "image_embeds")
	if err != nil {
		return nil, err
	}
	return unit(out[0].data), nil
}

// text describes a text as a vector that can be compared with pictures.
func (e *engine) text(s string) ([]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.describe("a photo of " + s)
}

func (e *engine) describe(s string) ([]float32, error) {
	if e.words == nil {
		v, err := openVocabulary(filepath.Join(e.dir, "merges.txt"))
		if err != nil {
			return nil, err
		}
		e.words = v
	}
	m, err := e.model("words.onnx")
	if err != nil {
		return nil, err
	}
	ids := e.words.encode(s)
	out, err := m.run("input_ids", []int64{1, int64(len(ids))}, nil, ids, "text_embeds")
	if err != nil {
		return nil, err
	}
	return unit(out[0].data), nil
}

// tags picks the labels that fit a picture best.
func (e *engine) tags(vec []float32) ([]Tag, error) {
	if e.labels == nil {
		if err := e.loadLabels(); err != nil {
			return nil, err
		}
	}
	scores := make([]float64, len(labels))
	var sum float64
	for i, l := range e.labels {
		var dot float64
		for j, x := range l {
			dot += float64(x) * float64(vec[j])
		}
		scores[i] = math.Exp(100 * dot) // how the model was trained to compare
		sum += scores[i]
	}
	out := []Tag{}
	for i, s := range scores {
		if p := s / sum; p >= 0.15 && i < len(labels)-1 { // the last one means nothing in particular
			name := labels[i]
			for _, article := range []string{"a ", "an ", "the "} {
				name = strings.TrimPrefix(name, article)
			}
			out = append(out, Tag{name, math.Round(p*1000) / 1000})
		}
	}
	slices.SortFunc(out, func(a, b Tag) int {
		if a.Score > b.Score {
			return -1
		}
		return 1
	})
	return out, nil
}

// loadLabels works out the vectors of all labels once, and keeps them.
func (e *engine) loadLabels() error {
	sum := sha256.Sum256([]byte(strings.Join(labels, "\n")))
	file := filepath.Join(e.dir, fmt.Sprintf("labels-%x.bin", sum[:4]))
	const dims = 512
	if raw, err := os.ReadFile(file); err == nil && len(raw) == len(labels)*dims*4 {
		for i := range labels {
			v := make([]float32, dims)
			for j := range v {
				v[j] = math.Float32frombits(binary.LittleEndian.Uint32(raw[(i*dims+j)*4:]))
			}
			e.labels = append(e.labels, v)
		}
		return nil
	}
	var raw []byte
	var all [][]float32
	for _, l := range labels {
		v, err := e.describe("a photo of " + l)
		if err != nil {
			return err
		}
		if len(v) != dims {
			return errors.New("the text model has an unexpected size")
		}
		for _, x := range v {
			raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(x))
		}
		all = append(all, v)
	}
	e.labels = all
	return os.WriteFile(file, raw, 0o640)
}

func readLines(file string) ([]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		out = append(out, strings.TrimRight(sc.Text(), "\r"))
	}
	return out, sc.Err()
}

// bilinear reads a colour between pixels. Outside the picture it is black.
func bilinear(img *image.RGBA, x, y float64) color.RGBA {
	x0, y0 := math.Floor(x), math.Floor(y)
	fx, fy := x-x0, y-y0
	var sum [3]float64
	for _, c := range [4]struct{ x, y, w float64 }{{x0, y0, (1 - fx) * (1 - fy)}, {x0 + 1, y0, fx * (1 - fy)}, {x0, y0 + 1, (1 - fx) * fy}, {x0 + 1, y0 + 1, fx * fy}} {
		p := img.RGBAAt(int(c.x), int(c.y))
		sum[0], sum[1], sum[2] = sum[0]+c.w*float64(p.R), sum[1]+c.w*float64(p.G), sum[2]+c.w*float64(p.B)
	}
	return color.RGBA{uint8(sum[0] + 0.5), uint8(sum[1] + 0.5), uint8(sum[2] + 0.5), 255}
}
