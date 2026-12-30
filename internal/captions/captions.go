// Package captions makes subtitles with an AI service the owner connects. It
// only works when someone asks for one video, never by itself.
package captions

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

// Module is on from the start, and does nothing until a service is connected.
var Module = module.Module{
	ID: "captions", Name: "AI subtitles", Description: "Make subtitles with an AI service you connect.", Default: true,
	Init: func(d module.Deps) (module.Parts, error) {
		s := &service{db: d.DB, log: d.Log, lib: d.Library, nodes: d.Nodes, media: d.Media, jobs: d.Jobs,
			dir: filepath.Join(d.Config.DataDir, "captions"), client: &http.Client{Timeout: 15 * time.Minute}}
		return module.Parts{Routes: s.routes(), Jobs: map[string]jobs.Handler{"captions.make": {Run: s.run}}}, nil
	},
}

type service struct {
	db     *sql.DB
	log    *slog.Logger
	lib    *library.Service
	nodes  *nodes.Registry
	media  *media.Tools
	jobs   *jobs.Queue
	dir    string
	client *http.Client
}

const key = "captions.ai"

// Settings point at a service that speaks OpenAI's transcription API, such as
// one running on the owner's own computer.
type Settings struct {
	URL    string `json:"url"` // up to and including /v1
	Model  string `json:"model"`
	Key    string `json:"key"` // never sent back
	HasKey bool   `json:"hasKey"`
}

// Track is subtitles that were made for a file.
type Track struct {
	Language string `json:"language"`
	URL      string `json:"url"`
}

// State is what a player needs.
type State struct {
	Connected bool    `json:"connected"`
	Tracks    []Track `json:"tracks"`
	Working   bool    `json:"working"`
	Error     string  `json:"error"` // of the last try
}

// Make asks for subtitles. Language is the one spoken, or "" to detect it.
type Make struct {
	Language string `json:"language"`
}

type payload struct {
	File     int64  `json:"file"`
	User     int64  `json:"user"`
	Language string `json:"language"`
}

var (
	language  = regexp.MustCompile(`^([a-z]{2,3})?$`)
	trackName = regexp.MustCompile(`^([a-z]{2,3}|auto)\.vtt$`)
	cueTime   = regexp.MustCompile(`(?:(\d+):)?(\d{2}):(\d{2})\.(\d{3})`)
)

func (s *service) settings(ctx context.Context) (Settings, error) {
	c, err := settings.Get(ctx, s.db, key, Settings{Model: "whisper-1"})
	c.HasKey = c.Key != ""
	return c, err
}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/captions/settings", Access: httpx.Admin, Summary: "The AI service that makes subtitles", Resp: Settings{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			c, err := s.settings(r.Context())
			if err != nil {
				return err
			}
			c.Key = ""
			return httpx.JSON(w, c)
		}},
		{Method: "PUT", Path: "/api/captions/settings", Access: httpx.Admin, Summary: "Connect or disconnect the AI service", Req: Settings{}, Handle: s.save},
		{Method: "GET", Path: "/api/captions/files/{id}", Access: httpx.User, Summary: "Subtitles made for a file", Resp: State{}, Handle: s.state},
		{Method: "POST", Path: "/api/captions/files/{id}", Access: httpx.Admin, Summary: "Make subtitles for a file", Req: Make{}, Handle: s.make},
		{Method: "GET", Path: "/api/captions/files/{id}/{track}", Access: httpx.User, Summary: "Made subtitles as WebVTT", Handle: s.serve},
	}
}

func (s *service) save(w http.ResponseWriter, r *http.Request) error {
	var in Settings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	old, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	in.URL = strings.TrimRight(strings.TrimSpace(in.URL), "/")
	if u, err := url.Parse(in.URL); in.URL != "" && (err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "") {
		return httpx.BadRequest("Enter an address that starts with http:// or https://.")
	}
	// The key only ever goes to the address it was typed for.
	if in.Key == "" && in.URL == old.URL {
		in.Key = old.Key
	}
	if in.Model == "" {
		in.Model = "whisper-1"
	}
	in.HasKey = false
	if err := settings.Set(r.Context(), s.db, key, in); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// file is a video this account may see. Private libraries are never sent to an
// AI service.
func (s *service) file(r *http.Request) (library.MediaFile, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return library.MediaFile{}, err
	}
	return s.lib.File(r.Context(), auth.From(r.Context()), id)
}

// folder holds the subtitles of one version of a file.
func (s *service) folder(f library.MediaFile) string {
	return filepath.Join(s.dir, fmt.Sprintf("%d-%d", f.ID, f.Size))
}

func (s *service) state(w http.ResponseWriter, r *http.Request) error {
	f, err := s.file(r)
	if err != nil {
		return err
	}
	c, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	out := State{Connected: c.URL != "", Tracks: []Track{}}
	entries, err := os.ReadDir(s.folder(f))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if trackName.MatchString(e.Name()) {
			out.Tracks = append(out.Tracks, Track{strings.TrimSuffix(e.Name(), ".vtt"), fmt.Sprintf("/api/captions/files/%d/%s", f.ID, e.Name())})
		}
	}
	recent, err := s.jobs.Recent(r.Context(), 100)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(recent, func(j jobs.Job) bool {
		var p payload
		return j.Kind == "captions.make" && json.Unmarshal(j.Payload, &p) == nil && p.File == f.ID
	})
	if i >= 0 {
		out.Working = recent[i].Status == "queued" || recent[i].Status == "running"
		out.Error = recent[i].Error
	}
	return httpx.JSON(w, out)
}

