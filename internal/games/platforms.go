package games

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/asticore/videoplus/internal/library"
)

type platform struct {
	id, name string
	core     string   // EmulatorJS core, or "" when it cannot play in a browser
	exts     []string // extensions that name this platform on their own
	shared   []string // extensions that only count inside this platform's folder
	aliases  []string // folder names, beside id and name
	libretro string   // folder on the libretro thumbnail server
	igdb     int
}

var platforms = []platform{
	{id: "nes", name: "Nintendo", core: "fceumm", exts: []string{".nes", ".fds", ".unf"}, aliases: []string{"famicom"}, libretro: "Nintendo - Nintendo Entertainment System", igdb: 18},
	{id: "snes", name: "Super Nintendo", core: "snes9x", exts: []string{".sfc", ".smc"}, aliases: []string{"super famicom", "superfamicom"}, libretro: "Nintendo - Super Nintendo Entertainment System", igdb: 19},
	{id: "n64", name: "Nintendo 64", core: "mupen64plus_next", exts: []string{".n64", ".z64", ".v64"}, libretro: "Nintendo - Nintendo 64", igdb: 4},
	{id: "gb", name: "Game Boy", core: "gambatte", exts: []string{".gb"}, aliases: []string{"gameboy"}, libretro: "Nintendo - Game Boy", igdb: 33},
	{id: "gbc", name: "Game Boy Color", core: "gambatte", exts: []string{".gbc"}, libretro: "Nintendo - Game Boy Color", igdb: 22},
	{id: "gba", name: "Game Boy Advance", core: "mgba", exts: []string{".gba"}, libretro: "Nintendo - Game Boy Advance", igdb: 24},
	{id: "nds", name: "Nintendo DS", core: "melonds", exts: []string{".nds"}, aliases: []string{"ds"}, libretro: "Nintendo - Nintendo DS", igdb: 20},
	{id: "vb", name: "Virtual Boy", core: "beetle_vb", exts: []string{".vb"}, aliases: []string{"virtualboy"}, libretro: "Nintendo - Virtual Boy", igdb: 87},
	{id: "genesis", name: "Mega Drive", core: "genesis_plus_gx", exts: []string{".md", ".gen", ".smd"}, shared: []string{".bin"}, aliases: []string{"megadrive", "sega genesis", "md"}, libretro: "Sega - Mega Drive - Genesis", igdb: 29},
	{id: "sms", name: "Master System", core: "genesis_plus_gx", exts: []string{".sms"}, aliases: []string{"mastersystem"}, libretro: "Sega - Master System - Mark III", igdb: 64},
	{id: "gamegear", name: "Game Gear", core: "genesis_plus_gx", exts: []string{".gg"}, aliases: []string{"gg"}, libretro: "Sega - Game Gear", igdb: 35},
	{id: "32x", name: "Sega 32X", core: "picodrive", exts: []string{".32x"}, aliases: []string{"sega32x"}, libretro: "Sega - 32X", igdb: 30},
	{id: "segacd", name: "Sega CD", core: "genesis_plus_gx", shared: []string{".chd", ".cue", ".iso", ".m3u"}, aliases: []string{"mega cd", "megacd"}, libretro: "Sega - Mega-CD - Sega CD", igdb: 78},
	{id: "saturn", name: "Saturn", core: "yabause", shared: []string{".chd", ".cue", ".iso", ".m3u"}, aliases: []string{"sega saturn"}, libretro: "Sega - Saturn", igdb: 32},
	{id: "psx", name: "PlayStation", core: "pcsx_rearmed", exts: []string{".pbp"}, shared: []string{".chd", ".cue", ".iso", ".m3u"}, aliases: []string{"ps1", "ps", "psone"}, libretro: "Sony - PlayStation", igdb: 7},
	{id: "atari2600", name: "Atari 2600", core: "stella2014", exts: []string{".a26"}, shared: []string{".bin"}, libretro: "Atari - 2600", igdb: 59},
	{id: "atari5200", name: "Atari 5200", core: "a5200", exts: []string{".a52"}, shared: []string{".bin"}, libretro: "Atari - 5200", igdb: 66},
	{id: "atari7800", name: "Atari 7800", core: "prosystem", exts: []string{".a78"}, shared: []string{".bin"}, libretro: "Atari - 7800", igdb: 60},
	{id: "lynx", name: "Atari Lynx", core: "handy", exts: []string{".lnx"}, libretro: "Atari - Lynx", igdb: 61},
	{id: "jaguar", name: "Atari Jaguar", core: "virtualjaguar", exts: []string{".j64", ".jag"}, libretro: "Atari - Jaguar", igdb: 62},
	{id: "pce", name: "PC Engine", core: "mednafen_pce", exts: []string{".pce"}, aliases: []string{"turbografx", "turbografx 16", "tg16", "pcengine"}, libretro: "NEC - PC Engine - TurboGrafx 16", igdb: 86},
	{id: "ngp", name: "Neo Geo Pocket", core: "mednafen_ngp", exts: []string{".ngp", ".ngc"}, libretro: "SNK - Neo Geo Pocket", igdb: 119},
	{id: "wonderswan", name: "WonderSwan", core: "mednafen_wswan", exts: []string{".ws", ".wsc"}, aliases: []string{"ws"}, libretro: "Bandai - WonderSwan", igdb: 57},
	{id: "coleco", name: "ColecoVision", core: "gearcoleco", exts: []string{".col"}, aliases: []string{"colecovision"}, libretro: "Coleco - ColecoVision", igdb: 68},
	{id: "arcade", name: "Arcade", core: "fbneo", aliases: []string{"fbneo", "mame"}, libretro: "FBNeo - Arcade Games", igdb: 52},
	{id: "ps2", name: "PlayStation 2", shared: []string{".chd", ".iso", ".cue"}, libretro: "Sony - PlayStation 2", igdb: 8},
	{id: "psp", name: "PSP", exts: []string{".cso"}, shared: []string{".chd", ".iso", ".pbp"}, libretro: "Sony - PlayStation Portable", igdb: 38},
	{id: "gamecube", name: "GameCube", exts: []string{".gcm", ".rvz"}, shared: []string{".iso"}, libretro: "Nintendo - GameCube", igdb: 21},
	{id: "wii", name: "Wii", exts: []string{".wbfs"}, shared: []string{".iso", ".rvz"}, libretro: "Nintendo - Wii", igdb: 5},
	{id: "switch", name: "Switch", exts: []string{".nsp", ".xci"}, igdb: 130},
	{id: "pc", name: "PC", shared: []string{".exe", ".iso", ".lnk"}, aliases: []string{"windows"}, igdb: 6},
}

