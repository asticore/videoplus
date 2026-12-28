package arr

import (
	"testing"

	"github.com/asticore/videoplus/internal/auth"
)

func TestSuits(t *testing.T) {
	child := auth.User{Limits: auth.Limits{MaxAge: 12, BlockedGenres: []string{"horror"}}}
	strict := auth.User{Limits: auth.Limits{MaxAge: 12, HideUnrated: true}}
	for _, c := range []struct {
		u    auth.User
		i    Info
		want bool
	}{
		{child, Info{Rating: "PG"}, true},
		{child, Info{Rating: "R"}, false},
		{child, Info{Rating: "G", Genres: []string{"Horror"}}, false},
		{child, Info{}, true},
		{strict, Info{}, false},
		{auth.User{}, Info{Rating: "R"}, true},
	} {
		if got := suits(c.u, c.i); got != c.want {
			t.Errorf("%+v for %+v: %v", c.i, c.u.Limits, got)
		}
	}
}
