package youtube

import (
	"path"
	"regexp"
	"strings"

	"github.com/asticore/videoplus/internal/library"
)

const kindID = "youtube"

var (
	extensions = []string{".mp4", ".mkv", ".webm", ".m4a", ".mp3", ".opus"}
	namedRe    = regexp.MustCompile(`^(.*) \[([A-Za-z0-9_-]{11})\]$`)
	tagRe      = regexp.MustCompile(`^(.*\S) \[[^\[\]]+\]$`)
)

// identify reads "Channel/Title [videoid].mp4", which is how downloads are named.
func identify(f library.File) (library.Placement, bool) {
	dir, file := path.Split(f.Rel)
	dir = strings.TrimSuffix(dir, "/")
	stem := strings.TrimSuffix(file, path.Ext(file))
	sp := library.Spec{Type: "movie", Key: f.Rel, Title: stem}
	if m := namedRe.FindStringSubmatch(stem); m != nil {
		sp.Title, sp.Key, sp.External = m[1], m[2], map[string]string{"youtube": m[2]}
	} else if m := tagRe.FindStringSubmatch(stem); m != nil {
		sp.Title = m[1] // a link from another site, named "Title [id]"
	}
	if dir != "" {
		sp.Genres = []string{path.Base(dir)}
	}
	if s, ok := f.Find(dir, stem+".jpg"); ok {
		sp.Images = map[string]string{"poster": path.Join(dir, s)}
	}
	return library.Placement{Items: []library.Spec{sp}}, sp.Title != ""
}
