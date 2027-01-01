package download

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

var errOrder = errors.New("choose top, up, down or bottom")

var errGone = errors.New("the program does not have that download any more")

// qBittorrent

func (q *qbittorrent) Can() []string {
	return []string{CanPause, CanOrder, CanCheck, CanAnnounce, CanFiles, CanPeers, CanTrackers, CanLimit, CanSeed, CanInOrder, CanSpeed}
}

func (q *qbittorrent) Pause(ctx context.Context, id string, hold bool) error {
	now, before := "start", "resume"
	if hold {
		now, before = "stop", "pause"
	}
	_, err := q.form(ctx, "/api/v2/torrents/"+now, url.Values{"hashes": {id}})
	if fetch.Status(err) == 404 { // before qBittorrent 5
		_, err = q.form(ctx, "/api/v2/torrents/"+before, url.Values{"hashes": {id}})
	}
	return err
}

func (q *qbittorrent) Order(ctx context.Context, id, where string) error {
	call := map[string]string{"top": "topPrio", "up": "increasePrio", "down": "decreasePrio", "bottom": "bottomPrio"}[where]
	if call == "" {
		return errOrder
	}
	_, err := q.form(ctx, "/api/v2/torrents/"+call, url.Values{"hashes": {id}})
	if fetch.Status(err) == 409 {
		return errors.New("the queue of qBittorrent is off. Turn on torrent queueing in its options, under BitTorrent")
	}
	return err
}

func (q *qbittorrent) Check(ctx context.Context, id string) error {
	_, err := q.form(ctx, "/api/v2/torrents/recheck", url.Values{"hashes": {id}})
	return err
}

func (q *qbittorrent) Announce(ctx context.Context, id string) error {
	_, err := q.form(ctx, "/api/v2/torrents/reannounce", url.Values{"hashes": {id}})
	return err
}

func (q *qbittorrent) get(ctx context.Context, p string, out any) error {
	raw, err := q.call(ctx, p, "", nil)
	if fetch.Status(err) == 404 {
		return errGone
	}
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, out) != nil {
		return errors.New("the answer was not understood")
	}
	return nil
}

type qbittorrentOptions struct {
	Down       int64   `json:"dl_limit"`
	Up         int64   `json:"up_limit"`
	Ratio      float64 `json:"ratio_limit"`
	Minutes    int     `json:"seeding_time_limit"`
	Sequential bool    `json:"seq_dl"`
}

func (q *qbittorrent) options(ctx context.Context, id string) (qbittorrentOptions, error) {
	var l []qbittorrentOptions
	err := q.get(ctx, "/api/v2/torrents/info?hashes="+url.QueryEscape(id), &l)
	if err == nil && len(l) == 0 {
		err = errGone
	}
	if err != nil {
		return qbittorrentOptions{}, err
	}
	return l[0], nil
}

