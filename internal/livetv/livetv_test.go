package livetv

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/server"
)

func TestReadM3U(t *testing.T) {
	list := "\ufeff#EXTM3U url-tvg=\"http://g/x.xml\"\r\n" +
		`#EXTINF:-1 tvg-id="bbc1.uk" tvg-chno=101 tvg-logo="http://l/a.png" group-title="News, UK" catchup="append" catchup-days="3" catchup-source="?s={utc}",BBC One, HD` + "\r\nhttp://h/live/me/secret/12.ts\r\n" +
		"#EXTINF:-1,Radio\n#EXTGRP:Music\n#EXTVLCOPT:http-user-agent=Test/1\nhttp://h/radio|Referer=http://r/\n" +
		"#EXTINF:-1,Film\nhttp://h/movie/a/b/3.mp4\n" +
		"#EXTINF:-1,Bad\nfile:///etc/passwd\n" +
		"#EXTINF:-1,Multi\nudp://@239.0.0.1:1234\n"
	var got []entry
	guide, skipped, err := readM3U(strings.NewReader(list), func(e entry) error { got = append(got, e); return nil })
	if err != nil || guide != "http://g/x.xml" || skipped != 1 || len(got) != 3 {
		t.Fatalf("%q %d %v %+v", guide, skipped, err, got)
	}
	want := entry{Key: "id:12", Name: "BBC One, HD", URL: "http://h/live/me/secret/12.ts", Group: "News, UK", Logo: "http://l/a.png", Number: "101", TvgID: "bbc1.uk", Catchup: "append", CatchupSource: "?s={utc}", CatchupDays: 3}
	if got[0] != want {
		t.Errorf("got %+v", got[0])
	}
	if e := got[1]; e.Group != "Music" || e.UserAgent != "Test/1" || e.Referrer != "http://r/" || e.URL != "http://h/radio" {
		t.Errorf("got %+v", e)
	}
	if got[2].URL != "udp://239.0.0.1:1234" {
		t.Errorf("got %+v", got[2])
	}
	if _, _, err := readM3U(strings.NewReader("<html>"), nil); err == nil {
		t.Error("a web page was accepted")
	}
}

func TestMatch(t *testing.T) {
	for a, b := range map[string]string{"UK: BBC One FHD": "BBC 1", "US| ESPN ᴴᴰ": "espn", "Telé 5": "TELE 5", "E4+1": "E4 Plus 1"} {
		x, _ := normal(a)
		if y, _ := normal(b); x != y || x == "" {
			t.Errorf("%q and %q differ: %q %q", a, b, x, y)
		}
	}
	if x, _ := normal("BBC One"); x == "" {
		t.Error("empty")
	} else if y, _ := normal("BBC Two"); x == y {
		t.Error("BBC One and BBC Two are the same")
	}
	m := newMatcher([]guideChannel{{1, 1, "CNN.us", []string{"CNN"}}, {2, 1, "CNN.uk", []string{"CNN"}}, {3, 2, "x", []string{"Sky News"}}})
	for _, c := range []struct {
		name, id string
		want     int64
	}{{"UK: CNN HD", "", 2}, {"US: CNN", "", 1}, {"Anything", "cnn.UK", 2}, {"Sky News HD", "none", 3}, {"Nothing", "", 0}} {
		if got := m.find(c.name, "", []string{c.id}, nil); got != c.want {
			t.Errorf("%q %q matched %d, want %d", c.name, c.id, got, c.want)
		}
	}
}

func TestGuideTime(t *testing.T) {
	want := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC).UnixMilli()
	for _, s := range []string{"20260102030400 +0000", "20260102050400 +0200", "202601020304"} {
		if got := guideTime(s); got != want {
			t.Errorf("%q = %d, want %d", s, got, want)
		}
	}
}

