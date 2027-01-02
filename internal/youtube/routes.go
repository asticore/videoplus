package youtube

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
)

// Rules say what to download from a source and what to remove again.
type Rules struct {
	AutoDownload  bool   `json:"autoDownload"` // download videos as they appear
	Quality       string `json:"quality"`      // best, 2160, 1440, 1080, 720 or 480
	AudioOnly     bool   `json:"audioOnly"`
	Subtitles     string `json:"subtitles"` // languages such as en,de
	Chapters      bool   `json:"chapters"`
	KeepLast      int    `json:"keepLast"`      // 0 keeps everything
	DeleteWatched bool   `json:"deleteWatched"` // once anyone has watched it

	// Which new videos to download. Words are separated by commas.
	OnlyWords string `json:"onlyWords"` // the title has one of these
	NotWords  string `json:"notWords"`  // and none of these
	NoShorts  bool   `json:"noShorts"`
	Since     int64  `json:"since"` // published from then on, in milliseconds
}

// Source is a followed channel or playlist, or the list of single saved videos.
type Source struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Kids  bool   `json:"kids"` // children and guests may see it
	Rules Rules  `json:"rules"`
	Error string `json:"error"`
	New   int    `json:"new"` // videos found since you last looked
}

// Video is one video of a source.
type Video struct {
	ID        int64   `json:"id"`
	SourceID  int64   `json:"sourceId"`
	Source    string  `json:"source"`
	VideoID   string  `json:"videoId"`
	Title     string  `json:"title"`
	Published int64   `json:"published"`
	Short     bool    `json:"short"`
	New       bool    `json:"new"`
	Watched   bool    `json:"watched"`
	Keep      bool    `json:"keep"`
	Status    string  `json:"status"` // "", queued, downloading, done, failed, trashed or removed
	Error     string  `json:"error"`
	Percent   float64 `json:"percent"`
	ItemID    int64   `json:"itemId"` // the downloaded title in your library, or 0
}

// AddInput is a pasted address.
type AddInput struct {
	URL  string `json:"url"`
	Kids bool   `json:"kids"`
}

// SourceInput changes a source. Rules are only used from admins.
type SourceInput struct {
	Kids  bool  `json:"kids"`
	Rules Rules `json:"rules"`
}

// VideoInput changes a video. Fields that are left out stay as they are.
type VideoInput struct {
	Watched *bool `json:"watched"`
	Keep    *bool `json:"keep"`
}

// ManyInput changes many videos at once.
type ManyInput struct {
	IDs      []int64 `json:"ids"`
	Watched  *bool   `json:"watched"`
	Keep     *bool   `json:"keep"`     // for adults
	Download bool    `json:"download"` // for admins
}

var languagesRe = regexp.MustCompile(`^[A-Za-z0-9-]+(,[A-Za-z0-9-]+)*$`)

