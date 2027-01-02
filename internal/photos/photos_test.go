package photos_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/draw"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/photos"
	"github.com/asticore/videoplus/internal/server"
)

type app struct {
	t   *testing.T
	url string
	dir string
}

func start(t *testing.T) (*app, string) {
	t.Helper()
	cfg := config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}
	s, err := server.New(t.Context(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), []module.Module{photos.Module})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	web := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		web.Close()
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		s.Close()
	})
	a := &app{t, web.URL, cfg.DataDir}
	var in auth.Login
	a.do("POST", "/api/setup", "", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	return a, in.Token
}

func (a *app) send(method, path, token string, body []byte, change func(*http.Request)) (int, []byte, http.Header) {
	a.t.Helper()
	req, err := http.NewRequest(method, a.url+path, bytes.NewReader(body))
	if err != nil {
		a.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if change != nil {
		change(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	return res.StatusCode, got, res.Header
}

func (a *app) do(method, path, token string, body any, want int, out any) {
	a.t.Helper()
	raw, ok := body.([]byte)
	if !ok {
		raw, _ = json.Marshal(body)
	}
	code, got, _ := a.send(method, path, token, raw, nil)
	if code != want {
		a.t.Fatalf("%s %s = %d, want %d: %s", method, path, code, want, got)
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			a.t.Fatalf("%s %s: %v: %s", method, path, err, got)
		}
	}
}

// user adds an account and signs in.
func (a *app) user(admin, name string) (int64, string) {
	a.t.Helper()
	var u struct{ ID int64 }
	a.do("POST", "/api/users", admin, map[string]any{"name": name, "email": name + "@example.com", "password": "password1", "role": "member", "allLibraries": true, "libraries": []int64{}}, 201, &u)
	var in auth.Login
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: name, Password: "password1"}, 200, &in)
	return u.ID, in.Token
}

// until waits for a list of photos to be as it should.
func (a *app) until(token, query string, ok func(photos.PhotoPage) bool) photos.PhotoPage {
	a.t.Helper()
	var p photos.PhotoPage
	for range 600 {
		a.do("GET", "/api/photos/items?"+query, token, nil, 200, &p)
		if ok(p) {
			return p
		}
		time.Sleep(25 * time.Millisecond)
	}
	a.t.Fatalf("the photos never got there: %+v", p)
	return p
}

// read waits for n photos that have all been looked at.
func (a *app) read(token, query string, n int) photos.PhotoPage {
	a.t.Helper()
	return a.until(token, query, func(p photos.PhotoPage) bool {
		return p.Total == n && !slices.ContainsFunc(p.Items, func(x photos.Photo) bool { return x.State == 0 })
	})
}

type shot struct {
	seed        uint64
	taken       string // 2006:01:02 15:04:05
	lat, lon    float64
	orientation int
	w, h        int
	noise       uint64 // tiny differences
}

func (s shot) image() image.Image {
	if s.w == 0 {
		s.w, s.h = 640, 480
	}
	r := rand.New(rand.NewPCG(s.seed, 7))
	small := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for i := range small.Pix {
		small.Pix[i] = uint8(r.IntN(256)) | uint8(i%4/3*255)
	}
	img := image.NewRGBA(image.Rect(0, 0, s.w, s.h))
	draw.BiLinear.Scale(img, img.Rect, small, small.Rect, draw.Src, nil)
	n := rand.New(rand.NewPCG(s.noise, 1))
	for range int(min(s.noise, 1)) * 500 {
		img.SetRGBA(n.IntN(s.w), n.IntN(s.h), color.RGBA{255, 255, 255, 255})
	}
	return img
}

// jpeg makes a photo with the details that a camera saves.
func (s shot) jpeg(t *testing.T) []byte {
	t.Helper()
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, s.image(), nil); err != nil {
		t.Fatal(err)
	}
	if s.taken == "" && s.lat == 0 && s.orientation == 0 {
		return raw.Bytes()
	}
	e := exif(s)
	head := append([]byte{0xff, 0xd8, 0xff, 0xe1, byte((len(e) + 8) >> 8), byte(len(e) + 8)}, "Exif\x00\x00"...)
	return append(append(head, e...), raw.Bytes()[2:]...)
}

type entry struct {
	tag, kind uint16
	count     uint32
	data      []byte
}

