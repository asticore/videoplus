// Package dubbing adds audio tracks to videos: from another version of the same
// title, from a link, or made by ElevenLabs with the owner's own account. It
// only works when an admin asks for one video.
package dubbing

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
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

//go:embed migrations/*.sql
var migrations embed.FS

const jobKind = "dubbing.add"

// Module is on from the start, and does nothing until an admin asks.
var Module = module.Module{
	ID: "dubbing", Name: "Audio tracks", Description: "Add audio in other languages, or have ElevenLabs dub a video.", Default: true,
	Migrations: sub(),
	Init: func(d module.Deps) (module.Parts, error) {
		s := &service{db: d.DB, log: d.Log, lib: d.Library, nodes: d.Nodes, media: d.Media, jobs: d.Jobs,
			data: d.Config.DataDir, client: &http.Client{}, api: "https://api.elevenlabs.io", poll: 15 * time.Second}
		return module.Parts{Routes: s.routes(), Jobs: map[string]jobs.Handler{jobKind: {Run: s.run}}}, nil
	},
}

func sub() fs.FS {
	f, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // the folder is embedded above
	}
	return f
}

type service struct {
	db     *sql.DB
	log    *slog.Logger
	lib    *library.Service
	nodes  *nodes.Registry
	media  *media.Tools
	jobs   *jobs.Queue
	data   string
	client *http.Client
	api    string // ElevenLabs, changed by tests
	poll   time.Duration
}

const key = "dubbing.elevenlabs"

// Settings hold the owner's ElevenLabs API key.
type Settings struct {
	Key    string `json:"key"` // never sent back
	HasKey bool   `json:"hasKey"`
}

// Add asks for one more audio track on a video file.
type Add struct {
	Source   string `json:"source"`   // "version", "link" or "elevenlabs"
	FromFile int64  `json:"fromFile"` // version: another file of the same title
	Track    int    `json:"track"`    // version: which of its tracks, counting from 0
	Link     string `json:"link"`     // link: to an audio or video file, or a video page
	Language string `json:"language"` // of the new track, such as "fr"
	Beside   bool   `json:"beside"`   // save beside the video instead of inside it
	OffsetMs int    `json:"offsetMs"` // later (or, below 0, earlier) than the picture
	Anyway   bool   `json:"anyway"`   // add it although the lengths differ
}

// Change is a track that was added.
type Change struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"` // of the file that was added or changed
	Language string `json:"language"`
	Beside   bool   `json:"beside"`
	Original bool   `json:"original"` // the old video is still kept
}

// State is what the page needs about one file.
type State struct {
	ElevenLabs bool     `json:"elevenlabs"` // a key is saved
	Changes    []Change `json:"changes"`
	Working    bool     `json:"working"`
	Message    string   `json:"message"`
	Error      string   `json:"error"` // of the last try
}

type payload struct {
	File int64 `json:"file"`
	User int64 `json:"user"`
	Add  Add   `json:"add"`
}

var language = regexp.MustCompile(`^[a-z]{2,3}$`)

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/dubbing/settings", Access: httpx.Admin, Summary: "Whether an ElevenLabs key is saved", Resp: Settings{}, Handle: s.getSettings},
		{Method: "PUT", Path: "/api/dubbing/settings", Access: httpx.Admin, Summary: "Save or remove the ElevenLabs key", Req: Settings{}, Handle: s.saveSettings},
		{Method: "GET", Path: "/api/dubbing/files/{id}", Access: httpx.Admin, Summary: "Audio tracks added to a file", Resp: State{}, Handle: s.state},
		{Method: "POST", Path: "/api/dubbing/files/{id}", Access: httpx.Admin, Summary: "Add an audio track to a file", Req: Add{}, Handle: s.add},
		{Method: "POST", Path: "/api/dubbing/changes/{id}/undo", Access: httpx.Admin, Summary: "Take an added track away again", Handle: s.undo},
		{Method: "DELETE", Path: "/api/dubbing/changes/{id}/original", Access: httpx.Admin, Summary: "Delete the kept original video", Handle: s.deleteOriginal},
	}
}

func (s *service) elevenKey(ctx context.Context) (string, error) {
	c, err := settings.Get(ctx, s.db, key, Settings{})
	return c.Key, err
}

func (s *service) getSettings(w http.ResponseWriter, r *http.Request) error {
	k, err := s.elevenKey(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, Settings{HasKey: k != ""})
}

func (s *service) saveSettings(w http.ResponseWriter, r *http.Request) error {
	var in Settings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if err := settings.Set(r.Context(), s.db, key, Settings{Key: strings.TrimSpace(in.Key)}); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) file(r *http.Request) (library.MediaFile, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return library.MediaFile{}, err
	}
	return s.lib.File(r.Context(), auth.From(r.Context()), id)
}

