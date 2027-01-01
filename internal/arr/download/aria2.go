package download

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

// aria2 is the RPC of aria2.
type aria2 struct{ base }

func (a *aria2) call(ctx context.Context, out any, method string, params ...any) error {
	if a.c.Password != "" {
		params = append([]any{"token:" + a.c.Password}, params...)
	}
	if params == nil {
		params = []any{}
	}
	u := a.url
	if !strings.HasSuffix(u, "/jsonrpc") {
		u += "/jsonrpc"
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	err := fetch.JSON(ctx, a.http, "POST", u, map[string]any{"jsonrpc": "2.0", "id": "videoplus", "method": "aria2." + method, "params": params}, &r)
	if fetch.Status(err) == 400 { // what it answers to a wrong secret
		return errors.New("aria2 refused. Check the RPC secret")
	}
	if err != nil {
		return err
	}
	if r.Error != nil {
		if r.Error.Message == "Unauthorized" {
			return errors.New("the RPC secret is wrong")
		}
		return errors.New("aria2 says: " + r.Error.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Result, out)
}

func (a *aria2) Test(ctx context.Context) (string, error) {
	var v struct {
		Version  string   `json:"version"`
		Features []string `json:"enabledFeatures"`
	}
	return v.Version, a.call(ctx, &v, "getVersion")
}

// folder is where our downloads go, so they can be told from others.
func (a *aria2) folder(ctx context.Context) (string, error) {
	var o struct {
		Dir string `json:"dir"`
	}
	if err := a.call(ctx, &o, "getGlobalOption"); err != nil {
		return "", err
	}
	return strings.TrimRight(o.Dir, `/\`) + "/" + a.category(), nil
}

type aria2Item struct {
	GID      string   `json:"gid"`
	Status   string   `json:"status"`
	Total    int64    `json:"totalLength,string"`
	Done     int64    `json:"completedLength,string"`
	Sent     int64    `json:"uploadLength,string"`
	Speed    int64    `json:"downloadSpeed,string"`
	Up       int64    `json:"uploadSpeed,string"`
	Hash     string   `json:"infoHash"`
	Seeds    int      `json:"numSeeders,string"`
	Conns    int      `json:"connections,string"`
	Dir      string   `json:"dir"`
	Error    string   `json:"errorMessage"`
	Followed []string `json:"followedBy"`
	Files    []struct {
		Index    int    `json:"index,string"`
		Path     string `json:"path"`
		Length   int64  `json:"length,string"`
		Done     int64  `json:"completedLength,string"`
		Selected string `json:"selected"`
	} `json:"files"`
	Torrent struct {
		Announce [][]string `json:"announceList"`
		Info     struct {
			Name string `json:"name"`
		} `json:"info"`
	} `json:"bittorrent"`
}

// all returns our torrents, in the order of the queue.
func (a *aria2) all(ctx context.Context) ([]aria2Item, error) {
	dir, err := a.folder(ctx)
	if err != nil {
		return nil, err
	}
	var active, waiting, stopped []aria2Item
	if err := errors.Join(a.call(ctx, &active, "tellActive"), a.call(ctx, &waiting, "tellWaiting", 0, 1000), a.call(ctx, &stopped, "tellStopped", 0, 1000)); err != nil {
		return nil, err
	}
	out := []aria2Item{}
	seen := map[string]bool{}
	for _, l := range [][]aria2Item{active, waiting, stopped} {
		for _, x := range l {
			// A magnet link becomes a second entry once its details are there.
			if x.Hash == "" || len(x.Followed) > 0 || x.Status == "removed" || seen[x.Hash] || !strings.EqualFold(strings.TrimRight(x.Dir, `/\`), dir) {
				continue
			}
			seen[x.Hash] = true
			out = append(out, x)
		}
	}
	return out, nil
}

func (a *aria2) one(ctx context.Context, id string) (aria2Item, error) {
	l, err := a.all(ctx)
	if err != nil {
		return aria2Item{}, err
	}
	for _, x := range l {
		if strings.EqualFold(x.Hash, id) {
			return x, nil
		}
	}
	return aria2Item{}, errGone
}

func (a *aria2) Add(ctx context.Context, v Add) (string, error) {
	if _, err := a.one(ctx, v.Hash); err == nil {
		return v.Hash, nil // it was there already
	} else if !errors.Is(err, errGone) {
		return "", err
	}
	dir, err := a.folder(ctx)
	if err != nil {
		return "", err
	}
	o := map[string]string{"dir": dir, "bt-save-metadata": "true"}
	if v.Paused {
		o["pause"] = "true"
	}
	if v.SeedRatio > 0 {
		o["seed-ratio"] = strconv.FormatFloat(v.SeedRatio, 'f', 2, 64)
	}
	if v.SeedHours > 0 {
		o["seed-time"] = strconv.Itoa(v.SeedHours * 60)
	}
	where := []any{}
	if v.Top {
		where = append(where, 0)
	}
	if v.File.Magnet != "" {
		err = a.call(ctx, nil, "addUri", append([]any{[]string{v.File.Magnet}, o}, where...)...)
	} else {
		err = a.call(ctx, nil, "addTorrent", append([]any{base64.StdEncoding.EncodeToString(v.File.Data), []string{}, o}, where...)...)
	}
	return v.Hash, err
}

func (a *aria2) List(ctx context.Context) ([]Download, error) {
	l, err := a.all(ctx)
	if err != nil {
		return nil, err
	}
	out := []Download{}
	place := 0
	for _, x := range l {
		d := Download{ID: x.Hash, Name: x.Torrent.Info.Name, Size: x.Total, Left: max(0, x.Total-x.Done), Speed: x.Speed, Up: x.Up, Seeds: x.Seeds, Peers: max(0, x.Conns-x.Seeds), Path: join(x.Dir, x.Torrent.Info.Name), State: Queued}
		if d.Name == "" {
			d.Name, d.Path = x.Hash, ""
		}
		if x.Total > 0 {
			d.Ratio = float64(x.Sent) / float64(x.Total)
		}
		done := x.Total > 0 && x.Done >= x.Total && x.Torrent.Info.Name != ""
		switch {
		case done:
			d.State, d.SeedDone = Completed, x.Status == "complete"
		case x.Status == "error":
			d.State, d.Message = Failed, x.Error
		case x.Status == "paused":
			d.State = Paused
		case x.Status == "active":
			d.State = Downloading
			if x.Conns == 0 && x.Speed == 0 {
				d.State, d.Message = Stalled, "No one is sharing it right now"
			} else if x.Speed > 0 {
				d.ETA = d.Left / x.Speed
			}
		}
		if x.Status == "waiting" || x.Status == "paused" {
			place++
			d.Place = place
		}
		out = append(out, d)
	}
	return out, nil
}

// Remove takes a download off the list. aria2 itself never deletes files, which
// ErrFilesStay reports.
func (a *aria2) Remove(ctx context.Context, id string, files bool) error {
	x, err := a.one(ctx, id)
	if errors.Is(err, errGone) {
		return nil
	}
	if err != nil {
		return err
	}
	if x.Status == "active" || x.Status == "waiting" || x.Status == "paused" {
		if err := a.call(ctx, nil, "forceRemove", x.GID); err != nil {
			return err
		}
	}
	// It is refused while the download is still being stopped.
	for range 20 {
		if err = a.call(ctx, nil, "removeDownloadResult", x.GID); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if err == nil && files && x.Total > 0 {
		return fmt.Errorf("%w in %s", ErrFilesStay, x.Dir)
	}
	return err
}

func (a *aria2) Can() []string {
	return []string{CanPause, CanOrder, CanFiles, CanPeers, CanTrackers, CanLimit, CanSeed, CanSpeed}
}

func (a *aria2) Pause(ctx context.Context, id string, hold bool) error {
	x, err := a.one(ctx, id)
	if err != nil {
		return err
	}
	if hold {
		return a.call(ctx, nil, "pause", x.GID)
	}
	return a.call(ctx, nil, "unpause", x.GID)
}

func (a *aria2) Order(ctx context.Context, id, where string) error {
	x, err := a.one(ctx, id)
	if err != nil {
		return err
	}
	pos, how := 0, "POS_CUR"
	switch where {
	case "top":
		how = "POS_SET"
	case "up":
		pos = -1
	case "down":
		pos = 1
	case "bottom":
		how = "POS_END"
	default:
		return errOrder
	}
	if x.Status != "waiting" && x.Status != "paused" {
		return errors.New("aria2 can only move downloads that wait")
	}
	return a.call(ctx, nil, "changePosition", x.GID, pos, how)
}

func (a *aria2) Detail(ctx context.Context, id string) (Detail, error) {
	d := detail()
	x, err := a.one(ctx, id)
	if err != nil {
		return d, err
	}
	for i, f := range x.Files {
		p := Normal
		if f.Selected == "false" {
			p = Skip
		}
		d.Files = append(d.Files, Item{i, strings.TrimPrefix(strings.TrimPrefix(f.Path, x.Dir), "/"), f.Length, part(f.Done, f.Length), p})
	}
	for _, tier := range x.Torrent.Announce {
		for _, t := range tier {
			d.Trackers = append(d.Trackers, Tracker{Host: host(t)})
		}
	}
	if x.Status == "active" {
		var peers []struct {
			ID   string `json:"peerId"`
			IP   string `json:"ip"`
			Port string `json:"port"`
			Down int64  `json:"downloadSpeed,string"`
			Up   int64  `json:"uploadSpeed,string"`
			Seed string `json:"seeder"`
		}
		if err := a.call(ctx, &peers, "getPeers", x.GID); err != nil {
			return d, err
		}
		for _, p := range peers {
			v := Peer{Address: net.JoinHostPort(p.IP, p.Port), Down: p.Down, Up: p.Up}
			if p.Seed == "true" {
				v.Done = 1
			}
			if id, err := url.PathUnescape(p.ID); err == nil && len(id) > 7 && id[0] == '-' {
				v.Client = id[1:7]
			}
			d.Peers = append(d.Peers, v)
		}
		sortPeers(d.Peers)
	}
	var o struct {
		Down  int64   `json:"max-download-limit,string"`
		Up    int64   `json:"max-upload-limit,string"`
		Ratio float64 `json:"seed-ratio,string"`
		Time  float64 `json:"seed-time,string"`
		Extra string  `json:"bt-tracker"`
	}
	if err := a.call(ctx, &o, "getOption", x.GID); err != nil {
		return d, err
	}
	for _, t := range strings.FieldsFunc(o.Extra, func(r rune) bool { return r == ',' }) {
		d.Trackers = append(d.Trackers, Tracker{Host: host(t)})
	}
	d.Options = Options{Speed: Speed{o.Down, o.Up}, Ratio: o.Ratio, Hours: int(o.Time) / 60}
	return d, nil
}

func (a *aria2) Change(ctx context.Context, id string, c Change) error {
	x, err := a.one(ctx, id)
	if err != nil {
		return err
	}
	set := map[string]string{}
	if len(c.Files) > 0 {
		l := []string{}
		for i, f := range x.Files {
			p, ok := c.Files[i]
			if ok && p != Skip || !ok && f.Selected != "false" {
				l = append(l, strconv.Itoa(f.Index))
			}
		}
		set["select-file"] = strings.Join(l, ",")
	}
	if len(c.Trackers) > 0 {
		var o struct {
			Extra string `json:"bt-tracker"`
		}
		if err := a.call(ctx, &o, "getOption", x.GID); err != nil {
			return err
		}
		if o.Extra != "" {
			o.Extra += ","
		}
		set["bt-tracker"] = o.Extra + strings.Join(c.Trackers, ",")
	}
	if o := c.Options; o != nil {
		set["max-download-limit"], set["max-upload-limit"] = strconv.FormatInt(o.Down, 10), strconv.FormatInt(o.Up, 10)
		if o.Ratio > 0 {
			set["seed-ratio"] = strconv.FormatFloat(o.Ratio, 'f', 2, 64)
		}
		if o.Hours > 0 {
			set["seed-time"] = strconv.Itoa(o.Hours * 60)
		}
	}
	if len(set) == 0 {
		return nil
	}
	return a.call(ctx, nil, "changeOption", x.GID, set)
}

func (a *aria2) Status(ctx context.Context) (Status, error) {
	var s struct {
		Down int64 `json:"downloadSpeed,string"`
		Up   int64 `json:"uploadSpeed,string"`
	}
	var o struct {
		Down int64 `json:"max-overall-download-limit,string"`
		Up   int64 `json:"max-overall-upload-limit,string"`
	}
	err := errors.Join(a.call(ctx, &s, "getGlobalStat"), a.call(ctx, &o, "getGlobalOption"))
	return Status{Down: s.Down, Up: s.Up, Limit: Speed{o.Down, o.Up}}, err
}

func (a *aria2) SetSpeed(ctx context.Context, s Speed) error {
	return a.call(ctx, nil, "changeGlobalOption", map[string]string{"max-overall-download-limit": strconv.FormatInt(s.Down, 10), "max-overall-upload-limit": strconv.FormatInt(s.Up, 10)})
}
