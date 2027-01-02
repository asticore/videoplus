package voice

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net/http"
	"testing"
	"time"
)

func TestCertAddress(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://s3.amazonaws.com/echo.api/echo-api-cert.pem":       true,
		"HTTPS://S3.amazonaws.com:443/echo.api/a/../cert.pem":       true,
		"http://s3.amazonaws.com/echo.api/cert.pem":                 false,
		"https://notamazon.com/echo.api/cert.pem":                   false,
		"https://s3.amazonaws.com/EcHo.aPi/cert.pem":                false,
		"https://s3.amazonaws.com:563/echo.api/cert.pem":            false,
		"https://s3.amazonaws.com/echo.api/../evil-bucket/cert.pem": false,
		"https://s3.amazonaws.com@evil.example/echo.api/cert.pem":   false,
		"https://user@s3.amazonaws.com/echo.api/echo-api-cert.pem":  false,
	} {
		if _, got := certAddress(in); got != ok {
			t.Errorf("%s = %v", in, got)
		}
	}
}

func TestSigned(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, DNSNames: []string{signer},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	s := &service{certs: map[string]*x509.Certificate{}, roots: roots,
		fetch: func(string) ([]byte, error) {
			return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
		}}

	body := []byte(`{"request":{}}`)
	sum := sha256.Sum256(body)
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	h := http.Header{}
	h.Set("SignatureCertChainUrl", "https://s3.amazonaws.com/echo.api/cert.pem")
	h.Set("Signature-256", base64.StdEncoding.EncodeToString(sig))
	if err := s.signed(h, body); err != nil {
		t.Fatal(err)
	}
	if s.signed(h, []byte(`{"request":{ }}`)) == nil {
		t.Fatal("a changed body passed")
	}
	// A certificate nobody trusts is refused.
	s.certs, s.roots = map[string]*x509.Certificate{}, x509.NewCertPool()
	if s.signed(h, body) == nil {
		t.Fatal("an untrusted certificate passed")
	}
}

func TestScore(t *testing.T) {
	for _, c := range []struct {
		said, title string
		want        int
	}{
		{"dark knight", "The Dark Knight", 3},
		{"spider man", "Spider-Man", 3},
		{"fast and furious", "Fast & Furious", 3},
		{"alien", "Alien: Romulus", 2},
		{"knight", "The Dark Knight", 1},
		{"night", "The Dark Knight", 0},
	} {
		if got := score(words(c.said), words(c.title)); got != c.want {
			t.Errorf("%q against %q = %d", c.said, c.title, got)
		}
	}
}
