package jellyfin

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/playback"
)

// profile is what an app says its player can handle.
type profile struct {
	MaxStreamingBitrate int64
	DirectPlayProfiles  []struct{ Container, AudioCodec, VideoCodec, Type string }
	CodecProfiles       []struct {
		Type, Codec, Container      string
		Conditions, ApplyConditions []condition
	}
	SubtitleProfiles []struct{ Format, Method string }
}

type condition struct {
	Condition, Property, Value string
	IsRequired                 bool
}

type playRequest struct {
	MaxStreamingBitrate                 int64
	StartTimeTicks                      int64
	AudioStreamIndex                    *int
	SubtitleStreamIndex                 *int
	MediaSourceId                       string
	DeviceProfile                       *profile
	EnableDirectPlay, EnableTranscoding *bool
}

// aliases are names for the same container.
var aliases = map[string]string{"matroska": "mkv", "m4v": "mp4", "mov": "mp4", "ts": "mpegts", "m2ts": "mpegts", "mpg": "mpeg", "wmv": "asf", "dca": "dts", "srt": "subrip", "vtt": "webvtt"}

func plain(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if a, ok := aliases[name]; ok {
		return a
	}
	return name
}

// covers reports whether a comma-separated list allows a value. An empty list
// allows everything, and one that starts with - lists what is not allowed.
func covers(list, value string) bool {
	if strings.TrimSpace(list) == "" {
		return true
	}
	rest, not := strings.CutPrefix(list, "-")
	for v := range strings.SplitSeq(rest, ",") {
		if plain(v) == plain(value) {
			return !not
		}
	}
	return not
}

// direct reports whether the app can play the file as it is.
func (p *profile) direct(f media.Probe, a *media.Audio) bool {
	if p == nil || f.Container == "" {
		return true // nothing to go by, so let the app try
	}
	kind := "Video"
	if f.Video == nil {
		kind = "Audio"
	}
	ok := false
	for _, d := range p.DirectPlayProfiles {
		ok = ok || strings.EqualFold(d.Type, kind) && covers(d.Container, f.Container) && (f.Video == nil || covers(d.VideoCodec, f.Video.Codec)) && (a == nil || covers(d.AudioCodec, a.Codec))
	}
	if !ok {
		return false
	}
	for _, x := range p.CodecProfiles {
		codec := ""
		switch {
		case strings.EqualFold(x.Type, "Video") && f.Video != nil:
			codec = f.Video.Codec
		case strings.EqualFold(x.Type, "VideoAudio") && f.Video != nil && a != nil, strings.EqualFold(x.Type, "Audio") && f.Video == nil && a != nil:
			codec = a.Codec
		default:
			continue
		}
		if !covers(x.Codec, codec) || !covers(x.Container, f.Container) || !meets(x.ApplyConditions, f, a) {
			continue
		}
		if !meets(x.Conditions, f, a) {
			return false
		}
	}
	return true
}

func meets(list []condition, f media.Probe, a *media.Audio) bool {
	for _, c := range list {
		if have := property(c.Property, f, a); have != "" && !c.holds(have) {
			return false
		}
	}
	return true
}

// property is "" for details we do not read from files.
func property(name string, f media.Probe, a *media.Audio) string {
	positive := func(n int64) string {
		if n <= 0 {
			return ""
		}
		return strconv.FormatInt(n, 10)
	}
	if a != nil && strings.EqualFold(name, "AudioChannels") {
		return positive(int64(a.Channels))
	}
	v := f.Video
	if v == nil {
		return ""
	}
	switch strings.ToLower(name) {
	case "width":
		return positive(int64(v.Width))
	case "height":
		return positive(int64(v.Height))
	case "videobitdepth":
		return positive(int64(v.BitDepth))
	case "videobitrate":
		return positive(f.Bitrate)
	case "videoframerate":
		if v.FPS > 0 {
			return strconv.FormatFloat(v.FPS, 'f', 3, 64)
		}
	case "videoprofile":
		return v.Profile
	case "videorangetype":
		if v.HDR {
			return "HDR10"
		}
		return "SDR"
	}
	return ""
}