func (s *service) make(w http.ResponseWriter, r *http.Request) error {
	f, err := s.file(r)
	if err != nil {
		return err
	}
	var in Make
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if !language.MatchString(in.Language) {
		return httpx.BadRequest("Use a language code such as en, or leave it empty.")
	}
	c, err := s.settings(r.Context())
	if err != nil {
		return err
	}
	if c.URL == "" {
		return httpx.BadRequest("Connect an AI service first, under Settings, AI subtitles.")
	}
	var private bool
	if err := s.db.QueryRowContext(r.Context(), `SELECT l.owner_id IS NOT NULL FROM files f JOIN libraries l ON l.id = f.library_id WHERE f.id = ?`, f.ID).Scan(&private); err != nil {
		return err
	}
	if private {
		return httpx.Forbidden("Private libraries are not sent to an AI service.")
	}
	if err := s.jobs.Add(r.Context(), "captions.make", strconv.FormatInt(f.ID, 10), payload{f.ID, auth.From(r.Context()).ID, in.Language}); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) serve(w http.ResponseWriter, r *http.Request) error {
	f, err := s.file(r)
	if err != nil {
		return err
	}
	name := r.PathValue("track")
	if !trackName.MatchString(name) {
		return httpx.NotFound("Those subtitles were not found.")
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeFile(w, r, filepath.Join(s.folder(f), name))
	return nil
}

// piece is how much sound goes to the service at once, to stay under its
// upload limit.
const piece = 20 * time.Minute

func (s *service) run(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	c, err := s.settings(ctx)
	if err != nil || c.URL == "" {
		return errors.Join(err, errors.New("no AI service is connected"))
	}
	// The job was made by an admin who could see the file.
	f, err := s.lib.File(ctx, auth.User{ID: p.User, Role: "admin", AllLibraries: true}, p.File)
	if err != nil {
		return err
	}
	node, err := s.nodes.Get(f.Location.Node)
	if err != nil {
		return err
	}
	in, err := node.Input(ctx, f.Location.Root, f.Location.Rel)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "videoplus-captions-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	report(0, "Reading the sound")
	if err := s.media.RunLong(ctx, "-i", in, "-map", "0:a:0", "-vn", "-ac", "1", "-ar", "16000", "-c:a", "aac", "-b:a", "32k",
		"-f", "segment", "-segment_time", strconv.Itoa(int(piece.Seconds())), "-reset_timestamps", "1", filepath.Join(tmp, "%03d.m4a")); err != nil {
		return err
	}
	parts, err := filepath.Glob(filepath.Join(tmp, "*.m4a"))
	if err != nil || len(parts) == 0 {
		return errors.Join(err, errors.New("this file has no sound to listen to"))
	}
	out := "WEBVTT\n"
	for i, part := range parts {
		report(float64(i)/float64(len(parts)), "Writing subtitles")
		text, err := s.transcribe(ctx, c, part, p.Language)
		if err != nil {
			return err
		}
		out += "\n" + shift(text, time.Duration(i)*piece) + "\n"
	}
	if err := os.MkdirAll(s.folder(f), 0o750); err != nil {
		return err
	}
	name := p.Language
	if name == "" {
		name = "auto"
	}
	return os.WriteFile(filepath.Join(s.folder(f), name+".vtt"), []byte(out), 0o640)
}

func (s *service) transcribe(ctx context.Context, c Settings, file, lang string) (string, error) {
	sound, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", filepath.Base(file))
	if err != nil {
		return "", err
	}
	part.Write(sound)
	form.WriteField("model", c.Model)
	form.WriteField("response_format", "vtt")
	if lang != "" {
		form.WriteField("language", lang)
	}
	if err := form.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.URL+"/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("the AI service can't be reached: %w", err)
	}
	defer res.Body.Close()
	text, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the AI service answered %s", res.Status)
	}
	if !bytes.HasPrefix(bytes.TrimPrefix(bytes.TrimSpace(text), []byte("\ufeff")), []byte("WEBVTT")) {
		return "", errors.New("the AI service did not answer with subtitles")
	}
	return string(text), nil
}

// shift drops the header of a WebVTT file and moves its times later.
func shift(vtt string, by time.Duration) string {
	_, cues, _ := strings.Cut(strings.ReplaceAll(vtt, "\r\n", "\n"), "\n\n")
	lines := strings.Split(strings.TrimSpace(cues), "\n")
	for i, l := range lines {
		if !strings.Contains(l, "-->") {
			continue
		}
		lines[i] = cueTime.ReplaceAllStringFunc(l, func(m string) string {
			g := cueTime.FindStringSubmatch(m)
			n := func(v string) time.Duration { x, _ := strconv.Atoi(v); return time.Duration(x) }
			t := by + n(g[1])*time.Hour + n(g[2])*time.Minute + n(g[3])*time.Second + n(g[4])*time.Millisecond
			return fmt.Sprintf("%02d:%02d:%02d.%03d", t/time.Hour, t/time.Minute%60, t/time.Second%60, t/time.Millisecond%1000)
		})
	}
	return strings.Join(lines, "\n")
}
