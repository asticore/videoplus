package auth

import (
	"net/http"
	"testing"
)

func TestAddressBehindProxy(t *testing.T) {
	for _, c := range []struct {
		remote, forwarded, ip string
		local                 bool
	}{
		{"192.168.1.9:5000", "", "192.168.1.9", true},
		{"127.0.0.1:5000", "", "127.0.0.1", true},
		{"127.0.0.1:5000", "192.168.1.1, 203.0.113.7", "203.0.113.7", false}, // the first one is made up
		{"127.0.0.1:5000", "192.168.1.1", "192.168.1.1", false},
		{"127.0.0.1:5000", "nonsense", "127.0.0.1", false},
		{"8.8.8.8:5000", "203.0.113.7", "8.8.8.8", false}, // not our proxy
	} {
		r := &http.Request{RemoteAddr: c.remote, Header: http.Header{}}
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if got := clientIP(r); got != c.ip {
			t.Errorf("%s via %q: address %s, want %s", c.forwarded, c.remote, got, c.ip)
		}
		if got := local(r); got != c.local {
			t.Errorf("%s via %q: local %v, want %v", c.forwarded, c.remote, got, c.local)
		}
	}
}