func (q *qbittorrent) Detail(ctx context.Context, id string) (Detail, error) {
	d, key := detail(), url.QueryEscape(id)
	o, err := q.options(ctx, id)
	if err != nil {
		return d, err
	}
	d.Options = Options{Speed: Speed{max(0, o.Down), max(0, o.Up)}, Ratio: max(0, o.Ratio), Hours: max(0, o.Minutes) / 60, Sequential: o.Sequential}
	var files []struct {
		Index    *int    `json:"index"`
		Name     string  `json:"name"`
		Size     int64   `json:"size"`
		Progress float64 `json:"progress"`
		Priority int     `json:"priority"`
	}
	if err := q.get(ctx, "/api/v2/torrents/files?hash="+key, &files); err != nil {
		return d, err
	}
	for i, f := range files {
		x := Item{Index: i, Name: f.Name, Size: f.Size, Done: f.Progress, Priority: Normal}
		if f.Index != nil {
			x.Index = *f.Index
		}
		if f.Priority == 0 {
			x.Priority = Skip
		} else if f.Priority >= 6 {
			x.Priority = High
		}
		d.Files = append(d.Files, x)
	}
	var peers struct {
		Peers map[string]struct {
			Client   string  `json:"client"`
			Progress float64 `json:"progress"`
			Down     int64   `json:"dl_speed"`
			Up       int64   `json:"up_speed"`
		} `json:"peers"`
	}
	if err := q.get(ctx, "/api/v2/sync/torrentPeers?hash="+key, &peers); err != nil {
		return d, err
	}
	for at, p := range peers.Peers {
		d.Peers = append(d.Peers, Peer{at, p.Client, p.Progress, p.Down, p.Up})
	}
	sortPeers(d.Peers)
	var trackers []struct {
		URL    string `json:"url"`
		Status int    `json:"status"`
		Msg    string `json:"msg"`
	}
	if err := q.get(ctx, "/api/v2/torrents/trackers?hash="+key, &trackers); err != nil {
		return d, err
	}
	for _, t := range trackers {
		if h := host(t.URL); h != "" { // the others are DHT, PeX and LSD
			says := map[int]string{0: "Switched off", 1: "Not asked yet", 2: "Works", 3: "Asking", 4: "Does not work"}[t.Status]
			if t.Msg != "" {
				says += ": " + t.Msg
			}
			d.Trackers = append(d.Trackers, Tracker{h, says})
		}
	}
	return d, nil
}

func sortPeers(l []Peer) {
	slices.SortFunc(l, func(a, b Peer) int {
		return cmp.Or(cmp.Compare(b.Down+b.Up, a.Down+a.Up), strings.Compare(a.Address, b.Address))
	})
}

// byPriority groups files, since most programs change several at a time.
func byPriority(files map[int]int) map[int][]int {
	out := map[int][]int{}
	for i, p := range files {
		out[p] = append(out[p], i)
	}
	for _, l := range out {
		slices.Sort(l)
	}
	return out
}

func (q *qbittorrent) Change(ctx context.Context, id string, c Change) error {
	for p, l := range byPriority(c.Files) {
		ids := make([]string, len(l))
		for i, n := range l {
			ids[i] = strconv.Itoa(n)
		}
		if _, err := q.form(ctx, "/api/v2/torrents/filePrio", url.Values{"hash": {id}, "id": {strings.Join(ids, "|")}, "priority": {[]string{"0", "1", "7"}[min(max(p, 0), High)]}}); err != nil {
			return err
		}
	}
	if len(c.Trackers) > 0 {
		if _, err := q.form(ctx, "/api/v2/torrents/addTrackers", url.Values{"hash": {id}, "urls": {strings.Join(c.Trackers, "\n")}}); err != nil {
			return err
		}
	}
	if o := c.Options; o != nil {
		was, err := q.options(ctx, id)
		if err != nil {
			return err
		}
		ratio, minutes := "-2", "-2" // what qBittorrent is set to
		if o.Ratio > 0 {
			ratio = strconv.FormatFloat(o.Ratio, 'f', 2, 64)
		}
		if o.Hours > 0 {
			minutes = strconv.Itoa(o.Hours * 60)
		}
		calls := []struct {
			name string
			v    url.Values
		}{
			{"setDownloadLimit", url.Values{"limit": {strconv.FormatInt(o.Down, 10)}}},
			{"setUploadLimit", url.Values{"limit": {strconv.FormatInt(o.Up, 10)}}},
			{"setShareLimits", url.Values{"ratioLimit": {ratio}, "seedingTimeLimit": {minutes}, "inactiveSeedingTimeLimit": {"-2"}}},
		}
		if o.Sequential != was.Sequential {
			calls = append(calls, struct {
				name string
				v    url.Values
			}{"toggleSequentialDownload", url.Values{}})
		}
		for _, x := range calls {
			x.v.Set("hashes", id)
			if _, err := q.form(ctx, "/api/v2/torrents/"+x.name, x.v); err != nil {
				return err
			}
		}
	}
	return nil
}

