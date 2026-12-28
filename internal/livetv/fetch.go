package livetv

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

const (
	defaultAgent = "VideoPlus"
	maxDownload  = 2 << 30 // after unpacking, so a bad file cannot fill the disk
)

func transport(control func(string, string, syscall.RawConn) error) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: control}).DialContext
	t.ResponseHeaderTimeout = 60 * time.Second // some providers build the list on request
	t.MaxIdleConnsPerHost = 1
	return t
}

func webClient() *http.Client { return &http.Client{Transport: transport(nil)} }

// publicClient refuses addresses on this network. Anyone can write a logo
// address in a list, and the picture is shown to whoever opens the page.
func publicClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second, Transport: transport(func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil || home(a.Addr()) {
			return errors.New("that address is on a private network")
		}
		return nil
	})}
}

func home(a netip.Addr) bool {
	a = a.Unmap()
	// 100.64.0.0/10 is shared address space, which Tailscale uses.
	return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.IsMulticast() || netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

// download opens an address and unpacks gzip.
func (s *service) download(ctx context.Context, address, agent string) (io.ReadCloser, error) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("enter an address that starts with http:// or https://")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	if agent == "" {
		agent = defaultAgent
	}
	req.Header.Set("User-Agent", agent)
	res, err := s.web.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // url.Error repeats the address, which can hold a login
		}
		return nil, fmt.Errorf("could not reach it: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		switch res.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil, fmt.Errorf("it refused the login (%s)", res.Status)
		}
		return nil, fmt.Errorf("it answered %s", res.Status)
	}
	return unpack(res.Body)
}

type unpacked struct {
	io.Reader
	close func() error
}

func (u unpacked) Close() error { return u.close() }

// unpack looks at the content itself, because names and headers are often wrong.
func unpack(r io.ReadCloser) (io.ReadCloser, error) {
	b := bufio.NewReaderSize(r, 64<<10)
	var out io.Reader = b
	if head, _ := b.Peek(2); len(head) == 2 && head[0] == 0x1f && head[1] == 0x8b {
		z, err := gzip.NewReader(b)
		if err != nil {
			r.Close()
			return nil, err
		}
		out = z
	}
	return unpacked{io.LimitReader(out, maxDownload), r.Close}, nil
}

func save(r io.Reader, file string) error {
	tmp := file + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// shown is an address without its path, which is safe to send to a browser.
func shown(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + u.Host
}
