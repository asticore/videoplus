package livetv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
)

const (
	// A list this long starts with every group hidden, so people choose first.
	largeList = 1000
	// Channels that a source stops listing are kept this long, because lists
	// sometimes come back incomplete.
	keepMissing = 7 * 24 * time.Hour
	maxUpload   = 200 << 20
)

// Source is a list of channels, a tuner or a guide. Logins are never sent back.
type Source struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"` // m3u, file, xtream, hdhomerun or xmltv
	Server     string    `json:"server"`
	Username   string    `json:"username"`
	UserAgent  string    `json:"userAgent"`
	GuideURL   bool      `json:"guideUrl"` // has its own guide address
	MaxStreams int       `json:"maxStreams"`
	FoundMax   int       `json:"foundMax"` // limit told by the source, 0 when unknown
	InUse      int       `json:"inUse"`
	ExpiresAt  int64     `json:"expiresAt"`
	Channels   int       `json:"channels"`
	Dead       int       `json:"dead"` // addresses that failed at least twice in a row
	Skipped    int       `json:"skipped"`
	PickGroups bool      `json:"pickGroups"` // large, so its groups start hidden
	CheckedAt  int64     `json:"checkedAt"`
	Error      string    `json:"error"`
	GuideAt    int64     `json:"guideAt"`
	GuideError string    `json:"guideError"`
	Checking   *Checking `json:"checking"`
}

