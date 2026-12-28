package photos

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/jobs"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/photos/ai"
	"github.com/asticore/videoplus/internal/settings"
)

// AISettings is the choice an admin makes. AI is off until then.
type AISettings struct {
	On  bool   `json:"on"`
	GPU bool   `json:"gpu"`
	URL string `json:"url"` // of another computer that does the work, or ""
	Key string `json:"key"` // for that computer; never sent back
}

// AIState is what the settings page shows.
type AIState struct {
	AISettings
	HasKey    bool     `json:"hasKey"`
	Supported bool     `json:"supported"` // on this computer
	FoundGPU  bool     `json:"foundGpu"`
	Installed bool     `json:"installed"`
	Size      int64    `json:"size"` // of the download, in bytes
	Installs  float64  `json:"installs"`
	Error     string   `json:"error"`
	Waiting   int      `json:"waiting"` // photos it has not looked at
	Progress  Progress `json:"progress"`
}

const aiKey = "photos.ai"

// brain talks to the process that runs the AI models, and starts it when there
// is work.
type brain struct {
	s      *service
	dir    string
	client *http.Client

	mu       sync.Mutex // guards the process
	cmd      *exec.Cmd
	stdin    io.Closer
	url, key string
	gpu      bool
	users    int
	idle     *time.Timer

	stateMu  sync.Mutex
	problem  string
	installs float64
}

func newBrain(s *service) *brain {
	return &brain{s: s, dir: filepath.Join(s.data, "ai"), client: &http.Client{Timeout: 2 * time.Minute}}
}

func (b *brain) settings(ctx context.Context) (AISettings, error) {
	return settings.Get(ctx, b.s.db, aiKey, AISettings{GPU: ai.HasGPU()})
}

// ready reports whether AI is on and can be used right now.
func (b *brain) ready(ctx context.Context) (bool, error) {
	c, err := b.settings(ctx)
	return c.On && (c.URL != "" || ai.Supported() && ai.Installed(b.dir, c.GPU)), err
}

func (b *brain) say(err error) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	b.problem = ""
	if err != nil {
		b.problem = err.Error()
	}
}

func (s *service) handleAI(w http.ResponseWriter, r *http.Request) error {
	c, err := s.ai.settings(r.Context())
	if err != nil {
		return err
	}
	st := AIState{AISettings: c, HasKey: c.Key != "", Supported: ai.Supported(), FoundGPU: ai.HasGPU(), Installed: ai.Installed(s.ai.dir, c.GPU), Size: ai.Size(c.GPU)}
	st.Key = ""
	if err := s.db.QueryRowContext(r.Context(), `SELECT count(*) FROM photos_items p JOIN items i ON i.id = p.item_id WHERE p.state = 1 AND p.ai < ? AND i.available = 1`, ai.Version).Scan(&st.Waiting); err != nil {
		return err
	}
	s.ai.stateMu.Lock()
	st.Error, st.Installs = s.ai.problem, s.ai.installs
	s.ai.stateMu.Unlock()
	s.mu.Lock()
	st.Progress = s.progress
	s.mu.Unlock()
	return httpx.JSON(w, st)
}

func (s *service) handleSetAI(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in AISettings
	if err := httpx.Body(w, r, &in); err != nil {
		return err
	}
	old, err := s.ai.settings(ctx)
	if err != nil {
		return err
	}
	in.URL = strings.TrimRight(strings.TrimSpace(in.URL), "/")
	if in.URL != "" {
		if in.Key == "" && in.URL == old.URL {
			in.Key = old.Key
		}
		if !strings.Contains(in.URL, "://") {
			in.URL = "http://" + in.URL
		}
		u, err := url.Parse(in.URL)
		if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return httpx.BadRequest("Write the address of the other computer, such as http://desktop:8097.")
		}
		if in.On {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := s.ai.check(ctx, in.URL, in.Key); err != nil {
				return httpx.BadRequest("The other computer did not accept that: %v", err)
			}
		}
	} else if in.On && !ai.Supported() {
		return httpx.BadRequest("AI does not run on this kind of computer. Run it on another one and enter its address here.")
	}
	if err := settings.Set(ctx, s.db, aiKey, in); err != nil {
		return err
	}
	s.ai.say(nil)
	s.ai.stop()
	if in.On && in.URL == "" && !ai.Installed(s.ai.dir, in.GPU) {
		if err := s.jobs.Add(ctx, "photos.ai", "install", struct{}{}); err != nil {
			return err
		}
	} else if in.On {
		s.poke()
	}
	return s.handleAI(w, r)
}

