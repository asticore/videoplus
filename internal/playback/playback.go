// Package playback sends video, subtitles and artwork to players.
package playback

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

// Service owns running streams and the artwork and subtitle caches.
type Service struct {
	log      *slog.Logger
	lib      *library.Service
	nodes    *nodes.Registry
	tools    *media.Tools
	streams  string
	images   string
	texts    string
	maxHeavy int
	encoder  func(context.Context) media.H264
	tune     func(context.Context) Tune // nil before UseSettings

	// Download counts a file that is saved instead of played, and may refuse it.
	Download func(ctx context.Context, u auth.User, key string, size int64) error

	mu       sync.Mutex
	sessions map[string]*session

	making [32]sync.Mutex // shared out between cache files by name
}

func New(log *slog.Logger, cache string, lib *library.Service, reg *nodes.Registry, tools *media.Tools) (*Service, error) {
	s := &Service{log: log, lib: lib, nodes: reg, tools: tools, streams: filepath.Join(cache, "streams"), images: filepath.Join(cache, "images"),
		texts: filepath.Join(cache, "subtitles"), maxHeavy: max(2, runtime.NumCPU()/2), encoder: tools.Encoder, sessions: map[string]*session{}}
	if err := os.RemoveAll(s.streams); err != nil { // left over from a crash
		return nil, err
	}
	for _, d := range []string{s.streams, s.images, s.texts} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Request asks how to play an item.
type Request struct {
	Client Client `json:"client"`
	FileID int64  `json:"fileId"` // 0 picks the best version
	// StartMs only matters when the file has to be converted.
	StartMs    int64  `json:"startMs"`
	AudioIndex *int   `json:"audioIndex"`
	MaxHeight  int    `json:"maxHeight"`
	Replaces   string `json:"replaces"` // a session to end first
	// AudioDelayMs plays the sound later, or earlier when below zero.
	AudioDelayMs int  `json:"audioDelayMs"`
	Small        bool `json:"small"` // compress harder, to use less data
}

// Playback says how to play it.
type Playback struct {
	Mode string `json:"mode"` // direct or hls
	URL  string `json:"url"`
	// SessionID is empty for direct play. Ping it at least once a minute.
	SessionID string `json:"sessionId"`
	// StartMs is where the stream begins in the video. Add it to the player's
	// time. It can be a little earlier than what was asked for.
	StartMs    int64             `json:"startMs"`
	DurationMs int64             `json:"durationMs"`
	FileID     int64             `json:"fileId"`
	AudioIndex *int              `json:"audioIndex"`
	Height     int               `json:"height"` // of the original
	Audio      []media.Audio     `json:"audio"`
	Subtitles  []Subtitle        `json:"subtitles"`
	Chapters   []media.Chapter   `json:"chapters"`
	Reason     string            `json:"reason"` // why it is not direct
	Versions   []PlaybackVersion `json:"versions"`
}

type PlaybackVersion struct {
	FileID int64  `json:"fileId"`
	Name   string `json:"name"`
}

type Subtitle struct {
	URL      string `json:"url"` // WebVTT with times from the start of the video
	Language string `json:"language"`
	Title    string `json:"title"`
	Default  bool   `json:"default"`
	Forced   bool   `json:"forced"`
}

// Routes returns the playback endpoints.
func (s *Service) Routes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/items/{id}/playback", Access: httpx.User, Summary: "Start playing. Returns a direct link or a converted stream", Req: Request{}, Resp: Playback{}, Handle: s.handlePlayback},
		{Method: "GET", Path: "/api/items/{id}/image/{kind}", Access: httpx.User, Summary: "Artwork. kind is poster or backdrop", Handle: s.handleImage},
		{Method: "POST", Path: "/api/items/{id}/image/{kind}", Access: httpx.Admin, Summary: "Choose a picture. Send an image file, or JSON with the second of the video to use", Handle: s.handleChoose},
		{Method: "DELETE", Path: "/api/items/{id}/image/{kind}", Access: httpx.Admin, Summary: "Go back to the picture that was found", Handle: s.handleUnchoose},
		{Method: "GET", Path: "/api/files/{id}/stream", Access: httpx.User, Summary: "The original file. Supports ranges. Add ?download=1 to save it", Handle: s.handleFile},
		{Method: "GET", Path: "/api/files/{id}/preview/{seconds}", Access: httpx.User, Summary: "A small picture of one moment, for the seek bar", Handle: s.handlePreview},
		{Method: "GET", Path: "/api/files/{id}/subtitles/{track}", Access: httpx.User, Summary: "A subtitle track as WebVTT", Handle: s.handleSubtitle},
		{Method: "GET", Path: "/api/streams/{session}/{file}", Access: httpx.User, Summary: "Part of a converted stream", Handle: s.handleStream},
		{Method: "POST", Path: "/api/streams/{session}/ping", Access: httpx.User, Summary: "Keep a converted stream alive while paused", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if _, err := s.get(r.PathValue("session"), auth.From(r.Context()).ID); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
		{Method: "DELETE", Path: "/api/streams/{session}", Access: httpx.User, Summary: "End a converted stream. An admin may end anyone's", Handle: s.handleStop},
		{Method: "GET", Path: "/api/streams", Access: httpx.Admin, Summary: "Converted streams that are running", Resp: []Stream{}, Handle: s.handleStreams},
	}
}

