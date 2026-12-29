package arr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/arr/download"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/media"
)

var (
	partRE   = regexp.MustCompile(`\.part(\d+)\.rar$`)
	sampleRE = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:sample|trailer|proof)(?:[^a-z]|$)`)
	programs = []string{".exe", ".scr", ".bat", ".cmd", ".com", ".msi", ".lnk", ".ps1", ".vbs", ".js", ".jar", ".hta", ".pif"}
)

type importPayload struct {
	Grab int64 `json:"grab"`
}

// Found is a file of a download, and what the engine makes of it.
type Found struct {
	Path     string  `json:"path"`
	Name     string  `json:"name"` // below the download
	Size     int64   `json:"size"`
	Units    []int64 `json:"units"`
	Quality  string  `json:"quality"`
	Problem  string  `json:"problem"` // why it is not imported on its own
	revision int
	media    Media
	parsed   release.Release
	unpacked bool
	tokens   map[string]any
}

// Choice is what a person decides about a file.
type Choice struct {
	Path    string  `json:"path"`
	Units   []int64 `json:"units"`
	Quality string  `json:"quality"`
}

// privateTitle reports whether a title is of a private kind. When in doubt it is.
func (s *Service) privateTitle(ctx context.Context, id int64) bool {
	var kind string
	err := s.db.QueryRowContext(context.WithoutCancel(ctx), `SELECT kind FROM arr_titles WHERE id = ?`, id).Scan(&kind)
	return err != nil || private(kind)
}

func (s *Service) runImport(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p importPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	g, err := s.grabByID(ctx, p.Grab)
	if errors.Is(err, sql.ErrNoRows) || err == nil && g.State != stateImporting {
		return nil
	}
	if err != nil {
		return err
	}
	if s.privateTitle(ctx, g.TitleID) {
		report(0, "Importing a download")
	} else {
		report(0, "Importing "+g.Release.Name)
	}
	if g.Release.To != "" {
		err = s.importPasted(ctx, g)
	} else {
		err = s.importGrab(ctx, g, nil)
	}
	if err == nil || ctx.Err() != nil {
		return ctx.Err()
	}
	var bad *badRelease
	if errors.As(err, &bad) {
		return s.fail(ctx, g, bad.why, true)
	}
	if _, e := s.db.ExecContext(ctx, `UPDATE arr_grabs SET state = ?, message = ? WHERE id = ?`, stateAttention, sentence(err), g.ID); e != nil {
		return e
	}
	s.changed("arr.queue")
	s.tell(Notice{Event: "attention", Title: "A download needs you", Text: g.Release.Name + ". " + sentence(err), Private: s.privateTitle(ctx, g.TitleID)})
	return nil
}

// badRelease means the download itself is no good, so another one is needed.
type badRelease struct{ why string }

func (b *badRelease) Error() string { return b.why }

// inspect lists the media files of a download.
func (s *Service) inspect(ctx context.Context, k Kind, g Grab, t Title, units []Unit, unpackRoot string) ([]Found, string, error) {
	st, err := os.Stat(g.Path)
	if err != nil {
		if g.Path == "" || errors.Is(err, fs.ErrNotExist) {
			return nil, "", fmt.Errorf("%s says the files are in %q, which this computer can't see. If the program runs in a container or on another computer, add a folder translation to it", g.Client, g.Path)
		}
		return nil, "", err
	}
	media, bad := []string{}, ""
	collect := func(base string) error {
		return filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != base && strings.HasPrefix(d.Name(), ".") {
					return fs.SkipDir
				}
				return ctx.Err()
			}
			ext := strings.ToLower(filepath.Ext(p))
			switch {
			case slices.Contains(k.Extensions, ext) && !strings.HasPrefix(d.Name(), "."):
				media = append(media, p)
			case slices.Contains(programs, ext):
				bad = d.Name()
			}
			return nil
		})
	}
	if err := collect(g.Path); err != nil {
		return nil, "", err
	}
	tmp := ""
	base := g.Path
	if !st.IsDir() {
		base = filepath.Dir(g.Path)
	}
	if len(media) == 0 && unpackRoot != "" {
		if tmp, err = s.unpack(ctx, base, unpackRoot); err != nil {
			return nil, "", err
		}
		if tmp != "" {
			if err := collect(tmp); err != nil {
				return nil, tmp, err
			}
		}
	}
	if bad != "" && len(media) == 0 {
		return nil, tmp, &badRelease{"It holds a program (" + bad + ") instead of media, which is often harmful"}
	}
	if len(media) == 0 {
		return nil, tmp, errors.New("there are no media files in the download")
	}
	name := k.Parse(g.Release.Name)
	var out []Found
	largest := int64(0)
	for _, p := range media {
		info, err := os.Stat(p)
		if err != nil {
			return nil, tmp, err
		}
		from := base
		if tmp != "" && strings.HasPrefix(p, tmp) {
			from = tmp
		}
		rel, _ := filepath.Rel(from, p)
		f := Found{Path: p, Name: filepath.ToSlash(rel), Size: info.Size(), Units: []int64{}, unpacked: from == tmp && tmp != ""}
		largest = max(largest, f.Size)
		out = append(out, f)
	}
	out = slices.DeleteFunc(out, func(f Found) bool {
		return len(out) > 1 && f.Size < largest/3 && sampleRE.MatchString(f.Name) && k.video()
	})
	counts := map[string]int{}
	for _, f := range out {
		counts[setFolder(f.Name)]++
	}
	for i := range out {
		f := &out[i]
		f.parsed = k.ParseFile(release.Base(f.Name))
		switch {
		case k.Many && len(counts) == 1 && len(g.Units) == 1:
			f.Units = g.Units
		case k.Many: // the folder names the set
			r := name
			if d := setFolder(f.Name); d != "." {
				r = k.Parse(path.Base(d))
			}
			got, why := k.Match(t, units, r)
			if f.Units, f.Problem = unitIDs(got), why; len(got) > 0 {
				f.Problem = ""
			}
			if len(got) > 1 {
				f.Units, f.Problem = []int64{}, "It is not clear which "+k.Unit+" it is"
			}
		case k.Single && len(units) > 0:
			f.Units = []int64{units[0].ID}
			if f.Size < largest {
				f.Problem = "It is not the main file"
			}
		case len(out) == 1 && len(g.Units) == 1:
			f.Units = g.Units
		default:
			got, why := k.Match(t, units, f.parsed)
			f.Units, f.Problem = unitIDs(got), why
			if len(got) > 0 {
				f.Problem = ""
			}
			if len(got) > 0 && len(g.Units) > 0 && !slices.ContainsFunc(f.Units, func(u int64) bool { return slices.Contains(g.Units, u) }) {
				f.Problem = "It is not what was asked for"
			}
		}
		q := name.Quality
		if q.Name == "" || q.Name == release.Unknown || name.Pack && k.video() && release.HasSource(f.Name) {
			q = f.parsed.Quality // a pack can hold several qualities
		}
		f.Quality, f.revision = q.Name, max(name.Revision, f.parsed.Revision, 1)
		if f.Quality == "" {
			f.Quality = release.Unknown
		}
		s.look(ctx, k, f, q)
	}
	if k.Many {
		for _, u := range units {
			want, _ := strconv.Atoi(u.Extra["files"])
			mine := 0
			for _, f := range out {
				if slices.Contains(f.Units, u.ID) {
					mine++
				}
			}
			for i := range out {
				if mine < want && out[i].Problem == "" && slices.Contains(out[i].Units, u.ID) {
					out[i].Problem = fmt.Sprintf("Only %d of %d files are there", mine, want)
				}
			}
		}
	}
	return out, tmp, nil
}

// look reads a video's streams, corrects its quality and spots fakes.
func (s *Service) look(ctx context.Context, k Kind, f *Found, q release.Quality) {
	if k.Read != nil {
		l, err := k.Read(ctx, s, f.Path)
		if err != nil {
			f.Problem = "It can't be opened, so it may be damaged or fake"
			return
		}
		f.media, f.tokens = l.Media, l.Tokens
		if l.Quality != "" {
			f.Quality = release.Find(k.Qualities, l.Quality).Name
		}
		return
	}
	if s.media == nil {
		return
	}
	p, err := s.media.Probe(ctx, f.Path, path.Base(f.Name))
	if errors.Is(err, media.ErrNoFFmpeg) || ctx.Err() != nil {
		return
	}
	if err != nil || k.video() && p.Video == nil {
		f.Problem = "It can't be played, so it may be damaged or fake"
		return
	}
	f.media = mediaOf(p)
	if k.video() {
		f.Quality = seen(q, f.media).Name
		if sampleRE.MatchString(f.Name) && f.media.Duration > 0 && f.media.Duration < 150_000 {
			f.Problem = "It is only a sample"
		}
	}
}

// seen corrects the resolution a name claims with the real one.
func seen(q release.Quality, m Media) release.Quality {
	if m.Resolution == 0 || q.Resolution == 0 && q.Source != release.SourceUnknown || q.Modifier == release.ModDisk || q.Modifier == release.ModRaw {
		return q
	}
	if q.Resolution == m.Resolution || q.Resolution <= 576 && m.Resolution <= 576 && q.Resolution > 0 {
		return q
	}
	return release.PickQuality(q.Source, m.Resolution, q.Modifier)
}

func mediaOf(p media.Probe) Media {
	m := Media{Duration: p.DurationMs, HDR: []string{}, Languages: []string{}, Subtitles: []string{}}
	if v := p.Video; v != nil {
		m.Video, m.Bits = v.Codec, v.BitDepth
		if v.HDR {
			m.HDR = append(m.HDR, "HDR")
		}
		switch { // wide films are cut at the top and bottom, so width says more
		case v.Width > 2600 || v.Height > 1440:
			m.Resolution = 2160
		case v.Width > 1400 || v.Height > 800:
			m.Resolution = 1080
		case v.Width > 1000 || v.Height > 600:
			m.Resolution = 720
		case v.Height > 500:
			m.Resolution = 576
		default:
			m.Resolution = 480
		}
	}
	add := func(l *[]string, code string) {
		if c := release.LanguageCode(code); c != "" && !slices.Contains(*l, c) {
			*l = append(*l, c)
		}
	}
	for i, a := range p.Audio {
		if i == 0 {
			m.Audio = a.Codec
			m.Channels = map[int]string{1: "1.0", 2: "2.0", 3: "2.1", 6: "5.1", 7: "6.1", 8: "7.1"}[a.Channels]
		}
		add(&m.Languages, a.Language)
	}
	for _, t := range p.Subtitles {
		add(&m.Subtitles, t.Language)
	}
	return m
}

// importGrab brings the files of a finished download into the library. choices
// come from a person and skip the checks. nil means decide alone.
func (s *Service) importGrab(ctx context.Context, g Grab, choices []Choice) error {
	if g.TitleID == 0 {
		return errors.New("the title it was for is gone. Remove it from the queue")
	}
	t, err := s.Title(ctx, g.TitleID)
	if err != nil {
		return err
	}
	k, ok := kindOf(t.Kind)
	if !ok {
		return errors.New("its kind of library is switched off")
	}
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	if !exists(t.Root) {
		return fmt.Errorf("the library folder %s can't be reached", t.Root)
	}
	units, err := s.Units(ctx, t)
	if err != nil {
		return err
	}
	found, tmp, err := s.inspect(ctx, k, g, t, units, t.Root)
	if tmp != "" {
		defer os.RemoveAll(tmp)
	}
	if err != nil {
		return err
	}
	how := "move"
	if g.Release.Protocol == indexer.Torrent { // it has to stay in place to be shared
		how = "copy"
		if conf.Hardlinks {
			how = "hardlink"
		}
	}
	env, err := s.env(ctx)
	if err != nil {
		return err
	}
	var problems []string
	done := []Unit{}
	var sets []set
	for _, f := range found {
		if choices != nil {
			i := slices.IndexFunc(choices, func(c Choice) bool { return c.Path == f.Path || path.Base(c.Path) == path.Base(f.Name) && f.unpacked })
			if i < 0 {
				continue
			}
			f.Units, f.Problem = choices[i].Units, ""
			if q := choices[i].Quality; q != "" {
				f.Quality = release.Find(k.Qualities, q).Name
			}
		}
		if len(f.Units) == 0 && f.Problem == "" {
			f.Problem = "It is not clear what it is"
		}
		if i := slices.IndexFunc(sets, func(s set) bool { return slices.Equal(s.Units, f.Units) }); k.Many && f.Problem == "" && i >= 0 {
			sets[i].files = append(sets[i].files, f)
			// A set is as good as its worst file.
			if rank(k, f.Quality) < rank(k, sets[i].Quality) {
				sets[i].Quality = f.Quality
			}
			continue
		}
		sets = append(sets, set{f, []Found{f}})
	}
	for _, f := range sets {
		file := s.describe(k, t, g.Release, f.Found)
		env.scoreFile(t, &file)
		mine := pickUnits(units, f.Units)
		if len(f.Units) == 0 {
			mine = nil
		}
		if f.Problem == "" && choices == nil && !g.Release.Manual {
			f.Problem = worse(env.profile(t), mine, file)
			for _, u := range mine {
				if u.File != nil && len(f.files) < len(u.File.Parts) {
					f.Problem = fmt.Sprintf("It has %d files, and what you have has %d", len(f.files), len(u.File.Parts))
				}
			}
		}
		if f.Problem != "" || len(mine) == 0 {
			problems = append(problems, path.Base(f.Name)+": "+f.Problem)
			continue
		}
		use := how
		if f.unpacked {
			use = "move"
		}
		if err := s.bring(ctx, conf, k, &t, mine, units, file, f.files, use, "Replaced by "+g.Release.Name); err != nil {
			return err
		}
		done = append(done, mine...)
		if units, err = s.Units(ctx, t); err != nil {
			return err
		}
	}
	if len(done) == 0 {
		if len(problems) > 3 {
			problems = append(problems[:3], fmt.Sprintf("and %d more", len(problems)-3))
		}
		return errors.New("nothing could be imported. " + strings.Join(problems, ". "))
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE arr_grabs SET state = ?, message = '', remaining = 0 WHERE id = ?`, stateImported, g.ID); err != nil {
		return err
	}
	slices.SortFunc(done, func(a, b Unit) int { return a.Season*10000 + a.Number - b.Season*10000 - b.Number })
	s.changed("arr.queue")
	s.changed("arr.titles")
	s.tell(Notice{Event: "imported", Title: "Ready to " + k.Verb + ": " + t.Label(done), Text: g.Release.Name, Poster: t.Poster, Private: k.Private})
	s.wake()
	if err := s.queueSubtitles(ctx); err != nil {
		return err
	}
	return s.scan(ctx, t.LibraryID)
}

