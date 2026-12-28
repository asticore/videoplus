package livetv

import (
	"bufio"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// Link gives a list of channels to another app or person. Whoever has the
// address can use it, until the link is removed.
type Link struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Token string `json:"token"`
	// Mode is relay, where this server sends the video, or addresses, where the
	// other side fetches it from the provider itself.
	Mode       string  `json:"mode"`
	Logins     bool    `json:"logins"`     // includes private logins in the addresses
	Everything bool    `json:"everything"` // all visible channels
	Groups     []int64 `json:"groups"`
	Channels   []int64 `json:"channels"`
	MaxStreams int     `json:"maxStreams"` // 0 is no limit of its own
	Count      int     `json:"count"`      // channels in it
	InUse      int     `json:"inUse"`
	// Channels that are left out of a list of addresses.
	Private int `json:"private"` // their address holds a secret that is not a login
	Local   int `json:"local"`   // they only work on your own network
	// NeedsLogin means people have to enter their own login for the provider.
	NeedsLogin bool `json:"needsLogin"`
}

// Links are all links, and where others can reach this server.
type Links struct {
	PublicURL string `json:"publicUrl"` // "" when no domain is set up
	Links     []Link `json:"links"`
}

// LinkInput makes or changes a link.
type LinkInput struct {
	Name       string  `json:"name"`
	Mode       string  `json:"mode"`
	Logins     bool    `json:"logins"`
	Everything bool    `json:"everything"`
	Groups     []int64 `json:"groups"`
	Channels   []int64 `json:"channels"`
	MaxStreams int     `json:"maxStreams"`
}

func (s *service) shareRoutes() []httpx.Route {
	const out = "/api/livetv/out/{token}/"
	return []httpx.Route{
		{Method: "GET", Path: "/api/livetv/links", Access: httpx.Admin, Summary: "Shared channel lists", Resp: Links{}, Handle: s.handleLinks},
		{Method: "POST", Path: "/api/livetv/links", Access: httpx.Admin, Summary: "Share a channel list", Req: LinkInput{}, Resp: Link{}, Handle: s.handleAddLink},
		{Method: "PUT", Path: "/api/livetv/links/{id}", Access: httpx.Admin, Summary: "Change a shared list. Its address stays the same", Req: LinkInput{}, Resp: Link{}, Handle: s.handleLink},
		{Method: "DELETE", Path: "/api/livetv/links/{id}", Access: httpx.Admin, Summary: "Stop sharing a list", Handle: s.handleRemoveLink},

		{Method: "GET", Path: out + "playlist.m3u", Summary: "A shared list in M3U format", Handle: s.handlePlaylist},
		{Method: "GET", Path: out + "guide.xml", Summary: "The TV guide of a shared list in XMLTV format", Handle: s.handleXMLTV},
		{Method: "GET", Path: out + "logo/{id}", Summary: "The logo of a channel in a shared list", Handle: s.handleSharedLogo},
		{Method: "GET", Path: out + "stream/{id}", Summary: "A channel of a shared list as MPEG-TS", Handle: s.handleRelay},
		{Method: "GET", Path: out + "discover.json", Summary: "HDHomeRun emulation: the device", Resp: hdhrOut{}, Handle: s.handleDiscover},
		{Method: "GET", Path: out + "device.xml", Summary: "HDHomeRun emulation: the device as UPnP describes it", Handle: s.handleDeviceXML},
		{Method: "GET", Path: out + "lineup.json", Summary: "HDHomeRun emulation: the channels", Resp: []hdhrChannel{}, Handle: s.handleLineup},
		{Method: "GET", Path: out + "lineup_status.json", Summary: "HDHomeRun emulation: the state of the channel scan", Resp: hdhrStatus{}, Handle: s.handleLineupStatus},
		{Method: "POST", Path: out + "lineup.post", Summary: "HDHomeRun emulation: a request to scan, which is not needed", Handle: func(w http.ResponseWriter, r *http.Request) error {
			_, err := s.link(r)
			return err
		}},
	}
}

const linkColumns = `id, name, token, mode, logins, everything, max_streams`

