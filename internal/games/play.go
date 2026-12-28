package games

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

func modified(ms int64) time.Time { return time.UnixMilli(ms) }

// EmulatorJS is fetched from the npm registry the first time a game is played.
// The version and checksums are fixed, because its code runs in the app's pages.
const emulatorVersion = "4.2.3"

var packages = map[string]string{
	"emulatorjs":       "7z3qaA4LwyurhuGvdMUDF9xJpEbxC3SNy9+E9tSaOsRo8FCS2QXam/0k/lc9kqHWRFIlLKWahNjPAStyL0rFnw==",
	"fceumm":           "XX9Vv2N/hzp0TstNMCTSppEs+sg+1lpJpPdSDuRqIO/cwdt7dUcF+WjNX1yQJLRbP5+XwcNHZ6K4BKy8CJpndQ==",
	"snes9x":           "JTe9Rv9eOuCkgkG4ILwuCZUqNcVI3m9ju1NHTTjridUlFgJSqL4DUqF/vLKN9olCpsqlJFfcCayAOoikJxefwA==",
	"gambatte":         "Oq3AJL9SKnMsNAmtAP2eN934TQts3NHeaAe0z1BO9Lx/L3xDZKLpxL+XwgcSXIrl4Sx1oXxYEUwD7JjPEQ0DGg==",
	"mgba":             "daiHzZQKEr+P9fra7j5YoEAXiyYUEtBhFQ8EAV/SeCtrkvqtayU7GQ9LYgoSgzkKSwsbNSskApqGuA9EGARYPA==",
	"beetle_vb":        "/e6qkA/spYw27qDmzxMiMW5ic36N5W1AVU3Qki8BTZGWKXDseZtNuV/zlPts9rwtTuH8k4+fsQLF+dHp905+/Q==",
	"mupen64plus_next": "HnnEXbOEpYxD7f2wUJQLxWUpEB0bT2kC56u5s7PLyj/xNI5ckQKka5+ay1QhU2fOv2BuPRwjjhlzmVJmk5e3hw==",
	"melonds":          "IjsEBNLPPbqU2GSeWEoEkOgAonK3JEyzvoYR3ucgOXu6InzDNdfuA5kP/mMh3d6DwCUbOwfnqGZuZXMTyNE2wA==",
	"genesis_plus_gx":  "D1e2XA2CPRAjfr0JurpXJgR9dePxl/xHtaE8v1T9BqD9A3DLfobIFWsWU9jCFS4NfUxCvcLdTYdY/We3QzvcTw==",
	"picodrive":        "FUxeHeJIIKi4XG+UdOoCARDjH7hV11XLb6LFUO644F7Ri08veGqMQkOJAoCP8uXGxa/JdgS7SXqc0a40+vLv2w==",
	"pcsx_rearmed":     "mMbl/NszCryFI15X5QniOqLNL7YGZ6tLP24gr5y1q2ekFOIbtc39BcVTMDEwRndNGovh2nPoCcMjB+W3fgQCog==",
	"stella2014":       "bs5az26pMrM6jswhZ5YxBXLpIwclwfdnWVbaEpip7yjJFQHactL7KYH7hVLts0JWDnfEK2lNxh4zlTfI6HAHmQ==",
	"prosystem":        "Dd+gkjtXzzO4vNRKh1AtwUL8iKveQgz3Oy+ENx7uUvpUYAoQc/UT5aDfKP5vwgJJOg6ErwDH1ShC0WW100YvZQ==",
	"a5200":            "/9yS0/MKHp/wO9iuxWfWTGUwiVNKykEOb7fEN5UM9BfIVQ1SAqep4Ji+TigmYW4weH/mASvYzON9ett3dmD6oQ==",
	"handy":            "miv2nSSVIIHFcGeEdeO7BpYKsljL1j+0an4BO7xw44s9iUp2PZnHiY1mHWUIOzf4o22VuiXd/TvHOKUGaEYMNw==",
	"virtualjaguar":    "aZ5oWVrLrXwyVByK11jgcrcdqKM4MfhDucucuBk4duO2blHB8TS8f1XYUDbz0/N44Wl5+sphc5U5IaiXgvdFQw==",
	"mednafen_pce":     "PwnQAKKxWT8m8dUscH4VX8jcClvgxgR/NkE6FxNE8qiRDyBH3Jze7+tF9+UdWLoJRBwssR5knd7o/Es9xIlU6A==",
	"mednafen_ngp":     "q/BhrhIk1+yGQ8zXPHaRXMm7Bqgu+7RkRTwbnUSlH3E/ybj8npA3SOP8tvA8TK2ceZU2F5pWdDAwp3dzR3iikg==",
	"mednafen_wswan":   "ePj0OoSTErXS171PCUsiZl3OrfPJVwupvRYFiMSzu6K2UaQjK3ESThWf8Rh1niJt1F1OQyjQENAeElSm0IcojQ==",
	"gearcoleco":       "todwg9FhUzIBe1xkut+HOKmXvwIHgLSNKwERJm2yfJMY7gx/S1MHITHWWUHL3qxSmApacEucr9nZfpuTqVcjpA==",
	"yabause":          "12JwbgwoS1l4+KbsQ0jcIU71jVhn5XgXN80/1Fc8aZE4i4sEQatYKU3dZSMBlIJZaWgRN76PEjQymASMJA9/4w==",
	"fbneo":            "54Yx8Kcq8DH42caTakws3pMUZc6UkBNqtZgg7Q04lNmWWc/W0wPGN0gHxG90xmlOFGHHtxp9QnicBb1NXMjGWg==",
}

