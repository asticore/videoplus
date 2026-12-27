package youtube

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/settings"
)

const (
	downloadsKey = "youtube.downloads"
	maxAttempts  = 3
	trashFor     = 7 * 24 * time.Hour
	trashPrefix  = ".videoplus-trash-"
	partialDir   = ".videoplus-youtube"
)

type saved struct {
	Enabled   bool  `json:"enabled"`
	LibraryID int64 `json:"libraryId"`
}

// Settings says whether downloads are on and whether the tools work.
type Settings struct {
	Enabled bool   `json:"enabled"`
	Folder  string `json:"folder"`
	YtDlp   string `json:"ytdlp"` // version, empty until installed
	Deno    string `json:"deno"`
	Problem string `json:"problem"`
}

// SettingsInput turns downloads on or off.
type SettingsInput struct {
	Enabled bool   `json:"enabled"`
	Folder  string `json:"folder"` // where to put downloads, needed the first time
	Accept  bool   `json:"accept"` // the notice about YouTube's terms and copyright
}

func (s *service) saved(ctx context.Context) (saved, error) {
	return settings.Get(ctx, s.db, downloadsKey, saved{})
}

// folder is where downloads go: the first folder of the download library.
func (s *service) folder(ctx context.Context, lib int64) (string, error) {
	var root string
	err := s.db.QueryRowContext(ctx, `SELECT f.path FROM library_paths f JOIN libraries l ON l.id = f.library_id
		WHERE l.id = ? AND l.kind = ? AND f.node_id = 1 ORDER BY f.path LIMIT 1`, lib, kindID).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return root, err
}

func (s *service) handleSettings(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c, err := s.saved(ctx)
	if err != nil {
		return err
	}
	out := Settings{Enabled: c.Enabled}
	if out.Folder, err = s.folder(ctx, c.LibraryID); err != nil {
		return err
	}
	if s.tools.installed() {
		out.YtDlp, out.Deno = version(ctx, s.tools.ytdlp()), version(ctx, s.tools.deno())
	}
	s.mu.Lock()
	out.Problem = s.problem
	s.mu.Unlock()
	return httpx.JSON(w, out)
}

func (s *service) handleSaveSettings(w http.ResponseWriter, r *http.Request) error {
	var in SettingsInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	c, err := s.saved(ctx)
	if err != nil {
		return err
	}
	if in.Enabled {
		if !in.Accept {
			return httpx.BadRequest("Read and accept the notice first.")
		}
		old, err := s.folder(ctx, c.LibraryID)
		if err != nil {
			return err
		}
		if old == "" || (in.Folder != "" && in.Folder != old) {
			l, err := s.lib.Create(ctx, library.LibraryInput{Name: "YouTube downloads", Kind: kindID, Folders: []library.Folder{{NodeID: nodes.LocalID, Path: in.Folder}}}, nil)
			if err != nil {
				return err
			}
			c.LibraryID = l.ID
		}
	}
	c.Enabled = in.Enabled
	if err := settings.Set(ctx, s.db, downloadsKey, c); err != nil {
		return err
	}
	if !c.Enabled {
		s.stop(0)
	}
	s.signal()
	return s.handleSettings(w, r)
}

func (s *service) handleDownload(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	c, err := s.saved(ctx)
	if err != nil {
		return err
	}
	if !c.Enabled {
		return httpx.Conflict("Turn downloads on in Settings, YouTube first.")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = 'queued', error = '', attempts = 0, retry_at = 0 WHERE id = ? AND status IN ('', 'failed', 'removed')`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.Conflict("That video is already downloaded or waiting.")
	}
	s.signal()
	return httpx.NoContent(w)
}

func (s *service) handleUndownload(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var status string
	if err := s.db.QueryRowContext(ctx, `SELECT status FROM youtube_videos WHERE id = ?`, id).Scan(&status); err != nil {
		return err
	}
	switch status {
	case "done":
		err = s.trash(ctx, id)
	case "queued", "downloading", "failed":
		if _, err = s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = '', error = '' WHERE id = ?`, id); err == nil {
			s.stop(id)
		}
	case "trashed":
		err = s.purge(ctx, `id = ?`, id)
	}
	if err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// stop ends the running download of a video, or any download with id 0.
func (s *service) stop(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil && (id == 0 || id == s.current) {
		s.cancel()
	}
}

func (s *service) cancelSource(ctx context.Context, source int64) {
	s.mu.Lock()
	current := s.current
	s.mu.Unlock()
	var of int64
	if s.db.QueryRowContext(ctx, `SELECT source_id FROM youtube_videos WHERE id = ?`, current).Scan(&of) == nil && of == source {
		s.stop(current)
	}
}

