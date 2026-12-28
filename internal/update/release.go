package update

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

	"github.com/asticore/videoplus/internal/disk"
)

// Source is where releases come from.
const Source = "https://api.github.com/repos/asticore/videoplus"

const sums = "SHA256SUMS.txt"

const (
	maxProgram = 500 << 20
	spare      = 200 << 20
)

// What can go wrong in a way the owner can fix.
var (
	ErrPrivate = errors.New("the releases cannot be read. They are private, so add a GitHub access token that may read them")
	ErrToken   = errors.New("GitHub did not accept the access token. It may have run out, so make a new one")
	ErrLimit   = errors.New("GitHub has had too many requests from this address. Try again in an hour")
)

// Release is one published version.
type Release struct {
	Version    string
	Notes      string
	Prerelease bool
	assets     map[string]string // name to address
}

// Client reads releases.
type Client struct {
	Base  string // Source, or a test server
	Token string // "" for public releases
}

// Asset is the name of the download that updates this kind of computer.
func Asset(version string) string {
	return fmt.Sprintf("videoplus-%s-update-%s-%s.gz", version, runtime.GOOS, runtime.GOARCH)
}

func (c Client) get(ctx context.Context, url, accept string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "videoplus")
	// The token only goes to the server it belongs to. Go also leaves it out
	// when a download is redirected elsewhere.
	if c.Token != "" && strings.HasPrefix(url, c.Base+"/") {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach GitHub: %w", err)
	}
	if res.StatusCode == http.StatusOK {
		return res.Body, nil
	}
	res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return nil, ErrToken
	case res.StatusCode == http.StatusTooManyRequests, res.StatusCode == http.StatusForbidden && res.Header.Get("X-RateLimit-Remaining") == "0":
		return nil, ErrLimit
	// GitHub says "not found" about what someone may not see.
	case res.StatusCode == http.StatusNotFound, res.StatusCode == http.StatusForbidden:
		return nil, ErrPrivate
	}
	return nil, fmt.Errorf("GitHub answered %d", res.StatusCode)
}

// Latest returns the newest release, or nil when there is none. Test versions
// count only with prereleases.
func (c Client) Latest(ctx context.Context, prereleases bool) (*Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, err := c.get(ctx, c.Base+"/releases?per_page=30", "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var list []struct {
		Tag        string `json:"tag_name"`
		Body       string `json:"body"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 10<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("GitHub sent something unexpected: %w", err)
	}
	var best *Release
	for _, r := range list {
		v := strings.TrimPrefix(r.Tag, "v")
		if r.Draft || !Released(v) || r.Prerelease && !prereleases || best != nil && !Newer(v, best.Version) {
			continue
		}
		best = &Release{Version: v, Notes: r.Body, Prerelease: r.Prerelease, assets: map[string]string{}}
		for _, a := range r.Assets {
			best.assets[a.Name] = a.URL
		}
	}
	return best, nil
}

// Has says whether the release can update this kind of computer.
func (r *Release) Has() bool { return r.assets[Asset(r.Version)] != "" && r.assets[sums] != "" }

func (c Client) checksum(ctx context.Context, r *Release, name string) (string, error) {
	body, err := c.get(ctx, r.assets[sums], "application/octet-stream")
	if err != nil {
		return "", err
	}
	defer body.Close()
	text, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(text)) {
		if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			return f[0], nil
		}
	}
	return "", errors.New("the release has no checksum for this download")
}

// Download fetches the program of a release, checks it, and keeps it for Ready
// to switch to.
func (c Client) Download(ctx context.Context, r *Release, data string) error {
	if !r.Has() {
		return fmt.Errorf("version %s has no update for this kind of computer. Install it with its installer", r.Version)
	}
	name := Asset(r.Version)
	want, err := c.checksum(ctx, r, name)
	if err != nil {
		return err
	}
	dir := filepath.Join(root(data), next)
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return err
	}
	if free, ok := disk.Free(dir); ok && free < spare {
		return fmt.Errorf("there is not enough space in %s", data)
	}
	body, err := c.get(ctx, r.assets[name], "application/octet-stream")
	if err != nil {
		return err
	}
	defer body.Close()
	hash := sha256.New()
	packed := io.TeeReader(io.LimitReader(body, maxProgram), hash)
	z, err := gzip.NewReader(packed)
	if err != nil {
		return errors.New("the download is damaged")
	}
	to := filepath.Join(dir, program())
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(z, maxProgram))
	if err == nil {
		_, err = io.Copy(io.Discard, packed) // the rest still counts in the checksum
	}
	if err := errors.Join(err, out.Sync(), out.Close()); err != nil {
		return fmt.Errorf("download the update: %w", err)
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), want) {
		os.Remove(to)
		return errors.New("the download does not match its checksum, so it was thrown away")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	got, err := exec.CommandContext(ctx, to, "version").Output()
	if err != nil {
		return fmt.Errorf("this computer cannot run the new program from %s: %w", dir, err)
	}
	if v := strings.TrimSpace(string(got)); v != r.Version {
		return fmt.Errorf("the download says it is version %s, not %s", v, r.Version)
	}
	return nil
}
