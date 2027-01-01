package youtube

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
)

var (
	videoIDRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	channelIDRe  = regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`)
	playlistIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{12,64}$`)
	pageNameRe   = regexp.MustCompile(`^/(@[^/?#]{1,100}|c/[^/?#]{1,100}|user/[^/?#]{1,100})(/.*)?$`)
	canonicalRe  = regexp.MustCompile(`<link rel="canonical" href="https://www\.youtube\.com/channel/(UC[A-Za-z0-9_-]{22})"`)
	externalIDRe = regexp.MustCompile(`"externalId":"(UC[A-Za-z0-9_-]{22})"`)
	ogTitleRe    = regexp.MustCompile(`<meta property="og:title" content="([^"]*)"`)
)

// link is what a pasted address points to.
type link struct {
	kind string // channel, playlist, video or page (a channel known only by name)
	id   string
}

// parseLink accepts only YouTube addresses, so nothing else is ever fetched.
func parseLink(raw string) (link, error) {
	bad := httpx.BadRequest("Paste the address of a YouTube channel, playlist or video.")
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "@") {
		raw = "https://www.youtube.com/" + raw
	} else if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return link{}, bad
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(strings.TrimPrefix(host, "www."), "m.")
	video := func(id string) (link, error) {
		if !videoIDRe.MatchString(id) {
			return link{}, bad
		}
		return link{"video", id}, nil
	}
	first, rest, _ := strings.Cut(strings.Trim(u.Path, "/"), "/")
	switch host {
	case "youtu.be":
		return video(first)
	case "youtube.com", "music.youtube.com", "youtube-nocookie.com":
	default:
		return link{}, bad
	}
	switch first {
	case "watch":
		return video(u.Query().Get("v"))
	case "shorts", "live", "embed":
		id, _, _ := strings.Cut(rest, "/")
		return video(id)
	case "playlist":
		if id := u.Query().Get("list"); playlistIDRe.MatchString(id) {
			return link{"playlist", id}, nil
		}
	case "channel":
		id, _, _ := strings.Cut(rest, "/")
		if channelIDRe.MatchString(id) {
			return link{"channel", id}, nil
		}
	}
	if m := pageNameRe.FindStringSubmatch(u.Path); m != nil {
		return link{"page", "/" + m[1]}, nil
	}
	return link{}, bad
}

type entry struct {
	ID        string
	Title     string
	Published int64 // milliseconds
	Short     bool
}

type feed struct {
	Title   string
	Entries []entry
}

func webClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		// Stay on the host that was asked for.
		if len(via) > 5 || r.URL.Host != via[0].URL.Host {
			return errors.New("unexpected redirect")
		}
		return nil
	}}
}

func (s *service) fetch(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", s.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Language", "en")
	req.Header.Set("Cookie", "SOCS=CAI") // skips the cookie question shown in some countries
	res, err := s.web.Do(req)
	if err != nil {
		return nil, httpx.Unavailable("Could not reach YouTube.")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusUnauthorized {
		return nil, httpx.NotFound("YouTube has nothing public at that address.")
	}
	if res.StatusCode != http.StatusOK {
		return nil, httpx.Unavailable("YouTube answered %d. Try again later.", res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, 4<<20))
}

// feed reads the newest videos of a channel or playlist. YouTube lists 15.
func (s *service) feed(ctx context.Context, kind, id string) (feed, error) {
	param := "channel_id"
	if kind == "playlist" {
		param = "playlist_id"
	}
	raw, err := s.fetch(ctx, "/feeds/videos.xml?"+param+"="+url.QueryEscape(id))
	if err != nil {
		return feed{}, err
	}
	return parseFeed(raw)
}

func parseFeed(raw []byte) (feed, error) {
	var x struct {
		Title   string `xml:"title"`
		Entries []struct {
			ID        string `xml:"videoId"`
			Title     string `xml:"title"`
			Published string `xml:"published"`
			Link      struct {
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(raw, &x); err != nil {
		return feed{}, fmt.Errorf("read the YouTube feed: %w", err)
	}
	f := feed{Title: x.Title}
	for _, e := range x.Entries {
		if !videoIDRe.MatchString(e.ID) {
			continue
		}
		t, _ := time.Parse(time.RFC3339, e.Published)
		f.Entries = append(f.Entries, entry{e.ID, e.Title, t.UnixMilli(), strings.Contains(e.Link.Href, "/shorts/")})
	}
	return f, nil
}

// channelID looks up the id behind an address such as /@name.
func (s *service) channelID(ctx context.Context, page string) (string, error) {
	raw, err := s.fetch(ctx, (&url.URL{Path: page}).EscapedPath())
	if err != nil {
		return "", err
	}
	for _, re := range []*regexp.Regexp{canonicalRe, externalIDRe} {
		if m := re.FindSubmatch(raw); m != nil {
			return string(m[1]), nil
		}
	}
	title := ""
	if m := ogTitleRe.FindSubmatch(raw); m != nil {
		title = html.UnescapeString(string(m[1]))
	}
	return "", httpx.NotFound("No channel was found there. %s", title)
}

// videoTitle asks YouTube for the title of one video.
func (s *service) videoTitle(ctx context.Context, id string) (string, error) {
	raw, err := s.fetch(ctx, "/oembed?format=json&url="+url.QueryEscape("https://www.youtube.com/watch?v="+id))
	if err != nil {
		return "", err
	}
	var v struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.Title == "" {
		return "", httpx.NotFound("That video could not be found.")
	}
	return v.Title, nil
}