func (q *qbittorrent) Status(ctx context.Context) (Status, error) {
	var t struct {
		Down      int64 `json:"dl_info_speed"`
		Up        int64 `json:"up_info_speed"`
		DownLimit int64 `json:"dl_rate_limit"`
		UpLimit   int64 `json:"up_rate_limit"`
	}
	err := q.get(ctx, "/api/v2/transfer/info", &t)
	return Status{Down: t.Down, Up: t.Up, Limit: Speed{t.DownLimit, t.UpLimit}}, err
}

func (q *qbittorrent) SetSpeed(ctx context.Context, s Speed) error {
	if _, err := q.form(ctx, "/api/v2/transfer/setDownloadLimit", url.Values{"limit": {strconv.FormatInt(s.Down, 10)}}); err != nil {
		return err
	}
	_, err := q.form(ctx, "/api/v2/transfer/setUploadLimit", url.Values{"limit": {strconv.FormatInt(s.Up, 10)}})
	return err
}

// Transmission

func (t *transmission) Can() []string {
	return []string{CanPause, CanOrder, CanCheck, CanAnnounce, CanFiles, CanPeers, CanTrackers, CanLimit, CanSeed, CanSpeed}
}

func (t *transmission) one(ctx context.Context, method, id string) error {
	return t.call(ctx, method, map[string]any{"ids": []string{id}}, nil)
}

func (t *transmission) Pause(ctx context.Context, id string, hold bool) error {
	if hold {
		return t.one(ctx, "torrent-stop", id)
	}
	return t.one(ctx, "torrent-start", id)
}

func (t *transmission) Order(ctx context.Context, id, where string) error {
	if !slices.Contains([]string{"top", "up", "down", "bottom"}, where) {
		return errOrder
	}
	return t.one(ctx, "queue-move-"+where, id)
}

func (t *transmission) Check(ctx context.Context, id string) error {
	return t.one(ctx, "torrent-verify", id)
}

func (t *transmission) Announce(ctx context.Context, id string) error {
	return t.one(ctx, "torrent-reannounce", id)
}

func (t *transmission) Detail(ctx context.Context, id string) (Detail, error) {
	d := detail()
	var out struct {
		Torrents []struct {
			Files []struct {
				Name   string `json:"name"`
				Length int64  `json:"length"`
				Done   int64  `json:"bytesCompleted"`
			} `json:"files"`
			Stats []struct {
				Wanted   bool `json:"wanted"`
				Priority int  `json:"priority"`
			} `json:"fileStats"`
			Peers []struct {
				Address  string  `json:"address"`
				Port     int     `json:"port"`
				Client   string  `json:"clientName"`
				Progress float64 `json:"progress"`
				Down     int64   `json:"rateToClient"`
				Up       int64   `json:"rateToPeer"`
			} `json:"peers"`
			Trackers []struct {
				Host   string `json:"host"`
				Asked  bool   `json:"hasAnnounced"`
				OK     bool   `json:"lastAnnounceSucceeded"`
				Result string `json:"lastAnnounceResult"`
			} `json:"trackerStats"`
			Down      int64   `json:"downloadLimit"`
			DownOn    bool    `json:"downloadLimited"`
			Up        int64   `json:"uploadLimit"`
			UpOn      bool    `json:"uploadLimited"`
			Ratio     float64 `json:"seedRatioLimit"`
			RatioMode int     `json:"seedRatioMode"`
			Idle      int     `json:"seedIdleLimit"`
			IdleMode  int     `json:"seedIdleMode"`
		} `json:"torrents"`
	}
	fields := []string{"files", "fileStats", "peers", "trackerStats", "downloadLimit", "downloadLimited", "uploadLimit", "uploadLimited", "seedRatioLimit", "seedRatioMode", "seedIdleLimit", "seedIdleMode"}
	if err := t.call(ctx, "torrent-get", map[string]any{"ids": []string{id}, "fields": fields}, &out); err != nil {
		return d, err
	}
	if len(out.Torrents) == 0 {
		return d, errGone
	}
	x := out.Torrents[0]
	for i, f := range x.Files {
		p := Normal
		if i < len(x.Stats) {
			if !x.Stats[i].Wanted {
				p = Skip
			} else if x.Stats[i].Priority > 0 {
				p = High
			}
		}
		d.Files = append(d.Files, Item{i, f.Name, f.Length, part(f.Done, f.Length), p})
	}
	for _, p := range x.Peers {
		d.Peers = append(d.Peers, Peer{net.JoinHostPort(p.Address, strconv.Itoa(p.Port)), p.Client, p.Progress, p.Down, p.Up})
	}
	sortPeers(d.Peers)
	for _, r := range x.Trackers {
		h := host(r.Host)
		if h == "" { // some versions leave out the scheme
			h, _, _ = strings.Cut(r.Host, ":")
		}
		says := "Not asked yet"
		if r.Asked && r.OK {
			says = "Works"
		} else if r.Asked {
			says = "Does not work: " + r.Result
		}
		d.Trackers = append(d.Trackers, Tracker{h, says})
	}
	if x.DownOn {
		d.Options.Down = x.Down * 1000
	}
	if x.UpOn {
		d.Options.Up = x.Up * 1000
	}
	if x.RatioMode == 1 {
		d.Options.Ratio = x.Ratio
	}
	if x.IdleMode == 1 {
		d.Options.Hours = x.Idle / 60
	}
	return d, nil
}