func exif(s shot) []byte {
	le := binary.LittleEndian
	short := func(v int) []byte { return le.AppendUint16(nil, uint16(v)) }
	text := func(tag uint16, v string) entry { return entry{tag, 2, uint32(len(v) + 1), append([]byte(v), 0)} }
	degrees := func(tag uint16, v float64) entry {
		v = math.Abs(v)
		var b []byte
		for _, n := range []float64{math.Floor(v), 0, math.Mod(v, 1) * 3600} {
			b = le.AppendUint32(le.AppendUint32(b, uint32(math.Round(n*1000))), 1000)
		}
		return entry{tag, 5, 3, b}
	}
	dir := func(at int, list []entry) []byte {
		out := short(len(list))
		extra := at + 2 + 12*len(list) + 4
		var tail []byte
		for _, e := range list {
			out = le.AppendUint32(le.AppendUint16(le.AppendUint16(out, e.tag), e.kind), e.count)
			if len(e.data) <= 4 {
				out = append(out, append(slices.Clone(e.data), 0, 0, 0, 0)[:4]...)
			} else {
				out = le.AppendUint32(out, uint32(extra+len(tail)))
				tail = append(tail, e.data...)
			}
		}
		return append(append(out, 0, 0, 0, 0), tail...)
	}
	main := []entry{text(0x10f, "Testcam"), text(0x110, "One")}
	if s.orientation != 0 {
		main = append(main, entry{0x112, 3, 1, short(s.orientation)})
	}
	size := func(n int) int { return len(dir(0, append(slices.Clone(main), make([]entry, n)...))) }
	camera := dir(0, []entry{text(0x9003, s.taken)})
	at := 8 + size(2)
	cam := dir(at, []entry{text(0x9003, s.taken)})
	main = append(main, entry{0x8769, 4, 1, le.AppendUint32(nil, uint32(at))})
	gpsAt := at + len(camera)
	var gps []byte
	if s.lat != 0 {
		ns, ew := "N", "E"
		if s.lat < 0 {
			ns = "S"
		}
		if s.lon < 0 {
			ew = "W"
		}
		gps = dir(gpsAt, []entry{text(1, ns), degrees(2, s.lat), text(3, ew), degrees(4, s.lon)})
		main = append(main, entry{0x8825, 4, 1, le.AppendUint32(nil, uint32(gpsAt))})
	} else {
		main = append(main, entry{0xfffe, 3, 1, short(0)})
	}
	return slices.Concat([]byte("II*\x00\x08\x00\x00\x00"), dir(8, main), cam, gps)
}

