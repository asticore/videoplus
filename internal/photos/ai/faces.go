package ai

import (
	"image"
	"math"
	"slices"

	"golang.org/x/image/draw"
)

type face struct {
	x, y, w, h, score float64
	marks             [5][2]float64 // eyes, nose and corners of the mouth
}

// faceSide is the size of picture that the model for finding faces takes.
const faceSide = 640

// faces finds faces and describes each as a vector.
func (e *engine) faces(img *image.RGBA) ([]Face, error) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	scale := min(1, faceSide/float64(max(w, h)))
	small := image.NewRGBA(image.Rect(0, 0, faceSide, faceSide))
	draw.BiLinear.Scale(small, image.Rect(0, 0, int(float64(w)*scale), int(float64(h)*scale)), img, img.Rect, draw.Src, nil)
	all, err := e.find(small)
	if err != nil {
		return nil, err
	}
	for i := range all {
		all[i] = all[i].move(1/scale, 0, 0)
	}
	// A second look at full size finds the small faces in a group.
	if scale < 0.75 {
		const step = faceSide - 160
		for top := 0; top == 0 || top+160 < h; top += step {
			for left := 0; left == 0 || left+160 < w; left += step {
				part := image.NewRGBA(image.Rect(0, 0, faceSide, faceSide))
				draw.Draw(part, part.Rect, img, image.Pt(left, top), draw.Src)
				found, err := e.find(part)
				if err != nil {
					return nil, err
				}
				for _, f := range found {
					// One that is cut off shows up whole in the next part.
					if f.w < 160 && !(left > 0 && f.x < 2 || top > 0 && f.y < 2 || left+faceSide < w && f.x+f.w > faceSide-2 || top+faceSide < h && f.y+f.h > faceSide-2) {
						all = append(all, f.move(1, float64(left), float64(top)))
					}
				}
			}
		}
	}
	out := []Face{}
	for _, f := range apart(all) {
		if min(f.w, f.h) < 28 { // too small to tell who it is
			continue
		}
		vec, err := e.who(img, f)
		if err != nil {
			return nil, err
		}
		x, y := max(0, f.x), max(0, f.y)
		out = append(out, Face{X: x / float64(w), Y: y / float64(h), W: (min(f.x+f.w, float64(w)) - x) / float64(w), H: (min(f.y+f.h, float64(h)) - y) / float64(h), Score: f.score, Vector: pack(vec)})
		if len(out) == 60 {
			break
		}
	}
	return out, nil
}

func (f face) move(scale, dx, dy float64) face {
	f.x, f.y, f.w, f.h = f.x*scale+dx, f.y*scale+dy, f.w*scale, f.h*scale
	for i := range f.marks {
		f.marks[i] = [2]float64{f.marks[i][0]*scale + dx, f.marks[i][1]*scale + dy}
	}
	return f
}

// find runs YuNet, which gives a score, box and marks for each cell of three
// grids.
func (e *engine) find(img *image.RGBA) ([]face, error) {
	s, err := e.model("faces.onnx")
	if err != nil {
		return nil, err
	}
	one := [3]float32{1, 1, 1}
	out, err := s.run("input", []int64{1, 3, faceSide, faceSide}, planes(img, true, [3]float32{}, one), nil,
		"cls_8", "cls_16", "cls_32", "obj_8", "obj_16", "obj_32", "bbox_8", "bbox_16", "bbox_32", "kps_8", "kps_16", "kps_32")
	if err != nil {
		return nil, err
	}
	var faces []face
	for i, stride := range []float64{8, 16, 32} {
		cls, obj, box, marks := out[i].data, out[3+i].data, out[6+i].data, out[9+i].data
		cols := int(faceSide / stride)
		for n := range cls {
			score := math.Sqrt(float64(min(1, max(0, cls[n])) * min(1, max(0, obj[n]))))
			if score < 0.75 {
				continue
			}
			c, r := float64(n%cols), float64(n/cols)
			w, h := math.Exp(float64(box[n*4+2]))*stride, math.Exp(float64(box[n*4+3]))*stride
			f := face{x: (c+float64(box[n*4]))*stride - w/2, y: (r+float64(box[n*4+1]))*stride - h/2, w: w, h: h, score: score}
			for m := range f.marks {
				f.marks[m] = [2]float64{(c + float64(marks[n*10+m*2])) * stride, (r + float64(marks[n*10+m*2+1])) * stride}
			}
			faces = append(faces, f)
		}
	}
	return faces, nil
}

// apart keeps the best of boxes that overlap.
func apart(all []face) []face {
	slices.SortFunc(all, func(a, b face) int {
		if a.score > b.score {
			return -1
		}
		return 1
	})
	var out []face
	for _, f := range all {
		if !slices.ContainsFunc(out, func(o face) bool {
			w, h := min(f.x+f.w, o.x+o.w)-max(f.x, o.x), min(f.y+f.h, o.y+o.h)-max(f.y, o.y)
			return w > 0 && h > 0 && w*h > 0.4*min(f.w*f.h, o.w*o.h)
		}) {
			out = append(out, f)
		}
	}
	return out
}

// Where the eyes, nose and mouth have to be for the model that tells faces
// apart, in a picture of 112 by 112.
var places = [5][2]float64{{38.2946, 51.6963}, {73.5318, 51.5014}, {56.0252, 71.7366}, {41.5493, 92.3655}, {70.7299, 92.2041}}

// who turns a face upright and describes it as a vector (SFace).
func (e *engine) who(img *image.RGBA, f face) ([]float32, error) {
	const side = 112
	s, err := e.model("who.onnx")
	if err != nil {
		return nil, err
	}
	// The best turn, scale and move from places to the marks in the photo.
	var px, py, mx, my float64
	for i := range places {
		px, py, mx, my = px+places[i][0]/5, py+places[i][1]/5, mx+f.marks[i][0]/5, my+f.marks[i][1]/5
	}
	var a, b, size float64
	for i := range places {
		x, y, u, v := places[i][0]-px, places[i][1]-py, f.marks[i][0]-mx, f.marks[i][1]-my
		a, b, size = a+x*u+y*v, b+x*v-y*u, size+u*u+v*v
	}
	// This fits the photo to places, as the model was trained, and is then
	// turned around, because each pixel of the result is looked up in the photo.
	a, b = a/size, -b/size
	d := a*a + b*b
	if d == 0 {
		return make([]float32, 128), nil
	}
	straight := image.NewRGBA(image.Rect(0, 0, side, side))
	for y := range side {
		for x := range side {
			u, v := float64(x)-px, float64(y)-py
			straight.SetRGBA(x, y, bilinear(img, (a*u+b*v)/d+mx, (a*v-b*u)/d+my))
		}
	}
	one := [3]float32{1, 1, 1}
	out, err := s.run("data", []int64{1, 3, side, side}, planes(straight, false, [3]float32{}, one), nil, "fc1")
	if err != nil {
		return nil, err
	}
	return out[0].data, nil
}
