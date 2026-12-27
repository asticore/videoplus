package computers

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// Ways to reach the main host from outside.
const (
	modeNone   = ""       // only in the local network
	modeDomain = "domain" // the owner's domain, straight to this program
	modeTunnel = "tunnel" // Cloudflare Tunnel, run by this program
	modeOther  = "other"  // a reverse proxy, Tailscale or anything else
)

const settingsKey = "computers.address"

// saved is the stored form.
type saved struct {
	Mode   string `json:"mode"`
	Domain string `json:"domain"`
	Port   int    `json:"port"`
	URL    string `json:"url"`
	Token  string `json:"token"`
	Ready  bool   `json:"ready"` // a certificate was issued once
}

// Address is how the main host is reached from outside.
type Address struct {
	Mode   string `json:"mode"`   // "", domain, tunnel or other
	Domain string `json:"domain"` // for domain
	Port   int    `json:"port"`   // for domain: where this program listens for HTTPS
	URL    string `json:"url"`    // for tunnel and other
	// HasToken means a Cloudflare Tunnel token is saved. It is never shown.
	HasToken bool `json:"hasToken"`
	// Ready means the last test worked.
	Ready bool `json:"ready"`
	// Problem is why the HTTPS listener or the tunnel is not running.
	Problem string `json:"problem"`
	LanIP   string `json:"lanIp"`
	// LocalURL is where a proxy or tunnel on this computer finds the server.
	LocalURL string `json:"localUrl"`
}

type AddressInput struct {
	Mode   string `json:"mode"`
	Domain string `json:"domain"`
	Port   int    `json:"port"`
	URL    string `json:"url"`
	Token  string `json:"token"` // empty keeps the saved one
}

// Check is the result of a test, in the order things have to work.
type Check struct {
	OK    bool        `json:"ok"`
	Steps []CheckStep `json:"steps"`
}

type CheckStep struct {
	Title  string `json:"title"`
	State  string `json:"state"` // ok, failed or unsure
	Detail string `json:"detail"`
}

// address is the running state.
type address struct {
	id string // random, new at each start

	checking sync.Mutex

	mu      sync.Mutex
	manager *autocert.Manager
	ready   bool // visitors may use the certificate
	up      bool
	problem string
}

func (a *address) set(up bool, problem string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.up, a.problem = up, problem
}

func (s *service) load(ctx context.Context) (saved, error) {
	return settings.Get(ctx, s.db, settingsKey, saved{Port: 8443})
}

func (s *service) show(c saved) Address {
	s.address.mu.Lock()
	defer s.address.mu.Unlock()
	_, port, _ := net.SplitHostPort(s.cfg.Addr)
	return Address{Mode: c.Mode, Domain: c.Domain, Port: c.Port, URL: c.URL, HasToken: c.Token != "", Ready: c.Ready, Problem: s.address.problem,
		LanIP: lanIP(), LocalURL: "http://localhost:" + port}
}