func (l *Link) fields() []any {
	return []any{&l.ID, &l.Name, &l.Token, &l.Mode, &l.Logins, &l.Everything, &l.MaxStreams}
}

// link finds the link behind an address.
func (s *service) link(r *http.Request) (Link, error) {
	var l Link
	err := s.db.QueryRowContext(r.Context(), `SELECT `+linkColumns+` FROM livetv_links WHERE token = ?`, r.PathValue("token")).Scan(l.fields()...)
	if errors.Is(err, sql.ErrNoRows) {
		return l, httpx.NotFound("This list is no longer shared.")
	}
	return l, err
}

// relayed is link for the parts that send video from this server.
func (s *service) relayed(r *http.Request) (Link, error) {
	l, err := s.link(r)
	if err == nil && l.Mode != "relay" {
		err = httpx.NotFound("This list does not send video from this server.")
	}
	return l, err
}

// within limits a query to the channels of a link. Hidden ones are never shared.
func (l Link) within() (string, []any) {
	const shown = `c.hidden = 0 AND g.hidden = 0 AND EXISTS (SELECT 1 FROM livetv_streams v WHERE v.channel_id = c.id AND v.missing_at = 0)`
	if l.Everything {
		return shown, nil
	}
	return shown + ` AND (c.group_id IN (SELECT group_id FROM livetv_link_groups WHERE link_id = ?) OR c.id IN (SELECT channel_id FROM livetv_link_channels WHERE link_id = ?))`, []any{l.ID, l.ID}
}

func (s *service) handleLinks(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var out Links
	var err error
	if out.PublicURL, err = settings.Get(ctx, s.db, settings.PublicURL, ""); err != nil {
		return err
	}
	if out.Links, err = s.links(ctx, `1`); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) ids(ctx context.Context, q string, arg any) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, q, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *service) links(ctx context.Context, where string, args ...any) ([]Link, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+linkColumns+` FROM livetv_links WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Link{}
	for rows.Next() {
		var l Link
		if err := rows.Scan(l.fields()...); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range out {
		l := &out[i]
		if l.Groups, err = s.ids(ctx, `SELECT group_id FROM livetv_link_groups WHERE link_id = ? ORDER BY 1`, l.ID); err != nil {
			return nil, err
		}
		if l.Channels, err = s.ids(ctx, `SELECT channel_id FROM livetv_link_channels WHERE link_id = ? ORDER BY 1`, l.ID); err != nil {
			return nil, err
		}
		s.mu.Lock()
		l.InUse = s.relays[l.ID]
		s.mu.Unlock()
		if err := s.shared(ctx, l, func(sharedChannel) error { l.Count++; return nil }); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *service) saveLink(w http.ResponseWriter, r *http.Request, id int64) (Link, error) {
	var in LinkInput
	if err := httpx.Body(w, r, &in); err != nil {
		return Link{}, err
	}
	if in.Name = strings.TrimSpace(clean(in.Name)); in.Name == "" {
		return Link{}, httpx.BadRequest("Give the list a name.")
	}
	if in.Mode != "relay" && in.Mode != "addresses" {
		return Link{}, httpx.BadRequest("Choose how to share the list.")
	}
	if in.Mode == "relay" {
		in.Logins = false // its addresses never contain one
	}
	if in.MaxStreams < 0 || in.MaxStreams > 1000 {
		return Link{}, httpx.BadRequest("The limit must be between 0 and 1000.")
	}
	if !in.Everything && len(in.Groups)+len(in.Channels) == 0 {
		return Link{}, httpx.BadRequest("Choose at least one group or channel.")
	}
	ctx := r.Context()
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if id == 0 {
			if err := tx.QueryRowContext(ctx, `INSERT INTO livetv_links (name, token, mode, logins, everything, max_streams, created_at) VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`,
				in.Name, strings.ToLower(rand.Text()), in.Mode, in.Logins, in.Everything, in.MaxStreams, db.Now()).Scan(&id); err != nil {
				return err
			}
		} else if err := tx.QueryRowContext(ctx, `UPDATE livetv_links SET name = ?, mode = ?, logins = ?, everything = ?, max_streams = ? WHERE id = ? RETURNING id`,
			in.Name, in.Mode, in.Logins, in.Everything, in.MaxStreams, id).Scan(&id); err != nil {
			return err
		}
		for _, x := range []struct {
			table, column, from string
			ids                 []int64
		}{{"livetv_link_groups", "group_id", "livetv_groups", in.Groups}, {"livetv_link_channels", "channel_id", "livetv_channels", in.Channels}} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+x.table+` WHERE link_id = ?`, id); err != nil {
				return err
			}
			for _, v := range x.ids {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO `+x.table+` (link_id, `+x.column+`) SELECT ?, id FROM `+x.from+` WHERE id = ?`, id, v); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return Link{}, err
	}
	list, err := s.links(ctx, `id = ?`, id)
	if err != nil || len(list) == 0 {
		return Link{}, errors.Join(err, sql.ErrNoRows)
	}
	return list[0], nil
}

