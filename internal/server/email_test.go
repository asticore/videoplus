package server_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/mail"
	"github.com/asticore/videoplus/internal/network"
)

// mailbox is a mail server that keeps what it is sent.
func mailbox(t *testing.T) (mail.Input, <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan string, 16)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				in := bufio.NewReader(c)
				say := func(s string) { io.WriteString(c, s+"\r\n") }
				say("220 ready")
				var message strings.Builder
				for {
					line, err := in.ReadString('\n')
					if err != nil {
						return
					}
					switch strings.ToUpper(strings.Fields(line + " x")[0]) {
					case "DATA":
						say("354 go")
						for line != ".\r\n" {
							if line, err = in.ReadString('\n'); err != nil {
								return
							}
							message.WriteString(line)
						}
						got <- message.String()
						say("250 ok")
					case "RCPT":
						message.WriteString(line)
						say("250 ok")
					case "QUIT":
						say("221 bye")
						return
					default:
						say("250 ok")
					}
				}
			}()
		}
	}()
	port, _ := strconv.Atoi(l.Addr().String()[strings.LastIndex(l.Addr().String(), ":")+1:])
	return mail.Input{Host: "127.0.0.1", Port: port, From: "videoplus@example.com"}, got
}

// next returns the next mail to an address.
func next(t *testing.T, got <-chan string, to string) string {
	t.Helper()
	var m string
	until(t, "mail to "+to, func() bool {
		select {
		case m = <-got:
			return strings.Contains(m, "<"+to+">")
		default:
			return false
		}
	})
	_, subject, _ := strings.Cut(m, "Subject: ")
	subject, _, _ = strings.Cut(subject, "\r\n")
	subject, _ = new(mime.WordDecoder).DecodeHeader(subject)
	return subject + "\n" + m
}

func confirm(t *testing.T, a *app, message string) {
	t.Helper()
	token := regexp.MustCompile(`verify\?token=([\w-]+)`).FindStringSubmatch(message)
	if token == nil {
		t.Fatalf("no link in %s", message)
	}
	res, err := http.PostForm(a.url+"/api/auth/verify", url.Values{"token": {token[1]}})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if page, _ := io.ReadAll(res.Body); !strings.Contains(string(page), "Confirmed") {
		t.Fatalf("page = %s", page)
	}
}

func TestEmailSignIn(t *testing.T) {
	a, admin := start(t)
	// Without a mail server nobody is held back.
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Early", Email: "early@example.com", Password: "password1", Role: auth.RoleMember}, 201, nil)
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "EARLY@example.com", Password: "password1"}, 200, nil)

	server, got := mailbox(t)
	a.do("PUT", "/api/mail", admin, server, 200, nil)
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Sam", Password: "password1", Role: auth.RoleMember}, 400, nil)
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Sam", Email: "early@example.com", Password: "password1", Role: auth.RoleMember}, 409, nil)
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Sam", Email: "sam@example.com", Password: "password1", Role: auth.RoleMember}, 201, nil)
	m := next(t, got, "sam@example.com")
	login := auth.Credentials{Name: "sam@example.com", Password: "password1"}
	a.do("POST", "/api/auth/login", "", login, 403, nil)
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Sam", Password: "password1"}, 403, nil)
	confirm(t, a, m)
	var in auth.Login
	a.do("POST", "/api/auth/login", "", login, 200, &in)
	if !in.User.EmailVerified || in.User.Email != "sam@example.com" {
		t.Fatalf("user = %+v", in.User)
	}

	// A new address is confirmed again, and the old one is told.
	a.do("PUT", "/api/me/email", in.Token, auth.EmailChange{Email: "new@example.com", Password: "wrong one"}, 400, nil)
	a.do("PUT", "/api/me/email", in.Token, auth.EmailChange{Email: "new@example.com", Password: "password1"}, 204, nil)
	seen := next(t, got, "sam@example.com")
	if !strings.Contains(seen, "changed") {
		t.Fatalf("old address got %s", seen)
	}
}