func TestCatchupURL(t *testing.T) {
	start := time.Date(2026, 1, 2, 12, 30, 0, 0, time.UTC).Unix()
	for _, c := range []struct {
		x    stream
		want string
	}{
		{stream{url: "http://h:80/live/u/p/7.ts", catchup: "xc", timeZone: "Europe/Amsterdam"}, "http://h:80/timeshift/u/p/62/2026-01-02:13-30/7.ts"},
		{stream{url: "http://h/a?x=1", catchup: "shift"}, fmt.Sprintf("http://h/a?x=1&utc=%d&lutc=%d", start, start+9000)},
		{stream{url: "http://h/ch/index.m3u8?token=1", catchup: "flussonic"}, fmt.Sprintf("http://h/ch/video-%d-3600.m3u8?token=1", start)},
		{stream{url: "http://h/a", catchup: "append", catchupSrc: "?s=${start}&d={duration:60}&t={utc:YmdHMS}"}, fmt.Sprintf("http://h/a?s=%d&d=60&t=20260102123000", start)},
	} {
		c.x.catchupDays = 1
		if got, err := catchupURL(c.x, start, start+3600, start+9000); err != nil || got != c.want {
			t.Errorf("%s: %s %v, want %s", c.x.catchup, got, err, c.want)
		}
	}
	if _, err := catchupURL(stream{url: "http://h/a"}, 0, 1, 2); err == nil {
		t.Error("a channel without an archive has one")
	}
}

func TestHDHomeRunPacket(t *testing.T) {
	b := hdhrPacket(hdhrAnswer, append([]byte{hdhrTagURL, 17}, "http://10.0.0.5:8"...))
	if got, ok := hdhrReply(b); !ok || got != "http://10.0.0.5:8" {
		t.Errorf("%q %v", got, ok)
	}
	for i := range b {
		if _, ok := hdhrReply(b[:i]); ok {
			t.Errorf("%d bytes were accepted", i)
		}
	}
	b[5]++
	if _, ok := hdhrReply(b); ok {
		t.Error("a damaged packet was accepted")
	}
}

func TestBreaks(t *testing.T) {
	at := func(list ...float64) (out []span) {
		for _, x := range list {
			out = append(out, span{x, x + 0.5})
		}
		return out
	}
	// Four cuts 30 seconds apart are adverts. A lone cut and a silent moment
	// without a black picture are not.
	got := breaks(at(100, 600, 630, 660, 690, 1500), at(100, 300, 600.2, 630, 660, 690, 1500))
	if len(got) != 1 || got[0].from != 600.25 || got[0].to != 690.25 {
		t.Errorf("got %v", got)
	}
	if c := string(chapters(got, 2000)); strings.Count(c, "[CHAPTER]") != 3 || !strings.Contains(c, "START=600250\nEND=690250\ntitle=Adverts") {
		t.Error(c)
	}
}

func TestPublicAddress(t *testing.T) {
	xc := source{kind: "xtream", url: "http://tv.example:80", username: "bob", password: "hunter2"}
	m3u := source{kind: "m3u", url: "http://tv.example/get.php?username=bob&password=hunter2&type=m3u"}
	for _, c := range []struct {
		src            source
		in, want, left string
	}{
		{xc, "http://tv.example/live/bob/hunter2/7.ts", "http://tv.example/live/{username}/{password}/7.ts", ""},
		{m3u, "http://tv.example/bob/hunter2/7", "http://tv.example/{username}/{password}/7", ""},
		{m3u, "http://tv.example/x/hunter2/news/index.m3u8", "http://tv.example/x/{password}/news/index.m3u8", ""},
		{m3u, "http://tv.example/play?ch=4&user=sue&pass=other", "http://tv.example/play?ch=4&user={username}&pass={password}", ""},
		{m3u, "http://sue:other@tv.example/a.ts", "http://{username}:{password}@tv.example/a.ts", ""},
		{m3u, "https://news.example/world/index.m3u8?quality=hd", "https://news.example/world/index.m3u8?quality=hd", ""},
		{m3u, "https://news.example/index.m3u8?token=abc", "", "private"},
		{m3u, "https://news.example/a1b2c3d4e5f6a7b8c9d0e1f2/index.m3u8", "", "private"},
		{m3u, "http://192.168.1.5:5004/auto/v5.1", "", "local"},
		{m3u, "http://nas:8080/a.ts", "", "local"},
		{source{kind: "hdhomerun"}, "http://8.8.8.8/auto/v5.1", "", "local"},
	} {
		got, left := publicAddress(c.in, c.src, false)
		if got != c.want || left != c.left {
			t.Errorf("%s = %q %q, want %q %q", c.in, got, left, c.want, c.left)
		}
		if strings.Contains(got, "bob") || strings.Contains(got, "hunter2") {
			t.Errorf("%s still has the login", got)
		}
	}
	if got, _ := publicAddress("http://tv.example/live/bob/hunter2/7.ts", xc, true); !strings.Contains(got, "hunter2") {
		t.Error("the login was removed although it was wanted")
	}
}

