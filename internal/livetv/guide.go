package livetv

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/jobs"
)

const (
	guidePast   = 8 * 24 * time.Hour // catch-up reaches back about a week
	guideFuture = 14 * 24 * time.Hour
)

type xmlText struct {
	Value string `xml:",chardata"`
}

type xmlChannel struct {
	ID    string    `xml:"id,attr"`
	Names []xmlText `xml:"display-name"`
	Icon  struct {
		Src string `xml:"src,attr"`
	} `xml:"icon"`
}

type xmlProgramme struct {
	Start      string    `xml:"start,attr"`
	Stop       string    `xml:"stop,attr"`
	Channel    string    `xml:"channel,attr"`
	Titles     []xmlText `xml:"title"`
	SubTitles  []xmlText `xml:"sub-title"`
	Descs      []xmlText `xml:"desc"`
	Categories []xmlText `xml:"category"`
	Episodes   []struct {
		System string `xml:"system,attr"`
		Value  string `xml:",chardata"`
	} `xml:"episode-num"`
	Shown *struct{} `xml:"previously-shown"`
}

func first(t []xmlText) string {
	for _, x := range t {
		if v := strings.TrimSpace(x.Value); v != "" {
			return v
		}
	}
	return ""
}

var errStop = errors.New("stop")

// readXMLTV streams a guide, which can be hundreds of megabytes.
func readXMLTV(r io.Reader, channel func(xmlChannel) error, programme func(xmlProgramme) error) error {
	d := xml.NewDecoder(r)
	d.Strict = false
	d.Entity = xml.HTMLEntity
	d.CharsetReader = func(label string, in io.Reader) (io.Reader, error) {
		if l := strings.ToLower(label); strings.HasPrefix(l, "iso-8859-") || l == "windows-1252" || l == "latin1" {
			return &latin1{in: in}, nil
		}
		return in, nil
	}
	root := false
	for {
		t, err := d.Token()
		if err == io.EOF {
			if !root {
				return errors.New("that is not a TV guide in XMLTV format")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("the TV guide is damaged: %w", err)
		}
		el, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		switch el.Name.Local {
		case "tv":
			root = true
		case "channel":
			var c xmlChannel
			if err := d.DecodeElement(&c, &el); err != nil {
				return fmt.Errorf("the TV guide is damaged: %w", err)
			}
			if err := channel(c); err != nil {
				return err
			}
		case "programme":
			var p xmlProgramme
			if err := d.DecodeElement(&p, &el); err != nil {
				return fmt.Errorf("the TV guide is damaged: %w", err)
			}
			if err := programme(p); err != nil {
				return err
			}
		default:
			if !root {
				return errors.New("that is not a TV guide in XMLTV format")
			}
		}
	}
}

// latin1 turns single-byte text into UTF-8.
type latin1 struct {
	in   io.Reader
	rest []byte
}

func (l *latin1) Read(p []byte) (int, error) {
	if len(l.rest) == 0 {
		buf := make([]byte, 4096)
		n, err := l.in.Read(buf)
		if n == 0 {
			return 0, err
		}
		out := make([]rune, n)
		for i, b := range buf[:n] {
			out[i] = rune(b)
		}
		l.rest = []byte(string(out))
	}
	n := copy(p, l.rest)
	l.rest = l.rest[n:]
	return n, nil
}

// guideTime reads "20260131183000 +0100". Seconds and the zone can be missing.
func guideTime(s string) int64 {
	digits, zone, _ := strings.Cut(strings.TrimSpace(s), " ")
	if len(digits) < 12 {
		return 0
	}
	digits = (digits + "00")[:14]
	if zone = strings.ReplaceAll(strings.TrimSpace(zone), ":", ""); zone != "" {
		if t, err := time.Parse("20060102150405 -0700", digits+" "+zone); err == nil {
			return t.UnixMilli()
		}
	}
	t, err := time.Parse("20060102150405", digits)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

var onScreenRe = regexp.MustCompile(`(?i)s(\d{1,4})\s*\.?\s*ep?(\d{1,5})`)

// episode returns 0 for parts that are not known.
func (p xmlProgramme) episode() (season, number int) {
	for _, e := range p.Episodes {
		v := strings.TrimSpace(e.Value)
		if e.System == "xmltv_ns" { // counts from zero: "0.4.0/1" is season 1, episode 5
			f := strings.Split(v, ".")
			part := func(i int) int {
				if i >= len(f) {
					return 0
				}
				a, _, _ := strings.Cut(f[i], "/")
				n, err := strconv.Atoi(strings.TrimSpace(a))
				if err != nil || n < 0 {
					return 0
				}
				return n + 1
			}
			if season, number = part(0), part(1); number > 0 {
				return season, number
			}
		} else if m := onScreenRe.FindStringSubmatch(v); m != nil {
			season, _ = strconv.Atoi(m[1])
			number, _ = strconv.Atoi(m[2])
			return season, number
		}
	}
	return 0, 0
}

func (s *service) guideFile(source int64, n int) string {
	return filepath.Join(s.cache, fmt.Sprintf("guide-%d-%d.xml", source, n))
}

// dropGuides deletes downloaded guides from number n on.
func (s *service) dropGuides(source int64, n int) {
	for ; ; n++ {
		if os.Remove(s.guideFile(source, n)) != nil {
			return
		}
	}
}

func (s *service) guideJob(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var j sourceJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return err
	}
	src, err := s.source(ctx, j.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	report(0, src.name)
	return s.updateGuide(ctx, src, j.Cached)
}

// queueGuides reads the downloaded guides again, after the choice of channels
// changed. Only programmes of channels in use are kept.
func (s *service) queueGuides(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM livetv_sources WHERE guide_at > 0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.jobs.Add(ctx, "livetv.guide", fmt.Sprint(id), sourceJob{Source: id, Cached: true}); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) updateGuide(ctx context.Context, src source, cached bool) error {
	err := s.importGuide(ctx, src, cached)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	msg := ""
	if err != nil {
		msg = redact(err.Error())
	}
	if _, dbErr := s.db.ExecContext(ctx, `UPDATE livetv_sources SET guide_at = ?, guide_error = ? WHERE id = ?`, db.Now(), msg, src.id); dbErr != nil {
		return dbErr
	}
	s.changed("guide")
	s.signal() // series recordings may have new programmes
	if err != nil {
		return errors.New(msg)
	}
	return nil
}

func (s *service) importGuide(ctx context.Context, src source, cached bool) error {
	if err := os.MkdirAll(s.cache, 0o750); err != nil {
		return err
	}
	urls := src.guides()
	var failed []error
	for i, u := range urls {
		file := s.guideFile(src.id, i)
		if _, err := os.Stat(file); cached && err == nil {
			continue
		}
		r, err := s.download(ctx, u, src.agent)
		if err == nil {
			err = save(r, file)
			err = errors.Join(err, r.Close())
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", shown(u), err))
		}
	}
	if len(failed) > 0 && len(failed) == len(urls) {
		return errors.Join(failed...)
	}
	s.dropGuides(src.id, len(urls))

	gen := time.Now().UnixMilli()
	each := func(channel func(xmlChannel) error, programme func(xmlProgramme) error) error {
		for i := range urls {
			f, err := os.Open(s.guideFile(src.id, i))
			if errors.Is(err, os.ErrNotExist) && len(urls) > 1 {
				continue // it could not be downloaded
			}
			if err != nil {
				return err
			}
			err = readXMLTV(f, channel, programme)
			f.Close()
			if err != nil && !errors.Is(err, errStop) {
				return err
			}
		}
		return nil
	}
	// Channels normally all come first, so this pass usually ends early.
	late := false
	saveChannels := func() (func(xmlChannel) error, func() error) {
		b := batch[xmlChannel]{ctx: ctx, db: s.db, save: func(tx *sql.Tx, c xmlChannel) error {
			if c.ID == "" {
				return nil
			}
			names := []string{}
			for _, n := range c.Names {
				if v := strings.TrimSpace(clean(n.Value)); v != "" {
					names = append(names, v)
				}
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO livetv_guide_channels (source_id, ext_id, names, icon, gen) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (source_id, ext_id) DO UPDATE SET names = excluded.names, icon = excluded.icon, gen = excluded.gen`, src.id, c.ID, strings.Join(names, "\n"), c.Icon.Src, gen)
			return err
		}}
		return b.add, b.flush
	}
	add, flush := saveChannels()
	if err := each(add, func(xmlProgramme) error { return errStop }); err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	if err := s.match(ctx); err != nil {
		return err
	}
	for range 2 {
		known, wanted, err := s.wanted(ctx, src.id)
		if err != nil {
			return err
		}
		add, flush := saveChannels()
		from, to := time.Now().Add(-guidePast).UnixMilli(), time.Now().Add(guideFuture).UnixMilli()
		b := batch[xmlProgramme]{ctx: ctx, db: s.db, save: func(tx *sql.Tx, p xmlProgramme) error {
			start, stop := guideTime(p.Start), guideTime(p.Stop)
			if stop <= start {
				stop = 0 // filled in below from the next programme
			}
			season, episode := p.episode()
			_, err := tx.ExecContext(ctx, `INSERT INTO livetv_programmes (guide_id, start, stop, title, subtitle, description, category, season, episode, repeat, gen) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (guide_id, start) DO UPDATE SET stop = excluded.stop, title = excluded.title, subtitle = excluded.subtitle, description = excluded.description,
				category = excluded.category, season = excluded.season, episode = excluded.episode, repeat = excluded.repeat, gen = excluded.gen`,
				wanted[p.Channel], start, stop, first(p.Titles), first(p.SubTitles), first(p.Descs), first(p.Categories), season, episode, p.Shown != nil, gen)
			return err
		}}
		late = false
		if err := each(func(c xmlChannel) error {
			if known[c.ID] {
				return nil
			}
			late = true
			return add(c)
		}, func(p xmlProgramme) error {
			if wanted[p.Channel] == 0 || first(p.Titles) == "" {
				return nil
			}
			if t := guideTime(p.Start); t < from || t > to {
				return nil
			}
			return b.add(p)
		}); err != nil {
			return err
		}
		if err := errors.Join(b.flush(), flush()); err != nil {
			return err
		}
		if !late {
			break
		}
		if err := s.match(ctx); err != nil {
			return err
		}
	}
	now := time.Now().UnixMilli()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE livetv_programmes SET stop = coalesce((SELECT min(n.start) FROM livetv_programmes n WHERE n.guide_id = livetv_programmes.guide_id AND n.start > livetv_programmes.start), start + 3600000)
			WHERE stop = 0 AND gen = ?`, []any{gen}},
		// What was on in the past stays, for catch-up. Changed plans go.
		{`DELETE FROM livetv_programmes WHERE guide_id IN (SELECT id FROM livetv_guide_channels WHERE source_id = ?) AND gen <> ? AND (stop > ? OR stop < ?)`,
			[]any{src.id, gen, now, now - guidePast.Milliseconds()}},
		{`DELETE FROM livetv_guide_channels WHERE source_id = ? AND gen <> ?`, []any{src.id, gen}},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.args...); err != nil {
			return err
		}
	}
	return errors.Join(failed...)
}

type batch[T any] struct {
	ctx   context.Context
	db    *sql.DB
	save  func(*sql.Tx, T) error
	items []T
}

func (b *batch[T]) add(v T) error {
	if b.items = append(b.items, v); len(b.items) >= 500 {
		return b.flush()
	}
	return nil
}

func (b *batch[T]) flush() error {
	if len(b.items) == 0 {
		return nil
	}
	err := db.Tx(b.ctx, b.db, func(tx *sql.Tx) error {
		for _, v := range b.items {
			if err := b.save(tx, v); err != nil {
				return err
			}
		}
		return nil
	})
	b.items = b.items[:0]
	return err
}

// wanted lists the guide channels of a source, and the ones somebody can watch.
func (s *service) wanted(ctx context.Context, source int64) (known map[string]bool, wanted map[string]int64, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT x.id, x.ext_id, EXISTS (SELECT 1 FROM livetv_channels c JOIN livetv_groups g ON g.id = c.group_id
		WHERE c.guide_id = x.id AND c.hidden = 0 AND g.hidden = 0) FROM livetv_guide_channels x WHERE x.source_id = ?`, source)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	known, wanted = map[string]bool{}, map[string]int64{}
	for rows.Next() {
		var id int64
		var ext string
		var use bool
		if err := rows.Scan(&id, &ext, &use); err != nil {
			return nil, nil, err
		}
		if known[ext] = true; use {
			wanted[ext] = id
		}
	}
	return known, wanted, rows.Err()
}

var (
	countryRe = regexp.MustCompile(`^\W*([A-Za-z]{2,3})\s*[:|\]]\s*\W*`)
	accents   = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a", "å", "a", "é", "e", "è", "e", "ê", "e", "ë", "e", "í", "i", "ì", "i", "î", "i", "ï", "i",
		"ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o", "ø", "o", "ú", "u", "ù", "u", "û", "u", "ü", "u", "ç", "c", "ñ", "n", "ß", "ss", "ş", "s", "ğ", "g", "ı", "i")
	noise = map[string]bool{"hd": true, "fhd": true, "uhd": true, "sd": true, "4k": true, "8k": true, "hevc": true, "h264": true, "h265": true, "1080p": true, "1080i": true, "720p": true,
		"2160p": true, "raw": true, "backup": true, "vip": true, "50fps": true, "60fps": true, "hq": true, "lq": true, "fullhd": true}
	words = map[string]string{"one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9"}
)

// normal reduces a channel's name to what identifies it, so "UK: BBC One FHD"
// and "BBC 1" are the same. country is in lower case, or "".
func normal(name string) (key, country string) {
	if m := countryRe.FindStringSubmatch(name); m != nil && len(m[0]) < len(name) {
		country, name = strings.ToLower(m[1]), name[len(m[0]):]
	}
	name = accents.Replace(strings.ToLower(name))
	name = strings.ReplaceAll(name, "+", " plus ")
	var b strings.Builder
	for _, w := range strings.FieldsFunc(name, func(r rune) bool {
		// Raised letters such as ᴴᴰ only ever name a quality.
		return unicode.Is(unicode.Lm, r) || !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if noise[w] || strings.Trim(w, "ᴀʙᴄᴅᴇꜰɢʜɪᴊᴋʟᴍɴᴏᴘʀꜱᴛᴜᴠᴡʏᴢ") == "" {
			continue
		}
		if d := words[w]; d != "" {
			w = d
		}
		b.WriteString(w)
	}
	return b.String(), country
}

type guideChannel struct {
	id, source int64
	ext        string
	names      []string
}

// matcher finds the guide channel for a channel.
type matcher struct {
	byID   map[string][]guideChannel
	byName map[string][]guideChannel
}

func newMatcher(list []guideChannel) matcher {
	m := matcher{map[string][]guideChannel{}, map[string][]guideChannel{}}
	for _, g := range list {
		l, _, _ := strings.Cut(strings.ToLower(g.ext), "@") // "BBCOne.uk@SD" is one of its feeds
		m.byID[l] = append(m.byID[l], g)
		keys := map[string]bool{}
		for _, n := range g.names {
			k, _ := normal(n)
			keys[k] = true
		}
		// Ids are often the name and a country, such as "BBCOne.uk".
		if i := strings.LastIndex(l, "."); i > 0 {
			l = l[:i]
		}
		k, _ := normal(l)
		keys[k] = true
		delete(keys, "")
		for k := range keys {
			m.byName[k] = append(m.byName[k], g)
		}
	}
	return m
}

// countrySuffix tells whether a guide id ends in a country, such as ".uk".
func countrySuffix(id string) bool { return len(id) > 3 && id[len(id)-3] == '.' }

// find takes the country of a channel when it is known. Then a guide of the
// same name counts only if it is for that country, as names repeat.
func (m matcher) find(name, known string, ids []string, sources map[int64]bool) int64 {
	key, country := normal(name)
	pick := func(list []guideChannel) int64 {
		best, score := int64(0), -1
		for _, g := range list {
			n := 0
			if sources[g.source] {
				n += 1
			}
			if country != "" && strings.HasSuffix(strings.ToLower(g.ext), "."+country) {
				n += 2
			}
			if n > score {
				best, score = g.id, n
			}
		}
		return best
	}
	for _, id := range ids {
		if g := pick(m.byID[strings.ToLower(id)]); g != 0 && id != "" {
			return g
		}
	}
	if key == "" {
		return 0
	}
	list := m.byName[key]
	if known != "" {
		suffix := "." + strings.ToLower(known)
		list = slices.DeleteFunc(slices.Clone(list), func(g guideChannel) bool {
			ext, _, _ := strings.Cut(strings.ToLower(g.ext), "@")
			// Ids without a country are those of US streaming services.
			if suffix == ".us" && !countrySuffix(ext) {
				return false
			}
			return !strings.HasSuffix(ext, suffix)
		})
	}
	return pick(list)
}

// match connects channels to guides, except those a person has set.
func (s *service) match(ctx context.Context) error {
	s.matchMu.Lock()
	defer s.matchMu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id, source_id, ext_id, names FROM livetv_guide_channels ORDER BY source_id, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var guides []guideChannel
	for rows.Next() {
		var g guideChannel
		var names string
		if err := rows.Scan(&g.id, &g.source, &g.ext, &names); err != nil {
			return err
		}
		g.names = strings.Split(names, "\n")
		guides = append(guides, g)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	m := newMatcher(guides)
	rows, err = s.db.QueryContext(ctx, `SELECT c.id, c.name, c.country, coalesce(c.guide_id, 0), t.source_id, t.name, t.tvg_id FROM livetv_channels c JOIN livetv_streams t ON t.channel_id = c.id
		WHERE c.guide_manual = 0 ORDER BY c.id, t.position`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type change struct{ channel, guide int64 }
	var changes []change
	var id, was int64
	var name, country string
	var ids []string
	sources := map[int64]bool{}
	done := func() {
		if id == 0 {
			return
		}
		if g := m.find(name, country, ids, sources); g != was {
			changes = append(changes, change{id, g})
		}
	}
	for rows.Next() {
		var c, g, src int64
		var cname, cc, sname, tvg string
		if err := rows.Scan(&c, &cname, &cc, &g, &src, &sname, &tvg); err != nil {
			return err
		}
		if c != id {
			done()
			id, was, name, country, ids = c, g, cname, cc, nil
			clear(sources)
		}
		ids = append(ids, tvg)
		sources[src] = true
	}
	done()
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	b := batch[change]{ctx: ctx, db: s.db, save: func(tx *sql.Tx, c change) error {
		_, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET guide_id = nullif(?, 0) WHERE id = ? AND guide_manual = 0`, c.guide, c.channel)
		return err
	}}
	for _, c := range changes {
		if err := b.add(c); err != nil {
			return err
		}
	}
	return b.flush()
}