// The npm package ships sources only, in this order.
var scripts = []string{"emulator.js", "nipplejs.js", "shaders.js", "storage.js", "gamepad.js", "GameManager.js", "socket.io.min.js", "compression.js"}

// fetch downloads one package, checks it, and unpacks what keep names.
func (s *service) fetch(ctx context.Context, name, dir string, keep func(string) (string, bool)) error {
	npm := name
	if name != "emulatorjs" {
		npm = "core-" + name
	}
	address := fmt.Sprintf("%s/@emulatorjs/%s/-/%s-%s.tgz", s.registry, npm, npm, emulatorVersion)
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", req.URL.Host, res.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dir), "download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	sum := sha512.New()
	if _, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(res.Body, 100<<20)); err != nil {
		return err
	}
	if base64.StdEncoding.EncodeToString(sum.Sum(nil)) != packages[name] {
		return errors.New("the emulator download does not match its checksum")
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	zr, err := gzip.NewReader(tmp)
	if err != nil {
		return err
	}
	staging, err := os.MkdirTemp(filepath.Dir(dir), "unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for tr := tar.NewReader(zr); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		to, ok := keep(strings.TrimPrefix(h.Name, "package/"))
		if !ok || h.Typeflag != tar.TypeReg || !fs.ValidPath(to) {
			continue
		}
		full := filepath.Join(staging, filepath.FromSlash(to))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		f, err := os.Create(full)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, io.LimitReader(tr, 100<<20))
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	// Moved into place whole, so a broken download is tried again next time.
	return os.Rename(staging, dir)
}

// installed makes sure a part of the emulator is on disk and returns its folder.
func (s *service) installed(ctx context.Context, name string) (string, error) {
	s.install.Lock()
	defer s.install.Unlock()
	dir := filepath.Join(s.emulator, name)
	if _, err := os.Stat(dir); err == nil {
		return dir, nil
	}
	keep := func(p string) (string, bool) {
		if name == "emulatorjs" {
			return strings.CutPrefix(p, "data/")
		}
		return p, strings.HasSuffix(p, "-wasm.data") || strings.HasPrefix(p, "reports/")
	}
	return dir, s.fetch(ctx, name, dir, keep)
}

func (s *service) handleEmulator(w http.ResponseWriter, r *http.Request) error {
	want := r.PathValue("path")
	// A backslash would climb out of the folder on Windows.
	if !fs.ValidPath(want) || strings.ContainsAny(want, `\:`) {
		return httpx.NotFound("That was not found.")
	}
	part, file := "emulatorjs", want
	if rest, ok := strings.CutPrefix(want, "cores/"); ok {
		base := path.Base(rest)
		core := strings.TrimSuffix(base, ".json")
		if strings.HasSuffix(base, "-wasm.data") {
			core = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(base, "-wasm.data"), "-legacy"), "-thread")
		}
		part, file = core, rest
	}
	if packages[part] == "" {
		return httpx.NotFound("That was not found.")
	}
	dir, err := s.installed(r.Context(), part)
	if err != nil {
		s.log.Error("could not get the emulator", "part", part, "error", err)
		return httpx.Unavailable("Could not download the emulator. Check that the server can reach the internet.")
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	switch file {
	case "emulator.min.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		for _, name := range scripts {
			raw, err := os.ReadFile(filepath.Join(dir, "src", name))
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(w, "%s\n;\n", raw); err != nil {
				return err
			}
		}
		return nil
	case "emulator.min.css":
		file = "emulator.css"
	}
	full := filepath.Join(dir, filepath.FromSlash(file))
	if info, err := os.Stat(full); err != nil || info.IsDir() {
		return httpx.NotFound("That was not found.")
	}
	if strings.HasSuffix(file, ".wasm") {
		w.Header().Set("Content-Type", "application/wasm")
	}
	http.ServeFile(w, r, full)
	return nil
}

type playPage struct {
	Title, Back, Core, ROM, BIOS, Save, Key string
}

