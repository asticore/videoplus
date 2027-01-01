package arr

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/arr/indexer"
	"github.com/asticore/videoplus/internal/httpx"
)

// Coverage says which sources may have something for a kind of library.
type Coverage struct {
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Libraries int      `json:"libraries"`
	Sources   []string `json:"sources"`
}

// Asked is one request to a source.
type Asked struct {
	At      int64  `json:"at"`
	Action  string `json:"action"` // search, rss or grab
	OK      bool   `json:"ok"`
	Millis  int    `json:"millis"`
	Results int    `json:"results"`
}

// ConnectInput takes sources over from an app that manages many of them.
type ConnectInput struct {
	App    string `json:"app"` // prowlarr or jackett
	URL    string `json:"url"`
	APIKey string `json:"apiKey"`
	// Add names the sources to add. Without it they are only listed.
	Add []string `json:"add"`
}

// Offered is a source that such an app has.
type Offered struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Protocol indexer.Protocol `json:"protocol"`
	Kinds    []string         `json:"kinds"`
	Added    bool             `json:"added"`

	conf indexer.Config
}

func (s *Service) sourceRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/arr/indexers/coverage", Access: httpx.Admin, Summary: "Which sources serve each kind of library", Resp: []Coverage{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			l, err := s.coverage(r.Context())
			if err != nil {
				return err
			}
			return httpx.JSON(w, l)
		}},
		{Method: "POST", Path: "/api/arr/indexers/connect", Access: httpx.Admin, Summary: "List the sources of Prowlarr or Jackett, and add the chosen ones", Req: ConnectInput{}, Resp: []Offered{}, Handle: s.handleConnect},
		{Method: "GET", Path: "/api/arr/indexers/{id}/log", Access: httpx.Admin, Summary: "The last requests to a source", Resp: []Asked{}, Handle: s.handleAsked},
	}
}

