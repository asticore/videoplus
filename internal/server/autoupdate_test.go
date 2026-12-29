package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/update"
)

func TestAutoUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in program is a shell script")
	}
	was := Version
	Version = "0.1.0-beta.1"
	defer func() { Version = was }()

	const next = "0.1.0-beta.2"
	var packed bytes.Buffer
	z := gzip.NewWriter(&packed)
	fmt.Fprintf(z, "#!/bin/sh\necho %s\n", next)
	z.Close()
	var web *httptest.Server
	web = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases":
			fmt.Fprintf(w, `[{"tag_name":"v%s","prerelease":true,"assets":[{"name":%q,"url":"%s/program"},{"name":"SHA256SUMS.txt","url":"%s/sums"}]}]`,
				next, update.Asset(next), web.URL, web.URL)
		case "/sums":
			fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(packed.Bytes()), update.Asset(next))
		case "/program":
			w.Write(packed.Bytes())
		}
	}))
	defer web.Close()
	t.Setenv("VIDEOPLUS_UPDATE_SOURCE", web.URL)

	ctx := t.Context()
	s, err := New(ctx, config.Config{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)), module.All())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	_, c, err := s.client(ctx)
	if err != nil || !c.auto() || c.hour() != 3 || !c.prereleases() {
		t.Fatal("a test version's defaults:", c.auto(), c.hour(), c.prereleases(), err)
	}
	noon := time.Date(2030, 1, 1, 12, 0, 0, 0, time.Local)
	three := time.Date(2030, 1, 2, 3, 0, 0, 0, time.Local)
	status := func() updateStatus {
		st, err := s.updateStatus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	step := func(now time.Time) {
		t.Helper()
		if err := s.autoStep(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	waits := func(want string) {
		t.Helper()
		select {
		case <-s.again:
			t.Fatal("it installed, but should wait:", want)
		default:
		}
		if got := status().Result; !strings.Contains(got, want) {
			t.Fatalf("result %q, want %q", got, want)
		}
	}
	// Since is the real time of the check, so noon is moved next to it.
	soon := time.Now()
	if night(soon, c.hour()) {
		soon = soon.Add(nightHours * time.Hour)
	}
	step(soon)
	waits("next quiet time")

	// Someone watching.
	s.watchUse(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Type", "video/mp4") })).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/files/1", nil))
	s.updates.lastUsed.Store(three.UnixNano())
	step(three)
	waits("in use")
	s.updates.lastUsed.Store(0)

	// Something being recorded.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO jobs (kind, dedupe_key, payload, status, run_at, created_at) VALUES ('x', '', '{}', 'running', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	step(three)
	waits("background job")
	if _, err := s.db.ExecContext(ctx, `DELETE FROM jobs`); err != nil {
		t.Fatal(err)
	}
	// Every query of busyWith must fit the tables.
	for _, m := range s.modules.List() {
		if err := s.modules.Set(ctx, m.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	if why, err := s.busyWith(ctx, noon); why != "" || err != nil {
		t.Fatal("quiet:", why, err)
	}

	step(three)
	select {
	case why := <-s.again:
		if !errors.Is(why, ErrUpdate) {
			t.Fatal(why)
		}
	default:
		t.Fatal("nothing was installed:", status().Result)
	}
	if st := status(); st.Tried != next || update.Load(s.cfg.DataDir).Next != next {
		t.Fatal("after installing:", st)
	}
	// Back on the old version, as after a failed start: it is left alone.
	s.release("")
	step(three)
	select {
	case <-s.again:
		t.Fatal("an undone version was installed again")
	default:
	}
}