func words(s string) []string {
	var out []string
	for _, w := range strings.Split(strings.ToLower(s), ",") {
		if w = strings.TrimSpace(w); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// wants says whether the rules let a new video be downloaded.
func (r Rules) wants(e entry) bool {
	title := strings.ToLower(e.Title)
	has := func(w string) bool { return strings.Contains(title, w) }
	only := words(r.OnlyWords)
	return (len(only) == 0 || slices.ContainsFunc(only, has)) && !slices.ContainsFunc(words(r.NotWords), has) && !(r.NoShorts && e.Short) && e.Published >= r.Since
}

func (r *Rules) check() error {
	switch r.Quality {
	case "":
		r.Quality = "1080"
	case "best", "2160", "1440", "1080", "720", "480":
	default:
		return httpx.BadRequest("Choose a quality from the list.")
	}
	if r.Subtitles != "" && !languagesRe.MatchString(r.Subtitles) {
		return httpx.BadRequest("Write subtitle languages like en,de.")
	}
	if r.KeepLast < 0 || r.KeepLast > 10000 {
		return httpx.BadRequest("Keep between 0 and 10000 videos.")
	}
	return nil
}

func (s *service) routes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/youtube/sources", Access: httpx.User, Summary: "Followed channels and playlists", Resp: []Source{}, Handle: s.handleSources},
		{Method: "POST", Path: "/api/youtube/sources", Access: httpx.User, Summary: "Follow a channel or playlist, or save a video", Req: AddInput{}, Resp: Source{}, Handle: s.handleAdd},
		{Method: "PUT", Path: "/api/youtube/sources/{id}", Access: httpx.User, Summary: "Change who sees a source and its download rules", Req: SourceInput{}, Handle: s.handleSource},
		{Method: "DELETE", Path: "/api/youtube/sources/{id}", Access: httpx.Admin, Summary: "Stop following. Downloaded files stay", Handle: s.handleRemove},
		{Method: "POST", Path: "/api/youtube/sources/{id}/preview", Access: httpx.Admin, Summary: "Which downloads these rules would remove now", Req: Rules{}, Resp: []Video{}, Handle: s.handlePreview},
		{Method: "GET", Path: "/api/youtube/links", Access: httpx.Admin, Summary: "Downloads of pasted links. Query: private=1", Resp: []Download{}, Handle: s.handleLinks},
		{Method: "POST", Path: "/api/youtube/links", Access: httpx.Admin, Summary: "Download a link from any site", Req: DownloadInput{}, Handle: s.handleAddLink},
		{Method: "POST", Path: "/api/youtube/links/{id}/retry", Access: httpx.Admin, Summary: "Try a failed link again", Handle: s.handleRetryLink},
		{Method: "DELETE", Path: "/api/youtube/links/{id}", Access: httpx.Admin, Summary: "Forget a link. Downloaded files stay", Handle: s.handleRemoveLink},
		{Method: "GET", Path: "/api/youtube/search", Access: httpx.User, Summary: "Search YouTube. Query: q", Resp: []Found{}, Handle: s.handleSearch},
		{Method: "POST", Path: "/api/youtube/refresh", Access: httpx.User, Summary: "Check for new videos now", Handle: s.handleRefresh},
		{Method: "GET", Path: "/api/youtube/videos", Access: httpx.User, Summary: "Videos. Query: source, status (downloads, done, failed, none), search, watched (yes, no), shorts (yes, no), sort (newest, oldest, title, found), offset", Resp: []Video{}, Handle: s.handleVideos},
		{Method: "POST", Path: "/api/youtube/videos/many", Access: httpx.User, Summary: "Mark many videos, or download them", Req: ManyInput{}, Handle: s.handleMany},
		{Method: "GET", Path: "/api/youtube/videos/{id}", Access: httpx.User, Summary: "One video", Resp: Video{}, Handle: s.handleVideo},
		{Method: "PUT", Path: "/api/youtube/videos/{id}", Access: httpx.User, Summary: "Mark watched or keep", Req: VideoInput{}, Handle: s.handleUpdateVideo},
		{Method: "POST", Path: "/api/youtube/seen", Access: httpx.User, Summary: "Clear the new video marks", Handle: s.handleSeen},
		{Method: "POST", Path: "/api/youtube/videos/{id}/download", Access: httpx.Admin, Summary: "Download a video", Handle: s.handleDownload},
		{Method: "DELETE", Path: "/api/youtube/videos/{id}/download", Access: httpx.Admin, Summary: "Cancel a download, or remove the file so it can be restored until you delete it for good", Handle: s.handleUndownload},
		{Method: "POST", Path: "/api/youtube/videos/{id}/restore", Access: httpx.Admin, Summary: "Restore a removed download", Handle: s.handleRestore},
		{Method: "GET", Path: "/api/youtube/settings", Access: httpx.Admin, Summary: "Download settings and tool versions", Resp: Settings{}, Handle: s.handleSettings},
		{Method: "PUT", Path: "/api/youtube/settings", Access: httpx.Admin, Summary: "Turn downloads on or off", Req: SettingsInput{}, Resp: Settings{}, Handle: s.handleSaveSettings},
	}
}

func adult(u auth.User) bool { return u.Admin() || u.Role == auth.RoleMember }

// visible limits a query on youtube_sources s to what the person may see.
func visible(u auth.User) string {
	if adult(u) {
		return "1"
	}
	return "s.kids = 1"
}

const sourceColumns = `s.id, s.kind, s.title, s.kids, s.auto_download, s.quality, s.audio_only, s.subtitles, s.chapters, s.keep_last, s.delete_watched, s.only_words, s.not_words, s.no_shorts, s.since, s.last_error`