func (s *service) handleAddLink(w http.ResponseWriter, r *http.Request) error {
	l, err := s.saveLink(w, r, 0)
	if err != nil {
		return err
	}
	return httpx.Created(w, l)
}

func (s *service) handleLink(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	l, err := s.saveLink(w, r, id)
	if err != nil {
		return err
	}
	return httpx.JSON(w, l)
}

func (s *service) handleRemoveLink(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM livetv_links WHERE id = ?`, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// sharedChannel is a channel as others get it.
type sharedChannel struct {
	id                        int64
	name, number, group, logo string
	guide                     int64
	url, agent, referrer      string // only for lists of addresses
	catchup, catchupSrc       string
	catchupDays               int
}

// shared calls each for every channel of a link, and counts what is left out.
func (s *service) shared(ctx context.Context, l *Link, each func(sharedChannel) error) error {
	where, args := l.within()
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.name, c.number, g.name, c.logo, coalesce(c.guide_id, 0), t.url, t.user_agent, t.referrer, t.catchup, t.catchup_source, t.catchup_days, x.kind, x.url, x.username, x.password
		FROM `+channelTables+` JOIN livetv_streams t ON t.channel_id = c.id AND t.missing_at = 0 JOIN livetv_sources x ON x.id = t.source_id
		WHERE `+where+channelOrder+`, t.fails >= 2, t.position, t.id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var last, done int64
	why := ""
	leave := func() {
		if last != done {
			switch why {
			case "private":
				l.Private++
			case "local":
				l.Local++
			}
		}
	}
	for rows.Next() {
		var c sharedChannel
		var src source
		if err := rows.Scan(&c.id, &c.name, &c.number, &c.group, &c.logo, &c.guide, &c.url, &c.agent, &c.referrer, &c.catchup, &c.catchupSrc, &c.catchupDays, &src.kind, &src.url, &src.username, &src.password); err != nil {
			return err
		}
		if c.id != last {
			leave()
			last, why = c.id, ""
		}
		if c.id == done {
			continue // a better address of this channel was used already
		}
		if l.Mode == "addresses" {
			var bad string
			if c.url, bad = publicAddress(c.url, src, l.Logins); bad != "" {
				why = bad
				continue
			}
			if c.catchupSrc != "" {
				if strings.Contains(c.catchupSrc, "://") {
					if c.catchupSrc, bad = publicAddress(c.catchupSrc, src, l.Logins); bad != "" {
						c.catchup = ""
					}
				} else if !l.Logins && secretQuery(strings.TrimLeft(c.catchupSrc, "?&")) {
					c.catchup = ""
				}
			}
			if !l.Logins && loginRe.MatchString(c.url+c.catchupSrc) {
				l.NeedsLogin = true
			}
			if !l.Logins && c.logo != "" {
				if _, bad := publicAddress(c.logo, src, false); bad != "" || strings.Contains(c.logo, src.username) && src.username != "" {
					c.logo = ""
				}
			}
		}
		done = c.id
		if err := each(c); err != nil {
			return err
		}
	}
	leave()
	return rows.Err()
}

var secretNames = map[string]bool{"token": true, "auth": true, "key": true, "apikey": true, "api_key": true, "access_token": true, "sig": true, "signature": true, "hash": true, "hdnts": true,
	"hdnea": true, "mac": true, "session": true, "sid": true, "secret": true, "deviceauth": true, "play_token": true, "wmsauthsign": true, "st": true, "md5": true, "jwt": true, "code": true, "uid": true, "user_id": true}

var userNames = map[string]bool{"username": true, "user": true, "login": true, "u": true}
var passNames = map[string]bool{"password": true, "pass": true, "pwd": true, "p": true}

// random reports whether a part of an address looks like a secret rather than a
// name: long, and letters mixed with digits.
func random(v string) bool {
	letters, digits, run := false, false, 0
	for _, r := range v {
		switch {
		case unicode.IsDigit(r):
			digits = true
		case unicode.IsLetter(r):
			letters = true
		default:
			letters, digits, run = false, false, 0
			continue
		}
		if run++; run >= 20 && letters && digits {
			return true
		}
	}
	return false
}

func secretQuery(raw string) bool {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return true
	}
	for k, vs := range q {
		k = strings.ToLower(k)
		if secretNames[k] || userNames[k] || passNames[k] || slices.ContainsFunc(vs, random) {
			return true
		}
	}
	return false
}

// publicAddress removes the private login from an address, so each person can
// put in their own. An address with any other secret, or one that only works on
// this network, is not shared: bad then says private or local.
func publicAddress(raw string, src source, logins bool) (out, bad string) {
	// Catch-up templates contain braces, which url.Parse accepts in these places.
	u, err := url.Parse(raw)
	if err != nil {
		return "", "private"
	}
	if a, err := netip.ParseAddr(u.Hostname()); src.kind == "hdhomerun" || err == nil && home(a) || !strings.Contains(u.Hostname(), ".") && err != nil || strings.HasSuffix(u.Hostname(), ".local") {
		return "", "local"
	}
	if logins {
		return raw, ""
	}
	names, passwords := []string{src.username}, []string{src.password}
	if s, err := url.Parse(src.url); err == nil {
		if s.User != nil {
			p, _ := s.User.Password()
			names, passwords = append(names, s.User.Username()), append(passwords, p)
		}
		for k, vs := range s.Query() {
			if k = strings.ToLower(k); userNames[k] {
				names = append(names, vs...)
			} else if passNames[k] {
				passwords = append(passwords, vs...)
			}
		}
	}
	path := u.EscapedPath()
	if m := idURLRe.FindStringSubmatch(u.Path); m != nil {
		// The usual /live/NAME/PASSWORD/123.ts of Xtream servers.
		parts := strings.Split(path, "/")
		n := len(parts)
		parts[n-3], parts[n-2] = "{username}", "{password}"
		path = strings.Join(parts, "/")
	} else {
		parts := strings.Split(path, "/")
		for i, p := range parts {
			v, err := url.PathUnescape(p)
			switch {
			case err != nil:
				return "", "private"
			case v == "":
			case slices.Contains(names, v):
				parts[i] = "{username}"
			case slices.Contains(passwords, v):
				parts[i] = "{password}"
			case random(v):
				return "", "private"
			}
		}
		path = strings.Join(parts, "/")
	}
	login := ""
	if u.User != nil {
		login = "{username}:{password}@"
	}
	query := ""
	if u.RawQuery != "" {
		var keep []string
		for _, kv := range strings.Split(u.RawQuery, "&") {
			k, v, _ := strings.Cut(kv, "=")
			value, err := url.QueryUnescape(v)
			if err != nil {
				return "", "private"
			}
			l := strings.ToLower(k)
			switch {
			case value == "":
			case slices.Contains(names, value) || userNames[l]:
				kv = k + "={username}"
			case slices.Contains(passwords, value) || passNames[l]:
				kv = k + "={password}"
			case secretNames[l] || random(value):
				return "", "private"
			}
			keep = append(keep, kv)
		}
		query = "?" + strings.Join(keep, "&")
	}
	return u.Scheme + "://" + login + u.Host + path + query, ""
}

// base is this server's address as the other side used it.
func base(r *http.Request, l Link) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/api/livetv/out/" + l.Token
}

func (s *service) handlePlaylist(w http.ResponseWriter, r *http.Request) error {
	l, err := s.link(r)
	if err != nil {
		return err
	}
	at := base(r, l)
	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `inline; filename="`+fileName(asciiOnly(l.Name))+`.m3u"`)
	out := bufio.NewWriter(w)
	fmt.Fprintf(out, "#EXTM3U url-tvg=\"%s/guide.xml\"\n", at)
	err = s.shared(r.Context(), &l, func(c sharedChannel) error {
		fmt.Fprintf(out, `#EXTINF:-1 tvg-id="c%d" tvg-name="%s" tvg-chno="%s" group-title="%s"`, c.id, clean(c.name), clean(c.number), clean(c.group))
		switch {
		case c.logo == "":
		case l.Mode == "relay":
			fmt.Fprintf(out, ` tvg-logo="%s/logo/%d"`, at, c.id)
		default:
			fmt.Fprintf(out, ` tvg-logo="%s"`, clean(c.logo))
		}
		if l.Mode == "relay" {
			_, err := fmt.Fprintf(out, ",%s\n%s/stream/%d\n", clean(c.name), at, c.id)
			return err
		}
		if c.catchup != "" {
			fmt.Fprintf(out, ` catchup="%s" catchup-days="%d"`, clean(c.catchup), c.catchupDays)
			if c.catchupSrc != "" {
				fmt.Fprintf(out, ` catchup-source="%s"`, clean(c.catchupSrc))
			}
		}
		fmt.Fprintf(out, ",%s\n", clean(c.name))
		if c.agent != "" {
			fmt.Fprintf(out, "#EXTVLCOPT:http-user-agent=%s\n", clean(c.agent))
		}
		if c.referrer != "" {
			fmt.Fprintf(out, "#EXTVLCOPT:http-referrer=%s\n", clean(c.referrer))
		}
		_, err := fmt.Fprintln(out, c.url)
		return err
	})
	return errors.Join(err, out.Flush())
}

func asciiOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if r > 126 || r < 32 || r == '"' {
			return '_'
		}
		return r
	}, s)
}

const xmltvTime = "20060102150405 -0700"

func (s *service) handleXMLTV(w http.ResponseWriter, r *http.Request) error {
	l, err := s.link(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	at := base(r, l)
	var list []sharedChannel
	if err := s.shared(ctx, &l, func(c sharedChannel) error { list = append(list, c); return nil }); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	out := bufio.NewWriter(w)
	out.WriteString(xml.Header + "<tv generator-info-name=\"Video Plus\">\n")
	text := func(tag, v string) {
		if v != "" {
			out.WriteString("<" + tag + ">")
			_ = xml.EscapeText(out, []byte(v)) // a failed write shows up in Flush
			out.WriteString("</" + tag + ">")
		}
	}
	numbers := unique(list)
	for _, c := range list {
		fmt.Fprintf(out, `<channel id="c%d">`, c.id)
		text("display-name", c.name)
		text("display-name", numbers[c.id]) // Plex matches channels by number
		if c.logo != "" && l.Mode == "relay" {
			fmt.Fprintf(out, `<icon src="%s/logo/%d"/>`, at, c.id)
		}
		out.WriteString("</channel>\n")
	}
	for _, c := range list {
		if c.guide == 0 {
			continue
		}
		if err := s.eachProgramme(ctx, c.guide, func(p Programme) error {
			fmt.Fprintf(out, `<programme start="%s" stop="%s" channel="c%d">`, time.UnixMilli(p.Start).UTC().Format(xmltvTime), time.UnixMilli(p.Stop).UTC().Format(xmltvTime), c.id)
			text("title", p.Title)
			text("sub-title", p.Subtitle)
			text("desc", p.Description)
			text("category", p.Category)
			if p.Episode > 0 {
				fmt.Fprintf(out, `<episode-num system="xmltv_ns">%s.%d.</episode-num>`, season(p.Season), p.Episode-1)
				fmt.Fprintf(out, `<episode-num system="onscreen">S%02dE%02d</episode-num>`, p.Season, p.Episode)
			}
			if p.Repeat {
				out.WriteString("<previously-shown/>")
			}
			_, err := out.WriteString("</programme>\n")
			return err
		}); err != nil {
			return err
		}
	}
	out.WriteString("</tv>\n")
	return out.Flush()
}

func season(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n - 1)
}

