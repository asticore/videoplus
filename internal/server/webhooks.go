package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
)

// Webhook is an address that is told about events.
type Webhook struct {
	ID        int64    `json:"id"`
	URL       string   `json:"url"`
	Events    []string `json:"events"` // empty means all
	CreatedAt int64    `json:"createdAt"`
	// Secret signs each delivery. It is only shown when the webhook is created.
	Secret string `json:"secret,omitempty"`
}

type WebhookInput struct {
	URL    string   `json:"url"`
	Events []string `json:"events"`
}

type delivery struct {
	Webhook int64           `json:"webhook"`
	Body    json.RawMessage `json:"body"`
}

func (s *Server) webhookRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/webhooks", Access: httpx.Admin, Summary: "Webhooks", Resp: []Webhook{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			hooks, err := s.webhooks(r.Context())
			if err != nil {
				return err
			}
			return httpx.JSON(w, hooks)
		}},
		{Method: "POST", Path: "/api/webhooks", Access: httpx.Admin, Summary: "Add a webhook. Deliveries carry X-VideoPlus-Signature, the hex HMAC-SHA256 of the body", Req: WebhookInput{}, Resp: Webhook{}, Handle: s.handleCreateWebhook},
		{Method: "DELETE", Path: "/api/webhooks/{id}", Access: httpx.Admin, Summary: "Remove a webhook", Handle: func(w http.ResponseWriter, r *http.Request) error {
			id, err := httpx.ID(r, "id")
			if err != nil {
				return err
			}
			if _, err := s.db.ExecContext(r.Context(), `DELETE FROM webhooks WHERE id = ?`, id); err != nil {
				return err
			}
			return httpx.NoContent(w)
		}},
	}
}

func (s *Server) webhooks(ctx context.Context) ([]Webhook, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, url, events, created_at FROM webhooks ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Webhook{}
	for rows.Next() {
		var h Webhook
		var raw string
		if err := rows.Scan(&h.ID, &h.URL, &raw, &h.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &h.Events); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request) error {
	var in WebhookInput
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	if u, err := url.Parse(in.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return httpx.BadRequest("Enter a full web address.")
	}
	if in.Events == nil {
		in.Events = []string{}
	}
	raw, err := json.Marshal(in.Events)
	if err != nil {
		return err
	}
	key := make([]byte, 24)
	rand.Read(key)
	h := Webhook{URL: in.URL, Events: in.Events, CreatedAt: db.Now(), Secret: hex.EncodeToString(key)}
	if err := s.db.QueryRowContext(r.Context(), `INSERT INTO webhooks (url, secret, events, created_at) VALUES (?, ?, ?, ?) RETURNING id`,
		h.URL, h.Secret, string(raw), h.CreatedAt).Scan(&h.ID); err != nil {
		return err
	}
	return httpx.Created(w, h)
}

// watchWebhooks turns events into deliveries. Progress updates are left out.
func (s *Server) watchWebhooks(ctx context.Context) {
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-ch:
			if e.Type == "job.updated" || e.Audience == events.Private {
				continue
			}
			if err := s.queueWebhooks(ctx, e.Type, e.Data); err != nil && ctx.Err() == nil {
				s.log.Error("could not queue webhooks", "error", err)
			}
		}
	}
}

func (s *Server) queueWebhooks(ctx context.Context, kind string, data any) error {
	hooks, err := s.webhooks(ctx)
	if err != nil || len(hooks) == 0 {
		return err
	}
	body, err := json.Marshal(map[string]any{"type": kind, "data": data, "at": db.Now()})
	if err != nil {
		return err
	}
	for _, h := range hooks {
		if len(h.Events) > 0 && !slices.Contains(h.Events, kind) {
			continue
		}
		if err := s.jobs.Add(ctx, "core.webhook", "", delivery{h.ID, body}); err != nil {
			return err
		}
	}
	return nil
}

var webhookClient = &http.Client{Timeout: 15 * time.Second}

func (s *Server) deliverWebhook(ctx context.Context, raw json.RawMessage, _ jobs.Report) error {
	var d delivery
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	var to, secret string
	err := s.db.QueryRowContext(ctx, `SELECT url, secret FROM webhooks WHERE id = ?`, d.Webhook).Scan(&to, &secret)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", to, bytes.NewReader(d.Body))
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(d.Body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-VideoPlus-Signature", hex.EncodeToString(mac.Sum(nil)))
	res, err := webhookClient.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("the address answered %s", res.Status)
	}
	return nil
}