func (t *transmission) Change(ctx context.Context, id string, c Change) error {
	set := map[string]any{"ids": []string{id}}
	groups := byPriority(c.Files)
	if l := groups[Skip]; len(l) > 0 {
		set["files-unwanted"] = l
	}
	if l := slices.Concat(groups[Normal], groups[High]); len(l) > 0 {
		set["files-wanted"] = l
	}
	if l := groups[Normal]; len(l) > 0 {
		set["priority-normal"] = l
	}
	if l := groups[High]; len(l) > 0 {
		set["priority-high"] = l
	}
	if len(c.Trackers) > 0 {
		set["trackerAdd"] = c.Trackers
	}
	if o := c.Options; o != nil {
		set["downloadLimited"], set["downloadLimit"] = o.Down > 0, kilo(o.Down)
		set["uploadLimited"], set["uploadLimit"] = o.Up > 0, kilo(o.Up)
		set["seedRatioMode"], set["seedIdleMode"] = 0, 0
		if o.Ratio > 0 {
			set["seedRatioMode"], set["seedRatioLimit"] = 1, o.Ratio
		}
		if o.Hours > 0 {
			set["seedIdleMode"], set["seedIdleLimit"] = 1, o.Hours*60
		}
	}
	if len(set) == 1 {
		return nil
	}
	return t.call(ctx, "torrent-set", set, nil)
}

// kilo rounds a limit up, so that a small one does not become none.
func kilo(n int64) int64 { return (n + 999) / 1000 }

func (t *transmission) Status(ctx context.Context) (Status, error) {
	var s struct {
		Down int64 `json:"downloadSpeed"`
		Up   int64 `json:"uploadSpeed"`
	}
	if err := t.call(ctx, "session-stats", map[string]any{}, &s); err != nil {
		return Status{}, err
	}
	var c struct {
		Dir    string `json:"download-dir"`
		Free   int64  `json:"download-dir-free-space"`
		Down   int64  `json:"speed-limit-down"`
		DownOn bool   `json:"speed-limit-down-enabled"`
		Up     int64  `json:"speed-limit-up"`
		UpOn   bool   `json:"speed-limit-up-enabled"`
	}
	if err := t.call(ctx, "session-get", map[string]any{}, &c); err != nil {
		return Status{}, err
	}
	out := Status{Down: s.Down, Up: s.Up, Free: max(0, c.Free)}
	if c.DownOn {
		out.Limit.Down = c.Down * 1000
	}
	if c.UpOn {
		out.Limit.Up = c.Up * 1000
	}
	return out, nil
}

