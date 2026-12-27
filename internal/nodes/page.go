package nodes

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"io"
	"net"
	"net/http"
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
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Write(pageHTML)
	})
	guarded := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Key")), []byte(key)) != 1 {
				w.WriteHeader(http.StatusForbidden)
				json.NewEncoder(w).Encode(failure{Error: "Open this page with the address that Video Plus printed when it started."})
				return
			}
			h(w, r)
		})
	}
	guarded("GET /status", func(w http.ResponseWriter, _ *http.Request) { reply(w, a.Status(), nil) })
	guarded("GET /browse", func(w http.ResponseWriter, r *http.Request) {
		l, err := a.local.Browse(r.Context(), r.URL.Query().Get("path"))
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
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	context.AfterFunc(ctx, func() { srv.Close() })
	return "http://" + ln.Addr().String() + "/#" + key, nil
}
