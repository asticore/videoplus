package arr

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/arr/release"
	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/settings"
)

// SubtitleSettings say which subtitles to look for. They come from
// OpenSubtitles.com, which needs a free account and a free API key.
type SubtitleSettings struct {
	Enabled   bool     `json:"enabled"`
	Languages []string `json:"languages"`
	Username  string   `json:"username"`
	Password  string   `json:"password" secret:"1"`
	APIKey    string   `json:"apiKey" secret:"1"`
	Inside    bool     `json:"inside"`    // subtitles inside the video count
	SkipAudio bool     `json:"skipAudio"` // none for videos spoken in the language
	Hearing   string   `json:"hearing"`   // any, prefer or avoid: with sounds written out
	MinScore  int      `json:"minScore"`  // 0 to 100
	Sync      bool     `json:"sync"`      // fit the times to the sound
	// UpgradeDays keeps looking for a better match this long. 0 never does.
	UpgradeDays int `json:"upgradeDays"`
}

const subtitleKey = "arr.subtitles"

func (s *Service) subtitleSettings(ctx context.Context) (SubtitleSettings, error) {
	c, err := settings.Get(ctx, s.db, subtitleKey, SubtitleSettings{Inside: true, Hearing: "any", MinScore: 55, Sync: true, UpgradeDays: 14})
	noNulls(&c)
	return c, err
}

// goodScore is a match that needs no upgrade.
const goodScore = 90

type subsLogin struct {
	key, token, base string
	until            time.Time // of the token
	wait             time.Time // the day's downloads are used up
}

// FoundSubtitle is one that can be downloaded.
type FoundSubtitle struct {
	Ref      string `json:"ref"`
	Language string `json:"language"`
	Name     string `json:"name"` // the release it was made for
	Score    int    `json:"score"`
	Hearing  bool   `json:"hearing"`
	Forced   bool   `json:"forced"`
	Machine  bool   `json:"machine"` // translated by a computer
	Uses     int    `json:"uses"`
}

// HadSubtitle is one a file has.
type HadSubtitle struct {
	ID       int64  `json:"id"` // 0 when Video Plus did not download it
	Language string `json:"language"`
	Name     string `json:"name"`
	Score    int    `json:"score"`
	Shift    int64  `json:"shift"` // milliseconds the times were moved
	Inside   bool   `json:"inside"`
}

// FileSubtitles is what a file has and misses.
type FileSubtitles struct {
	FileID  int64         `json:"fileId"`
	Label   string        `json:"label"`
	Have    []HadSubtitle `json:"have"`
	Missing []string      `json:"missing"`
}

// SubtitlePick downloads one.
type SubtitlePick struct {
	Ref      string `json:"ref"`
	Language string `json:"language"`
	Name     string `json:"name"`
	Score    int    `json:"score"`
}

// PlayingFile is a library file as the download engine knows it.
type PlayingFile struct {
	ID int64 `json:"id"`
}

// ShiftInput moves the times of subtitles. Auto lets the sound decide.
type ShiftInput struct {
	Ms   int64 `json:"ms"`
	Auto bool  `json:"auto"`
}

// theirCodes are the languages OpenSubtitles writes in another way.
var theirCodes = map[string]string{"pt": "pt-pt", "zh": "zh-cn,zh-tw", "es-419": "ea"}

func (s *Service) subsHeaders(c SubtitleSettings) []string {
	return []string{"Api-Key", c.APIKey, "User-Agent", "VideoPlus v1.0"}
}

var errQuota = errors.New("the downloads that OpenSubtitles allows for today are used up")

// subsError turns an answer of OpenSubtitles into advice.
func subsError(err error) error {
	switch fetch.Status(err) {
	case 0:
		return fmt.Errorf("OpenSubtitles can't be reached: %w", err)
	case http.StatusUnauthorized:
		return errors.New("OpenSubtitles did not accept the user name or password. Check them under Settings, Subtitles")
	case http.StatusForbidden:
		return errors.New("OpenSubtitles did not accept the API key. Check it under Settings, Subtitles")
	case http.StatusNotAcceptable:
		return errQuota
	}
	return fmt.Errorf("OpenSubtitles: %w", err)
}

