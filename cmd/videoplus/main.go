// Command videoplus is the whole server in one program.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	_ "github.com/asticore/videoplus/internal/all"
	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/logbuf"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/module"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/server"
	"github.com/asticore/videoplus/internal/update"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println(server.Version)
		return
	}
	start, args := launch, os.Args[1:]
	if len(args) > 0 && args[0] == "join" {
		start, args = join, args[1:]
	}
	if handled, err := serveAsService(func(ctx context.Context) error { return start(ctx, args) }); handled || err != nil {
		if err != nil {
			fmt.Fprintln(os.Stderr, "Video Plus could not run as a service:", err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := start(ctx, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "Video Plus could not start:", err)
		os.Exit(1)
	}
}

// launch starts the server: this program, or a newer one that it downloaded.
func launch(ctx context.Context, args []string) error {
	return update.Launch(ctx, server.Version, args, run, func(err error) bool { return errors.Is(err, server.ErrUpdate) })
}

func run(ctx context.Context, args []string) error {
	cfg, err := config.Parse(args)
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if cfg.Debug {
		level = slog.LevelDebug
	}
	log := slog.New(logbuf.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	// The first-run page can switch between being a main server and belonging to
	// another one, so this can go round more than once.
	for ctx.Err() == nil {
		a, err := nodes.NewAgent(cfg.DataDir, server.Version, media.New(cfg.FFmpeg, cfg.FFprobe), log)
		if err != nil {
			return err
		}
		s, err := server.New(ctx, cfg, log, module.All())
		if err != nil {
			return err
		}
		if a.Status().Joined {
			first, err := s.NeedsSetup(ctx)
			if err != nil {
				return errors.Join(err, s.Close())
			}
			if first {
				if err := errors.Join(s.Close(), a.Serve(ctx, cfg.Addr)); err != nil {
					return err
				}
				continue
			}
			log.Warn("this computer has its own accounts, so it does not connect to the other server in joined.json")
		}
		if err := errors.Join(s.Run(ctx), s.Close()); !errors.Is(err, server.ErrJoined) && !errors.Is(err, server.ErrRestart) {
			return err
		}
	}
	return nil
}