func write(t *testing.T, raw []byte, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func (a *app) library(token, dir string) int64 {
	a.t.Helper()
	var l library.Library
	a.do("POST", "/api/libraries", token, library.LibraryInput{Name: "Family", Kind: "photos", Folders: []library.Folder{{Path: dir}}}, 201, &l)
	return l.ID
}

func ms(t *testing.T, v string) int64 {
	t.Helper()
	x, err := time.Parse("2006:01:02 15:04:05", v)
	if err != nil {
		t.Fatal(err)
	}
	return x.UnixMilli()
}

func TestTimelinePlacesAndMap(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	write(t, shot{seed: 1, taken: "2020:06:01 23:30:00", lat: 48.8584, lon: 2.2945}.jpeg(t), dir, "paris.jpg")
	write(t, shot{seed: 2, taken: "2020:06:02 09:00:00", lat: 48.8606, lon: 2.3376}.jpeg(t), dir, "louvre.jpg")
	write(t, shot{seed: 3, taken: "2021:01:05 12:00:00", lat: -33.8568, lon: 151.2153, orientation: 6}.jpeg(t), dir, "sydney.jpg")
	write(t, shot{seed: 4}.jpeg(t), dir, "IMG_20190304_050607.jpg")
	write(t, []byte("this is not a picture"), dir, "broken.jpg")
	write(t, []byte("notes"), dir, "notes.txt")
	a.library(admin, dir)
	p := a.read(admin, "", 5)

	byTime := map[int64]photos.Photo{}
	for _, x := range p.Items {
		byTime[x.TakenAt] = x
	}
	sydney := byTime[ms(t, "2021:01:05 12:00:00")]
	if sydney.ID == 0 || sydney.Width != 480 || sydney.Height != 640 {
		t.Errorf("the turned photo is %+v", sydney)
	}
	if byTime[ms(t, "2019:03:04 05:06:07")].ID == 0 {
		t.Error("the date in the file name was not used")
	}
	if n := len(slices.DeleteFunc(slices.Clone(p.Items), func(x photos.Photo) bool { return x.State != 2 })); n != 1 {
		t.Errorf("%d photos have no picture, want 1", n)
	}

	var months []photos.Month
	a.do("GET", "/api/photos/timeline", admin, nil, 200, &months)
	if !slices.Contains(months, photos.Month{Month: "2020-06", Count: 2}) || !slices.Contains(months, photos.Month{Month: "2021-01", Count: 1}) {
		t.Errorf("timeline: %+v", months)
	}
	a.until(admin, "month=2020-06", func(p photos.PhotoPage) bool { return p.Total == 2 })
	a.until(admin, "to=2020-06-01&from=2020-06-01", func(p photos.PhotoPage) bool { return p.Total == 1 })

	var places []photos.Place
	a.do("GET", "/api/photos/places", admin, nil, 200, &places)
	if len(places) != 2 || places[0].City != "Paris" || places[0].Count != 2 || places[0].Name != "France" || places[1].City != "Sydney" {
		t.Errorf("places: %+v", places)
	}
	a.until(admin, "country=FR", func(p photos.PhotoPage) bool { return p.Total == 2 })
	for missing, want := range map[string]int{"date": 1, "picture": 1, "album": 5, "description": 5} {
		a.until(admin, "missing="+missing, func(p photos.PhotoPage) bool { return p.Total == want })
	}
	var cameras []photos.Camera
	if a.do("GET", "/api/photos/cameras", admin, nil, 200, &cameras); len(cameras) != 1 || cameras[0].Count != 3 {
		t.Errorf("cameras: %+v", cameras)
	}
	a.until(admin, "text=france+2020", func(p photos.PhotoPage) bool { return p.Total == 2 })
	a.until(admin, "text=testcam+january", func(p photos.PhotoPage) bool { return p.Total == 1 })

	var spots photos.Spots
	a.do("GET", "/api/photos/map?zoom=3", admin, nil, 200, &spots)
	if len(spots.Spots) != 2 || spots.Spots[1].Count != 2 || spots.NoPlace != 2 {
		t.Errorf("zoomed out: %+v", spots)
	}
	a.do("GET", "/api/photos/map?zoom=16&south=48&north=49&west=2&east=3", admin, nil, 200, &spots)
	if len(spots.Spots) != 2 || spots.Spots[0].Count != 1 {
		t.Errorf("zoomed in: %+v", spots)
	}

	// A missing place can be filled in, and finds its town.
	missing := byTime[ms(t, "2019:03:04 05:06:07")].ID
	a.do("PUT", "/api/photos/items", admin, map[string]any{"ids": []int64{missing}, "lat": 52.3731, "lon": 4.8926, "description": "Canal"}, 204, nil)
	var d photos.Detail
	a.do("GET", fmt.Sprintf("/api/photos/items/%d", missing), admin, nil, 200, &d)
	if d.City != "Amsterdam" || d.Country != "NL" || d.Description != "Canal" {
		t.Errorf("after the edit: %+v", d)
	}
	a.do("PUT", "/api/photos/items", admin, map[string]any{"ids": []int64{missing}, "lat": 520, "lon": 4}, 400, nil)

	code, raw, h := a.send("GET", fmt.Sprintf("/api/photos/items/%d/thumb/small?v=%s", sydney.ID, sydney.Version), admin, nil, nil)
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if code != 200 || err != nil || img.Bounds().Dx() != 300 || img.Bounds().Dy() != 400 || !strings.Contains(h.Get("Cache-Control"), "immutable") {
		t.Errorf("small picture: %d %v %v", code, err, h)
	}
	a.do("GET", fmt.Sprintf("/api/photos/items/%d/thumb/ai", sydney.ID), admin, nil, 404, nil)
	a.do("GET", fmt.Sprintf("/api/photos/items/%d/original", sydney.ID), "", nil, 401, nil)

	var towns []photos.Label
	a.do("GET", "/api/photos/map/towns?text=amsterd", admin, nil, 200, &towns)
	if len(towns) == 0 || towns[0].Name != "Amsterdam" || towns[0].Country == "" {
		t.Errorf("towns: %+v", towns)
	}
	a.do("PUT", "/api/photos/map/source", admin, photos.MapSource{Kind: "custom", URL: "https://tile.openstreetmap.org/{z}/{x}/{y}.png"}, 400, nil)
	a.do("GET", "/api/photos/map/tiles/0/0/0", admin, nil, 404, nil)
}

// Tiles come through the server and are kept.
func TestMapTiles(t *testing.T) {
	a, admin := start(t)
	asked := 0
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.URL.Path != "/2/1/3.png" {
			t.Errorf("asked for %s with %v", r.URL, r.Header)
		}
		w.Write([]byte("\x89PNG\r\n\x1a\n and so on"))
	}))
	defer src.Close()
	_, kid := a.user(admin, "Kid")
	a.do("PUT", "/api/photos/map/source", kid, photos.MapSource{Kind: "builtin"}, 403, nil)
	a.do("PUT", "/api/photos/map/source", admin, photos.MapSource{Kind: "custom", URL: src.URL + "/{z}/{x}/{y}.png?key=secret"}, 200, nil)
	for range 2 {
		code, _, h := a.send("GET", "/api/photos/map/tiles/2/1/3", kid, nil, nil)
		if code != 200 || h.Get("Content-Type") != "image/png" {
			t.Errorf("tile: %d %v", code, h)
		}
	}
	if asked != 1 {
		t.Errorf("the source was asked %d times, want 1", asked)
	}
	a.do("GET", "/api/photos/map/tiles/2/9/0", kid, nil, 404, nil)
	var m photos.MapSource
	a.do("GET", "/api/photos/map/source", kid, nil, 200, &m)
	if strings.Contains(m.URL, "secret") {
		t.Error("the key of the map source is shown to everyone")
	}
}

