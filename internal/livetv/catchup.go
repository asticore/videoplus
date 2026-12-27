package livetv

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

const longestCatchup = 8 * time.Hour

func (s *service) programme(ctx context.Context, c Channel, id int64) (Programme, error) {
	var p Programme
	err := s.db.QueryRowContext(ctx, `SELECT `+programmeColumns+` FROM livetv_programmes p WHERE p.id = ? AND p.guide_id = ?`, id, c.guideID).Scan(p.fields()...)
	return p, err
}

// earlier is the feed of a programme from the provider's archive.
func (s *service) earlier(ctx context.Context, c Channel, p Programme) (*feed, error) {
	now := db.Now()
	switch {
	case p.Start > now:
		return nil, httpx.BadRequest("%s has not started yet.", p.Title)
	case c.CatchupDays == 0:
		return nil, httpx.BadRequest("The provider of %s does not offer earlier programmes.", c.Name)
	case p.Start < now-int64(c.CatchupDays)*24*3600_000:
		return nil, httpx.BadRequest("%s is too long ago. This channel goes back %d days.", p.Title, c.CatchupDays)
	}
	return s.hold(fmt.Sprintf("earlier:%d:%d", c.ID, p.Start), c.Name, 0, false, func(ctx context.Context, f *feed) error {
		list, err := s.streams(ctx, c.ID)
		if err != nil {
			return err
		}
		busy, problem := false, errors.New("no address")
		for _, x := range list {
			address, err := catchupURL(x, p.Start/1000, p.Stop/1000, time.Now().Unix())
			if err != nil {
				continue
			}
			if !s.connect(f, x) {
				busy = true
				continue
			}
			args := s.receiveArgs(address, x, 3)
			// Archives send as fast as they can. Stay ahead without filling the disk.
			if s.media.Has(ctx, "readrate_initial_burst") {
				args = append([]string{"-readrate", "3", "-readrate_initial_burst", "60"}, args...)
			}
			run, cancel := context.WithTimeout(ctx, longestCatchup)
			problem = s.pull(run, f, args, nil)
			cancel()
			s.disconnect(f)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if f.count() > 0 {
				return nil
			}
		}
		if busy {
			return httpx.Unavailable("All connections of this channel's provider are in use.")
		}
		if problem != nil {
			s.log.Info("catch-up does not work", "channel", c.Name, "error", redact(problem.Error()))
		}
		return httpx.Unavailable("The provider could not play %s.", p.Title)
	})
}

var (
	placeRe = regexp.MustCompile(`\$?\{([a-zA-Z]+)(?::([^}]*))?\}`)
	errNone = errors.New("no catch-up")
)

// catchupURL builds an archive address from Unix seconds. The ways to do it
// follow what Kodi's IPTV Simple client supports.
func catchupURL(x stream, start, stop, now int64) (string, error) {
	if x.catchupDays == 0 {
		return "", errNone
	}
	u, err := url.Parse(x.url)
	if err != nil {
		return "", err
	}
	query := func(q string) string {
		if u.RawQuery != "" {
			return x.url + "&" + q
		}
		return x.url + "?" + q
	}
	switch x.catchup {
	case "default", "vod":
		if x.catchupSrc == "" {
			return "", errNone
		}
		return fill(x.catchupSrc, start, stop, now), nil
	case "append":
		return x.url + fill(x.catchupSrc, start, stop, now), nil
	case "shift", "timeshift":
		return query(fmt.Sprintf("utc=%d&lutc=%d", start, now)), nil
	case "flussonic", "fs", "flussonic-ts", "flussonic-hls":
		i := strings.LastIndexByte(u.Path, '/')
		if i < 0 {
			return "", errNone
		}
		if last := u.Path[i+1:]; strings.HasSuffix(last, ".m3u8") {
			kind := "video"
			if n := strings.TrimSuffix(last, ".m3u8"); n != "index" {
				kind = n
			}
			u.Path = fmt.Sprintf("%s/%s-%d-%d.m3u8", u.Path[:i], kind, start, stop-start)
		} else {
			u.Path = fmt.Sprintf("%s/timeshift_abs-%d.ts", u.Path[:i], start)
		}
		return u.String(), nil
	case "xc", "xtream":
		m := idURLRe.FindStringSubmatch(u.Path)
		if m == nil {
			return "", errNone
		}
		parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
		if parts[0] == "live" {
			parts = parts[1:]
		}
		// The server reads the time in its own zone.
		zone, err := time.LoadLocation(x.timeZone)
		if err != nil {
			zone = time.UTC
		}
		return fmt.Sprintf("%s://%s/timeshift/%s/%s/%d/%s/%s.ts", u.Scheme, u.Host, parts[0], parts[1], (stop-start+59)/60+2,
			time.Unix(start, 0).In(zone).Format("2006-01-02:15-04"), m[1]), nil
	}
	return "", errNone
}

// fill puts times into a template such as "?start={utc}&len={duration:60}".
func fill(template string, start, stop, now int64) string {
	return placeRe.ReplaceAllStringFunc(template, func(p string) string {
		m := placeRe.FindStringSubmatch(p)
		name, arg := m[1], m[2]
		at := func(t int64) string {
			if arg == "" {
				return strconv.FormatInt(t, 10)
			}
			d := time.Unix(t, 0).UTC()
			return strings.NewReplacer("Y", d.Format("2006"), "m", d.Format("01"), "d", d.Format("02"), "H", d.Format("15"), "M", d.Format("04"), "S", d.Format("05")).Replace(arg)
		}
		per := func(seconds int64) string {
			if by, err := strconv.ParseInt(arg, 10, 64); err == nil && by > 0 {
				seconds /= by
			}
			return strconv.FormatInt(seconds, 10)
		}
		switch name {
		case "utc", "start":
			return at(start)
		case "utcend", "end":
			return at(stop)
		case "lutc", "now", "timestamp":
			return at(now)
		case "duration":
			return per(stop - start)
		case "offset":
			return per(now - start)
		case "Y", "m", "d", "H", "M", "S":
			arg = name
			return at(start)
		}
		return p
	})
}