// archives hold a game for any platform, so they count only inside its folder.
var archives = []string{".zip", ".7z"}

func byID(id string) (platform, bool) {
	for _, p := range platforms {
		if p.id == id {
			return p, true
		}
	}
	return platform{}, false
}

func extensions() []string {
	out := slices.Clone(archives)
	for _, p := range platforms {
		for _, e := range slices.Concat(p.exts, p.shared) {
			if !slices.Contains(out, e) {
				out = append(out, e)
			}
		}
	}
	return out
}

func plain(s string) string {
	return strings.NewReplacer(" ", "", "-", "", "_", "").Replace(strings.ToLower(s))
}

func byFolder(name string) (platform, bool) {
	want := plain(name)
	for _, p := range platforms {
		if want == p.id || want == plain(p.name) || slices.ContainsFunc(p.aliases, func(a string) bool { return plain(a) == want }) {
			return p, true
		}
	}
	return platform{}, false
}

var tags = regexp.MustCompile(`\s*(\([^)]*\)|\[[^\]]*\])`)

// title turns "Legend of Zelda, The (USA) [!].sfc" into "The Legend of Zelda".
func title(stem string) string {
	t := strings.TrimSpace(tags.ReplaceAllString(strings.ReplaceAll(stem, "_", " "), ""))
	for _, article := range []string{"The", "A", "An"} {
		head, tail, found := strings.Cut(t, ", "+article)
		if found && (tail == "" || strings.HasPrefix(tail, " - ")) {
			return article + " " + head + tail
		}
	}
	return t
}

type extra struct {
	Platform string `json:"platform"`
	File     string `json:"file"` // name without its extension, as thumbnail servers know it
}

// identify names the platform from the nearest folder that names one, and
// otherwise from the extension. A "bios" folder holds no games.
func identify(f library.File) (library.Placement, bool) {
	parts := strings.Split(f.Rel, "/")
	file := parts[len(parts)-1]
	ext := strings.ToLower(path.Ext(file))
	var p platform
	named := false
	for i := len(parts) - 2; i >= 0; i-- {
		if strings.EqualFold(parts[i], "bios") {
			return library.Placement{}, false
		}
		if !named {
			p, named = byFolder(parts[i])
		}
	}
	// The library folder may itself be a platform's folder.
	if !named {
		p, named = byFolder(path.Base(strings.ReplaceAll(f.Root, `\`, "/")))
	}
	ok := named && (slices.Contains(p.exts, ext) || slices.Contains(p.shared, ext) || slices.Contains(archives, ext))
	if !ok {
		for _, c := range platforms {
			if slices.Contains(c.exts, ext) {
				p, ok = c, true
				break
			}
		}
	}
	stem := strings.TrimSuffix(file, path.Ext(file))
	name := title(stem)
	if !ok || name == "" {
		return library.Placement{}, false
	}
	raw, err := json.Marshal(extra{p.id, stem})
	if err != nil {
		return library.Placement{}, false
	}
	sp := library.Spec{Type: "game", Key: p.id + "/" + library.SortTitle(name), Title: name, Extra: raw}
	dir := path.Dir(f.Rel)
	if dir == "." {
		dir = ""
	}
	for _, s := range f.Siblings(dir) {
		e := strings.ToLower(path.Ext(s))
		if (e == ".jpg" || e == ".png") && strings.EqualFold(strings.TrimSuffix(s, path.Ext(s)), stem) {
			sp.Images = map[string]string{"poster": path.Join(dir, s)}
		}
	}
	return library.Placement{Items: []library.Spec{sp}}, true
}
