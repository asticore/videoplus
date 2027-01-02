package dubbing

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestStartDub(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		sound, _ := io.ReadAll(f)
		if r.URL.Path != "/v1/dubbing" || r.Header.Get("xi-api-key") != "k" || r.FormValue("target_lang") != "fr" || string(sound) != "sound" {
			t.Errorf("%s %q %q", r.URL.Path, r.FormValue("target_lang"), sound)
		}
		io.WriteString(w, `{"dubbing_id":"abc"}`)
	}))
	defer web.Close()
	name := filepath.Join(t.TempDir(), "sound.m4a")
	if err := os.WriteFile(name, []byte("sound"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &service{client: web.Client(), api: web.URL}
	if id, err := s.start(t.Context(), "k", name, "Heat.mkv", "fr"); err != nil || id != "abc" {
		t.Fatal(id, err)
	}
}
