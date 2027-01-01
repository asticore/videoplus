package download

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

var errAdd = errors.New("the program did not accept the download")

// qBittorrent, Web API 2.

type qbittorrent struct {
	base
	mu sync.Mutex
	in bool
}

func (q *qbittorrent) login(ctx context.Context) error {
	if q.in || q.key() != "" || q.c.Username == "" && q.c.Password == "" { // may trust this computer
		return nil
	}
	body, err := q.send(ctx, "/api/v2/auth/login", "application/x-www-form-urlencoded", strings.NewReader(url.Values{"username": {q.c.Username}, "password": {q.c.Password}}.Encode()))
	if fetch.Status(err) == 403 {
		return errors.New("it blocked this computer after too many failed sign-ins. Restart qBittorrent or wait an hour")
	}
	if err != nil {
		return err
	}
	// Before 5.2 a wrong password was also answered with 200.
	if strings.HasPrefix(string(body), "Fails") {
		return errors.New("it refused the user name or password")
	}
	q.in = true
	return nil
}

// key is an API key, which qBittorrent 5.2 and later accept instead of signing in.
func (q *qbittorrent) key() string {
	if strings.HasPrefix(q.c.Password, "qbt_") {
		return q.c.Password
	}
	return q.c.APIKey
}

func (q *qbittorrent) send(ctx context.Context, p, kind string, body io.Reader) ([]byte, error) {
	method := "POST"
	if body == nil {
		method = "GET"
	}
	req, err := http.NewRequestWithContext(ctx, method, q.url+p, body)
	if err != nil {
		return nil, err
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	req.Header.Set("Referer", q.url)
	if k := q.key(); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	raw, _, err := fetch.Do(q.http, req)
	return raw, err
}

func (q *qbittorrent) call(ctx context.Context, p, kind string, body []byte) ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for try := 0; ; try++ {
		if err := q.login(ctx); err != nil {
			return nil, err
		}
		var r io.Reader
		if body != nil {
			r = bytes.NewReader(body)
		}
		raw, err := q.send(ctx, p, kind, r)
		if s := fetch.Status(err); (s == 403 || s == 401) && q.in && try == 0 {
			q.in = false // the session ended
			continue
		}
		return raw, err
	}
}

func (q *qbittorrent) form(ctx context.Context, p string, v url.Values) ([]byte, error) {
	return q.call(ctx, p, "application/x-www-form-urlencoded", []byte(v.Encode()))
}

func (q *qbittorrent) Test(ctx context.Context) (string, error) {
	v, err := q.call(ctx, "/api/v2/app/version", "", nil)
	if err == nil && (len(v) == 0 || len(v) > 40) {
		err = errors.New("that address is not qBittorrent's web page")
	}
	return string(v), err
}

