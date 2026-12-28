package photos

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/settings"
)

// ImportInput says where to copy photos from. Only an admin can start an
// import, because it reads any folder on this computer. The originals stay.
type ImportInput struct {
	User    int64  `json:"user"`    // whose personal space it goes to
	Kind    string `json:"kind"`    // folder or immich
	Path    string `json:"path"`    // a folder, or a zip file
	Folders bool   `json:"folders"` // make an album of each folder
	URL     string `json:"url"`     // Immich
	Key     string `json:"key"`     // Immich API key, forgotten when the import ends
}

// ImportState is how the last import went.
type ImportState struct {
	Running  bool     `json:"running"`
	User     string   `json:"user"`
	Saved    int      `json:"saved"`
	Already  int      `json:"already"`
	Failed   int      `json:"failed"`
	Total    int      `json:"total"`
	Problems []string `json:"problems"` // the first ones
	Error    string   `json:"error"`    // why it stopped early
	At       int64    `json:"at"`
}

const (
	importKey    = "photos.import"
	importSecret = "photos.import.key"
)

func (s *service) handleImport(w http.ResponseWriter, r *http.Request) error {
	st, err := settings.Get(r.Context(), s.db, importKey, ImportState{Problems: []string{}})
	if err != nil {
		return err
	}
	return httpx.JSON(w, st)
}

func (s *service) handleStartImport(w http.ResponseWriter, r *http.Request) error {
	var in ImportInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	u, err := s.user(ctx, in.User)
	if err != nil {
		return err
	}
	if _, _, err := s.personal(ctx, u); err != nil {
		return err
	}
	switch in.Kind {
	case "folder":
		info, err := os.Stat(in.Path)
		if err != nil || !filepath.IsAbs(in.Path) || !info.IsDir() && ext(in.Path) != ".zip" {
			return httpx.BadRequest("Choose a folder or a zip file on the main computer.")
		}
	case "immich":
		in.URL = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(in.URL), "/"), "/api")
		a, err := url.Parse(in.URL)
		if err != nil || a.Scheme != "http" && a.Scheme != "https" || a.Host == "" || in.Key == "" {
			return httpx.BadRequest("Write the address of Immich, such as http://nas:2283, and an API key from its account settings.")
		}
		im := immich{base: in.URL, key: in.Key}
		if _, err := im.page(ctx, map[string]any{"size": 1}); err != nil {
			return httpx.BadRequest("Immich did not accept that: %v", err)
		}
	default:
		return httpx.BadRequest("kind must be folder or immich.")
	}
	st, err := settings.Get(ctx, s.db, importKey, ImportState{})
	if err != nil {
		return err
	}
	if st.Running {
		return httpx.Conflict("Another import is still running.")
	}
	if err := settings.Set(ctx, s.db, importSecret, in.Key); err != nil {
		return err
	}
	in.Key = "" // jobs are listed on the status page
	if err := settings.Set(ctx, s.db, importKey, ImportState{Running: true, User: u.Name, Problems: []string{}, At: db.Now()}); err != nil {
		return err
	}
	if err := s.jobs.Add(ctx, "photos.import", "", in); err != nil {
		return err
	}
	return s.handleImport(w, r)
}

// importer copies photos into one person's space.
type importer struct {
	*service
	user   auth.User
	lib    int64
	root   string
	state  ImportState
	report jobs.Report
	albums map[string]int64
	last   time.Time
}

func (s *service) runImport(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var in ImportInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	im := &importer{service: s, report: report, albums: map[string]int64{}, state: ImportState{Running: true, Problems: []string{}, At: db.Now()}}
	err := im.run(ctx, in)
	if ctx.Err() != nil { // Video Plus is stopping; the job starts again and skips what is here
		return ctx.Err()
	}
	im.state.Running = false
	if err != nil {
		im.state.Error = err.Error()
	}
	return errors.Join(err, settings.Set(ctx, s.db, importKey, im.state), settings.Set(ctx, s.db, importSecret, ""))
}

