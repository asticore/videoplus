package logbuf

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestKeepsLatestWithoutSecrets(t *testing.T) {
	h := New(slog.DiscardHandler)
	// DiscardHandler takes nothing, so call Handle as an enabled logger would.
	h.next = slog.NewTextHandler(&strings.Builder{}, nil)
	log := slog.New(h).With("module", "x")
	for i := range keep + 10 {
		log.Info("line", "n", i)
	}
	if l := h.Lines(); len(l) != keep || !strings.Contains(l[0], "n=10 ") && !strings.HasSuffix(l[0], "n=10") {
		t.Fatalf("%d lines, first %q", len(l), l[0])
	}
	log.Error("failed", "password", "hunter2", "setup code for other networks", "ABCD",
		"error", errors.New(`Get "http://bob:hunter3@host/api?apikey=hunter4&x=1": no; udp://t/0123456789abcdefghij/announce Bearer hunter5`))
	last := h.Lines()[keep-1]
	for _, secret := range []string{"hunter", "ABCD", "0123456789abcdefghij"} {
		if strings.Contains(last, secret) {
			t.Errorf("%s shows in %s", secret, last)
		}
	}
	if !strings.Contains(last, "module=x") {
		t.Error("attributes are missing: " + last)
	}
}
