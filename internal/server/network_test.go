package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/network"
)

// until waits for a change that one server sends another.
func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 400 {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for " + what)
}

// status posts without caring what comes back.
func (a *app) status(path string, body any) int {
	a.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		a.t.Fatal(err)
	}
	res, err := http.Post(a.url+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		a.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestOneAccountOnTwoServers(t *testing.T) {
	network.PushAfter = 50 * time.Millisecond
	home, homeAdmin := start(t)
	other, otherAdmin := start(t)
	films := func(s *app, token string) (int64, int64) {
		dir := t.TempDir()
		touch(t, dir, "Heat (1995)", "Heat.mkv")
		lib := s.addLibrary(token, "movies", filepath.Clean(dir))
		var page library.Page
		s.do("GET", "/api/items?library="+itoa(lib.ID), token, nil, 200, &page)
		return lib.ID, page.Items[0].ID
	}
	_, heatHome := films(home, homeAdmin)
	libOther, heatOther := films(other, otherAdmin)

	// Someone without a server gets an access file from the first owner.
	var pass network.Pass
	home.do("POST", "/api/network/passes", homeAdmin, network.PassInput{Role: auth.RoleMember, AllLibraries: true, Days: 7}, 201, &pass)
	var sam auth.Login
	home.do("POST", "/api/network/start", "", network.Start{Code: pass.Code, Name: "Sam", Email: "sam@example.com", Password: "a long password"}, 200, &sam)
	home.do("POST", "/api/network/start", "", network.Start{Code: pass.Code, Name: "Eve", Email: "eve@example.com", Password: "a long password"}, 404, nil)

	// The second owner gives a file too, and Sam adds the account to that server.
	var second network.Pass
	other.do("POST", "/api/network/passes", otherAdmin, network.PassInput{Role: auth.RoleMember, Libraries: []int64{libOther}, Days: 7}, 201, &second)
	home.do("POST", "/api/network/account/add", sam.Token, network.UsePass{Pass: second, Password: "a long password"}, 204, nil)
	var there auth.Login
	other.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Sam", Password: "a long password"}, 200, &there)
	if len(there.User.Libraries) != 1 || there.User.Role != auth.RoleMember {
		t.Fatalf("on the other server: %+v", there.User)
	}
	var servers network.Servers
	home.do("GET", "/api/network/servers", sam.Token, nil, 200, &servers)
	if len(servers.Servers) != 2 {
		t.Fatalf("servers = %+v", servers)
	}

	// History follows.
	home.do("PUT", "/api/items/"+itoa(heatHome)+"/progress", sam.Token, library.ProgressInput{Position: 60000, Length: 600000}, 204, nil)
	other.do("POST", "/api/network/sync", there.Token, nil, 204, nil)
	var detail library.ItemDetail
	other.do("GET", "/api/items/"+itoa(heatOther), there.Token, nil, 200, &detail)
	if detail.Position != 60000 {
		t.Fatalf("position on the other server = %d", detail.Position)
	}

	// A place saved on one server is sent to the other without being asked for.
	home.do("PUT", "/api/items/"+itoa(heatHome)+"/progress", sam.Token, library.ProgressInput{Position: 120000, Length: 600000}, 204, nil)
	position := func() int64 {
		var d library.ItemDetail
		other.do("GET", "/api/items/"+itoa(heatOther), there.Token, nil, 200, &d)
		return d.Position
	}
	until(t, "the pushed place", func() bool { return position() == 120000 })

	// A new password and name spread.
	home.do("PUT", "/api/me/password", sam.Token, auth.PasswordChange{Current: "a long password", New: "another long password"}, 204, nil)
	until(t, "the password", func() bool {
		return other.status("/api/auth/login", auth.Credentials{Name: "Sam", Password: "another long password"}) == 200
	})
	home.do("POST", "/api/network/account/name", sam.Token, network.Change{Name: "Sammy", Password: "another long password"}, 204, nil)
	until(t, "the name", func() bool {
		return other.status("/api/auth/login", auth.Credentials{Name: "Sammy", Password: "another long password"}) == 200
	})

	// A code signs a new device in.
	var code network.RestoreCode
	home.do("POST", "/api/network/restore", sam.Token, nil, 200, &code)
	var restored network.Restored
	home.do("POST", "/api/network/restore/redeem", "", network.RestoreInput{Code: code.Code, Device: "TV"}, 200, &restored)
	if restored.Token == "" || len(restored.Servers.Servers) != 2 {
		t.Fatalf("restored = %+v", restored)
	}
	home.do("POST", "/api/network/restore/redeem", "", network.RestoreInput{Code: code.Code}, 400, nil)

	// Deleting reaches the other server.
	home.do("POST", "/api/network/account/delete", sam.Token, network.Change{Password: "another long password"}, 204, nil)
	until(t, "the deletion", func() bool {
		return other.status("/api/auth/login", auth.Credentials{Name: "Sammy", Password: "another long password"}) == 401
	})
}

func TestLinkedServersOfferAccess(t *testing.T) {
	home, homeAdmin := start(t)
	other, otherAdmin := start(t)
	var pass network.Pass
	home.do("POST", "/api/network/passes", homeAdmin, network.PassInput{Role: auth.RoleMember, Days: 7}, 201, &pass)
	var sam auth.Login
	home.do("POST", "/api/network/start", "", network.Start{Code: pass.Code, Name: "Sam", Email: "sam@example.com", Password: "a long password"}, 200, &sam)

	var link network.Pass
	home.do("POST", "/api/network/links/file", homeAdmin, nil, 201, &link)
	other.do("POST", "/api/network/links", otherAdmin, link, 204, nil)
	var links []network.Link
	other.do("GET", "/api/network/links", otherAdmin, nil, 200, &links)
	var people []network.Person
	other.do("GET", "/api/network/links/"+links[0].ID+"/people", otherAdmin, nil, 200, &people)
	if len(people) != 1 || people[0].Name != "Sam" {
		t.Fatalf("people = %+v", people)
	}
	other.do("POST", "/api/network/links/"+links[0].ID+"/offers", otherAdmin,
		network.Offer{Profile: people[0].Profile, PassInput: network.PassInput{Role: auth.RoleMember, AllLibraries: true, Days: 7}}, 204, nil)
	var account network.Account
	home.do("GET", "/api/network/account", sam.Token, nil, 200, &account)
	if len(account.Offered) != 1 {
		t.Fatalf("account = %+v", account)
	}
	home.do("POST", "/api/network/account/add", sam.Token, network.UsePass{Pass: account.Offered[0], Password: "a long password"}, 204, nil)
	other.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Sam", Password: "a long password"}, 200, nil)
}

// An account that is removed from a server keeps what it watched there.
func TestHistoryOutlivesRemoval(t *testing.T) {
	network.PushAfter = 50 * time.Millisecond
	home, homeAdmin := start(t)
	other, otherAdmin := start(t)
	films := func(s *app, token string) int64 {
		dir := t.TempDir()
		touch(t, dir, "Heat (1995)", "Heat.mkv")
		lib := s.addLibrary(token, "movies", filepath.Clean(dir))
		var page library.Page
		s.do("GET", "/api/items?library="+itoa(lib.ID), token, nil, 200, &page)
		return page.Items[0].ID
	}
	heatHome, heatOther := films(home, homeAdmin), films(other, otherAdmin)

	var pass, second network.Pass
	home.do("POST", "/api/network/passes", homeAdmin, network.PassInput{Role: auth.RoleMember, AllLibraries: true, Days: 7}, 201, &pass)
	var sam auth.Login
	home.do("POST", "/api/network/start", "", network.Start{Code: pass.Code, Name: "Sam", Email: "sam@example.com", Password: "a long password"}, 200, &sam)
	// Watched before the other server is added.
	home.do("PUT", "/api/items/"+itoa(heatHome)+"/progress", sam.Token, library.ProgressInput{Position: 90000, Length: 600000}, 204, nil)
	other.do("POST", "/api/network/passes", otherAdmin, network.PassInput{Role: auth.RoleMember, AllLibraries: true, Days: 7}, 201, &second)
	home.do("POST", "/api/network/account/add", sam.Token, network.UsePass{Pass: second, Password: "a long password"}, 204, nil)

	home.do("DELETE", "/api/users/"+itoa(sam.User.ID), homeAdmin, nil, 204, nil)
	var there auth.Login
	other.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Sam", Password: "a long password"}, 200, &there)
	until(t, "the history", func() bool {
		var d library.ItemDetail
		other.do("GET", "/api/items/"+itoa(heatOther), there.Token, nil, 200, &d)
		return d.Position == 90000
	})
}