func (s *service) handleAddress(w http.ResponseWriter, r *http.Request) error {
	c, err := s.load(r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(w, s.show(c))
}

var domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]$`)

func (s *service) handleSaveAddress(w http.ResponseWriter, r *http.Request) error {
	var in AddressInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	old, err := s.load(ctx)
	if err != nil {
		return err
	}
	c := saved{Mode: in.Mode, Domain: old.Domain, Port: old.Port, URL: old.URL, Token: old.Token}
	switch in.Mode {
	case modeNone:
	case modeDomain:
		d := strings.ToLower(strings.TrimSpace(in.Domain))
		d = strings.TrimPrefix(strings.TrimPrefix(d, "https://"), "http://")
		d = strings.TrimSuffix(strings.TrimSuffix(d, "/"), ".")
		if len(d) > 253 || !domainName.MatchString(d) {
			return httpx.BadRequest("Enter a domain such as media.example.com.")
		}
		if in.Port < 1 || in.Port > 65535 {
			return httpx.BadRequest("Enter a port from 1 to 65535.")
		}
		c.Domain, c.Port = d, in.Port
		c.Ready = old.Mode == modeDomain && old.Ready && old.Domain == d
	case modeTunnel, modeOther:
		u, err := url.Parse(strings.TrimSuffix(strings.TrimSpace(in.URL), "/"))
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
			return httpx.BadRequest("Enter the full address, such as https://media.example.com. It must start with https so that passwords are encrypted.")
		}
		c.URL = u.String()
		if in.Mode == modeTunnel {
			if t := strings.TrimSpace(in.Token); t != "" {
				// People copy the whole command that Cloudflare shows.
				f := strings.Fields(t)
				c.Token = f[len(f)-1]
			}
			if c.Token == "" {
				return httpx.BadRequest("Paste the tunnel token from Cloudflare.")
			}
		}
		c.Ready = old.Mode == in.Mode && old.Ready && old.URL == c.URL
	default:
		return httpx.BadRequest("Choose how this server is reached.")
	}
	if err := settings.Set(ctx, s.db, settingsKey, c); err != nil {
		return err
	}
	// An address that is no longer used must not end up in invites.
	if !c.Ready && old.Ready {
		if err := s.dropPublicURL(ctx, publicURL(old)); err != nil {
			return err
		}
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return httpx.JSON(w, s.show(c))
}

func publicURL(c saved) string {
	if c.Mode == modeDomain {
		return "https://" + c.Domain
	}
	return c.URL
}

func (s *service) dropPublicURL(ctx context.Context, was string) error {
	now, err := settings.Get(ctx, s.db, settings.PublicURL, "")
	if err != nil || now != was {
		return err
	}
	return settings.Set(ctx, s.db, settings.PublicURL, "")
}

// serveAddress keeps the HTTPS listener or the tunnel running.
func (s *service) serveAddress(ctx context.Context) {
	for ctx.Err() == nil {
		c, err := s.load(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Error("could not read the address settings", "error", err)
			}
			return
		}
		part, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		s.address.set(false, "")
		go func() {
			defer close(done)
			switch c.Mode {
			case modeDomain:
				s.serveHTTPS(part, c)
			case modeTunnel:
				s.runTunnel(part, c)
			}
		}()
		select {
		case <-ctx.Done():
		case <-s.wake:
		}
		cancel()
		<-done
	}
	s.address.set(false, "")
}

func (s *service) serveHTTPS(ctx context.Context, c saved) {
	m := &autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: autocert.HostWhitelist(c.Domain), Cache: autocert.DirCache(filepath.Join(s.cfg.DataDir, "certificates"))}
	if dir := os.Getenv("VIDEOPLUS_ACME_DIRECTORY"); dir != "" {
		m.Client = &acme.Client{DirectoryURL: dir}
	}
	a := &s.address
	a.mu.Lock()
	a.manager, a.ready = m, c.Ready
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.manager, a.ready = nil, false
		a.mu.Unlock()
	}()
	conf := &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1", acme.ALPNProto}, GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		a.mu.Lock()
		ready := a.ready
		a.mu.Unlock()
		// Until the test has worked, visitors must not start certificate requests,
		// because Let's Encrypt blocks a domain after a few failures.
		if !ready && !slices.Equal(h.SupportedProtos, []string{acme.ALPNProto}) {
			return nil, errors.New("the domain is not set up yet")
		}
		return m.GetCertificate(h)
	}}
	for ctx.Err() == nil {
		ln, err := tls.Listen("tcp", fmt.Sprintf(":%d", c.Port), conf)
		if err != nil {
			a.set(false, listenProblem(c.Port, err))
			s.log.Error("could not listen for HTTPS", "port", c.Port, "error", err)
			select {
			case <-ctx.Done():
			case <-time.After(30 * time.Second):
			}
			continue
		}
		a.set(true, "")
		srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 2 * time.Minute,
			ErrorLog: nil, BaseContext: func(net.Listener) context.Context { return ctx }}
		stop := context.AfterFunc(ctx, func() { srv.Close() })
		err = srv.Serve(ln)
		stop()
		if ctx.Err() == nil {
			a.set(false, "The HTTPS listener stopped: "+err.Error())
		}
	}
}

func listenProblem(port int, err error) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return fmt.Sprintf("This system does not let Video Plus use port %d. Use 8443 here, and keep 443 as the outside port on your router.", port)
	case errors.Is(err, syscall.EADDRINUSE) || strings.Contains(err.Error(), "Only one usage"):
		return fmt.Sprintf("Another program already uses port %d. Choose another port here.", port)
	}
	return "Could not listen for HTTPS: " + err.Error()
}

func findCloudflared() (string, error) {
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return exec.LookPath(name)
}

func (s *service) runTunnel(ctx context.Context, c saved) {
	wait := 5 * time.Second
	for ctx.Err() == nil {
		bin, err := findCloudflared()
		if err != nil {
			s.address.set(false, "cloudflared is not installed. Install it on this computer, or put it next to the Video Plus program. No restart is needed.")
		} else {
			began := time.Now()
			cmd := exec.CommandContext(ctx, bin, "tunnel", "--no-autoupdate", "run")
			cmd.Env = append(os.Environ(), "TUNNEL_TOKEN="+c.Token) // not an argument, so other users cannot see it
			var out tail
			cmd.Stderr = &out
			s.address.set(true, "")
			err = cmd.Run()
			if ctx.Err() != nil {
				return
			}
			s.log.Error("the Cloudflare tunnel stopped", "error", err, "output", out.String())
			s.address.set(false, "The Cloudflare tunnel stopped. "+out.String())
			if time.Since(began) > time.Minute {
				wait = 5 * time.Second
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
			wait = min(wait*2, time.Minute)
		}
	}
}

// tail keeps the end of what was written.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	t.b = t.b[max(0, len(t.b)-500):]
	return len(p), nil
}
func (t *tail) String() string { return strings.ToValidUTF8(strings.TrimSpace(string(t.b)), "") }

func (s *service) handleCheck(w http.ResponseWriter, r *http.Request) error {
	if !s.address.checking.TryLock() {
		return httpx.Conflict("A test is already running.")
	}
	defer s.address.checking.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	c, err := s.load(ctx)
	if err != nil {
		return err
	}
	var out Check
	switch c.Mode {
	case modeDomain:
		out = s.checkDomain(ctx, c)
	case modeTunnel, modeOther:
		out = s.checkURL(ctx, c)
	default:
		return httpx.BadRequest("Choose how this server is reached first.")
	}
	now, err := s.load(ctx)
	if err != nil {
		return err
	}
	if now.Mode != c.Mode || now.Domain != c.Domain || now.URL != c.URL {
		return httpx.Conflict("The settings changed during the test. Run it again.")
	}
	if out.OK {
		now.Ready = true
		if err := settings.Set(ctx, s.db, settingsKey, now); err != nil {
			return err
		}
		if err := settings.Set(ctx, s.db, settings.PublicURL, publicURL(now)); err != nil {
			return err
		}
	}
	return httpx.JSON(w, out)
}

func (c *Check) add(state, title, format string, a ...any) {
	c.Steps = append(c.Steps, CheckStep{Title: title, State: state, Detail: fmt.Sprintf(format, a...)})
}

func (s *service) checkDomain(ctx context.Context, c saved) (out Check) {
	mine := publicIPs(ctx)
	record := func() string {
		if len(mine) == 0 {
			return "your public IP address"
		}
		return mine[0].String()
	}
	found, err := net.DefaultResolver.LookupNetIP(ctx, "ip", c.Domain)
	var list []string
	matches := false
	for _, ip := range found {
		ip = ip.Unmap()
		list = append(list, ip.String())
		matches = matches || slices.Contains(mine, ip)
	}
	const dns = "The domain points here"
	kind := "A"
	if len(mine) > 0 && mine[0].Is6() {
		kind = "AAAA"
	}
	switch {
	case err != nil || len(found) == 0:
		out.add("failed", dns, "%s has no address yet. Where you manage the domain, add a record of type %s with the name %s and the value %s. It can take up to an hour to work.", c.Domain, kind, c.Domain, record())
		return out
	case len(mine) == 0:
		out.add("unsure", dns, "%s points to %s. This server's public address could not be found, so check that this is it.", c.Domain, strings.Join(list, ", "))
	case !matches:
		out.add("failed", dns, "%s points to %s, but this server is at %s. Change the record of type %s to %s. If the domain is with Cloudflare, also switch its proxy off for this record (a grey cloud).", c.Domain, strings.Join(list, ", "), record(), kind, record())
		return out
	default:
		out.add("ok", dns, "%s points to %s.", c.Domain, strings.Join(list, ", "))
	}

	a := &s.address
	a.mu.Lock()
	up, problem, m := a.up, a.problem, a.manager
	a.mu.Unlock()
	if !up || m == nil {
		if problem == "" {
			problem = "Video Plus is not listening for HTTPS yet. Try again in a moment."
		}
		out.add("failed", "HTTPS is on", "%s", problem)
		return out
	}

	const cert = "Reachable from outside, with a certificate"
	got := make(chan error, 1)
	go func() {
		_, err := m.GetCertificate(&tls.ClientHelloInfo{ServerName: c.Domain, SupportedProtos: []string{"h2", "http/1.1"},
			SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256}, SupportedCurves: []tls.CurveID{tls.CurveP256},
			CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}})
		got <- err
	}()
	select {
	case err = <-got:
	case <-ctx.Done():
		err = errors.New("Let's Encrypt took too long to answer")
	}
	if err != nil {
		s.log.Warn("could not get a certificate", "domain", c.Domain, "error", err)
		out.add("failed", cert, "Let's Encrypt could not reach this server. On your router, forward outside port 443 to %s port %d. If that is done, your internet provider may block incoming connections, and Tailscale will work instead. Wait a minute between tests. Details: %v", lanIP(), c.Port, err)
		return out
	}
	a.mu.Lock()
	if a.manager == m {
		a.ready = true
	}
	a.mu.Unlock()
	out.OK = true
	out.add("ok", cert, "Let's Encrypt connected from the internet and gave %s a certificate. It renews by itself.", c.Domain)

	const inside = "Works from this network too"
	if err := s.reach(ctx, "https://"+c.Domain); err != nil {
		out.add("unsure", inside, "Your router may not let devices at home use the domain. It does work from elsewhere. At home, use http://%s instead, or add a local DNS record.", net.JoinHostPort(lanIP(), portOf(s.cfg.Addr)))
	} else {
		out.add("ok", inside, "https://%s opens this server.", c.Domain)
	}
	return out
}

func portOf(addr string) string {
	_, p, _ := net.SplitHostPort(addr)
	return p
}

func (s *service) checkURL(ctx context.Context, c saved) (out Check) {
	if c.Mode == modeTunnel {
		s.address.mu.Lock()
		up, problem := s.address.up, s.address.problem
		s.address.mu.Unlock()
		if !up {
			if problem == "" {
				problem = "The tunnel is still starting. Try again in a moment."
			}
			out.add("failed", "The tunnel is running", "%s", problem)
			return out
		}
		out.add("ok", "The tunnel is running", "cloudflared is running on this computer.")
	}
	title := c.URL + " opens this server"
	if err := s.reach(ctx, c.URL); err != nil {
		out.add("failed", title, "%v", err)
		return out
	}
	out.OK = true
	out.add("ok", title, "The address leads here over a secure connection. To be sure that it works from outside, open it on a phone with Wi-Fi off.")
	return out
}

// reach opens a public address and checks that this very server answers.
func (s *service) reach(ctx context.Context, base string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/api/computers/reach", nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("Could not open it: %w", err)
	}
	defer res.Body.Close()
	var got Reach
	if json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(&got) != nil || got.ID != s.address.id {
		return fmt.Errorf("Something answered with %s, but it is not this server. Check where the address sends its visitors.", res.Status)
	}
	return nil
}

// publicIPs asks Cloudflare which addresses this network has on the internet.
// It only runs when an admin starts a test.
func publicIPs(ctx context.Context) []netip.Addr {
	urls := []string{"https://1.1.1.1/cdn-cgi/trace", "https://[2606:4700:4700::1111]/cdn-cgi/trace"}
	found := make([]netip.Addr, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
			if err != nil {
				return
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return
			}
			defer res.Body.Close()
			raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
			for line := range strings.Lines(string(raw)) {
				if v, ok := strings.CutPrefix(strings.TrimSpace(line), "ip="); ok {
					found[i], _ = netip.ParseAddr(v)
				}
			}
		})
	}
	wg.Wait()
	return slices.DeleteFunc(found, func(a netip.Addr) bool { return !a.IsValid() })
}
