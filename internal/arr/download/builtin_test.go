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
