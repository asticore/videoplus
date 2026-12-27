package server_test

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/games"
	"github.com/asticore/videoplus/internal/library"
)

func TestGames(t *testing.T) {
	a, token := start(t)
	a.do("PUT", "/api/modules/games", token, map[string]bool{"enabled": true}, 200, nil)
	a.do("PUT", "/api/games/settings", token, map[string]bool{"thumbnails": false}, 200, nil)
	dir := t.TempDir()
	touch(t, dir, "snes", "Game (USA).sfc")
	touch(t, dir, "bios", "snes", "bios.bin")
	a.do("POST", "/api/libraries", token, library.LibraryInput{Name: "Games", Kind: "games", Folders: []library.Folder{{Path: dir}}}, 201, nil)
	var list games.List
	for range 100 {
		a.do("GET", "/api/games/list", token, nil, 200, &list)
		if list.Total > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if list.Total != 1 || list.Games[0].Title != "Game" || list.Games[0].Platform != "snes" {
		t.Fatalf("list = %+v", list)
	}
	base := "/api/games/item/" + strconv.FormatInt(list.Games[0].ID, 10)
	var d games.Detail
	a.do("GET", base, token, nil, 200, &d)
	if !d.Playable || d.Saved {
		t.Fatalf("detail = %+v", d)
	}
	a.do("GET", base+"/save/sram", token, nil, 204, nil)
	call := func(method, path string, body []byte, want int) []byte {
		req, err := http.NewRequest(method, a.url+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		got, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s = %d: %s", method, path, res.StatusCode, got)
		}
		return got
	}
	call("PUT", base+"/save/sram", []byte("progress"), 204)
	if got := call("GET", base+"/save/sram", nil, 200); string(got) != "progress" {
		t.Fatalf("save = %q", got)
	}
	if page := call("GET", base+"/play", nil, 200); !bytes.Contains(page, []byte("/bios/bios.bin")) {
		t.Fatalf("page has no BIOS: %s", page)
	}
	call("GET", base+"/rom/u1-g1.sfc", nil, 200)
	call("GET", base+"/bios/bios.bin", nil, 200)
	call("GET", base+"/bios/nothing", nil, 404)
	a.do("POST", "/api/games/owned", token, games.Import{Text: "Game\nOther", Store: "gog"}, 200, nil)
	var owned games.Owned
	a.do("GET", "/api/games/owned", token, nil, 200, &owned)
	if len(owned.Games) != 2 || owned.Games[0].ItemID == nil {
		t.Fatalf("owned = %+v", owned)
	}
}