func (c condition) holds(have string) bool {
	among := slices.ContainsFunc(strings.Split(c.Value, "|"), func(v string) bool { return strings.EqualFold(strings.TrimSpace(v), have) })
	h, err1 := strconv.ParseFloat(have, 64)
	w, err2 := strconv.ParseFloat(c.Value, 64)
	numbers := err1 == nil && err2 == nil
	switch strings.ToLower(c.Condition) {
	case "equals", "equalsany":
		return among || numbers && h == w
	case "notequals":
		return !among && !(numbers && h == w)
	case "lessthanequal":
		return !numbers || h <= w
	case "greaterthanequal":
		return !numbers || h >= w
	}
	return true
}

// delivery is how the app wants a subtitle track.
func (p *profile) delivery(codec string, text, external, direct bool) (method, format string) {
	if p == nil {
		if text {
			return "External", "vtt"
		}
		return "Embed", ""
	}
	has := func(method string, codecs ...string) string {
		for _, x := range p.SubtitleProfiles {
			for _, c := range codecs {
				if strings.EqualFold(x.Method, method) && covers(x.Format, c) {
					return c
				}
			}
		}
		return ""
	}
	if direct && !external && has("Embed", codec) != "" {
		return "Embed", ""
	}
	if text {
		if f := has("External", "vtt", "srt"); f != "" {
			return "External", f
		}
		if !direct && has("Hls", "vtt") != "" {
			return "Hls", "vtt"
		}
		return "External", "vtt"
	}
	if direct && !external {
		return "Embed", "" // a picture track cannot be sent on its own, but it is in the file
	}
	return "Drop", ""
}

// height is the tallest picture that fits a bitrate, by the core's own limits.
// 0 keeps the original.
func height(bitrate int64) int {
	switch {
	case bitrate <= 0 || bitrate >= 20_000_000:
		return 0
	case bitrate >= 8_000_000:
		return 1080
	case bitrate >= 4_000_000:
		return 720
	}
	return 480
}

func least(a, b int64) int64 {
	if a <= 0 || b > 0 && b < a {
		return b
	}
	return a
}

