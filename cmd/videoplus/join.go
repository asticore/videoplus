package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"runtime"

	"github.com/asticore/videoplus/internal/config"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
	"github.com/asticore/videoplus/internal/server"
)

const joinHelp = `Usage: videoplus join [link] [options]

Connects this computer to a main Video Plus server, to share folders or to
convert files. Get the link from Settings, Computers on the main server.
Without a link or options, it opens a page to set this up. What you choose is
remembered, so later "videoplus join" is enough.

Options:
`

// join runs this program as a joined computer.
func join(ctx context.Context, args []string) error {
	link := ""
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		link, args = args[0], args[1:]
	}
	var folders []string
	fs := flag.NewFlagSet("videoplus join", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(fs.Output(), joinHelp); fs.PrintDefaults() }
	fs.Func("folder", "folder to share; repeat it for more", func(v string) error { folders = append(folders, v); return nil })
	convert := fs.Bool("convert", false, "convert files for the main server on this computer")
	changes := fs.Bool("allow-changes", false, "let converted files replace the originals in the shared folders")
	name := fs.String("name", "", "name to show on the main server (default: this computer's name)")
	page := fs.String("page", "127.0.0.1:8991", `address of the setup page on this computer, or "off"`)
	data := fs.String("data", os.Getenv("VIDEOPLUS_DATA"), "folder for settings and unfinished conversions")
	ffmpeg := fs.String("ffmpeg", os.Getenv("VIDEOPLUS_FFMPEG"), "path to ffmpeg")
	ffprobe := fs.String("ffprobe", os.Getenv("VIDEOPLUS_FFPROBE"), "path to ffprobe")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q; put the link first", fs.Arg(0))
	}
	var base []string
	if *data != "" {
		base = []string{"--data", *data}
	}
	cfg, err := config.Parse(base)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	a, err := nodes.NewAgent(cfg.DataDir, server.Version, media.New(*ffmpeg, *ffprobe), log)
	if err != nil {
		return err
	}

	// Options that were left out keep their saved value.
	now := a.Status()
	in := nodes.AgentInput{Link: link, Name: now.Name, Folders: now.Folders, Convert: now.Convert, Changes: now.Changes}
	set := link != ""
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "folder":
			in.Folders, set = folders, true
		case "convert":
			in.Convert, set = *convert, true
		case "allow-changes":
			in.Changes, set = *changes, true
		case "name":
			in.Name, set = *name, true
		}
	})
	if set {
		if err := a.Configure(in); err != nil {
			return err
		}
	}

	if *page != "off" {
		host, _, err := net.SplitHostPort(*page)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			return errors.New("the setup page only works on this computer; use an address such as 127.0.0.1:8991")
		}
		url, err := a.ServePage(ctx, *page)
		switch {
		case err != nil && !a.Status().Joined:
			return fmt.Errorf("could not open the setup page: %w", err)
		case err != nil:
			log.Warn("the setup page is not available", "error", err)
		default:
			fmt.Fprintln(os.Stderr, "Setup page for this computer:", url)
			if !a.Status().Joined {
				openBrowser(url)
			}
		}
	} else if !a.Status().Joined {
		return errors.New("add the join link from the main server")
	}
	return a.Run(ctx)
}

// openBrowser is a convenience. The address is printed as well.
func openBrowser(url string) {
	name, args := "xdg-open", []string{url}
	switch runtime.GOOS {
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		name = "open"
	}
	if cmd := exec.Command(name, args...); cmd.Start() == nil {
		go cmd.Wait()
	}
}
