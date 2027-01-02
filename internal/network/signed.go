package network

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Signed is a message and its signature. The kind is part of what is signed, so
// one sort of message can never stand in for another.
type Signed struct {
	Body []byte `json:"body"`
	Sig  []byte `json:"sig"`
}

func sign(key ed25519.PrivateKey, kind string, v any) Signed {
	body, err := json.Marshal(v)
	if err != nil {
		panic(err) // only plain structs are signed
	}
	return Signed{body, ed25519.Sign(key, append([]byte("videoplus:"+kind+":"), body...))}
}

var errForged = errors.New("the signature is not right")

// open checks m against pub and reads it into v.
func (m Signed) open(pub []byte, kind string, v any) error {
	if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, append([]byte("videoplus:"+kind+":"), m.Body...), m.Sig) {
		return errForged
	}
	return json.Unmarshal(m.Body, v)
}

// idOf names a key. Nobody can claim another's name without its private key.
func idOf(pub []byte) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:16])
}

// Server is what a server says about itself.
type Server struct {
	ID   string   `json:"id"`
	Key  []byte   `json:"key"`
	Name string   `json:"name"`
	URLs []string `json:"urls"`
	Seq  int64    `json:"seq"`
}

// server reads a server record, which carries its own key.
func server(m Signed) (Server, error) {
	var s Server
	if err := json.Unmarshal(m.Body, &s); err != nil {
		return s, err
	}
	if err := m.open(s.Key, "server", &s); err != nil {
		return s, err
	}
	if s.ID != idOf(s.Key) || len(s.URLs) > 8 {
		return s, errForged
	}
	return s, nil
}

// Profile is an account as it travels between servers. It is signed with the
// account's own key, which only the password unlocks, so no server owner can
// change it from what is stored.
type Profile struct {
	ID    string `json:"id"`
	Key   []byte `json:"key"`
	Seq   int64  `json:"seq"`
	Name  string `json:"name"`
	Hash  string `json:"hash"` // of the password, as servers store it
	Email string `json:"email,omitempty"`
	// Code is the two-step secret, locked with the password. CodeSet means the
	// person changed it, so an empty Code turns two-step sign-in off.
	Code    []byte   `json:"code,omitempty"`
	CodeSet bool     `json:"codeSet,omitempty"`
	Salt    []byte   `json:"salt"`
	Sealed  []byte   `json:"sealed"` // the private key, locked with the password
	Servers []Signed `json:"servers"`
	Deleted bool     `json:"deleted"`
}

// hashPrefix is the only password hash accepted from another server. Other
// settings could make checking one use any amount of memory.
const hashPrefix = "$argon2id$v=19$m=19456,t=2,p=1$"

func profile(m Signed) (Profile, error) {
	var p Profile
	if err := json.Unmarshal(m.Body, &p); err != nil {
		return p, err
	}
	if err := m.open(p.Key, "profile", &p); err != nil {
		return p, err
	}
	if p.ID != idOf(p.Key) || !strings.HasPrefix(p.Hash, hashPrefix) || len(p.Hash) > 128 || len(p.Name) > 256 || len(p.Email) > 254 || len(p.Code) > 256 || len(p.Servers) > 32 {
		return p, errForged
	}
	return p, nil
}

// lists reports whether the person added the server to their account.
func (p Profile) lists(id string) bool {
	for _, m := range p.Servers {
		if s, err := server(m); err == nil && s.ID == id {
			return true
		}
	}
	return false
}

func locker(password string, salt []byte) cipher.AEAD {
	block, err := aes.NewCipher(argon2.IDKey([]byte("seal:"+password), salt, 2, 19*1024, 1, 32))
	if err != nil {
		panic(err) // the key is always 32 bytes
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return gcm
}

func (p *Profile) seal(key ed25519.PrivateKey, password string) {
	p.Salt = make([]byte, 16)
	rand.Read(p.Salt)
	gcm := locker(password, p.Salt)
	nonce := make([]byte, gcm.NonceSize())
	rand.Read(nonce)
	p.Sealed = gcm.Seal(nonce, nonce, key.Seed(), []byte(p.ID))
}

func (p Profile) unseal(password string) (ed25519.PrivateKey, error) {
	gcm := locker(password, p.Salt)
	if len(p.Sealed) < gcm.NonceSize() {
		return nil, errForged
	}
	seed, err := gcm.Open(nil, p.Sealed[:gcm.NonceSize()], p.Sealed[gcm.NonceSize():], []byte(p.ID))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errForged
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// safeURL allows https, and plain http only inside a home network, because
// password hashes and history travel to these addresses.
func safeURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "http" && ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
}
