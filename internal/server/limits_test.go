package server_test

import (
	"testing"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/library"
)

func TestAgeLimit(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	touch(t, dir, "Film (2001).mkv")
	lib := a.addLibrary(admin, "movies", dir)

	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Kid", Email: "kid@example.com", Password: "password2", Role: auth.RoleChild, AllLibraries: true,
		Limits: &auth.Limits{MaxAge: 12, HideUnrated: true}}, 201, nil)
	var in auth.Login
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Kid", Password: "password2"}, 200, &in)

	var all, kid library.Page
	a.do("GET", "/api/items", admin, nil, 200, &all)
	a.do("GET", "/api/items", in.Token, nil, 200, &kid)
	if len(all.Items) != 1 || len(kid.Items) != 0 {
		t.Fatalf("unrated film: admin sees %d, child sees %d", len(all.Items), len(kid.Items))
	}
	_ = lib

	// Blocking the area hides its library.
	a.do("PUT", "/api/users/2", admin, auth.UserInput{Name: "Kid", Email: "kid@example.com", Role: auth.RoleChild, AllLibraries: true,
		Limits: &auth.Limits{BlockedModules: []string{"video"}}}, 200, nil)
	var libs []library.Library
	a.do("GET", "/api/libraries", in.Token, nil, 200, &libs)
	if len(libs) != 0 {
		t.Fatalf("child still sees %+v", libs)
	}
}
