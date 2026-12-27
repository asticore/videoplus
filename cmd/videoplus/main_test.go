package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"
)

// program runs the whole program and returns its address.
func program(t *testing.T, dir string) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"--data", dir, "--addr", addr}) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(stop)
	return "http://" + addr, stop
}

func call(t *testing.T, method, url string, in, out any) int {
	t.Helper()
	raw, _ := json.Marshal(in)
	req, err := http.NewRequest(method, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Key", "")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	if out != nil {
		json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

type status struct{ Joined, NeedsSetup bool }

func waitFor(t *testing.T, url string, want status) {
	t.Helper()
	var got status
	for range 200 {
		got = status{}
		if call(t, "GET", url+"/api/status", nil, &got) == 200 && got == want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("status is %+v, want %+v", got, want)
}

func TestJoinAndLeave(t *testing.T) {
	dir := t.TempDir()
	url, stop := program(t, dir)
	waitFor(t, url, status{NeedsSetup: true})

	if code := call(t, "POST", url+"/api/setup/join", map[string]string{"link": "http://127.0.0.1:1/"}, nil); code != 400 {
		t.Fatalf("a bad link gave %d, want 400", code)
	}
	link := "http://127.0.0.1:1/join/0123456789abcdef0123456789abcdef0123456789abcdef"
	var joined struct{ Key string }
	if code := call(t, "POST", url+"/api/setup/join", map[string]string{"link": link}, &joined); code != 200 || joined.Key == "" {
		t.Fatalf("joining gave %d and key %q", code, joined.Key)
	}
	waitFor(t, url, status{Joined: true})

	// It is still joined after a restart.
	stop()
	url, _ = program(t, dir)
	waitFor(t, url, status{Joined: true})

	if code := call(t, "POST", url+"/leave", nil, nil); code != 200 {
		t.Fatalf("leaving gave %d", code)
	}
	waitFor(t, url, status{NeedsSetup: true})
}
