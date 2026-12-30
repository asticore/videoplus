package computers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// A domain record says which address a name leads to. This writes it for the
// owner at Cloudflare or DuckDNS, so that nobody has to work out an IP address.

const (
	recordKey  = "computers.record"
	recordWait = 30 * time.Minute
)

var (
	cloudflareAPI = "https://api.cloudflare.com/client/v4"
	duckdnsAPI    = "https://www.duckdns.org/update"
	myAddresses   = publicIPs
)

type savedRecord struct {
	Provider  string `json:"provider"` // cloudflare or duckdns
	Domain    string `json:"domain"`
	Token     string `json:"token"`
	Keep      bool   `json:"keep"`
	IP        string `json:"ip"`
	UpdatedAt int64  `json:"updatedAt"`
	Problem   string `json:"problem"`
}

// Record is the domain record that Video Plus looks after.
type Record struct {
	Provider  string `json:"provider"`
	Domain    string `json:"domain"`
	HasToken  bool   `json:"hasToken"` // the token itself is never shown
	Keep      bool   `json:"keep"`     // check the address again every half hour
	IP        string `json:"ip"`
	UpdatedAt int64  `json:"updatedAt"`
	Problem   string `json:"problem"`
}

type RecordInput struct {
	Provider string `json:"provider"`
	Domain   string `json:"domain"`
	Token    string `json:"token"` // empty keeps the saved one
	Keep     bool   `json:"keep"`
}

func (r savedRecord) show() Record {
	return Record{r.Provider, r.Domain, r.Token != "", r.Keep, r.IP, r.UpdatedAt, r.Problem}
}

func (s *service) handleRecord(w http.ResponseWriter, r *http.Request) error {
	c, err := settings.Get(r.Context(), s.db, recordKey, savedRecord{})
	if err != nil {
		return err
	}
	return httpx.JSON(w, c.show())
}

func (s *service) handleSaveRecord(w http.ResponseWriter, r *http.Request) error {
	var in RecordInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	old, err := settings.Get(ctx, s.db, recordKey, savedRecord{})
	if err != nil {
		return err
	}
	c := savedRecord{Provider: in.Provider, Domain: strings.ToLower(strings.TrimSuffix(strings.TrimSpace(in.Domain), ".")), Token: strings.TrimSpace(in.Token), Keep: in.Keep}
	if c.Token == "" && old.Provider == c.Provider {
		c.Token = old.Token
	}
	switch {
	case c.Provider != "cloudflare" && c.Provider != "duckdns":
		return httpx.BadRequest("Choose Cloudflare or DuckDNS.")
	case len(c.Domain) > 253 || !domainName.MatchString(c.Domain):
		return httpx.BadRequest("Enter a domain such as media.example.com.")
	case c.Provider == "duckdns" && !strings.HasSuffix(c.Domain, ".duckdns.org"):
		return httpx.BadRequest("A DuckDNS name ends with .duckdns.org.")
	case c.Token == "":
		return httpx.BadRequest("Paste the token.")
	}
	ip, err := publicAddress(ctx)
	if err == nil {
		err = writeRecord(ctx, c, ip)
	}
	if err != nil {
		return httpx.BadRequest("%v", err)
	}
	c.IP, c.UpdatedAt = ip.String(), time.Now().UnixMilli()
	if err := settings.Set(ctx, s.db, recordKey, c); err != nil {
		return err
	}
	select {
	case s.recordWake <- struct{}{}:
	default:
	}
	return httpx.JSON(w, c.show())
}

// keepRecord rewrites the record when the home's address changes. It sleeps
// unless the owner switched that on.
func (s *service) keepRecord(ctx context.Context) {
	for {
		c, err := settings.Get(ctx, s.db, recordKey, savedRecord{})
		var again <-chan time.Time
		if err == nil && c.Keep {
			ip, err := publicAddress(ctx)
			if err == nil && ip.String() != c.IP {
				err = writeRecord(ctx, c, ip)
				if err == nil {
					c.IP, c.UpdatedAt = ip.String(), time.Now().UnixMilli()
				}
			}
			problem := ""
			if err != nil {
				problem = err.Error()
			}
			if ctx.Err() == nil && (err == nil || problem != c.Problem) {
				c.Problem = problem
				if err := settings.Set(ctx, s.db, recordKey, c); err != nil {
					s.log.Error("could not save the domain record", "error", err)
				}
			}
			again = time.After(recordWait)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.recordWake:
		case <-again:
		}
	}
}

