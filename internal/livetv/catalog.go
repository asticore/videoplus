package livetv

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// The built-in source reads the public API of https://github.com/iptv-org/api
// instead of its playlist, which has no countries or languages to filter by.
const (
	catalogMark = "iptv-org:"
	catalogAPI  = "https://iptv-org.github.io/api"
)

// each decodes one of the catalog's files, which are arrays too large to hold.
func each[T any](s *service, ctx context.Context, file string, fn func(T)) error {
	r, err := s.download(ctx, s.catalog+"/"+file, "")
	if err != nil {
		return fmt.Errorf("could not download %s from iptv-org: %w", file, err)
	}
	defer r.Close()
	d := json.NewDecoder(r)
	if t, err := d.Token(); err != nil || t != json.Delim('[') {
		return errors.New("iptv-org sent something that is not a list")
	}
	for d.More() {
		var v T
		if err := d.Decode(&v); err != nil {
			return fmt.Errorf("%s from iptv-org is damaged: %w", file, err)
		}
		fn(v)
	}
	return nil
}

// readCatalog adds every live channel of iptv-org, except adult channels and
// those removed after a takedown request.
func (s *service) readCatalog(ctx context.Context, src *source, add func(entry) error) error {
	type stream struct {
		Channel   string   `json:"channel"`
		Feed      string   `json:"feed"`
		Title     string   `json:"title"`
		URL       string   `json:"url"`
		Referrer  string   `json:"referrer"`
		UserAgent string   `json:"user_agent"`
		Quality   string   `json:"quality"`
		Labels    []string `json:"labels"`
	}
	type channel struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		Country    string   `json:"country"`
		Categories []string `json:"categories"`
		NSFW       bool     `json:"is_nsfw"`
	}
	var streams []stream
	wanted := map[string]*channel{}
	seen := map[string]bool{}
	if err := each(s, ctx, "streams.json", func(x stream) {
		u, err := url.Parse(x.URL)
		if err != nil || !schemes[strings.ToLower(u.Scheme)] || u.Host == "" || seen[x.URL] {
			return
		}
		seen[x.URL] = true
		streams = append(streams, x)
		if x.Channel != "" {
			wanted[x.Channel] = nil
		}
	}); err != nil {
		return err
	}
	if err := each(s, ctx, "channels.json", func(c channel) {
		if _, ok := wanted[c.ID]; ok {
			wanted[c.ID] = &c
		}
	}); err != nil {
		return err
	}
	banned := map[string]bool{}
	if err := each(s, ctx, "blocklist.json", func(b struct {
		Channel string `json:"channel"`
	}) {
		banned[b.Channel] = true
	}); err != nil {
		return err
	}
	categories := map[string]string{}
	if err := each(s, ctx, "categories.json", func(c struct{ ID, Name string }) { categories[c.ID] = c.Name }); err != nil {
		return err
	}
	languages := map[string][]string{} // by channel and feed, and by channel for the main feed
	if err := each(s, ctx, "feeds.json", func(f struct {
		Channel   string   `json:"channel"`
		ID        string   `json:"id"`
		Main      bool     `json:"is_main"`
		Languages []string `json:"languages"`
	}) {
		if _, ok := wanted[f.Channel]; !ok {
			return
		}
		languages[f.Channel+"@"+f.ID] = f.Languages
		if f.Main {
			languages[f.Channel] = f.Languages
		}
	}); err != nil {
		return err
	}
	logos := map[string]string{}
	if err := each(s, ctx, "logos.json", func(l struct {
		Channel string `json:"channel"`
		Feed    string `json:"feed"`
		InUse   bool   `json:"in_use"`
		Format  string `json:"format"`
		URL     string `json:"url"`
	}) {
		if _, ok := wanted[l.Channel]; ok && l.Feed == "" && l.Format != "SVG" && (l.InUse || logos[l.Channel] == "") {
			logos[l.Channel] = l.URL
		}
	}); err != nil {
		return err
	}

	var out []entry
	for _, x := range streams {
		e := entry{Key: "u:" + x.URL, Name: strings.TrimSpace(x.Title), URL: x.URL, Group: "Uncategorised", UserAgent: x.UserAgent, Referrer: x.Referrer}
		if c := wanted[x.Channel]; c != nil {
			if c.NSFW || banned[c.ID] || slices.Contains(c.Categories, "xxx") {
				continue
			}
			e.Name, e.Country, e.Logo, e.TvgID, e.Join = c.Name, c.Country, logos[c.ID], c.ID, true
			if len(c.Categories) > 0 {
				e.Group = cmp.Or(categories[c.Categories[0]], c.Categories[0])
			}
			l, ok := languages[c.ID+"@"+x.Feed]
			if !ok {
				l = languages[c.ID]
			}
			if len(l) > 0 {
				e.Languages = "," + strings.Join(l, ",") + ","
			}
		} else if banned[x.Channel] {
			continue
		}
		if e.Name == "" {
			continue
		}
		// Addresses that work for more people, then sharper ones, are tried first.
		height, _ := strconv.Atoi(strings.TrimRight(x.Quality, "pi"))
		e.rank = len(x.Labels)*10000 - height
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Country, b.Country), cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.rank, b.rank))
	})
	for _, e := range out {
		if err := add(e); err != nil {
			return err
		}
	}
	return nil
}

// firstLoad downloads the built-in channels when somebody first looks for
// them. Nothing is fetched before that.
func (s *service) firstLoad(ctx context.Context) {
	if s.loaded.Swap(true) {
		return
	}
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM livetv_sources WHERE url = ? AND checked_at = 0`, catalogMark).Scan(&id)
	if err == nil {
		err = s.queueRefresh(ctx, id)
	}
	if err != nil {
		s.log.Debug("no built-in channels to load", "reason", err)
	}
}
