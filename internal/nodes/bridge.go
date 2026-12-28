package nodes

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

// bridge gives ffmpeg a loopback address for a file on another computer. The
// address is signed, so it only opens the file it was made for, and it stops
// working after two days.
type bridge struct {
	open func(context.Context, Location) (io.ReadSeekCloser, Entry, error)

	mu     sync.Mutex
	addr   string
	secret []byte
}

const bridgeFor = 48 * time.Hour

type ticket struct {
	Location
	Until int64 `json:"until"`
}

func (b *bridge) sign(payload string) string {
	m := hmac.New(sha256.New, b.secret)
	io.WriteString(m, payload)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// url starts the listener the first time it is needed.
func (b *bridge) url(l Location) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.addr == "" {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		b.secret = make([]byte, 32)
		rand.Read(b.secret)
		b.addr = ln.Addr().String()
		srv := &http.Server{Handler: http.HandlerFunc(b.serve), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
		go srv.Serve(ln) // for as long as the program runs
	}
	raw, err := json.Marshal(ticket{l, time.Now().Add(bridgeFor).Unix()})
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	// The name comes last because ffmpeg looks at its extension.
	return "http://" + b.addr + "/" + b.sign(payload) + "/" + payload + "/" + url.PathEscape(base(l.Rel)), nil
}

func (b *bridge) serve(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/", 3)
	if len(parts) != 3 || !hmac.Equal([]byte(parts[0]), []byte(b.sign(parts[1]))) {
		http.NotFound(w, r)
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	var t ticket
	if err != nil || json.Unmarshal(raw, &t) != nil || time.Now().Unix() > t.Until {
		http.NotFound(w, r)
		return
	}
	f, e, err := b.open(r.Context(), t.Location)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer f.Close()
	serveFile(w, r, f, e)
}

// base is the file name in a path with forward slashes.
func base(rel string) string { return path.Base(rel) }
