package download

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/arr/fetch"
)

func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`/\:*?"<>|`, r) {
			return -1
		}
		return r
	}, s)
	return strings.Trim(s, ". ")
}

// SABnzbd.

type sabnzbd struct{ base }

func (s *sabnzbd) call(ctx context.Context, v url.Values, file []byte, name string, out any) error {
	v.Set("output", "json")
	v.Set("apikey", s.c.APIKey)
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k := range v {
		w.WriteField(k, v.Get(k))
	}
	if file != nil {
		f, err := w.CreateFormFile("name", name)
		if err != nil {
			return err
		}
		f.Write(file)
	}
	w.Close()
	addr := s.url
	if !strings.HasSuffix(addr, "/api") {
		addr += "/api"
	}
	req, err := http.NewRequestWithContext(ctx, "POST", addr, &b)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	raw, _, err := fetch.Do(s.http, req)
	if err != nil {
		return err
	}
	var bad struct {
		Status *bool  `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(raw, &bad); err == nil && bad.Error != "" {
		return fmt.Errorf("SABnzbd answered: %s", bad.Error)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("the answer was not understood. Check the address and API key")
	}
	return nil
}

func (s *sabnzbd) Test(ctx context.Context) (string, error) {
	var q struct {
		Queue struct {
			Version string `json:"version"`
		} `json:"queue"`
	}
	if err := s.call(ctx, url.Values{"mode": {"queue"}, "limit": {"1"}}, nil, "", &q); err != nil {
		return "", err
	}
	if q.Queue.Version == "" {
		var v struct {
			Version string `json:"version"`
		}
		err := s.call(ctx, url.Values{"mode": {"version"}}, nil, "", &v)
		return v.Version, err
	}
	return q.Queue.Version, nil
}

func (s *sabnzbd) Add(ctx context.Context, a Add) (string, error) {
	// An unknown category falls back to the default one, and then our downloads
	// could not be told apart. This makes it if it is missing.
	var cats struct {
		Categories []string `json:"categories"`
	}
	if err := s.call(ctx, url.Values{"mode": {"get_cats"}}, nil, "", &cats); err != nil {
		return "", err
	}
	found := false
	for _, c := range cats.Categories {
		found = found || strings.EqualFold(c, s.category())
	}
	if !found {
		var any map[string]any
		if err := s.call(ctx, url.Values{"mode": {"set_config"}, "section": {"categories"}, "name": {s.category()}, "dir": {s.category()}}, nil, "", &any); err != nil {
			return "", err
		}
	}
	v := url.Values{"mode": {"addfile"}, "cat": {s.category()}, "nzbname": {safeName(a.Name)}}
	if a.Top {
		v.Set("priority", "1")
	}
	if a.Paused {
		v.Set("priority", "-2")
	}
	var out struct {
		IDs []string `json:"nzo_ids"`
	}
	if err := s.call(ctx, v, a.File.Data, safeName(a.Name)+".nzb", &out); err != nil {
		return "", err
	}
	if len(out.IDs) == 0 {
		return "", errAdd
	}
	return out.IDs[0], nil
}

func (s *sabnzbd) List(ctx context.Context) ([]Download, error) {
	var q struct {
		Queue struct {
			Paused bool   `json:"paused"`
			Speed  string `json:"kbpersec"`
			Slots  []struct {
				ID       string `json:"nzo_id"`
				Name     string `json:"filename"`
				Category string `json:"cat"`
				Status   string `json:"status"`
				MB       string `json:"mb"`
				Left     string `json:"mbleft"`
				Time     string `json:"timeleft"`
			} `json:"slots"`
		} `json:"queue"`
	}
	if err := s.call(ctx, url.Values{"mode": {"queue"}, "limit": {"500"}}, nil, "", &q); err != nil {
		return nil, err
	}
	mb := func(v string) int64 {
		f, _ := strconv.ParseFloat(v, 64)
		return int64(f * 1024 * 1024)
	}
	out := []Download{}
	for i, x := range q.Queue.Slots {
		if !strings.EqualFold(x.Category, s.category()) {
			continue
		}
		d := Download{ID: x.ID, Name: x.Name, Category: x.Category, Size: mb(x.MB), Left: mb(x.Left), ETA: clock(x.Time), State: Queued, Place: i + 1}
		switch {
		case x.Status == "Paused" || q.Queue.Paused:
			d.State = Paused
		case x.Status == "Downloading":
			d.State = Downloading
			kb, _ := strconv.ParseFloat(q.Queue.Speed, 64)
			d.Speed = int64(kb * 1024)
		}
		if strings.HasPrefix(x.Name, "ENCRYPTED") {
			d.State, d.Message = Failed, "It needs a password"
		}
		out = append(out, d)
	}
	var h struct {
		History struct {
			Slots []struct {
				ID       string `json:"nzo_id"`
				Name     string `json:"name"`
				Category string `json:"category"`
				Status   string `json:"status"`
				Fail     string `json:"fail_message"`
				Bytes    int64  `json:"bytes"`
				Storage  string `json:"storage"`
			} `json:"slots"`
		} `json:"history"`
	}
	if err := s.call(ctx, url.Values{"mode": {"history"}, "limit": {"200"}}, nil, "", &h); err != nil {
		return nil, err
	}
	for _, x := range h.History.Slots {
		if !strings.EqualFold(x.Category, s.category()) {
			continue
		}
		d := Download{ID: x.ID, Name: x.Name, Category: x.Category, Size: x.Bytes, Path: x.Storage, Message: x.Fail}
		switch x.Status {
		case "Completed":
			d.State, d.SeedDone = Completed, true
		case "Failed":
			d.State = Failed
		default: // unpacking, repairing
			d.State, d.Message = Queued, x.Status
		}
		out = append(out, d)
	}
	return out, nil
}

// clock reads 1:02:03:04 as seconds.
func clock(s string) int64 {
	var total int64
	unit := []int64{1, 60, 3600, 86400}
	parts := strings.Split(s, ":")
	for i := range parts {
		n, _ := strconv.ParseInt(parts[len(parts)-1-i], 10, 64)
		if i < len(unit) {
			total += n * unit[i]
		}
	}
	return total
}

func (s *sabnzbd) Remove(ctx context.Context, id string, files bool) error {
	del := "0"
	if files {
		del = "1"
	}
	var a map[string]any
	if err := s.call(ctx, url.Values{"mode": {"queue"}, "name": {"delete"}, "value": {id}, "del_files": {del}}, nil, "", &a); err != nil {
		return err
	}
	return s.call(ctx, url.Values{"mode": {"history"}, "name": {"delete"}, "value": {id}, "del_files": {del}}, nil, "", &a)
}

// NZBGet.

type nzbget struct{ base }

func (n *nzbget) call(ctx context.Context, out any, method string, params ...any) error {
	if params == nil {
		params = []any{}
	}
	ans := struct {
		Result any `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}{Result: out}
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte(n.c.Username+":"+n.c.Password))
	if err := fetch.JSON(ctx, n.http, "POST", n.url+"/jsonrpc", map[string]any{"method": method, "params": params, "id": 1}, &ans, "Authorization", auth); err != nil {
		return err
	}
	if ans.Error != nil {
		return fmt.Errorf("NZBGet answered: %s", ans.Error.Message)
	}
	return nil
}