func (t *transmission) SetSpeed(ctx context.Context, s Speed) error {
	set := map[string]any{"speed-limit-down-enabled": s.Down > 0, "speed-limit-up-enabled": s.Up > 0}
	if s.Down > 0 {
		set["speed-limit-down"] = kilo(s.Down)
	}
	if s.Up > 0 {
		set["speed-limit-up"] = kilo(s.Up)
	}
	return t.call(ctx, "session-set", set, nil)
}

// Deluge

func (d *deluge) Can() []string {
	return []string{CanPause, CanOrder, CanCheck, CanAnnounce, CanFiles, CanPeers, CanTrackers, CanLimit, CanSeed, CanInOrder, CanSpeed}
}

func (d *deluge) Pause(ctx context.Context, id string, hold bool) error {
	if hold {
		return d.call(ctx, nil, "core.pause_torrent", []string{id})
	}
	return d.call(ctx, nil, "core.resume_torrent", []string{id})
}

func (d *deluge) Order(ctx context.Context, id, where string) error {
	if !slices.Contains([]string{"top", "up", "down", "bottom"}, where) {
		return errOrder
	}
	return d.call(ctx, nil, "core.queue_"+where, []string{id})
}

func (d *deluge) Check(ctx context.Context, id string) error {
	return d.call(ctx, nil, "core.force_recheck", []string{id})
}

func (d *deluge) Announce(ctx context.Context, id string) error {
	return d.call(ctx, nil, "core.force_reannounce", []string{id})
}

type delugeDetail struct {
	Files []struct {
		Index int    `json:"index"`
		Path  string `json:"path"`
		Size  int64  `json:"size"`
	} `json:"files"`
	Done       []float64 `json:"file_progress"`
	Priorities []int     `json:"file_priorities"`
	Peers      []struct {
		IP       string  `json:"ip"`
		Client   string  `json:"client"`
		Progress float64 `json:"progress"`
		Down     float64 `json:"down_speed"`
		Up       float64 `json:"up_speed"`
	} `json:"peers"`
	Trackers []struct {
		URL  string `json:"url"`
		Tier int    `json:"tier"`
	} `json:"trackers"`
	TrackerHost   string  `json:"tracker_host"`
	TrackerStatus string  `json:"tracker_status"`
	Down          float64 `json:"max_download_speed"`
	Up            float64 `json:"max_upload_speed"`
	StopAtRatio   bool    `json:"stop_at_ratio"`
	StopRatio     float64 `json:"stop_ratio"`
	Sequential    bool    `json:"sequential_download"`
}

func (d *deluge) status(ctx context.Context, id string) (delugeDetail, error) {
	var x delugeDetail
	keys := []string{"files", "file_progress", "file_priorities", "peers", "trackers", "tracker_host", "tracker_status", "max_download_speed", "max_upload_speed", "stop_at_ratio", "stop_ratio", "sequential_download"}
	return x, d.call(ctx, &x, "core.get_torrent_status", id, keys)
}

func (d *deluge) Detail(ctx context.Context, id string) (Detail, error) {
	out := detail()
	x, err := d.status(ctx, id)
	if err != nil {
		return out, err
	}
	for i, f := range x.Files {
		v := Item{Index: f.Index, Name: f.Path, Size: f.Size, Priority: Normal}
		if i < len(x.Done) {
			v.Done = x.Done[i]
		}
		if i < len(x.Priorities) {
			if x.Priorities[i] == 0 {
				v.Priority = Skip
			} else if x.Priorities[i] > 5 {
				v.Priority = High
			}
		}
		out.Files = append(out.Files, v)
	}
	for _, p := range x.Peers {
		out.Peers = append(out.Peers, Peer{p.IP, p.Client, p.Progress, int64(p.Down), int64(p.Up)})
	}
	sortPeers(out.Peers)
	for _, t := range x.Trackers {
		h := host(t.URL)
		says := ""
		if h == x.TrackerHost || strings.HasSuffix(h, "."+x.TrackerHost) || len(x.Trackers) == 1 {
			says = x.TrackerStatus
		}
		out.Trackers = append(out.Trackers, Tracker{h, says})
	}
	if x.Down > 0 {
		out.Options.Down = int64(x.Down * 1024)
	}
	if x.Up > 0 {
		out.Options.Up = int64(x.Up * 1024)
	}
	if x.StopAtRatio {
		out.Options.Ratio = x.StopRatio
	}
	out.Options.Sequential = x.Sequential
	return out, nil
}

