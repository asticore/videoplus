package dubbing

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/nodes"
)

// local only reads files, never playlists that would pull in other addresses.
var local = []string{"-protocol_whitelist", "file"}

func (s *service) run(ctx context.Context, raw json.RawMessage, report jobs.Report) error {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	// The job was made by an admin who could see the file.
	u := auth.User{ID: p.User, Role: "admin", AllLibraries: true}
	f, err := s.lib.File(ctx, u, p.File)
	if err != nil {
		return err
	}
	video, err := s.nodes.Input(ctx, *f.Location)
	if err != nil {
		return err
	}
	videoPath, ok := strings.CutPrefix(video, "file:")
	if !ok {
		return errors.New("the video is not on the main server")
	}
	tmp := filepath.Join(s.data, "dubbing", rand.Text())
	if err := os.MkdirAll(tmp, 0o750); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	in := p.Add
	// source is the ffmpeg input arguments of the new sound.
	var source []string
	track, codec := 0, ""
	switch in.Source {
	case "version":
		from, err := s.lib.File(ctx, u, in.FromFile)
		if err != nil {
			return err
		}
		if in.Track >= len(from.Probe.Audio) {
			return errors.New("that version has no such audio track")
		}
		other, err := s.nodes.Input(ctx, *from.Location)
		if err != nil {
			return err
		}
		source, track, codec = []string{"-i", other}, in.Track, from.Probe.Audio[in.Track].Codec
	case "link":
		report(0.1, "Downloading")
		name, err := s.download(ctx, in.Link, tmp)
		if err != nil {
			return err
		}
		probe, err := s.media.Probe(ctx, "file:"+name, name)
		if err != nil || len(probe.Audio) == 0 {
			return errors.Join(err, errors.New("there is no sound in what that link gave"))
		}
		if !in.Anyway && differ(f.Probe.DurationMs, probe.DurationMs) {
			return fmt.Errorf("the downloaded sound is %s long and the video is %s, so they may not match. Tick Add anyway to use it",
				time.Duration(probe.DurationMs)*time.Millisecond, time.Duration(f.Probe.DurationMs)*time.Millisecond)
		}
		source, codec = append(slices.Clone(local), "-i", "file:"+name), probe.Audio[0].Codec
	case "elevenlabs":
		name, err := s.dub(ctx, f, video, in.Language, tmp, report)
		if err != nil {
			return err
		}
		source = append(slices.Clone(local), "-i", "file:"+name)
	}
	if in.OffsetMs != 0 {
		source = append([]string{"-itsoffset", strconv.FormatFloat(float64(in.OffsetMs)/1000, 'f', 3, 64)}, source...)
	}
	report(0.7, "Saving the track")
	if in.Beside {
		err = s.saveBeside(ctx, f, videoPath, source, track, codec, in)
	} else {
		err = s.saveInside(ctx, f, video, videoPath, source, track, in)
	}
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM dubbing_jobs WHERE file_id = ? AND language = ?`, f.ID, in.Language); err != nil {
		return err
	}
	report(1, "Added")
	return nil
}

func (s *service) record(ctx context.Context, f library.MediaFile, rel, original string, in Add) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO dubbing_changes (file_id, node_id, root, rel, original, beside, language, added_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.Location.Node, f.Location.Root, rel, original, in.Beside, in.Language, db.Now())
	return err
}

// files renames and removes files on the main server, in ways that can be undone.
func (s *service) files() (mover, error) {
	n, err := s.nodes.Get(nodes.LocalID)
	if err != nil {
		return nil, err
	}
	m, ok := n.(mover)
	if !ok {
		return nil, errors.New("this computer cannot change files")
	}
	return m, nil
}

type mover interface {
	Rename(ctx context.Context, root, from, to string) error
	Remove(ctx context.Context, root, rel string) error
}

func dirOf(rel string) string {
	if d := path.Dir(rel); d != "." {
		return d
	}
	return ""
}

func (s *service) saveBeside(ctx context.Context, f library.MediaFile, videoPath string, source []string, track int, codec string, in Add) error {
	dir, root := dirOf(f.Location.Rel), f.Location.Root
	m, err := s.nodes.Get(f.Location.Node)
	if err != nil {
		return err
	}
	have, err := m.ReadDir(ctx, root, dir)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	for _, n := range have {
		taken[strings.ToLower(n)] = true
	}
	n := 1
	for taken[strings.ToLower(sidecarName(f.Name, in.Language, n))] {
		n++
	}
	name := sidecarName(f.Name, in.Language, n)
	hidden := ".videoplus-audio-" + rand.Text() + ".m4a"
	out := filepath.Join(filepath.Dir(videoPath), hidden)
	defer os.Remove(out) // nothing to remove once it has its real name
	args := append(source, "-map", "0:a:"+strconv.Itoa(track), "-vn", "-sn", "-dn", "-map_metadata", "-1")
	if codec == "aac" {
		args = append(args, "-c:a", "copy")
	} else {
		args = append(args, "-c:a", "aac", "-b:a", "256k")
	}
	if err := s.media.RunLong(ctx, append(args, "-metadata:s:a:0", "language="+in.Language, "-f", "ipod", "file:"+out)...); err != nil {
		return err
	}
	mv, err := s.files()
	if err != nil {
		return err
	}
	if err := mv.Rename(ctx, root, join(dir, hidden), join(dir, name)); err != nil {
		return err
	}
	return s.record(ctx, f, join(dir, name), "", in)
}

// saveInside writes a copy of the video with one more track, then swaps it for
// the original, which is kept under a hidden name.
func (s *service) saveInside(ctx context.Context, f library.MediaFile, video, videoPath string, source []string, track int, in Add) error {
	dir, root, ext := dirOf(f.Location.Rel), f.Location.Root, path.Ext(f.Name)
	id := rand.Text()
	made, kept := ".videoplus-audio-new-"+id+ext, ".videoplus-audio-"+id+"-"+f.Name
	if len(kept) > 250 {
		kept = ".videoplus-audio-" + id + ext
	}
	out := filepath.Join(filepath.Dir(videoPath), made)
	defer os.Remove(out) // nothing to remove once it has the video's name
	n := strconv.Itoa(len(f.Probe.Audio))
	args := append([]string{"-i", video}, source...)
	args = append(args, "-map", "0", "-map", "1:a:"+strconv.Itoa(track), "-map_metadata", "0", "-c", "copy",
		"-c:a:"+n, "aac", "-b:a:"+n, "256k", "-metadata:s:a:"+n, "language="+in.Language, "-metadata:s:a:"+n, "title=Added by Video Plus",
		"-disposition:a:"+n, "0", "-max_muxing_queue_size", "2048", "file:"+out)
	if err := s.media.RunLong(ctx, args...); err != nil {
		return err
	}
	probe, err := s.media.Probe(ctx, "file:"+out, out)
	if err != nil || len(probe.Audio) != len(f.Probe.Audio)+1 || differ(probe.DurationMs, f.Probe.DurationMs) && probe.DurationMs < f.Probe.DurationMs {
		return errors.Join(err, errors.New("the new video did not come out right, so the original was kept"))
	}
	mv, err := s.files()
	if err != nil {
		return err
	}
	if err := mv.Rename(ctx, root, f.Location.Rel, join(dir, kept)); err != nil {
		return err
	}
	if err := mv.Rename(ctx, root, join(dir, made), f.Location.Rel); err != nil {
		return errors.Join(err, mv.Rename(ctx, root, join(dir, kept), f.Location.Rel))
	}
	if err := s.record(ctx, f, f.Location.Rel, join(dir, kept), in); err != nil {
		return err
	}
	return s.rescan(ctx, f.ID)
}

func (s *service) rescan(ctx context.Context, file int64) error {
	var lib int64
	if err := s.db.QueryRowContext(ctx, `SELECT library_id FROM files WHERE id = ?`, file).Scan(&lib); err != nil {
		return err
	}
	return s.lib.QueueScan(ctx, lib, false)
}

// download saves what a link points at into dir. A link to a file is fetched as
// it is, and a link to a page goes to yt-dlp, which the YouTube area installs.
func (s *service) download(ctx context.Context, link, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil {
		return "", err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("the link can't be reached: %w", err)
	}
	defer res.Body.Close()
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if kind == "text/html" {
		return s.fromPage(ctx, link, dir)
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the link answered %s", res.Status)
	}
	name := filepath.Join(dir, "source")
	return name, save(name, res.Body)
}

func (s *service) fromPage(ctx context.Context, link, dir string) (string, error) {
	tool := func(name string) string {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		return filepath.Join(s.data, "youtube", "bin", name)
	}
	if _, err := os.Stat(tool("yt-dlp")); err != nil {
		return "", errors.New("that link is a web page. Turn on downloads under Settings, YouTube, to get sound from pages, or use a link to the file itself")
	}
	cmd := exec.CommandContext(ctx, tool("yt-dlp"), "--ignore-config", "--no-playlist", "--no-warnings", "-f", "bestaudio/best",
		"--js-runtimes", "deno:"+tool("deno"), "--cache-dir", filepath.Join(s.data, "youtube", "cache"), "-o", filepath.Join(dir, "source.%(ext)s"), "--", link)
	cmd.WaitDelay = 5 * time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		s.log.Warn("could not download audio", "error", err, "output", string(out[max(0, len(out)-500):]))
		return "", errors.New("that page's video could not be downloaded. The server log has the details")
	}
	found, err := filepath.Glob(filepath.Join(dir, "source.*"))
	if err != nil || len(found) != 1 {
		return "", errors.Join(err, errors.New("nothing was downloaded"))
	}
	return found[0], nil
}

// most is the largest download that is kept.
const most = 100 << 30

func save(name string, from io.Reader) error {
	out, err := os.Create(name)
	if err != nil {
		return err
	}
	defer out.Close()
	n, err := io.Copy(out, io.LimitReader(from, most+1))
	if err != nil {
		return err
	}
	if n > most {
		return errors.New("the download is too large")
	}
	return out.Close()
}

// change is one added track and the file it belongs to.
type change struct {
	id, file            int64
	root, rel, original string
	beside              bool
}

func (s *service) change(r *http.Request) (change, error) {
	var c change
	id, err := httpx.ID(r, "id")
	if err != nil {
		return c, err
	}
	err = s.db.QueryRowContext(r.Context(), `SELECT id, file_id, root, rel, original, beside FROM dubbing_changes WHERE id = ?`, id).
		Scan(&c.id, &c.file, &c.root, &c.rel, &c.original, &c.beside)
	if err != nil {
		return c, err
	}
	// Only someone who can see the file may change it.
	_, err = s.lib.File(r.Context(), auth.From(r.Context()), c.file)
	return c, err
}

// newer reports whether another track went into the same video after this one.
func (s *service) newer(ctx context.Context, c change) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM dubbing_changes WHERE file_id = ? AND id > ? AND NOT beside`, c.file, c.id).Scan(&n)
	return n > 0, err
}