// provider is an Xtream server with one connection, a channel list and a guide.
// Its channels are made by FFmpeg while they are watched.
type provider struct {
	*httptest.Server
	mu   sync.Mutex
	open map[string]int
	most int
}

func (p *provider) count(name string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.open[name]
}

func newProvider(t *testing.T) *provider {
	p := &provider{open: map[string]int{}}
	start := time.Now().Add(-10 * time.Minute).UTC()
	send := func(w http.ResponseWriter, r *http.Request, group, tone string) {
		p.mu.Lock()
		p.open[group]++
		if group == "xc" {
			p.most = max(p.most, p.open[group])
		}
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			p.open[group]--
			p.mu.Unlock()
		}()
		w.Header().Set("Content-Type", "video/mp2t")
		cmd := exec.CommandContext(r.Context(), "ffmpeg", "-v", "error", "-re", "-f", "lavfi", "-i", "testsrc=s=320x180:r=25", "-re", "-f", "lavfi", "-i", "sine=f="+tone,
			"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-g", "25", "-pix_fmt", "yuv420p", "-c:a", "aac", "-f", "mpegts", "pipe:1")
		cmd.Stdout = flusher{w}
		_ = cmd.Run() // it ends when the viewer leaves
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/player_api.php", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("username") != "bob" || r.FormValue("password") != "hunter2" {
			fmt.Fprint(w, `{"user_info":{"auth":0}}`)
			return
		}
		switch r.FormValue("action") {
		case "":
			fmt.Fprint(w, `{"user_info":{"auth":1,"status":"Active","max_connections":"1","exp_date":"4102444800","allowed_output_formats":["m3u8","ts"]},"server_info":{"timezone":"Europe/London"}}`)
		case "get_live_categories":
			fmt.Fprint(w, `[{"category_id":"1","category_name":"General"},{"category_id":"2","category_name":"News"}]`)
		case "get_live_streams":
			fmt.Fprint(w, `[{"num":1,"name":"UK: BBC One FHD","stream_id":11,"epg_channel_id":null,"category_id":"1","tv_archive":1,"tv_archive_duration":"3"},
				{"num":"2","name":"CNN HD","stream_id":"12","epg_channel_id":"cnn.us","category_id":2,"tv_archive":0}]`)
		}
	})
	mux.HandleFunc("/xmltv.php", func(w http.ResponseWriter, r *http.Request) {
		at := func(d time.Duration) string { return start.Add(d).Format("20060102150405 +0000") }
		fmt.Fprintf(w, `<?xml version="1.0"?><tv><channel id="bbc1"><display-name>BBC 1</display-name></channel><channel id="cnn.us"><display-name>CNN</display-name></channel>
			<programme start="%s" stop="%s" channel="bbc1"><title>Earlier</title></programme>
			<programme start="%s" stop="%s" channel="bbc1"><title>The News</title><sub-title>Today</sub-title><episode-num system="onscreen">S02E05</episode-num></programme>
			<programme start="%s" stop="%s" channel="bbc1"><title>Weather &amp; More</title></programme>
			<programme start="%s" stop="%s" channel="cnn.us"><title>World</title></programme></tv>`,
			at(-time.Hour), at(0), at(0), at(time.Hour), at(time.Hour), at(2*time.Hour), at(0), at(3*time.Hour))
	})
	mux.HandleFunc("/live/bob/hunter2/{file}", func(w http.ResponseWriter, r *http.Request) { send(w, r, "xc", "440") })
	mux.HandleFunc("/timeshift/bob/hunter2/", func(w http.ResponseWriter, r *http.Request) { send(w, r, "past", "550") })
	mux.HandleFunc("/list.m3u", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "#EXTM3U\n#EXTINF:-1 group-title=\"Other\",BBC One backup\n%s/backup.ts\n#EXTINF:-1 group-title=\"Other\",Broken\n%s/broken.ts\n", p.URL, p.URL)
	})
	mux.HandleFunc("/backup.ts", func(w http.ResponseWriter, r *http.Request) { send(w, r, "backup", "880") })
	p.Server = httptest.NewServer(mux)
	return p
}