func (s *service) state(w http.ResponseWriter, r *http.Request) error {
	f, err := s.file(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	k, err := s.elevenKey(ctx)
	if err != nil {
		return err
	}
	out := State{ElevenLabs: k != "", Changes: []Change{}}
	rows, err := s.db.QueryContext(ctx, `SELECT id, rel, language, beside, original <> '' FROM dubbing_changes WHERE file_id = ? ORDER BY id DESC`, f.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c Change
		var rel string
		if err := rows.Scan(&c.ID, &rel, &c.Language, &c.Beside, &c.Original); err != nil {
			return err
		}
		c.Name = path.Base(rel)
		out.Changes = append(out.Changes, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	j, err := s.last(ctx, f.ID)
	if err != nil {
		return err
	}
	if j != nil {
		out.Working = j.Status == "queued" || j.Status == "running"
		out.Message, out.Error = j.Message, j.Error
	}
	return httpx.JSON(w, out)
}

// last is the newest job for a file, if there is a recent one.
func (s *service) last(ctx context.Context, file int64) (*jobs.Job, error) {
	recent, err := s.jobs.Recent(ctx, 100)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(recent, func(j jobs.Job) bool {
		var p payload
		return j.Kind == jobKind && json.Unmarshal(j.Payload, &p) == nil && p.File == file
	})
	if i < 0 {
		return nil, nil
	}
	return &recent[i], nil
}

// versions returns the files that hold the same title as file.
func (s *service) versions(ctx context.Context, file int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT b.file_id FROM item_files a JOIN item_files b ON b.item_id = a.item_id WHERE a.file_id = ? AND b.file_id <> ?`, file, file)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// inside lists the kinds of video that can take another track.
var inside = []string{".mkv", ".mp4", ".m4v", ".mov"}

func (s *service) add(w http.ResponseWriter, r *http.Request) error {
	f, err := s.file(r)
	if err != nil {
		return err
	}
	var in Add
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	switch {
	case f.Probe.Video == nil:
		return httpx.BadRequest("Audio tracks can only be added to videos.")
	case f.Location.Node != nodes.LocalID:
		return httpx.BadRequest("Audio tracks can only be added to videos on the main server.")
	case !language.MatchString(in.Language):
		return httpx.BadRequest("Use a language code such as fr.")
	case !in.Beside && !slices.Contains(inside, strings.ToLower(path.Ext(f.Name))):
		return httpx.BadRequest("A %s file cannot take another track. Save the track beside the video instead.", path.Ext(f.Name))
	}
	switch in.Source {
	case "version":
		others, err := s.versions(ctx, f.ID)
		if err != nil {
			return err
		}
		if !slices.Contains(others, in.FromFile) {
			return httpx.BadRequest("Choose another version of this title.")
		}
		from, err := s.lib.File(ctx, auth.From(ctx), in.FromFile)
		if err != nil {
			return err
		}
		if in.Track < 0 || in.Track >= len(from.Probe.Audio) {
			return httpx.BadRequest("That version has no such audio track.")
		}
		if !in.Anyway && differ(f.Probe.DurationMs, from.Probe.DurationMs) {
			return httpx.Conflict("The two versions are not the same length, so the sound may not match the picture.")
		}
	case "link":
		if !strings.HasPrefix(in.Link, "https://") && !strings.HasPrefix(in.Link, "http://") {
			return httpx.BadRequest("Enter an address that starts with http:// or https://.")
		}
	case "elevenlabs":
		k, err := s.elevenKey(ctx)
		if err != nil {
			return err
		}
		if k == "" {
			return httpx.BadRequest("Add your ElevenLabs key first, under Settings, Audio dubbing.")
		}
		var private bool
		if err := s.db.QueryRowContext(ctx, `SELECT l.owner_id IS NOT NULL OR l.closed FROM files f JOIN libraries l ON l.id = f.library_id WHERE f.id = ?`, f.ID).Scan(&private); err != nil {
			return err
		}
		if private {
			return httpx.Forbidden("Private libraries are not sent to an AI service.")
		}
		if len(f.Probe.Audio) == 0 {
			return httpx.BadRequest("This video has no sound to dub.")
		}
	default:
		return httpx.BadRequest("Choose where the audio comes from.")
	}
	j, err := s.last(ctx, f.ID)
	if err != nil {
		return err
	}
	if j != nil && (j.Status == "queued" || j.Status == "running") {
		return httpx.Conflict("A track is already being added to this file.")
	}
	if err := s.jobs.Add(ctx, jobKind, strconv.FormatInt(f.ID, 10), payload{f.ID, auth.From(ctx).ID, in}); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// differ reports whether two lengths are more than 2 seconds apart.
func differ(a, b int64) bool { return a > 0 && b > 0 && max(a-b, b-a) > 2000 }

// sidecarName is the name of a track saved beside a video, such as
// "Heat (1995).fr.dub.m4a", which the player finds.
func sidecarName(video, lang string, n int) string {
	name := strings.TrimSuffix(video, path.Ext(video)) + "." + lang + ".dub"
	if n > 1 {
		name += strconv.Itoa(n)
	}
	return name + ".m4a"
}

func join(dir, name string) string { return filepath.ToSlash(path.Join(dir, name)) }
