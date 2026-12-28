// Package config resolves where Video Plus keeps its data and how it listens.
package config

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// DefaultAddr is the address the server listens on unless told otherwise.
const DefaultAddr = ":8990"

// Config holds the few settings that must be known before the database opens.
// Everything else lives in the database and is edited in the web app.
type Config struct {
	DataDir string
	Addr    string
	FFmpeg  string
	FFprobe string
	Debug   bool
}

// Parse reads flags, then environment variables, then platform defaults.
func Parse(args []string) (Config, error) {
	var c Config
	fs := flag.NewFlagSet("videoplus", flag.ContinueOnError)
	fs.StringVar(&c.DataDir, "data", os.Getenv("VIDEOPLUS_DATA"), "folder for the database and cache")
	fs.StringVar(&c.Addr, "addr", envOr("VIDEOPLUS_ADDR", DefaultAddr), "address to listen on")
	fs.StringVar(&c.FFmpeg, "ffmpeg", os.Getenv("VIDEOPLUS_FFMPEG"), "path to ffmpeg")
	fs.StringVar(&c.FFprobe, "ffprobe", os.Getenv("VIDEOPLUS_FFPROBE"), "path to ffprobe")
	fs.BoolVar(&c.Debug, "debug", os.Getenv("VIDEOPLUS_DEBUG") == "1", "log more detail")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if fs.NArg() > 0 {
		return c, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if c.DataDir == "" {
		dir, err := defaultDataDir()
		if err != nil {
			return c, err
		}
		c.DataDir = dir
	}
	abs, err := filepath.Abs(c.DataDir)
	if err != nil {
		return c, err
	}
	c.DataDir = abs
	return c, nil
}

// CacheDir is safe to delete while the server is stopped.
func (c Config) CacheDir() string { return filepath.Join(c.DataDir, "cache") }

// DBPath is the single database file.
func (c Config) DBPath() string { return filepath.Join(c.DataDir, "videoplus.db") }

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func defaultDataDir() (string, error) {
	if runtime.GOOS == "windows" {
		if p := os.Getenv("ProgramData"); p != "" {
			return filepath.Join(p, "VideoPlus"), nil
		}
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", errors.New("could not find a data folder; pass --data")
	}
	return filepath.Join(base, "videoplus"), nil
}