// SourceInput adds or changes a source. When changing one, an address or
// password that is left empty stays as it is.
type SourceInput struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	URL        string `json:"url"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	UserAgent  string `json:"userAgent"`
	GuideURL   string `json:"guideUrl"`
	NoGuideURL bool   `json:"noGuideUrl"` // removes the guide address
	MaxStreams int    `json:"maxStreams"`
}

type source struct {
	id                                    int64
	name, kind, url, username, password   string
	agent, guideURL, guideFound, timeZone string
	maxStreams, foundMax                  int
	expires                               int64
	skipped                               int
	pick                                  bool
	gen, checkedAt                        int64
}

// limit is how many streams may run at once, 0 for no limit.
func (s source) limit() int {
	if s.maxStreams > 0 {
		return s.maxStreams
	}
	return s.foundMax
}

func (s source) guides() []string {
	if s.kind == "xmltv" {
		return []string{s.url}
	}
	list := s.guideFound
	if s.guideURL != "" {
		list = s.guideURL
	}
	var out []string
	for _, g := range strings.Split(list, ",") {
		if g = strings.TrimSpace(g); strings.HasPrefix(g, "http://") || strings.HasPrefix(g, "https://") {
			out = append(out, g)
		}
	}
	return out
}

func (s *service) source(ctx context.Context, id int64) (source, error) {
	x := source{id: id}
	err := s.db.QueryRowContext(ctx, `SELECT name, kind, url, username, password, user_agent, guide_url, guide_found, time_zone, max_streams, found_max, expires_at, pick_groups, gen, checked_at
		FROM livetv_sources WHERE id = ?`, id).Scan(&x.name, &x.kind, &x.url, &x.username, &x.password, &x.agent, &x.guideURL, &x.guideFound, &x.timeZone, &x.maxStreams, &x.foundMax, &x.expires, &x.pick, &x.gen, &x.checkedAt)
	return x, err
}

func (s *service) handleSources(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, kind, url, username, user_agent, guide_url <> '', max_streams, found_max, expires_at, skipped, pick_groups, checked_at, last_error, guide_at, guide_error,
		(SELECT count(DISTINCT t.channel_id) FROM livetv_streams t WHERE t.source_id = s.id AND t.missing_at = 0),
		(SELECT count(*) FROM livetv_streams t WHERE t.source_id = s.id AND t.missing_at = 0 AND t.fails >= 2)
		FROM livetv_sources s ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Source{}
	for rows.Next() {
		var x Source
		var address string
		if err := rows.Scan(&x.ID, &x.Name, &x.Kind, &address, &x.Username, &x.UserAgent, &x.GuideURL, &x.MaxStreams, &x.FoundMax, &x.ExpiresAt, &x.Skipped, &x.PickGroups,
			&x.CheckedAt, &x.Error, &x.GuideAt, &x.GuideError, &x.Channels, &x.Dead); err != nil {
			return err
		}
		if x.Server = shown(address); address == catalogMark {
			x.Server = "iptv-org.github.io"
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	for i := range out {
		out[i].InUse = s.inUse(out[i].ID)
		if c := s.checking[out[i].ID]; c != nil {
			copied := *c
			out[i].Checking = &copied
		}
	}
	s.mu.Unlock()
	return httpx.JSON(w, out)
}

// tidy checks the input. old is empty for a new source.
func (in *SourceInput) tidy(old source) error {
	in.Name, in.URL, in.Username, in.GuideURL = strings.TrimSpace(in.Name), strings.TrimSpace(in.URL), strings.TrimSpace(in.Username), strings.TrimSpace(in.GuideURL)
	in.UserAgent = strings.TrimSpace(clean(in.UserAgent))
	if in.MaxStreams < 0 || in.MaxStreams > 1000 {
		return httpx.BadRequest("The connection limit must be between 0 and 1000.")
	}
	web := func(address, what string) error {
		u, err := url.Parse(address)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return httpx.BadRequest("Enter the web address of %s. It starts with http:// or https://.", what)
		}
		return nil
	}
	if in.GuideURL != "" {
		if err := web(in.GuideURL, "the TV guide"); err != nil {
			return err
		}
	}
	added := old.id == 0
	if !added {
		in.Kind = old.kind
	}
	switch in.Kind {
	case "m3u":
		if added || in.URL != "" {
			if err := web(in.URL, "the channel list"); err != nil {
				return err
			}
		}
	case "xmltv":
		if added || in.URL != "" {
			if err := web(in.URL, "the TV guide"); err != nil {
				return err
			}
		}
	case "xtream":
		if added || in.URL != "" {
			base, err := xtreamBase(in.URL)
			if err != nil {
				return httpx.BadRequest("Please %v.", err)
			}
			in.URL = base
		}
		if in.Username == "" || (added && in.Password == "") {
			return httpx.BadRequest("Enter the user name and password from your provider.")
		}
	case "hdhomerun":
		if added || in.URL != "" {
			base, err := xtreamBase(strings.TrimSuffix(in.URL, "/discover.json"))
			if err != nil {
				return httpx.BadRequest("Enter the tuner's address, such as 192.168.1.20.")
			}
			in.URL = base
		}
	case "file":
		in.URL = ""
	default:
		return httpx.BadRequest("Choose what kind of source this is.")
	}
	if in.Name == "" {
		if u, err := url.Parse(in.URL); err == nil && u.Hostname() != "" {
			in.Name = u.Hostname()
		} else if in.Name = old.name; added {
			in.Name = map[string]string{"file": "Channel list"}[in.Kind]
		}
	}
	return nil
}

func (s *service) handleAddSource(w http.ResponseWriter, r *http.Request) error {
	var in SourceInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if err := in.tidy(source{}); err != nil {
		return err
	}
	var id int64
	err := s.db.QueryRowContext(r.Context(), `INSERT INTO livetv_sources (name, kind, url, username, password, user_agent, guide_url, max_streams, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		in.Name, in.Kind, in.URL, in.Username, in.Password, in.UserAgent, in.GuideURL, in.MaxStreams, db.Now()).Scan(&id)
	if err != nil {
		return err
	}
	if in.Kind != "file" { // a file is read once it has been uploaded
		if err := s.queueRefresh(r.Context(), id); err != nil {
			return err
		}
	}
	return httpx.Created(w, Source{ID: id, Name: in.Name, Kind: in.Kind, Server: shown(in.URL)})
}

