package ai

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/image/draw"
)

func TestDecodeLetters(t *testing.T) {
	step := func(best int) []float32 {
		row := make([]float32, 5)
		row[best] = 0.9
		return row
	}
	var data []float32
	for _, b := range []int{1, 1, 0, 1, 2, 4, 3, 0} { // a a - a b space c
		data = append(data, step(b)...)
	}
	if got := decode(tensor{[]int64{1, 8, 5}, data}, []string{"a", "b", "c"}); got != "aab c" {
		t.Errorf("got %q", got)
	}
}

func TestBlobs(t *testing.T) {
	const w, h = 100, 40
	p := make([]float32, w*h)
	for y := 10; y < 16; y++ {
		for x := 20; x < 60; x++ {
			p[y*w+x] = 0.9
		}
	}
	p[0] = 1 // a speck
	got := blobs(p, w, h)
	if len(got) != 1 || !image.Rect(20, 10, 60, 16).In(got[0]) || got[0].Dy() > 20 {
		t.Errorf("got %v", got)
	}
}

func TestInstallChecksDownloads(t *testing.T) {
	var archive bytes.Buffer
	z := gzip.NewWriter(&archive)
	tw := tar.NewWriter(z)
	for _, f := range []struct{ name, body string }{{"x-1/lib/libx.so.1", "library"}, {"x-1/README", "text"}, {"../../evil", "no"}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(f.body))}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(f.body))
	}
	tw.Close()
	z.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(archive.Bytes()) }))
	defer srv.Close()
	dir := t.TempDir()
	sum := sha256.Sum256(archive.Bytes())
	d := download{name: "x.tgz", url: srv.URL, sha256: hex.EncodeToString(sum[:]), members: map[string]string{"libx.so.1": "libx.so"}}
	if err := d.fetch(context.Background(), dir, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "libx.so")); err != nil || string(raw) != "library" {
		t.Errorf("got %q, %v", raw, err)
	}
	bad := download{name: "y.onnx", url: srv.URL, sha256: strings.Repeat("0", 64)}
	if err := bad.fetch(context.Background(), dir, func(int64) {}); err == nil || bad.here(dir) {
		t.Error("a file with a wrong checksum was kept")
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}

func TestServerNeedsKey(t *testing.T) {
	h := handler(&engine{}, "correct-key-123")
	for key, want := range map[string]int{"": 401, "Bearer wrong": 401, "Bearer correct-key-123": 200} {
		r := httptest.NewRequest("GET", "/health", nil)
		r.Header.Set("Authorization", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%q: got %d, want %d", key, w.Code, want)
		}
	}
}

// TestModels runs the real models. They are a large download, so it only runs
// when VIDEOPLUS_TEST_AI names a folder with them, and VIDEOPLUS_TEST_PHOTOS one
// with the sample pictures of scikit-image.
func TestModels(t *testing.T) {
	dir, photos := os.Getenv("VIDEOPLUS_TEST_AI"), os.Getenv("VIDEOPLUS_TEST_PHOTOS")
	if dir == "" || photos == "" {
		t.Skip("VIDEOPLUS_TEST_AI and VIDEOPLUS_TEST_PHOTOS are not set")
	}
	e, err := open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := e.text("a dog's ball, 42!"); err != nil || len(v) != 512 {
		t.Fatal(len(v), err)
	}
	if got := e.words.encode("a photo of a cat"); !slices.Equal(got, []int64{49406, 320, 1125, 539, 320, 2368, 49407}) {
		t.Errorf("the text was split wrongly: %v", got)
	}
	look := func(name string, change func(image.Image) image.Image) Result {
		t.Helper()
		f, err := os.Open(filepath.Join(photos, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		img, _, err := image.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		if change != nil {
			img = change(img)
		}
		var raw bytes.Buffer
		if err := jpeg.Encode(&raw, img, nil); err != nil {
			t.Fatal(err)
		}
		res, err := e.analyze(&raw)
		if err != nil {
			t.Fatal(name, err)
		}
		t.Logf("%s: tags %v, %d faces, words %q", name, res.Tags, len(res.Faces), res.Words)
		return res
	}
	has := func(r Result, tag string) bool {
		return slices.ContainsFunc(r.Tags, func(x Tag) bool { return x.Name == tag })
	}
	astronaut, cat, coffee, page := look("astronaut.png", nil), look("chelsea.png", nil), look("coffee.png", nil), look("page.png", nil)
	look("rocket.jpg", nil)
	look("motorcycle_left.png", nil)
	if len(astronaut.Faces) != 1 || len(cat.Faces) != 0 || !has(cat, "cat") || !has(coffee, "coffee") || !strings.Contains(strings.ToLower(page.Words), "region") {
		t.Error("the models did not see what is there")
	}
	// The same face, small, darker and turned, is still the same person.
	again := look("astronaut.png", func(img image.Image) image.Image {
		out := image.NewRGBA(image.Rect(0, 0, 1280, 900))
		draw.Draw(out, out.Rect, image.NewUniform(color.Gray{90}), image.Point{}, draw.Src)
		draw.BiLinear.Scale(out, image.Rect(900, 100, 1200, 400), img, img.Bounds(), draw.Src, nil)
		return out
	})
	if len(again.Faces) != 1 {
		t.Fatalf("found %d faces in the small picture", len(again.Faces))
	}
	if a := dot(astronaut.Faces[0].Vector, again.Faces[0].Vector); a < 0.6 {
		t.Errorf("the same face is only %.2f alike", a)
	}
}

func dot(a, b []byte) float64 {
	x, y := make([]float32, len(a)), make([]float32, len(b))
	for i := range a {
		x[i], y[i] = float32(int8(a[i])), float32(int8(b[i]))
	}
	unit(x)
	unit(y)
	var sum float64
	for i := range x {
		sum += float64(x[i]) * float64(y[i])
	}
	return sum
}