func (s *service) eachProgramme(ctx context.Context, guide int64, each func(Programme) error) error {
	rows, err := s.db.QueryContext(ctx, `SELECT `+programmeColumns+` FROM livetv_programmes p WHERE p.guide_id = ? AND p.stop > ? ORDER BY p.start`, guide, db.Now()-3*3600_000)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p Programme
		if err := rows.Scan(p.fields()...); err != nil {
			return err
		}
		if err := each(p); err != nil {
			return err
		}
	}
	return rows.Err()
}

// sharedChannelID checks that a channel belongs to the link.
func (s *service) sharedChannelID(r *http.Request, l Link) (id int64, name string, err error) {
	id, err = strconv.ParseInt(strings.TrimSuffix(r.PathValue("id"), ".ts"), 10, 64)
	if err != nil {
		return 0, "", httpx.NotFound("That channel was not found.")
	}
	where, args := l.within()
	err = s.db.QueryRowContext(r.Context(), `SELECT c.name FROM `+channelTables+` WHERE c.id = ? AND `+where, append([]any{id}, args...)...).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.NotFound("That channel is not shared.")
	}
	return id, name, err
}

func (s *service) handleSharedLogo(w http.ResponseWriter, r *http.Request) error {
	l, err := s.relayed(r)
	if err != nil {
		return err
	}
	id, _, err := s.sharedChannelID(r, l)
	if err != nil {
		return err
	}
	return s.sendLogo(w, r, id)
}