// work does everything that needs the tools or touches downloaded files.
func (s *service) work(ctx context.Context) {
	// Trash and rules also apply while downloads are switched off.
	if err := s.purge(ctx, `trashed_at < ?`, db.Now()-trashFor.Milliseconds()); err != nil && ctx.Err() == nil {
		s.log.Error("could not empty the YouTube trash", "error", err)
	}
	if err := s.applyRules(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("could not apply YouTube keep rules", "error", err)
	}
	c, err := s.saved(ctx)
	if err != nil || !c.Enabled {
		return
	}
	if s.tools.due() {
		err := s.tools.update(ctx)
		if ctx.Err() != nil {
			return
		}
		s.setProblem(err)
		// An old copy still works when only the update check failed.
		if err != nil && !s.tools.installed() {
			return
		}
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = 'queued' WHERE status = 'downloading'`); err != nil {
		return
	}
	for ctx.Err() == nil {
		done, err := s.next(ctx, c)
		if err != nil && ctx.Err() == nil {
			s.log.Error("YouTube download", "error", err)
		}
		if done || err != nil {
			return
		}
	}
}

func (s *service) setProblem(err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
		s.log.Warn("YouTube tools", "error", err)
	}
	s.mu.Lock()
	s.problem = msg
	s.mu.Unlock()
}

type job struct {
	id             int64
	video, channel string
	rules          Rules
	attempts       int
}

// next downloads one queued video. done means nothing is waiting.
func (s *service) next(ctx context.Context, c saved) (done bool, err error) {
	root, err := s.folder(ctx, c.LibraryID)
	if err != nil || root == "" {
		s.setProblem(errors.New("the YouTube download library is gone. Turn downloads off and on to choose a folder"))
		return true, err
	}
	var j job
	r := &j.rules
	err = s.db.QueryRowContext(ctx, `SELECT v.id, v.video_id, s.title, s.quality, s.audio_only, s.subtitles, s.chapters, v.attempts
		FROM youtube_videos v JOIN youtube_sources s ON s.id = v.source_id WHERE v.status = 'queued' AND v.retry_at <= ? ORDER BY v.id LIMIT 1`, db.Now()).
		Scan(&j.id, &j.video, &j.channel, &r.Quality, &r.AudioOnly, &r.Subtitles, &r.Chapters, &j.attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	s.current, s.percent, s.cancel = j.id, 0, cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.current, s.percent, s.cancel = 0, 0, nil
		s.mu.Unlock()
		s.hub.Publish(events.Event{Type: "youtube.download", Audience: events.Admins, Data: j.id})
	}()
	if _, err := s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = 'downloading' WHERE id = ?`, j.id); err != nil {
		return true, err
	}
	rel, derr := s.download(run, root, j)
	switch {
	case ctx.Err() != nil:
		return true, nil // shutting down; it is queued again at the next start
	case derr == nil:
		_, err = s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = 'done', error = '', library_id = ?, root = ?, rel = ? WHERE id = ? AND status = 'downloading'`, c.LibraryID, root, rel, j.id)
		if err == nil {
			err = s.lib.QueueScan(ctx, c.LibraryID, false)
		}
	case run.Err() != nil:
		// Cancelled by a person, who already set the status.
		_, err = s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = '' WHERE id = ? AND status = 'downloading'`, j.id)
	default:
		status := "queued"
		if j.attempts+1 >= maxAttempts {
			status = "failed"
		}
		wait := time.Duration(j.attempts+1) * 10 * time.Minute
		_, err = s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = ?, error = ?, attempts = attempts + 1, retry_at = ? WHERE id = ? AND status = 'downloading'`,
			status, derr.Error(), db.Now()+wait.Milliseconds(), j.id)
	}
	return false, err
}

// downloadArgs never contains anything a person typed: the video id and the
// subtitle languages are both checked against a pattern.
func downloadArgs(r Rules, deno, ffmpeg, cache, dest, video string) []string {
	args := []string{
		"--ignore-config", "--no-playlist", "--no-colors", "--newline", "--progress", "--no-simulate",
		"--progress-template", "download:VP %(progress._percent_str)s",
		"--print", "after_move:VPFILE %(filepath)s",
		"--no-js-runtimes", "--js-runtimes", "deno:" + deno,
		"--cache-dir", cache,
		"--windows-filenames", "--trim-filenames", "180",
		"-P", "home:" + dest, "-P", "temp:" + filepath.Join(filepath.Dir(dest), partialDir),
		"-o", "%(title).150B [%(id)s].%(ext)s",
		"--write-thumbnail", "--convert-thumbnails", "jpg",
		"--embed-metadata",
	}
	if ffmpeg != "" {
		args = append(args, "--ffmpeg-location", ffmpeg)
	}
	if r.AudioOnly {
		args = append(args, "-f", "ba/b", "-x", "--audio-format", "m4a")
	} else {
		// Prefer what browsers and TVs play without converting.
		format := "res,vcodec:h264,acodec:m4a"
		if r.Quality != "best" {
			format = "res:" + r.Quality + ",vcodec:h264,acodec:m4a"
		}
		args = append(args, "-S", format, "--merge-output-format", "mp4")
	}
	if r.Chapters {
		args = append(args, "--embed-chapters")
	}
	if r.Subtitles != "" && !r.AudioOnly {
		args = append(args, "--write-subs", "--sub-langs", r.Subtitles, "--convert-subs", "srt")
	}
	return append(args, "--", "https://www.youtube.com/watch?v="+video)
}

// folderName turns a channel's title into a safe folder name.
func folderName(title string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, title)
	name = strings.Trim(strings.Join(strings.Fields(name), " "), ". ")
	if r := []rune(name); len(r) > 60 {
		name = strings.TrimRight(string(r[:60]), ". ")
	}
	if name == "" {
		return "YouTube"
	}
	return name
}

func (s *service) download(ctx context.Context, root string, j job) (rel string, err error) {
	dest := filepath.Join(root, folderName(j.channel))
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", fmt.Errorf("could not write to the download folder: %w", err)
	}
	ffmpeg, err := s.media.FFmpeg()
	if err != nil {
		return "", errors.New("FFmpeg is needed to download videos")
	}
	cmd := exec.CommandContext(ctx, s.tools.ytdlp(), downloadArgs(j.rules, s.tools.deno(), ffmpeg, filepath.Join(s.tools.dir, "cache"), dest, j.video)...)
	cmd.Env = append(os.Environ(), "DENO_DIR="+filepath.Join(s.tools.dir, "cache", "deno"), "PYTHONIOENCODING=utf-8")
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("could not start yt-dlp: %w", err)
	}
	file, last := "", time.Now()
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		if p, ok := strings.CutPrefix(lines.Text(), "VPFILE "); ok {
			file = p
		} else if p, ok := strings.CutPrefix(lines.Text(), "VP "); ok {
			n, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(p), "%"), 64)
			if err != nil {
				continue
			}
			s.mu.Lock()
			s.percent = n
			s.mu.Unlock()
			if time.Since(last) > time.Second {
				last = time.Now()
				s.hub.Publish(events.Event{Type: "youtube.download", Audience: events.Admins, Data: j.id})
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		return "", errors.New(reason(stderr.String(), err))
	}
	r, err := filepath.Rel(root, file)
	if file == "" || err != nil || !filepath.IsLocal(r) {
		return "", errors.New("yt-dlp finished without saying where the file is")
	}
	return filepath.ToSlash(r), nil
}

// reason picks yt-dlp's own explanation out of what it printed.
func reason(stderr string, err error) string {
	msg := err.Error()
	for line := range strings.Lines(stderr) {
		if m, ok := strings.CutPrefix(strings.TrimSpace(line), "ERROR: "); ok {
			msg = m
		}
	}
	if len(msg) > 300 {
		msg = strings.ToValidUTF8(msg[:300], "")
	}
	return msg
}

// expired lists downloads that the rules of a source would remove.
func (s *service) expired(ctx context.Context, source int64, r Rules) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.id, v.keep,
		EXISTS (SELECT 1 FROM youtube_watched w WHERE w.video_id = v.video_id)
		OR EXISTS (SELECT 1 FROM files f JOIN item_files x ON x.file_id = f.id JOIN progress p ON p.item_id = x.item_id
			WHERE f.library_id = v.library_id AND f.root = v.root AND f.rel = v.rel AND p.completed = 1)
		FROM youtube_videos v WHERE v.source_id = ? AND v.status = 'done' ORDER BY v.published DESC, v.id DESC`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for n := 0; rows.Next(); {
		var id int64
		var keep, watched bool
		if err := rows.Scan(&id, &keep, &watched); err != nil {
			return nil, err
		}
		if keep {
			continue
		}
		n++
		if (r.KeepLast > 0 && n > r.KeepLast) || (r.DeleteWatched && watched) {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

func (s *service) handlePreview(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in Rules
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ids, err := s.expired(r.Context(), id, in)
	if err != nil {
		return err
	}
	out := []Video{}
	for _, v := range ids {
		x := Video{ID: v}
		if err := s.db.QueryRowContext(r.Context(), `SELECT title FROM youtube_videos WHERE id = ?`, v).Scan(&x.Title); err != nil {
			return err
		}
		out = append(out, x)
	}
	return httpx.JSON(w, out)
}

func (s *service) applyRules(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, keep_last, delete_watched FROM youtube_sources WHERE keep_last > 0 OR delete_watched = 1`)
	if err != nil {
		return err
	}
	rules := map[int64]Rules{}
	for rows.Next() {
		var id int64
		var r Rules
		if err := rows.Scan(&id, &r.KeepLast, &r.DeleteWatched); err != nil {
			rows.Close()
			return err
		}
		rules[id] = r
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for source, r := range rules {
		ids, err := s.expired(ctx, source, r)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := s.trash(ctx, id); err != nil {
				s.log.Warn("could not remove a YouTube download", "video", id, "error", err)
			}
		}
	}
	return nil
}

// files is how a downloaded file is renamed and removed: only ever through the
// hidden-name steps that nodes allows.
type files interface {
	Rename(ctx context.Context, root, from, to string) error
	Remove(ctx context.Context, root, rel string) error
}

func (s *service) files() (files, error) {
	n, err := s.nodes.Get(nodes.LocalID)
	if err != nil {
		return nil, err
	}
	f, ok := n.(files)
	if !ok {
		return nil, errors.New("this computer cannot change files")
	}
	return f, nil
}

func hidden(rel string) string {
	dir, file := path.Split(rel)
	return dir + trashPrefix + file
}

type downloaded struct {
	lib       int64
	root, rel string
}

func (s *service) downloaded(ctx context.Context, id int64, status string) (d downloaded, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT library_id, root, rel FROM youtube_videos WHERE id = ? AND status = ?`, id, status).Scan(&d.lib, &d.root, &d.rel)
	return d, err
}

// trash hides a downloaded file. It can be restored until the trash is emptied.
func (s *service) trash(ctx context.Context, id int64) error {
	d, err := s.downloaded(ctx, id, "done")
	if err != nil {
		return err
	}
	f, err := s.files()
	if err != nil {
		return err
	}
	status := "trashed"
	if err := f.Rename(ctx, d.root, d.rel, hidden(d.rel)); err != nil {
		if _, serr := os.Stat(filepath.Join(d.root, filepath.FromSlash(d.rel))); !errors.Is(serr, os.ErrNotExist) {
			return err
		}
		status = "removed" // someone already deleted it
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = ?, trashed_at = ? WHERE id = ?`, status, db.Now(), id); err != nil {
		return err
	}
	return s.lib.QueueScan(ctx, d.lib, false)
}

func (s *service) handleRestore(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	d, err := s.downloaded(ctx, id, "trashed")
	if err != nil {
		return err
	}
	f, err := s.files()
	if err != nil {
		return err
	}
	if err := f.Rename(ctx, d.root, hidden(d.rel), d.rel); err != nil {
		return httpx.Conflict("The file could not be restored: %v", err)
	}
	// Keep it, or the rule that removed it would do so again.
	if _, err := s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = 'done', keep = 1, trashed_at = 0 WHERE id = ?`, id); err != nil {
		return err
	}
	if err := s.lib.QueueScan(ctx, d.lib, false); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// purge deletes trashed files for good.
func (s *service) purge(ctx context.Context, where string, arg any) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, root, rel FROM youtube_videos WHERE status = 'trashed' AND `+where, arg)
	if err != nil {
		return err
	}
	list := map[int64]downloaded{}
	for rows.Next() {
		var id int64
		var d downloaded
		if err := rows.Scan(&id, &d.root, &d.rel); err != nil {
			rows.Close()
			return err
		}
		list[id] = d
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for id, d := range list {
		f, err := s.files()
		if err != nil {
			return err
		}
		rel := hidden(d.rel)
		if err := f.Remove(ctx, d.root, rel); err != nil {
			if _, serr := os.Stat(filepath.Join(d.root, filepath.FromSlash(rel))); !errors.Is(serr, os.ErrNotExist) {
				s.log.Warn("could not delete a trashed download", "file", rel, "error", err)
				continue
			}
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE youtube_videos SET status = 'removed' WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}
