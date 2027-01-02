package server_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/sharing"
)

func TestInviteAndShare(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	touch(t, dir, "Film (2001).mp4")
	a.addLibrary(admin, "movies", dir)

	var inv sharing.Invite
	a.do("POST", "/api/sharing/invites", admin, sharing.InviteInput{Role: auth.RoleAdmin, Uses: 1, Days: 1}, 400, nil)
	a.do("POST", "/api/sharing/invites", admin, sharing.InviteInput{Role: auth.RoleMember, AllLibraries: true, Uses: 1, Days: 1}, 201, &inv)
	join := "/api/sharing/join/" + inv.Token
	a.do("POST", join, "", sharing.Join{Name: "Admin", Email: "admin@example.com", Password: "password2"}, 409, nil) // the use is given back
	a.do("POST", join, "", sharing.Join{Name: "Sam", Email: "sam@example.com", Password: "password2"}, 204, nil)
	a.do("POST", join, "", sharing.Join{Name: "Lee", Email: "lee@example.com", Password: "password3"}, 404, nil)
	var in auth.Login
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Sam", Password: "password2"}, 200, &in)

	var page library.Page
	a.do("GET", "/api/items", in.Token, nil, 200, &page)
	var link sharing.Link
	a.do("POST", "/api/sharing/links", in.Token, sharing.LinkInput{ItemID: page.Items[0].ID, Password: "hunter2", Days: 1}, 201, &link)
	open := "/api/sharing/open/" + link.Token
	a.do("POST", open, "", sharing.Unlock{}, 401, nil)
	a.do("POST", open, "", sharing.Unlock{Password: "wrong"}, 401, nil)
	var got sharing.Shared
	a.do("POST", open, "", sharing.Unlock{Password: "hunter2"}, 200, &got)

	fetch := func(path string) (int, string) {
		res, err := http.Get(a.url + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := fetch(got.Files[0].URL); code != 200 || body != "not really a video" {
		t.Fatalf("shared file: %d %q", code, body)
	}
	if code, _ := fetch(got.Files[0].URL + "x"); code != 401 {
		t.Fatalf("changed key: %d", code)
	}
	// The link dies with the sharer's access.
	a.do("PUT", "/api/users/2", admin, auth.UserInput{Name: "Sam", Email: "sam@example.com", Role: auth.RoleMember}, 200, nil)
	if code, _ := fetch(got.Files[0].URL); code != 404 {
		t.Fatalf("sharer lost access: %d", code)
	}
}