func (s *service) handlePlay(w http.ResponseWriter, r *http.Request) error {
	g, err := s.game(r)
	if err != nil {
		return err
	}
	f, why := g.playFile()
	if why != "" {
		return httpx.NotFound("%s", why)
	}
	p, _ := byID(g.extra.Platform)
	base := fmt.Sprintf("/api/games/item/%d", g.ID)
	// The emulator names its save files after the game file, so give each person
	// and game their own name. Arcade sets must keep theirs.
	key := fmt.Sprintf("u%d-g%d", auth.From(r.Context()).ID, g.ID)
	name := key + strings.ToLower(path.Ext(f.Name))
	if p.id == "arcade" {
		name = f.Name
	}
	page := playPage{Title: g.Title, Back: fmt.Sprintf("/games/%d", g.ID), Core: p.core,
		ROM: base + "/rom/" + url.PathEscape(name), Save: base + "/save/", Key: key}
	if _, names := s.biosFiles(r.Context(), g); len(names) > 0 {
		page.BIOS = base + "/bios/" + url.PathEscape(names[0])
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// Nothing from outside this server may load, whatever the emulator asks for.
	w.Header().Set("Content-Security-Policy", "default-src 'self' blob: data:; script-src 'self' blob: 'unsafe-inline' 'unsafe-eval'; style-src 'self' 'unsafe-inline' blob:; frame-ancestors 'self'")
	return playTemplate.Execute(w, page)
}

var playTemplate = template.Must(template.New("play").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title>
<style>
html,body{margin:0;height:100%;background:#000;color:#fff;font:14px system-ui,sans-serif}
body{display:flex;flex-direction:column}
header{display:flex;gap:16px;align-items:center;padding:8px 12px}
header a{color:#fff;padding:8px 0}
#box{flex:1;min-height:0}
#game{width:100%;height:100%}
</style>
<header><a id="back" href="{{.Back}}">Back</a><span>{{.Title}}</span><span id="note" role="status"></span></header>
<div id="box"><div id="game"></div></div>
<script>
const saveURL = {{.Save}}, pending = 'games-unsynced:' + {{.Key}}
const note = (t) => { document.getElementById('note').textContent = t }
let last = '', sending = Promise.resolve()
async function load(kind) {
  const res = await fetch(saveURL + kind, { cache: 'no-store' })
  if (!res.ok) throw new Error('load')
  return res.status === 204 ? null : new Uint8Array(await res.arrayBuffer())
}
async function store(kind, data) {
  const res = await fetch(saveURL + kind, { method: 'PUT', body: data })
  if (!res.ok) throw new Error('store')
}
function keep(data) {
  if (!data || !data.length) return sending
  const mark = data.length + ':' + data.reduce((h, b) => (Math.imul(h, 31) + b) | 0, 0)
  if (mark === last) return sending
  localStorage.setItem(pending, '1')
  return (sending = sending.then(() => store('sram', data)).then(
    () => { last = mark; localStorage.removeItem(pending); note('') },
    () => note('Could not save to the server. It will try again.')))
}
function write(fs, path, data) {
  let dir = ''
  for (const part of path.split('/').filter(Boolean).slice(0, -1)) {
    dir += '/' + part
    if (!fs.analyzePath(dir).exists) fs.mkdir(dir)
  }
  if (fs.analyzePath(path).exists) fs.unlink(path)
  if (data) fs.writeFile(path, data)
}
window.EJS_player = '#game'
window.EJS_core = {{.Core}}
window.EJS_gameUrl = {{.ROM}}
window.EJS_biosUrl = {{.BIOS}}
window.EJS_gameName = {{.Key}}
window.EJS_pathtodata = '/api/games/emulator/'
window.EJS_threads = false
window.EJS_disableAutoLang = true
window.EJS_Buttons = { netplay: false, cacheManager: false }
window.EJS_onSaveState = async (e) => {
  try { await store('state', e.state); note('State saved.') } catch { note('Could not save the state.') }
}
window.EJS_onLoadState = async () => {
  try {
    const state = await load('state')
    if (!state) return note('There is no saved state yet.')
    window.EJS_emulator.gameManager.loadState(state)
    note('')
  } catch { note('Could not load the state.') }
}
window.EJS_onGameStart = async () => {
  const manager = window.EJS_emulator.gameManager
  let server
  try { server = await load('sram') } catch { return note('Could not load your save, so saving is off. Reload to try again.') }
  const path = manager.getSaveFilePath()
  // A save this browser could not send is newer than the server's.
  if (!localStorage.getItem(pending)) {
    const had = manager.FS.analyzePath(path).exists
    write(manager.FS, path, server)
    manager.loadSaveFiles()
    if (had || server) window.EJS_emulator.gameManager.restart()
  }
  window.EJS_emulator.on('saveSaveFiles', keep)
  setInterval(() => manager.saveSaveFiles(), 10000)
}
document.getElementById('back').addEventListener('click', async (e) => {
  const manager = window.EJS_emulator && window.EJS_emulator.gameManager
  if (!manager) return
  e.preventDefault()
  try { manager.saveSaveFiles() } catch {}
  await sending
  location.href = e.target.href
})
</script>
<script src="/api/games/emulator/loader.js"></script>
</html>
`))
