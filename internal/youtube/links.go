package youtube

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/nodes"
)

// linkLimit stops a pasted profile or playlist from filling the disk.
const linkLimit = "50"

// openSites may be saved to the downloads library that everyone can see. Any
// other site can only be saved to the private area, so that an adult site
// nobody listed never lands in the open.
var openSites = []string{
	"youtube.com", "youtu.be", "tiktok.com", "facebook.com", "fb.watch", "instagram.com",
	"x.com", "twitter.com", "reddit.com", "redd.it", "vimeo.com", "dailymotion.com", "dai.ly",
	"twitch.tv", "soundcloud.com", "streamable.com",
}

const onlyPrivate = "This site can only be saved to the private area."

// Download is one pasted link.
type Download struct {
	ID      int64   `json:"id"`
	URL     string  `json:"url"`
	Title   string  `json:"title"` // of the first file, once downloaded
	Files   int     `json:"files"`
	Status  string  `json:"status"` // queued, downloading, done or failed
	Error   string  `json:"error"`
	Percent float64 `json:"percent"`
}

// DownloadInput is a link to download.
type DownloadInput struct {
	URL     string `json:"url"`
	Private bool   `json:"private"` // into the adult library
}

// checkLink accepts a web address on a named public host, and says whether its
// site may be saved in the open.
func checkLink(raw string) (clean string, open bool, err error) {
	raw = strings.TrimSpace(raw)
	if raw != "" && !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	var host string
	if err == nil {
		host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	}
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || !strings.Contains(host, ".") ||
		net.ParseIP(host) != nil || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") {
		return "", false, httpx.BadRequest("Paste the full web address of a video.")
	}
	open = slices.ContainsFunc(openSites, func(d string) bool { return host == d || strings.HasSuffix(host, "."+d) })
	return u.String(), open, nil
}

// unlocked says whether the account has the private area open right now.
func (s *service) unlocked(ctx context.Context) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM adult_unlocked WHERE user_id = ? AND expires_at > ?)`,
		auth.From(ctx).ID, db.Now()).Scan(&ok)
	return ok, err
}

// mayUse answers a locked account as if the private area did not exist.
func (s *service) mayUse(ctx context.Context, private bool) error {
	if !private {
		return nil
	}
	ok, err := s.unlocked(ctx)
	if err == nil && !ok {
		return httpx.NotFound("There is nothing here.")
	}
	return err
}

// privateFolder is the first folder on this computer of an adult library.
func (s *service) privateFolder(ctx context.Context) (lib int64, root string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT l.id, f.path FROM library_paths f JOIN libraries l ON l.id = f.library_id
		WHERE l.kind = 'adult' AND l.closed = 1 AND f.node_id = ? ORDER BY l.id, f.path LIMIT 1`, nodes.LocalID).Scan(&lib, &root)
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.Conflict("Add a library of the adult kind with a folder on this computer first.")
	}
	return lib, root, err
}

func (s *service) handleLinks(w http.ResponseWriter, r *http.Request) error {
	ctx, private := r.Context(), r.URL.Query().Get("private") == "1"
	if err := s.mayUse(ctx, private); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, url, title, files, status, error FROM youtube_links WHERE private = ? ORDER BY id DESC LIMIT 100`, private)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Download{}
	for rows.Next() {
		var d Download
		if err := rows.Scan(&d.ID, &d.URL, &d.Title, &d.Files, &d.Status, &d.Error); err != nil {
			return err
		}
		s.mu.Lock()
		if s.current == -d.ID {
			d.Percent = s.percent
		}
		s.mu.Unlock()
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleAddLink(w http.ResponseWriter, r *http.Request) error {
	var in DownloadInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if err := s.mayUse(ctx, in.Private); err != nil {
		return err
	}
	c, err := s.saved(ctx)
	if err != nil {
		return err
	}
	if !c.Enabled {
		return httpx.Conflict("Turn downloads on in Settings, YouTube downloads first.")
	}
	link, open, err := checkLink(in.URL)
	if err != nil {
		return err
	}
	lib, root := c.LibraryID, ""
	switch {
	case in.Private:
		lib, root, err = s.privateFolder(ctx)
	case !open:
		err = httpx.BadRequest(onlyPrivate)
	default:
		if root, err = s.folder(ctx, lib); err == nil && root == "" {
			err = httpx.Conflict("The download library is gone. Turn downloads off and on to choose a folder.")
		}
	}
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO youtube_links (url, private, library_id, root, added_at) VALUES (?, ?, ?, ?, ?)`,
		link, in.Private, lib, root, db.Now()); err != nil {
		return err
	}
	s.signal()
	return httpx.NoContent(w)
}