func (s *service) undo(w http.ResponseWriter, r *http.Request) error {
	c, err := s.change(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	mv, err := s.files()
	if err != nil {
		return err
	}
	if c.beside {
		hidden := join(dirOf(c.rel), ".videoplus-audio-"+rand.Text()+path.Ext(c.rel))
		err := mv.Rename(ctx, c.root, c.rel, hidden)
		if err == nil {
			err = mv.Remove(ctx, c.root, hidden)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		if c.original == "" {
			return httpx.Conflict("The original was deleted, so this cannot be undone.")
		}
		later, err := s.newer(ctx, c)
		if err != nil {
			return err
		}
		if later {
			return httpx.Conflict("Undo the tracks that were added after this one first.")
		}
		away := join(dirOf(c.rel), ".videoplus-audio-old-"+rand.Text()+path.Ext(c.rel))
		if err := mv.Rename(ctx, c.root, c.rel, away); err != nil {
			return err
		}
		if err := mv.Rename(ctx, c.root, c.original, c.rel); err != nil {
			return errors.Join(err, mv.Rename(ctx, c.root, away, c.rel))
		}
		if err := mv.Remove(ctx, c.root, away); err != nil {
			s.log.Warn("could not delete the replaced video", "file", away, "error", err)
		}
		if err := s.rescan(ctx, c.file); err != nil {
			return err
		}
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM dubbing_changes WHERE id = ?`, c.id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) deleteOriginal(w http.ResponseWriter, r *http.Request) error {
	c, err := s.change(r)
	if err != nil {
		return err
	}
	if c.original != "" {
		mv, err := s.files()
		if err != nil {
			return err
		}
		if err := mv.Remove(r.Context(), c.root, c.original); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := s.db.ExecContext(r.Context(), `UPDATE dubbing_changes SET original = '' WHERE id = ?`, c.id); err != nil {
			return err
		}
	}
	return httpx.NoContent(w)
}