func (s *service) playbackInfo(c *call) error {
	var in playRequest
	if c.r.Method == http.MethodPost {
		if err := c.body(&in); err != nil {
			return err
		}
	}
	// The older form sends the same things in the address.
	if v, err := strconv.ParseInt(c.get("maxStreamingBitrate"), 10, 64); err == nil && in.MaxStreamingBitrate == 0 {
		in.MaxStreamingBitrate = v
	}
	if v, err := strconv.ParseInt(c.get("startTimeTicks"), 10, 64); err == nil && in.StartTimeTicks == 0 {
		in.StartTimeTicks = v
	}
	if v, err := strconv.Atoi(c.get("audioStreamIndex")); err == nil && in.AudioStreamIndex == nil {
		in.AudioStreamIndex = &v
	}
	if v, err := strconv.Atoi(c.get("subtitleStreamIndex")); err == nil && in.SubtitleStreamIndex == nil {
		in.SubtitleStreamIndex = &v
	}
	if in.MediaSourceId == "" {
		in.MediaSourceId = c.get("mediaSourceId")
	}
	item, err := s.viewer(c, c.path[0])
	if err != nil {
		return err
	}
	ctx := c.r.Context()
	files, err := s.Library.Files(ctx, c.user, item.ID)
	if err != nil {
		return err
	}
	bitrate := in.MaxStreamingBitrate
	if in.DeviceProfile != nil {
		bitrate = least(bitrate, in.DeviceProfile.MaxStreamingBitrate)
	}
	session := strings.ToLower(rand.Text())
	id := s.id(idItem, item.ID)
	sources := []MediaSource{}
	for n, f := range files {
		src := s.source(id, f, n == 0)
		if in.MediaSourceId != "" && !s.same(in.MediaSourceId, src, item.ID) {
			continue
		}
		var track *media.Audio
		if i := slices.IndexFunc(f.Probe.Audio, func(a media.Audio) bool { return in.AudioStreamIndex != nil && a.Index == *in.AudioStreamIndex }); i >= 0 {
			track = &f.Probe.Audio[i]
			src.DefaultAudioStreamIndex = &track.Index
		} else {
			track = defaultAudio(f.Probe.Audio)
		}
		if in.SubtitleStreamIndex != nil {
			src.DefaultSubtitleStreamIndex = in.SubtitleStreamIndex
		}
		direct := in.DeviceProfile.direct(f.Probe, track) && (bitrate <= 0 || f.Probe.Bitrate <= bitrate) && (in.EnableDirectPlay == nil || *in.EnableDirectPlay)
		src.SupportsDirectPlay, src.SupportsDirectStream = direct, direct
		src.SupportsTranscoding = (in.EnableTranscoding == nil || *in.EnableTranscoding) && f.Probe.Container != "" && f.Probe.DurationMs > 0
		if err := s.sidecars(c, item, &src); err != nil {
			return err
		}
		hls := false
		for i := range src.MediaStreams {
			t := &src.MediaStreams[i]
			if t.Type != "Subtitle" {
				continue
			}
			var format string
			t.DeliveryMethod, format = in.DeviceProfile.delivery(t.Codec, t.IsTextSubtitleStream, t.IsExternal, direct)
			hls = hls || t.DeliveryMethod == "Hls"
			if t.DeliveryMethod == "External" {
				no := false
				t.IsExternalUrl = &no
				t.DeliveryUrl = fmt.Sprintf("/Videos/%s/%s/Subtitles/%d/0/Stream.%s?ApiKey=%s", id, src.Id, t.Index, format, url.QueryEscape(c.token))
			}
		}
		if !direct && src.SupportsTranscoding {
			q := url.Values{"MediaSourceId": {src.Id}, "PlaySessionId": {session}, "ApiKey": {c.token}, "StartTimeTicks": {strconv.FormatInt(in.StartTimeTicks, 10)}}
			if track != nil {
				q.Set("AudioStreamIndex", strconv.Itoa(track.Index))
			}
			if h := height(bitrate); h > 0 {
				q.Set("MaxHeight", strconv.Itoa(h))
			}
			if hls {
				q.Set("SubtitleMethod", "Hls")
			}
			src.TranscodingUrl = "/Videos/" + id + "/master.m3u8?" + q.Encode()
			src.TranscodingSubProtocol, src.TranscodingContainer = "hls", "mp4"
		}
		sources = append(sources, src)
	}
	if len(sources) == 0 {
		return httpx.JSON(c.w, object{"MediaSources": sources, "PlaySessionId": session, "ErrorCode": "NoCompatibleStream"})
	}
	return httpx.JSON(c.w, object{"MediaSources": sources, "PlaySessionId": session})
}

// same reports whether an app means this version. Asking for the item itself
// means its first version.
func (s *service) same(id string, src MediaSource, item int64) bool {
	kind, n := s.parse(id)
	return kind == idFile && n == src.file.ID || kind == idItem && n == item && src.Id == s.id(idItem, item)
}

