package watching

import (
	"context"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
)

// Extra is a trailer or bonus video kept beside a title. Scans leave these out
// of the library, so they are found when the title is opened.
type Extra struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // trailer, extra
	URL  string `json:"url"`
}

type Extras struct {
	Videos []Extra `json:"videos"`
	Theme  string  `json:"theme"` // address of the theme music, or ""
}

var extraFolders = map[string]string{
	"trailers": "trailer", "extras": "extra", "featurettes": "extra", "behind the scenes": "extra",
	"deleted scenes": "extra", "interviews": "extra", "shorts": "extra",
}

var videoTypes = map[string]string{".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/mp4", ".webm": "video/webm", ".mkv": "video/x-matroska"}

var themeTypes = map[string]string{".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".ogg": "audio/ogg", ".flac": "audio/flac"}

func (s *service) extraRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/watching/items/{id}/extras", Access: httpx.User, Summary: "Trailers, extras and theme music of a title", Resp: Extras{}, Handle: s.handleExtras},
		{Method: "GET", Path: "/api/watching/items/{id}/extras/{n}", Access: httpx.User, Summary: "One extra. n is its place in the list, or theme", Handle: s.handleExtra},
	}
}

type found struct {
	Extra
	at   nodes.Location
	mime string
}

// home is the folder that belongs to one title alone, or false when it shares
// its folder with others, as movies lying loose in a library folder do.
func (s *service) home(ctx context.Context, u auth.User, it library.Item) (nodes.Location, string, bool, error) {
	// The first file below the item, which for a show is its first episode.
	var id int64
	err := s.DB.QueryRowContext(ctx, `WITH RECURSIVE t(id) AS (SELECT ?1 UNION ALL SELECT i.id FROM items i JOIN t ON i.parent_id = t.id)
		SELECT coalesce((SELECT f.id FROM t JOIN item_files x ON x.item_id = t.id JOIN files f ON f.id = x.file_id
			WHERE f.missing_at IS NULL ORDER BY f.rel LIMIT 1), 0)`, it.ID).Scan(&id)
	if err != nil || id == 0 {
		return nodes.Location{}, "", false, err
	}
	f, err := s.Library.File(ctx, u, id)
	if err != nil {
		return nodes.Location{}, "", false, err
	}
	loc := *f.Location
	stem := strings.TrimSuffix(f.Name, path.Ext(f.Name))
	parts := strings.Split(loc.Rel, "/")
	switch it.Type {
	case "show":
		if len(parts) < 2 {
			return loc, stem, false, nil
		}
		loc.Rel = parts[0]
	default:
		loc.Rel = path.Dir(loc.Rel)
		if loc.Rel == "." {
			return nodes.Location{Node: loc.Node, Root: loc.Root}, stem, false, nil
		}
	}
	return loc, stem, true, nil
}

func (s *service) extras(ctx context.Context, u auth.User, it library.Item) ([]found, *found, error) {
	dir, stem, own, err := s.home(ctx, u, it)
	if err != nil || dir.Root == "" {
		return nil, nil, err
	}
	node, err := s.Nodes.Get(dir.Node)
	if err != nil {
		return nil, nil, nil // offline: the page shows no extras
	}
	names, err := node.ReadDir(ctx, dir.Root, dir.Rel)
	if err != nil {
		return nil, nil, nil
	}
	slices.Sort(names)
	var out []found
	var theme *found
	add := func(folder, name, kind string) {
		ext := strings.ToLower(path.Ext(name))
		if mime := videoTypes[ext]; mime != "" && !strings.HasPrefix(name, ".") {
			at := dir
			at.Rel = path.Join(dir.Rel, folder, name)
			out = append(out, found{Extra{Name: strings.TrimSuffix(name, path.Ext(name)), Kind: kind}, at, mime})
		}
	}
	for _, n := range names {
		lower := strings.ToLower(n)
		base := strings.TrimSuffix(lower, path.Ext(lower))
		if kind, ok := extraFolders[lower]; ok && own {
			inside, err := node.ReadDir(ctx, dir.Root, path.Join(dir.Rel, n))
			if err != nil {
				continue
			}
			slices.Sort(inside)
			for _, f := range inside {
				add(n, f, kind)
			}
			continue
		}
		// "Heat (1995)-trailer.mkv" belongs to its title even in a shared folder.
		if base == strings.ToLower(stem)+"-trailer" || own && (base == "trailer" || strings.HasSuffix(base, "-trailer")) {
			add("", n, "trailer")
		}
		if mime := themeTypes[path.Ext(lower)]; own && base == "theme" && mime != "" && theme == nil {
			at := dir
			at.Rel = path.Join(dir.Rel, n)
			theme = &found{Extra{Name: n}, at, mime}
		}
	}
	return out, theme, nil
}

func (s *service) handleExtras(w http.ResponseWriter, r *http.Request) error {
	it, err := s.item(r)
	if err != nil {
		return err
	}
	list, theme, err := s.extras(r.Context(), auth.From(r.Context()), it)
	if err != nil {
		return err
	}
	out := Extras{Videos: []Extra{}}
	for n, f := range list {
		f.URL = "/api/watching/items/" + strconv.FormatInt(it.ID, 10) + "/extras/" + strconv.Itoa(n)
		out.Videos = append(out.Videos, f.Extra)
	}
	if theme != nil {
		out.Theme = "/api/watching/items/" + strconv.FormatInt(it.ID, 10) + "/extras/theme"
	}
	return httpx.JSON(w, out)
}

func (s *service) handleExtra(w http.ResponseWriter, r *http.Request) error {
	it, err := s.item(r)
	if err != nil {
		return err
	}
	list, theme, err := s.extras(r.Context(), auth.From(r.Context()), it)
	if err != nil {
		return err
	}
	f := theme
	if n := r.PathValue("n"); n != "theme" {
		f = nil
		if i, err := strconv.Atoi(n); err == nil && i >= 0 && i < len(list) {
			f = &list[i]
		}
	}
	if f == nil {
		return httpx.NotFound("That extra was not found.")
	}
	return s.send(w, r, f.at, f.mime)
}

// send streams a file from whichever computer has it.
func (s *service) send(w http.ResponseWriter, r *http.Request, at nodes.Location, mime string) error {
	body, info, err := s.Nodes.Open(r.Context(), at)
	if err != nil {
		return httpx.Unavailable("That file cannot be read right now.")
	}
	defer body.Close()
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", time.UnixMilli(info.Modified), body)
	return nil
}
