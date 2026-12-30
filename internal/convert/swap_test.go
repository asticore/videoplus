package convert

import (
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/server"
)

// testService has a database but no running queue.
func testService(t *testing.T) *service {
	t.Helper()
	s := &service{running: map[int64]*running{}, wake: make(chan struct{}, 1)}
	peek := module.Module{ID: "peek", Name: "Test", Default: true, Init: func(d module.Deps) (module.Parts, error) {
		s.Deps = d
		return module.Parts{Kinds: []library.Kind{{ID: "movies", Name: "Movies"}}}, nil
	}}
	srv, err := server.New(t.Context(), config.Config{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)), []module.Module{Module, peek})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return s
}

func ffmpeg(t *testing.T, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	if out, err := exec.Command("ffmpeg", append([]string{"-loglevel", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// The power can fail between any two steps. Whatever was done by then, running
// again must end with one complete file under its proper name.
func TestSwapAndUndoResume(t *testing.T) {
	made := filepath.Join(t.TempDir(), "a.mkv")
	ffmpeg(t, "-f", "lavfi", "-i", "testsrc2=s=320x180:d=1", "-c:v", "libx264", made)
	video, err := os.ReadFile(made)
	if err != nil {
		t.Fatal(err)
	}
	const orig, tmp, old = "Heat.avi", ".videoplus-new-1.mkv", ".videoplus-old-1.avi"
	for _, c := range []struct {
		name, status   string
		had, want      []string // files before and after
		end, libraryAt string
	}{
		{"swap: nothing moved", "ready", []string{orig, tmp}, []string{old, "Heat.mkv"}, "done", "Heat.mkv"},
		{"swap: original moved", "ready", []string{old, tmp}, []string{old, "Heat.mkv"}, "done", "Heat.mkv"},
		{"swap: both moved", "ready", []string{old, "Heat.mkv"}, []string{old, "Heat.mkv"}, "done", "Heat.mkv"},
		{"swap: new file lost", "ready", []string{orig}, []string{orig}, "failed", orig},
		{"swap: original moved, new file lost", "ready", []string{old}, []string{orig}, "failed", orig},
		{"swap: name taken", "ready", []string{orig, tmp, "Heat.mkv"}, []string{orig, "Heat.mkv"}, "failed", orig},
		{"undo: nothing moved", "undoing", []string{old, "Heat.mkv"}, []string{orig}, "undone", orig},
		{"undo: new file moved", "undoing", []string{old, tmp}, []string{orig}, "undone", orig},
		{"undo: both moved", "undoing", []string{orig, tmp}, []string{orig}, "undone", orig},
		{"undo: only the database is left", "undoing", []string{orig}, []string{orig}, "undone", orig},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, dir, ctx := testService(t), t.TempDir(), t.Context()
			for _, n := range c.had {
				if err := os.WriteFile(filepath.Join(dir, n), video, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var mod int64
			for _, n := range []string{orig, old} {
				if e, err := s.stat(ctx, nodes.Location{Node: 1, Root: dir, Rel: n}); err == nil {
					mod = e.Modified
				}
			}
			at, oldRel := orig, ""
			if c.status == "undoing" {
				at, oldRel = "Heat.mkv", old
			}
			for _, q := range []struct {
				sql  string
				args []any
			}{
				{`INSERT INTO libraries (id, name, kind, created_at) VALUES (1, 'Movies', 'movies', 0)`, nil},
				{`INSERT INTO files (id, library_id, node_id, root, rel, size, modified_at, added_at) VALUES (1, 1, 1, ?, ?, ?, ?, 0)`, []any{dir, at, len(video), mod}},
				{`INSERT INTO convert_tasks (id, kind, status, library_id, file_id, node_id, root, rel, out_rel, old_rel, rule, rule_key, size_before, modified, run_at, created_at, approved)
					VALUES (1, 'convert', ?, 1, 1, 1, ?, ?, 'Heat.mkv', ?, '{}', '', ?, ?, 0, 0, 1)`, []any{c.status, dir, orig, oldRel, len(video), mod}},
			} {
				if _, err := s.DB.ExecContext(ctx, q.sql, q.args...); err != nil {
					t.Fatal(err)
				}
			}
			run := s.swap
			if c.status == "undoing" {
				run = s.undo
			}
			for range 2 { // the second time must change nothing
				if err := run(ctx, 1); err != nil {
					t.Fatal(err)
				}
			}
			var got []string
			es, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range es {
				got = append(got, e.Name())
			}
			if len(got) != len(c.want) || got[0] != c.want[0] || got[len(got)-1] != c.want[len(c.want)-1] {
				t.Errorf("files = %q, want %q", got, c.want)
			}
			task, err := s.task(ctx, 1)
			if err != nil || task.status != c.end {
				t.Errorf("status = %s (%s), want %s: %v", task.status, task.note, c.end, err)
			}
			var rel string
			if err := s.DB.QueryRowContext(ctx, `SELECT rel FROM files WHERE id = 1`).Scan(&rel); err != nil || rel != c.libraryAt {
				t.Errorf("the library points at %q, want %q: %v", rel, c.libraryAt, err)
			}
		})
	}
}

// A recording has no index, so jumping in it is not exact. The comparison must
// still look at the same pictures.
func TestComparesRecordings(t *testing.T) {
	s, dir, ctx := testService(t), t.TempDir(), t.Context()
	at := nodes.Location{Node: 1, Root: dir, Rel: "news.ts"}
	ffmpeg(t, "-f", "lavfi", "-i", "testsrc2=s=320x180:d=20:r=30000/1001", "-c:v", "mpeg2video", "-b:v", "4M", filepath.Join(dir, at.Rel))
	n, err := s.Nodes.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	p, err := n.Probe(ctx, dir, at.Rel)
	if err != nil {
		t.Fatal(err)
	}
	r := preset("plays-everywhere")
	pl := makePlan(r, p, 1e8, at.Rel)
	out := nodes.Location{Node: 1, Root: dir, Rel: "news.mp4"}
	ffmpeg(t, append(append([]string{"-i", filepath.Join(dir, at.Rel)}, pl.args(WorkerSettings{Fast: true})...), filepath.Join(dir, out.Rel))...)
	_, score, problem, err := s.verify(ctx, task{at: at, size: 1e8}, pl, out)
	if err != nil || problem != "" || *score < 0.95 {
		t.Fatalf("%v %q %v", score, problem, err)
	}
}
