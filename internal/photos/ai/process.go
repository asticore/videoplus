// Package ai looks at photos: who and what is in them, and which text. It runs
// in its own process, so its memory is given back as soon as the work is done,
// and a problem in it cannot stop the server. The same process can run on
// another, faster computer.
package ai

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"
)

// Command is the first argument that turns Video Plus into this process:
//
//	videoplus photos-ai --addr :8097 --key <a long password>
const Command = "photos-ai"

// KeyVariable carries the key, so that it does not show up in process lists.
const KeyVariable = "VIDEOPLUS_AI_KEY"

func init() {
	if len(os.Args) > 1 && os.Args[1] == Command {
		if err := run(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func run(args []string) error {
	set := flag.NewFlagSet(Command, flag.ExitOnError)
	home, _ := os.UserCacheDir()
	dir := set.String("dir", filepath.Join(home, "videoplus-photos-ai"), "folder for the AI models")
	addr := set.String("addr", ":8097", "address to listen on")
	key := set.String("key", os.Getenv(KeyVariable), "password that the main computer sends")
	gpu := set.Bool("gpu", HasGPU(), "use the graphics card")
	child := set.Bool("child", false, "started by Video Plus itself")
	if err := set.Parse(args); err != nil {
		return err
	}
	if len(*key) < 12 {
		return errors.New("choose a --key of at least 12 characters, and enter the same one in Video Plus")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if !*child && !Installed(*dir, *gpu) {
		last := -1
		if err := Install(ctx, *dir, *gpu, func(done, total int64) {
			if p := int(done * 100 / total); p/10 != last/10 {
				last = p
				fmt.Printf("Downloading the AI models: %d%%\n", p)
			}
		}); err != nil {
			return err
		}
	}
	lowPriority()
	eng, err := open(*dir, *gpu)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	if *child {
		// The parent holds the other end of stdin, so this ends when it does.
		go func() {
			io.Copy(io.Discard, os.Stdin)
			os.Exit(0)
		}()
		fmt.Println(l.Addr())
	} else {
		fmt.Printf("Ready on %s. Enter this computer's address in Video Plus, under Settings, Photos.\n", l.Addr())
	}
	srv := &http.Server{Handler: handler(eng, *key), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 5 * time.Minute}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Result is what a picture shows.
type Result struct {
	Vector []byte `json:"vector"` // what it is about, to compare with a text
	Tags   []Tag  `json:"tags"`
	Faces  []Face `json:"faces"`
	Words  string `json:"words"`
}

type Tag struct {
	Name  string  `json:"name"`
	Score float64 `json:"score"`
}

// Face is where a face is, as parts of the picture's width and height.
type Face struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	W      float64 `json:"w"`
	H      float64 `json:"h"`
	Score  float64 `json:"score"`
	Vector []byte  `json:"vector"`
}

// Health says that the process works.
type Health struct {
	Version int  `json:"version"`
	GPU     bool `json:"gpu"`
}

// Version goes up when results change so much that photos need another look.
const Version = 1

func handler(e *engine, key string) http.Handler {
	mux := http.NewServeMux()
	send := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { send(w, Health{Version, e.gpu}, nil) })
	mux.HandleFunc("POST /analyze", func(w http.ResponseWriter, r *http.Request) {
		res, err := e.analyze(http.MaxBytesReader(w, r.Body, 20<<20))
		send(w, res, err)
	})
	mux.HandleFunc("POST /text", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
		if err != nil {
			send(w, nil, err)
			return
		}
		v, err := e.text(string(raw))
		if err != nil {
			send(w, nil, err)
			return
		}
		send(w, Result{Vector: pack(v)}, nil)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+key)) != 1 {
			http.Error(w, "wrong key", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
