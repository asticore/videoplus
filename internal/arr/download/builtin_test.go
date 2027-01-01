package download

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/asticore/videoplus/internal/arr/indexer"
)

func local(c *torrent.ClientConfig) {
	c.ListenHost = func(string) string { return "127.0.0.1" }
	c.ListenPort = 0
	c.NoDHT, c.DisableTrackers, c.DisableUTP, c.DisableIPv6, c.NoDefaultPortForwarding = true, true, true, true, true
}

// TestBuiltin downloads a file from another client on this computer, takes it
// up again after a restart, and removes it.
func TestBuiltin(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 60*time.Second)
	defer stop()
	from := t.TempDir()
	content := bytes.Repeat([]byte("video plus "), 30000)
	if err := os.WriteFile(filepath.Join(from, "movie.mkv"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 32 << 10}
	if err := info.BuildFromFilePath(filepath.Join(from, "movie.mkv")); err != nil {
		t.Fatal(err)
	}
	var mi metainfo.MetaInfo
	var err error
	if mi.InfoBytes, err = bencode.Marshal(info); err != nil {
		t.Fatal(err)
	}
	var file bytes.Buffer
	if err := mi.Write(&file); err != nil {
		t.Fatal(err)
	}

	sc := torrent.NewDefaultClientConfig()
	local(sc)
	sc.DataDir, sc.Seed = from, true
	seeder, err := torrent.NewClient(sc)
	if err != nil {
		t.Fatal(err)
	}
	defer seeder.Close()
	st, err := seeder.AddTorrent(&mi)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.VerifyData(); err != nil {
		t.Fatal(err)
	}

	state, folder := t.TempDir(), t.TempDir()
	open := func() (*Engine, Client) {
		e := NewEngine(state, folder, slog.New(slog.DiscardHandler))
		e.configure = local
		return e, e.Client(Config{Kind: Builtin})
	}
	e, c := open()
	defer func() { e.Close() }()
	hash := mi.HashInfoBytes().HexString()
	id, err := c.Add(ctx, Add{Name: "movie", File: indexer.File{Data: file.Bytes()}, Hash: hash, SeedRatio: 5})
	if err != nil || id != hash {
		t.Fatal(id, err)
	}
	addr := seeder.ListenAddrs()[0].(*net.TCPAddr)
	e.items[hash].t.AddPeers([]torrent.PeerInfo{{Addr: addr}})

	finished := func(c Client) Download {
		for {
			list, err := c.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(list) == 1 && list[0].State == Completed {
				return list[0]
			}
			select {
			case <-ctx.Done():
				t.Fatalf("not finished: %+v", list)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	if err := c.Pause(ctx, hash, true); err != nil {
		t.Fatal(err)
	}
	if l, err := c.List(ctx); err != nil || l[0].State != Paused && l[0].State != Completed {
		t.Fatal(l, err)
	}
	if err := c.Pause(ctx, hash, false); err != nil {
		t.Fatal(err)
	}
	e.items[hash].t.AddPeers([]torrent.PeerInfo{{Addr: addr}})
	d := finished(c)
	got, err := os.ReadFile(d.Path)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatal("wrong content at", d.Path, err)
	}

	e.Close()
	seeder.Close()
	e, c = open()
	if again := finished(c); again.Path != d.Path {
		t.Fatal("moved to", again.Path)
	}
	if err := c.Remove(ctx, hash, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.Path); !os.IsNotExist(err) {
		t.Fatal("the file is still there")
	}
	if list, err := c.List(ctx); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

// TestQueue checks which downloads run, that choices survive a restart, and
// the speed limits of a schedule.
func TestQueue(t *testing.T) {
	ctx := t.Context()
	state, folder := t.TempDir(), t.TempDir()
	open := func() (*Engine, Client) {
		e := NewEngine(state, folder, slog.New(slog.DiscardHandler))
		e.configure = local
		return e, e.Client(Config{Kind: Builtin})
	}
	e, c := open()
	defer func() { e.Close() }()
	o := e.Options()
	o.Active = 1
	if err := e.SetOptions(o); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, name := range []string{"a.mkv", "b.mkv", "c.mkv"} {
		f, _ := makeTorrent(name)
		h, err := f.Hash()
		if err != nil {
			t.Fatal(err)
		}
		id, err := c.Add(ctx, Add{Name: name, File: f, Hash: h, Top: name == "c.mkv"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	look := func(want string) {
		t.Helper()
		l, err := c.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, d := range l {
			got += d.Name[:1] + ":" + string(d.State) + " "
		}
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	// The list of files arrives in the background.
	for _, id := range ids {
		<-e.items[id].t.GotInfo()
	}
	look("c:stalled a:queued b:queued ")
	for _, step := range []struct {
		do   func() error
		want string
	}{
		{func() error { return c.Order(ctx, ids[1], "top") }, "b:stalled c:queued a:queued "},
		{func() error { return c.Order(ctx, ids[1], "down") }, "c:stalled b:queued a:queued "},
		{func() error { return c.Pause(ctx, ids[2], true) }, "c:paused b:stalled a:queued "},
		{func() error { return c.Order(ctx, ids[2], "bottom") }, "b:stalled a:queued c:paused "},
	} {
		if err := step.do(); err != nil {
			t.Fatal(err)
		}
		look(step.want)
	}
	if err := c.Order(ctx, ids[0], "left"); err == nil {
		t.Error("a direction that does not exist was taken")
	}
	if err := c.Change(ctx, ids[0], Change{Files: map[int]int{0: Skip}}); err == nil {
		t.Error("a download without files was allowed")
	}
	want := Options{Speed: Speed{Down: 5000, Up: 6000}, Ratio: 3, Hours: 7, Sequential: true}
	if err := c.Change(ctx, ids[0], Change{Files: map[int]int{0: High}, Trackers: []string{"https://tracker.example/secret/announce"}, Options: &want}); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e, c = open()
	if _, err := c.List(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		<-e.items[id].t.GotInfo()
	}
	look("b:stalled a:queued c:paused ")
	d, err := c.Detail(ctx, ids[0])
	if err != nil || d.Options != want || len(d.Files) != 1 || d.Files[0].Priority != High {
		t.Fatalf("%+v %v", d, err)
	}
	if len(d.Trackers) != 2 || d.Trackers[1].Host != "tracker.example" {
		t.Errorf("trackers %+v", d.Trackers)
	}
	if err := c.SetSpeed(ctx, Speed{Down: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if s, err := c.Status(ctx); err != nil || s.Limit.Down != 1<<20 || s.Free == 0 {
		t.Errorf("%+v %v", s, err)
	}
	if got := int64(e.down.Limit()); got != 1<<20 {
		t.Errorf("the limit in use is %d", got)
	}

	o = EngineDefaults()
	o.Scheduled, o.Limit, o.Other = true, Speed{Down: 1}, Speed{Down: 2}
	o.From, o.To, o.Days = 22*60, 6*60, []int{5} // Friday night
	for _, x := range []struct {
		at   string
		want int64
	}{{"2027-01-01 23:00", 2}, {"2027-01-02 05:59", 2}, {"2027-01-02 06:00", 1}, {"2027-01-02 23:00", 1}, {"2027-01-01 05:00", 1}} {
		at, err := time.ParseInLocation("2006-01-02 15:04", x.at, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		if got := o.speed(at).Down; got != x.want {
			t.Errorf("at %s the limit is %d", x.at, got)
		}
	}
}

// TestFolder hands a file over and finds the finished download.
func TestFolder(t *testing.T) {
	rest = 200 * time.Millisecond
	ctx, in, out := t.Context(), t.TempDir(), t.TempDir()
	c, err := Open(Config{Kind: "folder", Folder: in, Watch: out})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	f, data := makeTorrent("Inner Name.mkv")
	id, err := c.Add(ctx, Add{Name: "Some: Release/Name", File: f})
	if err != nil || id != "Some Release Name" {
		t.Fatal(id, err)
	}
	if _, err := os.Stat(filepath.Join(in, id+".torrent")); err != nil {
		t.Fatal(err)
	}
	state := func() Download {
		t.Helper()
		l, err := c.List(ctx)
		if err != nil || len(l) != 1 {
			t.Fatal(l, err)
		}
		return l[0]
	}
	if d := state(); d.State != Downloading {
		t.Fatalf("%+v", d)
	}
	if err := os.WriteFile(filepath.Join(out, "Inner Name.mkv"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if d := state(); d.State != Downloading {
		t.Fatalf("a file that just changed counts as finished: %+v", d)
	}
	time.Sleep(2 * rest)
	if d := state(); d.State != Completed || d.Path != filepath.Join(out, "Inner Name.mkv") {
		t.Fatalf("%+v", d)
	}
	if err := c.Remove(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "Inner Name.mkv")); err != nil {
		t.Error("the download was deleted unasked")
	}
	if l, err := c.List(ctx); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
}