// sidecars adds subtitle files next to the video. The core finds them when it is
// asked to play, which also tells us now if the file cannot be opened.
func (s *service) sidecars(c *call, item library.Item, src *MediaSource) error {
	p := src.file.Probe
	in := playback.Request{FileID: src.file.ID, Client: playback.Client{Containers: []string{p.Container}}}
	if p.Video != nil {
		in.Client.Video = []string{p.Video.Codec}
	}
	for _, a := range p.Audio {
		in.Client.Audio = append(in.Client.Audio, a.Codec)
	}
	if len(p.Audio) > 0 {
		in.AudioIndex = &p.Audio[0].Index
	}
	if p.Video != nil && p.Video.Codec == "h264" && p.Video.BitDepth > 8 {
		return nil // the core would start converting it only to answer this
	}
	var out playback.Playback
	if err := s.core(c.r.Context(), c.r, c.token, "POST", fmt.Sprintf("/api/items/%d/playback", item.ID), in, &out); err != nil {
		return err
	}
	if out.SessionID != "" {
		s.endCore(c.token, out.SessionID)
	}
	next := lastIndex(p) + 1
	for _, t := range out.Subtitles {
		n, side := strings.CutPrefix(path.Base(t.URL), "x")
		i, err := strconv.Atoi(n)
		if !side || err != nil {
			continue
		}
		src.MediaStreams = append(src.MediaStreams, MediaStream{Type: "Subtitle", Codec: "webvtt", Language: t.Language, Title: t.Title, Index: next + i, IsDefault: t.Default,
			IsForced: t.Forced, IsExternal: true, IsTextSubtitleStream: true, SupportsExternalStream: true, VideoRange: "Unknown", VideoRangeType: "Unknown", AudioSpatialFormat: "None",
			DisplayTitle: label(t.Title, t.Language, "External")})
	}
	return nil
}

// lastIndex is the highest track number in the file. Subtitle files next to the
// video are numbered after it.
func lastIndex(p media.Probe) int {
	last := 0
	if p.Video != nil {
		last = p.Video.Index
	}
	for _, a := range p.Audio {
		last = max(last, a.Index)
	}
	for _, t := range p.Subtitles {
		last = max(last, t.Index)
	}
	return last
}

// chosen finds the version a request is about.
func (s *service) chosen(c *call, source string) (library.Item, library.MediaFile, error) {
	item, err := s.viewer(c, c.path[0])
	if err != nil {
		return item, library.MediaFile{}, err
	}
	files, err := s.Library.Files(c.r.Context(), c.user, item.ID)
	if err != nil {
		return item, library.MediaFile{}, err
	}
	kind, n := s.parse(source)
	for _, f := range files {
		if kind == idFile && f.ID == n {
			return item, f, nil
		}
	}
	if len(files) == 0 || kind == idFile {
		return item, library.MediaFile{}, httpx.NotFound("There is no file to play for %s.", item.Title)
	}
	return item, files[0], nil
}

// file answers Videos/{id}/stream, Videos/{id}/master.m3u8 and downloads.
func (s *service) file(c *call) error {
	name := "stream"
	if len(c.path) > 1 {
		name = strings.ToLower(c.path[1])
	}
	source := c.get("mediaSourceId")
	switch {
	case name == "master.m3u8" || name == "main.m3u8":
		return s.playlist(c, name == "master.m3u8")
	case name != "stream" && !strings.HasPrefix(name, "stream."):
		return httpx.NotFound("That was not found.")
	}
	_, f, err := s.chosen(c, source)
	if err != nil {
		return err
	}
	at := fmt.Sprintf("/api/files/%d/stream", f.ID)
	if strings.HasSuffix(strings.ToLower(c.r.URL.Path), "/download") {
		at += "?download=1"
	}
	return s.pass(c, at)
}

func (s *service) image(c *call) error {
	item, err := s.viewer(c, c.path[0])
	if err != nil {
		return err
	}
	kind := map[string]string{"primary": "poster", "backdrop": "backdrop", "thumb": "backdrop", "art": "backdrop"}[strings.ToLower(c.path[1])]
	if kind == "" || len(c.path) > 2 && c.path[2] != "0" {
		return httpx.NotFound("There is no picture for this.")
	}
	return s.pass(c, fmt.Sprintf("/api/items/%d/image/%s", item.ID, kind))
}