func (n *nzbget) Test(ctx context.Context) (string, error) {
	var v string
	err := n.call(ctx, &v, "version")
	return v, err
}

func (n *nzbget) Add(ctx context.Context, a Add) (string, error) {
	priority := 0
	if a.Top {
		priority = 50
	}
	var id int
	if err := n.call(ctx, &id, "append", safeName(a.Name)+".nzb", base64.StdEncoding.EncodeToString(a.File.Data), n.category(), priority, false, a.Paused, "", 0, "all", []any{}); err != nil {
		return "", err
	}
	if id <= 0 {
		return "", errAdd
	}
	return strconv.Itoa(id), nil
}

func size(hi, lo uint32) int64 { return int64(hi)<<32 | int64(lo) }

func (n *nzbget) List(ctx context.Context) ([]Download, error) {
	var groups []struct {
		ID       int    `json:"NZBID"`
		Name     string `json:"NZBName"`
		Category string `json:"Category"`
		Status   string `json:"Status"`
		SizeHi   uint32 `json:"FileSizeHi"`
		SizeLo   uint32 `json:"FileSizeLo"`
		LeftHi   uint32 `json:"RemainingSizeHi"`
		LeftLo   uint32 `json:"RemainingSizeLo"`
		HeldHi   uint32 `json:"PausedSizeHi"`
		HeldLo   uint32 `json:"PausedSizeLo"`
	}
	if err := n.call(ctx, &groups, "listgroups", 0); err != nil {
		return nil, err
	}
	var st struct {
		Rate int64 `json:"DownloadRate"`
	}
	if err := n.call(ctx, &st, "status"); err != nil {
		return nil, err
	}
	out := []Download{}
	for i, g := range groups {
		if !strings.EqualFold(g.Category, n.category()) {
			continue
		}
		d := Download{ID: strconv.Itoa(g.ID), Name: g.Name, Category: g.Category, Size: size(g.SizeHi, g.SizeLo), Left: size(g.LeftHi, g.LeftLo), State: Queued, Place: i + 1}
		switch g.Status {
		case "PAUSED":
			d.State = Paused
		case "DOWNLOADING", "FETCHING":
			d.State, d.Speed = Downloading, st.Rate
			if st.Rate > 0 {
				d.ETA = d.Left / st.Rate
			}
		}
		// Parts it is busy with still count as downloading.
		if d.Left > 0 && size(g.HeldHi, g.HeldLo) >= d.Left {
			d.State, d.Speed, d.ETA = Paused, 0, 0
		}
		out = append(out, d)
	}
	var hist []struct {
		ID       int    `json:"NZBID"`
		Name     string `json:"Name"`
		Category string `json:"Category"`
		Status   string `json:"Status"`
		SizeHi   uint32 `json:"FileSizeHi"`
		SizeLo   uint32 `json:"FileSizeLo"`
		Dest     string `json:"DestDir"`
		Final    string `json:"FinalDir"`
	}
	if err := n.call(ctx, &hist, "history", false); err != nil {
		return nil, err
	}
	for _, h := range hist {
		if !strings.EqualFold(h.Category, n.category()) {
			continue
		}
		d := Download{ID: strconv.Itoa(h.ID), Name: h.Name, Category: h.Category, Size: size(h.SizeHi, h.SizeLo), Path: h.Final, State: Failed}
		if d.Path == "" {
			d.Path = h.Dest
		}
		if strings.HasPrefix(h.Status, "SUCCESS") {
			d.State, d.SeedDone = Completed, true
		} else if strings.HasPrefix(h.Status, "DELETED/MANUAL") {
			continue
		} else {
			d.Message = "NZBGet reports " + strings.ToLower(strings.ReplaceAll(h.Status, "/", ", "))
		}
		out = append(out, d)
	}
	return out, nil
}

func (n *nzbget) Remove(ctx context.Context, id string, files bool) error {
	num, err := strconv.Atoi(id)
	if err != nil {
		return errors.New("that download was not found")
	}
	var ok bool
	if err := n.call(ctx, &ok, "editqueue", "GroupFinalDelete", "", []int{num}); err != nil {
		return err
	}
	del := "HistoryDelete"
	if files {
		del = "HistoryFinalDelete"
	}
	return n.call(ctx, &ok, "editqueue", del, "", []int{num})
}
