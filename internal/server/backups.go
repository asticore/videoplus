package server

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/backup"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/settings"
)

// ErrRestart ends Run when the server has to start again with other data.
var ErrRestart = errors.New("the server has to start again")

const backupKey = "server.backup"

// BackupSettings say when backups are made and where they go.
type BackupSettings struct {
	Days   int    `json:"days"`   // between automatic backups, 0 for never
	Keep   int    `json:"keep"`   // automatic backups to keep
	Folder string `json:"folder"` // "" for the data folder
}

// Backups is the backup page.
type Backups struct {
	Settings BackupSettings `json:"settings"`
	Folder   string         `json:"folder"` // where they are now
	Files    []backup.File  `json:"files"`
	CanUndo  bool           `json:"canUndo"` // the last restore
}

// Restarting says that the server comes back in a moment with other data.
type Restarting struct {
	Restarting bool `json:"restarting"`
}

type backupJob struct {
	Automatic bool `json:"automatic"`
}

func (s *Server) backupSettings(ctx context.Context) (BackupSettings, string, error) {
	c, err := settings.Get(ctx, s.db, backupKey, BackupSettings{Days: 7, Keep: 3})
	folder := c.Folder
	if folder == "" {
		folder = filepath.Join(s.cfg.DataDir, "backups")
	}
	return c, folder, err
}

func (s *Server) runBackup(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var in backupJob
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	c, folder, err := s.backupSettings(ctx)
	if err != nil {
		return err
	}
	name, err := backup.Create(ctx, s.db, s.cfg.DataDir, folder, Version, in.Automatic, report)
	if err != nil {
		return err
	}
	report(1, name)
	if !in.Automatic {
		return nil
	}
	return backup.Prune(folder, c.Keep)
}

// backupDue queues the automatic backup when it is time.
func (s *Server) backupDue(ctx context.Context) error {
	c, folder, err := s.backupSettings(ctx)
	if err != nil || c.Days == 0 || time.Since(s.tried) < 12*time.Hour {
		return err
	}
	if first, err := s.auth.NeedsSetup(ctx); err != nil || first {
		return err
	}
	list, err := backup.List(folder)
	if err != nil {
		return err
	}
	for _, f := range list {
		if f.Automatic && db.Now()-f.CreatedAt < int64(c.Days)*86_400_000 {
			return nil
		}
	}
	s.tried = time.Now()
	return s.jobs.Add(ctx, "core.backup", "backup", backupJob{Automatic: true})
}

func (s *Server) backupRoutes() []httpx.Route {
	file := func(do func(w http.ResponseWriter, r *http.Request, path string) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			_, folder, err := s.backupSettings(r.Context())
			if err != nil {
				return err
			}
			path, ok := backup.Path(folder, r.PathValue("name"))
			if _, err := os.Stat(path); !ok || err != nil {
				return httpx.NotFound("That backup was not found.")
			}
			return do(w, r, path)
		}
	}
	return []httpx.Route{
		{Method: "GET", Path: "/api/backups", Access: httpx.Admin, Summary: "Backups and when they are made", Resp: Backups{}, Handle: s.handleBackups},
		{Method: "PUT", Path: "/api/backups/settings", Access: httpx.Admin, Summary: "Change when backups are made and where they go", Req: BackupSettings{}, Resp: Backups{}, Handle: s.handleBackupSettings},
		{Method: "POST", Path: "/api/backups", Access: httpx.Admin, Summary: "Make a backup in the background", Handle: func(w http.ResponseWriter, r *http.Request) error {
			if err := s.jobs.Add(r.Context(), "core.backup", "backup", backupJob{}); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
		{Method: "POST", Path: "/api/backups/upload", Access: httpx.Admin, Summary: "Add a backup file, which is the request body", Resp: Backups{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			if _, err := s.receive(r); err != nil {
				return err
			}
			return s.handleBackups(w, r)
		}},
		{Method: "POST", Path: "/api/backups/undo", Access: httpx.Admin, Summary: "Undo the last restore. The server starts again", Resp: Restarting{}, Handle: func(w http.ResponseWriter, _ *http.Request) error {
			if err := backup.StageUndo(s.cfg.DataDir); err != nil {
				return httpx.Conflict("%s", sentence(err))
			}
			return s.restart(w)
		}},
		{Method: "GET", Path: "/api/backups/{name}", Access: httpx.Admin, Summary: "Download a backup", Handle: file(func(w http.ResponseWriter, r *http.Request, path string) error {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(path)}))
			http.ServeFile(w, r, path)
			return nil
		})},
		{Method: "DELETE", Path: "/api/backups/{name}", Access: httpx.Admin, Summary: "Delete a backup", Handle: file(func(w http.ResponseWriter, _ *http.Request, path string) error {
			if err := os.Remove(path); err != nil {
				return err
			}
			return httpx.NoContent(w)
		})},
		{Method: "POST", Path: "/api/backups/{name}/restore", Access: httpx.Admin, Summary: "Go back to a backup. The server starts again", Resp: Restarting{}, Handle: file(func(w http.ResponseWriter, r *http.Request, path string) error {
			return s.restore(w, r, path)
		})},
		{Method: "POST", Path: "/api/setup/restore", Summary: "Instead of creating an account, restore a backup file, which is the request body. From outside the local network, the header X-Setup-Code has the setup code", Resp: Restarting{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			return s.auth.FirstRun(r, r.Header.Get("X-Setup-Code"), func() error {
				path, err := s.receive(r)
				if err != nil {
					return err
				}
				return s.restore(w, r, path)
			})
		}},
	}
}

