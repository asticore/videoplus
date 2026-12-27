package nodes

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// A joined computer opens a WebSocket to the main host, because that passes
// through every proxy and needs no open port on its side. TLS runs inside it,
// with a key pair made by each end, so the traffic is private and both ends are
// certain of each other even on a plain http address or behind a proxy.
//
// HTTP/2 runs inside that. On a "control" connection the main host asks and the
// joined computer answers. On a "files" connection a worker asks for the files
// of the conversions it was given.

const (
	protocol      = 1
	connectPath   = "/api/computers/connect"
	connectWithin = 20 * time.Second

	kindControl = "control"
	kindFiles   = "files"
)

// Identity is a computer's key pair. The private key never leaves it.
type Identity struct {
	cert tls.Certificate
	// Fingerprint identifies the public key.
	Fingerprint string
}

// NewSeed makes the secret an Identity is built from.
func NewSeed() string {
	b := make([]byte, ed25519.SeedSize)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func ParseIdentity(seed string) (Identity, error) {
	raw, err := base64.StdEncoding.DecodeString(seed)
	if err != nil || len(raw) != ed25519.SeedSize {
		return Identity{}, errors.New("the saved key of this computer is damaged")
	}
	key := ed25519.NewKeyFromSeed(raw)
	// Only the key is ever checked, so the dates do not matter.
	t := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Video Plus"}, NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1<<33, 0)}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		return Identity{}, err
	}
	return Identity{tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, fingerprint(key.Public())}, nil
}

var code32 = base32.StdEncoding.WithPadding(base32.NoPadding)

const fingerprintLen, codeLen = 32, 16

func fingerprint(public any) string {
	k, ok := public.(ed25519.PublicKey)
	if !ok {
		return ""
	}
	sum := sha256.Sum256(k)
	return strings.ToLower(code32.EncodeToString(sum[:20]))
}

func peer(s tls.ConnectionState) string {
	if len(s.PeerCertificates) == 0 {
		return ""
	}
	return fingerprint(s.PeerCertificates[0].PublicKey)
}

// NewCode makes the one-time secret in a join link. It has 80 random bits, so it
// cannot be guessed.
func NewCode() string {
	b := make([]byte, 10)
	rand.Read(b)
	return strings.ToLower(code32.EncodeToString(b))
}

// JoinLink is everything a computer needs to join: where the main host is, the
// one-time code, and the key the main host must prove it has.
func JoinLink(base, code string, host Identity) string {
	return strings.TrimSuffix(base, "/") + "/join/" + code + host.Fingerprint
}

func parseJoinLink(link string) (base, code, host string, err error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		if s, ok := strings.CutPrefix(u.Path, "/join/"); ok && len(s) == codeLen+fingerprintLen {
			return u.Scheme + "://" + u.Host, s[:codeLen], s[codeLen:], nil
		}
	}
	return "", "", "", errors.New("that is not a join link; copy the whole link from Settings, Computers on the main server")
}

// Hello is how a joined computer introduces itself.
type Hello struct {
	Protocol int    `json:"protocol"`
	Kind     string `json:"kind"`
	Code     string `json:"code"` // only the first time
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Version  string `json:"version"`
	Storage  bool   `json:"storage"` // shares folders
	Worker   bool   `json:"worker"`  // converts files
	Changes  bool   `json:"changes"` // lets converted files replace the ones in its folders
}

type welcome struct {
	Error string `json:"error"`
	Final bool   `json:"final"` // trying again will not help
}

// refusal is the main host saying no.
type refusal struct{ welcome }

func (r *refusal) Error() string { return r.welcome.Error }

func writeFrame(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(raw))), raw...))
	return err
}

func readFrame(r io.Reader, v any) error {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n > 64<<10 {
		return errors.New("unexpected answer")
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(r, raw); err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// conn tells others when it is closed.
type conn struct {
	net.Conn
	once sync.Once
	done chan struct{}
}

func newConn(c net.Conn) *conn { return &conn{Conn: c, done: make(chan struct{})} }

func (c *conn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}

// raw is a WebSocket as a plain connection. Close does not wait for the other
// end, which may be gone.
type raw struct {
	net.Conn
	ws *websocket.Conn
}

func newRaw(ws *websocket.Conn) raw {
	return raw{websocket.NetConn(context.Background(), ws, websocket.MessageBinary), ws}
}

func (r raw) Close() error { return r.ws.CloseNow() }

// within closes c when ctx ends or the time is up, unless stop is called first.
func within(ctx context.Context, d time.Duration, c io.Closer) (stop func() bool) {
	ctx, cancel := context.WithTimeout(ctx, d)
	s := context.AfterFunc(ctx, func() { c.Close() })
	return func() bool { ok := s(); cancel(); return ok }
}

// dial connects a joined computer to the main host.
func dial(ctx context.Context, base string, id Identity, host string, h Hello) (*conn, error) {
	short, cancel := context.WithTimeout(ctx, connectWithin)
	defer cancel()
	ws, res, err := websocket.Dial(short, base+connectPath, nil)
	if err != nil {
		if res != nil {
			return nil, fmt.Errorf("%s answered %s, so it may not be a Video Plus server or its Computers feature is off", base, res.Status)
		}
		return nil, fmt.Errorf("could not reach %s: %w", base, err)
	}
	raw := newRaw(ws)
	stop := within(ctx, connectWithin, raw)
	t := tls.Client(raw, &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{id.cert},
		// There is no certificate authority here. The key itself is checked.
		InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if peer(s) != host {
				return errors.New("the server is not the one that made the join link")
			}
			return nil
		},
	})
	h.Protocol = protocol
	var w welcome
	if err = writeFrame(t, h); err == nil {
		err = readFrame(t, &w)
	}
	if !stop() && err == nil {
		err = errors.New("the server took too long to answer")
	}
	if err == nil && w.Error != "" {
		err = &refusal{w}
	}
	if err != nil {
		raw.Close()
		return nil, err
	}
	return newConn(t), nil
}