func (m *importer) run(ctx context.Context, in ImportInput) error {
	var err error
	if m.user, err = m.service.user(ctx, in.User); err != nil {
		return err
	}
	m.state.User = m.user.Name
	if m.lib, m.root, err = m.personal(ctx, m.user); err != nil {
		return err
	}
	if in.Kind == "immich" {
		key, err := settings.Get(ctx, m.db, importSecret, "")
		if err != nil {
			return err
		}
		return m.immich(ctx, immich{base: in.URL, key: key})
	}
	return m.folder(ctx, in)
}

func (m *importer) step(ctx context.Context) error {
	if time.Since(m.last) < 2*time.Second {
		return nil
	}
	m.last = time.Now()
	done := m.state.Saved + m.state.Already + m.state.Failed
	m.report(float64(done)/float64(max(1, m.state.Total)), fmt.Sprintf("%d of %d photos", done, m.state.Total))
	return settings.Set(ctx, m.db, importKey, m.state)
}

func (m *importer) problem(name string, err error) {
	m.state.Failed++
	if len(m.state.Problems) < 50 {
		m.state.Problems = append(m.state.Problems, name+": "+err.Error())
	}
}

func (m *importer) save(ctx context.Context, name string, modified time.Time, size int64, body io.Reader, n note) error {
	n.AddedBy = &m.user.ID
	in := incoming{lib: m.lib, root: m.root, name: name, body: body, size: size, note: n}
	if !modified.IsZero() && modified.Year() > 1980 { // zip files without a date say 1979
		in.modified = modified.UnixMilli()
	}
	res, err := m.store(ctx, in)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		m.problem(name, err)
	case res.Status == "already":
		m.state.Already++
	default:
		m.state.Saved++
	}
	return m.step(ctx)
}

// album finds or makes an album of the person who the import is for.
func (m *importer) album(ctx context.Context, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if len(name) > 200 {
		name = strings.ToValidUTF8(name[:200], "")
	}
	if name == "" {
		return 0, nil
	}
	if id, ok := m.albums[name]; ok {
		return id, nil
	}
	var id int64
	err := m.db.QueryRowContext(ctx, `SELECT id FROM photos_albums WHERE owner_id = ? AND name = ? AND rule = ''`, m.user.ID, name).Scan(&id)
	if errors.Is(err, errNone) {
		err = m.db.QueryRowContext(ctx, `INSERT INTO photos_albums (owner_id, name, created_at) VALUES (?, ?, ?) RETURNING id`, m.user.ID, name, db.Now()).Scan(&id)
	}
	if err == nil {
		m.albums[name] = id
	}
	return id, err
}

// sidecar is a file that Google Takeout writes next to a photo.
type sidecar struct {
	Title       string
	Description string
	Favorited   bool
	Trashed     bool
	Taken       *struct {
		Timestamp string
	} `json:"photoTakenTime"`
	Geo struct {
		Latitude, Longitude float64
	} `json:"geoData"`
}

// plan is what the files next to the photos say about them.
type plan struct {
	notes   map[string][]named // by folder
	titles  map[string]string  // the name of the album that a folder is
	details map[string]icloud  // by folder and file
	lists   map[string][]string
}

type named struct {
	name string // the photo's name, maybe cut short
	n    string // (1) and so on
	sidecar
}

type icloud struct {
	favorite, deleted bool
	taken             time.Time
}

type exported struct {
	fs   fs.FS
	name string
}

// skip holds folders that Synology and others keep their own files in.
var skip = []string{"@eadir", "#recycle", "@tmp", "#snapshot", "$recycle.bin", "system volume information", "__macosx"}

func walk(ctx context.Context, from exported, fn func(p string, e fs.DirEntry) error) error {
	return fs.WalkDir(from.fs, ".", func(p string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if p == "." {
				return err
			}
			return nil // a folder that cannot be opened does not stop the rest
		}
		name := strings.ToLower(e.Name())
		if e.IsDir() && p != "." && (slices.Contains(skip, name) || strings.HasPrefix(name, ".")) {
			return fs.SkipDir
		}
		if e.Type().IsRegular() && !strings.HasPrefix(name, ".") {
			return fn(p, e)
		}
		return nil
	})
}