// subsToken signs in, because downloads need an account.
func (s *Service) subsToken(ctx context.Context, c SubtitleSettings) (string, string, error) {
	key := c.APIKey + "\n" + c.Username + "\n" + c.Password
	s.mu.Lock()
	l := s.subs
	s.mu.Unlock()
	if l.key == key && time.Now().Before(l.until) {
		return l.base, l.token, nil
	}
	var res struct {
		Token string `json:"token"`
		Base  string `json:"base_url"`
	}
	if err := fetch.JSON(ctx, s.http, "POST", s.subtitlesAPI+"/login", map[string]string{"username": c.Username, "password": c.Password}, &res, s.subsHeaders(c)...); err != nil {
		return "", "", subsError(err)
	}
	base := s.subtitlesAPI
	if h := strings.TrimPrefix(res.Base, "https://"); h == "opensubtitles.com" || strings.HasSuffix(h, ".opensubtitles.com") && !strings.ContainsAny(h, "/@:") {
		base = "https://" + h + "/api/v1" // accounts that pay have their own server
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs = subsLogin{key: key, token: res.Token, base: base, until: time.Now().Add(12 * time.Hour), wait: s.subs.wait}
	return base, res.Token, nil
}

// videoHash is how OpenSubtitles knows a file: its size plus the first and last
// 64 KB, added up as numbers.
func videoHash(full string) (string, error) {
	const part = 64 << 10
	f, err := os.Open(full)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() < 2*part {
		return "", err
	}
	sum := uint64(st.Size())
	buf := make([]byte, part)
	for _, at := range []int64{0, st.Size() - part} {
		if _, err := io.ReadFull(io.NewSectionReader(f, at, part), buf); err != nil {
			return "", err
		}
		for i := 0; i < part; i += 8 {
			sum += binary.LittleEndian.Uint64(buf[i:])
		}
	}
	return fmt.Sprintf("%016x", sum), nil
}

// subject of a search for subtitles.
type subbed struct {
	title Title
	units []Unit
	file  File
}

// findSubtitles asks for subtitles in some languages, best first.
func (s *Service) findSubtitles(ctx context.Context, c SubtitleSettings, v subbed, langs []string) ([]FoundSubtitle, error) {
	hash, err := videoHash(v.file.full(v.file.Rel))
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	var codes []string
	for _, l := range langs {
		if t := theirCodes[l]; t != "" {
			l = t
		}
		codes = append(codes, strings.Split(l, ",")...)
	}
	slices.Sort(codes)
	q.Set("languages", strings.Join(codes, ","))
	if hash != "" {
		q.Set("moviehash", hash)
	}
	k, _ := kindOf(v.title.Kind)
	before := ""
	if !k.Single && len(v.units) > 0 {
		before = "parent_"
		q.Set("season_number", strconv.Itoa(v.units[0].Season))
		q.Set("episode_number", strconv.Itoa(v.units[0].Number))
	}
	if id := strings.TrimLeft(strings.TrimPrefix(v.title.IDs["imdb"], "tt"), "0"); id != "" {
		q.Set(before+"imdb_id", id)
	} else if id := v.title.IDs["tmdb"]; id != "" {
		q.Set(before+"tmdb_id", id)
	} else {
		q.Set("query", strings.ToLower(v.title.Title))
	}
	var res struct {
		Data []struct {
			Attributes struct {
				Language string `json:"language"`
				Release  string `json:"release"`
				Uses     int    `json:"download_count"`
				Hearing  bool   `json:"hearing_impaired"`
				Forced   bool   `json:"foreign_parts_only"`
				Trusted  bool   `json:"from_trusted"`
				AI       bool   `json:"ai_translated"`
				Machine  bool   `json:"machine_translated"`
				Hash     bool   `json:"moviehash_match"`
				Files    []struct {
					ID   int64  `json:"file_id"`
					Name string `json:"file_name"`
				} `json:"files"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := fetch.JSON(ctx, s.http, "GET", s.subtitlesAPI+"/subtitles?"+q.Encode(), nil, &res, s.subsHeaders(c)...); err != nil {
		return nil, subsError(err)
	}
	out := []FoundSubtitle{}
	for _, d := range res.Data {
		a := d.Attributes
		if len(a.Files) != 1 { // in several parts, for a video in several parts
			continue
		}
		f := FoundSubtitle{Ref: strconv.FormatInt(a.Files[0].ID, 10), Language: a.Language, Name: a.Release, Hearing: a.Hearing, Forced: a.Forced, Machine: a.AI || a.Machine, Uses: a.Uses}
		for ours, t := range theirCodes {
			if slices.Contains(strings.Split(t, ","), strings.ToLower(a.Language)) {
				f.Language = ours
			}
		}
		if f.Name == "" {
			f.Name = a.Files[0].Name
		}
		f.Score = scoreSubtitle(v.file, f, a.Hash, a.Trusted, c.Hearing)
		out = append(out, f)
	}
	slices.SortStableFunc(out, func(a, b FoundSubtitle) int {
		if a.Score != b.Score {
			return b.Score - a.Score
		}
		return b.Uses - a.Uses
	})
	return out, nil
}

// scoreSubtitle says how well subtitles fit a file. The same file scores 100,
// and the right title from another release 50.
func scoreSubtitle(have File, f FoundSubtitle, hash, trusted bool, hearing string) int {
	n := 50
	if hash {
		n = 100
	} else {
		r := release.ParseFile(f.Name)
		mine := release.Find(release.Video, have.Quality)
		if r.Group != "" && strings.EqualFold(r.Group, have.Group) {
			n += 20
		}
		web := func(s release.Source) release.Source {
			if s == release.SourceWebRip {
				return release.SourceWeb
			}
			return s
		}
		if mine.Source != release.SourceUnknown && web(r.Quality.Source) == web(mine.Source) {
			n += 15 // the same cut, with the same start
		} else if r.Quality.Source != release.SourceUnknown {
			n -= 5
		}
		if mine.Resolution > 0 && r.Quality.Resolution == mine.Resolution {
			n += 5
		}
		if strings.EqualFold(r.Edition, have.Edition) {
			n += 5
		} else {
			n -= 10
		}
		if trusted {
			n += 3
		}
	}
	if f.Machine {
		n -= 25
	}
	if f.Forced { // only the lines in another language
		n -= 40
	}
	if hearing == "prefer" && !f.Hearing || hearing == "avoid" && f.Hearing {
		n -= 8
	}
	return min(100, max(0, n))
}

var subtitleTypes = []string{".srt", ".vtt", ".ass", ".ssa", ".sub"}

// sideLanguages lists the languages of the subtitle files next to a video.
func sideLanguages(full string) []string {
	var out []string
	stem := strings.TrimSuffix(filepath.Base(full), filepath.Ext(full))
	for _, p := range siblings(full, mediaExts()) {
		if !slices.Contains(subtitleTypes, strings.ToLower(filepath.Ext(p))) {
			continue
		}
		tail := strings.TrimPrefix(strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)), stem)
		lang := "" // unknown
		for _, x := range strings.FieldsFunc(tail, func(r rune) bool { return r == '.' || r == '_' }) {
			if l := release.LanguageCode(x); l != "" && lang == "" {
				lang = l
			}
			if strings.EqualFold(x, "forced") {
				lang = "forced"
				break
			}
		}
		out = append(out, lang)
	}
	return out
}

// had lists the subtitles of a file, and which languages miss.
func (s *Service) had(ctx context.Context, c SubtitleSettings, v subbed) (FileSubtitles, error) {
	f := v.file
	out := FileSubtitles{FileID: f.ID, Label: v.title.Label(v.units), Have: []HadSubtitle{}, Missing: []string{}}
	rows, err := s.db.QueryContext(ctx, `SELECT id, language, name, score, shift_ms, path FROM arr_subtitles WHERE file_id = ?`, f.ID)
	if err != nil {
		return out, err
	}
	ours := map[string]bool{}
	for rows.Next() {
		var h HadSubtitle
		var rel string
		if err := rows.Scan(&h.ID, &h.Language, &h.Name, &h.Score, &h.Shift, &rel); err != nil {
			rows.Close()
			return out, err
		}
		if exists(f.full(rel)) {
			ours[h.Language] = true
			out.Have = append(out.Have, h)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	for _, l := range sideLanguages(f.full(f.Rel)) {
		if !ours[l] {
			out.Have = append(out.Have, HadSubtitle{Language: l, Name: "Next to the video"})
		}
	}
	for _, l := range f.Media.Subtitles {
		if code := release.LanguageCode(l); code != "" {
			l = code
		}
		out.Have = append(out.Have, HadSubtitle{Language: l, Name: "Inside the video", Inside: true})
	}
	for _, l := range c.Languages {
		if slices.ContainsFunc(out.Have, func(h HadSubtitle) bool { return h.Language == l && (!h.Inside || c.Inside) }) ||
			c.SkipAudio && len(f.Media.Languages) > 0 && release.LanguageCode(f.Media.Languages[0]) == l {
			continue
		}
		out.Missing = append(out.Missing, l)
	}
	return out, nil
}

// subbedFiles lists the videos on the main server that subtitles can go next to.
func (s *Service) subbedFiles(ctx context.Context, t Title) ([]subbed, error) {
	k, _ := kindOf(t.Kind)
	// Private titles are not sent to a subtitle service.
	if !k.video() || k.Private {
		return nil, nil
	}
	units, err := s.Units(ctx, t)
	if err != nil {
		return nil, err
	}
	var out []subbed
	for _, u := range units {
		if u.File == nil || u.File.Node != 1 {
			continue
		}
		if i := slices.IndexFunc(out, func(x subbed) bool { return x.file.ID == u.File.ID }); i >= 0 {
			out[i].units = append(out[i].units, u)
			continue
		}
		out = append(out, subbed{t, []Unit{u}, *u.File})
	}
	return out, nil
}

// getSubtitle downloads one and puts it next to the video.
func (s *Service) getSubtitle(ctx context.Context, c SubtitleSettings, v subbed, p SubtitlePick) error {
	s.mu.Lock()
	wait := s.subs.wait
	s.mu.Unlock()
	if time.Now().Before(wait) {
		return subsError(&fetch.StatusError{Status: http.StatusNotAcceptable})
	}
	base, token, err := s.subsToken(ctx, c)
	if err != nil {
		return err
	}
	id, err := strconv.ParseInt(p.Ref, 10, 64)
	if err != nil {
		return httpx.BadRequest("Choose subtitles from the list.")
	}
	var res struct {
		Link string `json:"link"`
	}
	if err := fetch.JSON(ctx, s.http, "POST", base+"/download", map[string]any{"file_id": id, "sub_format": "srt"}, &res, append(s.subsHeaders(c), "Authorization", "Bearer "+token)...); err != nil {
		s.mu.Lock()
		switch fetch.Status(err) {
		case http.StatusNotAcceptable:
			s.subs.wait = time.Now().Add(6 * time.Hour)
		case http.StatusUnauthorized:
			s.subs.until = time.Time{}
		}
		s.mu.Unlock()
		return subsError(err)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", res.Link, nil)
	if err != nil {
		return errors.New("OpenSubtitles gave no file")
	}
	raw, _, err := fetch.Do(s.http, req)
	if err != nil {
		return subsError(err)
	}
	text := plainText(raw)
	if len(cues(text)) == 0 {
		return errors.New("the file holds no subtitles")
	}
	full := v.file.full(v.file.Rel)
	var shift int64
	if c.Sync && p.Score < 100 {
		fixed, by, err := s.synced(ctx, full, text)
		if err == nil {
			text, shift = fixed, by
		} else if ctx.Err() != nil {
			return ctx.Err()
		} else {
			s.log.Debug("could not sync subtitles", "file", v.file.Rel, "error", err)
		}
	}
	rel := strings.TrimSuffix(v.file.Rel, filepath.Ext(v.file.Rel)) + "." + p.Language + ".srt"
	conf, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	var ours int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM arr_subtitles WHERE file_id = ? AND path = ?`, v.file.ID, rel).Scan(&ours); err != nil {
		return err
	}
	if exists(v.file.full(rel)) && ours == 0 {
		return httpx.Conflict("There are %s subtitles that Video Plus did not download. They are left alone.", p.Language)
	}
	if err := writeWhole(v.file.full(rel), []byte(text)); err != nil {
		return err
	}
	s.chmod(conf, v.file.full(rel))
	if v.file.ID == 0 {
		return nil
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO arr_subtitles (file_id, language, provider, ref, name, score, path, shift_ms, at) VALUES (?,?,'opensubtitles',?,?,?,?,?,?)
		ON CONFLICT (file_id, language) DO UPDATE SET ref=excluded.ref, name=excluded.name, score=excluded.score, path=excluded.path, shift_ms=excluded.shift_ms, at=excluded.at`,
		v.file.ID, p.Language, p.Ref, p.Name, p.Score, rel, shift, db.Now())
	s.changed("arr.titles")
	return err
}

// writeWhole replaces a file at once, so that nobody reads half of it.
func writeWhole(full string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(full), partPrefix)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = rename(f.Name(), full)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

type subtitlePayload struct {
	Title int64 `json:"title"` // 0 looks at everything that is due
}

func (s *Service) queueSubtitles(ctx context.Context) error {
	c, err := s.subtitleSettings(ctx)
	if err != nil || !c.Enabled {
		return err
	}
	return s.jobs.Add(ctx, "arr.subs", "0", subtitlePayload{})
}

// runSubtitles looks for missing subtitles, and for better ones for new files.
func (s *Service) runSubtitles(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p subtitlePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	c, err := s.subtitleSettings(ctx)
	if err != nil {
		return err
	}
	if len(c.Languages) == 0 {
		return nil
	}
	titles, err := s.titles(ctx, everyone, `t.monitored = 1 AND ?1 = 0 OR t.id = ?1`, p.Title)
	if err != nil {
		return err
	}
	got, asked := 0, 0
	for i, t := range titles {
		if t.Have == 0 {
			continue
		}
		files, err := s.subbedFiles(ctx, t)
		if err != nil {
			return err
		}
		for _, v := range files {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			langs, scores, err := s.subtitlesDue(ctx, c, v, p.Title != 0)
			if err != nil {
				return err
			}
			if len(langs) == 0 {
				continue
			}
			if asked++; asked > 100 && p.Title == 0 { // go on in an hour
				return nil
			}
			report(float64(i)/float64(len(titles)), "Subtitles for "+t.Label(v.units))
			found, err := s.findSubtitles(ctx, c, v, langs)
			if err != nil {
				return err
			}
			for _, l := range langs {
				if err := s.tried(ctx, v.file.ID, l); err != nil {
					return err
				}
				i := slices.IndexFunc(found, func(f FoundSubtitle) bool {
					return f.Language == l && f.Score >= c.MinScore && (scores[l] == 0 || f.Score >= scores[l]+10)
				})
				if i < 0 {
					continue
				}
				f := found[i]
				err := s.getSubtitle(ctx, c, v, SubtitlePick{Ref: f.Ref, Language: l, Name: f.Name, Score: f.Score})
				var known *httpx.Error
				if errors.As(err, &known) { // a file is in the way
					continue
				}
				if errors.Is(err, errQuota) {
					report(1, sentence(err))
					return nil
				}
				if err != nil {
					return err
				}
				got++
			}
			select { // they allow a few searches a second
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(settle / 6):
			}
		}
	}
	report(1, fmt.Sprintf("Found %d subtitles", got))
	return nil
}

// subtitlesDue picks the languages to look for now, with the score to beat. A
// new file is tried every day, and one that is older than a week every month.
func (s *Service) subtitlesDue(ctx context.Context, c SubtitleSettings, v subbed, now bool) ([]string, map[string]int, error) {
	age, wait := daysAgo(v.file.AddedAt), 0.9
	if age > 7 {
		wait = 30
	}
	var due []string
	for _, l := range c.Languages {
		var at int64
		err := s.db.QueryRowContext(ctx, `SELECT at FROM arr_subtitle_tries WHERE file_id = ? AND language = ?`, v.file.ID, l).Scan(&at)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, err
		}
		if now || daysAgo(at) > wait {
			due = append(due, l)
		}
	}
	if len(due) == 0 { // without looking at the disk, which may be asleep
		return nil, nil, nil
	}
	h, err := s.had(ctx, c, v)
	if err != nil {
		return nil, nil, err
	}
	want, scores := h.Missing, map[string]int{}
	for _, x := range h.Have {
		if x.ID != 0 && x.Score < goodScore && age < float64(c.UpgradeDays) && slices.Contains(c.Languages, x.Language) {
			want, scores[x.Language] = append(want, x.Language), x.Score
		}
	}
	for _, l := range due {
		if !slices.Contains(want, l) { // it has them
			if err := s.tried(ctx, v.file.ID, l); err != nil {
				return nil, nil, err
			}
		}
	}
	return slices.DeleteFunc(want, func(l string) bool { return !slices.Contains(due, l) }), scores, nil
}

func (s *Service) tried(ctx context.Context, file int64, lang string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO arr_subtitle_tries (file_id, language, at) VALUES (?,?,?) ON CONFLICT DO UPDATE SET at = excluded.at`, file, lang, db.Now())
	return err
}

// subbedFile finds one file for the web pages.
// libraryVideo is what to search for a file that is playing. A file that is not
// on the download list is described from what the library knows, and what is
// downloaded for it is not followed afterwards: it has no File.ID.
func (s *Service) libraryVideo(ctx context.Context, u auth.User, id int64) (subbed, error) {
	f, err := s.lib.File(ctx, u, id)
	if err != nil {
		return subbed{}, missing(err, "file")
	}
	var tracked int64
	err = s.db.QueryRowContext(ctx, `SELECT id FROM arr_files WHERE node_id = ? AND root = ? AND rel = ?`, f.Location.Node, f.Location.Root, f.Location.Rel).Scan(&tracked)
	if err == nil {
		return s.subbedFile(ctx, u, tracked)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return subbed{}, err
	}
	if f.Location.Node != 1 {
		return subbed{}, httpx.BadRequest("Subtitles can only be downloaded for files on the main server.")
	}
	var item, season, number sql.NullInt64
	var kind, title, show string
	var showID sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT i.id, i.season, i.number, l.kind, i.title, coalesce(g.title, p.title, ''), coalesce(g.id, p.id)
		FROM item_files x JOIN items i ON i.id = x.item_id JOIN libraries l ON l.id = i.library_id
		LEFT JOIN items p ON p.id = i.parent_id LEFT JOIN items g ON g.id = p.parent_id
		WHERE x.file_id = ? LIMIT 1`, id).Scan(&item, &season, &number, &kind, &title, &show, &showID)
	if err != nil {
		return subbed{}, missing(err, "file")
	}
	// Only these, so that nothing private is sent to a subtitle service.
	if !slices.Contains([]string{"movies", "tv", "anime", "other"}, kind) {
		return subbed{}, httpx.BadRequest("Online subtitles are for movies and shows.")
	}
	v := subbed{title: Title{Kind: kind}, file: File{Node: 1, Root: f.Location.Root, Rel: f.Location.Rel, Size: f.Size, Scene: strings.TrimSuffix(f.Name, filepath.Ext(f.Name))}}
	v.title.Title = title
	if showID.Valid { // an episode goes by its show
		item, v.title.Title = showID, show
		v.units = []Unit{{Season: int(season.Int64), Number: int(number.Int64)}}
	}
	v.title.IDs = map[string]string{}
	rows, err := s.db.QueryContext(ctx, `SELECT source, value FROM item_external_ids WHERE item_id = ?`, item)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var source, value string
		if err := rows.Scan(&source, &value); err != nil {
			return v, err
		}
		v.title.IDs[source] = value
	}
	return v, rows.Err()
}

func (s *Service) subbedFile(ctx context.Context, u auth.User, id int64) (subbed, error) {
	l, err := s.titles(ctx, u, `t.id = (SELECT title_id FROM arr_files WHERE id = ?)`, id)
	if err != nil {
		return subbed{}, err
	}
	for _, t := range l {
		files, err := s.subbedFiles(ctx, t)
		if err != nil {
			return subbed{}, err
		}
		for _, f := range files {
			if f.file.ID == id {
				return f, nil
			}
		}
	}
	return subbed{}, httpx.NotFound("That file was not found on the main server.")
}

var languageRE = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,3})?$`)

func (s *Service) saveSubtitleSettings(ctx context.Context, in SubtitleSettings) error {
	old, err := s.subtitleSettings(ctx)
	if err != nil {
		return err
	}
	unmask(&in, &old)
	noNulls(&in)
	for _, l := range in.Languages {
		if !languageRE.MatchString(l) {
			return httpx.BadRequest("%q is not a language code.", l)
		}
	}
	if !slices.Contains([]string{"any", "prefer", "avoid"}, in.Hearing) {
		in.Hearing = "any"
	}
	if in.MinScore < 0 || in.MinScore > 100 || in.UpgradeDays < 0 {
		return httpx.BadRequest("Use a score from 0 to 100, and 0 or more days.")
	}
	if in.Enabled && (len(in.Languages) == 0 || in.APIKey == "" || in.Username == "" || in.Password == "") {
		return httpx.BadRequest("Choose a language, and fill in the OpenSubtitles.com account and API key.")
	}
	return settings.Set(ctx, s.db, subtitleKey, in)
}

func (s *Service) subtitleRoutes() []httpx.Route {
	file := func(f func(w http.ResponseWriter, r *http.Request, c SubtitleSettings, v subbed) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			v, err := s.subbedFile(r.Context(), auth.From(r.Context()), id)
			if err != nil {
				return err
			}
			c, err := s.subtitleSettings(r.Context())
			if err != nil {
				return err
			}
			return f(w, r, c, v)
		}
	}
	// one is a subtitle file that Video Plus downloaded.
	one := func(f func(w http.ResponseWriter, r *http.Request, id int64, v subbed, rel string) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			var fileID int64
			var rel string
			if err := s.db.QueryRowContext(r.Context(), `SELECT file_id, path FROM arr_subtitles WHERE id = ?`, id).Scan(&fileID, &rel); err != nil {
				return missing(err, "subtitle file")
			}
			v, err := s.subbedFile(r.Context(), auth.From(r.Context()), fileID)
			if err != nil {
				return err
			}
			return f(w, r, id, v, rel)
		}
	}
	// playing is a library file, whether or not it is on the download list.
	playing := func(f func(w http.ResponseWriter, r *http.Request, c SubtitleSettings, v subbed) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			c, err := s.subtitleSettings(r.Context())
			if err != nil {
				return err
			}
			if c.APIKey == "" {
				return httpx.BadRequest("To search online, add your OpenSubtitles.com account under Settings, Subtitles.")
			}
			v, err := s.libraryVideo(r.Context(), auth.From(r.Context()), id)
			if err != nil {
				return err
			}
			return f(w, r, c, v)
		}
	}
	search := func(w http.ResponseWriter, r *http.Request, c SubtitleSettings, v subbed) error {
		l := r.URL.Query().Get("language")
		if !languageRE.MatchString(l) {
			return httpx.BadRequest("Choose a language.")
		}
		out, err := s.findSubtitles(r.Context(), c, v, []string{l})
		if err != nil {
			return unavailable(r.Context(), err)
		}
		return httpx.JSON(w, out)
	}
	download := func(w http.ResponseWriter, r *http.Request, c SubtitleSettings, v subbed) error {
		var in SubtitlePick
		if err := httpx.Body(w, r, &in); err != nil {
			return err
		}
		if !languageRE.MatchString(in.Language) {
			return httpx.BadRequest("Choose a language.")
		}
		if err := s.getSubtitle(r.Context(), c, v, in); err != nil {
			return unavailable(r.Context(), err)
		}
		return httpx.NoContent(w)
	}
	return []httpx.Route{
		{Method: "GET", Path: "/api/arr/library/{id}/subtitles", Access: httpx.Admin, Summary: "Search subtitles for a library file. Query: language", Resp: []FoundSubtitle{}, Handle: playing(search)},
		{Method: "POST", Path: "/api/arr/library/{id}/subtitles", Access: httpx.Admin, Summary: "Download subtitles next to a library file", Req: SubtitlePick{}, Handle: playing(download)},
		{Method: "GET", Path: "/api/arr/playing/{id}", Access: httpx.Admin, Summary: "The id that subtitle searches use for a library file, or 0", Resp: PlayingFile{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			var out PlayingFile
			err = s.db.QueryRowContext(r.Context(), `SELECT a.id FROM arr_files a JOIN files f ON f.node_id = a.node_id AND f.root = a.root AND f.rel = a.rel
				WHERE f.id = ?`, id).Scan(&out.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			return httpx.JSON(w, out)
		}},
		{Method: "GET", Path: "/api/arr/subtitles/settings", Access: httpx.Admin, Summary: "Which subtitles to look for", Resp: SubtitleSettings{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			c, err := s.subtitleSettings(r.Context())
			if err != nil {
				return err
			}
			mask(&c)
			return httpx.JSON(w, c)
		}},
		{Method: "PUT", Path: "/api/arr/subtitles/settings", Access: httpx.Admin, Summary: "Change which subtitles to look for", Req: SubtitleSettings{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in SubtitleSettings
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			if err := s.saveSubtitleSettings(r.Context(), in); err != nil {
				return err
			}
			if err := s.queueSubtitles(r.Context()); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
		{Method: "POST", Path: "/api/arr/subtitles/test", Access: httpx.Admin, Summary: "Try the OpenSubtitles.com account", Resp: Tested{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			c, err := s.subtitleSettings(r.Context())
			if err != nil {
				return err
			}
			s.mu.Lock()
			s.subs.until = time.Time{}
			s.mu.Unlock()
			out := Tested{OK: true, Message: "It works."}
			noNulls(&out)
			if _, _, err := s.subsToken(r.Context(), c); err != nil {
				out.OK, out.Message = false, sentence(err)
			}
			return httpx.JSON(w, out)
		}},
		{Method: "GET", Path: "/api/arr/titles/{id}/subtitles", Access: httpx.Admin, Summary: "The subtitles of a title's files", Resp: []FileSubtitles{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			ctx := r.Context()
			l, err := s.titles(ctx, auth.From(ctx), `t.id = ?`, r.PathValue("id"))
			if err != nil {
				return err
			}
			c, err := s.subtitleSettings(ctx)
			if err != nil {
				return err
			}
			out := []FileSubtitles{}
			for _, t := range l {
				files, err := s.subbedFiles(ctx, t)
				if err != nil {
					return err
				}
				for _, f := range files {
					h, err := s.had(ctx, c, f)
					if err != nil {
						return err
					}
					out = append(out, h)
				}
			}
			return httpx.JSON(w, out)
		}},
		{Method: "POST", Path: "/api/arr/titles/{id}/subtitles", Access: httpx.Admin, Summary: "Look for the missing subtitles of a title now", Handle: func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			if ok, err := s.visible(r.Context(), auth.From(r.Context()), id); err != nil || !ok {
				return errors.Join(err, httpx.NotFound("That title is not on the list."))
			}
			if err := s.jobs.Add(r.Context(), "arr.subs", strconv.FormatInt(id, 10), subtitlePayload{id}); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
		{Method: "GET", Path: "/api/arr/files/{id}/subtitles", Access: httpx.Admin, Summary: "Search subtitles for a file. Query: language", Resp: []FoundSubtitle{}, Handle: file(search)},
		{Method: "POST", Path: "/api/arr/files/{id}/subtitles", Access: httpx.Admin, Summary: "Download subtitles from the last search", Req: SubtitlePick{}, Handle: file(download)},
		{Method: "POST", Path: "/api/arr/subtitles/{id}/shift", Access: httpx.Admin, Summary: "Move the times of downloaded subtitles, or fit them to the sound", Req: ShiftInput{}, Resp: HadSubtitle{}, Handle: one(func(w http.ResponseWriter, r *http.Request, id int64, v subbed, rel string) error {
			var in ShiftInput
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			raw, err := os.ReadFile(v.file.full(rel))
			if err != nil {
				return httpx.NotFound("The subtitle file is gone.")
			}
			text, by := retime(string(raw), 1, in.Ms), in.Ms
			if in.Auto {
				if text, by, err = s.synced(r.Context(), v.file.full(v.file.Rel), string(raw)); err != nil {
					return unavailable(r.Context(), err)
				}
			}
			if err := writeWhole(v.file.full(rel), []byte(text)); err != nil {
				return err
			}
			h := HadSubtitle{ID: id}
			if err := s.db.QueryRowContext(r.Context(), `UPDATE arr_subtitles SET shift_ms = shift_ms + ? WHERE id = ? RETURNING language, name, score, shift_ms`, by, id).Scan(&h.Language, &h.Name, &h.Score, &h.Shift); err != nil {
				return err
			}
			return httpx.JSON(w, h)
		})},
		{Method: "DELETE", Path: "/api/arr/subtitles/{id}", Access: httpx.Admin, Summary: "Delete subtitles that Video Plus downloaded", Handle: one(func(w http.ResponseWriter, r *http.Request, id int64, v subbed, rel string) error {
			if err := os.Remove(v.file.full(rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if _, err := s.db.ExecContext(r.Context(), `DELETE FROM arr_subtitles WHERE id = ?`, id); err != nil {
				return err
			}
			// Not the same one again tomorrow.
			if _, err := s.db.ExecContext(r.Context(), `UPDATE arr_subtitle_tries SET at = ? WHERE file_id = ?`, db.Now()+30*86_400_000, v.file.ID); err != nil {
				return err
			}
			return httpx.NoContent(w)
		})},
	}
}
