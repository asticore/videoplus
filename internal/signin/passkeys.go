package signin

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// Passkeys (WebAuthn). The browser hands over the public key in a standard
// form, and attestation is not asked for, so nothing else has to be parsed.

var b64 = base64.RawURLEncoding

type Challenge struct {
	Challenge string   `json:"challenge"`
	RPID      string   `json:"rpId"`
	UserID    string   `json:"userId,omitempty"`
	UserName  string   `json:"userName,omitempty"`
	Exclude   []string `json:"exclude,omitempty"`
}

// Credential is the browser's answer. Binary values are base64url.
type Credential struct {
	ID                string `json:"id"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	PublicKey         string `json:"publicKey,omitempty"` // when registering
	Signature         string `json:"signature,omitempty"` // when signing in
	Name              string `json:"name,omitempty"`
}

type Passkey struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
}

func (s *service) passkeyRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "POST", Path: "/api/signin/passkeys/new", Access: httpx.User, Summary: "Start adding a passkey", Resp: Challenge{}, Handle: s.handleRegisterStart},
		{Method: "POST", Path: "/api/signin/passkeys", Access: httpx.User, Summary: "Save the new passkey", Req: Credential{}, Handle: s.handleRegister},
		{Method: "DELETE", Path: "/api/signin/passkeys/{id}", Access: httpx.User, Summary: "Remove a passkey", Handle: s.handleDeletePasskey},
		{Method: "POST", Path: "/api/signin/passkeys/challenge", Summary: "Start signing in with a passkey", Resp: Challenge{}, Handle: s.handleChallenge},
		{Method: "POST", Path: "/api/signin/passkeys/login", Summary: "Sign in with a passkey", Req: Credential{}, Handle: s.handlePasskeyLogin},
	}
}

func rpID(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.Host); err == nil {
		return host
	}
	return r.Host
}

func (s *service) handleRegisterStart(w http.ResponseWriter, r *http.Request) error {
	u := auth.From(r.Context())
	if u.SessionID() == 0 {
		return httpx.Forbidden("Sign in with your own account to add a passkey.")
	}
	out := Challenge{Challenge: random(32), RPID: rpID(r), UserID: b64.EncodeToString([]byte(strconvID(u.ID))), UserName: u.Name}
	rows, err := s.DB.QueryContext(r.Context(), `SELECT credential_id FROM signin_passkeys WHERE user_id = ?`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		out.Exclude = append(out.Exclude, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := s.put("reg:"+out.Challenge, pending{user: u.ID}); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

type clientData struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	Origin    string `json:"origin"`
}

var errPasskey = errors.New("that passkey answer is not valid")

// check reads what the browser and the authenticator signed: the kind of
// request, this site, and that the person proved who they are.
func check(r *http.Request, c Credential, kind string) (challenge string, authData, clientJSON []byte, counter uint32, err error) {
	clientJSON, err1 := b64.DecodeString(c.ClientDataJSON)
	authData, err2 := b64.DecodeString(c.AuthenticatorData)
	var d clientData
	if err1 != nil || err2 != nil || json.Unmarshal(clientJSON, &d) != nil || len(authData) < 37 {
		return "", nil, nil, 0, errPasskey
	}
	origin, err3 := url.Parse(d.Origin)
	rp := sha256.Sum256([]byte(rpID(r)))
	const present, verified = 1, 4
	if err3 != nil || d.Type != kind || !strings.EqualFold(origin.Host, r.Host) || !bytes.Equal(authData[:32], rp[:]) || authData[32]&(present|verified) != present|verified {
		return "", nil, nil, 0, errPasskey
	}
	return d.Challenge, authData, clientJSON, binary.BigEndian.Uint32(authData[33:37]), nil
}

func (s *service) handleRegister(w http.ResponseWriter, r *http.Request) error {
	var in Credential
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	u := auth.From(r.Context())
	challenge, _, _, counter, err := check(r, in, "webauthn.create")
	if err != nil {
		return httpx.BadRequest("That passkey could not be added.")
	}
	if p, ok := s.take("reg:" + challenge); !ok || p.user != u.ID {
		return httpx.BadRequest("That took too long. Try again.")
	}
	der, err := b64.DecodeString(in.PublicKey)
	if err != nil {
		return httpx.BadRequest("That passkey could not be added.")
	}
	key, err := x509.ParsePKIXPublicKey(der)
	switch key.(type) {
	case *ecdsa.PublicKey, *rsa.PublicKey:
	default:
		err = errPasskey
	}
	if err != nil || in.ID == "" || len(in.ID) > 1400 {
		return httpx.BadRequest("This kind of passkey is not supported.")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		name = "Passkey"
	}
	if _, err := s.DB.ExecContext(r.Context(), `INSERT INTO signin_passkeys (credential_id, user_id, name, public_key, counter, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		in.ID, u.ID, name, der, counter, db.Now()); err != nil {
		return err
	}
	s.Auth.Audit(r, u.Name, "Added a passkey", name)
	return httpx.NoContent(w)
}

func (s *service) handleDeletePasskey(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.ID(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM signin_passkeys WHERE id = ? AND user_id = ?`, id, auth.From(r.Context()).ID); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (s *service) handleChallenge(w http.ResponseWriter, r *http.Request) error {
	out := Challenge{Challenge: random(32), RPID: rpID(r)}
	if err := s.put("get:"+out.Challenge, pending{}); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}

func (s *service) handlePasskeyLogin(w http.ResponseWriter, r *http.Request) error {
	var in Credential
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	refused := httpx.Unauthorized("That passkey was not accepted.")
	challenge, authData, clientJSON, counter, err := check(r, in, "webauthn.get")
	if err != nil {
		return refused
	}
	if _, ok := s.take("get:" + challenge); !ok {
		return refused
	}
	var id, user, before int64
	var der []byte
	err = s.DB.QueryRowContext(r.Context(), `SELECT id, user_id, public_key, counter FROM signin_passkeys WHERE credential_id = ?`, in.ID).Scan(&id, &user, &der, &before)
	if errors.Is(err, sql.ErrNoRows) {
		return refused
	}
	if err != nil {
		return err
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return err
	}
	sig, err := b64.DecodeString(in.Signature)
	if err != nil {
		return refused
	}
	client := sha256.Sum256(clientJSON)
	sum := sha256.Sum256(append(authData, client[:]...))
	ok := false
	switch k := key.(type) {
	case *ecdsa.PublicKey:
		ok = ecdsa.VerifyASN1(k, sum[:], sig)
	case *rsa.PublicKey:
		ok = rsa.VerifyPKCS1v15(k, crypto.SHA256, sum[:], sig) == nil
	}
	// A counter that goes back means the key was copied. Many keys stay at 0.
	if !ok || (before > 0 && int64(counter) <= before) {
		return refused
	}
	if _, err := s.DB.ExecContext(r.Context(), `UPDATE signin_passkeys SET counter = ? WHERE id = ?`, counter, id); err != nil {
		return err
	}
	login, err := s.Auth.StartSession(w, r, user, "")
	if err != nil {
		return err
	}
	return httpx.JSON(w, login)
}
