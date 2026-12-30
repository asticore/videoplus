package convert

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/asticore/videoplus/internal/httpx"
	"github.com/asticore/videoplus/internal/media"
)

// Options say what a converted file should be like.
type Options struct {
	Codec     string `json:"codec"`     // hevc, av1, h264, or copy to leave the picture alone
	Container string `json:"container"` // mkv, mp4, or any to keep mkv and mp4 as they are
	Quality   string `json:"quality"`   // high, balanced, small
	MaxHeight int    `json:"maxHeight"` // 0 keeps the size
	// MaxGBPerHour is a size limit. 0 means none.
	MaxGBPerHour float64 `json:"maxGBPerHour"`
	HDR          string  `json:"hdr"`   // skip leaves HDR files alone, keep, sdr
	Audio        string  `json:"audio"` // keep, aac, opus
	MaxChannels  int     `json:"maxChannels"`
	// Languages are two-letter codes. Empty keeps every track. Tracks without a
	// language are always kept, and so is all sound when nothing matches.
	AudioLanguages    []string `json:"audioLanguages"`
	Subtitles         string   `json:"subtitles"` // keep, none
	SubtitleLanguages []string `json:"subtitleLanguages"`
	// MinSaving is how many percent smaller a new file must be to be used.
	MinSaving int `json:"minSaving"`
	// AnySize uses the new file even when it is bigger.
	AnySize bool `json:"anySize"`
}

// Step is one line of a flow: when every condition is true, do something.
type Step struct {
	When []Condition `json:"when"`
	// Do is skip, or the name of an option to set to Value: codec, quality,
	// maxHeight, maxGBPerHour, hdr, audio, maxChannels, container.
	Do    string `json:"do"`
	Value string `json:"value"`
}

type Condition struct {
	Field string `json:"field"` // codec, height, sizeGB, gbPerHour, minutes, hdr, container, audioCodec, channels, name
	Op    string `json:"op"`    // is, not, over, under, contains
	Value string `json:"value"`
}

// Rule is what happens to the files of one library.
type Rule struct {
	Preset string `json:"preset"`
	// Auto converts files as they arrive. Without it, only when asked.
	Auto bool `json:"auto"`
	// KeepBoth saves the new file next to the original as a second version.
	KeepBoth bool `json:"keepBoth"`
	// AutoReplace swaps the new file in by itself. Without it, the original is
	// only replaced after someone has seen the new size and agreed.
	AutoReplace bool `json:"autoReplace"`
	Options
	Steps []Step `json:"steps"`
	// TdarrLibrary sends new files to this Tdarr library instead.
	TdarrLibrary string `json:"tdarrLibrary"`
}

// Preset is a ready-made rule.
type Preset struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Options     Options `json:"options"`
}

var presets = []Preset{
	{"save-space", "Save space", "Makes files much smaller with little visible difference. Keeps all sound and subtitle tracks. Plays on most TVs, phones and computers from the last few years.",
		Options{Codec: "hevc", Container: "any", Quality: "balanced", HDR: "skip", Audio: "keep", Subtitles: "keep", MinSaving: 10}},
	{"smallest", "Smallest files", "Uses AV1, the most efficient format, and compresses the sound too. Takes the longest, and older devices need the server to convert it back while playing.",
		Options{Codec: "av1", Container: "mkv", Quality: "small", HDR: "skip", Audio: "opus", Subtitles: "keep", MinSaving: 15}},
	{"plays-everywhere", "Plays everywhere", "Makes files that play on almost anything without converting while you watch. Files can get bigger, and are at most 1080p.",
		Options{Codec: "h264", Container: "mp4", Quality: "balanced", MaxHeight: 1080, HDR: "sdr", Audio: "aac", MaxChannels: 2, Subtitles: "keep", AnySize: true}},
}

func defaultRule() Rule {
	return Rule{Preset: presets[0].ID, Options: presets[0].Options, Steps: []Step{}}.clean()
}