// set is the files that are imported as one: a single file, or an album.
type set struct {
	Found
	files []Found
}

func rank(k Kind, quality string) int {
	return slices.IndexFunc(k.Qualities, func(q release.Quality) bool { return q.Name == quality })
}

// worse says why a file should not replace what the units have.
func worse(p Profile, units []Unit, f File) string {
	for _, u := range units {
		if u.File == nil || u.File.Hash != "" && u.File.Hash == f.Hash {
			continue
		}
		now, was := p.step(f.Quality), p.step(u.File.Quality)
		if now < was && p.allows(u.File.Quality) {
			return "It is " + f.Quality + ", and you already have " + u.File.Quality
		}
	}
	return ""
}

// describe builds the row for a file that is about to be imported.
func (s *Service) describe(k Kind, t Title, p Pick, f Found) File {
	name := p.Name
	r := k.Parse(name)
	if f.parsed.Raw != "" && r.Pack { // a file in a pack often has its own full name
		if own := k.Parse(release.Base(f.Name)); own.Group != "" {
			r.Group = own.Group
		}
		name = release.Base(f.Name)
	}
	langs := f.media.Languages
	if len(langs) == 0 {
		langs = r.Languages
	}
	if len(langs) == 0 && t.Language != "" {
		langs = []string{t.Language}
	}
	m := f.media
	if len(m.HDR) > 0 && len(r.HDR) > 0 { // the name says which kind
		m.HDR = r.HDR
	}
	return File{TitleID: t.ID, Node: 1, Root: t.Root, Size: f.Size, Quality: f.Quality, Revision: max(1, f.revision), Languages: list(langs), Group: r.Group, Edition: r.Edition, Scene: name, Hash: p.Hash, Media: m}
}

