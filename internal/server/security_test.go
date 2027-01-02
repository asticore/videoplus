package server_test

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/auth"
)

func codeAt(t *testing.T, secret string, step int64) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	h := hmac.New(sha1.New, key)
	binary.Write(h, binary.BigEndian, step)
	s := h.Sum(nil)
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(s[s[19]&15:])&0x7fffffff)%1000000)
}

func TestTwoStepSignIn(t *testing.T) {
	a, token := start(t)
	// Every code comes from one 30 second step. Start early in it, so a slow
	// machine does not move on to the next one halfway through.
	if left := 30 - time.Now().Unix()%30; left < 15 {
		time.Sleep(time.Duration(left) * time.Second)
	}
	now := time.Now().Unix() / 30
	var setup auth.TOTPSetup
	a.do("POST", "/api/me/totp", token, auth.PasswordConfirm{Password: "wrong-one"}, 400, nil)
	a.do("POST", "/api/me/totp", token, auth.PasswordConfirm{Password: "password1"}, 200, &setup)
	var rec auth.Recovery
	a.do("POST", "/api/me/totp/confirm", token, auth.CodeInput{Code: codeAt(t, setup.Secret, now-1)}, 200, &rec)

	in := auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}
	a.do("POST", "/api/auth/login", "", in, 401, nil) // no code
	in.Code = codeAt(t, setup.Secret, now-1)
	a.do("POST", "/api/auth/login", "", in, 401, nil) // already used
	in.Code = codeAt(t, setup.Secret, now)
	a.do("POST", "/api/auth/login", "", in, 200, nil)
	// An app with only a password box.
	app := auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1" + codeAt(t, setup.Secret, now+1)}
	a.do("POST", "/api/auth/login", "", app, 200, nil)
	in.Code = rec.Codes[0]
	a.do("POST", "/api/auth/login", "", in, 200, nil)
	a.do("POST", "/api/auth/login", "", in, 401, nil) // recovery codes work once

	a.do("POST", "/api/me/totp/off", token, auth.PasswordConfirm{Password: "password1"}, 204, nil)
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Admin", Email: "admin@example.com", Password: "password1"}, 200, nil)

	var log []auth.AuditEntry
	a.do("GET", "/api/audit", token, nil, 200, &log)
	if len(log) < 5 || log[0].Action != "Signed in" {
		t.Errorf("activity log: %+v", log)
	}
}
