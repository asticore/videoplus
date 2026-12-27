// Package fetch makes HTTP requests to services the owner set up. Its errors
// never contain addresses, because those often hold passwords or API keys.
package fetch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Agent is sent as the user agent.
const Agent = "VideoPlus/1.0"

const limit = 32 << 20

// StatusError is an answer other than 2xx.
type StatusError struct {
	Status int
	Body   []byte
	// RetryAfter is how long the service asked us to wait, or 0.
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	switch e.Status {
	case 401, 403:
		return fmt.Sprintf("it refused the user name, password or API key (%d)", e.Status)
	case 404:
		return "nothing was found at that address (404)"
	case 429:
		return "it is receiving too many requests (429)"
	}
	return fmt.Sprintf("it answered %d %s", e.Status, http.StatusText(e.Status))
}

// Status returns the HTTP status behind an error, or 0.
func Status(err error) int {
	var s *StatusError
	if errors.As(err, &s) {
		return s.Status
	}
	return 0
}

// Client returns a client with a timeout. proxy may be empty, or an address
// that starts with http, https or socks5.
func Client(proxy string, timeout time.Duration) (*http.Client, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost = 2
	t.IdleConnTimeout = 30 * time.Second
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") {
			return nil, errors.New("enter a proxy address such as socks5://192.168.1.5:1080")
		}
		t.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Transport: t, Timeout: timeout}, nil
}

// Do sends a request and reads the whole answer.
func Do(c *http.Client, req *http.Request) ([]byte, *http.Response, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", Agent)
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, nil, Clean(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, res, Clean(err)
	}
	if len(body) > limit {
		return nil, res, errors.New("the answer was too large")
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		e := &StatusError{Status: res.StatusCode, Body: body}
		if n, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && n > 0 {
			e.RetryAfter = time.Duration(n) * time.Second
		}
		return body, res, e
	}
	return body, res, nil
}

// JSON sends in as JSON, unless it is nil, and reads the answer into out,
// unless that is nil. header holds name and value pairs.
func JSON(ctx context.Context, c *http.Client, method, address string, in, out any, header ...string) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return errors.New("that is not a valid web address")
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	raw, _, err := Do(c, req)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("the answer was not understood. Check that the address is right")
	}
	return nil
}

// Clean replaces a network error with one that is safe to show and to log.
func Clean(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	var dns *net.DNSError
	var op *net.OpError
	var u *url.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &u) && u.Timeout():
		return errors.New("it took too long to answer")
	case errors.As(err, &dns):
		return fmt.Errorf("the name %s was not found", dns.Name)
	case errors.As(err, &op):
		return fmt.Errorf("could not connect: %v", op.Err)
	case errors.As(err, &u):
		return u.Err
	}
	return err
}

// Base checks a web address typed by a person and removes the last slash.
func Base(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s != "" && !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("enter a full web address, such as http://192.168.1.5:8080")
	}
	return strings.TrimRight(s, "/"), nil
}