func (s *service) subtitle(c *call) error {
	_, f, err := s.chosen(c, c.path[1])
	if err != nil {
		return err
	}
	index, err := strconv.Atoi(c.path[2])
	if err != nil {
		return httpx.NotFound("That was not found.")
	}
	track := strconv.Itoa(index)
	if n := index - lastIndex(f.Probe) - 1; n >= 0 {
		track = fmt.Sprintf("x%d", n)
	}
	core := fmt.Sprintf("/api/files/%d/subtitles/%s", f.ID, track)
	switch name := strings.ToLower(c.path[len(c.path)-1]); name {
	case "stream.vtt", "stream.webvtt":
		return s.pass(c, core)
	case "stream.srt", "stream.subrip":
		a, err := s.raw(c.r.Context(), c.r, c.token, "GET", core, nil)
		if err != nil {
			return err
		}
		if a.status != http.StatusOK {
			return httpx.NotFound("That subtitle track was not found.")
		}
		c.w.Header().Set("Content-Type", "application/x-subrip; charset=utf-8")
		c.w.Header().Set("Cache-Control", "private, no-cache")
		_, err = c.w.Write(srt(a.String()))
		return err
	case "subtitles.m3u8":
		sec := max(1, (f.Probe.DurationMs+999)/1000)
		c.w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, err := fmt.Fprintf(c.w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXTINF:%d,\n0/Stream.vtt?ApiKey=%s\n#EXT-X-ENDLIST\n", sec, sec, url.QueryEscape(c.token))
		return err
	}
	return httpx.NotFound("Subtitles are only available as vtt and srt.")
}

var cue = regexp.MustCompile(`^((?:\d+:)?\d\d:\d\d)\.(\d{3}) --> ((?:\d+:)?\d\d:\d\d)\.(\d{3})`)

// srt turns WebVTT into SubRip, which some players want.
func srt(vtt string) []byte {
	var b strings.Builder
	n := 0
	hours := func(t string) string {
		if strings.Count(t, ":") == 1 {
			return "00:" + t
		}
		return t
	}
	for block := range strings.SplitSeq(strings.ReplaceAll(vtt, "\r\n", "\n"), "\n\n") {
		lines := strings.Split(strings.Trim(block, "\n"), "\n")
		at := slices.IndexFunc(lines, cue.MatchString)
		if at < 0 {
			continue
		}
		m := cue.FindStringSubmatch(lines[at])
		n++
		fmt.Fprintf(&b, "%d\n%s,%s --> %s,%s\n%s\n\n", n, hours(m[1]), m[2], hours(m[3]), m[4], strings.Join(lines[at+1:], "\n"))
	}
	return []byte(b.String())
}

// report saves where someone is. Apps send it every few seconds.
func (s *service) report(stopped bool) func(*call) error {
	return func(c *call) error {
		var in struct {
			ItemId, PlaySessionId string
			PositionTicks         int64
			Failed                bool
		}
		if err := c.body(&in); err != nil {
			return err
		}
		if stopped {
			s.endStream(c, in.PlaySessionId)
		} else {
			s.touch(c, in.PlaySessionId)
		}
		kind, id := s.parse(in.ItemId)
		// Many apps report 0 before they jump to where someone left off.
		if kind != idItem || in.PositionTicks <= 0 || in.Failed {
			return done(c)
		}
		if err := s.saveProgress(c, id, in.PositionTicks/ticks); err != nil {
			return err
		}
		return done(c)
	}
}

func (s *service) keepAlive(c *call) error {
	s.touch(c, c.get("playSessionId"))
	return done(c)
}

func (s *service) stopEncoding(c *call) error {
	s.endStream(c, c.get("playSessionId"))
	return done(c)
}

func (s *service) endCore(token, id string) {
	if id == "" {
		return
	}
	// The app may hang up, and the conversion still has to stop.
	if err := s.core(context.Background(), nil, token, "DELETE", "/api/streams/"+id, nil, nil); err != nil {
		s.Log.Debug("could not end a stream", "error", err)
	}
}