type flusher struct{ http.ResponseWriter }

func (f flusher) Write(b []byte) (int, error) {
	n, err := f.ResponseWriter.Write(b)
	f.ResponseWriter.(http.Flusher).Flush()
	return n, err
}

type client struct {
	t     *testing.T
	base  string
	token string
}

func (c *client) do(method, path string, body any) (int, []byte) {
	c.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, c.base+path, bytes.NewReader(raw))
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	return res.StatusCode, got
}

func (c *client) call(method, path string, body any, want int, out any) {
	c.t.Helper()
	status, got := c.do(method, path, body)
	if status != want {
		c.t.Fatalf("%s %s = %d, want %d: %s", method, path, status, want, got)
	}
	if out != nil {
		if err := json.Unmarshal(got, out); err != nil {
			c.t.Fatal(err)
		}
	}
}

// eventually waits for something that happens in the background.
func (c *client) eventually(what string, d time.Duration, ok func() bool) {
	c.t.Helper()
	for end := time.Now().Add(d); !ok(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			c.t.Fatalf("waited too long for %s", what)
		}
	}
}

func start(t *testing.T) (*client, *service) {
	var s *service
	m := Module
	m.Init = func(d module.Deps) (module.Parts, error) {
		var err error
		if s, err = newService(d); err != nil {
			return module.Parts{}, err
		}
		s.linger, s.giveUp = 2*time.Second, 5*time.Second
		s.catalog = "http://127.0.0.1:1" // never the real iptv-org
		return s.parts(), nil
	}
	srv, err := server.New(t.Context(), config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(t.Output(), nil)), []module.Module{m})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	web := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		web.CloseClientConnections()
		cancel()
		<-done
		web.Close()
		srv.Close()
	})
	c := &client{t: t, base: web.URL}
	var in auth.Login
	c.call("POST", "/api/setup", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, &in)
	c.token = in.Token
	if _, err := s.db.ExecContext(t.Context(), `UPDATE livetv_sources SET guide_url = '' WHERE url = ?`, catalogMark); err != nil {
		t.Fatal(err)
	}
	return c, s
}

func (c *client) source(id int64) Source {
	c.t.Helper()
	var list []Source
	c.call("GET", "/api/livetv/sources", nil, 200, &list)
	for _, x := range list {
		if x.ID == id {
			return x
		}
	}
	return Source{}
}

func (c *client) channels() map[string]Channel {
	c.t.Helper()
	var list ChannelList
	c.call("GET", "/api/livetv/channels", nil, 200, &list)
	out := map[string]Channel{}
	for _, x := range list.Channels {
		out[x.Name] = x
	}
	return out
}