// kib is a limit as Deluge keeps it, where -1 is none.
func kib(n int64) float64 {
	if n <= 0 {
		return -1
	}
	return float64(n) / 1024
}

func (d *deluge) Change(ctx context.Context, id string, c Change) error {
	if len(c.Files) == 0 && len(c.Trackers) == 0 && c.Options == nil {
		return nil
	}
	was, err := d.status(ctx, id)
	if err != nil {
		return err
	}
	set := map[string]any{}
	if len(c.Files) > 0 {
		l := make([]int, len(was.Files)) // it wants all of them
		for i := range l {
			l[i] = 4
			if i < len(was.Priorities) {
				l[i] = was.Priorities[i]
			}
			if p, ok := c.Files[i]; ok {
				l[i] = []int{0, 4, 7}[min(max(p, 0), High)]
			}
		}
		set["file_priorities"] = l
	}
	if o := c.Options; o != nil {
		set["max_download_speed"], set["max_upload_speed"] = kib(o.Down), kib(o.Up)
		set["stop_at_ratio"], set["sequential_download"] = o.Ratio > 0, o.Sequential
		if o.Ratio > 0 {
			set["stop_ratio"] = o.Ratio
		}
	}
	if len(set) > 0 {
		if err := d.call(ctx, nil, "core.set_torrent_options", []string{id}, set); err != nil {
			return err
		}
	}
	if len(c.Trackers) > 0 {
		l, tier := []map[string]any{}, 0
		for _, t := range was.Trackers {
			l, tier = append(l, map[string]any{"url": t.URL, "tier": t.Tier}), max(tier, t.Tier+1)
		}
		for i, t := range c.Trackers {
			l = append(l, map[string]any{"url": t, "tier": tier + i})
		}
		return d.call(ctx, nil, "core.set_torrent_trackers", id, l)
	}
	return nil
}

func (d *deluge) Status(ctx context.Context) (Status, error) {
	var out Status
	var s struct {
		Down float64 `json:"payload_download_rate"`
		Up   float64 `json:"payload_upload_rate"`
	}
	if err := d.call(ctx, &s, "core.get_session_status", []string{"payload_download_rate", "payload_upload_rate"}); err != nil {
		return out, err
	}
	var c struct {
		Down float64 `json:"max_download_speed"`
		Up   float64 `json:"max_upload_speed"`
	}
	if err := d.call(ctx, &c, "core.get_config_values", []string{"max_download_speed", "max_upload_speed"}); err != nil {
		return out, err
	}
	out.Down, out.Up = int64(s.Down), int64(s.Up)
	out.Limit = Speed{int64(max(0, c.Down) * 1024), int64(max(0, c.Up) * 1024)}
	err := d.call(ctx, &out.Free, "core.get_free_space")
	out.Free = max(0, out.Free) // -1 when its folder is not there yet
	return out, err
}

func (d *deluge) SetSpeed(ctx context.Context, s Speed) error {
	return d.call(ctx, nil, "core.set_config", map[string]float64{"max_download_speed": kib(s.Down), "max_upload_speed": kib(s.Up)})
}

// rTorrent

func (r *rtorrent) Can() []string {
	return []string{CanPause, CanCheck, CanAnnounce, CanFiles, CanPeers, CanSpeed}
}

func (r *rtorrent) each(ctx context.Context, id string, methods ...string) error {
	for _, m := range methods {
		if _, err := r.call(ctx, m, strings.ToUpper(id)); err != nil {
			return err
		}
	}
	return nil
}

