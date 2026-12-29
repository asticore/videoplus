package nodes

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/user"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed page.html
var pageHTML []byte

// ServePage serves the setup page of a joined computer on a loopback address and
// returns its URL. The URL has a key, so other accounts and websites on this
// computer cannot use the page.
func (a *Agent) ServePage(ctx context.Context, addr string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	key := rand.Text()
	go a.serve(ctx, ln, func(r *http.Request) bool { return hasKey(r, key) })
	return "http://" + ln.Addr().String() + "/#" + key, nil
}

// Serve is what the whole program does while it belongs to another server. It
// serves the setup page on addr, where the main server's page would be, until
// its owner leaves that server or ctx ends.
func (a *Agent) Serve(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("could not listen on %s: %w", addr, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	key := a.config().Page
	a.log.Info("this computer belongs to another Video Plus server", "server", a.config().Server, "address", ln.Addr().String(), "page code for other devices", key)
	var wg sync.WaitGroup
	wg.Go(func() { a.Run(ctx) })
	wg.Go(func() {
		a.serve(ctx, ln, func(r *http.Request) bool { return fromHere(r) || key != "" && hasKey(r, key) })
	})
	select {
	case <-ctx.Done():
	case <-a.left:
		time.Sleep(500 * time.Millisecond) // for the answer to the page
	}
	cancel()
	wg.Wait()
	return nil
}

func hasKey(r *http.Request, key string) bool {
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Key")), []byte(key)) == 1
}

// fromHere reports whether the page is open on this computer. Another website
// cannot pretend to be it: browsers do not let a site add X-Key without asking,
// and a site that points its own name at this computer has the wrong Host.
func fromHere(r *http.Request) bool {
	if _, ok := r.Header["X-Key"]; !ok || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" {
		return false
	}
	return loopback(r.RemoteAddr) && loopback(r.Host)
}

func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.Trim(addr, "[]")
	}
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

// serve blocks until ctx ends.
func (a *Agent) serve(ctx context.Context, ln net.Listener, allowed func(*http.Request) bool) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Write(pageHTML)
	})
	// The same shape as the main server's answer, for installers and tray icons.
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(map[string]any{"version": a.version, "needsSetup": false, "signedIn": false, "joined": true})
	})
	guarded := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !allowed(r) {
				w.WriteHeader(http.StatusForbidden)
				json.NewEncoder(w).Encode(failure{Error: "This page needs its code."})
				return
			}
			h(w, r)
		})
	}
	guarded("GET /status", func(w http.ResponseWriter, _ *http.Request) { reply(w, a.Status(), nil) })
	guarded("GET /browse", func(w http.ResponseWriter, r *http.Request) {
		l, err := a.local.Browse(r.Context(), r.URL.Query().Get("path"))
		if err != nil {
			err = fmt.Errorf("could not open that folder: %w", err)
		}
		reply(w, l, err)
	})
	guarded("PUT /settings", func(w http.ResponseWriter, r *http.Request) {
		var in AgentInput
		err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in)
		if err == nil {
			err = a.Configure(in)
		}
		reply(w, a.Status(), err)
	})
	guarded("POST /leave", func(w http.ResponseWriter, _ *http.Request) { reply(w, true, a.Leave()) })
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	srv.Serve(ln)
}

// notAllowed is a folder or file that this program has no rights to. The program
// often has its own account, so a person can open what it cannot.
type notAllowed struct{ error }

func (e notAllowed) Unwrap() error { return e.error }

func (e notAllowed) Error() string {
	if runtime.GOOS == "windows" {
		return `Video Plus is not allowed to open it. In its Properties, Security, give NT SERVICE\VideoPlus access`
	}
	if os.Getenv("SYNOPKG_PKGNAME") != "" {
		return "Video Plus is not allowed to open it. In DSM, open Control Panel, Shared Folder, edit the folder, " +
			"choose System internal user under Permissions, and give videoplus read and write access"
	}
	who := "the user that runs Video Plus"
	if u, err := user.Current(); err == nil {
		who = "the user " + u.Username
	}
	return "Video Plus is not allowed to open it. Give " + who + " access"
}