// Stream is a converted stream that is running.
type Stream struct {
	ID        string `json:"id"`
	User      string `json:"user"`
	ItemID    int64  `json:"itemId"`
	Title     string `json:"title"` // "" when the admin may not see it
	StartedAt int64  `json:"startedAt"`
}

func (s *Service) handleStreams(w http.ResponseWriter, r *http.Request) error {
	out := []Stream{}
	s.mu.Lock()
	for _, x := range s.sessions {
		out = append(out, Stream{ID: x.id, User: x.name, ItemID: x.item, StartedAt: x.started})
	}
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b Stream) int { return cmp.Compare(a.StartedAt, b.StartedAt) })
	for i := range out {
		if s.lib == nil {
			break
		}
		// An item the admin may not see keeps its title to itself.
		if item, err := s.lib.Item(r.Context(), auth.From(r.Context()), out[i].ItemID); err == nil {
			out[i].Title = item.Title
			if item.ParentTitle != "" {
				out[i].Title = item.ParentTitle + " · " + item.Title
			}
		}
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleStop(w http.ResponseWriter, r *http.Request) error {
	id, u := r.PathValue("session"), auth.From(r.Context())
	if u.Admin() {
		s.endWhere(func(x *session) bool { return x.id == id })
	} else {
		s.end(id, u.ID)
	}
	return httpx.NoContent(w)
}

func (s *Service) end(id string, user int64) {
	if id != "" {
		s.endWhere(func(x *session) bool { return x.id == id && x.user == user })
	}
}

func offline(err error, what string) error {
	switch {
	case errors.Is(err, nodes.ErrOffline):
		return httpx.Unavailable("The computer that has %s is offline.", what)
	case errors.Is(err, os.ErrNotExist):
		return httpx.NotFound("The file for %s is no longer there. Scan the library again.", what)
	}
	return err
}

func (s *Service) handlePlayback(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in Request
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	item, err := s.lib.Item(ctx, u, id)
	if err != nil {
		return err
	}
	files, err := s.lib.Files(ctx, u, id)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return httpx.NotFound("There is no file to play for %s.", item.Title)
	}
	if limit := u.Limits.MaxHeight; limit > 0 && (in.MaxHeight == 0 || in.MaxHeight > limit) {
		in.MaxHeight = limit
	}
	f := best(files, in)
	node, err := s.nodes.Get(f.Location.Node)
	if err != nil {
		return offline(err, item.Title)
	}
	check, _, err := node.Open(ctx, f.Location.Root, f.Location.Rel)
	if err != nil {
		return offline(err, item.Title)
	}
	check.Close()
	s.end(in.Replaces, u.ID)
	names, err := node.ReadDir(ctx, f.Location.Root, dirOf(f.Location.Rel))
	if err != nil {
		s.log.Debug("could not look beside the video", "error", err)
	}
	f.Probe.Audio = append(slices.Clip(f.Probe.Audio), audioBeside(f, names)...)

	pl := adjust(decide(f.Probe, in.Client, in.AudioIndex, in.MaxHeight), f.Probe, in.AudioDelayMs, in.Small)
	out := Playback{Mode: "direct", URL: fmt.Sprintf("/api/files/%d/stream", f.ID), FileID: f.ID, DurationMs: f.Probe.DurationMs,
		Audio: f.Probe.Audio, Chapters: f.Probe.Chapters, Reason: pl.reason, Subtitles: s.subtitles(ctx, node, f, names), Versions: []PlaybackVersion{}}
	if f.Probe.Video != nil {
		out.Height = f.Probe.Video.Height
	}
	if pl.audio != nil {
		out.AudioIndex = &pl.audio.Index
	}
	for _, v := range files {
		out.Versions = append(out.Versions, PlaybackVersion{v.ID, v.Name})
	}
	if pl.direct {
		return httpx.JSON(w, out)
	}
	input, err := node.Input(ctx, f.Location.Root, f.Location.Rel)
	if err != nil {
		return offline(err, item.Title)
	}
	at := time.Duration(max(0, min(in.StartMs, f.Probe.DurationMs-5000))) * time.Millisecond
	if pl.copyVideo && at > 0 {
		if k, err := s.tools.KeyframeBefore(ctx, input, at); err == nil && k <= at {
			at = max(0, k)
		} else {
			pl.copyVideo = false // cannot find where to cut, so convert instead
		}
	}
	if pl.audio != nil && pl.audio.File != "" {
		if pl.beside, err = node.Input(ctx, f.Location.Root, path.Join(dirOf(f.Location.Rel), pl.audio.File)); err != nil {
			return offline(err, item.Title)
		}
	}
	x, err := s.start(ctx, u, item.ID, input, pl, at)
	if err != nil {
		return err
	}
	out.Mode, out.SessionID, out.StartMs = "hls", x.id, at.Milliseconds()
	out.URL = "/api/streams/" + x.id + "/index.m3u8"
	return httpx.JSON(w, out)
}