// clean makes empty lists show as [] in JSON.
func (r Rule) clean() Rule {
	r.AudioLanguages, r.SubtitleLanguages = codes(r.AudioLanguages), codes(r.SubtitleLanguages)
	if r.Steps == nil {
		r.Steps = []Step{}
	}
	return r
}

func codes(in []string) []string {
	out := []string{}
	for _, l := range in {
		if l = langCode(l); l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// key changes when the outcome could, so files are looked at again after a
// real change to a rule and not after switching Auto on.
func (r Rule) key() string {
	r.Auto, r.AutoReplace, r.Preset, r.TdarrLibrary = false, false, "", ""
	raw, _ := json.Marshal(r.clean())
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

var choices = map[string][]string{
	"codec": {"hevc", "av1", "h264", "copy"}, "container": {"any", "mkv", "mp4"}, "quality": {"high", "balanced", "small"},
	"hdr": {"skip", "keep", "sdr"}, "audio": {"keep", "aac", "opus"}, "subtitles": {"keep", "none"},
}

func (o Options) check() error {
	for _, c := range []struct{ name, label, value string }{
		{"codec", "video format", o.Codec}, {"container", "file type", o.Container}, {"quality", "quality", o.Quality},
		{"hdr", "HDR", o.HDR}, {"audio", "sound", o.Audio}, {"subtitles", "subtitle", o.Subtitles},
	} {
		if !slices.Contains(choices[c.name], c.value) {
			return httpx.BadRequest("%q is not a %s choice.", c.value, c.label)
		}
	}
	switch {
	case o.MaxHeight != 0 && (o.MaxHeight < 240 || o.MaxHeight > 4320):
		return httpx.BadRequest("The largest picture height must be between 240 and 4320.")
	case o.MaxGBPerHour != 0 && (o.MaxGBPerHour < 0.05 || o.MaxGBPerHour > 100):
		return httpx.BadRequest("The size limit must be between 0.05 and 100 GB per hour.")
	case o.MaxChannels < 0 || o.MaxChannels > 8:
		return httpx.BadRequest("The number of sound channels must be 8 or fewer.")
	case o.MinSaving < 0 || o.MinSaving > 90:
		return httpx.BadRequest("The smallest saving must be between 0 and 90 percent.")
	case o.Audio == "opus" && o.Container == "mp4":
		return httpx.BadRequest("Opus sound does not play reliably in MP4 files. Choose MKV or another sound format.")
	case o.Codec == "h264" && o.HDR == "keep":
		return httpx.BadRequest("H.264 cannot keep HDR. Convert it to normal colour, or leave HDR files alone.")
	}
	return nil
}

var fields = map[string]bool{ // true for numbers
	"codec": false, "container": false, "audioCodec": false, "name": false, "hdr": false,
	"height": true, "sizeGB": true, "gbPerHour": true, "minutes": true, "channels": true,
}

func (r Rule) check() error {
	if err := r.Options.check(); err != nil {
		return err
	}
	if len(r.Steps) > 50 {
		return httpx.BadRequest("A flow can have at most 50 steps.")
	}
	for i, s := range r.Steps {
		for _, c := range s.When {
			number, ok := fields[c.Field]
			if !ok {
				return httpx.BadRequest("Step %d checks something unknown: %q.", i+1, c.Field)
			}
			switch c.Op {
			case "over", "under":
				if _, err := strconv.ParseFloat(c.Value, 64); err != nil || !number {
					return httpx.BadRequest("Step %d needs a number to compare with.", i+1)
				}
			case "is", "not", "contains":
				if c.Value == "" {
					return httpx.BadRequest("Step %d is missing a value.", i+1)
				}
			default:
				return httpx.BadRequest("Step %d compares in an unknown way: %q.", i+1, c.Op)
			}
		}
		if s.Do == "skip" {
			continue
		}
		o := r.Options
		if err := o.set(s.Do, s.Value); err != nil {
			return httpx.BadRequest("Step %d: %v", i+1, err)
		}
		// Only this one value is checked. Combinations are checked per file.
		if want, ok := choices[s.Do]; ok && !slices.Contains(want, s.Value) {
			return httpx.BadRequest("Step %d: %q is not a choice for %s.", i+1, s.Value, s.Do)
		}
	}
	return nil
}

func (o *Options) set(name, value string) error {
	text := map[string]*string{"codec": &o.Codec, "container": &o.Container, "quality": &o.Quality, "hdr": &o.HDR, "audio": &o.Audio}
	if p := text[name]; p != nil {
		*p = value
		return nil
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return fmt.Errorf("%q is not a number", value)
	}
	switch name {
	case "maxHeight":
		o.MaxHeight = int(n)
	case "maxChannels":
		o.MaxChannels = int(n)
	case "maxGBPerHour":
		o.MaxGBPerHour = n
	default:
		return fmt.Errorf("%q cannot be set", name)
	}
	return nil
}

func (c Condition) matches(p media.Probe, size int64, rel string) bool {
	num, text := 0.0, ""
	hours := float64(p.DurationMs) / 3.6e6
	v := p.Video
	switch c.Field {
	case "codec":
		text = v.Codec
	case "container":
		text = p.Container
	case "name":
		text = rel
	case "hdr":
		text = "no"
		if v.HDR {
			text = "yes"
		}
	case "audioCodec":
		if len(p.Audio) > 0 {
			text = p.Audio[0].Codec
		}
	case "height":
		num = float64(v.Height)
	case "sizeGB":
		num = float64(size) / 1e9
	case "gbPerHour":
		if hours > 0 {
			num = float64(size) / 1e9 / hours
		}
	case "minutes":
		num = hours * 60
	case "channels":
		if len(p.Audio) > 0 {
			num = float64(p.Audio[0].Channels)
		}
	}
	want, err := strconv.ParseFloat(c.Value, 64)
	same := strings.EqualFold(text, c.Value)
	if fields[c.Field] {
		same = err == nil && num == want
		text = strconv.FormatFloat(num, 'f', -1, 64)
	}
	switch c.Op {
	case "is":
		return same
	case "not":
		return !same
	case "over":
		return err == nil && num > want
	case "under":
		return err == nil && num < want
	case "contains":
		return strings.Contains(strings.ToLower(text), strings.ToLower(c.Value))
	}
	return false
}

// resolve runs the flow for one file.
func (r Rule) resolve(p media.Probe, size int64, rel string) (Options, bool) {
	o := r.Options
	for _, s := range r.Steps {
		if slices.ContainsFunc(s.When, func(c Condition) bool { return !c.matches(p, size, rel) }) {
			continue
		}
		if s.Do == "skip" {
			return o, false
		}
		_ = o.set(s.Do, s.Value) // checked when the rule was saved
	}
	return o, true
}

// Files use two-letter codes, and two sets of three-letter codes.
var languages = strings.Fields(`eng=en fre=fr fra=fr ger=de deu=de spa=es ita=it por=pt dut=nl nld=nl jpn=ja chi=zh zho=zh kor=ko rus=ru
	ara=ar hin=hi swe=sv nor=no nob=no nb=no dan=da fin=fi pol=pl cze=cs ces=cs slo=sk slk=sk hun=hu rum=ro ron=ro bul=bg gre=el ell=el tur=tr
	heb=he tha=th vie=vi ind=id may=ms msa=ms ukr=uk hrv=hr srp=sr slv=sl est=et lav=lv lit=lt ice=is isl=is per=fa fas=fa ben=bn tam=ta tel=te
	mal=ml mar=mr pan=pa urd=ur cat=ca baq=eu eus=eu glg=gl fil=tl tgl=tl`)

func langCode(l string) string {
	l, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(l)), "-")
	for _, pair := range languages {
		if long, short, _ := strings.Cut(pair, "="); long == l {
			return short
		}
	}
	if l == "und" {
		return ""
	}
	return l
}

func withExt(rel, ext string) string { return strings.TrimSuffix(rel, path.Ext(rel)) + ext }