func (s *service) handleSource(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in SourceInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	old, err := s.source(ctx, id)
	if err != nil {
		return err
	}
	if err := in.tidy(old); err != nil {
		return err
	}
	if in.URL != "" && shown(in.URL) != shown(old.url) && old.password != "" && in.Password == "" {
		// Otherwise a new address would be sent the old password.
		return httpx.BadRequest("Enter the password again, because the address changed.")
	}
	keep := func(v, was string) string {
		if v == "" {
			return was
		}
		return v
	}
	guide := keep(in.GuideURL, old.guideURL)
	if in.NoGuideURL {
		guide = ""
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE livetv_sources SET name = ?, url = ?, username = ?, password = ?, user_agent = ?, guide_url = ?, max_streams = ? WHERE id = ?`,
		in.Name, keep(in.URL, old.url), in.Username, keep(in.Password, old.password), in.UserAgent, guide, in.MaxStreams, id); err != nil {
		return err
	}
	if err := s.queueRefresh(ctx, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) uploaded(id int64) string {
	return filepath.Join(s.data, fmt.Sprintf("source-%d.m3u", id))
}

func (s *service) handleUpload(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	src, err := s.source(r.Context(), id)
	if err != nil {
		return err
	}
	if src.kind != "file" {
		return httpx.BadRequest("This source does not use a file.")
	}
	if err := os.MkdirAll(s.data, 0o750); err != nil {
		return err
	}
	body, err := unpack(http.MaxBytesReader(w, r.Body, maxUpload))
	if err != nil {
		return httpx.BadRequest("That file could not be read.")
	}
	if err := save(body, s.uploaded(id)); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return httpx.BadRequest("That file is too large.")
		}
		return err
	}
	if err := s.queueRefresh(r.Context(), id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleRemoveSource(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx := r.Context()
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM livetv_sources WHERE id = ?`, id); err != nil {
			return err
		}
		return dropEmpty(ctx, tx)
	}); err != nil {
		return err
	}
	if err := os.Remove(s.uploaded(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Warn("could not delete an uploaded channel list", "error", err)
	}
	s.dropGuides(id, 0)
	s.changed("channels")
	return httpx.NoContent(w)
}