func (s *Server) receive(r *http.Request) (string, error) {
	_, folder, err := s.backupSettings(r.Context())
	if err != nil {
		return "", err
	}
	name, err := backup.Receive(r.Context(), r.Body, folder)
	if err != nil {
		return "", httpx.BadRequest("%s", sentence(err))
	}
	return filepath.Join(folder, name), nil
}

func (s *Server) restore(w http.ResponseWriter, r *http.Request, path string) error {
	if err := backup.Stage(r.Context(), path, s.cfg.DataDir, func(file string) error { return db.Verify(file, s.sources...) }); err != nil {
		return httpx.BadRequest("The backup was not restored: %v.", err)
	}
	return s.restart(w)
}

// restart answers, and then lets Run end.
func (s *Server) restart(w http.ResponseWriter) error {
	s.end(ErrRestart)
	return httpx.JSON(w, Restarting{true})
}

func (s *Server) end(why error) {
	select {
	case s.again <- why:
	default:
	}
}

func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request) error {
	c, folder, err := s.backupSettings(r.Context())
	if err != nil {
		return err
	}
	list, err := backup.List(folder)
	if err != nil {
		return httpx.Unavailable("The backup folder %s cannot be read.", folder)
	}
	return httpx.JSON(w, Backups{Settings: c, Folder: folder, Files: list, CanUndo: backup.CanUndo(s.cfg.DataDir)})
}

func (s *Server) handleBackupSettings(w http.ResponseWriter, r *http.Request) error {
	var in BackupSettings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.Days < 0 || in.Days > 365 || in.Keep < 1 || in.Keep > 100 {
		return httpx.BadRequest("Keep between 1 and 100 backups, and make one at least once a year.")
	}
	if in.Folder = strings.TrimSpace(in.Folder); in.Folder != "" {
		if !filepath.IsAbs(in.Folder) {
			return httpx.BadRequest("Give the full path of the folder.")
		}
		if rel, err := filepath.Rel(s.cfg.DataDir, in.Folder); err == nil && filepath.IsLocal(rel) {
			return httpx.BadRequest("Choose a folder outside %s, or leave it empty.", s.cfg.DataDir)
		}
		f, err := os.CreateTemp(in.Folder, ".videoplus-")
		if err != nil {
			return httpx.BadRequest("Video Plus cannot write to %s.", in.Folder)
		}
		if err := errors.Join(f.Close(), os.Remove(f.Name())); err != nil {
			return err
		}
	}
	if err := settings.Set(r.Context(), s.db, backupKey, in); err != nil {
		return err
	}
	return s.handleBackups(w, r)
}

func sentence(err error) string {
	t := err.Error()
	return strings.ToUpper(t[:1]) + t[1:] + "."
}
