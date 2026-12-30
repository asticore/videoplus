package youtube

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

// Found is a video that a search turned up.
type Found struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Channel string `json:"channel"`
	Seconds int    `json:"seconds"`
}

// handleSearch asks yt-dlp, so it needs no key. It runs only when someone searches.
func (s *service) handleSearch(w http.ResponseWriter, r *http.Request) error {
	if !adult(auth.From(r.Context())) {
		return httpx.Forbidden("Ask an adult to search for this.")
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 200 {
		return httpx.BadRequest("Write what to look for.")
	}
	if !s.tools.installed() {
		return httpx.Unavailable("Searching needs the download tool. Turn on downloads in Settings, under YouTube.")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.tools.ytdlp(), "--flat-playlist", "--no-warnings", "--print", "%(id)s\t%(duration)s\t%(channel)s\t%(title)s",
		"--js-runtimes", "deno:"+s.tools.deno(), "--cache-dir", filepath.Join(s.tools.dir, "cache"), "--", "ytsearch15:"+q)
	cmd.Env = append(os.Environ(), "PYTHONIOENCODING=utf-8")
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		s.log.Warn("YouTube search failed", "error", err)
		return httpx.Unavailable("YouTube could not be searched. Try again in a moment.")
	}
	return httpx.JSON(w, parseFound(string(out)))
}

func parseFound(out string) []Found {
	found := []Found{}
	for line := range strings.Lines(out) {
		p := strings.SplitN(strings.TrimRight(line, "\r\n"), "\t", 4)
		if len(p) != 4 || len(p[0]) != 11 {
			continue
		}
		seconds, _ := strconv.ParseFloat(p[1], 64)
		if p[2] == "NA" {
			p[2] = ""
		}
		found = append(found, Found{ID: p[0], Seconds: int(seconds), Channel: p[2], Title: p[3]})
	}
	return found
}