func (m *importer) folder(ctx context.Context, in ImportInput) error {
	var sources []exported
	var open []io.Closer
	defer func() {
		for _, c := range open {
			c.Close()
		}
	}()
	add := func(file string) error {
		z, err := zip.OpenReader(file)
		if err != nil {
			m.problem(filepath.Base(file), errors.New("this zip file is damaged or not complete"))
			return nil
		}
		open = append(open, z)
		sources = append(sources, exported{z, filepath.Base(file)})
		return nil
	}
	if ext(in.Path) == ".zip" {
		if err := add(in.Path); err != nil {
			return err
		}
	} else {
		sources = append(sources, exported{os.DirFS(in.Path), filepath.Base(in.Path)})
		// Takeout and iCloud send large exports as several zip files.
		entries, err := os.ReadDir(in.Path)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if ext(e.Name()) == ".zip" {
				if err := add(filepath.Join(in.Path, e.Name())); err != nil {
					return err
				}
			}
		}
	}

	pl := plan{notes: map[string][]named{}, titles: map[string]string{}, details: map[string]icloud{}, lists: map[string][]string{}}
	for _, src := range sources {
		if err := walk(ctx, src, func(p string, e fs.DirEntry) error {
			if slices.Contains(allExts, ext(p)) {
				m.state.Total++
			} else if e := ext(p); e == ".json" || e == ".csv" {
				pl.learn(src.fs, p)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	for _, src := range sources {
		if err := walk(ctx, src, func(p string, e fs.DirEntry) error {
			if !slices.Contains(allExts, ext(p)) {
				return nil
			}
			n, gone := pl.about(p, m.user.ID)
			if gone {
				m.state.Total--
				return nil
			}
			dir := path.Dir(p)
			names := slices.Clone(pl.lists[strings.ToLower(path.Base(p))])
			if t := pl.titles[dir]; t != "" {
				names = append(names, t)
			} else if in.Folders && dir != "." {
				names = append(names, path.Base(dir))
			}
			for _, name := range names {
				id, err := m.album(ctx, name)
				if err != nil {
					return err
				}
				if id != 0 {
					n.Albums = append(n.Albums, id)
				}
			}
			info, err := e.Info()
			if err != nil {
				m.problem(p, err)
				return nil
			}
			f, err := src.fs.Open(p)
			if err != nil {
				m.problem(p, err)
				return nil
			}
			defer f.Close()
			return m.save(ctx, path.Base(p), info.ModTime(), info.Size(), f, n)
		}); err != nil {
			return err
		}
	}
	return nil
}

var (
	numbered = regexp.MustCompile(`^(.*)\((\d+)\)$`)
	yearly   = regexp.MustCompile(`(?i)^(photos?|fotos?|foto's|zdjęcia|bilder|valokuvat)\b.*\b(19|20)\d\d$`) // Takeout's own folders
)

func (pl *plan) learn(from fs.FS, p string) {
	f, err := from.Open(p)
	if err != nil {
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 32<<20))
	if err != nil {
		return
	}
	dir := path.Dir(p)
	if ext(p) == ".csv" {
		pl.table(dir, stem(path.Base(p)), raw)
		return
	}
	var sc sidecar
	if len(raw) > 1<<20 || json.Unmarshal(raw, &sc) != nil {
		return
	}
	if sc.Taken == nil {
		if sc.Title != "" && !yearly.MatchString(sc.Title) {
			pl.titles[dir] = sc.Title
		}
		return
	}
	base, n := stem(path.Base(p)), ""
	if m := numbered.FindStringSubmatch(base); m != nil {
		base, n = m[1], m[2]
	}
	pl.notes[dir] = append(pl.notes[dir], named{base, n, sc})
}

// table reads iCloud's lists: details of photos, or the photos in an album.
func (pl *plan) table(dir, name string, raw []byte) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil || len(rows) == 0 {
		return
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[strings.ToLower(strings.TrimSpace(h))] = i
	}
	get := func(row []string, name string) string {
		if i, ok := col[name]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	if _, ok := col["imgname"]; ok {
		for _, row := range rows[1:] {
			d := icloud{favorite: strings.EqualFold(get(row, "favorite"), "yes"), deleted: strings.EqualFold(get(row, "deleted"), "yes")}
			for _, layout := range []string{"Monday January 2,2006 3:04 PM MST", "Monday January 2, 2006 3:04 PM MST"} {
				if t, err := time.Parse(layout, get(row, "originalcreationdate")); err == nil {
					d.taken = t
				}
			}
			pl.details[path.Join(dir, get(row, "imgname"))] = d
		}
	} else if _, ok := col["images"]; ok {
		for _, row := range rows[1:] {
			if n := strings.ToLower(get(row, "images")); n != "" {
				pl.lists[n] = append(pl.lists[n], name)
			}
		}
	}
}

// about collects what is known about a photo. gone means that it was in the bin.
func (pl *plan) about(p string, user int64) (n note, gone bool) {
	if d, ok := pl.details[p]; ok {
		if d.deleted {
			return n, true
		}
		if d.favorite {
			n.Favorite = user
		}
		if !d.taken.IsZero() {
			n.Taken = wall(d.taken).UnixMilli()
		}
	}
	sc := pl.sidecar(p)
	if sc == nil {
		return n, false
	}
	if sc.Trashed {
		return n, true
	}
	if t, err := strconv.ParseInt(sc.Taken.Timestamp, 10, 64); err == nil && t != 0 {
		n.Taken = wall(time.Unix(t, 0)).UnixMilli()
	}
	if sc.Favorited {
		n.Favorite = user
	}
	n.Lat, n.Lon, n.Description = sc.Geo.Latitude, sc.Geo.Longitude, strings.TrimSpace(sc.Description)
	return n, false
}

// sidecar finds the file that Takeout wrote for a photo. Its name is the
// photo's name with an ending that can be cut off anywhere: photo.jpg.json,
// photo.jpg.supplemental-metadata.json, photo.jpg.supplemen(1).json. The video
// of a Live Photo and an edited copy share the one of the photo.
func (pl *plan) sidecar(p string) *sidecar {
	list := pl.notes[path.Dir(p)]
	if len(list) == 0 {
		return nil
	}
	name, n := path.Base(p), ""
	if m := numbered.FindStringSubmatch(stem(name)); m != nil {
		name, n = m[1]+path.Ext(name), m[2]
	}
	const longest = 46 // characters before .json
	find := func(name string) *sidecar {
		best := -1
		for i, s := range list {
			full := name + ".supplemental-metadata"
			if s.n == n && strings.HasPrefix(full, s.name) && len(s.name) >= min(len(name), longest-4) && (best < 0 || len(s.name) > len(list[best].name)) {
				best = i
			}
		}
		if best < 0 {
			return nil
		}
		return &list[best].sidecar
	}
	if s := find(name); s != nil {
		return s
	}
	base, e := stem(name), path.Ext(name)
	if i := strings.LastIndex(base, "-"); i > 0 { // -edited, in the language of the account
		if s := find(base[:i] + e); s != nil {
			return s
		}
	}
	if isVideo(name) {
		for _, e := range []string{".HEIC", ".heic", ".JPG", ".jpg", ".JPEG", ".jpeg"} {
			if s := find(base + e); s != nil {
				return s
			}
		}
	}
	return nil
}

// immich talks to another photo server through its API.
type immich struct{ base, key string }

type immichAsset struct {
	ID        string
	Name      string `json:"originalFileName"`
	Favorite  bool   `json:"isFavorite"`
	Trashed   bool   `json:"isTrashed"`
	Local     string `json:"localDateTime"`
	Modified  string `json:"fileModifiedAt"`
	LiveVideo string `json:"livePhotoVideoId"`
	Exif      struct {
		Latitude, Longitude *float64
		Description         string
	} `json:"exifInfo"`
}

type immichPage struct {
	Assets struct {
		Items    []immichAsset
		NextPage any `json:"nextPage"`
	}
}

var immichClient = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: time.Minute}, CheckRedirect: func(*http.Request, []*http.Request) error {
	return errors.New("the address sends visitors to another one; write that one instead") // the key must not follow
}}