func publicAddress(ctx context.Context) (netip.Addr, error) {
	found := myAddresses(ctx)
	if len(found) == 0 {
		return netip.Addr{}, errors.New("this server's internet address could not be found")
	}
	return found[0], nil // IPv4 comes first when there is one
}

func writeRecord(ctx context.Context, c savedRecord, ip netip.Addr) error {
	if c.Provider == "duckdns" {
		field := "ip"
		if ip.Is6() {
			field = "ipv6"
		}
		q := url.Values{"domains": {strings.TrimSuffix(c.Domain, ".duckdns.org")}, "token": {c.Token}, field: {ip.String()}}
		req, err := http.NewRequestWithContext(ctx, "GET", duckdnsAPI+"?"+q.Encode(), nil)
		if err != nil {
			return err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return errors.New("DuckDNS cannot be reached") // the error holds the token
		}
		defer res.Body.Close()
		got, err := io.ReadAll(io.LimitReader(res.Body, 64))
		if err != nil || strings.TrimSpace(string(got)) != "OK" {
			return errors.New("DuckDNS refused. Check the name and the token")
		}
		return nil
	}

	var zones []struct{ ID string }
	labels := strings.Split(c.Domain, ".")
	for i := 0; i < len(labels)-1 && len(zones) == 0; i++ {
		if err := cloudflare(ctx, c.Token, "GET", "/zones?name="+url.QueryEscape(strings.Join(labels[i:], ".")), nil, &zones); err != nil {
			return err
		}
	}
	if len(zones) == 0 {
		return fmt.Errorf("the token cannot see the domain of %s. Give it the permission Zone, DNS, Edit for that domain", c.Domain)
	}
	kind := "A"
	if ip.Is6() {
		kind = "AAAA"
	}
	records := "/zones/" + url.PathEscape(zones[0].ID) + "/dns_records"
	var have []struct {
		ID, Type string
	}
	if err := cloudflare(ctx, c.Token, "GET", records+"?name="+url.QueryEscape(c.Domain), nil, &have); err != nil {
		return err
	}
	// proxied false is the grey cloud: visitors connect to this server itself,
	// so Cloudflare's rules about video through its network do not apply.
	body := map[string]any{"type": kind, "name": c.Domain, "content": ip.String(), "ttl": 120, "proxied": false}
	for _, h := range have {
		if h.Type == kind {
			return cloudflare(ctx, c.Token, "PATCH", records+"/"+url.PathEscape(h.ID), body, nil)
		}
		if h.Type == "CNAME" || h.Type == "A" || h.Type == "AAAA" {
			// Removing it could break a website or a tunnel, so the owner decides.
			return fmt.Errorf("%s already has a %s record in Cloudflare. Delete it there, or choose another subdomain", c.Domain, h.Type)
		}
	}
	return cloudflare(ctx, c.Token, "POST", records, body, nil)
}

func cloudflare(ctx context.Context, token, method, path string, body, out any) error {
	var send io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		send = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, cloudflareAPI+path, send)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("Cloudflare cannot be reached: %w", err)
	}
	defer res.Body.Close()
	var got struct {
		Success bool
		Errors  []struct{ Message string }
		Result  json.RawMessage
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&got); err != nil {
		return fmt.Errorf("Cloudflare answered with %s", res.Status)
	}
	if !got.Success {
		if len(got.Errors) > 0 {
			return fmt.Errorf("Cloudflare said: %.300s", got.Errors[0].Message)
		}
		return fmt.Errorf("Cloudflare answered with %s", res.Status)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(got.Result, out)
}