func TestMailForAccountsAcrossServers(t *testing.T) {
	home, homeAdmin := start(t)
	other, otherAdmin := start(t)
	server, got := mailbox(t)
	home.do("PUT", "/api/mail", homeAdmin, server, 200, nil)
	server2, got2 := mailbox(t)
	other.do("PUT", "/api/mail", otherAdmin, server2, 200, nil)

	var pass, second network.Pass
	home.do("POST", "/api/network/passes", homeAdmin, network.PassInput{Role: auth.RoleMember, Days: 7}, 201, &pass)
	var sam auth.Login
	home.do("POST", "/api/network/start", "", network.Start{Code: pass.Code, Name: "Sam", Email: "sam@example.com", Password: "a long password"}, 200, &sam)
	confirm(t, home, next(t, got, "sam@example.com"))

	other.do("POST", "/api/network/passes", otherAdmin, network.PassInput{Role: auth.RoleMember, Days: 7}, 201, &second)
	home.do("POST", "/api/network/account/add", sam.Token, network.UsePass{Pass: second, Password: "a long password"}, 204, nil)
	if m := next(t, got, "sam@example.com"); !strings.Contains(m, "added to a server") {
		t.Fatalf("home sent %s", m)
	}
	confirm(t, other, next(t, got2, "sam@example.com"))
	other.do("POST", "/api/auth/login", "", auth.Credentials{Name: "sam@example.com", Password: "a long password"}, 200, nil)

	// A new address reaches the other server.
	home.do("PUT", "/api/me/email", sam.Token, auth.EmailChange{Email: "moved@example.com", Password: "a long password"}, 204, nil)
	until(t, "the address", func() bool {
		return other.status("/api/auth/login", auth.Credentials{Name: "moved@example.com", Password: "a long password"}) == 200
	})
}

func TestTwoStepTravelsAndNewPlaces(t *testing.T) {
	network.RetryEvery = 50 * time.Millisecond
	home, homeAdmin := start(t)
	other, otherAdmin := start(t)
	server, got := mailbox(t)
	other.do("PUT", "/api/mail", otherAdmin, server, 200, nil)

	var pass, second network.Pass
	home.do("POST", "/api/network/passes", homeAdmin, network.PassInput{Role: auth.RoleMember, Days: 7}, 201, &pass)
	var sam auth.Login
	const password = "a long password"
	home.do("POST", "/api/network/start", "", network.Start{Code: pass.Code, Name: "Sam", Email: "sam@example.com", Password: password}, 200, &sam)
	other.do("POST", "/api/network/passes", otherAdmin, network.PassInput{Role: auth.RoleMember, Days: 7}, 201, &second)
	home.do("POST", "/api/network/account/add", sam.Token, network.UsePass{Pass: second, Password: password}, 204, nil)
	confirm(t, other, next(t, got, "sam@example.com"))

	login := auth.Credentials{Name: "sam@example.com", Password: password}
	var setup auth.TOTPSetup
	home.do("POST", "/api/me/totp", sam.Token, auth.PasswordConfirm{Password: password}, 200, &setup)
	home.do("POST", "/api/me/totp/confirm", sam.Token, auth.CodeInput{Code: codeAt(t, setup.Secret, time.Now().Unix()/30), Password: password}, 200, nil)
	until(t, "two-step on the other server", func() bool { return other.status("/api/auth/login", login) == 401 })
	login.Code = codeAt(t, setup.Secret, time.Now().Unix()/30+1)
	other.do("POST", "/api/auth/login", "", login, 200, nil)

	// From somewhere new, the link in the mail comes first.
	from := func(ip string) int {
		t.Helper()
		login := auth.Credentials{Name: "sam@example.com", Password: password + "x"}
		login.Password, login.Code = password, ""
		body, _ := json.Marshal(login)
		req, _ := http.NewRequest("POST", other.url+"/api/auth/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", ip)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	home.do("POST", "/api/me/totp/off", sam.Token, auth.PasswordConfirm{Password: password}, 204, nil)
	until(t, "two-step off", func() bool { return from("127.0.0.1") == 200 })
	if s := from("203.0.113.9"); s != 403 {
		t.Fatalf("new place = %d", s)
	}
	confirm(t, other, next(t, got, "sam@example.com"))
	if s := from("203.0.113.9"); s != 200 {
		t.Fatalf("approved place = %d", s)
	}
}