// Personal photos stay private, also from the admin, until their owner shares.
func TestSpacesAndSharing(t *testing.T) {
	a, admin := start(t)
	_, ann := a.user(admin, "Ann")
	bobID, bob := a.user(admin, "Bob")
	up := func(token, name string, s shot) {
		t.Helper()
		a.do("PUT", "/api/photos/uploads?name="+url.QueryEscape(name), token, s.jpeg(t), 200, nil)
	}
	up(ann, "one.jpg", shot{seed: 1, taken: "2022:02:02 10:00:00"})
	up(ann, "two.jpg", shot{seed: 2, taken: "2022:02:03 10:00:00"})
	mine := a.read(ann, "", 2)
	one, two := mine.Items[1].ID, mine.Items[0].ID
	path := fmt.Sprintf("/api/photos/items/%d", one)
	for _, token := range []string{admin, bob} {
		a.read(token, "", 0)
		for _, p := range []string{path, path + "/thumb/small", path + "/original", fmt.Sprintf("/api/items/%d", one)} {
			a.do("GET", p, token, nil, 404, nil)
		}
		a.do("POST", "/api/photos/trash", token, photos.IDs{IDs: []int64{one}}, 404, nil)
		a.do("PUT", "/api/photos/items", token, map[string]any{"ids": []int64{one}, "favorite": true}, 404, nil)
	}

	// An album shows one photo to Bob, but not its file path or neighbours.
	var al photos.Album
	a.do("POST", "/api/photos/albums", ann, photos.AlbumInput{Name: "Trip", IDs: []int64{one}}, 200, &al)
	albumPath := fmt.Sprintf("/api/photos/albums/%d", al.ID)
	a.do("GET", albumPath, bob, nil, 404, nil)
	a.do("PUT", albumPath+"/members", ann, photos.Members{Members: []photos.Member{{ID: bobID}}}, 200, nil)
	var d photos.Detail
	a.do("GET", path, bob, nil, 200, &d)
	if d.Path != "" || d.CanChange {
		t.Errorf("Bob sees too much: %+v", d)
	}
	a.do("GET", fmt.Sprintf("/api/photos/items/%d", two), bob, nil, 404, nil)
	a.do("POST", albumPath+"/items", bob, photos.IDs{IDs: []int64{one}}, 403, nil)
	a.do("DELETE", albumPath, bob, nil, 403, nil)
	a.do("POST", "/api/photos/trash", bob, photos.IDs{IDs: []int64{one}}, 403, nil)

	// An automatic album follows what its owner can see.
	a.do("POST", "/api/photos/albums", ann, photos.AlbumInput{Name: "February 3", Rule: &photos.Filter{From: "2022-02-03"}}, 200, &al)
	a.do("PUT", fmt.Sprintf("/api/photos/albums/%d/members", al.ID), ann, photos.Members{Members: []photos.Member{{ID: bobID}}}, 200, nil)
	a.do("GET", fmt.Sprintf("/api/photos/items/%d", two), bob, nil, 200, nil)
	a.until(bob, fmt.Sprintf("album=%d", al.ID), func(p photos.PhotoPage) bool { return p.Total == 1 && p.Items[0].ID == two })

	// A partner sees everything, and may change nothing.
	a.do("PUT", "/api/photos/spaces/mine/partners", ann, photos.Partners{Users: []int64{bobID}}, 204, nil)
	a.read(bob, "", 2)
	a.do("PUT", "/api/photos/items", bob, map[string]any{"ids": []int64{two}, "description": "mine"}, 403, nil)
	a.do("PUT", "/api/photos/spaces/mine/partners", ann, photos.Partners{Users: []int64{}}, 204, nil)
	a.read(bob, "", 0)
	a.read(admin, "", 0)
}

