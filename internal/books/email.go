package books

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/settings"
)

// Mail services and Amazon refuse more than this.
const maxAttachment = 50 << 20

const mailKey = "books.mail"

type mailConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	From     string `json:"from"`
}

// Mail is the mail server. The password is never sent back.
type Mail struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	From        string `json:"from"`
	HasPassword bool   `json:"hasPassword"`
}

// MailInput changes the mail server. Leave password out to keep it.
type MailInput struct {
	Host     string  `json:"host"`
	Port     int     `json:"port"`
	Username string  `json:"username"`
	Password *string `json:"password"`
	From     string  `json:"from"`
}

// Devices is one person's e-reader setup.
type Devices struct {
	Email    string `json:"email"`
	From     string `json:"from"` // the address the e-reader must accept
	KOReader bool   `json:"koreader"`
	// Password is only filled in right after it was made.
	Password string `json:"password"`
}

// DeviceInput changes the e-reader address. Empty removes it.
type DeviceInput struct {
	Email string `json:"email"`
}

func (s *service) devices(ctx context.Context, user int64) (Devices, error) {
	var d Devices
	err := s.db.QueryRowContext(ctx, `SELECT email, ko_key <> '' FROM books_devices WHERE user_id = ?`, user).Scan(&d.Email, &d.KOReader)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return d, err
	}
	c, err := settings.Get(ctx, s.db, mailKey, mailConfig{})
	d.From = c.From
	return d, err
}

func (s *service) reply(w http.ResponseWriter, r *http.Request, password string) error {
	d, err := s.devices(r.Context(), auth.From(r.Context()).ID)
	if err != nil {
		return err
	}
	d.Password = password
	return httpx.JSON(w, d)
}

func (s *service) handleDevices(w http.ResponseWriter, r *http.Request) error {
	return s.reply(w, r, "")
}

// address accepts a bare email address. Anything else could add mail headers.
func address(text string) (string, error) {
	text = strings.TrimSpace(text)
	a, err := mail.ParseAddress(text)
	if err != nil || a.Address != text || strings.ContainsAny(text, "\r\n") {
		return "", httpx.BadRequest("That is not an email address.")
	}
	return text, nil
}

func (s *service) handleSetDevices(w http.ResponseWriter, r *http.Request) error {
	var in DeviceInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if in.Email != "" {
		var err error
		if in.Email, err = address(in.Email); err != nil {
			return err
		}
	}
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO books_devices (user_id, email) VALUES (?, ?)
		ON CONFLICT DO UPDATE SET email = excluded.email`, auth.From(r.Context()).ID, in.Email); err != nil {
		return err
	}
	return s.reply(w, r, "")
}

func (s *service) handleNewKey(w http.ResponseWriter, r *http.Request) error {
	password := strings.ToLower(rand.Text()[:16]) // short enough to type on an e-reader
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO books_devices (user_id, ko_key) VALUES (?, ?)
		ON CONFLICT DO UPDATE SET ko_key = excluded.ko_key`, auth.From(r.Context()).ID, hashKey(md5Hex(password))); err != nil {
		return err
	}
	return s.reply(w, r, password)
}

func (s *service) handleMail(w http.ResponseWriter, r *http.Request) error {
	c, err := settings.Get(r.Context(), s.db, mailKey, mailConfig{Port: 587})
	if err != nil {
		return err
	}
	return httpx.JSON(w, Mail{c.Host, c.Port, c.Username, c.From, c.Password != ""})
}

func (s *service) handleSetMail(w http.ResponseWriter, r *http.Request) error {
	var in MailInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	old, err := settings.Get(ctx, s.db, mailKey, mailConfig{})
	if err != nil {
		return err
	}
	c := mailConfig{Host: strings.TrimSpace(in.Host), Port: in.Port, Username: strings.TrimSpace(in.Username), From: strings.TrimSpace(in.From)}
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
		if c.From, err = address(c.From); err != nil {
			return err
		}
	}
	if err := settings.Set(ctx, s.db, mailKey, c); err != nil {
		return err
	}
	return s.handleMail(w, r)
}

// message builds a mail with one attachment.
func message(from, to, name string, file []byte) ([]byte, error) {
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@videoplus>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%s\r\n\r\n",
		from, to, mime.QEncoding.Encode("utf-8", stem(name)), time.Now().Format(time.RFC1123Z), rand.Text(), m.Boundary())
	text, err := m.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain; charset=utf-8"}})
	if err != nil {
		return nil, err
	}
	io.WriteString(text, "Sent from Video Plus.\r\n")
	kind := fileContent[strings.ToLower(path.Ext(name))]
	part, err := m.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {mime.FormatMediaType(kind, map[string]string{"name": name})},
		"Content-Disposition":       {mime.FormatMediaType("attachment", map[string]string{"filename": name})},
		"Content-Transfer-Encoding": {"base64"},
	})
	if err != nil {
		return nil, err
	}
	encoded := base64.StdEncoding.EncodeToString(file)
	for len(encoded) > 0 {
		n := min(76, len(encoded))
		io.WriteString(part, encoded[:n]+"\r\n")
		encoded = encoded[n:]
	}
	if err := m.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// deliver sends over TLS: from the start on port 465, else with STARTTLS. The
// library refuses to send a password without it, except to this computer.
func deliver(ctx context.Context, c mailConfig, to string, body []byte) error {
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

func (s *service) handleSend(w http.ResponseWriter, r *http.Request) error {
	b, err := s.load(r)
	if err != nil {
		return err
	}
	ctx, u := r.Context(), auth.From(r.Context())
	if u.Role == auth.RoleGuest {
		return httpx.Forbidden("Guests cannot send books by email.")
	}
	if b.format != "epub" && b.format != "pdf" && b.format != "comic" {
		return httpx.BadRequest("Audiobooks cannot be sent by email.")
	}
	d, err := s.devices(ctx, u.ID)
	if err != nil {
		return err
	}
	if d.Email == "" {
		return httpx.BadRequest("Add your e-reader's email address under Books, then E-readers.")
	}
	c, err := settings.Get(ctx, s.db, mailKey, mailConfig{})
	if err != nil {
		return err
	}
	if c.Host == "" {
		return httpx.BadRequest("An admin needs to set up a mail server in Settings first.")
	}
	f := b.files[0]
	if f.Size > maxAttachment {
		return httpx.BadRequest("This book is larger than the 50 MB that email allows. Download it instead.")
	}
	body, _, err := s.nodes.Open(ctx, *f.Location)
	if err != nil {
		return httpx.Unavailable("%s", unreadable)
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, maxAttachment))
	if err != nil {
		return httpx.Unavailable("%s", unreadable)
	}
	msg, err := message(c.From, d.Email, f.Name, raw)
	if err != nil {
		return err
	}
	if err := deliver(ctx, c, d.Email, msg); err != nil {
		s.log.Warn("could not send a book", "error", err)
		return httpx.Unavailable("The mail server did not accept it. An admin can check the mail settings.")
	}
	return httpx.NoContent(w)
}
