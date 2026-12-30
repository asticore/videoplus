// Package jobs runs background work from a queue that survives restarts.
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/events"
)

// Job is one queued, running or finished piece of work.
type Job struct {
	ID         int64           `json:"id"`
	Kind       string          `json:"kind"`
	Payload    json.RawMessage `json:"payload"`
	Status     string          `json:"status"`
	Attempts   int             `json:"attempts"`
	Progress   float64         `json:"progress"`
	Message    string          `json:"message"`
	Error      string          `json:"error"`
	CreatedAt  int64           `json:"createdAt"`
	FinishedAt *int64          `json:"finishedAt"`
}

// Report updates a running job's progress, from 0 to 1.
type Report func(progress float64, message string)

// Handler does the work for one kind of job.
type Handler struct {
	// MaxAttempts of 0 or 1 means a failure is final.
	MaxAttempts int
	Run         func(ctx context.Context, payload json.RawMessage, report Report) error
}

const keepFinished = 200

// Queue runs jobs with a fixed number of workers.
type Queue struct {
	held     atomic.Value // JSON list of job kinds not to start
	db       *sql.DB
	log      *slog.Logger
	hub      *events.Hub
	handlers map[string]Handler
	wake     chan struct{}
	claimMu  sync.Mutex
}

func New(conn *sql.DB, log *slog.Logger, hub *events.Hub) *Queue {
	return &Queue{db: conn, log: log, hub: hub, handlers: map[string]Handler{}, wake: make(chan struct{}, 1)}
}

// Handle registers a handler. Call it before Run.
func (q *Queue) Handle(kind string, h Handler) {
	if _, dup := q.handlers[kind]; dup {
		panic("jobs: duplicate handler for " + kind)
	}
	q.handlers[kind] = h
}

// Add queues a job. When dedupe is not empty and an identical job is already
// waiting, nothing is added.
func (q *Queue) Add(ctx context.Context, kind, dedupe string, payload any) error {
	if _, ok := q.handlers[kind]; !ok {
		return fmt.Errorf("jobs: no handler for %q", kind)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	now := db.Now()
	_, err = q.db.ExecContext(ctx, `INSERT INTO jobs (kind, dedupe_key, payload, status, run_at, created_at)
		VALUES (?, ?, ?, 'queued', ?, ?) ON CONFLICT DO NOTHING`, kind, dedupe, string(raw), now, now)
	if err != nil {
		return err
	}
	q.signal()
	return nil
}

// Recent lists the newest jobs first.
func (q *Queue) Recent(ctx context.Context, limit int) ([]Job, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT id, kind, payload, status, attempts, progress, message, error, created_at, finished_at
		FROM jobs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		var payload string
		if err := rows.Scan(&j.ID, &j.Kind, &payload, &j.Status, &j.Attempts, &j.Progress, &j.Message, &j.Error, &j.CreatedAt, &j.FinishedAt); err != nil {
			return nil, err
		}
		j.Payload = json.RawMessage(payload)
		out = append(out, j)
	}
	return out, rows.Err()
}

// Run processes jobs until ctx ends, then waits for running jobs to stop.
func (q *Queue) Run(ctx context.Context, workers int) error {
	// Work that was cut off by a restart starts again.
	if _, err := q.db.ExecContext(ctx, `UPDATE OR IGNORE jobs SET status = 'queued', progress = 0 WHERE status = 'running'`); err != nil {
		return err
	}
	if _, err := q.db.ExecContext(ctx, `DELETE FROM jobs WHERE status = 'running'`); err != nil {
		return err
	}
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() { q.work(ctx) })
	}
	wg.Wait()
	return nil
}

// ErrPaused puts a job back without counting the attempt.
var ErrPaused = errors.New("paused")

// Hold leaves queued jobs of these kinds waiting. No kinds releases them all.
func (q *Queue) Hold(kinds ...string) {
	list, _ := json.Marshal(append([]string{}, kinds...))
	q.held.Store(string(list))
	q.signal()
}

func (q *Queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *Queue) work(ctx context.Context) {
	for ctx.Err() == nil {
		j, err := q.claim(ctx)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
				q.log.Error("could not read the job queue", "error", err)
			}
			select {
			case <-ctx.Done():
			case <-q.wake:
			case <-time.After(15 * time.Second):
			}
			continue
		}
		q.signal() // more work may be waiting for another worker
		q.run(ctx, j)
	}
}

