package server_test

import (
	"bytes"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/network"
)

// run changes a server's database behind its back.
func (a *app) run(query string, args ...any) {
	a.t.Helper()
	found, _ := filepath.Glob(filepath.Join(a.dir, "*.db"))
	if len(found) != 1 {
		a.t.Fatalf("databases: %v", found)
	}
	conn, err := sql.Open("sqlite", found[0]+"?_pragma=busy_timeout(10000)")
	if err != nil {
		a.t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(query, args...); err != nil {
		a.t.Fatal(err)
	}
}

func (a *app) copies(token string) network.Copies {
	a.t.Helper()
	var c network.Copies
	a.do("GET", "/api/network/copies", token, nil, 200, &c)
	return c
}

func (a *app) member(admin, name string, limits *auth.Limits) string {
	a.t.Helper()
	a.do("POST", "/api/users", admin, auth.UserInput{Name: name, Email: strings.ToLower(name) + "@example.com", Password: "password2", Role: auth.RoleMember, AllLibraries: true, Limits: limits}, 201, nil)
	var in auth.Login
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: name, Password: "password2"}, 200, &in)
	return in.Token
}

func TestCopyFromLinkedServer(t *testing.T) {
	home, homeAdmin := start(t)
	other, otherAdmin := start(t)
	theirs, ours := t.TempDir(), t.TempDir()
	film := bytes.Repeat([]byte("frame "), 200_000)
	for _, n := range []string{"Heat (1995)", "Ronin (1998)", "Alien (1979)"} {
		touch(t, theirs, n, n+".mkv")
		if err := os.WriteFile(filepath.Join(theirs, n, n+".mkv"), film, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	touch(t, theirs, "Heat (1995)", "Heat (1995).en.srt")
	lib := other.addLibrary(otherAdmin, "movies", theirs)
	mine := home.addLibrary(homeAdmin, "movies", ours)
	sam := home.member(homeAdmin, "Sam", nil)
	kid := home.member(homeAdmin, "Kid", &auth.Limits{MaxAge: 12})

	var link network.Pass
	other.do("POST", "/api/network/links/file", otherAdmin, nil, 201, &link)
	home.do("POST", "/api/network/links", homeAdmin, link, 204, nil)
	var links []network.Link
	home.do("GET", "/api/network/links", homeAdmin, nil, 200, &links)
	from := links[0].ID
	other.do("GET", "/api/network/links", otherAdmin, nil, 200, &links)
	share := "/api/network/links/" + links[0].ID + "/share"
	titles := "/api/network/links/" + from + "/titles"

	// Linking alone allows nothing, and neither do private libraries.
	home.do("GET", titles, sam, nil, 400, nil)
	other.do("PUT", share, otherAdmin, network.ShareInput{Libraries: []int64{lib.ID}}, 204, nil)
	other.run(`UPDATE libraries SET closed = 1`)
	home.do("GET", titles, sam, nil, 400, nil)
	other.run(`UPDATE libraries SET closed = 0`)

	var page network.Titles
	home.do("GET", titles+"?search=hea", sam, nil, 200, &page)
	if page.Total != 1 || page.Titles[0].Title != "Heat" || page.Titles[0].Here || page.Titles[0].Size != int64(len(film)) {
		t.Fatalf("titles = %+v", page)
	}
	home.do("GET", titles, kid, nil, 403, nil)
	heat := network.CopyInput{ServerID: from, ItemID: page.Titles[0].ID}
	home.do("POST", "/api/network/copies", kid, heat, 403, nil)

	// A member asks, and an admin allows it.
	home.do("POST", "/api/network/copies", sam, heat, 204, nil)
	home.do("POST", "/api/network/copies", homeAdmin, heat, 409, nil)
	asked := home.copies(homeAdmin).Copies
	if len(asked) != 1 || asked[0].Status != "asked" || asked[0].Person != "Sam" {
		t.Fatalf("copies = %+v", asked)
	}
	home.do("POST", "/api/network/copies/"+itoa(asked[0].ID)+"/start", sam, nil, 403, nil)
	home.do("POST", "/api/network/copies/"+itoa(asked[0].ID)+"/start", homeAdmin, nil, 204, nil)
	until(t, "the copy", func() bool {
		c := home.copies(sam).Copies[0]
		if c.Status == "failed" {
			t.Fatal(c.Error)
		}
		return c.Status == "ready"
	})
	got, err := os.ReadFile(filepath.Join(ours, "Heat (1995)", "Heat (1995).mkv"))
	if err != nil || !bytes.Equal(got, film) {
		t.Fatalf("the copy differs: %d bytes, %v", len(got), err)
	}
	entries, _ := os.ReadDir(filepath.Join(ours, "Heat (1995)"))
	if len(entries) != 2 {
		t.Fatalf("beside the film: %v", entries)
	}
	home.waitScan(homeAdmin, mine)
	until(t, "the title", func() bool {
		var p library.Page
		home.do("GET", "/api/items", sam, nil, 200, &p)
		return p.Total == 1
	})
	var sent network.Share
	other.do("GET", share, otherAdmin, nil, 200, &sent)
	if len(sent.Recent) != 2 || sent.Week < int64(len(film)) {
		t.Fatalf("sent = %+v", sent)
	}

	// The owner's weekly limit makes a copy wait, and lifting it lets it finish.
	other.do("PUT", share, otherAdmin, network.ShareInput{Libraries: []int64{lib.ID}, WeekGB: 1}, 204, nil)
	other.run(`INSERT INTO network_sent (server_id, name, bytes, at) SELECT id, 'x', 999999999, ? FROM network_servers`, time.Now().UnixMilli())
	home.do("GET", titles+"?search=ronin", homeAdmin, nil, 200, &page)
	home.do("POST", "/api/network/copies", homeAdmin, network.CopyInput{ServerID: from, ItemID: page.Titles[0].ID}, 204, nil)
	until(t, "the limit", func() bool {
		c := home.copies(homeAdmin).Copies[0]
		return c.Status == "queued" && c.RetryAt > 0 && strings.Contains(c.Error, "1 GB")
	})
	other.do("PUT", share, otherAdmin, network.ShareInput{Libraries: []int64{lib.ID}}, 204, nil)
	home.do("POST", "/api/network/copies/"+itoa(home.copies(homeAdmin).Copies[0].ID)+"/start", homeAdmin, nil, 204, nil)
	until(t, "the second copy", func() bool {
		_, err := os.Stat(filepath.Join(ours, "Ronin (1998)", "Ronin (1998).mkv"))
		return err == nil
	})

	// A film that is already there, but different, is never replaced.
	touch(t, ours, "Alien (1979)", "Alien (1979).mkv")
	home.do("GET", titles+"?search=alien", homeAdmin, nil, 200, &page)
	home.do("POST", "/api/network/copies", homeAdmin, network.CopyInput{ServerID: from, ItemID: page.Titles[0].ID}, 204, nil)
	until(t, "the refusal", func() bool { return home.copies(homeAdmin).Copies[0].Status == "failed" })
	if b, _ := os.ReadFile(filepath.Join(ours, "Alien (1979)", "Alien (1979).mkv")); len(b) > 100 {
		t.Fatal("the film was replaced")
	}

	// Unlinking ends it, and linking again does not bring it back.
	other.do("DELETE", strings.TrimSuffix(share, "/share"), otherAdmin, nil, 204, nil)
	home.do("GET", titles, homeAdmin, nil, 400, nil)
}

// link links the server home to other and gives the ids each knows the other by.
func link(home *app, homeAdmin string, other *app, otherAdmin string) (otherID, homeID string) {
	t := home.t
	t.Helper()
	known := map[string]bool{}
	var links []network.Link
	home.do("GET", "/api/network/links", homeAdmin, nil, 200, &links)
	for _, l := range links {
		known["h"+l.ID] = true
	}
	other.do("GET", "/api/network/links", otherAdmin, nil, 200, &links)
	for _, l := range links {
		known["o"+l.ID] = true
	}
	var pass network.Pass
	other.do("POST", "/api/network/links/file", otherAdmin, nil, 201, &pass)
	home.do("POST", "/api/network/links", homeAdmin, pass, 204, nil)
	home.do("GET", "/api/network/links", homeAdmin, nil, 200, &links)
	for _, l := range links {
		if !known["h"+l.ID] {
			otherID = l.ID
		}
	}
	other.do("GET", "/api/network/links", otherAdmin, nil, 200, &links)
	for _, l := range links {
		if !known["o"+l.ID] {
			homeID = l.ID
		}
	}
	return otherID, homeID
}

// a is linked to b, and b to c. a copies from c through b.
func TestCopyThroughLinkedServer(t *testing.T) {
	a, aAdmin := start(t)
	b, bAdmin := start(t)
	c, cAdmin := start(t)
	theirs, ours := t.TempDir(), t.TempDir()
	film := bytes.Repeat([]byte("frame "), 200_000)
	touch(t, theirs, "Heat (1995)", "Heat (1995).mkv")
	if err := os.WriteFile(filepath.Join(theirs, "Heat (1995)", "Heat (1995).mkv"), film, 0o644); err != nil {
		t.Fatal(err)
	}
	touch(t, theirs, "Heat (1995)", "Heat (1995).en.srt")
	lib := c.addLibrary(cAdmin, "movies", theirs)
	a.addLibrary(aAdmin, "movies", ours)
	bID, aAtB := link(a, aAdmin, b, bAdmin)
	cID, bAtC := link(b, bAdmin, c, cAdmin)

	reach := func() (out []network.Reach) {
		a.do("GET", "/api/network/reach", aAdmin, nil, 200, &out)
		return out
	}
	cShare := "/api/network/links/" + bAtC + "/share"
	bShare := "/api/network/links/" + aAtB + "/share"
	through := "/api/network/links/" + bID + "/titles?route=" + cID

	// Neither owner alone is enough.
	c.do("PUT", cShare, cAdmin, network.ShareInput{Libraries: []int64{lib.ID}}, 204, nil)
	b.do("PUT", bShare, bAdmin, network.ShareInput{Relay: true}, 204, nil)
	if got := reach(); len(got) != 0 {
		t.Fatalf("reach without the far owner = %+v", got)
	}
	a.do("GET", through, aAdmin, nil, 400, nil)
	c.do("PUT", cShare, cAdmin, network.ShareInput{Libraries: []int64{lib.ID}, Onward: true}, 204, nil)
	b.do("PUT", bShare, bAdmin, network.ShareInput{}, 204, nil)
	if got := reach(); len(got) != 0 {
		t.Fatalf("reach without the owner between = %+v", got)
	}
	a.do("GET", through, aAdmin, nil, 400, nil)

	b.do("PUT", bShare, bAdmin, network.ShareInput{Relay: true}, 204, nil)
	got := reach()
	if len(got) != 1 || got[0].ServerID != bID || len(got[0].Route) != 1 || got[0].Route[0] != cID {
		t.Fatalf("reach = %+v", got)
	}
	var page network.Titles
	a.do("GET", through, aAdmin, nil, 200, &page)
	if page.Total != 1 || page.Titles[0].Title != "Heat" {
		t.Fatalf("titles = %+v", page)
	}
	a.do("POST", "/api/network/copies", aAdmin, network.CopyInput{ServerID: bID, Route: []string{cID}, ItemID: page.Titles[0].ID}, 204, nil)
	until(t, "the copy", func() bool {
		x := a.copies(aAdmin).Copies[0]
		if x.Status == "failed" {
			t.Fatal(x.Error)
		}
		return x.Status == "ready"
	})
	data, err := os.ReadFile(filepath.Join(ours, "Heat (1995)", "Heat (1995).mkv"))
	if err != nil || !bytes.Equal(data, film) {
		t.Fatalf("the copy differs: %d bytes, %v", len(data), err)
	}
	if v := a.copies(aAdmin).Copies[0]; !strings.Contains(v.Server, " through ") {
		t.Fatalf("server = %q", v.Server)
	}
	// Both givers counted it.
	for _, x := range []struct {
		app          *app
		token, share string
	}{{b, bAdmin, bShare}, {c, cAdmin, cShare}} {
		var sent network.Share
		x.app.do("GET", x.share, x.token, nil, 200, &sent)
		if len(sent.Recent) != 2 || sent.Week < int64(len(film)) {
			t.Fatalf("sent = %+v", sent)
		}
	}
}

func TestDownloadLimit(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995).mkv")
	a.addLibrary(admin, "movies", dir)
	sam := a.member(admin, "Sam", &auth.Limits{DownloadGB: 1})
	get := func(path string) int {
		req, _ := http.NewRequest("GET", a.url+path, nil)
		req.Header.Set("Authorization", "Bearer "+sam)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := get("/api/files/1/stream?download=1"); got != 200 {
		t.Fatalf("the first download gave %d", got)
	}
	a.run(`INSERT INTO downloads (user_id, key, bytes, at) VALUES (2, 'file:9', 999999999, ?)`, time.Now().UnixMilli())
	if got := get("/api/files/1/stream?download=1"); got != 200 {
		t.Fatalf("resuming gave %d", got)
	}
	a.run(`DELETE FROM downloads WHERE key = 'file:1'`)
	if got := get("/api/files/1/stream?download=1"); got != 429 {
		t.Fatalf("over the limit gave %d", got)
	}
	if got := get("/api/files/1/stream"); got != 200 {
		t.Fatalf("playing gave %d", got)
	}
	var used []auth.Downloaded
	a.do("GET", "/api/users/downloads", admin, nil, 200, &used)
	if len(used) != 1 || used[0].Bytes != 999999999 {
		t.Fatalf("used = %+v", used)
	}
}