func (s *Service) coverage(ctx context.Context) ([]Coverage, error) {
	all, err := indexers.list(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := []Coverage{}
	for _, k := range s.shownKinds(ctx) {
		c := Coverage{Kind: k.ID, Name: k.Name, Sources: []string{}}
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM libraries WHERE kind = ?`, k.ID).Scan(&c.Libraries); err != nil {
			return nil, err
		}
		for _, x := range all {
			st, err := s.indexerState(ctx, x.ID)
			if err != nil {
				return nil, err
			}
			if x.Enabled && x.Serves(k.ID, k.Categories, st.caps) {
				c.Sources = append(c.Sources, x.Name)
			}
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *Service) handleAsked(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT at, action, ok, ms, results FROM arr_indexer_log WHERE indexer_id = ? ORDER BY at DESC, id DESC LIMIT 100`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Asked{}
	for rows.Next() {
		var a Asked
		if err := rows.Scan(&a.At, &a.Action, &a.OK, &a.Millis, &a.Results); err != nil {
			return err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *Service) handleConnect(w http.ResponseWriter, r *http.Request) error {
	var in ConnectInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	base, err := fetch.Base(in.URL)
	if err != nil {
		return httpx.BadRequest("%s", sentence(err))
	}
	var list []Offered
	switch in.App {
	case "prowlarr":
		list, err = prowlarrSources(ctx, base, strings.TrimSpace(in.APIKey))
	case "jackett":
		list, err = jackettSources(ctx, base, strings.TrimSpace(in.APIKey))
	default:
		return httpx.BadRequest("Choose Prowlarr or Jackett.")
	}
	if err != nil {
		if st := fetch.Status(err); st == 401 || st == 403 {
			err = errors.New("the API key was refused")
		}
		return httpx.Unavailable("%s", sentence(err))
	}
	have, err := indexers.list(ctx, s.db)
	if err != nil {
		return err
	}
	visible := s.shownKinds(ctx)
	for i := range list {
		o := &list[i]
		o.Kinds = []string{}
		for _, k := range visible {
			if slices.ContainsFunc(o.conf.Categories, func(c int) bool { return inKind(k, c) }) {
				o.Kinds = append(o.Kinds, k.Name)
			}
		}
		o.conf.Categories = []int{} // it is asked for these itself
		o.Added = slices.ContainsFunc(have, func(c indexer.Config) bool { return strings.EqualFold(c.URL, o.conf.URL) })
		if o.Added || !slices.Contains(in.Add, o.ID) {
			continue
		}
		c := o.conf
		c.Name, c.Protocol, c.APIKey, c.Priority, c.Enabled, c.RSS, c.Search = o.Name, o.Protocol, strings.TrimSpace(in.APIKey), 25, true, true, true
		if err := indexers.check(ctx, s, &c); err != nil {
			return err
		}
		if err := indexers.save(ctx, s.db, &c); err != nil {
			return err
		}
		o.Added = true
		// It says what it has the first time it is asked, which the page shows.
		if err := s.ask(ctx, c, "search", func(indexer.Caps) (int, error) { return 0, nil }); err != nil {
			s.log.Warn("a new source does not answer", "source", c.Name, "error", err)
		}
	}
	return httpx.JSON(w, list)
}

func prowlarrSources(ctx context.Context, base, apiKey string) ([]Offered, error) {
	type category struct {
		ID   int `json:"id"`
		Subs []struct {
			ID int `json:"id"`
		} `json:"subCategories"`
	}
	var l []struct {
		ID       int              `json:"id"`
		Name     string           `json:"name"`
		Protocol indexer.Protocol `json:"protocol"`
		Enable   bool             `json:"enable"`
		Caps     struct {
			Categories []category `json:"categories"`
		} `json:"capabilities"`
	}
	c, err := fetch.Client("", 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.CloseIdleConnections()
	if err := fetch.JSON(ctx, c, "GET", base+"/api/v1/indexer", nil, &l, "X-Api-Key", apiKey); err != nil {
		return nil, err
	}
	out := []Offered{}
	for _, x := range l {
		if !x.Enable {
			continue
		}
		// Prowlarr offers each of its sources at an address of its own.
		o := Offered{ID: strconv.Itoa(x.ID), Name: x.Name, Protocol: x.Protocol, conf: indexer.Config{URL: fmt.Sprintf("%s/%d/api", base, x.ID)}}
		for _, c := range x.Caps.Categories {
			o.conf.Categories = append(o.conf.Categories, c.ID)
			for _, s := range c.Subs {
				o.conf.Categories = append(o.conf.Categories, s.ID)
			}
		}
		out = append(out, o)
	}
	return out, nil
}

func jackettSources(ctx context.Context, base, apiKey string) ([]Offered, error) {
	c, err := fetch.Client("", 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/api/v2.0/indexers/all/results/torznab/api?t=indexers&configured=true&apikey="+url.QueryEscape(apiKey), nil)
	if err != nil {
		return nil, errors.New("that is not a valid web address")
	}
	raw, _, err := fetch.Do(c, req)
	if err != nil {
		return nil, err
	}
	var x struct {
		XMLName  xml.Name
		Code     string `xml:"code,attr"`
		Indexers []struct {
			ID    string `xml:"id,attr"`
			Title string `xml:"title"`
			Cats  []struct {
				ID   int `xml:"id,attr"`
				Subs []struct {
					ID int `xml:"id,attr"`
				} `xml:"subcat"`
			} `xml:"caps>categories>category"`
		} `xml:"indexer"`
	}
	if err := xml.Unmarshal(raw, &x); err != nil {
		return nil, errors.New("the answer was not understood. Check that this is the address of Jackett")
	}
	switch {
	case x.XMLName.Local == "error" && x.Code == "100":
		return nil, errors.New("the API key was refused")
	case x.XMLName.Local != "indexers":
		return nil, errors.New("the answer was not understood. Check that this is the address of Jackett")
	}
	out := []Offered{}
	for _, i := range x.Indexers {
		o := Offered{ID: i.ID, Name: i.Title, Protocol: indexer.Torrent, conf: indexer.Config{URL: base + "/api/v2.0/indexers/" + url.PathEscape(i.ID) + "/results/torznab/api"}}
		for _, c := range i.Cats {
			o.conf.Categories = append(o.conf.Categories, c.ID)
			for _, s := range c.Subs {
				o.conf.Categories = append(o.conf.Categories, s.ID)
			}
		}
		out = append(out, o)
	}
	return out, nil
}