func TestUploadsBinAndCopies(t *testing.T) {
	a, admin := start(t)
	raw := shot{seed: 5, taken: "2023:07:08 09:10:11"}.jpeg(t)
	var up photos.Uploaded
	a.do("PUT", "/api/photos/uploads?name=IMG_1.JPG", admin, raw, 200, &up)
	if up.Status != "saved" {
		t.Errorf("first upload: %+v", up)
	}
	a.do("PUT", "/api/photos/uploads?name=other.jpg", admin, raw, 200, &up)
	if up.Status != "already" {
		t.Errorf("second upload: %+v", up)
	}
	a.do("PUT", "/api/photos/uploads?name=evil.html", admin, []byte("<script>"), 400, nil)
	a.do("PUT", "/api/photos/uploads?name="+url.QueryEscape("../../../out.jpg"), admin, shot{seed: 6, taken: "2023:07:08 09:10:12"}.jpeg(t), 200, nil)
	if _, err := os.Stat(filepath.Join(a.dir, "out.jpg")); err == nil {
		t.Error("an upload got out of its folder")
	}
	// Two different photos with one name are both kept.
	a.do("PUT", "/api/photos/uploads?name=IMG_1.JPG", admin, shot{seed: 5, noise: 3, taken: "2023:07:08 09:10:15"}.jpeg(t), 200, &up)
	p := a.read(admin, "", 3)

	check := func(want string) {
		t.Helper()
		var state []photos.Checked
		sum := up.SHA256
		a.do("POST", "/api/photos/uploads/check", admin, photos.CheckInput{Files: []photos.CheckFile{{SHA256: sum, Size: int64(len(shot{seed: 5, noise: 3, taken: "2023:07:08 09:10:15"}.jpeg(t)))}}}, 200, &state)
		if len(state) != 1 || state[0].State != want {
			t.Errorf("check: %+v, want %s", state, want)
		}
	}
	check("here")

	var sim []photos.Similar
	a.do("GET", "/api/photos/similar", admin, nil, 200, &sim)
	if len(sim) != 1 || len(sim[0].Items) != 2 || sim[0].Exact {
		t.Fatalf("similar: %+v", sim)
	}

	gone := p.Items[0].ID
	files := func() int {
		n := 0
		filepath.WalkDir(a.dir, func(p string, e os.DirEntry, _ error) error {
			if strings.HasSuffix(strings.ToLower(p), ".jpg") && !strings.Contains(p, "cache") {
				n++
			}
			return nil
		})
		return n
	}
	before := files()
	a.do("POST", "/api/photos/trash/delete", admin, photos.IDs{IDs: []int64{gone}}, 400, nil)
	a.do("POST", "/api/photos/trash", admin, photos.IDs{IDs: []int64{gone}}, 204, nil)
	a.read(admin, "", 2)
	if bin := a.read(admin, "trash=1", 1); bin.Items[0].ID != gone {
		t.Error("the bin has another photo")
	}
	check("deleted")
	a.do("GET", fmt.Sprintf("/api/photos/items/%d/thumb/small", gone), admin, nil, 200, nil)
	a.do("PUT", "/api/photos/uploads?name=IMG_1.JPG", admin, shot{seed: 5, noise: 3, taken: "2023:07:08 09:10:15"}.jpeg(t), 200, &up)
	if up.Status != "already" || files() != before {
		t.Errorf("a deleted photo came back: %+v", up)
	}
	a.do("POST", "/api/photos/trash/restore", admin, photos.IDs{IDs: []int64{gone}}, 204, nil)
	a.read(admin, "", 3)
	a.do("GET", fmt.Sprintf("/api/photos/items/%d/original", gone), admin, nil, 200, nil)
	check("here")

	a.do("POST", "/api/photos/similar/keep", admin, photos.IDs{IDs: []int64{sim[0].Items[0].ID, sim[0].Items[1].ID}}, 204, nil)
	a.do("GET", "/api/photos/similar", admin, nil, 200, &sim)
	if len(sim) != 0 {
		t.Errorf("a group that was kept is shown again: %+v", sim)
	}

	a.do("POST", "/api/photos/trash", admin, photos.IDs{IDs: []int64{gone}}, 204, nil)
	a.do("POST", "/api/photos/trash/delete", admin, photos.IDs{IDs: []int64{gone}}, 204, nil)
	a.read(admin, "trash=1", 0)
	if files() != before-1 {
		t.Errorf("%d files are left, want %d", files(), before-1)
	}
}