// best honours a chosen version, then prefers one that plays as it is.
func best(files []library.MediaFile, in Request) library.MediaFile {
	if i := in.AudioIndex; in.FileID == 0 && i != nil && *i >= besideIndex {
		in.FileID = int64((*i - besideIndex) / 100)
	}
	for _, f := range files {
		if f.ID == in.FileID {
			return f
		}
	}
	for _, f := range files {
		if f.Probe.Container != "" && decide(f.Probe, in.Client, in.AudioIndex, in.MaxHeight).direct {
			return f
		}
	}
	return files[0]
}

var contentTypes = map[string]string{
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/mp4", ".webm": "video/webm", ".mkv": "video/x-matroska", ".avi": "video/x-msvideo",
	".ts": "video/mp2t", ".m2ts": "video/mp2t", ".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".m4b": "audio/mp4", ".flac": "audio/flac",
	".ogg": "audio/ogg", ".opus": "audio/ogg", ".wav": "audio/wav",
}

func (s *Service) handleFile(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	f, err := s.lib.File(r.Context(), auth.From(r.Context()), id)
	if err != nil {
		return err
	}
	// The original must not be a way around the account's quality limit.
	if limit := auth.From(r.Context()).Limits.MaxHeight; limit > 0 && f.Probe.Video != nil && f.Probe.Video.Height > limit {
		return httpx.Forbidden("Your account plays video up to %dp.", limit)
	}
	body, info, err := s.nodes.Open(r.Context(), *f.Location)
	if err != nil {
		return offline(err, f.Name)
	}
	defer body.Close()
	if r.URL.Query().Get("download") != "" && r.Method == http.MethodGet {
		if err := s.Download(r.Context(), auth.From(r.Context()), fmt.Sprintf("file:%d", f.ID), info.Size); err != nil {
			return err
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	}
	ct := contentTypes[strings.ToLower(path.Ext(f.Name))]
	if ct == "" {
		ct = "application/octet-stream" // never let a browser guess
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", time.UnixMilli(info.Modified), body)
	return nil
}

var segmentName = regexp.MustCompile(`^(init\.mp4|\d{5,}\.m4s)$`)

func (s *Service) handleStream(w http.ResponseWriter, r *http.Request) error {
	x, err := s.get(r.PathValue("session"), auth.From(r.Context()).ID)
	if err != nil {
		return err
	}
	name := r.PathValue("file")
	w.Header().Set("Cache-Control", "no-store")
	if name == "index.m3u8" {
		raw, err := x.playlist(r.Context())
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, err = w.Write(raw)
		return err
	}
	if !segmentName.MatchString(name) {
		return httpx.NotFound("That was not found.")
	}
	f, err := os.Open(filepath.Join(x.dir, name))
	if err != nil {
		return offline(err, "this stream")
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

// cached returns the path of a cache file, making it first if needed. Two
// requests for the same file make it once.
func (s *Service) cached(dir, name string, build func(tmp string) error) (string, error) {
	final := filepath.Join(dir, name)
	if _, err := os.Stat(final); err == nil {
		return final, nil
	}
	h := fnv.New32a()
	h.Write([]byte(final))
	lock := &s.making[h.Sum32()%uint32(len(s.making))]
	lock.Lock()
	defer lock.Unlock()
	if _, err := os.Stat(final); err == nil {
		return final, nil
	}
	tmp := filepath.Join(dir, "tmp-"+name)
	defer os.Remove(tmp)
	if err := build(tmp); err != nil {
		return "", err
	}
	return final, os.Rename(tmp, final)
}

func (s *Service) handleImage(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	kind := r.PathValue("kind")
	if kind != "poster" && kind != "backdrop" {
		return httpx.NotFound("That was not found.")
	}
	ctx := r.Context()
	item, err := s.lib.Item(ctx, auth.From(ctx), id)
	if err != nil {
		return err
	}
	loc, ok, err := s.lib.Image(ctx, id, kind)
	if err != nil {
		return err
	}
	width := map[string]int{"poster": 480, "backdrop": 1280}[kind]
	if ok {
		file, info, err := s.nodes.Open(ctx, loc)
		if err != nil {
			return offline(err, "this picture")
		}
		file.Close()
		return s.sendImage(w, r, fmt.Sprintf("%d-%s-%d.jpg", id, kind, info.Modified), loc, "scale='min(iw,"+strconv.Itoa(width)+")':-2", 0)
	}
	if kind == "backdrop" {
		return httpx.NotFound("There is no background picture for %s.", item.Title)
	}
	loc, probe, ok, err := s.lib.FirstFile(ctx, id)
	if err != nil {
		return err
	}
	if !ok || probe.Video == nil {
		return httpx.NotFound("There is no picture for %s.", item.Title)
	}
	// A frame from early on, past most opening logos. Tall for posters, wide for
	// episodes, like the cards that show them.
	vf := "scale=480:-2"
	if item.Type != "episode" {
		vf = "crop='min(iw,ih*2/3)':ih,scale=360:-2"
	}
	return s.sendImage(w, r, fmt.Sprintf("%d-frame-%d.jpg", id, probe.DurationMs), loc, vf, time.Duration(probe.DurationMs)*time.Millisecond/8)
}

// previewEvery keeps the number of cached pictures small.
const previewEvery = 10

func (s *Service) handlePreview(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	f, err := s.lib.File(r.Context(), auth.From(r.Context()), id)
	if err != nil {
		return err
	}
	at, err := strconv.ParseInt(r.PathValue("seconds"), 10, 64)
	if err != nil || at < 0 || at*1000 > f.Probe.DurationMs || f.Probe.Video == nil {
		return httpx.NotFound("There is no picture of that moment.")
	}
	at -= at % previewEvery
	return s.sendImage(w, r, fmt.Sprintf("preview-%d-%d-%d.jpg", id, f.Probe.DurationMs, at), *f.Location, "scale=240:-2", time.Duration(at)*time.Second)
}

func (s *Service) sendImage(w http.ResponseWriter, r *http.Request, name string, loc nodes.Location, filter string, at time.Duration) error {
	file, err := s.cached(s.images, name, func(tmp string) error {
		in, err := s.nodes.Input(r.Context(), loc)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		args := []string{}
		if at > 0 {
			args = append(args, "-ss", fmt.Sprintf("%.2f", at.Seconds()))
		}
		return s.tools.Run(ctx, append(args, "-i", in, "-frames:v", "1", "-vf", filter, "-q:v", "4", "-f", "mjpeg", "file:"+tmp)...)
	})
	if err != nil {
		if r.Context().Err() == nil {
			s.log.Debug("could not make a picture", "file", loc.Rel, "error", err)
		}
		return httpx.NotFound("There is no picture for this.")
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=300")
	http.ServeFile(w, r, file)
	return nil
}

var subtitleExts = []string{".srt", ".vtt", ".ass", ".ssa"}

// Sidecars lists subtitle files that belong to a video, such as
// "Heat (1995).en.forced.srt" next to "Heat (1995).mkv".
func Sidecars(names []string, video string) []string {
	base := strings.ToLower(strings.TrimSuffix(video, path.Ext(video)))
	var out []string
	for _, n := range names {
		l := strings.ToLower(n)
		if slices.Contains(subtitleExts, path.Ext(l)) && (strings.HasPrefix(l, base+".") || strings.HasPrefix(l, base+"_")) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

func dirOf(rel string) string {
	if d := path.Dir(rel); d != "." {
		return d
	}
	return ""
}

var audioExts = []string{".m4a", ".mka", ".mp3", ".aac", ".ac3", ".eac3", ".opus", ".flac"}

// besideIndex numbers the tracks beside a video, above any track inside one.
// The file is part of the number, so that best() can find the version it is on.
const besideIndex = 1 << 20

// audioBeside lists audio files named after a video and a language, such as
// "Heat (1995).fr.dub.m4a" next to "Heat (1995).mkv".
func audioBeside(f library.MediaFile, names []string) []media.Audio {
	if f.Probe.Video == nil {
		return nil
	}
	base := strings.TrimSuffix(f.Name, path.Ext(f.Name)) + "."
	names = slices.Sorted(slices.Values(names))
	var out []media.Audio
	for _, n := range names {
		ext := strings.ToLower(path.Ext(n))
		if !slices.Contains(audioExts, ext) || len(n) <= len(base)+len(ext) || !strings.EqualFold(n[:len(base)], base) {
			continue
		}
		lang, title, _ := strings.Cut(n[len(base):len(n)-len(ext)], ".")
		if len(lang) < 2 || len(lang) > 3 || len(out) == 100 {
			continue
		}
		out = append(out, media.Audio{Index: besideIndex + int(f.ID)*100 + len(out), Language: strings.ToLower(lang), Title: strings.TrimSpace(title), Channels: 2, File: n})
	}
	return out
}

func (s *Service) subtitles(ctx context.Context, node nodes.Node, f library.MediaFile, names []string) []Subtitle {
	out := []Subtitle{}
	for i, n := range Sidecars(names, f.Name) {
		sub := Subtitle{URL: fmt.Sprintf("/api/files/%d/subtitles/x%d", f.ID, i)}
		tags := n[len(f.Name)-len(path.Ext(f.Name)) : len(n)-len(path.Ext(n))]
		for _, t := range strings.FieldsFunc(tags, func(r rune) bool { return r == '.' || r == '_' }) {
			switch l := strings.ToLower(t); {
			case l == "forced":
				sub.Forced = true
			case l == "default":
				sub.Default = true
			case sub.Language == "" && (len(l) == 2 || len(l) == 3 || len(l) == 5 && l[2] == '-'):
				sub.Language = t
			default:
				sub.Title = strings.TrimSpace(sub.Title + " " + t)
			}
		}
		out = append(out, sub)
	}
	for _, t := range f.Probe.Subtitles {
		if t.Convertible() {
			out = append(out, Subtitle{URL: fmt.Sprintf("/api/files/%d/subtitles/%d", f.ID, t.Index), Language: t.Language, Title: t.Title, Default: t.Default, Forced: t.Forced})
		}
	}
	return out
}

func (s *Service) handleSubtitle(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	ctx := r.Context()
	f, err := s.lib.File(ctx, auth.From(ctx), id)
	if err != nil {
		return err
	}
	node, err := s.nodes.Get(f.Location.Node)
	if err != nil {
		return offline(err, f.Name)
	}
	track := r.PathValue("track")
	var file string
	if n, side := strings.CutPrefix(track, "x"); side {
		file, err = s.sidecar(ctx, node, f, n)
	} else {
		file, err = s.embedded(ctx, node, f, track)
	}
	if err != nil {
		return offline(err, f.Name)
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeFile(w, r, file)
	return nil
}

func (s *Service) embedded(ctx context.Context, node nodes.Node, f library.MediaFile, track string) (string, error) {
	n, err := strconv.Atoi(track)
	if err != nil || !slices.ContainsFunc(f.Probe.Subtitles, func(t media.Text) bool { return t.Index == n && t.Convertible() }) {
		return "", httpx.NotFound("That subtitle track was not found.")
	}
	return s.cached(s.texts, fmt.Sprintf("%d-%d-%d.vtt", f.ID, f.Size, n), func(tmp string) error {
		in, err := node.Input(ctx, f.Location.Root, f.Location.Rel)
		if err != nil {
			return err
		}
		// Finish even if the viewer leaves, because reading a big file again is slow.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		defer cancel()
		return s.tools.RunLong(ctx, "-i", in, "-map", "0:"+track, "-f", "webvtt", "file:"+tmp)
	})
}

func (s *Service) sidecar(ctx context.Context, node nodes.Node, f library.MediaFile, n string) (string, error) {
	dir := dirOf(f.Location.Rel)
	names, err := node.ReadDir(ctx, f.Location.Root, dir)
	if err != nil {
		return "", err
	}
	list := Sidecars(names, f.Name)
	i, err := strconv.Atoi(n)
	if err != nil || i < 0 || i >= len(list) {
		return "", httpx.NotFound("That subtitle file was not found.")
	}
	src, info, err := node.Open(ctx, f.Location.Root, path.Join(dir, list[i]))
	if err != nil {
		return "", err
	}
	defer src.Close()
	return s.cached(s.texts, fmt.Sprintf("%d-x%d-%d.vtt", f.ID, i, info.Modified), func(tmp string) error {
		raw, err := io.ReadAll(io.LimitReader(src, 20<<20))
		if err != nil {
			return err
		}
		local := tmp + strings.ToLower(path.Ext(list[i]))
		if err := os.WriteFile(local, raw, 0o600); err != nil {
			return err
		}
		defer os.Remove(local)
		args := []string{}
		if !utf8.Valid(raw) && !strings.HasPrefix(string(raw), "\xff\xfe") {
			args = append(args, "-sub_charenc", "CP1252") // the usual one for old files
		}
		return s.tools.Run(ctx, append(args, "-i", "file:"+local, "-f", "webvtt", "file:"+tmp)...)
	})
}
