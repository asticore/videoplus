package books_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/asticore/videoplus/internal/all"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/books"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
)

func writeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, text)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	write(t, path, b.Bytes())
}

func write(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func picture() string {
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 6)))
	return b.String()
}

func TestBooks(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}
	s, err := server.New(t.Context(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), module.All())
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
		<-done
		s.Close()
	})

	token := ""
	call := func(method, path string, headers map[string]string, body any, want int, out any) (*http.Response, []byte) {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req, err := http.NewRequest(method, web.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		got, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, want, got)
		}
		if out != nil {
			if err := json.Unmarshal(got, out); err != nil {
				t.Fatal(err)
			}
		}
		return res, got
	}

	var in auth.Login
	call("POST", "/api/setup", nil, auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	token = in.Token
	call("PUT", "/api/modules/books", nil, server.ModuleInput{Enabled: true}, 200, nil)

	dir, audio := t.TempDir(), t.TempDir()
	writeZip(t, filepath.Join(dir, "Writer", "file.epub"), map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OPS/book.opf"/></rootfiles></container>`,
		"OPS/book.opf": `<package><metadata><title>Real Title</title><creator>Real Author</creator></metadata>
			<manifest><item id="a" href="one.xhtml"/><item id="b" href="two%20b.xhtml"/><item id="c" href="c.png" media-type="image/png" properties="cover-image"/></manifest>
			<spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		"OPS/one.xhtml":   "<html>one</html>",
		"OPS/two b.xhtml": "<html>two</html>",
		"OPS/c.png":       picture(),
	})
	writeZip(t, filepath.Join(dir, "Manga", "Manga v02.cbz"), map[string]string{"p10.png": "ten", "p2.png": "two"})
	writeZip(t, filepath.Join(dir, "Manga", "Manga v03.cbr"), map[string]string{"1.png": "first"})
	write(t, filepath.Join(audio, "Speaker", "Tale", "2.mp3"), []byte("x"))
	write(t, filepath.Join(audio, "Speaker", "Tale", "10.mp3"), []byte("x"))
	for kind, folder := range map[string]string{"books": dir, "audiobooks": audio} {
		call("POST", "/api/libraries", nil, library.LibraryInput{Name: kind, Kind: kind, Folders: []library.Folder{{Path: folder}}}, 201, nil)
	}

	var list books.List
	find := func(title string) books.Book {
		for _, b := range list.Books {
			if b.Title == title {
				return b
			}
		}
		return books.Book{}
	}
	for start := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		call("GET", "/api/books/list", nil, nil, 200, &list)
		if list.Total == 4 && find("Real Title").Author == "Real Author" && find("Tale").Author == "Speaker" && find("Manga v03").Series == "Manga" {
			break
		}
		if time.Since(start) > 20*time.Second {
			t.Fatalf("books = %+v", list)
		}
	}
	url := func(title string) string { return "/api/books/item/" + strconv.FormatInt(find(title).ID, 10) }

	var contents books.Contents
	call("GET", url("Real Title")+"/contents", nil, nil, 200, &contents)
	if len(contents.Chapters) != 2 || contents.Chapters[1].Path != "OPS/two b.xhtml" {
		t.Fatalf("contents = %+v", contents)
	}
	res, got := call("GET", url("Real Title")+"/epub/OPS/two%20b.xhtml", nil, nil, 200, nil)
	if string(got) != "<html>two</html>" || !strings.HasPrefix(res.Header.Get("Content-Security-Policy"), "sandbox allow-same-origin;") {
		t.Fatalf("chapter = %q %v", got, res.Header)
	}
	call("GET", "/api/items/"+strconv.FormatInt(find("Real Title").ID, 10)+"/image/poster", nil, nil, 200, nil)
	for _, comic := range []struct{ title, first string }{{"Manga v02", "two"}, {"Manga v03", "first"}} {
		call("GET", url(comic.title)+"/contents", nil, nil, 200, &contents)
		if _, got := call("GET", url(comic.title)+"/page/0", nil, nil, 200, nil); string(got) != comic.first {
			t.Fatalf("page = %q", got)
		}
	}
	var tale books.Detail
	call("GET", url("Tale"), nil, nil, 200, &tale)
	if len(tale.Tracks) != 2 || tale.Tracks[0].Name != "2" || tale.Format != "audio" {
		t.Fatalf("audiobook = %+v", tale)
	}

	// KOReader and the web reader share the place.
	var devices books.Devices
	call("POST", "/api/books/devices/koreader", nil, nil, 200, &devices)
	sum := md5.Sum([]byte(devices.Password))
	ko := map[string]string{"x-auth-user": "admin", "x-auth-key": hex.EncodeToString(sum[:])}
	name := md5.Sum([]byte("file.epub"))
	document := hex.EncodeToString(name[:])
	session := token
	token = ""
	call("GET", "/api/books/koreader/users/auth", map[string]string{"x-auth-user": "admin", "x-auth-key": "wrong"}, nil, 401, nil)
	call("GET", "/api/books/koreader/users/auth", ko, nil, 200, nil)
	call("PUT", "/api/books/koreader/syncs/progress", ko, map[string]any{"document": document, "progress": "/body/DocFragment[2]/body/p[3]", "percentage": 0.6, "device": "Kobo", "device_id": "k"}, 200, nil)
	token = session
	var d books.Detail
	call("GET", url("Real Title"), nil, nil, 200, &d)
	if d.Position == nil || d.Position.Part != 1 || d.Position.Percent != 0.6 {
		t.Fatalf("position = %+v", d.Position)
	}
	call("PUT", url("Real Title")+"/progress", nil, books.Position{Part: 0, Percent: 0.1}, 204, nil)
	token = ""
	if _, got := call("GET", "/api/books/koreader/syncs/progress/"+document, ko, nil, 200, nil); !bytes.Contains(got, []byte("DocFragment[1]")) {
		t.Fatalf("sync = %s", got)
	}
	call("GET", url("Real Title"), nil, nil, 401, nil)
	token = session

	// Someone without the library sees none of it.
	call("POST", "/api/users", nil, auth.UserInput{Name: "Guest", Email: "guest@example.com", Password: "password1", Role: auth.RoleGuest}, 201, nil)
	token = ""
	call("POST", "/api/auth/login", nil, auth.Credentials{Name: "Guest", Password: "password1"}, 200, &in)
	token = in.Token
	call("GET", "/api/books/list", nil, nil, 200, &list)
	if list.Total != 0 {
		t.Fatalf("guest sees %+v", list)
	}

	// Reading apps use OPDS with the e-reader password.
	call("GET", "/api/books/list", nil, nil, 200, &list)
	var theirs books.Devices
	call("POST", "/api/books/devices/koreader", nil, nil, 200, &theirs)
	token = ""
	basic := func(name, password string) map[string]string {
		return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(name+":"+password))}
	}
	admin := basic("Admin", devices.Password)
	if res, _ := call("GET", "/api/books/opds", nil, nil, 401, nil); !strings.HasPrefix(res.Header.Get("WWW-Authenticate"), "Basic ") {
		t.Fatalf("no sign-in asked for: %v", res.Header)
	}
	call("GET", "/api/books/opds", basic("Admin", "wrong"), nil, 401, nil)
	call("GET", "/api/books/opds", admin, nil, 200, nil)
	call("GET", "/api/books/opds/search.xml", admin, nil, 200, nil)
	_, feed := call("GET", "/api/books/opds/books/all?q=Real", admin, nil, 200, nil)
	var catalog struct {
		Entries []struct {
			Title string `xml:"title"`
			Links []struct {
				Rel  string `xml:"rel,attr"`
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(feed, &catalog); err != nil || len(catalog.Entries) != 1 || catalog.Entries[0].Title != "Real Title" {
		t.Fatalf("%v %s", err, feed)
	}
	links := catalog.Entries[0].Links
	for _, l := range links {
		if _, got := call("GET", l.Href, admin, nil, 200, nil); len(got) == 0 {
			t.Fatalf("%s is empty", l.Href)
		}
		call("GET", l.Href, basic("Guest", theirs.Password), nil, 404, nil)
	}
	if len(links) != 3 {
		t.Fatalf("links = %+v", links)
	}
	if _, got := call("GET", "/api/books/opds/books/all", basic("Guest", theirs.Password), nil, 200, nil); bytes.Contains(got, []byte("<entry>")) {
		t.Fatalf("guest sees %s", got)
	}
}