func TestLinks(t *testing.T) {
	a, admin := start(t)
	_, bob := a.user(admin, "Bob")
	a.do("PUT", "/api/photos/uploads?name=home.jpg", admin, shot{seed: 1, taken: "2022:02:02 10:00:00", lat: 52, lon: 5}.jpeg(t), 200, nil)
	a.do("PUT", "/api/photos/uploads?name=private.jpg", admin, shot{seed: 2, taken: "2022:02:03 10:00:00"}.jpeg(t), 200, nil)
	p := a.read(admin, "", 2)
	var al photos.Album
	a.do("POST", "/api/photos/albums", admin, photos.AlbumInput{Name: "Party", IDs: []int64{p.Items[1].ID}}, 200, &al)
	links := fmt.Sprintf("/api/photos/albums/%d/links", al.ID)
	a.do("POST", links, bob, photos.LinkInput{}, 404, nil)
	var l []photos.Link
	a.do("POST", links, admin, photos.LinkInput{Days: 7}, 200, &l)
	a.do("POST", links, admin, photos.LinkInput{Upload: true}, 200, &l)
	look, send := l[0].URL, l[1].URL

	if code, _, h := a.send("GET", look, "", nil, nil); code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "text/html") || h.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("page: %d %v", code, h)
	}
	var page photos.LinkPage
	a.do("GET", look+"/items", "", nil, 200, &page)
	if page.Album != "Party" || page.Upload || len(page.Items) != 1 {
		t.Fatalf("link: %+v", page)
	}
	code, raw, _ := a.send("GET", fmt.Sprintf("%s/thumb/%d/large", look, page.Items[0].ID), "", nil, nil)
	if code != 200 || bytes.Contains(raw, []byte("Exif")) || bytes.Contains(raw, []byte("Testcam")) {
		t.Errorf("picture: %d, and it may tell where it was taken", code)
	}
	a.do("GET", fmt.Sprintf("%s/thumb/%d/large", look, p.Items[0].ID), "", nil, 404, nil)
	a.do("PUT", look+"/upload?name=x.jpg", "", raw, 403, nil)

	a.do("GET", send+"/items", "", nil, 200, &page)
	if !page.Upload || len(page.Items) != 0 {
		t.Errorf("upload link: %+v", page)
	}
	a.do("GET", fmt.Sprintf("%s/thumb/%d/small", send, p.Items[1].ID), "", nil, 404, nil)
	a.do("PUT", send+"/upload?name=guest.jpg", "", shot{seed: 9, taken: "2022:02:02 11:00:00"}.jpeg(t), 200, nil)
	a.read(admin, fmt.Sprintf("album=%d", al.ID), 2)

	a.do("DELETE", fmt.Sprintf("%s/%d", links, l[0].ID), admin, nil, 200, nil)
	a.do("GET", look+"/items", "", nil, 404, nil)
}