func scanSource(row interface{ Scan(...any) error }, extra ...any) (Source, error) {
	var x Source
	r := &x.Rules
	err := row.Scan(append([]any{&x.ID, &x.Kind, &x.Title, &x.Kids, &r.AutoDownload, &r.Quality, &r.AudioOnly, &r.Subtitles, &r.Chapters, &r.KeepLast, &r.DeleteWatched, &r.OnlyWords, &r.NotWords, &r.NoShorts, &r.Since, &x.Error}, extra...)...)
	return x, err
}

func (s *service) source(ctx context.Context, u auth.User, id int64) (Source, error) {
	return scanSource(s.db.QueryRowContext(ctx, `SELECT `+sourceColumns+` FROM youtube_sources s WHERE s.id = ? AND `+visible(u), id))
}

func (s *service) handleSources(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	rows, err := s.db.QueryContext(r.Context(), `SELECT `+sourceColumns+`,
		(SELECT count(*) FROM youtube_videos v WHERE v.source_id = s.id AND v.found_at > coalesce((SELECT seen_at FROM youtube_seen WHERE user_id = ?), 0))
		FROM youtube_sources s WHERE `+visible(u)+` ORDER BY s.title COLLATE NOCASE`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Source{}
	for rows.Next() {
		var n int
		x, err := scanSource(rows, &n)
		if err != nil {
			return err
		}
		x.New = n
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handleAdd(w http.ResponseWriter, r *http.Request) error {
	var in AddInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if !adult(u) {
		return httpx.Forbidden("Ask an adult to add this.")
	}
	id, err := s.add(ctx, in)
	if err != nil {
		return err
	}
	x, err := s.source(ctx, u, id)
	if err != nil {
		return err
	}
	return httpx.Created(w, x)
}

func (s *service) add(ctx context.Context, in AddInput) (int64, error) {
	l, err := parseLink(in.URL)
	if err != nil {
		return 0, err
	}
	var f feed
	switch l.kind {
	case "video":
		title, err := s.videoTitle(ctx, l.id)
		if err != nil {
			return 0, err
		}
		f = feed{Title: "Saved videos", Entries: []entry{{ID: l.id, Title: title, Published: db.Now()}}}
		l = link{"saved", ""}
		if in.Kids {
			l.id = "kids" // a separate list, so saving for children shares nothing else
			f.Title = "Saved for children"
		}
	case "page":
		if l.id, err = s.channelID(ctx, l.id); err != nil {
			return 0, err
		}
		l.kind = "channel"
		fallthrough
	default:
		if f, err = s.feed(ctx, l.kind, l.id); err != nil {
			return 0, err
		}
	}
	var id int64
	err = db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO youtube_sources (kind, ext_id, title, kids, checked_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (kind, ext_id) DO UPDATE SET kids = max(youtube_sources.kids, excluded.kids) RETURNING id`,
			l.kind, l.id, f.Title, in.Kids, db.Now()).Scan(&id); err != nil {
			return err
		}
		for _, e := range f.Entries {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO youtube_videos (source_id, video_id, title, published, found_at, short) VALUES (?, ?, ?, ?, 0, ?)`,
				id, e.ID, e.Title, e.Published, e.Short); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

func (s *service) handleSource(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	var in SourceInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if !adult(u) {
		return httpx.Forbidden("Ask an adult to change this.")
	}
	old, err := s.source(ctx, u, id)
	if err != nil {
		return err
	}
	rules := old.Rules
	if u.Admin() {
		rules = in.Rules
	}
	if err := rules.check(); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE youtube_sources SET kids = ?, auto_download = ?, quality = ?, audio_only = ?, subtitles = ?, chapters = ?, keep_last = ?, delete_watched = ?, only_words = ?, not_words = ?, no_shorts = ?, since = ? WHERE id = ?`,
		in.Kids, rules.AutoDownload, rules.Quality, rules.AudioOnly, rules.Subtitles, rules.Chapters, rules.KeepLast, rules.DeleteWatched, strings.TrimSpace(rules.OnlyWords), strings.TrimSpace(rules.NotWords), rules.NoShorts, rules.Since, id); err != nil {
		return err
	}
	s.signal()
	return httpx.NoContent(w)
}

func (s *service) handleRemove(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	// Empty the trash of this source first, because its rows are about to go.
	if err := s.purge(r.Context(), `source_id = ?`, id); err != nil {
		return err
	}
	s.cancelSource(r.Context(), id)
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM youtube_sources WHERE id = ?`, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleRefresh(w http.ResponseWriter, r *http.Request) error {
	if !adult(auth.From(r.Context())) {
		return httpx.Forbidden("Ask an adult to do this.")
	}
	if err := s.check(r.Context(), db.Now()-60_000); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// videos runs a query over the videos the person may see.
func (s *service) videos(ctx context.Context, u auth.User, where string, args ...any) ([]Video, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.id, v.source_id, s.title, v.video_id, v.title, v.published, v.short,
		v.found_at > coalesce((SELECT seen_at FROM youtube_seen WHERE user_id = ?), 0),
		EXISTS (SELECT 1 FROM youtube_watched w WHERE w.user_id = ? AND w.video_id = v.video_id),
		v.keep, v.status, v.error, v.library_id, v.root, v.rel
		FROM youtube_videos v JOIN youtube_sources s ON s.id = v.source_id
		WHERE `+visible(u)+` AND `+where, append([]any{u.ID, u.ID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Video{}
	type place struct {
		lib       int64
		root, rel string
	}
	var places []place
	for rows.Next() {
		var v Video
		var p place
		if err := rows.Scan(&v.ID, &v.SourceID, &v.Source, &v.VideoID, &v.Title, &v.Published, &v.Short, &v.New, &v.Watched, &v.Keep, &v.Status, &v.Error, &p.lib, &p.root, &p.rel); err != nil {
			return nil, err
		}
		out, places = append(out, v), append(places, p)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	current, percent := s.current, s.percent
	s.mu.Unlock()
	for i := range out {
		v := &out[i]
		if v.ID == current {
			v.Percent = percent
		}
		if v.Status != "done" {
			continue
		}
		var item int64
		err := s.db.QueryRowContext(ctx, `SELECT x.item_id FROM files f JOIN item_files x ON x.file_id = f.id
			WHERE f.library_id = ? AND f.node_id = 1 AND f.root = ? AND f.rel = ?`, places[i].lib, places[i].root, places[i].rel).Scan(&item)
		if errors.Is(err, sql.ErrNoRows) {
			continue // not scanned yet
		}
		if err != nil {
			return nil, err
		}
		// Only link it when the person may open that library.
		if it, err := s.lib.Item(ctx, u, item); err == nil {
			v.ItemID, v.Watched = it.ID, v.Watched || it.Completed
		}
	}
	return out, nil
}

func (s *service) video(ctx context.Context, u auth.User, r *http.Request) (Video, error) {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return Video{}, err
	}
	list, err := s.videos(ctx, u, `v.id = ?`, id)
	if err != nil {
		return Video{}, err
	}
	if len(list) == 0 {
		return Video{}, httpx.NotFound("That video was not found.")
	}
	return list[0], nil
}

func (s *service) handleVideos(w http.ResponseWriter, r *http.Request) error {
	where, args := "1", []any{}
	if id := httpx.QueryInt(r, "source", 0, 0, 1<<31-1); id > 0 {
		where, args = "v.source_id = ?", append(args, id)
	}
	u, q := auth.From(r.Context()), r.URL.Query()
	switch q.Get("status") {
	case "downloads":
		where += " AND v.status NOT IN ('', 'removed')"
	case "none":
		where += " AND v.status IN ('', 'removed')"
	case "done", "failed":
		where, args = where+" AND v.status = ?", append(args, q.Get("status"))
	}
	for _, w := range strings.Fields(q.Get("search")) {
		where, args = where+` AND v.title LIKE ? ESCAPE '\'`, append(args, "%"+strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(w)+"%")
	}
	// The same test as for the mark on each video, which also counts a download
	// watched in the library.
	const seen = `(EXISTS (SELECT 1 FROM youtube_watched w WHERE w.user_id = ? AND w.video_id = v.video_id) OR EXISTS (SELECT 1 FROM files f JOIN item_files x ON x.file_id = f.id
		JOIN progress p ON p.item_id = x.item_id WHERE v.status = 'done' AND f.library_id = v.library_id AND f.node_id = 1 AND f.root = v.root AND f.rel = v.rel AND p.user_id = ? AND p.completed = 1))`
	switch q.Get("watched") {
	case "yes":
		where, args = where+" AND "+seen, append(args, u.ID, u.ID)
	case "no":
		where, args = where+" AND NOT "+seen, append(args, u.ID, u.ID)
	}
	switch q.Get("shorts") {
	case "yes":
		where += " AND v.short = 1"
	case "no":
		where += " AND v.short = 0"
	}
	order := map[string]string{"oldest": "v.published, v.id", "title": "v.title COLLATE NOCASE, v.id", "found": "v.found_at DESC, v.published DESC, v.id DESC"}[q.Get("sort")]
	if order == "" {
		order = "v.published DESC, v.id DESC"
	}
	offset := httpx.QueryInt(r, "offset", 0, 0, 1<<31-1)
	list, err := s.videos(r.Context(), u, where+` ORDER BY `+order+` LIMIT 60 OFFSET ?`, append(args, offset)...)
	if err != nil {
		return err
	}
	return httpx.JSON(w, list)
}

func (s *service) handleVideo(w http.ResponseWriter, r *http.Request) error {
	v, err := s.video(r.Context(), auth.From(r.Context()), r)
	if err != nil {
		return err
	}
	return httpx.JSON(w, v)
}

func (s *service) handleUpdateVideo(w http.ResponseWriter, r *http.Request) error {
	var in VideoInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	v, err := s.video(ctx, u, r)
	if err != nil {
		return err
	}
	if in.Keep != nil {
		if !adult(u) {
			return httpx.Forbidden("Ask an adult to change this.")
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE youtube_videos SET keep = ? WHERE id = ?`, *in.Keep, v.ID); err != nil {
			return err
		}
	}
	if in.Watched != nil {
		if _, err := s.db.ExecContext(ctx, watchedQuery(*in.Watched), u.ID, v.VideoID); err != nil {
			return err
		}
		s.signal() // a "delete after watching" rule may now apply
	}
	return httpx.NoContent(w)
}

func (s *service) handleMany(w http.ResponseWriter, r *http.Request) error {
	var in ManyInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if len(in.IDs) == 0 || len(in.IDs) > 1000 {
		return httpx.BadRequest("Choose from 1 to 1000 videos.")
	}
	if in.Keep != nil && !adult(u) || in.Download && !u.Admin() {
		return httpx.Forbidden("Ask an admin to do this.")
	}
	if in.Download {
		if c, err := s.saved(ctx); err != nil {
			return err
		} else if !c.Enabled {
			return httpx.Conflict("Turn downloads on in Settings, YouTube first.")
		}
	}
	err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, id := range in.IDs {
			var video string
			err := tx.QueryRowContext(ctx, `SELECT v.video_id FROM youtube_videos v JOIN youtube_sources s ON s.id = v.source_id WHERE v.id = ? AND `+visible(u), id).Scan(&video)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if in.Keep != nil {
				if _, err := tx.ExecContext(ctx, `UPDATE youtube_videos SET keep = ? WHERE id = ?`, *in.Keep, id); err != nil {
					return err
				}
			}
			if in.Watched != nil {
				if _, err := tx.ExecContext(ctx, watchedQuery(*in.Watched), u.ID, video); err != nil {
					return err
				}
			}
			if in.Download {
				if _, err := tx.ExecContext(ctx, enqueue, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.signal()
	return httpx.NoContent(w)
}

func watchedQuery(yes bool) string {
	if yes {
		return `INSERT OR IGNORE INTO youtube_watched (user_id, video_id) VALUES (?, ?)`
	}
	return `DELETE FROM youtube_watched WHERE user_id = ? AND video_id = ?`
}

func (s *service) handleSeen(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO youtube_seen (user_id, seen_at) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET seen_at = excluded.seen_at`, auth.From(r.Context()).ID, db.Now()); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// announce tells open pages and phones about new videos.
func (s *service) announce(n events.Notice, kids bool) {
	audience := events.Admins
	if kids {
		audience = events.Everyone
	}
	s.hub.Publish(events.Event{Type: "youtube.new", Audience: audience, Data: n})
}
