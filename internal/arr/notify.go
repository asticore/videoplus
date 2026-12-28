package arr

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/arr/fetch"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
)

// Notice is something worth telling a person.
type Notice struct {
	Event  string `json:"event"` // see noticeEvents
	Title  string `json:"title"`
	Text   string `json:"text"`
	Poster string `json:"poster"`
	// Private notices are dropped: they would name a title to every admin.
	Private bool `json:"-"`
}

// noticeEvents are the things a notifier can be told about.
var noticeEvents = []string{"grabbed", "imported", "failed", "attention", "health", "requested", "answered", "deleted"}

// Notifier sends notices to one place.
type Notifier struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"` // discord, telegram, email, ntfy, pushover, slack or webhook
	Enabled bool     `json:"enabled"`
	Events  []string `json:"events"`
	URL     string   `json:"url" secret:"1"`   // discord, slack, webhook, or the ntfy server
	Token   string   `json:"token" secret:"1"` // telegram, pushover, ntfy
	Target  string   `json:"target"`           // chat, user key, topic or email address
	// Email only.
	Host     string `json:"host"` // smtp.example.com:587
	From     string `json:"from"`
	Username string `json:"username"`
	Password string `json:"password" secret:"1"`
}

var notifiers = document[Notifier]{kind: "notifier", id: func(n *Notifier) *int64 { return &n.ID }, check: func(_ context.Context, _ *Service, n *Notifier) error {
	n.Name, n.URL, n.Target = strings.TrimSpace(n.Name), strings.TrimSpace(n.URL), strings.TrimSpace(n.Target)
	if n.Name == "" {
		n.Name = n.Kind
	}
	need := map[string]string{}
	switch n.Kind {
	case "discord", "slack", "webhook":
		need["the web address"] = n.URL
	case "telegram":
		need["the bot token"], need["the chat id"] = n.Token, n.Target
	case "pushover":
		need["the application token"], need["the user key"] = n.Token, n.Target
	case "ntfy":
		if n.URL == "" {
			n.URL = "https://ntfy.sh"
		}
		need["the topic"] = n.Target
	case "email":
		need["the mail server"], need["who it is from"], need["who it goes to"] = n.Host, n.From, n.Target
		for _, a := range []string{n.From, n.Target} {
			if _, err := mail.ParseAddressList(a); a != "" && err != nil {
				return httpx.BadRequest("%q is not an email address.", a)
			}
		}
	default:
		return httpx.BadRequest("Choose where to send it.")
	}
	for what, v := range need {
		if v == "" {
			return httpx.BadRequest("Fill in %s.", what)
		}
	}
	if n.URL != "" && n.URL != secretMask {
		if _, err := fetch.Base(n.URL); err != nil {
			return httpx.BadRequest("%s", sentence(err))
		}
	}
	n.Events = slices.DeleteFunc(n.Events, func(e string) bool { return !slices.Contains(noticeEvents, e) })
	if len(n.Events) == 0 {
		return httpx.BadRequest("Choose at least one thing to be told about.")
	}
	return nil
}}

// tell sends a notice to every notifier that wants it, in the background.
func (s *Service) tell(n Notice) {
	if n.Private {
		return
	}
	s.hub.Publish(events.Event{Type: "arr.notice", Data: n, Audience: events.Admins})
	s.mu.Lock()
	life := s.life
	s.mu.Unlock()
	if life == nil || life.Err() != nil {
		return
	}
	s.notices.Go(func() {
		ctx, cancel := context.WithTimeout(life, time.Minute)
		defer cancel()
		all, err := notifiers.list(ctx, s.db)
		if err != nil {
			return // the server is stopping
		}
		for _, x := range all {
			if !x.Enabled || !slices.Contains(x.Events, n.Event) {
				continue
			}
			if err := s.send(ctx, x, n); err != nil && life.Err() == nil {
				s.log.Warn("could not send a notification", "to", x.Name, "error", err)
			}
		}
	})
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func (s *Service) send(ctx context.Context, x Notifier, n Notice) error {
	post := func(addr string, body any, header ...string) error {
		return fetch.JSON(ctx, s.http, "POST", addr, body, nil, header...)
	}
	switch x.Kind {
	case "discord":
		embed := map[string]any{"title": clip(n.Title, 250), "description": clip(n.Text, 2000), "color": map[string]int{"failed": 0xd64545, "attention": 0xe0a030, "health": 0xe0a030}[n.Event]}
		if strings.HasPrefix(n.Poster, "https://") {
			embed["thumbnail"] = map[string]string{"url": n.Poster}
		}
		return post(x.URL, map[string]any{"username": "Video Plus", "embeds": []any{embed}, "allowed_mentions": map[string]any{"parse": []string{}}})
	case "slack":
		esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
		return post(x.URL, map[string]string{"text": "*" + esc(n.Title) + "*\n" + esc(n.Text)})
	case "webhook":
		return post(x.URL, n)
	case "telegram":
		base := s.telegramAPI
		return post(base+"/bot"+url.PathEscape(x.Token)+"/sendMessage", map[string]any{"chat_id": x.Target, "text": clip(n.Title+"\n"+n.Text, 4000)})
	case "pushover":
		return post(s.pushoverAPI+"/1/messages.json", map[string]string{"token": x.Token, "user": x.Target, "title": clip(n.Title, 250), "message": clip(n.Text+" ", 1000)})
	case "ntfy":
		var h []string
		if x.Token != "" {
			h = []string{"Authorization", "Bearer " + x.Token}
		}
		return post(x.URL, map[string]any{"topic": x.Target, "title": n.Title, "message": n.Text}, h...)
	case "email":
		return email(ctx, x, n)
	}
	return errors.New("this kind of notification is not known")
}

func email(ctx context.Context, x Notifier, n Notice) error {
	host, port, err := net.SplitHostPort(x.Host)
	if err != nil {
		host, port = x.Host, "587"
	}
	from, err := mail.ParseAddress(x.From)
	if err != nil {
		return err
	}
	to, err := mail.ParseAddressList(x.Target)
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return errors.New("the mail server can't be reached")
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(45 * time.Second)); err != nil {
		return err
	}
	secure := &tls.Config{ServerName: host}
	if port == "465" {
		conn = tls.Client(conn, secure)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer c.Close()
	if ok, _ := c.Extension("STARTTLS"); ok && port != "465" {
		if err := c.StartTLS(secure); err != nil {
			return err
		}
	}
	if x.Username != "" { // refuses to send a password without TLS, except to this computer
		if err := c.Auth(smtp.PlainAuth("", x.Username, x.Password, host)); err != nil {
			return fmt.Errorf("the mail server refused the sign-in: %w", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	var names []string
	for _, a := range to {
		if err := c.Rcpt(a.Address); err != nil {
			return err
		}
		names = append(names, a.String())
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	line := strings.NewReplacer("\r", " ", "\n", " ")
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s\r\n",
		from.String(), strings.Join(names, ", "), mime.QEncoding.Encode("utf-8", line.Replace(n.Title)), time.Now().Format(time.RFC1123Z), strconv.FormatInt(time.Now().UnixNano(), 36), host, strings.ReplaceAll(n.Text, "\n", "\r\n"))
	if _, err := w.Write(b.Bytes()); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