func TestImports(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "takeout-1.zip"))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	add := func(name string, raw []byte) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(raw)
	}
	const year, trip = "Takeout/Google Photos/Photos from 2018/", "Takeout/Google Photos/Trip/"
	beach, second := shot{seed: 1}.jpeg(t), shot{seed: 2}.jpeg(t)
	add(year+"beach.jpg", beach)
	add(year+"beach.jpg.supplemental-metada.json", []byte(`{"title":"beach.jpg","description":"By the sea","favorited":true,"photoTakenTime":{"timestamp":"1530000000"},"geoData":{"latitude":52.3731,"longitude":4.8926}}`))
	add(year+"beach(1).jpg", second)
	add(year+"beach.jpg(1).json", []byte(`{"title":"beach.jpg","photoTakenTime":{"timestamp":"1540000000"},"geoData":{"latitude":0,"longitude":0}}`))
	add(year+"old.jpg", shot{seed: 3}.jpeg(t))
	add(year+"old.jpg.json", []byte(`{"title":"old.jpg","trashed":true,"photoTakenTime":{"timestamp":"1540000000"}}`))
	add(year+"metadata.json", []byte(`{"title":"Photos from 2018"}`))
	add(trip+"beach.jpg", beach)
	add(trip+"metadata.json", []byte(`{"title":"Our trip"}`))
	if err := errorsJoin(z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	write(t, shot{seed: 4}.jpeg(t), dir, "Synology", "holiday.jpg")
	write(t, shot{seed: 4}.jpeg(t), dir, "Synology", "@eaDir", "holiday.jpg", "SYNOPHOTO_THUMB_XL.jpg")
	write(t, shot{seed: 5}.jpeg(t), dir, "iCloud", "Photos", "IMG_7.JPG")
	write(t, []byte("imgName,fileChecksum,favorite,hidden,deleted,originalCreationDate,viewCount,importDate\nIMG_7.JPG,x,yes,no,no,\"Friday August 3,2018 4:52 PM GMT\",1,\"\"\n"), dir, "iCloud", "Photos", "Photo Details.csv")
	write(t, []byte("Images\nIMG_7.JPG\n"), dir, "iCloud", "Albums", "Summer.csv")

	var st photos.ImportState
	finish := func() {
		t.Helper()
		for range 400 {
			a.do("GET", "/api/photos/import", admin, nil, 200, &st)
			if !st.Running {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("the import did not finish")
	}
	_, bob := a.user(admin, "Bob")
	var me struct{ ID int64 }
	a.do("GET", "/api/me", admin, nil, 200, &me)
	in := photos.ImportInput{User: me.ID, Kind: "folder", Path: dir}
	a.do("POST", "/api/photos/import", bob, in, 403, nil)
	a.do("POST", "/api/photos/import", admin, in, 200, nil)
	finish()
	if st.Saved != 4 || st.Already != 1 || st.Failed != 0 || st.Error != "" {
		t.Fatalf("import: %+v", st)
	}
	a.read(admin, "", 4)
	fav := a.read(admin, "favorite=1&text=sea", 1)
	var d photos.Detail
	a.do("GET", fmt.Sprintf("/api/photos/items/%d", fav.Items[0].ID), admin, nil, 200, &d)
	if d.City != "Amsterdam" || time.UnixMilli(d.TakenAt).UTC().Format("2006-01") != "2018-06" || len(d.Albums) != 1 || d.Albums[0].Name != "Our trip" {
		t.Errorf("the first photo lost details: %+v", d)
	}
	a.read(admin, "month=2018-10", 1)
	var albums []photos.Album
	a.do("GET", "/api/photos/albums", admin, nil, 200, &albums)
	names := []string{}
	for _, x := range albums {
		names = append(names, fmt.Sprint(x.Name, x.Count))
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"Our trip1", "Summer1"}) {
		t.Errorf("albums: %v", names)
	}
	// A second time changes nothing.
	a.do("POST", "/api/photos/import", admin, in, 200, nil)
	finish()
	if st.Saved != 0 || st.Already != 5 {
		t.Errorf("import again: %+v", st)
	}

	immich := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "k1" {
			http.Error(w, "no", 401)
			return
		}
		var q struct {
			AlbumIDs []string `json:"albumIds"`
		}
		json.NewDecoder(r.Body).Decode(&q)
		switch {
		case r.URL.Path == "/api/albums":
			io.WriteString(w, `[{"id":"al","albumName":"From Immich"}]`)
		case r.URL.Path == "/api/search/metadata":
			io.WriteString(w, `{"assets":{"items":[{"id":"as","originalFileName":"im.jpg","isFavorite":true,"localDateTime":"2017-05-06T07:08:09.000Z","fileModifiedAt":"2017-05-06T05:08:09.000Z","exifInfo":{"latitude":48.85,"longitude":2.35,"description":"Tower"}}],"nextPage":null}}`)
		case r.URL.Path == "/api/assets/as/original":
			w.Write(shot{seed: 8}.jpeg(t))
		default:
			http.NotFound(w, r)
		}
	}))
	defer immich.Close()
	a.do("POST", "/api/photos/import", admin, photos.ImportInput{User: me.ID, Kind: "immich", URL: immich.URL, Key: "wrong"}, 400, nil)
	a.do("POST", "/api/photos/import", admin, photos.ImportInput{User: me.ID, Kind: "immich", URL: immich.URL + "/", Key: "k1"}, 200, nil)
	finish()
	if st.Saved != 1 || st.Error != "" {
		t.Errorf("Immich: %+v", st)
	}
	if got := a.read(admin, "text=tower&favorite=1&city=Paris", 1); got.Items[0].TakenAt != ms(t, "2017:05:06 07:08:09") {
		t.Errorf("Immich photo: %+v", got)
	}
}