func (s *service) handleRelay(w http.ResponseWriter, r *http.Request) error {
	l, err := s.relayed(r)
	if err != nil {
		return err
	}
	id, name, err := s.sharedChannelID(r, l)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return nil // some players look first, which must not use a connection
	}
	s.mu.Lock()
	if l.MaxStreams > 0 && s.relays[l.ID] >= l.MaxStreams {
		s.mu.Unlock()
		// The status that a real tuner gives when it is busy.
		return httpx.Unavailable("%d streams of this list are already playing.", l.MaxStreams)
	}
	s.relays[l.ID]++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.relays[l.ID]--; s.relays[l.ID] == 0 {
			delete(s.relays, l.ID)
		}
		s.mu.Unlock()
	}()
	ctx := r.Context()
	f, err := s.live(ctx, id, name)
	if err != nil {
		return err
	}
	defer s.letGo(f)
	if _, err := f.ready(ctx); err != nil {
		return err
	}
	c := f.from(time.Time{})
	flush := http.NewResponseController(w)
	checked := time.Now()
	for {
		if _, err := c.copy(ctx, w); err != nil {
			return nil // it has begun, so an error page is no longer possible
		}
		if flush.Flush() != nil {
			return nil
		}
		if time.Since(checked) > 30*time.Second {
			checked = time.Now()
			if _, err := s.link(r); err != nil {
				return nil // it is no longer shared
			}
		}
	}
}

// The names below are the ones a real HDHomeRun uses.

type hdhrOut struct {
	FriendlyName    string `json:"FriendlyName"`
	Manufacturer    string `json:"Manufacturer"`
	ModelNumber     string `json:"ModelNumber"`
	FirmwareName    string `json:"FirmwareName"`
	FirmwareVersion string `json:"FirmwareVersion"`
	DeviceID        string `json:"DeviceID"`
	DeviceAuth      string `json:"DeviceAuth"`
	BaseURL         string `json:"BaseURL"`
	LineupURL       string `json:"LineupURL"`
	TunerCount      int    `json:"TunerCount"`
}

type hdhrChannel struct {
	GuideNumber string `json:"GuideNumber"`
	GuideName   string `json:"GuideName"`
	URL         string `json:"URL"`
}