// dropEmpty removes channels that no source has any more, and their groups.
func dropEmpty(ctx context.Context, tx *sql.Tx) error {
	for _, q := range []string{
		`DELETE FROM livetv_channels WHERE NOT EXISTS (SELECT 1 FROM livetv_streams t WHERE t.channel_id = livetv_channels.id)`,
		`DELETE FROM livetv_groups WHERE NOT EXISTS (SELECT 1 FROM livetv_channels c WHERE c.group_id = livetv_groups.id)`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) handleRefresh(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.source(r.Context(), id); err != nil {
		return err
	}
	if err := s.queueRefresh(r.Context(), id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleTuners(w http.ResponseWriter, r *http.Request) error {
	list, err := s.findTuners(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, list)
}

type sourceJob struct {
	Source int64 `json:"source"`
	// Cached reads the guide that was downloaded last time.
	Cached bool `json:"cached"`
}

func (s *service) queueRefresh(ctx context.Context, id int64) error {
	return s.jobs.Add(ctx, "livetv.refresh", fmt.Sprint(id), sourceJob{Source: id})
}

// queueDue keeps lists and guides fresh, when that is switched on or a series is
// being recorded.
func (s *service) queueDue(ctx context.Context) {
	set, err := s.settings(ctx)
	if err != nil {
		return
	}
	var rules bool
	if !set.AutoUpdate && (s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM livetv_rules)`).Scan(&rules) != nil || !rules) {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM livetv_sources WHERE max(checked_at, created_at) < ? - CASE WHEN last_error = '' AND guide_error = '' THEN ? ELSE ? END`,
		db.Now(), refreshEvery.Milliseconds(), retryEvery.Milliseconds())
	if err != nil {
		return
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if err := s.queueRefresh(ctx, id); err != nil && ctx.Err() == nil {
			s.log.Error("could not queue a channel list", "error", err)
		}
	}
}

func (s *service) refreshJob(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var j sourceJob
	if err := json.Unmarshal(raw, &j); err != nil {
		return err
	}
	src, err := s.source(ctx, j.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // removed while waiting
	}
	if err != nil {
		return err
	}
	report(0, src.name)
	if src.kind != "xmltv" {
		err = s.importChannels(ctx, &src, func(n int) { report(0.1, fmt.Sprintf("%s: %d channels", src.name, n)) })
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := ""
		if err != nil {
			err = errors.New(redact(err.Error()))
			msg = err.Error()
		}
		if _, dbErr := s.db.ExecContext(ctx, `UPDATE livetv_sources SET checked_at = ?, last_error = ?, found_max = ?, guide_found = ?, time_zone = ?, expires_at = ?, skipped = ?, pick_groups = ? WHERE id = ?`,
			db.Now(), msg, src.foundMax, src.guideFound, src.timeZone, src.expires, src.skipped, src.pick, src.id); dbErr != nil {
			return dbErr
		}
		s.changed("channels")
		if err != nil {
			return err
		}
	} else if _, err := s.db.ExecContext(ctx, `UPDATE livetv_sources SET checked_at = ? WHERE id = ?`, db.Now(), src.id); err != nil {
		return err
	}
	report(0.5, src.name+": TV guide")
	if len(src.guides()) == 0 {
		return s.match(ctx) // other guides may list the new channels
	}
	return s.updateGuide(ctx, src, false)
}

var (
	adultRe  = regexp.MustCompile(`(?i)\b(xxx|adults?|porn|18\+|for adults)`)
	loginRe  = regexp.MustCompile(`\{(username|password)\}`)
	errLogin = errors.New("this shared list needs your own login. Edit the source and enter your user name and password")
)

func (s *service) importChannels(ctx context.Context, src *source, report func(int)) error {
	im, err := s.newImporter(ctx, *src)
	if err != nil {
		return err
	}
	src.skipped = 0
	switch src.kind {
	case "xtream":
		err = s.readXtream(ctx, src, im.add)
	case "hdhomerun":
		err = s.readHDHomeRun(ctx, src, im.add)
	default:
		if src.url == catalogMark {
			err = s.readCatalog(ctx, src, im.add)
			break
		}
		var r io.ReadCloser
		if src.kind == "file" {
			if r, err = os.Open(s.uploaded(src.id)); errors.Is(err, os.ErrNotExist) {
				return errors.New("choose the list file again")
			}
		} else {
			r, err = s.download(ctx, src.url, src.agent)
		}
		if err != nil {
			return err
		}
		defer r.Close()
		login := strings.NewReplacer("{username}", url.PathEscape(src.username), "{password}", url.PathEscape(src.password))
		var guide string
		guide, src.skipped, err = readM3U(r, func(e entry) error {
			if loginRe.MatchString(e.URL) || loginRe.MatchString(e.CatchupSource) {
				if src.username == "" || src.password == "" {
					return errLogin
				}
				e.URL, e.CatchupSource = login.Replace(e.URL), login.Replace(e.CatchupSource)
			}
			return im.add(e)
		})
		src.guideFound = guide
	}
	if err == nil {
		err = im.flush()
	}
	if err != nil {
		return err
	}
	report(im.total)
	if im.total == 0 {
		if src.skipped > 0 {
			return errors.New("it lists no live channels that can be played, only movies, shows or protected channels")
		}
		return errors.New("no channels were found in it")
	}
	if err := im.finish(); err != nil {
		return err
	}
	src.pick = im.src.pick
	return nil
}

// importer saves channels in batches, so a long list needs little memory and
// does not lock the database for long.
type importer struct {
	s         *service
	ctx       context.Context
	src       source
	gen       int64
	batch     []entry
	total     int
	groups    map[string]int64
	newGroups []int64
	number    int // last number given to a channel that had none
	position  float64
}

func (s *service) newImporter(ctx context.Context, src source) (*importer, error) {
	im := &importer{s: s, ctx: ctx, src: src, gen: src.gen + 1, groups: map[string]int64{}}
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(CAST(number AS INTEGER)), 0), coalesce(max(position), 0) FROM livetv_channels`).Scan(&im.number, &im.position); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT name, group_id FROM livetv_group_names`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var id int64
		if err := rows.Scan(&name, &id); err != nil {
			return nil, err
		}
		im.groups[name] = id
	}
	return im, rows.Err()
}

func (im *importer) add(e entry) error {
	if e.Name == "" {
		e.Name = "Channel " + e.Number
	}
	if e.Group == "" {
		e.Group = "Other channels"
	}
	im.batch = append(im.batch, e)
	if len(im.batch) >= 500 {
		return im.flush()
	}
	return nil
}

