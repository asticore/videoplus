package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Web Push without a library: RFC 8291 encrypts the message for one browser,
// and RFC 8292 (VAPID) signs the request so the push service accepts it.

var b64 = base64.RawURLEncoding

// decode accepts base64url with or without padding.
func decode(s string) ([]byte, error) { return b64.DecodeString(strings.TrimRight(s, "=")) }

// encrypt builds an aes128gcm body that only the holder of the browser's
// private key can read. sender and salt must be new for every message.
func encrypt(plain []byte, p256dh, secret string, sender *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	rawKey, err := decode(p256dh)
	if err != nil {
		return nil, err
	}
	auth, err := decode(secret)
	if err != nil || len(auth) != 16 {
		return nil, errors.New("the subscription's secret is not valid")
	}
	browser, err := ecdh.P256().NewPublicKey(rawKey)
	if err != nil {
		return nil, err
	}
	shared, err := sender.ECDH(browser)
	if err != nil {
		return nil, err
	}
	pub := sender.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(rawKey)+string(pub), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := append([]byte{}, salt...)
	out = binary.BigEndian.AppendUint32(out, 4096) // record size
	out = append(out, byte(len(pub)))
	out = append(out, pub...)
	// 2 marks the last record.
	return gcm.Seal(out, nonce, append(append([]byte{}, plain...), 2), nil), nil
}

// vapid returns the Authorization header for a request to endpoint. subject is
// a web or mail address for whoever runs this server.
func vapid(endpoint, subject string, key *ecdsa.PrivateKey) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": time.Now().Add(12 * time.Hour).Unix(), "sub": subject})
	if err != nil {
		return "", err
	}
	signed := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		return "", err
	}
	return "vapid t=" + signed + "." + b64.EncodeToString(sig) + ", k=" + b64.EncodeToString(pub), nil
}

// errGone means the browser dropped the subscription.
var errGone = errors.New("the subscription no longer exists")

type target struct{ endpoint, p256dh, auth string }

func deliver(ctx context.Context, client *http.Client, to target, plain []byte, subject string, key *ecdsa.PrivateKey) error {
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	body, err := encrypt(plain, to.p256dh, to.auth, sender, salt)
	if err != nil {
		return err
	}
	header, err := vapid(to.endpoint, subject, key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", to.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", header)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "86400")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return errGone
	case res.StatusCode >= 300:
		return fmt.Errorf("the push service answered %s", res.Status)
	}
	return nil
}

// publicOnly stops a made-up subscription from pointing the server at something
// on its own network. Push services are all on the internet.
func publicOnly(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := ap.Addr().Unmap(); !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return fmt.Errorf("%s is not an internet address", ip)
	}
	return nil
}

func newClient() *http.Client {
	return &http.Client{
		Timeout:       15 * time.Second,
		Transport:     &http.Transport{DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: publicOnly}).DialContext, ForceAttemptHTTP2: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
