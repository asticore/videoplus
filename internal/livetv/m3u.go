package livetv

import (
	"bufio"
	"errors"
	"io"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// entry is one channel as a source describes it.
type entry struct {
	Key, Name, URL, Group, Logo, Number, TvgID string
	UserAgent, Referrer                        string
	Catchup, CatchupSource                     string
	CatchupDays                                int
	Country, Languages                         string
	Join                                       bool // one channel with others of the same TvgID
	rank                                       int
}

var (
	attrRe  = regexp.MustCompile(`([A-Za-z0-9_-]+)=(?:"([^"]*)"|([^\s",]+))`)
	idURLRe = regexp.MustCompile(`^/(?:live/)?[^/]+/[^/]+/(\d+)(?:\.(?:ts|m3u8))?$`)
	schemes = map[string]bool{"http": true, "https": true, "rtsp": true, "rtsps": true, "rtmp": true, "rtmps": true, "rtp": true, "udp": true}
)

func attributes(s string) map[string]string {
	out := map[string]string{}
	for _, m := range attrRe.FindAllStringSubmatch(s, -1) {
		out[strings.ToLower(m[1])] = strings.TrimSpace(m[2] + m[3])
	}
	return out
}

func firstOf(m map[string]string, names ...string) string {
	for _, n := range names {
		if m[n] != "" {
			return m[n]
		}
	}
	return ""
}

// splitInfo separates the attributes of an #EXTINF line from the name after
// the first comma that is not inside quotes.
func splitInfo(line string) (attrs, name string) {
	quoted := false
	for i, r := range line {
		switch {
		case r == '"':
			quoted = !quoted
		case r == ',' && !quoted:
			return line[:i], strings.TrimSpace(line[i+1:])
		}
	}
	// An odd number of quotes: take what follows the last comma.
	if i := strings.LastIndex(line, ","); i >= 0 {
		return line[:i], strings.TrimSpace(line[i+1:])
	}
	return line, ""
}

// readM3U calls add for every live channel. It returns the guide addresses the
// list names and how many movies and shows were left out.
func readM3U(r io.Reader, add func(entry) error) (guide string, skipped int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	var e entry
	var header map[string]string
	group, open, first := "", false, true
	seen := map[string]int{}
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" {
			continue
		}
		if first {
			first = false
			if strings.HasPrefix(line, "<") || strings.HasPrefix(line, "{") {
				return "", 0, errors.New("that address gives a web page, not a channel list")
			}
		}
		switch {
		case strings.HasPrefix(line, "#EXTM3U"):
			header = attributes(line)
			guide = firstOf(header, "url-tvg", "x-tvg-url", "tvg-url")
			continue
		case strings.HasPrefix(line, "#EXT-X-TARGETDURATION"), strings.HasPrefix(line, "#EXT-X-STREAM-INF"):
			return "", 0, errors.New("that address is one stream, not a channel list")
		case strings.HasPrefix(line, "#EXTINF:"):
			raw, name := splitInfo(strings.TrimPrefix(line, "#EXTINF:"))
			a := attributes(raw)
			e, open = entry{Name: name, Group: firstOf(a, "group-title"), Logo: firstOf(a, "tvg-logo", "logo"),
				Number: firstOf(a, "tvg-chno", "channel-number"), TvgID: a["tvg-id"], UserAgent: a["user-agent"], Referrer: a["referrer"]}, true
			if e.Name == "" {
				e.Name = a["tvg-name"]
			}
			e.Catchup = strings.ToLower(firstOf(a, "catchup", "catchup-type"))
			e.CatchupSource = a["catchup-source"]
			days := firstOf(a, "catchup-days", "tvg-rec", "timeshift")
			if e.Catchup == "" && days != "" && days != "0" {
				e.Catchup = "shift"
			}
			if e.Catchup == "" && header != nil {
				e.Catchup, e.CatchupSource = strings.ToLower(header["catchup"]), header["catchup-source"]
				days = firstOf(map[string]string{"a": days, "b": header["catchup-days"]}, "a", "b")
			}
			if e.Catchup != "" {
				if e.CatchupDays, _ = strconv.Atoi(days); e.CatchupDays <= 0 {
					e.CatchupDays = 1
				}
			}
			continue
		case strings.HasPrefix(line, "#EXTGRP:"):
			group = strings.TrimSpace(strings.TrimPrefix(line, "#EXTGRP:"))
			if open && e.Group == "" {
				e.Group = group
			}
			continue
		case strings.HasPrefix(line, "#EXTVLCOPT:"):
			k, v, _ := strings.Cut(strings.TrimPrefix(line, "#EXTVLCOPT:"), "=")
			switch strings.ToLower(k) {
			case "http-user-agent":
				e.UserAgent = v
			case "http-referrer":
				e.Referrer = v
			}
			continue
		case strings.HasPrefix(line, "#"):
			continue
		}
		// Kodi style: address|User-Agent=x&Referer=y
		address, opts, _ := strings.Cut(line, "|")
		if q, err := url.ParseQuery(opts); err == nil {
			for k := range q {
				switch strings.ToLower(k) {
				case "user-agent":
					e.UserAgent = q.Get(k)
				case "referer", "referrer":
					e.Referrer = q.Get(k)
				}
			}
		}
		e.URL = strings.TrimPrefix(address, "udp://@")
		if e.URL != address {
			e.URL = "udp://" + e.URL
		}
		u, perr := url.Parse(e.URL)
		if perr != nil || !schemes[strings.ToLower(u.Scheme)] || u.Host == "" {
			e, open = entry{}, false
			continue
		}
		if onDemand(u) {
			skipped++
			e, open = entry{}, false
			continue
		}
		if e.Name == "" {
			e.Name = strings.TrimSuffix(path.Base(u.Path), path.Ext(u.Path))
		}
		if m := idURLRe.FindStringSubmatch(u.Path); m != nil {
			e.Key = "id:" + m[1]
		} else {
			e.Key = e.Name + "|" + e.TvgID
		}
		if seen[e.Key]++; seen[e.Key] > 1 {
			e.Key += "#" + strconv.Itoa(seen[e.Key])
		}
		if err := add(e); err != nil {
			return "", 0, err
		}
		e, open = entry{}, false
	}
	return guide, skipped, sc.Err()
}

// onDemand reports whether an address is a movie or episode, which many lists
// mix in with their channels.
func onDemand(u *url.URL) bool {
	p := strings.ToLower(u.Path)
	if strings.Contains(p, "/movie/") || strings.Contains(p, "/series/") {
		return true
	}
	switch path.Ext(p) {
	case ".mp4", ".mkv", ".avi", ".mov", ".m4v", ".wmv":
		return true
	}
	return false
}

// clean keeps one value on one line of a list.
func clean(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ", `"`, "'").Replace(s)
}
