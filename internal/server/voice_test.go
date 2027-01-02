package server_test

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/voice"
)

func TestVoiceCommands(t *testing.T) {
	a, admin := start(t)
	dir := t.TempDir()
	touch(t, dir, "Heat (1995)", "Heat (1995).mkv")
	touch(t, dir, "The Heat (2013)", "The Heat (2013).mkv")
	shows := t.TempDir()
	touch(t, shows, "Fargo", "Season 01", "Fargo S01E01.mkv")
	touch(t, shows, "Fargo", "Season 01", "Fargo S01E02.mkv")
	a.addLibrary(admin, "movies", dir)
	a.addLibrary(admin, "tv", shows)

	var key voice.Key
	a.do("POST", "/api/voice/key", admin, nil, 200, &key)
	command := func(k, action, title string, code int) voice.Result {
		t.Helper()
		var res voice.Result
		a.do("POST", "/api/voice/command", k, voice.CommandInput{Action: action, Title: title}, code, &res)
		return res
	}
	command("vpv_wrong", "play", "heat", 401)
	command(admin, "play", "heat", 401) // a sign-in is not a voice key
	command(key.Key, "dance", "", 400)
	if r := command(key.Key, "pause", "", 200); r.Spoken != "No screen is listening." {
		t.Fatalf("pause = %+v", r)
	}

	// A screen listens and is told what to play.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", a.url+"/api/voice/listen?screen=Lounge", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	lines.Scan() // connected
	next := func() string {
		for lines.Scan() {
			if s, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				return s
			}
		}
		t.Fatal("the stream ended: ", lines.Err())
		return ""
	}
	heat := command(key.Key, "play", "heat", 200)
	if heat.Spoken != "Playing The Heat." && heat.Spoken != "Playing Heat." || heat.ItemID == 0 {
		t.Fatalf("play = %+v", heat)
	}
	if got := next(); !strings.Contains(got, `"action":"play"`) {
		t.Fatal(got)
	}
	if r := command(key.Key, "play", "fargo", 200); r.Spoken != "Playing Fargo." || r.ItemID == 0 {
		t.Fatalf("show = %+v", r)
	}
	next()
	if r := command(key.Key, "play", "nothing like it", 200); r.ItemID != 0 {
		t.Fatalf("missing = %+v", r)
	}
	command(key.Key, "stop", "", 200)
	if got := next(); got != `{"action":"stop"}` {
		t.Fatal(got)
	}

	// Another person's key finds only what they may see, and reaches only their screens.
	a.do("POST", "/api/users", admin, auth.UserInput{Name: "Guest", Email: "guest@example.com", Password: "password2", Role: auth.RoleGuest}, 201, nil)
	var guest auth.Login
	a.do("POST", "/api/auth/login", "", auth.Credentials{Name: "Guest", Password: "password2"}, 200, &guest)
	var theirs voice.Key
	a.do("POST", "/api/voice/key", guest.Token, nil, 200, &theirs)
	if r := command(theirs.Key, "play", "heat", 200); r.ItemID != 0 {
		t.Fatalf("guest found %+v", r)
	}
	if r := command(theirs.Key, "stop", "", 200); r.Spoken != "No screen is listening." {
		t.Fatalf("guest stopped %+v", r)
	}

	a.do("DELETE", "/api/voice/key", admin, nil, 204, nil)
	command(key.Key, "stop", "", 401)
	a.do("POST", "/api/voice/alexa/"+theirs.Key, "", map[string]any{}, 400, nil)
}
