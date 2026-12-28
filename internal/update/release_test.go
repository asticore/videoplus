package update

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleases(t *testing.T) {
	var packed bytes.Buffer
	z := gzip.NewWriter(&packed)
	z.Write([]byte("not the program that was summed"))
	z.Close()
	var web *httptest.Server
	web = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			http.NotFound(w, r) // what GitHub says about a private repository
			return
		}
		switch r.URL.Path {
		case "/releases":
			asset := func(v string) string {
				return fmt.Sprintf(`[{"name":%q,"url":"%s/program"},{"name":"SHA256SUMS.txt","url":"%s/sums"}]`, Asset(v), web.URL, web.URL)
			}
			fmt.Fprintf(w, `[{"tag_name":"v1.1.0","assets":%s},{"tag_name":"v1.2.0-beta.1","prerelease":true,"assets":%s},{"tag_name":"v9.0.0","draft":true}]`, asset("1.1.0"), asset("1.2.0-beta.1"))
		case "/sums":
			fmt.Fprintf(w, "%s  %s\n", strings.Repeat("0", 64), Asset("1.1.0"))
		case "/program":
			w.Write(packed.Bytes())
		}
	}))
	defer web.Close()

	if _, err := (Client{Base: web.URL}).Latest(t.Context(), false); !errors.Is(err, ErrPrivate) {
		t.Fatal("without a token:", err)
	}
	c := Client{Base: web.URL, Token: "good"}
	if r, err := c.Latest(t.Context(), true); err != nil || r.Version != "1.2.0-beta.1" {
		t.Fatal("with test versions:", r, err)
	}
	r, err := c.Latest(t.Context(), false)
	if err != nil || r.Version != "1.1.0" || !r.Has() {
		t.Fatal("latest:", r, err)
	}
	data := t.TempDir()
	if err := c.Download(t.Context(), r, data); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal("a changed download:", err)
	}
	if _, err := os.Stat(filepath.Join(root(data), next, program())); !os.IsNotExist(err) {
		t.Error("it was kept")
	}
}