func errorsJoin(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func TestWebDAV(t *testing.T) {
	a, admin := start(t)
	var key struct{ Key string }
	a.do("POST", "/api/me/keys", admin, map[string]string{"name": "Phone"}, 201, &key)
	sign := func(r *http.Request) { r.SetBasicAuth("Admin", key.Key) }
	dav := func(method, p string, body []byte, want int, change func(*http.Request)) []byte {
		t.Helper()
		code, got, _ := a.send(method, "/api/photos/dav/"+p, "", body, func(r *http.Request) {
			sign(r)
			if change != nil {
				change(r)
			}
		})
		if code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, p, code, want, got)
		}
		return got
	}
	if code, _, h := a.send("PROPFIND", "/api/photos/dav/", "", nil, nil); code != 401 || h.Get("WWW-Authenticate") == "" {
		t.Errorf("without a password: %d %v", code, h)
	}
	raw := shot{seed: 1, taken: "2024:01:02 03:04:05"}.jpeg(t)
	dav("MKCOL", "Camera", nil, 201, nil)
	dav("PUT", "Camera/a.jpg", raw, 201, nil)
	if got := dav("GET", "Camera/a.jpg", nil, 200, nil); !bytes.Equal(got, raw) {
		t.Error("the photo changed on its way")
	}
	if got := string(dav("PROPFIND", "Camera", nil, 207, func(r *http.Request) { r.Header.Set("Depth", "1") })); !strings.Contains(got, "a.jpg") || strings.Contains(got, ".videoplus") {
		t.Errorf("folder list: %s", got)
	}
	a.read(admin, "", 1)
	code, _, _ := a.send("DELETE", "/api/photos/dav/Camera/a.jpg", "", nil, sign)
	if code < 400 {
		t.Errorf("an app could delete a photo: %d", code)
	}
	dav("PUT", "Camera/a.jpg", shot{seed: 2, taken: "2024:01:02 03:04:06"}.jpeg(t), 201, nil)
	if got := dav("GET", "Camera/a.jpg", nil, 200, nil); !bytes.Equal(got, raw) {
		t.Error("an app could replace a photo")
	}
	a.read(admin, "", 2)
	dav("PUT", "notes.txt", []byte("no"), 400, nil)
}

// HEIC files hold their picture in tiles. Live Photos and raw files share an item.
func TestHEICLiveAndRaw(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is not installed")
	}
	a, admin := start(t)
	dir := t.TempDir()
	movie := filepath.Join(dir, "IMG_2.MOV")
	if out, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=1", "-c:v", "mpeg4", "-metadata", "creation_time=2022-03-04T05:06:07Z", movie).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	write(t, shot{seed: 1, taken: "2022:03:04 05:06:07"}.jpeg(t), dir, "IMG_2.JPG")
	raw, err := os.ReadFile(movie)
	if err != nil {
		t.Fatal(err)
	}
	write(t, raw, dir, "clip.mov")
	a.library(admin, dir)
	p := a.read(admin, "", 2)
	i := slices.IndexFunc(p.Items, func(x photos.Photo) bool { return x.Live })
	if i < 0 || p.Items[i].Video {
		t.Fatalf("no Live Photo: %+v", p.Items)
	}
	clip := p.Items[1-i]
	if !clip.Video || clip.DurationMs < 900 || clip.Width != 320 || clip.State != 1 {
		t.Errorf("video: %+v", clip)
	}
	code, got, _ := a.send("GET", fmt.Sprintf("/api/photos/items/%d/motion", p.Items[i].ID), admin, nil, nil)
	if code != 200 || !bytes.Equal(got, raw) {
		t.Errorf("motion: %d, %d bytes", code, len(got))
	}
}