// Incoming is a joined computer that has proved which key it holds. Answer it
// with Refuse or Welcome.
type Incoming struct {
	Hello
	Fingerprint string
	conn        *conn
}

var handshakes = make(chan struct{}, 32)

// Accept takes over a request to connectPath.
func Accept(w http.ResponseWriter, r *http.Request, id Identity) (*Incoming, error) {
	select {
	case handshakes <- struct{}{}:
		defer func() { <-handshakes }()
	default:
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return nil, errors.New("too many computers are connecting at once")
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil, err
	}
	raw := newRaw(ws)
	stop := within(r.Context(), connectWithin, raw)
	t := tls.Server(raw, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{id.cert}, ClientAuth: tls.RequireAnyClientCert, SessionTicketsDisabled: true})
	in := &Incoming{conn: newConn(t)}
	err = readFrame(t, &in.Hello)
	if !stop() && err == nil {
		err = errors.New("took too long")
	}
	if err != nil {
		raw.Close()
		return nil, err
	}
	in.Fingerprint = peer(t.ConnectionState())
	if in.Fingerprint == "" {
		raw.Close()
		return nil, errors.New("unknown kind of key")
	}
	if in.Protocol != protocol {
		in.Refuse("This computer and the main server have different versions of Video Plus. Update both.", false)
		return nil, errors.New("different protocol version")
	}
	return in, nil
}

// Files reports whether this connection is for a worker to fetch files.
func (in *Incoming) Files() bool { return in.Kind == kindFiles }

// Refuse says no and closes. final means that trying again will not help.
func (in *Incoming) Refuse(message string, final bool) {
	defer within(context.Background(), 5*time.Second, in.conn)()
	if writeFrame(in.conn, welcome{message, final}) == nil {
		// Closing at once could throw the message away before it is read.
		io.Copy(io.Discard, io.LimitReader(in.conn, 1<<10))
	}
	in.conn.Close()
}

// Welcome says yes. Follow it with Host.Connected or Host.ServeFiles.
func (in *Incoming) Welcome() error {
	err := writeFrame(in.conn, welcome{})
	if err != nil {
		in.conn.Close()
	}
	return err
}

func (in *Incoming) Close() error { return in.conn.Close() }

// Done is closed when the computer has gone.
func (in *Incoming) Done() <-chan struct{} { return in.conn.done }

func http2Only() (*http.Protocols, *http.HTTP2Config) {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true) // it is inside TLS already
	return p, &http.HTTP2Config{MaxConcurrentStreams: 1000, SendPingTimeout: 20 * time.Second, PingTimeout: 20 * time.Second}
}

// clientOn sends HTTP requests over connections from open, which is called again
// when a connection is lost.
func clientOn(open func(context.Context) (net.Conn, error)) *http.Client {
	p, c := http2Only()
	c.StrictMaxConcurrentRequests = true
	return &http.Client{Transport: &http.Transport{Protocols: p, HTTP2: c, DisableCompression: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return open(ctx) }}}
}

// once hands out c a single time.
func once(c net.Conn) func(context.Context) (net.Conn, error) {
	var used atomic.Bool
	return func(context.Context) (net.Conn, error) {
		if used.Swap(true) {
			return nil, ErrOffline
		}
		return c, nil
	}
}

// serveOn answers HTTP requests from the other end until c closes or ctx ends.
func serveOn(ctx context.Context, c *conn, h http.Handler) {
	p, c2 := http2Only()
	srv := &http.Server{Handler: h, Protocols: p, HTTP2: c2, BaseContext: func(net.Listener) context.Context { return ctx }}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	srv.Serve(&single{conn: c})
	srv.Close()
}

// single is a listener with exactly one connection.
type single struct {
	conn *conn
	used bool
}

func (s *single) Accept() (net.Conn, error) {
	if !s.used {
		s.used = true
		return s.conn, nil
	}
	<-s.conn.done
	return nil, net.ErrClosed
}
func (s *single) Close() error   { return nil }
func (s *single) Addr() net.Addr { return s.conn.LocalAddr() }