// bring puts files into the library as mine, which are units of t. all are t's
// units. There is one file, unless the kind has sets. Files that nothing needs
// any more are recycled.
func (s *Service) bring(ctx context.Context, conf Settings, k Kind, t *Title, mine, all []Unit, file File, from []Found, how, why string) error {
	naming := conf.Naming[k.ID]
	if t.Path == "" {
		t.Path = naming.folder(k, *t)
		if err := s.saveTitle(ctx, s.db, t); err != nil {
			return err
		}
	}
	type piece struct {
		src, rel, dst, tmp, how string
		size                    int64
	}
	pieces := make([]piece, len(from))
	file.Root = t.Root
	asked := how
	undo := func(err error) error {
		for _, p := range pieces {
			switch p.how {
			case "":
			case "move":
				// Not a plain rename: the download can be on another disk.
				_, back := s.place(context.WithoutCancel(ctx), Settings{}, p.tmp, p.src, "move")
				err = errors.Join(err, back)
			default:
				err = errors.Join(err, os.Remove(p.tmp))
			}
		}
		return err
	}
	for i, f := range from {
		p := piece{src: f.Path, size: f.Size}
		named := file
		named.tokens = f.tokens
		target := naming.target(k, *t, mine, named)
		name := path.Base(target)
		if !conf.Rename {
			name = release.Base(f.Path)
		}
		dir := t.Path
		if d := path.Dir(target); d != "." {
			dir = path.Join(t.Path, d)
		}
		if disc := path.Base(path.Dir(f.Name)); k.Many && !conf.Rename && discRE.MatchString(disc) {
			dir = path.Join(dir, disc)
		}
		p.rel = path.Join(dir, name+strings.ToLower(filepath.Ext(f.Path)))
		var err error
		if p.dst, err = below(t.Root, p.rel); err != nil {
			return undo(err)
		}
		there := false
		if st, err := os.Stat(p.src); err == nil {
			if cur, err := os.Stat(p.dst); err == nil && os.SameFile(st, cur) {
				there = true // an interrupted import got this far
			}
		}
		// The new files go in under hidden names first, so a full disk or a lost
		// connection never costs the old ones.
		if !there {
			p.tmp = filepath.Join(filepath.Dir(p.dst), partPrefix+filepath.Base(p.dst))
			if i > 0 {
				p.tmp = filepath.Join(filepath.Dir(p.dst), fmt.Sprint(partPrefix, i, "-", filepath.Base(p.dst)))
			}
			if err := os.Remove(p.tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return undo(err)
			}
			if p.how, err = s.place(ctx, conf, p.src, p.tmp, asked); err != nil {
				p.how = ""
				return undo(err)
			}
		}
		pieces[i] = p
	}
	replaced := []string{}
	for _, u := range mine {
		if u.File == nil || slices.Contains(replaced, u.File.Rel) || u.File.Node != 1 ||
			slices.ContainsFunc(pieces, func(p piece) bool { return p.how == "" && slices.Contains(u.File.all(), p.rel) }) {
			continue
		}
		other := slices.ContainsFunc(all, func(o Unit) bool {
			return o.FileID != nil && *o.FileID == u.File.ID && !slices.ContainsFunc(mine, func(m Unit) bool { return m.ID == o.ID })
		})
		if other { // it still holds another episode
			continue
		}
		replaced = append(replaced, u.File.Rel)
		if err := s.discard(ctx, conf, *t, *u.File, all, why); err != nil {
			return undo(err)
		}
	}
	for i := range pieces {
		p := &pieces[i]
		if p.how != "" {
			// Something the engine does not know about may have the name.
			for n, rel := 2, p.rel; exists(p.dst); n++ {
				ext := path.Ext(rel)
				p.rel = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(rel, ext), n, ext)
				var err error
				if p.dst, err = below(t.Root, p.rel); err != nil {
					return undo(err)
				}
			}
			if err := s.mkdir(conf, filepath.Dir(p.dst)); err != nil { // recycling can remove an empty folder
				return undo(err)
			}
			if err := rename(p.tmp, p.dst); err != nil {
				return undo(err)
			}
			how, p.how = p.how, "" // undo has nothing to do for it any more
		}
		s.extras(ctx, conf, p.src, p.dst)
	}
	if k.Many {
		parts := make([]Part, len(pieces))
		srcs := make([]string, len(pieces))
		for i, p := range pieces {
			parts[i], srcs[i] = Part{p.rel, p.size}, p.src
		}
		file.setParts(parts)
		for _, x := range leftovers(k, srcs) { // the cover
			ext := strings.ToLower(filepath.Ext(x))
			to := filepath.Join(filepath.Dir(file.full(file.Rel)), filepath.Base(x))
			if !slices.Contains([]string{".jpg", ".jpeg", ".png", ".cue", ".lrc"}, ext) || exists(to) {
				continue
			}
			if _, err := s.place(ctx, conf, x, to, "copy"); err != nil {
				s.log.Warn("could not bring a file along", "file", filepath.Base(x), "error", err)
			}
		}
	} else {
		file.Rel = pieces[0].rel
	}
	file.AddedAt = db.Now()
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.saveFile(ctx, tx, &file); err != nil {
			return err
		}
		for _, u := range mine {
			if _, err := tx.ExecContext(ctx, `UPDATE arr_units SET file_id = ? WHERE id = ?`, file.ID, u.ID); err != nil {
				return err
			}
		}
		return s.note(ctx, tx, "imported", *t, mine, file.Scene, map[string]any{"path": file.full(file.Rel), "quality": file.Quality, "score": file.Score, "formats": file.Formats, "size": file.Size, "how": how, "replaced": replaced, "group": file.Group})
	}); err != nil {
		return err
	}
	if conf.NFO {
		s.writeDetails(ctx, conf, k, *t, mine, file)
	}
	return nil
}

