package youtube

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// tools installs yt-dlp and Deno into the data folder and keeps them current,
// independently of Video Plus itself. YouTube changes often, so an old yt-dlp
// stops working.
type tools struct {
	dir     string
	ytBase  string // where releases come from, changed by tests
	denoURL string
	client  *http.Client
}

const toolsCheckEvery = 24 * time.Hour

func newTools(dir string) *tools {
	return &tools{
		dir:     dir,
		ytBase:  "https://github.com/yt-dlp/yt-dlp/releases/latest/download/",
		denoURL: "https://github.com/denoland/deno/releases/latest/download/",
		client:  &http.Client{},
	}
}

type platform struct{ ytdlp, deno string }

// assets names the release files for a computer.
func assets(goos, goarch string, musl bool) (platform, error) {
	p, ok := map[string]platform{
		"linux/amd64":   {"yt-dlp_linux", "deno-x86_64-unknown-linux-gnu.zip"},
		"linux/arm64":   {"yt-dlp_linux_aarch64", "deno-aarch64-unknown-linux-gnu.zip"},
		"darwin/amd64":  {"yt-dlp_macos", "deno-x86_64-apple-darwin.zip"},
		"darwin/arm64":  {"yt-dlp_macos", "deno-aarch64-apple-darwin.zip"},
		"windows/amd64": {"yt-dlp.exe", "deno-x86_64-pc-windows-msvc.zip"},
		"windows/arm64": {"yt-dlp_arm64.exe", "deno-aarch64-pc-windows-msvc.zip"},
	}[goos+"/"+goarch]
	if !ok || musl {
		return p, errors.New("YouTube downloads are not available on this kind of computer. Watching still works")
	}
	return p, nil
}

func muslSystem() bool {
	_, err := os.Stat("/etc/alpine-release")
	return runtime.GOOS == "linux" && err == nil
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func (t *tools) ytdlp() string { return filepath.Join(t.dir, "bin", exe("yt-dlp")) }
func (t *tools) deno() string  { return filepath.Join(t.dir, "bin", exe("deno")) }

func (t *tools) installed() bool {
	for _, p := range []string{t.ytdlp(), t.deno()} {
		if _, err := os.Stat(p); err != nil {
			return false
		}
	}
	return true
}

func (t *tools) due() bool {
	st, err := os.Stat(filepath.Join(t.dir, "checked"))
	return !t.installed() || err != nil || time.Since(st.ModTime()) > toolsCheckEvery
}

// update installs what is missing or has a newer release.
func (t *tools) update(ctx context.Context) error {
	p, err := assets(runtime.GOOS, runtime.GOARCH, muslSystem())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if err := os.MkdirAll(filepath.Join(t.dir, "bin"), 0o755); err != nil {
		return err
	}
	if err := t.install(ctx, t.ytBase, p.ytdlp, "SHA2-256SUMS", t.ytdlp(), ""); err != nil {
		return fmt.Errorf("install yt-dlp: %w", err)
	}
	if err := t.install(ctx, t.denoURL, p.deno, p.deno+".sha256sum", t.deno(), exe("deno")); err != nil {
		return fmt.Errorf("install Deno: %w", err)
	}
	return os.WriteFile(filepath.Join(t.dir, "checked"), nil, 0o644)
}

// checksum finds the SHA-256 of asset in a release's checksum file. Deno writes
// its Windows files in a different layout from the rest.
func checksum(sums, asset string) (string, error) {
	single := strings.Contains(sums, "Hash")
	for line := range strings.Lines(sums) {
		f := strings.Fields(line)
		for _, v := range f {
			if len(v) != 64 {
				continue
			}
			if _, err := hex.DecodeString(v); err == nil && (single || strings.TrimPrefix(f[len(f)-1], "*") == asset) {
				return strings.ToLower(v), nil
			}
		}
	}
	return "", fmt.Errorf("no checksum for %s", asset)
}

func (t *tools) get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	res, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s answered %d", req.URL.Host, res.StatusCode)
	}
	return res.Body, nil
}

// install puts the asset at dest. With inside set, the asset is a zip and that
// file is taken out of it.
func (t *tools) install(ctx context.Context, base, asset, sumsName, dest, inside string) error {
	body, err := t.get(ctx, base+sumsName)
	if err != nil {
		return err
	}
	sums, err := io.ReadAll(io.LimitReader(body, 1<<20))
	body.Close()
	if err != nil {
		return err
	}
	want, err := checksum(string(sums), asset)
	if err != nil {
		return err
	}
	have, _ := os.ReadFile(dest + ".sha256")
	if _, err := os.Stat(dest); err == nil && string(have) == want {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), "download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	body, err = t.get(ctx, base+asset)
	if err != nil {
		return err
	}
	defer body.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), body); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return errors.New("the download was damaged, so it was not installed")
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	from := tmp.Name()
	if inside != "" {
		from = dest + ".new"
		defer os.Remove(from)
		if err := unzipOne(tmp.Name(), inside, from); err != nil {
			return err
		}
	}
	if err := os.Chmod(from, 0o755); err != nil {
		return err
	}
	if err := os.Rename(from, dest); err != nil {
		return err
	}
	return os.WriteFile(dest+".sha256", []byte(want), 0o644)
}

func unzipOne(archive, name, dest string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	in, err := z.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

// version returns what a tool says about itself, or "" when it cannot run.
func version(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimPrefix(first, "deno ")
}