func (r *rtorrent) Pause(ctx context.Context, id string, hold bool) error {
	if hold {
		return r.each(ctx, id, "d.stop")
	}
	return r.each(ctx, id, "d.open", "d.start")
}

func (r *rtorrent) Check(ctx context.Context, id string) error {
	return r.each(ctx, id, "d.check_hash")
}

func (r *rtorrent) Announce(ctx context.Context, id string) error {
	return r.each(ctx, id, "d.tracker_announce")
}

func (r *rtorrent) Detail(ctx context.Context, id string) (Detail, error) {
	d, hash := detail(), strings.ToUpper(id)
	v, err := r.call(ctx, "f.multicall", hash, "", "f.path=", "f.size_bytes=", "f.priority=", "f.completed_chunks=", "f.size_chunks=")
	if err != nil {
		return d, err
	}
	for i, row := range v.Array {
		if f := row.Array; len(f) == 5 {
			d.Files = append(d.Files, Item{i, f[0].text(), f[1].num(), part(f[3].num(), f[4].num()), int(min(f[2].num(), High))})
		}
	}
	if v, err = r.call(ctx, "p.multicall", hash, "", "p.address=", "p.client_version=", "p.completed_percent=", "p.down_rate=", "p.up_rate="); err != nil {
		return d, err
	}
	for _, row := range v.Array {
		if p := row.Array; len(p) == 5 {
			d.Peers = append(d.Peers, Peer{p[0].text(), p[1].text(), float64(p[2].num()) / 100, p[3].num(), p[4].num()})
		}
	}
	sortPeers(d.Peers)
	if v, err = r.call(ctx, "t.multicall", hash, "", "t.url=", "t.success_counter=", "t.failed_counter="); err != nil {
		return d, err
	}
	for _, row := range v.Array {
		if t := row.Array; len(t) == 3 && host(t[0].text()) != "" {
			says := "Not asked yet"
			if t[1].num() > 0 {
				says = "Works"
			} else if t[2].num() > 0 {
				says = "Does not work"
			}
			d.Trackers = append(d.Trackers, Tracker{host(t[0].text()), says})
		}
	}
	return d, nil
}

func (r *rtorrent) Change(ctx context.Context, id string, c Change) error {
	if c.Options != nil || len(c.Trackers) > 0 {
		return ErrCannot
	}
	for i, p := range c.Files {
		if _, err := r.call(ctx, "f.priority.set", fmt.Sprintf("%s:f%d", strings.ToUpper(id), i), int64(min(max(p, 0), High))); err != nil {
			return err
		}
	}
	return r.each(ctx, id, "d.update_priorities")
}

func (r *rtorrent) Status(ctx context.Context) (Status, error) {
	var n [4]int64
	for i, m := range []string{"throttle.global_down.rate", "throttle.global_up.rate", "throttle.global_down.max_rate", "throttle.global_up.max_rate"} {
		v, err := r.call(ctx, m)
		if err != nil {
			return Status{}, err
		}
		n[i] = v.num()
	}
	return Status{Down: n[0], Up: n[1], Limit: Speed{n[2], n[3]}}, nil
}

func (r *rtorrent) SetSpeed(ctx context.Context, s Speed) error {
	if _, err := r.call(ctx, "throttle.global_down.max_rate.set", "", s.Down); err != nil {
		return err
	}
	_, err := r.call(ctx, "throttle.global_up.max_rate.set", "", s.Up)
	return err
}

// Synology Download Station

func (s *synology) Can() []string { return []string{CanPause} }

func (s *synology) Pause(ctx context.Context, id string, hold bool) error {
	method := "resume"
	if hold {
		method = "pause"
	}
	_, err := s.call(ctx, "task.cgi", url.Values{"api": {"SYNO.DownloadStation.Task"}, "version": {"1"}, "method": {method}, "id": {id}})
	return err
}
