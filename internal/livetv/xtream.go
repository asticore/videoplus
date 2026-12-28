package livetv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// loose accepts a string, number, bool or null. Panels disagree on types.
type loose string

func (l *loose) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	switch x := v.(type) {
	case string:
		*l = loose(x)
	case float64:
		*l = loose(strconv.FormatFloat(x, 'f', -1, 64))
	case bool:
		*l = "0"
		if x {
			*l = "1"
		}
	default:
		*l = ""
	}
	return nil
}

func (l loose) int() int {
	n, _ := strconv.Atoi(string(l))
	return n
}

type xtreamAccount struct {
	User struct {
		Auth    loose   `json:"auth"`
		Status  string  `json:"status"`
		Expires loose   `json:"exp_date"`
		Max     loose   `json:"max_connections"`
		Formats []loose `json:"allowed_output_formats"`
	} `json:"user_info"`
	Server struct {
		TimeZone string `json:"timezone"`
	} `json:"server_info"`
}

// xtreamBase accepts a server address, or any address copied from a provider.
func xtreamBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("enter the server's address, such as http://example.com:8080")
	}
	p := strings.TrimSuffix(u.Path, "/")
	for _, f := range []string{"/player_api.php", "/get.php", "/xmltv.php", "/c"} {
		p = strings.TrimSuffix(p, f)
	}
	return u.Scheme + "://" + u.Host + p, nil
}

func (s *service) xtream(ctx context.Context, src source, action string, out any) error {
	q := url.Values{"username": {src.username}, "password": {src.password}}
	if action != "" {
		q.Set("action", action)
	}
	r, err := s.download(ctx, src.url+"/player_api.php?"+q.Encode(), src.agent)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := json.NewDecoder(r).Decode(out); err != nil {
		return errors.New("that server did not answer like an Xtream server")
	}
	return nil
}

func (s *service) readXtream(ctx context.Context, src *source, add func(entry) error) error {
	var a xtreamAccount
	if err := s.xtream(ctx, *src, "", &a); err != nil {
		return err
	}
	if a.User.Auth.int() != 1 {
		return errors.New("the server refused that user name and password")
	}
	src.foundMax, src.timeZone = a.User.Max.int(), a.Server.TimeZone
	if sec, _ := strconv.ParseInt(string(a.User.Expires), 10, 64); sec > 0 {
		src.expires = sec * 1000
	}
	if st := a.User.Status; st != "" && !strings.EqualFold(st, "active") {
		return fmt.Errorf("the provider says this account is %q", strings.ToLower(st))
	}
	ext := "ts"
	if f := a.User.Formats; len(f) > 0 && !slices.Contains(f, "ts") && slices.Contains(f, "m3u8") {
		ext = "m3u8"
	}
	login := url.PathEscape(src.username) + "/" + url.PathEscape(src.password)
	src.guideFound = src.url + "/xmltv.php?" + url.Values{"username": {src.username}, "password": {src.password}}.Encode()

	var groups []struct {
		ID   loose `json:"category_id"`
		Name loose `json:"category_name"`
	}
	if err := s.xtream(ctx, *src, "get_live_categories", &groups); err != nil {
		return err
	}
	names := map[loose]string{}
	for _, g := range groups {
		names[g.ID] = string(g.Name)
	}
	q := url.Values{"username": {src.username}, "password": {src.password}, "action": {"get_live_streams"}}
	r, err := s.download(ctx, src.url+"/player_api.php?"+q.Encode(), src.agent)
	if err != nil {
		return err
	}
	defer r.Close()
	// One at a time, because these lists reach tens of thousands of channels.
	d := json.NewDecoder(r)
	if t, err := d.Token(); err != nil || t != json.Delim('[') {
		return errors.New("the server sent no channel list")
	}
	for d.More() {
		var c struct {
			Num     loose `json:"num"`
			Name    loose `json:"name"`
			ID      loose `json:"stream_id"`
			Icon    loose `json:"stream_icon"`
			Guide   loose `json:"epg_channel_id"`
			Group   loose `json:"category_id"`
			Archive loose `json:"tv_archive"`
			Days    loose `json:"tv_archive_duration"`
		}
		if err := d.Decode(&c); err != nil {
			return fmt.Errorf("the channel list is damaged: %w", err)
		}
		if c.ID.int() == 0 {
			continue
		}
		e := entry{Key: "id:" + string(c.ID), Name: strings.TrimSpace(string(c.Name)), Group: names[c.Group], Logo: string(c.Icon), Number: string(c.Num), TvgID: string(c.Guide),
			URL: src.url + "/live/" + login + "/" + string(c.ID) + "." + ext}
		if c.Archive.int() == 1 {
			e.Catchup, e.CatchupDays = "xc", max(1, c.Days.int())
		}
		if err := add(e); err != nil {
			return err
		}
	}
	return nil
}