// linkRow finds a link for a route, hiding private ones from locked accounts.
func (s *service) linkRow(r *http.Request) (int64, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return 0, err
	}
	var private bool
	err = s.db.QueryRowContext(r.Context(), `SELECT private FROM youtube_links WHERE id = ?`, id).Scan(&private)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, httpx.NotFound("There is nothing here.")
	}
	if err != nil {
		return 0, err
	}
	return id, s.mayUse(r.Context(), private)
}

func (s *service) handleRetryLink(w http.ResponseWriter, r *http.Request) error {
	id, err := s.linkRow(r)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `UPDATE youtube_links SET status = 'queued', error = '' WHERE id = ? AND status = 'failed'`, id); err != nil {
		return err
	}
	s.signal()
	return httpx.NoContent(w)
}

// handleRemoveLink forgets a link and stops its download. Files stay.
func (s *service) handleRemoveLink(w http.ResponseWriter, r *http.Request) error {
	id, err := s.linkRow(r)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM youtube_links WHERE id = ?`, id); err != nil {
		return err
	}
	s.stop(-id)
	return httpx.NoContent(w)
}

// linkArgs builds yt-dlp's arguments. The address is checked by checkLink and
// follows "--", so it can never be read as an option.
func linkArgs(private bool, deno, ffmpeg, cache, root, link string) []string {
	args := append(baseArgs(deno, ffmpeg, cache),
		"--playlist-end", linkLimit,
		"-P", "home:"+root, "-P", "temp:"+filepath.Join(root, partialDir),
		"-o", "%(extractor_key)s/%(title).120B [%(id).40B].%(ext)s",
		"-S", "res:1080,vcodec:h264,acodec:m4a", "--merge-output-format", "mp4", "--remux-video", "mp4",
	)
	if !private {
		// Nothing a site marks as adult, and no guessing at pages yt-dlp does not
		// know, which could lead anywhere.
		args = append(args, "--match-filters", "age_limit<?18", "--use-extractors", "default,-generic")
	}
	return append(args, "--", link)
}

// nextLink downloads one waiting link. done means nothing is waiting.
func (s *service) nextLink(ctx context.Context) (done bool, err error) {
	var id, lib int64
	var link, root string
	var private bool
	err = s.db.QueryRowContext(ctx, `SELECT id, url, private, library_id, root FROM youtube_links WHERE status = 'queued' ORDER BY id LIMIT 1`).
		Scan(&id, &link, &private, &lib, &root)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	s.current, s.percent, s.cancel = -id, 0, cancel
	s.mu.Unlock()
	notify := func() {
		s.hub.Publish(events.Event{Type: "youtube.download", Audience: events.Admins, Data: -id})
	}
	defer func() {
		s.mu.Lock()
		s.current, s.percent, s.cancel = 0, 0, nil
		s.mu.Unlock()
		notify()
	}()
	res, err := s.db.ExecContext(ctx, `UPDATE youtube_links SET status = 'downloading' WHERE id = ?`, id)
	if err != nil {
		return true, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil // removed meanwhile
	}
	files, derr := s.fetchLink(run, lib, private, link, root, notify)
	if ctx.Err() != nil {
		return true, nil // queued again at the next start
	}
	status, msg, title := "done", "", ""
	switch {
	case derr != nil:
		status, msg = "failed", derr.Error()
	case len(files) == 0 && private:
		status, msg = "failed", "No video was found at this address."
	case len(files) == 0:
		status, msg = "failed", "Nothing was downloaded. If the site marks this as adult, save it to the private area."
	default:
		title = strings.TrimSuffix(path.Base(filepath.ToSlash(files[0])), path.Ext(files[0]))
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE youtube_links SET status = ?, error = ?, title = ?, files = ? WHERE id = ?`, status, msg, title, len(files), id); err != nil {
		return true, err
	}
	// Some files of a playlist can arrive before it fails.
	if len(files) > 0 {
		return false, s.lib.QueueScan(ctx, lib, false)
	}
	return false, nil
}

func (s *service) fetchLink(ctx context.Context, lib int64, private bool, link, root string, notify func()) ([]string, error) {
	// The library may have been removed or changed since the link was added.
	var ok bool
	kind := kindID
	if private {
		kind = "adult"
	}
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM library_paths f JOIN libraries l ON l.id = f.library_id
		WHERE l.id = ? AND l.kind = ? AND f.path = ?)`, lib, kind, root).Scan(&ok); err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("the library for this download is gone. Remove this and add the link again")
	}
	ffmpeg, err := s.media.FFmpeg()
	if err != nil {
		return nil, errors.New("FFmpeg is needed to download videos")
	}
	return s.runYtDlp(ctx, linkArgs(private, s.tools.deno(), ffmpeg, filepath.Join(s.tools.dir, "cache"), root, link), root, notify)
}
