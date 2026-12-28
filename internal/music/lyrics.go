package music

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
)

// Lyrics is the text of a song.
type Lyrics struct {
	Lines []Line `json:"lines"`
	Timed bool   `json:"timed"` // the lines have times
	From  string `json:"from"`  // file, tags, online, or "" when there are none
}

type Line struct {
	At   int64  `json:"at"` // milliseconds
	Text string `json:"text"`
}

var (
	stamp   = regexp.MustCompile(`\[(\d{1,3}):(\d{1,2})(?:[.:](\d{1,3}))?\]`)
	wordAt  = regexp.MustCompile(`<\d{1,3}:\d{1,2}(?:[.:]\d{1,3})?>`) // times per word
	aboutIt = regexp.MustCompile(`^\[(?i:ar|ti|al|au|by|re|ve|length|offset|la|#)\s*:[^\]]*\]$`)
	offset  = regexp.MustCompile(`(?im)^\[offset:\s*([+-]?\d+)\s*\]`)
)

// parseLyrics reads LRC, or plain text when there are no times in it.
func parseLyrics(s, from string) Lyrics {
	out := Lyrics{Lines: []Line{}, From: from}
	s = strings.ReplaceAll(strings.ReplaceAll(strings.TrimPrefix(s, "\ufeff"), "\r\n", "\n"), "\r", "\n")
	shift := int64(0)
	if m := offset.FindStringSubmatch(s); m != nil {
		shift, _ = strconv.ParseInt(m[1], 10, 64)
	}
	var plain []Line
	for l := range strings.SplitSeq(s, "\n") {
		l = strings.TrimSpace(l)
		if aboutIt.MatchString(l) {
			continue
		}
		at := 0
		var times []int64
		for { // "[00:10.00][01:10.00]Chorus"
			m := stamp.FindStringSubmatchIndex(l[at:])
			if m == nil || m[0] != 0 {
				break
			}
			part := func(i int) string {
				if m[i] < 0 {
					return ""
				}
				return l[at+m[i] : at+m[i+1]]
			}
			ms := int64(atoi((part(6) + "000")[:3]))
			times = append(times, max(0, int64(atoi(part(2)))*60_000+int64(atoi(part(4)))*1000+ms-shift))
			at += m[1]
		}
		text := strings.TrimSpace(wordAt.ReplaceAllString(l[at:], ""))
		for _, t := range times {
			out.Lines = append(out.Lines, Line{t, text})
		}
		plain = append(plain, Line{0, text})
	}
	if out.Timed = len(out.Lines) > 0; out.Timed {
		slices.SortStableFunc(out.Lines, func(a, b Line) int { return cmp.Compare(a.At, b.At) })
		return out
	}
	for len(plain) > 0 && plain[0].Text == "" {
		plain = plain[1:]
	}
	for len(plain) > 0 && plain[len(plain)-1].Text == "" {
		plain = plain[:len(plain)-1]
	}
	if out.Lines = append(out.Lines, plain...); len(plain) == 0 {
		out.From = ""
	}
	return out
}

// lyrics looks next to the file, inside it, and then online. Lyrics with times
// win over plain ones.
func (s *service) lyrics(ctx context.Context, t library.Item, f library.MediaFile) (Lyrics, error) {
	best := Lyrics{Lines: []Line{}}
	better := func(l Lyrics) bool {
		if len(l.Lines) > 0 && (len(best.Lines) == 0 || l.Timed && !best.Timed) {
			best = l
		}
		return best.Timed
	}
	if raw, err := s.beside(ctx, *f.Location); err != nil {
		return best, offline(err, t.Title)
	} else if better(parseLyrics(raw, "file")) {
		return best, nil
	}
	if in, err := s.tags(ctx, *f.Location); err == nil && better(parseLyrics(in.Lyrics, "tags")) {
		return best, nil
	}
	conf, err := s.settings(ctx)
	if err != nil || !conf.Lyrics {
		return best, err
	}
	synced, plain, err := s.onlineLyrics(ctx, t)
	if err != nil {
		if len(best.Lines) > 0 {
			return best, nil
		}
		return best, err
	}
	if !better(parseLyrics(synced, "online")) {
		better(parseLyrics(plain, "online"))
	}
	return best, nil
}

func (s *service) beside(ctx context.Context, l nodes.Location) (string, error) {
	n, err := s.nodes.Get(l.Node)
	if err != nil {
		return "", err
	}
	dir := path.Dir(l.Rel)
	if dir == "." {
		dir = ""
	}
	names, err := n.ReadDir(ctx, l.Root, dir)
	if err != nil {
		return "", err
	}
	stem := strings.TrimSuffix(path.Base(l.Rel), path.Ext(l.Rel))
	for _, ext := range []string{".lrc", ".txt"} {
		for _, name := range names {
			if !strings.EqualFold(name, stem+ext) {
				continue
			}
			r, _, err := n.Open(ctx, l.Root, path.Join(dir, name))
			if err != nil {
				return "", err
			}
			raw, err := io.ReadAll(io.LimitReader(r, 1<<20))
			return strings.ToValidUTF8(string(raw), "?"), errors.Join(err, r.Close())
		}
	}
	return "", nil
}

func (s *service) onlineLyrics(ctx context.Context, t library.Item) (synced, plain string, err error) {
	var at int64
	err = s.db.QueryRowContext(ctx, `SELECT synced, plain, fetched_at FROM music_lyrics WHERE item_id = ?`, t.ID).Scan(&synced, &plain, &at)
	if err == nil && (synced+plain != "" || at > db.Now()-retry) {
		return synced, plain, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	artist, album := "", ""
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(nullif(json_extract(t.extra, '$.artist'), ''), a.title), b.title FROM items t JOIN items b ON b.id = t.parent_id JOIN items a ON a.id = b.parent_id WHERE t.id = ?`, t.ID).Scan(&artist, &album); err != nil {
		return "", "", err
	}
	if artist == unknownArtist {
		return "", "", nil
	}
	q := url.Values{"artist_name": {artist}, "track_name": {t.Title}, "duration": {strconv.FormatInt((t.DurationMs+500)/1000, 10)}}
	if album != looseAlbum {
		q.Set("album_name", album)
	}
	var out struct {
		Synced string `json:"syncedLyrics"`
		Plain  string `json:"plainLyrics"`
	}
	err = fetch.JSON(ctx, s.http, "GET", online.lyrics+"/get?"+q.Encode(), nil, &out)
	if err != nil && fetch.Status(err) != http.StatusNotFound {
		return "", "", fmt.Errorf("LRCLIB: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO music_lyrics (item_id, synced, plain, fetched_at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET synced = excluded.synced, plain = excluded.plain, fetched_at = excluded.fetched_at`, t.ID, out.Synced, out.Plain, db.Now())
	return out.Synced, out.Plain, err
}