func TestLiveTV(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs FFmpeg")
	}
	p := newProvider(t)
	defer p.Close()
	defer p.CloseClientConnections()
	c, s := start(t)

	// Sources and the guide.
	var bad, xc, m3u Source
	c.call("POST", "/api/livetv/sources", SourceInput{Name: "Wrong", Kind: "xtream", URL: p.URL, Username: "bob", Password: "no"}, 201, &bad)
	c.eventually("the refused login", 10*time.Second, func() bool { return c.source(bad.ID).Error != "" })
	c.call("DELETE", fmt.Sprintf("/api/livetv/sources/%d", bad.ID), nil, 204, nil)
	c.call("POST", "/api/livetv/sources", SourceInput{Name: "Provider", Kind: "xtream", URL: p.URL + "/player_api.php", Username: "bob", Password: "hunter2"}, 201, &xc)
	c.eventually("the guide", 8*time.Second, func() bool {
		ch := c.channels()
		return ch["UK: BBC One FHD"].Now != nil && ch["CNN HD"].Now != nil
	})
	if x := c.source(xc.ID); x.FoundMax != 1 || x.ExpiresAt == 0 || x.Channels != 2 || x.Error != "" {
		t.Errorf("source: %+v", x)
	}
	ch := c.channels()
	bbc, cnn := ch["UK: BBC One FHD"], ch["CNN HD"]
	if bbc.Now.Title != "The News" || bbc.Now.Season != 2 || bbc.Now.Episode != 5 || bbc.Next.Title != "Weather & More" || bbc.CatchupDays != 3 {
		t.Errorf("BBC: %+v %+v", bbc, bbc.Now)
	}
	var guide Guide
	c.call("GET", fmt.Sprintf("/api/livetv/guide?from=%d", time.Now().Add(-2*time.Hour).UnixMilli()), nil, 200, &guide)
	if len(guide.Rows) != 2 || len(guide.Rows[0].Programmes) != 3 {
		t.Fatalf("guide: %+v", guide)
	}

	// Playing. Two viewers of a channel use one connection.
	play := func(id int64, in PlayInput, want int) (Play, string) {
		t.Helper()
		if in.Video == nil {
			in.Video, in.Audio = []string{"h264"}, []string{"aac"}
		}
		var out Play
		status, body := c.do("POST", fmt.Sprintf("/api/livetv/channels/%d/play", id), in)
		if status != want {
			t.Fatalf("play = %d, want %d: %s", status, want, body)
		}
		_ = json.Unmarshal(body, &out)
		return out, string(body)
	}
	stop := func(p Play) { c.call("DELETE", "/api/livetv/play/"+p.SessionID, nil, 204, nil) }
	video := func(p Play) {
		t.Helper()
		var segment string
		c.eventually("video", 15*time.Second, func() bool {
			_, list := c.do("GET", p.URL, nil)
			for _, l := range strings.Split(string(list), "\n") {
				if strings.HasSuffix(l, ".ts") {
					segment = l
				}
			}
			return segment != ""
		})
		status, b := c.do("GET", strings.TrimSuffix(p.URL, "index.m3u8")+segment, nil)
		if status != 200 || len(b) < 188*10 || b[0] != 0x47 || b[188] != 0x47 {
			t.Fatalf("segment %s: %d, %d bytes", segment, status, len(b))
		}
	}
	one, _ := play(bbc.ID, PlayInput{}, 200)
	two, _ := play(bbc.ID, PlayInput{}, 200)
	video(one)
	video(two)
	if n := p.count("xc"); n != 1 || one.Reason != "" || one.Height != 180 {
		t.Errorf("%d connections, %+v", n, one)
	}
	if _, body := play(cnn.ID, PlayInput{}, 503); !strings.Contains(body, "BBC One") {
		t.Errorf("busy: %s", body)
	}
	converted, _ := play(bbc.ID, PlayInput{Video: []string{"h264"}, Audio: []string{"opus"}}, 200)
	video(converted)
	if converted.Reason == "" || p.count("xc") != 1 {
		t.Errorf("converted: %+v", converted)
	}
	stop(converted)
	stop(two)
	other, _ := play(cnn.ID, PlayInput{Replaces: one.SessionID}, 200) // changing the channel frees the connection
	video(other)

	// What was on earlier.
	past, _ := play(bbc.ID, PlayInput{Replaces: other.SessionID, ProgrammeID: guide.Rows[0].Programmes[0].ID}, 200)
	if video(past); past.Live || past.Programme.Title != "Earlier" || p.count("past") != 1 {
		t.Errorf("past: %+v", past)
	}
	stop(past)

	// A second list, whose copy of a channel is the fallback.
	c.call("POST", "/api/livetv/sources", SourceInput{Name: "List", Kind: "m3u", URL: p.URL + "/list.m3u"}, 201, &m3u)
	c.eventually("the second list", 10*time.Second, func() bool { return len(c.channels()) == 4 })
	ch = c.channels()
	broken := ch["Broken"]
	var dup [][]Channel
	c.call("GET", "/api/livetv/duplicates", nil, 200, &dup)
	if len(dup) != 1 || len(dup[0]) != 2 {
		t.Errorf("duplicates: %+v", dup)
	}
	c.call("POST", "/api/livetv/merge", MergeAllInput{Sets: []MergeInput{{Keep: bbc.ID, Merge: []int64{ch["BBC One backup"].ID}}}}, 204, nil)
	other, _ = play(cnn.ID, PlayInput{}, 200)
	backup, _ := play(bbc.ID, PlayInput{}, 200)
	if video(backup); p.count("backup") != 1 || p.count("xc") != 1 {
		t.Errorf("the fallback was not used: %d %d", p.count("backup"), p.count("xc"))
	}
	stop(backup)
	stop(other)
	if _, body := play(broken.ID, PlayInput{}, 503); strings.Contains(body, "http") {
		t.Errorf("the address leaked: %s", body)
	}
	c.eventually("unused channels to stop", 15*time.Second, func() bool { return p.count("xc")+p.count("backup")+p.count("past") == 0 })

	// Channel checks.
	for range 2 {
		c.call("POST", fmt.Sprintf("/api/livetv/sources/%d/check", m3u.ID), nil, 204, nil)
		c.eventually("the check", 20*time.Second, func() bool {
			var d ChannelDetail
			c.call("GET", fmt.Sprintf("/api/livetv/channels/%d", broken.ID), nil, 200, &d)
			s.mu.Lock()
			defer s.mu.Unlock()
			return d.Addresses[0].Fails > 0 && len(s.checking) == 0
		})
	}
	if x := c.source(m3u.ID); x.Dead != 1 {
		t.Errorf("dead: %+v", x)
	}

	// Sharing.
	var link Link
	c.call("POST", "/api/livetv/links", LinkInput{Name: "Family", Mode: "relay", Channels: []int64{bbc.ID}, MaxStreams: 1}, 201, &link)
	if link.Count != 1 {
		t.Errorf("link: %+v", link)
	}
	guest := &client{t: t, base: c.base}
	at := "/api/livetv/out/" + link.Token
	_, list := guest.do("GET", at+"/playlist.m3u", nil)
	stream := fmt.Sprintf("%s%s/stream/%d", c.base, at, bbc.ID)
	if !strings.Contains(string(list), stream+"\n") || strings.Contains(string(list), "hunter2") || strings.Contains(string(list), "CNN") {
		t.Errorf("playlist:\n%s", list)
	}
	res, err := http.Get(stream)
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 188*2000)
	if _, err := io.ReadFull(res.Body, head); err != nil || res.StatusCode != 200 || head[0] != 0x47 || head[188*1999] != 0x47 {
		t.Errorf("relay: %d %v", res.StatusCode, err)
	}
	if status, _ := guest.do("GET", strings.TrimPrefix(stream, c.base), nil); status != 503 {
		t.Errorf("a second stream of the link = %d", status)
	}
	res.Body.Close()
	if status, _ := guest.do("GET", fmt.Sprintf("%s/stream/%d", at, cnn.ID), nil); status != 404 {
		t.Errorf("a channel that is not shared = %d", status)
	}
	var tuner hdhrOut
	guest.call("GET", at+"/discover.json", nil, 200, &tuner)
	var lineup []hdhrChannel
	guest.call("GET", strings.TrimPrefix(tuner.LineupURL, c.base), nil, 200, &lineup)
	if tuner.TunerCount != 1 || len(lineup) != 1 || lineup[0].URL != stream || lineup[0].GuideNumber != "1" {
		t.Errorf("tuner: %+v %+v", tuner, lineup)
	}

	// The same formats are read again as a tuner and as a list with its guide.
	var titles []string
	resGuide, err := http.Get(c.base + at + "/guide.xml")
	if err != nil {
		t.Fatal(err)
	}
	if err := readXMLTV(resGuide.Body, func(xmlChannel) error { return nil }, func(p xmlProgramme) error { titles = append(titles, first(p.Titles)); return nil }); err != nil {
		t.Error(err)
	}
	resGuide.Body.Close()
	if got := strings.Join(titles, ", "); got != "Earlier, The News, Weather & More" {
		t.Errorf("guide: %s", got)
	}
	var again Source
	c.call("POST", "/api/livetv/sources", SourceInput{Name: "Tuner", Kind: "hdhomerun", URL: c.base + at}, 201, &again)
	c.eventually("the shared tuner", 10*time.Second, func() bool { return c.source(again.ID).Channels == 1 })
	c.call("DELETE", fmt.Sprintf("/api/livetv/sources/%d", again.ID), nil, 204, nil)

	// A list of addresses leaves out what only works here.
	var plain Link
	c.call("POST", "/api/livetv/links", LinkInput{Name: "Addresses", Mode: "addresses", Everything: true}, 201, &plain)
	if plain.Local != 3 || plain.Count != 0 {
		t.Errorf("addresses: %+v", plain)
	}
	if status, _ := guest.do("GET", "/api/livetv/out/"+plain.Token+"/discover.json", nil); status != 404 {
		t.Errorf("a list of addresses works as a tuner: %d", status)
	}
	c.call("DELETE", fmt.Sprintf("/api/livetv/links/%d", link.ID), nil, 204, nil)
	if status, _ := guest.do("GET", at+"/playlist.m3u", nil); status != 404 {
		t.Errorf("a removed link still works: %d", status)
	}

	// Recording.
	folder := t.TempDir()
	c.call("POST", "/api/livetv/recordings", RecordInput{ChannelID: bbc.ID, Start: 1, Stop: 2}, 409, nil)
	c.call("PUT", "/api/livetv/settings", Settings{RewindMinutes: 30, Folder: folder, MarkAds: true}, 200, nil)
	now := time.Now().UnixMilli()
	var rec Recording
	c.call("POST", "/api/livetv/recordings", RecordInput{ChannelID: bbc.ID, Title: "A: Test", Start: now, Stop: now + 6000}, 201, &rec)
	c.eventually("the recording", 60*time.Second, func() bool {
		var l Recordings
		c.call("GET", "/api/livetv/recordings", nil, 200, &l)
		rec = l.Recordings[0]
		return rec.Status == "failed" || rec.Status == "done" && rec.ItemID != 0
	})
	files, _ := filepath.Glob(filepath.Join(folder, "A Test", "*.mkv"))
	if rec.Status != "done" || rec.Error != "" || len(files) != 1 {
		t.Fatalf("recording: %+v %v", rec, files)
	}
	if out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", files[0]).Output(); err != nil {
		t.Error(err)
	} else if d, _ := time.ParseDuration(strings.TrimSpace(string(out)) + "s"); d < 3*time.Second || d > 20*time.Second {
		t.Errorf("it lasts %s", d)
	}
	path := fmt.Sprintf("/api/livetv/recordings/%d", rec.ID)
	c.call("DELETE", path, nil, 204, nil)
	if _, err := os.Stat(files[0]); err == nil {
		t.Error("a removed recording is still there")
	}
	c.call("POST", path+"/restore", nil, 204, nil)
	if _, err := os.Stat(files[0]); err != nil {
		t.Error(err)
	}
	var rule Rule
	c.call("POST", "/api/livetv/rules", RuleInput{Title: "Weather & More", ChannelID: bbc.ID}, 201, &rule)
	c.eventually("the series", 10*time.Second, func() bool {
		var l Recordings
		c.call("GET", "/api/livetv/recordings", nil, 200, &l)
		for _, x := range l.Recordings {
			if x.RuleID == rule.ID && x.Status == "scheduled" {
				return true
			}
		}
		return false
	})
	if p.most > 1 {
		t.Errorf("the provider allows one connection and got %d", p.most)
	}

	// Logins never leave the server.
	for _, path := range []string{"/api/livetv/sources", "/api/livetv/links", "/api/livetv/channels", fmt.Sprintf("/api/livetv/channels/%d", bbc.ID)} {
		if _, b := c.do("GET", path, nil); strings.Contains(string(b), "hunter2") || strings.Contains(string(b), url.QueryEscape(p.URL)) {
			t.Errorf("%s has the password", path)
		}
	}
}
