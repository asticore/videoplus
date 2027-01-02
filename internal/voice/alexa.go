package voice

// An Alexa custom skill that stays in its owner's developer account needs no
// certification. Amazon calls it at this server's https address and signs every
// request: https://developer.amazon.com/en-US/docs/alexa/custom-skills/host-a-custom-skill-as-a-web-service.html

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
)

const signer = "echo-api.amazon.com"

// certAddress accepts only the place Amazon keeps its certificates.
func certAddress(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), "s3.amazonaws.com") ||
		u.Port() != "" && u.Port() != "443" || u.User != nil {
		return "", false
	}
	p := path.Clean(u.Path)
	if !strings.HasPrefix(p, "/echo.api/") {
		return "", false
	}
	return "https://s3.amazonaws.com" + p, true
}

var client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func fetchCerts(address string) ([]byte, error) {
	res, err := client.Get(address)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("could not get Amazon's certificate: " + res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 64<<10))
}

// certificate returns the checked certificate at an address.
func (s *service) certificate(address string) (*x509.Certificate, error) {
	s.mu.Lock()
	c := s.certs[address]
	s.mu.Unlock()
	if c != nil && time.Now().Before(c.NotAfter) {
		return c, nil
	}
	raw, err := s.fetch(address)
	if err != nil {
		return nil, err
	}
	var chain []*x509.Certificate
	for block, rest := pem.Decode(raw); block != nil; block, rest = pem.Decode(rest) {
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		chain = append(chain, c)
	}
	if len(chain) == 0 {
		return nil, errors.New("no certificate")
	}
	between := x509.NewCertPool()
	for _, c := range chain[1:] {
		between.AddCert(c)
	}
	if _, err := chain[0].Verify(x509.VerifyOptions{DNSName: signer, Intermediates: between, Roots: s.roots}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.certs) > 8 {
		clear(s.certs)
	}
	s.certs[address] = chain[0]
	return chain[0], nil
}

// signed checks that Amazon sent body.
func (s *service) signed(h http.Header, body []byte) error {
	address, ok := certAddress(h.Get("SignatureCertChainUrl"))
	signature, err := base64.StdEncoding.DecodeString(h.Get("Signature-256"))
	if !ok || err != nil || len(signature) == 0 {
		return errors.New("not signed")
	}
	c, err := s.certificate(address)
	if err != nil {
		return err
	}
	key, ok := c.PublicKey.(*rsa.PublicKey)
	if !ok {
		return errors.New("unexpected key type")
	}
	sum := sha256.Sum256(body)
	return rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], signature)
}

type alexaRequest struct {
	Request struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		Intent    struct {
			Name  string `json:"name"`
			Slots map[string]struct {
				Value string `json:"value"`
			} `json:"slots"`
		} `json:"intent"`
	} `json:"request"`
}

const help = "Say play, and then the name of a movie or show. You can also say pause, resume or stop."

var alexaActions = map[string]string{
	"PlayIntent": "play", "AMAZON.PauseIntent": "pause", "AMAZON.ResumeIntent": "resume",
	"AMAZON.StopIntent": "stop", "AMAZON.CancelIntent": "",
}

func (s *service) handleAlexa(w http.ResponseWriter, r *http.Request) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil {
		return httpx.BadRequest("That request is too large.")
	}
	var in alexaRequest
	if err := s.signed(r.Header, body); err != nil {
		s.Log.Warn("refused a request to the Alexa address", "error", err)
		return httpx.BadRequest("That request was not signed by Amazon.")
	}
	if json.Unmarshal(body, &in) != nil || time.Since(in.Request.Timestamp).Abs() > 150*time.Second {
		return httpx.BadRequest("That request is not a current one.")
	}
	u, err := s.owner(r, r.PathValue("key"))
	if err != nil {
		return err
	}
	spoken, done := help, false
	switch in.Request.Type {
	case "IntentRequest":
		intent := in.Request.Intent
		action, known := alexaActions[intent.Name]
		switch {
		case action != "":
			res, err := s.run(r.Context(), u, CommandInput{Action: action, Title: intent.Slots["title"].Value})
			if err != nil {
				return err
			}
			spoken, done = res.Spoken, true
		case known:
			spoken, done = "OK.", true
		}
	case "SessionEndedRequest":
		spoken, done = "", true
	}
	response := map[string]any{"shouldEndSession": done}
	if spoken != "" {
		response["outputSpeech"] = map[string]string{"type": "PlainText", "text": spoken}
	}
	return httpx.JSON(w, map[string]any{"version": "1.0", "response": response})
}