func (im *importer) group(tx *sql.Tx, name string) (int64, error) {
	if id := im.groups[name]; id != 0 {
		return id, nil
	}
	var id int64
	if err := tx.QueryRowContext(im.ctx, `INSERT INTO livetv_groups (name, position, hidden) VALUES (?, (SELECT coalesce(max(position), 0) + 1 FROM livetv_groups), ?) RETURNING id`,
		name, im.src.pick || adultRe.MatchString(name)).Scan(&id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(im.ctx, `INSERT INTO livetv_group_names (name, group_id) VALUES (?, ?)`, name, id); err != nil {
		return 0, err
	}
	im.groups[name] = id
	im.newGroups = append(im.newGroups, id)
	return id, nil
}

func (im *importer) flush() error {
	if len(im.batch) == 0 {
		return nil
	}
	err := db.Tx(im.ctx, im.s.db, func(tx *sql.Tx) error {
		for _, e := range im.batch {
			if err := im.save(tx, e); err != nil {
				return err
			}
		}
		return nil
	})
	im.total += len(im.batch)
	im.batch = im.batch[:0]
	return err
}

func (im *importer) save(tx *sql.Tx, e entry) error {
	ctx := im.ctx
	var stream, channel int64
	var name, logo, grp, number string
	err := tx.QueryRowContext(ctx, `SELECT id, channel_id, name, logo, grp, number FROM livetv_streams WHERE source_id = ? AND key = ?`, im.src.id, e.Key).
		Scan(&stream, &channel, &name, &logo, &grp, &number)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if stream == 0 && e.Join {
		err := tx.QueryRowContext(ctx, `SELECT channel_id FROM livetv_streams WHERE source_id = ? AND tvg_id = ? ORDER BY id LIMIT 1`, im.src.id, e.TvgID).Scan(&channel)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if stream == 0 && channel == 0 {
		group, err := im.group(tx, e.Group)
		if err != nil {
			return err
		}
		n := e.Number
		if n == "" || n == "0" {
			im.number++
			n = fmt.Sprint(im.number)
		}
		im.position++
		if err := tx.QueryRowContext(ctx, `INSERT INTO livetv_channels (group_id, name, number, logo, position, country, languages) VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`, group, e.Name, n, e.Logo, im.position, e.Country, e.Languages).Scan(&channel); err != nil {
			return err
		}
	}
	if stream == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO livetv_streams (source_id, channel_id, key, name, url, grp, logo, number, tvg_id, user_agent, referrer, catchup, catchup_source, catchup_days, gen)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, im.src.id, channel, e.Key, e.Name, e.URL, e.Group, e.Logo, e.Number, e.TvgID, e.UserAgent, e.Referrer, e.Catchup, e.CatchupSource, e.CatchupDays, im.gen)
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE livetv_streams SET name = ?, url = ?, grp = ?, logo = ?, number = ?, tvg_id = ?, user_agent = ?, referrer = ?, catchup = ?, catchup_source = ?, catchup_days = ?, gen = ?, missing_at = 0 WHERE id = ?`,
		e.Name, e.URL, e.Group, e.Logo, e.Number, e.TvgID, e.UserAgent, e.Referrer, e.Catchup, e.CatchupSource, e.CatchupDays, im.gen, stream); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET country = ?, languages = ? WHERE id = ? AND ? <> ''`, e.Country, e.Languages, channel, e.Country); err != nil {
		return err
	}
	// Follow the source's changes, except where a person chose something else.
	for _, c := range []struct{ column, was, now string }{{"name", name, e.Name}, {"logo", logo, e.Logo}, {"number", number, e.Number}} {
		if c.was != c.now && c.now != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET `+c.column+` = ? WHERE id = ? AND `+c.column+` = ?`, c.now, channel, c.was); err != nil {
				return err
			}
		}
	}
	if grp != e.Group {
		group, err := im.group(tx, e.Group)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE livetv_channels SET group_id = ? WHERE id = ? AND group_id = ?`, group, channel, im.groups[grp]); err != nil {
			return err
		}
	}
	return nil
}

func (im *importer) finish() error {
	return db.Tx(im.ctx, im.s.db, func(tx *sql.Tx) error {
		now := db.Now()
		// The first import decides whether the list is a large one.
		if im.src.gen == 0 && im.total > largeList && im.src.url != catalogMark {
			im.src.pick = true
			for _, id := range im.newGroups {
				if _, err := tx.ExecContext(im.ctx, `UPDATE livetv_groups SET hidden = 1 WHERE id = ?`, id); err != nil {
					return err
				}
			}
		}
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`UPDATE livetv_sources SET gen = ? WHERE id = ?`, []any{im.gen, im.src.id}},
			{`UPDATE livetv_streams SET missing_at = ? WHERE source_id = ? AND gen <> ? AND missing_at = 0`, []any{now, im.src.id, im.gen}},
			{`DELETE FROM livetv_streams WHERE source_id = ? AND missing_at BETWEEN 1 AND ?`, []any{im.src.id, now - keepMissing.Milliseconds()}},
		} {
			if _, err := tx.ExecContext(im.ctx, q.sql, q.args...); err != nil {
				return err
			}
		}
		return dropEmpty(im.ctx, tx)
	})
}