// extras brings subtitles and the like that sit next to a file.
func (s *Service) extras(ctx context.Context, conf Settings, src, dst string) {
	want := (&env{Settings: conf}).extras()
	stem := strings.ToLower(release.Base(src))
	to := strings.TrimSuffix(dst, filepath.Ext(dst))
	dir := filepath.Dir(src)
	for _, d := range []string{dir, filepath.Join(dir, "Subs"), filepath.Join(dir, "Subs", release.Base(src)), filepath.Join(dir, "subtitles")} {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if !e.Type().IsRegular() || !slices.Contains(want, ext) {
				continue
			}
			base := strings.ToLower(strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())))
			tail, own := strings.CutPrefix(base, stem)
			if !own {
				if d == dir || !strings.EqualFold(filepath.Base(d), release.Base(src)) && len(entries) > 60 {
					continue
				}
				if r := release.ParseFile(base); len(r.Episodes) > 0 && d != filepath.Join(dir, "Subs", release.Base(src)) {
					continue // it belongs to another episode
				}
				tail = "." + strings.TrimLeft(base, "0123456789_ ") // 2_English.srt
			}
			suffix := ""
			for _, w := range strings.FieldsFunc(tail, func(r rune) bool { return strings.ContainsRune("._- ()[]", r) }) {
				if c := release.LanguageCode(w); c != "" && suffix == "" {
					suffix = "." + c
				}
				if w == "forced" || w == "sdh" {
					suffix += "." + w
				}
			}
			if exists(to + suffix + ext) {
				continue
			}
			if _, err := s.place(ctx, conf, filepath.Join(d, e.Name()), to+suffix+ext, "copy"); err != nil {
				s.log.Warn("could not bring a subtitle along", "file", e.Name(), "error", err)
			}
		}
	}
}

// importNow lets a person finish an import that needs them.
func (s *Service) importNow(ctx context.Context, id int64, choices []Choice) error {
	g, err := s.grabByID(ctx, id)
	if err != nil {
		return missing(err, "download")
	}
	if g.State != stateAttention && g.State != string(download.Completed) {
		return httpx.Conflict("That download is not waiting for you.")
	}
	if err := s.importGrab(ctx, g, choices); err != nil {
		return httpx.BadRequest("%s", sentence(err))
	}
	return nil
}
