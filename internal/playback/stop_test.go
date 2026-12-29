package playback

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/asticore/videoplus/internal/auth"
)

func TestStopStreamPermission(t *testing.T) {
	s := &Service{log: slog.New(slog.DiscardHandler), sessions: map[string]*session{}}
	add := func() {
		done := make(chan struct{})
		close(done)
		s.sessions["a"] = &session{id: "a", user: 1, dir: t.TempDir(), cancel: func() {}, done: done}
	}
	stop := func(u auth.User) {
		r := httptest.NewRequest(http.MethodDelete, "/api/streams/a", nil)
		r.SetPathValue("session", "a")
		if err := s.handleStop(httptest.NewRecorder(), r.WithContext(auth.WithUser(r.Context(), u))); err != nil {
			t.Fatal(err)
		}
	}
	add()
	stop(auth.User{ID: 2, Role: "member"})
	if len(s.sessions) != 1 {
		t.Fatal("someone else stopped the stream")
	}
	stop(auth.User{ID: 1, Role: "member"})
	if len(s.sessions) != 0 {
		t.Fatal("the owner could not stop it")
	}
	add()
	stop(auth.User{ID: 2, Role: "admin"})
	if len(s.sessions) != 0 {
		t.Fatal("an admin could not stop it")
	}
}