// handleForgetAI removes everything that AI made: the models, the people, the
// tags and the text. The photos and their dates, places and albums stay.
func (s *service) handleForgetAI(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	c, err := s.ai.settings(ctx)
	if err != nil {
		return err
	}
	c.On = false
	if err := settings.Set(ctx, s.db, aiKey, c); err != nil {
		return err
	}
	s.ai.stop()
	if err := db.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM photos_faces`, `DELETE FROM photos_people`, `DELETE FROM photos_tags`, `DELETE FROM photos_vectors`, `UPDATE photos_items SET ai = 0, words = '' WHERE ai > 0`} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := errors.Join(os.RemoveAll(s.ai.dir), os.RemoveAll(filepath.Join(s.cache, "large", "faces"))); err != nil {
		return err
	}
	s.changed()
	return s.handleAI(w, r)
}

func (b *brain) runInstall(ctx context.Context, _ json.RawMessage, report jobs.Report) error {
	c, err := b.settings(ctx)
	if err != nil || !c.On || c.URL != "" {
		return err
	}
	set := func(p float64) {
		b.stateMu.Lock()
		b.installs = p
		b.stateMu.Unlock()
	}
	defer set(0)
	err = ai.Install(ctx, b.dir, c.GPU, func(done, total int64) {
		p := float64(done) / float64(total)
		set(p)
		report(p, "Downloading the AI models")
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	b.say(err)
	if err == nil {
		b.s.poke()
	}
	return err
}

func (b *brain) check(ctx context.Context, address, key string) error {
	var h ai.Health
	if err := b.ask(ctx, address, key, http.MethodGet, "/health", nil, &h); err != nil {
		return err
	}
	if h.Version != ai.Version {
		return errors.New("it has another version of Video Plus")
	}
	return nil
}

// refused is an answer, so the process itself is fine.
type refused struct{ text string }

func (r refused) Error() string { return r.text }

func (b *brain) ask(ctx context.Context, address, key, method, p string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, address+p, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := b.client.Do(req)
	if err != nil {
		if u := (*url.Error)(nil); errors.As(err, &u) {
			err = u.Err
		}
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		return errors.New("the key is wrong")
	}
	if res.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		if res.StatusCode == http.StatusUnprocessableEntity {
			return refused{strings.TrimSpace(string(text))}
		}
		return fmt.Errorf("it answered %s", res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 10<<20)).Decode(out)
}

// use starts the process if needed and keeps it running until done is called.
func (b *brain) use(ctx context.Context) (address, key string, done func(), err error) {
	c, err := b.settings(ctx)
	if err != nil {
		return "", "", nil, err
	}
	if !c.On {
		return "", "", nil, errors.New("AI is off")
	}
	if c.URL != "" {
		return c.URL, c.Key, func() {}, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cmd != nil && b.cmd.ProcessState == nil && b.gpu == c.GPU {
		if err := b.check(ctx, b.url, b.key); err != nil {
			if ctx.Err() != nil {
				return "", "", nil, ctx.Err()
			}
			b.end()
		}
	}
	if b.cmd == nil || b.gpu != c.GPU {
		b.end()
		if err := b.start(c.GPU); err != nil {
			return "", "", nil, err
		}
	}
	b.users++
	cmd := b.cmd
	return b.url, b.key, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.cmd != cmd {
			return
		}
		b.users--
		if b.idle != nil {
			b.idle.Stop()
		}
		b.idle = time.AfterFunc(2*time.Minute, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.cmd == cmd && b.users == 0 {
				b.end()
			}
		})
	}, nil
}

func (b *brain) start(gpu bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	b.key = rand.Text()
	cmd := exec.Command(exe, ai.Command, "--child", "--addr", "127.0.0.1:0", "--dir", b.dir, fmt.Sprintf("--gpu=%v", gpu))
	cmd.Env = append(os.Environ(), ai.KeyVariable+"="+b.key)
	var problems tailBuffer
	cmd.Stderr = &problems
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	line := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(out).ReadString('\n')
		line <- strings.TrimSpace(s)
	}()
	var address string
	select {
	case address = <-line:
	case <-time.After(2 * time.Minute):
	}
	if address == "" {
		in.Close()
		cmd.Process.Kill()
		cmd.Wait()
		return fmt.Errorf("the AI process did not start: %s", problems.String())
	}
	b.cmd, b.stdin, b.gpu, b.url, b.users = cmd, in, gpu, "http://"+address, 0
	return nil
}

// tailBuffer keeps the last part of what a process says.
type tailBuffer struct {
	mu  sync.Mutex
	raw []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.raw = append(t.raw, p...)
	t.raw = t.raw[max(0, len(t.raw)-2000):]
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.raw))
}

func (b *brain) end() {
	if b.cmd == nil {
		return
	}
	b.stdin.Close()
	b.cmd.Process.Kill() // it only reads the models, so there is nothing to lose
	b.cmd.Wait()
	b.cmd = nil
}

func (b *brain) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.end()
}

// text returns the vector of a text, to compare with those of photos.
func (b *brain) text(ctx context.Context, text string) ([]byte, error) {
	address, key, done, err := b.use(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	var res ai.Result
	err = b.ask(ctx, address, key, http.MethodPost, "/text", []byte(text), &res)
	return res.Vector, err
}

// work looks at photos that AI has not seen. It stops early when new photos
// arrive, so those show up in the timeline first.
func (b *brain) work(ctx context.Context) error {
	ready, err := b.ready(ctx)
	if err != nil || !ready {
		return err
	}
	todo := fmt.Sprintf(` FROM photos_items p JOIN items i ON i.id = p.item_id WHERE p.state = 1 AND p.ai < %d AND i.available = 1`, ai.Version)
	count := func() (n int, err error) {
		return n, b.s.db.QueryRowContext(ctx, `SELECT count(*)`+todo).Scan(&n)
	}
	total, err := count()
	if err != nil || total == 0 {
		return err
	}
	address, key, done, err := b.use(ctx)
	if err != nil {
		b.say(err)
		return err
	}
	defer done()
	b.say(nil)
	owners := map[int64]bool{}
	seen, last := 0, time.Time{}

	for before := int64(1 << 62); ; {
		ids, err := queryIDs(ctx, b.s.db, `SELECT p.item_id`+todo+` AND p.item_id < ? ORDER BY p.item_id DESC LIMIT 100`, before)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			before = id
			if time.Since(last) > 2*time.Second {
				last = time.Now()
				b.s.report(Progress{"ai", seen, max(total, seen)})
			}
			owner, err := b.look(ctx, address, key, id)
			if r := (refused{}); errors.As(err, &r) { // this one picture is the problem
				b.s.log.Info("AI could not look at a photo", "item", id, "error", err)
				_, err = b.s.db.ExecContext(ctx, `UPDATE photos_items SET ai = ? WHERE item_id = ?`, ai.Version, id)
			} else if offline(err) {

				err = nil
			}
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if again, _ := b.settings(ctx); !again.On { // someone just switched it off
					return nil
				}
				b.say(fmt.Errorf("AI stopped: %w. It tries again when there are new photos, or within an hour", err))
				return err
			}
			owners[owner] = true
			seen++
		}
		if len(b.s.wake) > 0 {
			break
		}
	}
	for owner := range owners {
		if owner >= 0 {
			if err := b.s.group(ctx, owner); err != nil {
				return err
			}
		}
	}
	b.s.changed()
	return nil
}

// look sends one photo to the AI process and keeps the result. owner is -1 when
// it has no faces.
func (b *brain) look(ctx context.Context, address, key string, id int64) (owner int64, err error) {
	var loc nodes.Location
	var video bool
	var duration int64
	owner = -1
	var space int64
	if err := b.s.db.QueryRowContext(ctx, `SELECT f.node_id, f.root, f.rel, p.video, p.duration_ms, coalesce(l.owner_id, 0)`+from+`WHERE p.item_id = ?`, id).Scan(&loc.Node, &loc.Root, &loc.Rel, &video, &duration, &space); err != nil {
		return owner, ignoreMissing(err)
	}
	img, err := b.s.decode(ctx, loc, video, duration, boxesFor["ai"])
	if err != nil {
		if offline(err) || ctx.Err() != nil {
			return owner, err
		}
		return owner, refused{err.Error()}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 90}); err != nil {
		return owner, err
	}
	var res ai.Result
	if err := b.ask(ctx, address, key, http.MethodPost, "/analyze", raw.Bytes(), &res); err != nil {
		return owner, err
	}
	if len(res.Faces) > 0 {
		owner = space
	}
	return owner, db.Tx(ctx, b.s.db, func(tx *sql.Tx) error {
		run := func(q string, args ...any) error { _, err := tx.ExecContext(ctx, q, args...); return err }
		out, err := tx.ExecContext(ctx, `UPDATE photos_items SET ai = ?, words = ? WHERE item_id = ?`, ai.Version, res.Words, id)
		if err != nil {
			return err
		}
		if n, err := out.RowsAffected(); err != nil || n == 0 {
			return err // deleted meanwhile
		}
		if err := errors.Join(run(`DELETE FROM photos_tags WHERE item_id = ?`, id), run(`DELETE FROM photos_faces WHERE item_id = ?`, id),
			run(`INSERT OR REPLACE INTO photos_vectors (item_id, vec) VALUES (?, ?)`, id, res.Vector)); err != nil {
			return err
		}
		for _, t := range res.Tags {
			if err := run(`INSERT OR REPLACE INTO photos_tags (item_id, tag, score) VALUES (?, ?, ?)`, id, t.Name, t.Score); err != nil {
				return err
			}
		}
		for _, f := range res.Faces {
			if err := run(`INSERT INTO photos_faces (item_id, owner_id, x, y, w, h, score, vec) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, space, f.X, f.Y, f.W, f.H, f.Score, f.Vector); err != nil {
				return err
			}
		}
		return nil
	})
}

// Tagged is something that AI saw, and how often.
type Tagged struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
	Cover int64  `json:"cover"`
}

func (s *service) handleTags(w http.ResponseWriter, r *http.Request) error {
	where, args, err := s.where(r.Context(), auth.From(r.Context()), Filter{})
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT t.tag, count(*), max(p.item_id)`+from+`JOIN photos_tags t ON t.item_id = p.item_id WHERE `+where+` GROUP BY t.tag ORDER BY count(*) DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []Tagged{}
	for rows.Next() {
		var t Tagged
		if err := rows.Scan(&t.Tag, &t.Count, &t.Cover); err != nil {
			return err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}