func (q *Queue) claim(ctx context.Context) (Job, error) {
	q.claimMu.Lock()
	defer q.claimMu.Unlock()
	var j Job
	var payload string
	// Two jobs with the same dedupe key never run at the same time.
	held, _ := q.held.Load().(string)
	if held == "" {
		held = "[]"
	}
	err := q.db.QueryRowContext(ctx, `UPDATE jobs SET status = 'running', attempts = attempts + 1
		WHERE id = (SELECT id FROM jobs j WHERE status = 'queued' AND run_at <= ? AND kind NOT IN (SELECT value FROM json_each(?))
			AND (dedupe_key = '' OR NOT EXISTS (SELECT 1 FROM jobs r WHERE r.status = 'running' AND r.kind = j.kind AND r.dedupe_key = j.dedupe_key))
			ORDER BY run_at, id LIMIT 1)
		RETURNING id, kind, payload, attempts, created_at`, db.Now(), held).Scan(&j.ID, &j.Kind, &payload, &j.Attempts, &j.CreatedAt)
	j.Payload, j.Status = json.RawMessage(payload), "running"
	return j, err
}

func (q *Queue) run(ctx context.Context, j Job) {
	h, ok := q.handlers[j.Kind]
	err := fmt.Errorf("no handler for %q", j.Kind)
	if ok {
		err = q.call(ctx, h, &j)
	}
	// The result must be saved even when the server is shutting down.
	save := context.WithoutCancel(ctx)
	if ctx.Err() != nil {
		if _, e := q.db.ExecContext(save, `UPDATE OR IGNORE jobs SET status = 'queued', attempts = attempts - 1, progress = 0 WHERE id = ?`, j.ID); e != nil {
			q.log.Error("could not requeue job", "job", j.ID, "error", e)
		}
		return
	}
	var dbErr error
	switch {
	case err == nil:
		j.Status, j.Progress = "done", 1
		_, dbErr = q.db.ExecContext(save, `UPDATE jobs SET status = 'done', progress = 1, error = '', message = ?, finished_at = ? WHERE id = ?`, j.Message, db.Now(), j.ID)
	case errors.Is(err, ErrPaused):
		j.Status = "queued"
		_, dbErr = q.db.ExecContext(save, `UPDATE OR IGNORE jobs SET status = 'queued', attempts = attempts - 1, progress = 0 WHERE id = ?`, j.ID)
		if dbErr == nil { // the same job was asked for again meanwhile
			_, dbErr = q.db.ExecContext(save, `DELETE FROM jobs WHERE id = ? AND status = 'running'`, j.ID)
		}
	case j.Attempts < h.MaxAttempts:
		j.Status, j.Error = "queued", err.Error()
		delay := time.Minute << min(j.Attempts-1, 10)
		// OR REPLACE is wrong here: an identical newer job makes this retry pointless.
		_, dbErr = q.db.ExecContext(save, `UPDATE OR IGNORE jobs SET status = 'queued', error = ?, run_at = ? WHERE id = ?`, j.Error, db.Now()+delay.Milliseconds(), j.ID)
		if dbErr == nil {
			_, dbErr = q.db.ExecContext(save, `DELETE FROM jobs WHERE id = ? AND status = 'running'`, j.ID)
		}
	default:
		j.Status, j.Error = "failed", err.Error()
		q.log.Warn("job failed", "kind", j.Kind, "job", j.ID, "error", err)
		_, dbErr = q.db.ExecContext(save, `UPDATE jobs SET status = 'failed', error = ?, finished_at = ? WHERE id = ?`, j.Error, db.Now(), j.ID)
	}
	if dbErr != nil {
		q.log.Error("could not save job result", "job", j.ID, "error", dbErr)
	}
	q.hub.Publish(events.Event{Type: "job.updated", Data: j})
	if _, err := q.db.ExecContext(save, `DELETE FROM jobs WHERE status IN ('done','failed') AND id <= (
		SELECT id FROM jobs WHERE status IN ('done','failed') ORDER BY id DESC LIMIT 1 OFFSET ?)`, keepFinished); err != nil {
		q.log.Error("could not tidy the job list", "error", err)
	}
	q.signal() // a job with the same dedupe key may now start
}

func (q *Queue) call(ctx context.Context, h Handler, j *Job) (err error) {
	defer func() {
		if p := recover(); p != nil {
			q.log.Error("job crashed", "kind", j.Kind, "panic", p, "stack", string(debug.Stack()))
			err = fmt.Errorf("crashed: %v", p)
		}
	}()
	var last time.Time
	return h.Run(ctx, j.Payload, func(p float64, msg string) {
		j.Progress, j.Message = p, msg
		if time.Since(last) < 500*time.Millisecond {
			return
		}
		last = time.Now()
		if _, err := q.db.ExecContext(ctx, `UPDATE jobs SET progress = ?, message = ? WHERE id = ?`, p, msg, j.ID); err != nil && ctx.Err() == nil {
			q.log.Error("could not save job progress", "job", j.ID, "error", err)
		}
		q.hub.Publish(events.Event{Type: "job.updated", Data: *j})
	})
}
