// Package mail sends the server's email through the mail server an admin set up.
package mail

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"database/sql"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// The key predates this package, when only books sent mail.
const key = "books.mail"

// Config is the mail server as stored.
type Config struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	From     string `json:"from"`
}

// View is the mail server. The password is never sent back.
type View struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	From        string `json:"from"`
	HasPassword bool   `json:"hasPassword"`
}

// Input changes the mail server. Leave password out to keep it.
type Input struct {
	Host     string  `json:"host"`
	Port     int     `json:"port"`
	Username string  `json:"username"`
	Password *string `json:"password"`
	From     string  `json:"from"`
}

// Sender sends mail and holds the routes for its settings.
type Sender struct {
	db  *sql.DB
	log *slog.Logger
}

func New(db *sql.DB, log *slog.Logger) *Sender { return &Sender{db, log} }

// Get returns the stored mail server.
func (s *Sender) Get(ctx context.Context) (Config, error) {
	return settings.Get(ctx, s.db, key, Config{})
}

// Ready reports whether a mail server is set up.
func (s *Sender) Ready(ctx context.Context) bool {
	c, err := s.Get(ctx)
	return err == nil && c.Host != ""
}

// Send mails plain text in the background, so that no request waits for the
// mail server. A failure only reaches the log.
func (s *Sender) Send(ctx context.Context, to, subject, text string) {
	c, err := s.Get(ctx)
	if err != nil || c.Host == "" || to == "" {
		return
	}
	body := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@videoplus>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n",
		c.From, to, mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z), rand.Text(), strings.ReplaceAll(text, "\n", "\r\n"))
	ctx = context.WithoutCancel(ctx)
	go func() {
		if err := Deliver(ctx, c, to, []byte(body)); err != nil {
			s.log.Warn("could not send an email", "error", err)
		}
	}()
}

// Address accepts a bare email address. Anything else could add mail headers.
func Address(text string) (string, error) {
	text = strings.TrimSpace(text)
	a, err := mail.ParseAddress(text)
	if err != nil || a.Address != text || len(text) > 254 || strings.ContainsAny(text, "\r\n") {
		return "", httpx.BadRequest("That is not an email address.")
	}
	return text, nil
}

func (s *Sender) HandleGet(w http.ResponseWriter, r *http.Request) error {
	c, err := settings.Get(r.Context(), s.db, key, Config{Port: 587})
	if err != nil {
		return err
	}
	return httpx.JSON(w, View{c.Host, c.Port, c.Username, c.From, c.Password != ""})
}

func (s *Sender) HandleSet(w http.ResponseWriter, r *http.Request) error {
	var in Input
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	old, err := settings.Get(ctx, s.db, key, Config{})
	if err != nil {
		return err
	}
	c := Config{Host: strings.TrimSpace(in.Host), Port: in.Port, Username: strings.TrimSpace(in.Username), From: strings.TrimSpace(in.From)}
	switch {
	case in.Password != nil:
		c.Password = *in.Password
	case c.Host == old.Host:
		c.Password = old.Password // never sent to a server it was not typed for
	}
	if c.Host != "" {
		if c.Port < 1 || c.Port > 65535 {
			return httpx.BadRequest("The port is not valid. It is usually 587 or 465.")
		}
		if c.From, err = Address(c.From); err != nil {
			return err
		}
	}
	if err := settings.Set(ctx, s.db, key, c); err != nil {
		return err
	}
	return s.HandleGet(w, r)
}

// Deliver sends over TLS: from the start on port 465, else with STARTTLS. The
// library refuses to send a password without it, except to this computer.
func Deliver(ctx context.Context, c Config, to string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
	if err != nil {
		return err
	}
	defer conn.Close()
	if d, ok := ctx.Deadline(); ok {
		conn.SetDeadline(d)
	}
	secure := &tls.Config{ServerName: c.Host}
	if c.Port == 465 {
		conn = tls.Client(conn, secure)
	}
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(secure); err != nil {
			return err
		}
	}
	if c.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
			return err
		}
	}
	if err := client.Mail(c.From); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}