func (i immich) do(ctx context.Context, method, p string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, i.base+"/api"+p, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Api-Key", i.key)
	req.Header.Set("Accept", "*/*")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := immichClient.Do(req)
	if err != nil {
		if u := (*url.Error)(nil); errors.As(err, &u) {
			err = u.Err
		}
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		res.Body.Close()
		if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
			return nil, errors.New("the API key is wrong or is not allowed to read photos and albums")
		}
		return nil, fmt.Errorf("it answered %s", res.Status)
	}
	return res, nil
}

func (i immich) page(ctx context.Context, q map[string]any) (immichPage, error) {
	var out immichPage
	res, err := i.do(ctx, http.MethodPost, "/search/metadata", q)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	return out, json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&out)
}

func (i immich) all(ctx context.Context, q map[string]any, fn func(immichAsset) error) error {
	q["size"] = 1000
	for n := 1; ; n++ {
		q["page"] = n
		p, err := i.page(ctx, q)
		if err != nil {
			return err
		}
		for _, a := range p.Assets.Items {
			if err := fn(a); err != nil {
				return err
			}
		}
		if p.Assets.NextPage == nil || len(p.Assets.Items) == 0 {
			return nil
		}
	}
}

func (m *importer) immich(ctx context.Context, i immich) error {
	res, err := i.do(ctx, http.MethodGet, "/albums", nil)
	if err != nil {
		return fmt.Errorf("Immich: %w", err)
	}
	var list []struct {
		ID   string
		Name string `json:"albumName"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&list)
	res.Body.Close()
	if err != nil {
		return err
	}
	in := map[string][]int64{}
	for _, a := range list {
		id, err := m.album(ctx, a.Name)
		if err != nil {
			return err
		}
		if id == 0 {
			continue
		}
		if err := i.all(ctx, map[string]any{"albumIds": []string{a.ID}}, func(x immichAsset) error {
			in[x.ID] = append(in[x.ID], id)
			return nil
		}); err != nil {
			return fmt.Errorf("Immich: %w", err)
		}
	}
	var assets []immichAsset
	if err := i.all(ctx, map[string]any{"withExif": true}, func(a immichAsset) error {
		if !a.Trashed {
			assets = append(assets, a)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("Immich: %w", err)
	}
	m.state.Total = len(assets)
	for _, a := range assets {
		n := note{Description: a.Exif.Description, Albums: in[a.ID]}
		if a.Exif.Latitude != nil && a.Exif.Longitude != nil {
			n.Lat, n.Lon = *a.Exif.Latitude, *a.Exif.Longitude
		}
		if t, err := time.Parse(time.RFC3339, a.Local); err == nil {
			n.Taken = t.UnixMilli() // the camera's clock, as we keep it
		}
		if a.Favorite {
			n.Favorite = m.user.ID
		}
		if err := m.fetch(ctx, i, a.ID, a.Name, a.Modified, n); err != nil {
			return err
		}
		if a.LiveVideo != "" {
			m.state.Total++
			if err := m.fetch(ctx, i, a.LiveVideo, stem(a.Name)+".MOV", a.Modified, note{Taken: n.Taken}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *importer) fetch(ctx context.Context, i immich, id, name, modified string, n note) error {
	res, err := i.do(ctx, http.MethodGet, "/assets/"+url.PathEscape(id)+"/original", nil)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		m.problem(name, err)
		return m.step(ctx)
	}
	defer res.Body.Close()
	t, _ := time.Parse(time.RFC3339, modified)
	return m.save(ctx, name, t, res.ContentLength, res.Body, n)
}