type hdhrStatus struct {
	ScanInProgress int      `json:"ScanInProgress"`
	ScanPossible   int      `json:"ScanPossible"`
	Source         string   `json:"Source"`
	SourceList     []string `json:"SourceList"`
}

func (s *service) device(r *http.Request) (hdhrOut, error) {
	l, err := s.relayed(r)
	if err != nil {
		return hdhrOut{}, err
	}
	tuners := l.MaxStreams
	if tuners == 0 {
		// As many as the providers allow together, or a few when they don't say.
		var unlimited bool
		if err := s.db.QueryRowContext(r.Context(), `SELECT coalesce(sum(n), 0), coalesce(min(n), 0) = 0 FROM (SELECT CASE max_streams WHEN 0 THEN found_max ELSE max_streams END AS n FROM livetv_sources WHERE kind <> 'xmltv')`).Scan(&tuners, &unlimited); err != nil {
			return hdhrOut{}, err
		}
		if unlimited {
			tuners = max(tuners, 4)
		}
	}
	at := base(r, l)
	return hdhrOut{FriendlyName: "Video Plus: " + l.Name, Manufacturer: "Silicondust", ModelNumber: "HDTC-2US", FirmwareName: "hdhomeruntc_atsc", FirmwareVersion: "20200101",
		DeviceID: strings.ToUpper(version(l.Token)), DeviceAuth: "videoplus", BaseURL: at, LineupURL: at + "/lineup.json", TunerCount: tuners}, nil
}

func (s *service) handleDiscover(w http.ResponseWriter, r *http.Request) error {
	d, err := s.device(r)
	if err != nil {
		return err
	}
	return httpx.JSON(w, d)
}

func (s *service) handleDeviceXML(w http.ResponseWriter, r *http.Request) error {
	d, err := s.device(r)
	if err != nil {
		return err
	}
	esc := func(v string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(v)) // a Builder never fails
		return b.String()
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, err = io.WriteString(w, xml.Header+`<root xmlns="urn:schemas-upnp-org:device-1-0"><specVersion><major>1</major><minor>0</minor></specVersion><URLBase>`+esc(d.BaseURL)+
		`</URLBase><device><deviceType>urn:schemas-upnp-org:device:MediaServer:1</deviceType><friendlyName>`+esc(d.FriendlyName)+`</friendlyName><manufacturer>`+d.Manufacturer+
		`</manufacturer><modelName>`+d.ModelNumber+`</modelName><modelNumber>`+d.ModelNumber+`</modelNumber><serialNumber>`+d.DeviceID+`</serialNumber><UDN>uuid:`+d.DeviceID+`</UDN></device></root>`)
	return err
}

var plainNumber = regexp.MustCompile(`^\d+(\.\d+)?$`)

// unique gives every channel a number of its own, which tuners need.
func unique(list []sharedChannel) map[int64]string {
	out, used := map[int64]string{}, map[string]bool{}
	for _, c := range list {
		if plainNumber.MatchString(c.number) && !used[c.number] {
			out[c.id], used[c.number] = c.number, true
		}
	}
	next := 10000
	for _, c := range list {
		if out[c.id] == "" {
			for used[strconv.Itoa(next)] {
				next++
			}
			out[c.id] = strconv.Itoa(next)
			next++
		}
	}
	return out
}

func (s *service) handleLineup(w http.ResponseWriter, r *http.Request) error {
	l, err := s.relayed(r)
	if err != nil {
		return err
	}
	var list []sharedChannel
	if err := s.shared(r.Context(), &l, func(c sharedChannel) error { list = append(list, c); return nil }); err != nil {
		return err
	}
	at, numbers, out := base(r, l), unique(list), []hdhrChannel{}
	for _, c := range list {
		out = append(out, hdhrChannel{numbers[c.id], c.name, fmt.Sprintf("%s/stream/%d", at, c.id)})
	}
	return httpx.JSON(w, out)
}

func (s *service) handleLineupStatus(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.relayed(r); err != nil {
		return err
	}
	return httpx.JSON(w, hdhrStatus{ScanPossible: 1, Source: "Cable", SourceList: []string{"Cable"}})
}
