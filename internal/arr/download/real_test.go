package download

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/asticore/videoplus/internal/arr/indexer"
)

// makeTorrent returns a torrent for one small file and the file's content.
func makeTorrent(name string) (indexer.File, []byte) {
	data := make([]byte, 40000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	var pieces []byte
	for i := 0; i < len(data); i += 16384 {
		h := sha1.Sum(data[i:min(i+16384, len(data))])
		pieces = append(pieces, h[:]...)
	}
	info := fmt.Sprintf("d6:lengthi%de4:name%d:%s12:piece lengthi16384e6:pieces%d:%se", len(data), len(name), name, len(pieces), pieces)
	return indexer.File{Data: []byte("d8:announce30:http://127.0.0.1:9/no/announce4:info" + info + "e"), Name: name + ".torrent"}, data
}

const nzb = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE nzb PUBLIC "-//newzBin//DTD NZB 1.1//EN" "http://www.newzbin.com/DTD/nzb/nzb-1.1.dtd">
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"><file poster="a@b.c" date="1700000000" subject="&quot;show.mkv&quot; yEnc (1/1)"><groups><group>alt.binaries.test</group></groups><segments><segment bytes="500000" number="1">abc123@example.com</segment></segments></file></nzb>`

// TestRealPrograms runs against real programs. VIDEOPLUS_DOWNLOAD_CLIENTS names
// a JSON file with a list of Config, plus "data" (a folder the program saves
// into, to try a finished download) and "scgi" (for a bare rTorrent).
func TestRealPrograms(t *testing.T) {
	path := os.Getenv("VIDEOPLUS_DOWNLOAD_CLIENTS")
	if path == "" {
		t.Skip("set VIDEOPLUS_DOWNLOAD_CLIENTS to try real download programs")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list []struct {
		Config
		Data string `json:"data"`
		SCGI string `json:"scgi"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		t.Run(c.Kind, func(t *testing.T) {
			t.Parallel()
			if c.SCGI != "" {
				srv := httptest.NewServer(scgi(c.SCGI))
				defer srv.Close()
				c.URL = srv.URL
			}
			ctx, stop := context.WithTimeout(t.Context(), 50*time.Second)
			defer stop()
			cl, err := Open(c.Config)
			if err != nil {
				t.Fatal(err)
			}
			v, err := cl.Test(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Log("version", v)
			if c.SCGI == "" {
				bad := c.Config
				bad.Password, bad.APIKey = "wrong", "wrong"
				w, _ := Open(bad)
				if _, err := w.Test(ctx); err == nil {
					t.Error("a wrong password was accepted")
				} else {
					t.Log("wrong password:", err)
				}
			}
			add := Add{Name: "Show.S01E01.1080p.WEB.H264-GRP", File: indexer.File{Data: []byte(nzb)}, Top: true}
			if c.Protocol == indexer.Torrent {
				add.File, _ = makeTorrent("Show & Tell.S01E01.mkv")
				add.SeedRatio, add.SeedHours = 1.5, 10
				if add.Hash, err = add.File.Hash(); err != nil {
					t.Fatal(err)
				}
			}
			id, err := cl.Add(ctx, add)
			if err != nil {
				t.Fatal(err)
			}
			wait(t, ctx, cl, id, func(d *Download) bool { return d != nil && d.State != Queued })
			controls(t, ctx, cl, id)
			if c.Protocol == indexer.Torrent {
				if again, err := cl.Add(ctx, add); err != nil || again != id {
					t.Errorf("adding it twice gave %q, %v", again, err)
				}
			}
			if err := cl.Remove(ctx, id, true); err != nil && !errors.Is(err, ErrFilesStay) {
				t.Fatal(err)
			}
			wait(t, ctx, cl, id, func(d *Download) bool { return d == nil })

			if c.Data == "" {
				return
			}
			// With the file already there, a torrent is finished at once.
			file, data := makeTorrent("Done.S01E02.mkv")
			if err := os.MkdirAll(c.Data, 0o777); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(c.Data, "Done.S01E02.mkv"), data, 0o666); err != nil {
				t.Fatal(err)
			}
			hash, _ := file.Hash()
			if id, err = cl.Add(ctx, Add{Name: "Done", File: file, Hash: hash}); err != nil {
				t.Fatal(err)
			}
			d := wait(t, ctx, cl, id, func(d *Download) bool { return d != nil && d.State == Completed })
			if got, err := os.ReadFile(d.Path); err != nil || len(got) != len(data) {
				t.Errorf("path %q: %v", d.Path, err)
			}
			if err := cl.Remove(ctx, id, false); err != nil {
				t.Error(err)
			}
			magnet := indexer.File{Magnet: "magnet:?xt=urn:btih:" + hex.EncodeToString([]byte("abcdefghij0123456789")) + "&dn=Magnet"}
			hash, _ = magnet.Hash()
			if id, err = cl.Add(ctx, Add{File: magnet, Hash: hash}); err != nil {
				t.Fatal(err)
			}
			wait(t, ctx, cl, id, func(d *Download) bool { return d != nil })
			if err := cl.Remove(ctx, id, true); err != nil && !errors.Is(err, ErrFilesStay) {
				t.Error(err)
			}
		})
	}
}

// controls tries everything the program says it can do.
func controls(t *testing.T, ctx context.Context, cl Client, id string) {
	t.Helper()
	can := func(s string) bool { return slices.Contains(cl.Can(), s) }
	check := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	if can(CanPause) {
		check("pause", cl.Pause(ctx, id, true))
		wait(t, ctx, cl, id, func(d *Download) bool { return d != nil && d.State == Paused })
	}
	if can(CanOrder) {
		for _, w := range []string{"top", "up", "down", "bottom"} {
			check("order "+w, cl.Order(ctx, id, w))
		}
	}
	d, err := cl.Detail(ctx, id)
	check("detail", err)
	if can(CanFiles) {
		if len(d.Files) != 1 || d.Files[0].Size != 40000 || d.Files[0].Priority != Normal {
			t.Errorf("files %+v", d.Files)
		}
		if can(CanTrackers) && (len(d.Trackers) != 1 || d.Trackers[0].Host != "127.0.0.1") {
			t.Errorf("trackers %+v", d.Trackers)
		}
		check("high", cl.Change(ctx, id, Change{Files: map[int]int{0: High}}))
	}
	if can(CanTrackers) {
		check("trackers", cl.Change(ctx, id, Change{Trackers: []string{"http://127.0.0.2:9/announce"}}))
	}
	o := Options{}
	if can(CanLimit) {
		o.Speed = Speed{Down: 512000, Up: 256000}
	}
	if can(CanSeed) {
		o.Ratio = 2.5
	}
	o.Sequential = can(CanInOrder)
	if can(CanLimit) {
		check("options", cl.Change(ctx, id, Change{Options: &o}))
		time.Sleep(time.Second)
		if d, err = cl.Detail(ctx, id); err != nil || d.Options.Speed != o.Speed || d.Options.Ratio != o.Ratio || d.Options.Sequential != o.Sequential {
			t.Errorf("options are %+v, not %+v (%v)", d.Options, o, err)
		}
		if can(CanTrackers) && len(d.Trackers) != 2 {
			t.Errorf("trackers %+v", d.Trackers)
		}
	}
	if can(CanSpeed) {
		want := Speed{Down: 1024000, Up: 512000}
		check("speed", cl.SetSpeed(ctx, want))
		time.Sleep(time.Second)
		s, err := cl.Status(ctx)
		check("status", err)
		t.Logf("status %+v", s)
		if s.Limit.Down != want.Down || s.Limit.Up != want.Up && s.Limit.Up != 0 {
			t.Errorf("limit is %+v", s.Limit)
		}
		check("no speed limit", cl.SetSpeed(ctx, Speed{}))
		time.Sleep(time.Second)
		if s, err := cl.Status(ctx); err != nil || s.Limit != (Speed{}) {
			t.Errorf("limit is %+v, %v", s.Limit, err)
		}
	}
	if can(CanPause) {
		check("resume", cl.Pause(ctx, id, false))
		wait(t, ctx, cl, id, func(d *Download) bool { return d != nil && d.State != Paused })
	}
	if can(CanAnnounce) {
		check("announce", cl.Announce(ctx, id))
	}
	if can(CanCheck) {
		check("check", cl.Check(ctx, id))
	}
}

func wait(t *testing.T, ctx context.Context, cl Client, id string, ok func(*Download) bool) *Download {
	t.Helper()
	for {
		list, err := cl.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var found *Download
		for i := range list {
			if list[i].ID == id {
				found = &list[i]
			}
		}
		if ok(found) {
			t.Logf("%+v", found)
			return found
		}
		select {
		case <-ctx.Done():
			t.Fatalf("still %+v", found)
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// scgi does what a web server in front of rTorrent does.
func scgi(addr string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer conn.Close()
		head := fmt.Sprintf("CONTENT_LENGTH\x00%d\x00SCGI\x001\x00REQUEST_METHOD\x00POST\x00", len(body))
		fmt.Fprintf(conn, "%d:%s,%s", len(head), head, body)
		out, _ := io.ReadAll(conn)
		for i := range out {
			if i+4 <= len(out) && string(out[i:i+4]) == "\r\n\r\n" {
				out = out[i+4:]
				break
			}
		}
		w.Write(out)
	})
}