func (q *qbittorrent) Add(ctx context.Context, a Add) (string, error) {
	// Making a category that exists is answered with a conflict.
	if _, err := q.form(ctx, "/api/v2/torrents/createCategory", url.Values{"category": {q.category()}, "savePath": {""}}); err != nil && fetch.Status(err) != 409 {
		return "", err
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	if a.File.Magnet != "" {
		w.WriteField("urls", a.File.Magnet)
	} else {
		f, err := w.CreateFormFile("torrents", "download.torrent")
		if err != nil {
			return "", err
		}
		f.Write(a.File.Data)
	}
	w.WriteField("category", q.category())
	if a.Paused { // named "stopped" since qBittorrent 5
		w.WriteField("paused", "true")
		w.WriteField("stopped", "true")
	}
	if a.SeedRatio > 0 {
		w.WriteField("ratioLimit", strconv.FormatFloat(a.SeedRatio, 'f', 2, 64))
	}
	if a.SeedHours > 0 {
		w.WriteField("seedingTimeLimit", strconv.Itoa(a.SeedHours*60))
	}
	w.Close()
	raw, err := q.call(ctx, "/api/v2/torrents/add", w.FormDataContentType(), b.Bytes())
	if err != nil || strings.HasPrefix(string(raw), "Fails") {
		// A torrent it already has is refused, which is fine.
		if _, e := q.call(ctx, "/api/v2/torrents/properties?hash="+a.Hash, "", nil); e == nil {
			_, e = q.form(ctx, "/api/v2/torrents/setCategory", url.Values{"hashes": {a.Hash}, "category": {q.category()}})
			return a.Hash, e
		}
		if err == nil {
			err = errAdd
		}
		return "", err
	}
	if a.Top {
		_, _ = q.form(ctx, "/api/v2/torrents/topPrio", url.Values{"hashes": {a.Hash}}) // refused when its queue is off
	}
	return a.Hash, nil
}

func (q *qbittorrent) List(ctx context.Context) ([]Download, error) {
	raw, err := q.call(ctx, "/api/v2/torrents/info?category="+url.QueryEscape(q.category()), "", nil)
	if err != nil {
		return nil, err
	}
	var list []struct {
		Hash        string  `json:"hash"`
		Name        string  `json:"name"`
		Category    string  `json:"category"`
		State       string  `json:"state"`
		Size        int64   `json:"size"`
		AmountLeft  int64   `json:"amount_left"`
		Speed       int64   `json:"dlspeed"`
		ETA         int64   `json:"eta"`
		SavePath    string  `json:"save_path"`
		ContentPath string  `json:"content_path"`
		Ratio       float64 `json:"ratio"`
		UpSpeed     int64   `json:"upspeed"`
		Seeds       int     `json:"num_seeds"`
		Peers       int     `json:"num_leechs"`
		Place       int     `json:"priority"`
		Added       int64   `json:"added_on"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, errors.New("the answer was not understood")
	}
	out := make([]Download, 0, len(list))
	for _, t := range list {
		d := Download{ID: strings.ToLower(t.Hash), Name: t.Name, Category: t.Category, Size: t.Size, Left: t.AmountLeft, Speed: t.Speed, ETA: t.ETA, Ratio: t.Ratio, Path: t.ContentPath,
			Up: t.UpSpeed, Seeds: t.Seeds, Peers: t.Peers, Place: max(0, t.Place), AddedAt: t.Added * 1000}
		if d.ETA >= 8640000 {
			d.ETA = 0
		}
		if d.Path == "" {
			d.Path = join(t.SavePath, t.Name)
		}
		switch t.State {
		case "error":
			d.State, d.Message = Failed, "qBittorrent reports an error"
		case "missingFiles":
			d.State, d.Message = Failed, "The files are missing"
		case "pausedUP", "stoppedUP":
			d.State, d.SeedDone = Completed, true
		case "uploading", "stalledUP", "queuedUP", "forcedUP":
			d.State = Completed
		case "pausedDL", "stoppedDL":
			d.State = Paused
		case "stalledDL":
			d.State, d.Message = Stalled, "No one is sharing it right now"
		case "metaDL", "forcedMetaDL":
			d.State, d.Message = Downloading, "Fetching the list of files"
			if t.Speed == 0 {
				d.State = Stalled
			}
		case "downloading", "forcedDL":
			d.State = Downloading
		default: // checking, moving, queued
			d.State = Queued
		}
		out = append(out, d)
	}
	return out, nil
}

func (q *qbittorrent) Remove(ctx context.Context, id string, files bool) error {
	_, err := q.form(ctx, "/api/v2/torrents/delete", url.Values{"hashes": {id}, "deleteFiles": {strconv.FormatBool(files)}})
	return err
}

// join adds a name to a folder in the style the folder uses.
func join(dir, name string) string {
	if strings.Contains(dir, `\`) && !strings.Contains(dir, "/") {
		return strings.TrimRight(dir, `\`) + `\` + name
	}
	return path.Join(dir, name)
}

// Transmission RPC.

type transmission struct {
	base
	mu      sync.Mutex
	session string
}

func (t *transmission) call(ctx context.Context, method string, args, out any) error {
	raw, err := json.Marshal(map[string]any{"method": method, "arguments": args})
	if err != nil {
		return err
	}
	addr := t.url
	if !strings.HasSuffix(addr, "/rpc") {
		addr += "/transmission/rpc"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, "POST", addr, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Transmission-Session-Id", t.session)
		if t.c.Username != "" || t.c.Password != "" {
			req.SetBasicAuth(t.c.Username, t.c.Password)
		}
		body, res, err := fetch.Do(t.http, req)
		if fetch.Status(err) == 409 && try == 0 {
			t.session = res.Header.Get("X-Transmission-Session-Id")
			continue
		}
		if err != nil {
			return err
		}
		ans := struct {
			Result    string `json:"result"`
			Arguments any    `json:"arguments"`
		}{Arguments: out}
		if err := json.Unmarshal(body, &ans); err != nil {
			return errors.New("the answer was not understood. Check the address")
		}
		if ans.Result != "success" {
			return fmt.Errorf("Transmission answered: %s", ans.Result)
		}
		return nil
	}
}

func (t *transmission) dir(ctx context.Context) (string, string, error) {
	var s struct {
		Version string `json:"version"`
		Dir     string `json:"download-dir"`
	}
	err := t.call(ctx, "session-get", map[string]any{}, &s)
	return s.Version, s.Dir, err
}

func (t *transmission) Test(ctx context.Context) (string, error) {
	v, _, err := t.dir(ctx)
	return v, err
}

func (t *transmission) Add(ctx context.Context, a Add) (string, error) {
	_, dir, err := t.dir(ctx)
	if err != nil {
		return "", err
	}
	// A folder of our own works on every version. Labels came later.
	args := map[string]any{"download-dir": join(dir, t.category()), "paused": a.Paused}
	if a.File.Magnet != "" {
		args["filename"] = a.File.Magnet
	} else {
		args["metainfo"] = base64.StdEncoding.EncodeToString(a.File.Data)
	}
	type added struct {
		ID   int    `json:"id"`
		Hash string `json:"hashString"`
	}
	var out struct {
		New *added `json:"torrent-added"`
		Dup *added `json:"torrent-duplicate"`
	}
	if err := t.call(ctx, "torrent-add", args, &out); err != nil {
		return "", err
	}
	x := out.New
	if x == nil {
		x = out.Dup
	}
	if x == nil {
		return "", errAdd
	}
	set := map[string]any{"ids": []string{x.Hash}}
	if a.SeedRatio > 0 {
		set["seedRatioLimit"], set["seedRatioMode"] = a.SeedRatio, 1
	}
	if a.SeedHours > 0 {
		set["seedIdleLimit"], set["seedIdleMode"] = a.SeedHours*60, 1
	}
	if a.Top {
		set["queuePosition"] = 0
	}
	if len(set) > 1 {
		if err := t.call(ctx, "torrent-set", set, nil); err != nil {
			return "", err
		}
	}
	return strings.ToLower(x.Hash), nil
}

func (t *transmission) List(ctx context.Context) ([]Download, error) {
	_, dir, err := t.dir(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		Torrents []struct {
			Hash     string  `json:"hashString"`
			Name     string  `json:"name"`
			Dir      string  `json:"downloadDir"`
			Status   int     `json:"status"`
			Size     int64   `json:"sizeWhenDone"`
			Left     int64   `json:"leftUntilDone"`
			Meta     float64 `json:"metadataPercentComplete"`
			Speed    int64   `json:"rateDownload"`
			ETA      int64   `json:"eta"`
			Error    int     `json:"error"`
			ErrorStr string  `json:"errorString"`
			Finished bool    `json:"isFinished"`
			Stalled  bool    `json:"isStalled"`
			Ratio    float64 `json:"uploadRatio"`
			Peers    int     `json:"peersConnected"`
			Seeds    int     `json:"peersSendingToUs"`
			Up       int64   `json:"rateUpload"`
			Place    int     `json:"queuePosition"`
			Added    int64   `json:"addedDate"`
		} `json:"torrents"`
	}
	fields := []string{"hashString", "name", "downloadDir", "status", "sizeWhenDone", "leftUntilDone", "metadataPercentComplete", "rateDownload", "eta", "error", "errorString", "isFinished", "isStalled", "uploadRatio", "peersConnected", "peersSendingToUs", "rateUpload", "queuePosition", "addedDate"}
	if err := t.call(ctx, "torrent-get", map[string]any{"fields": fields}, &out); err != nil {
		return nil, err
	}
	want := strings.TrimRight(join(dir, t.category()), `/\`)
	list := []Download{}
	for _, x := range out.Torrents {
		if strings.TrimRight(x.Dir, `/\`) != want {
			continue
		}
		d := Download{ID: strings.ToLower(x.Hash), Name: x.Name, Category: t.category(), Size: x.Size, Left: x.Left, Speed: x.Speed, ETA: max(0, x.ETA), Path: join(x.Dir, x.Name), Ratio: max(0, x.Ratio), Message: x.ErrorStr,
			Up: x.Up, Seeds: x.Seeds, Peers: max(0, x.Peers-x.Seeds), Place: x.Place + 1, AddedAt: x.Added * 1000}
		done := x.Left == 0 && x.Meta >= 1 && x.Size > 0
		switch {
		case x.Error == 3: // a problem on its own disk, not a tracker
			d.State = Failed
		case done && (x.Status == 0 || x.Status == 5 || x.Status == 6):
			d.State, d.SeedDone = Completed, x.Status == 0 && x.Finished
		case x.Status == 0:
			d.State = Paused
		case x.Status == 4 && (x.Stalled || x.Speed == 0 && x.Peers == 0):
			d.State = Stalled
		case x.Status == 4:
			d.State = Downloading
		default:
			d.State = Queued
		}
		list = append(list, d)
	}
	return list, nil
}

func (t *transmission) Remove(ctx context.Context, id string, files bool) error {
	return t.call(ctx, "torrent-remove", map[string]any{"ids": []string{id}, "delete-local-data": files}, nil)
}

// Deluge, through its web page's JSON-RPC.

type deluge struct {
	base
	mu sync.Mutex
	in bool
	n  int
}

type delugeError struct {
	Message string `json:"message"`
	Code    int    `json:"code"`
}

func (d *deluge) raw(ctx context.Context, out any, method string, params ...any) error {
	if params == nil {
		params = []any{}
	}
	d.n++
	ans := struct {
		Result any          `json:"result"`
		Error  *delugeError `json:"error"`
	}{Result: out}
	if err := fetch.JSON(ctx, d.http, "POST", d.url+"/json", map[string]any{"id": d.n, "method": method, "params": params}, &ans); err != nil {
		return err
	}
	if ans.Error != nil {
		if ans.Error.Code == 1 {
			d.in = false
		}
		return fmt.Errorf("Deluge answered: %s", ans.Error.Message)
	}
	return nil
}

func (d *deluge) call(ctx context.Context, out any, method string, params ...any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.in {
		if err := d.raw(ctx, out, method, params...); err == nil || d.in {
			return err
		}
	}
	var ok bool
	if err := d.raw(ctx, &ok, "auth.login", d.c.Password); err != nil {
		return err
	}
	if !ok {
		return errors.New("it refused the password")
	}
	d.in = true
	if err := d.raw(ctx, &ok, "web.connected"); err != nil {
		return err
	}
	if !ok { // the web page is not connected to a Deluge daemon yet
		var hosts [][]any
		if err := d.raw(ctx, &hosts, "web.get_hosts"); err != nil {
			return err
		}
		if len(hosts) == 0 || len(hosts[0]) == 0 {
			return errors.New("Deluge's web page is not connected to a Deluge daemon")
		}
		if err := d.raw(ctx, nil, "web.connect", hosts[0][0]); err != nil {
			return err
		}
		if err := d.raw(ctx, &ok, "web.connected"); err != nil || !ok {
			return errors.New("Deluge's web page can't reach the Deluge daemon. Check that the daemon is running")
		}
	}
	return d.raw(ctx, out, method, params...)
}

func (d *deluge) Test(ctx context.Context) (string, error) {
	var v string
	err := d.call(ctx, &v, "daemon.get_version")
	if err != nil {
		err = d.call(ctx, &v, "daemon.info") // Deluge 1
	}
	return v, err
}

func (d *deluge) dir(ctx context.Context) (string, error) {
	var c string
	err := d.call(ctx, &c, "core.get_config_value", "download_location")
	return join(c, d.category()), err
}

func (d *deluge) Add(ctx context.Context, a Add) (string, error) {
	dir, err := d.dir(ctx)
	if err != nil {
		return "", err
	}
	// The Label plugin is off by default, so our downloads are known by folder.
	opts := map[string]any{"download_location": dir, "add_paused": a.Paused}
	if a.SeedRatio > 0 {
		opts["stop_at_ratio"], opts["stop_ratio"] = true, a.SeedRatio
	}
	var id *string
	if a.File.Magnet != "" {
		err = d.call(ctx, &id, "core.add_torrent_magnet", a.File.Magnet, opts)
	} else {
		err = d.call(ctx, &id, "core.add_torrent_file", "download.torrent", base64.StdEncoding.EncodeToString(a.File.Data), opts)
	}
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "already") {
		return "", err
	}
	if id == nil && err == nil {
		return "", errAdd
	}
	if a.Top {
		_ = d.call(ctx, nil, "core.queue_top", []string{a.Hash}) // only changes the order
	}
	return a.Hash, nil
}

func (d *deluge) List(ctx context.Context) ([]Download, error) {
	dir, err := d.dir(ctx)
	if err != nil {
		return nil, err
	}
	var all map[string]struct {
		Name     string  `json:"name"`
		State    string  `json:"state"`
		Progress float64 `json:"progress"`
		Size     int64   `json:"total_wanted"`
		Speed    float64 `json:"download_payload_rate"`
		ETA      float64 `json:"eta"`
		SavePath string  `json:"save_path"`
		Message  string  `json:"message"`
		Ratio    float64 `json:"ratio"`
		Finished bool    `json:"is_finished"`
		Peers    int     `json:"num_peers"`
		Seeds    int     `json:"num_seeds"`
		Up       float64 `json:"upload_payload_rate"`
		Place    int     `json:"queue"`
		Added    float64 `json:"time_added"`
	}
	if err := d.call(ctx, &all, "core.get_torrents_status", map[string]any{}, []string{"name", "state", "progress", "total_wanted", "download_payload_rate", "eta", "save_path", "message", "ratio", "is_finished", "num_peers", "num_seeds", "upload_payload_rate", "queue", "time_added"}); err != nil {
		return nil, err
	}
	out := []Download{}
	for id, t := range all {
		if strings.TrimRight(t.SavePath, `/\`) != dir {
			continue
		}
		x := Download{ID: strings.ToLower(id), Name: t.Name, Category: d.category(), Size: t.Size, Left: left(t.Size, t.Progress/100), Speed: int64(t.Speed), ETA: max(0, int64(t.ETA)), Path: join(t.SavePath, t.Name), Ratio: max(0, t.Ratio),
			Up: int64(t.Up), Seeds: t.Seeds, Peers: t.Peers, Place: max(0, t.Place+1), AddedAt: int64(t.Added * 1000)}
		switch {
		case t.State == "Error":
			x.State, x.Message = Failed, t.Message
		case t.Finished && t.State != "Checking" && t.State != "Moving":
			x.State, x.SeedDone = Completed, t.State == "Paused"
		case t.State == "Paused":
			x.State = Paused
		case t.State == "Downloading" && t.Speed == 0 && t.Peers == 0:
			x.State = Stalled
		case t.State == "Downloading":
			x.State = Downloading
		default:
			x.State = Queued
		}
		out = append(out, x)
	}
	return out, nil
}

func (d *deluge) Remove(ctx context.Context, id string, files bool) error {
	return d.call(ctx, nil, "core.remove_torrent", id, files)
}

// rTorrent, over XML-RPC.

type rtorrent struct{ base }

type xmlValue struct {
	String *string    `xml:"string"`
	I4     *string    `xml:"i4"`
	I8     *string    `xml:"i8"`
	Int    *string    `xml:"int"`
	Array  []xmlValue `xml:"array>data>value"`
	Text   string     `xml:",chardata"`
}

func (v xmlValue) text() string {
	for _, s := range []*string{v.String, v.I8, v.I4, v.Int} {
		if s != nil {
			return *s
		}
	}
	return strings.TrimSpace(v.Text)
}

func (v xmlValue) num() int64 {
	n, _ := strconv.ParseInt(v.text(), 10, 64)
	return n
}

func (r *rtorrent) call(ctx context.Context, method string, args ...any) (xmlValue, error) {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0"?><methodCall><methodName>` + method + `</methodName><params>`)
	for _, a := range args {
		b.WriteString("<param><value>")
		switch x := a.(type) {
		case []byte:
			b.WriteString("<base64>" + base64.StdEncoding.EncodeToString(x) + "</base64>")
		case string:
			b.WriteString("<string>")
			if err := xml.EscapeText(&b, []byte(x)); err != nil {
				return xmlValue{}, err
			}
			b.WriteString("</string>")
		case int64:
			fmt.Fprintf(&b, "<i8>%d</i8>", x)
		}
		b.WriteString("</value></param>")
	}
	b.WriteString("</params></methodCall>")
	req, err := http.NewRequestWithContext(ctx, "POST", r.url, &b)
	if err != nil {
		return xmlValue{}, err
	}
	req.Header.Set("Content-Type", "text/xml")
	if r.c.Username != "" {
		req.SetBasicAuth(r.c.Username, r.c.Password)
	}
	raw, _, err := fetch.Do(r.http, req)
	if err != nil {
		return xmlValue{}, err
	}
	var ans struct {
		Value xmlValue `xml:"params>param>value"`
		Fault *struct {
			Members []struct {
				Name  string   `xml:"name"`
				Value xmlValue `xml:"value"`
			} `xml:"value>struct>member"`
		} `xml:"fault"`
	}
	if err := xml.Unmarshal(raw, &ans); err != nil {
		return xmlValue{}, errors.New("the answer was not understood. The address usually ends in /RPC2")
	}
	if ans.Fault != nil {
		for _, m := range ans.Fault.Members {
			if m.Name == "faultString" {
				return xmlValue{}, fmt.Errorf("rTorrent answered: %s", m.Value.text())
			}
		}
		return xmlValue{}, errAdd
	}
	return ans.Value, nil
}

func (r *rtorrent) Test(ctx context.Context) (string, error) {
	v, err := r.call(ctx, "system.client_version")
	return v.text(), err
}

func (r *rtorrent) Add(ctx context.Context, a Add) (string, error) {
	label := "d.custom1.set=" + url.PathEscape(r.category())
	start, raw := "load.start", "load.raw_start"
	if a.Paused {
		start, raw = "load.normal", "load.raw"
	}
	var err error
	if a.File.Magnet != "" {
		_, err = r.call(ctx, start, "", a.File.Magnet, label)
	} else {
		_, err = r.call(ctx, raw, "", a.File.Data, label)
	}
	if err != nil {
		return "", err
	}
	// rTorrent accepts anything and only later shows whether it loaded.
	for range 20 {
		if _, err := r.call(ctx, "d.name", strings.ToUpper(a.Hash)); err == nil {
			return a.Hash, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return "", errAdd
}

func (r *rtorrent) List(ctx context.Context) ([]Download, error) {
	v, err := r.call(ctx, "d.multicall2", "", "main", "d.hash=", "d.name=", "d.custom1=", "d.size_bytes=", "d.left_bytes=", "d.down.rate=", "d.base_path=", "d.ratio=", "d.complete=", "d.is_active=", "d.is_open=", "d.message=", "d.state=", "d.peers_connected=", "d.up.rate=", "d.peers_complete=")
	if err != nil {
		return nil, err
	}
	out := []Download{}
	for _, row := range v.Array {
		f := row.Array
		if len(f) < 16 {
			continue
		}
		label, _ := url.PathUnescape(f[2].text())
		if label != r.category() {
			continue
		}
		d := Download{ID: strings.ToLower(f[0].text()), Name: f[1].text(), Category: label, Size: f[3].num(), Left: f[4].num(), Speed: f[5].num(), Path: f[6].text(), Ratio: float64(f[7].num()) / 1000,
			Up: f[14].num(), Seeds: int(f[15].num()), Peers: int(max(0, f[13].num()-f[15].num()))}
		if d.Speed > 0 {
			d.ETA = d.Left / d.Speed
		}
		switch {
		case f[8].num() == 1:
			d.State, d.SeedDone = Completed, f[12].num() == 0
		case f[12].num() == 0 || f[9].num() == 0:
			d.State = Paused
		case d.Speed == 0 && f[13].num() == 0:
			d.State, d.Message = Stalled, f[11].text()
		default:
			d.State = Downloading
		}
		out = append(out, d)
	}
	return out, nil
}

// Remove leaves the files, because rTorrent cannot delete them itself. The
// caller deletes what it can reach.
func (r *rtorrent) Remove(ctx context.Context, id string, _ bool) error {
	_, err := r.call(ctx, "d.erase", strings.ToUpper(id))
	return err
}

// Synology Download Station.

type synology struct {
	base
	mu  sync.Mutex
	sid string
}

type synoAnswer struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   struct {
		Code int `json:"code"`
	} `json:"error"`
}

func (s *synology) get(ctx context.Context, p string, v url.Values) (json.RawMessage, int, error) {
	var a synoAnswer
	req, err := http.NewRequestWithContext(ctx, "POST", s.url+"/webapi/"+p, strings.NewReader(v.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	raw, _, err := fetch.Do(s.http, req)
	if err != nil {
		return nil, 0, err
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, 0, errors.New("the answer was not understood. Use the address of DSM, such as http://192.168.1.5:5000")
	}
	if !a.Success {
		return nil, a.Error.Code, fmt.Errorf("Download Station answered with error %d", a.Error.Code)
	}
	return a.Data, 0, nil
}

func (s *synology) login(ctx context.Context) error {
	if s.sid != "" {
		return nil
	}
	data, code, err := s.get(ctx, "auth.cgi", url.Values{"api": {"SYNO.API.Auth"}, "version": {"3"}, "method": {"login"}, "account": {s.c.Username}, "passwd": {s.c.Password}, "session": {"DownloadStation"}, "format": {"sid"}})
	switch code {
	case 0:
	case 400, 401:
		return errors.New("it refused the user name or password")
	case 402:
		return errors.New("this account may not use Download Station")
	case 403, 404:
		return errors.New("this account uses two-factor sign-in. Make a separate account for Video Plus without it")
	}
	if err != nil {
		return err
	}
	var x struct {
		SID string `json:"sid"`
	}
	if json.Unmarshal(data, &x) != nil || x.SID == "" {
		return errors.New("it did not sign in")
	}
	s.sid = x.SID
	return nil
}

func (s *synology) call(ctx context.Context, p string, v url.Values) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for try := 0; ; try++ {
		if err := s.login(ctx); err != nil {
			return nil, err
		}
		v.Set("_sid", s.sid)
		data, code, err := s.get(ctx, "DownloadStation/"+p, v)
		if (code == 105 || code == 106 || code == 107 || code == 119) && try == 0 {
			s.sid = ""
			continue
		}
		return data, err
	}
}

func (s *synology) Test(ctx context.Context) (string, error) {
	data, err := s.call(ctx, "info.cgi", url.Values{"api": {"SYNO.DownloadStation.Info"}, "version": {"1"}, "method": {"getinfo"}})
	var x struct {
		Version string `json:"version_string"`
	}
	if err == nil {
		err = json.Unmarshal(data, &x)
	}
	return x.Version, err
}

func (s *synology) config(ctx context.Context) (string, error) {
	data, err := s.call(ctx, "info.cgi", url.Values{"api": {"SYNO.DownloadStation.Info"}, "version": {"1"}, "method": {"getconfig"}})
	var x struct {
		Dir string `json:"default_destination"`
	}
	if err == nil {
		err = json.Unmarshal(data, &x)
	}
	return x.Dir, err
}

func (s *synology) ids(ctx context.Context) (map[string]bool, error) {
	list, err := s.List(ctx)
	ids := map[string]bool{}
	for _, d := range list {
		ids[d.ID] = true
	}
	return ids, err
}

func (s *synology) Add(ctx context.Context, a Add) (string, error) {
	before, err := s.ids(ctx)
	if err != nil {
		return "", err
	}
	v := url.Values{"api": {"SYNO.DownloadStation.Task"}, "version": {"1"}, "method": {"create"}}
	if s.c.Category != "" { // here the category is a shared folder, such as downloads/video
		v.Set("destination", s.c.Category)
	}
	if a.File.Magnet != "" {
		v.Set("uri", a.File.Magnet)
		if _, err := s.call(ctx, "task.cgi", v); err != nil {
			return "", err
		}
	} else {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		v.Set("_sid", s.sid)
		for k := range v {
			w.WriteField(k, v.Get(k))
		}
		name := "download.torrent"
		if s.c.Protocol == "usenet" {
			name = safeName(a.Name) + ".nzb"
		}
		f, err := w.CreateFormFile("file", name) // has to be the last field
		if err != nil {
			return "", err
		}
		f.Write(a.File.Data)
		w.Close()
		req, err := http.NewRequestWithContext(ctx, "POST", s.url+"/webapi/DownloadStation/task.cgi", &b)
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", w.FormDataContentType())
		raw, _, err := fetch.Do(s.http, req)
		if err != nil {
			return "", err
		}
		var ans synoAnswer
		if json.Unmarshal(raw, &ans) != nil || !ans.Success {
			return "", fmt.Errorf("Download Station did not accept it (error %d)", ans.Error.Code)
		}
	}
	// It does not say which id the new task has.
	for range 20 {
		now, err := s.ids(ctx)
		if err != nil {
			return "", err
		}
		for id := range now {
			if !before[id] {
				return id, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return "", errAdd
}

func (s *synology) List(ctx context.Context) ([]Download, error) {
	data, err := s.call(ctx, "task.cgi", url.Values{"api": {"SYNO.DownloadStation.Task"}, "version": {"1"}, "method": {"list"}, "additional": {"detail,transfer"}})
	if err != nil {
		return nil, err
	}
	var x struct {
		Tasks []struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Title      string `json:"title"`
			Size       int64  `json:"size"`
			Status     string `json:"status"`
			Additional struct {
				Detail struct {
					Destination string `json:"destination"`
				} `json:"detail"`
				Transfer struct {
					Downloaded int64 `json:"size_downloaded"`
					Uploaded   int64 `json:"size_uploaded"`
					Speed      int64 `json:"speed_download"`
					UpSpeed    int64 `json:"speed_upload"`
				} `json:"transfer"`
			} `json:"additional"`
			StatusExtra struct {
				Error string `json:"error_detail"`
			} `json:"status_extra"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &x); err != nil {
		return nil, errors.New("the answer was not understood")
	}
	want := strings.Trim(s.c.Category, "/")
	out := []Download{}
	for _, t := range x.Tasks {
		dest := t.Additional.Detail.Destination
		if want != "" && strings.Trim(dest, "/") != want || (t.Type == "nzb") != (s.c.Protocol == "usenet") {
			continue
		}
		d := Download{ID: t.ID, Name: t.Title, Category: dest, Size: t.Size, Left: max(0, t.Size-t.Additional.Transfer.Downloaded), Speed: t.Additional.Transfer.Speed, Up: t.Additional.Transfer.UpSpeed, Path: "/" + path.Join(dest, t.Title)}
		if d.Speed > 0 {
			d.ETA = d.Left / d.Speed
		}
		if t.Size > 0 {
			d.Ratio = math.Round(float64(t.Additional.Transfer.Uploaded)/float64(t.Size)*100) / 100
		}
		switch t.Status {
		case "finished":
			d.State, d.SeedDone = Completed, true
		case "seeding":
			d.State = Completed
		case "error":
			d.State, d.Message = Failed, strings.ReplaceAll(t.StatusExtra.Error, "_", " ")
		case "paused":
			d.State = Paused
		case "downloading":
			d.State = Downloading
			if d.Speed == 0 {
				d.State = Stalled
			}
		default:
			d.State = Queued
		}
		out = append(out, d)
	}
	return out, nil
}

// Remove leaves finished files, because Download Station keeps them.
func (s *synology) Remove(ctx context.Context, id string, _ bool) error {
	_, err := s.call(ctx, "task.cgi", url.Values{"api": {"SYNO.DownloadStation.Task"}, "version": {"1"}, "method": {"delete"}, "id": {id}, "force_complete": {"false"}})
	return err
}
