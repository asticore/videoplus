package nodes

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"
)

func TestPageKnowsThisComputer(t *testing.T) {
	for _, c := range []struct {
		name, remote, host string
		header             http.Header
		want               bool
	}{
		{"this computer", "127.0.0.1:5000", "localhost:8990", http.Header{"X-Key": {""}}, true},
		{"this computer, IPv6", "[::1]:5000", "[::1]:8990", http.Header{"X-Key": {""}}, true},
		{"another device", "192.168.1.9:5000", "192.168.1.2:8990", http.Header{"X-Key": {""}}, false},
		{"another website's form", "127.0.0.1:5000", "localhost:8990", http.Header{}, false},
		{"a name that points here", "127.0.0.1:5000", "evil.example:8990", http.Header{"X-Key": {""}}, false},
		{"through a proxy", "127.0.0.1:5000", "localhost:8990", http.Header{"X-Key": {""}, "X-Forwarded-For": {"8.8.8.8"}}, false},
	} {
		if got := fromHere(&http.Request{RemoteAddr: c.remote, Host: c.host, Header: c.header}); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFolderWithoutRights(t *testing.T) {
	err := plain(&fs.PathError{Op: "open", Path: "/movies", Err: fs.ErrPermission})
	if !strings.Contains(err.Error(), "not allowed to open it") {
		t.Errorf("unclear message: %v", err)
	}
}
