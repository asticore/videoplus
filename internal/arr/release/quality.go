package release

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Source is where a video came from.
type Source string

const (
	SourceUnknown   Source = ""
	SourceCam       Source = "cam"
	SourceTelesync  Source = "telesync"
	SourceTelecine  Source = "telecine"
	SourceWorkprint Source = "workprint"
	SourceScreener  Source = "screener"
	SourceTV        Source = "tv"
	SourceDVD       Source = "dvd"
	SourceWebRip    Source = "webrip"
	SourceWeb       Source = "web"
	SourceBluray    Source = "bluray"
)

// Modifier says how a video was copied from its source.
type Modifier string

const (
	ModNone  Modifier = ""
	ModRemux Modifier = "remux"
	ModDisk  Modifier = "disk"
	ModRaw   Modifier = "raw"
)

// Quality is one step on the ladder of qualities. Names are the ones Sonarr and
// Radarr use, so profiles and guides written for them keep working.
type Quality struct {
	Name       string   `json:"name"`
	Source     Source   `json:"source"`
	Resolution int      `json:"resolution"`
	Modifier   Modifier `json:"modifier"`
	// MinMB and MaxMB are megabytes per minute. 0 means no limit.
	MinMB float64 `json:"minMb"`
	MaxMB float64 `json:"maxMb"`
}

// Unknown is the quality of a release whose name does not say.
const Unknown = "Unknown"

// Video lists the video qualities from worst to best.
var Video = []Quality{
	{Name: Unknown},
	{Name: "WORKPRINT", Source: SourceWorkprint},
	{Name: "CAM", Source: SourceCam},
	{Name: "TELESYNC", Source: SourceTelesync},
	{Name: "TELECINE", Source: SourceTelecine},
	{Name: "DVDSCR", Source: SourceScreener},
	{Name: "SDTV", Source: SourceTV, Resolution: 480, MinMB: 2, MaxMB: 100},
	{Name: "DVD", Source: SourceDVD, Resolution: 480, MinMB: 2, MaxMB: 100},
	{Name: "WEBRip-480p", Source: SourceWebRip, Resolution: 480, MinMB: 2, MaxMB: 100},
	{Name: "WEBDL-480p", Source: SourceWeb, Resolution: 480, MinMB: 2, MaxMB: 100},
	{Name: "Bluray-480p", Source: SourceBluray, Resolution: 480, MinMB: 2, MaxMB: 100},
	{Name: "Bluray-576p", Source: SourceBluray, Resolution: 576, MinMB: 2, MaxMB: 100},
	{Name: "HDTV-720p", Source: SourceTV, Resolution: 720, MinMB: 3, MaxMB: 130},
	{Name: "WEBRip-720p", Source: SourceWebRip, Resolution: 720, MinMB: 3, MaxMB: 130},
	{Name: "WEBDL-720p", Source: SourceWeb, Resolution: 720, MinMB: 3, MaxMB: 130},
	{Name: "Bluray-720p", Source: SourceBluray, Resolution: 720, MinMB: 4, MaxMB: 137},
	{Name: "HDTV-1080p", Source: SourceTV, Resolution: 1080, MinMB: 4, MaxMB: 137},
	{Name: "WEBRip-1080p", Source: SourceWebRip, Resolution: 1080, MinMB: 4, MaxMB: 200},
	{Name: "WEBDL-1080p", Source: SourceWeb, Resolution: 1080, MinMB: 4, MaxMB: 200},
	{Name: "Bluray-1080p", Source: SourceBluray, Resolution: 1080, MinMB: 4, MaxMB: 250},
	{Name: "Remux-1080p", Source: SourceBluray, Resolution: 1080, Modifier: ModRemux, MinMB: 60},
	{Name: "HDTV-2160p", Source: SourceTV, Resolution: 2160, MinMB: 15},
	{Name: "WEBRip-2160p", Source: SourceWebRip, Resolution: 2160, MinMB: 15},
	{Name: "WEBDL-2160p", Source: SourceWeb, Resolution: 2160, MinMB: 15},
	{Name: "Bluray-2160p", Source: SourceBluray, Resolution: 2160, MinMB: 15},
	{Name: "Remux-2160p", Source: SourceBluray, Resolution: 2160, Modifier: ModRemux, MinMB: 100},
	{Name: "BR-DISK", Source: SourceBluray, Resolution: 1080, Modifier: ModDisk},
	{Name: "Raw-HD", Source: SourceTV, Resolution: 1080, Modifier: ModRaw},
}

const (
	edge  = `(?:^|[^a-z0-9])`
	after = `(?:$|[^a-z0-9])`
	sep   = `[ ._-]?`
)

func word(body string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)` + edge + `(` + body + `)` + after)
}

var (
	resolution = regexp.MustCompile(`(?i)(?:^|[^0-9])(?:(4320|2160|1440|1080|720|576|540|480|406|400|368|360|240)(?:p|i)[0-9]{0,3}|(?:3840|4096)\s?[x×]\s?(\d{4})|1920\s?[x×]\s?(\d{3,4})|1280\s?[x×]\s?(\d{3})|(?:640|720|848|854)\s?[x×]\s?(\d{3}))(?:$|[^a-z0-9]|hd|h?265|x26)`)
	fourK      = word(`4k(?:light|uhd(?:remux)?|web|hdr)?|uhd(?:bd|rip|remux)?|ultra` + sep + `hd|2160`)
	fullHD     = word(`(?:full|fhd|m)` + sep + `hd1080|fhd|full` + sep + `hd|1080|bd1080|hd1080`)
	halfHD     = word(`hd720|720|bd720`)
	remux      = regexp.MustCompile(`(?i)(?:bd|uhd|bluray|dvd|br|\b|_)` + sep + `remux(?:$|[^a-z0-9])`)
	disk       = word(`(?:complete|full)` + sep + `(?:uhd` + sep + `)?blu` + sep + `ray|bd(?:25|50|66|100)|bdmv|bd` + sep + `iso|blu` + sep + `ray` + sep + `(?:iso|disk|disc)|(?:avc|vc-?1|hevc|mpeg-?2)[ ._-](?:dts|truehd|lpcm|flac|dd)[ ._a-z0-9-]*?(?:untouched|diy)`)
	rawHD      = word(`raw` + sep + `hd|mpeg-?2[ ._-]hdtv|hdtv[ ._-]mpeg-?2`)
	encoded    = word(`x26[45]|h[ ._]?26[45][ ._-]+(?:10bit)|bdrip|brrip|xvid|divx`)
	sources    = []struct {
		re  *regexp.Regexp
		src Source
	}{
		{word(`work` + sep + `print|wp`), SourceWorkprint},
		{word(`(?:hq|hd|new)?` + sep + `cam` + sep + `(?:rip|hd)?|s[ ._-]print`), SourceCam},
		{word(`(?:hd|hq|new|pdvd)?` + sep + `(?:tele` + sep + `sync|ts` + sep + `rip|hdts|hd-ts|hdtsrip|tsync)`), SourceTelesync},
		{word(`(?:hd|hq)?` + sep + `(?:tele` + sep + `cine)|hd` + sep + `tc(?:` + sep + `rip)?|tc` + sep + `rip|tc(?:720|1080)p`), SourceTelecine},
		{word(`(?:dvd|bd|br|web|hd|ts)?` + sep + `(?:scr|screener)(?:` + sep + `rip)?|pre` + sep + `(?:dvd|hd)` + sep + `(?:rip)?|p` + sep + `dvd` + sep + `rip|(?:hq )?pre-?hdrip`), SourceScreener},
		{word(`web` + sep + `(?:dl)?` + sep + `rip(?:per)?|web` + sep + `(?:cap|mux)|vod` + sep + `rip|web` + sep + `dl` + sep + `rip`), SourceWebRip},
		{word(`web` + sep + `(?:dl|hd|uhd)|web|web(?:dl)?[0-9]{3,4}p|(?:amzn|nf|dsnp|hmax|atvp|itunes|netflix|hulu|crav|pcok|pmtp|max)[ ._-]+(?:hd|uhd)?`), SourceWeb},
		{word(`blu` + sep + `ray(?:` + sep + `(?:rip|remux))?|bd` + sep + `(?:rip|rm|remux|mux|iso|light|25|50|66|100)?[0-9]{0,4}p?|br` + sep + `rip|hd` + sep + `dvd|uhd` + sep + `(?:bd|rip|remux)|bdmv|b` + sep + `ray|4k(?:light|uhdremux)|hd` + sep + `light|m-?hd|micro` + sep + `hd`), SourceBluray},
		{word(`hd` + sep + `dvd` + sep + `rip|dvd` + sep + `(?:rip|mux|r|r9|r5|5|9|full|remux)?(?:` + sep + `r)?|dvd[0-9]|vhs(?:` + sep + `rip)?|ld` + sep + `rip|r5|xvidvd|pal|ntsc`), SourceDVD},
		{word(`(?:u|a)?hd` + sep + `tv(?:` + sep + `rip)?(?:[0-9]{3,4}p)?|(?:pd|ds|sat|dvb|dtt|dth|sdtv|tv|iptv|dtv|ppv|hdtv|digital)` + sep + `rip|sdtv|pdtv|dsr|dvb(?:-?[stc]2?)?|ppv|tvhd|satrip|tv` + sep + `rip`), SourceTV},
		{word(`hd` + sep + `rip|divx` + sep + `rip`), SourceWebRip},
	}
	// TS and TC are also ordinary letters, so they only count near other release words.
	looseTS = regexp.MustCompile(`(?i)[ ._\[(-](ts|tc)[ ._\])-]+(?:screener|x26|h26|xvid|aac|\d+mb|brunog|\w+$|[a-z0-9]+-[a-z0-9]+$)`)
)

// ParseQuality reads the quality from a release name.
func ParseQuality(name string) Quality {
	res := parseResolution(name)
	src := SourceUnknown
	at := len(name) + 1
	for _, s := range sources {
		// The first kind of source in the list that matches wins, because poor
		// sources are often advertised next to better ones.
		if m := s.re.FindStringSubmatchIndex(name); m != nil {
			src, at = s.src, m[2]
			break
		}
	}
	if m := looseTS.FindStringSubmatchIndex(name); m != nil && m[0] > 3 && (src == SourceUnknown || src == SourceScreener || (src != SourceCam && m[2] < at && at == len(name)+1)) {
		src = SourceTelesync
		if strings.EqualFold(name[m[2]:m[3]], "tc") {
			src = SourceTelecine
		}
	}
	mod := ModNone
	isRemux := remux.MatchString(name)
	switch {
	case isRemux && src != SourceDVD:
		mod, src = ModRemux, SourceBluray
	case disk.MatchString(name) && !encoded.MatchString(name) && (src == SourceBluray || src == SourceUnknown):
		mod, src = ModDisk, SourceBluray
	case rawHD.MatchString(name):
		mod, src = ModRaw, SourceTV
	}
	return PickQuality(src, res, mod)
}

// HasSource reports whether a name says where the video came from.
func HasSource(name string) bool {
	for _, s := range sources {
		if s.re.MatchString(name) {
			return true
		}
	}
	return remux.MatchString(name)
}

func parseResolution(name string) int {
	if m := resolution.FindStringSubmatch(name); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
		switch {
		case m[2] != "":
			return 2160
		case m[3] != "":
			return 1080
		case m[4] != "":
			return 720
		default:
			return 480
		}
	}
	switch {
	case fourK.MatchString(name):
		return 2160
	case fullHD.MatchString(name):
		return 1080
	case halfHD.MatchString(name):
		return 720
	}
	return 0
}

// PickQuality returns the step of the ladder that fits best.
func PickQuality(src Source, res int, mod Modifier) Quality {
	switch src {
	case SourceCam, SourceTelesync, SourceTelecine, SourceWorkprint, SourceScreener:
		return Video[slices.IndexFunc(Video, func(q Quality) bool { return q.Source == src })]
	case SourceDVD:
		if res < 720 {
			return Find(Video, "DVD")
		}
		src = SourceBluray // an upscaled or mislabelled DVD
	case SourceUnknown:
		if res == 0 {
			return Video[0]
		}
		src = SourceTV
	}
	switch mod {
	case ModDisk:
		return Find(Video, "BR-DISK")
	case ModRaw:
		return Find(Video, "Raw-HD")
	case ModRemux:
		if res >= 1440 {
			return Find(Video, "Remux-2160p")
		}
		return Find(Video, "Remux-1080p")
	}
	if res == 0 {
		if src == SourceBluray || src == SourceWeb {
			res = 720 // Blu-ray and WEB without a number are usually 720p
			if src == SourceWeb {
				res = 480
			}
		} else {
			res = 480
		}
	}
	step := 480
	switch {
	case res >= 1440:
		step = 2160
	case res >= 1080:
		step = 1080
	case res >= 720:
		step = 720
	case res == 576 && src == SourceBluray:
		step = 576
	}
	for _, q := range Video {
		if q.Source == src && q.Resolution == step && q.Modifier == ModNone {
			return q
		}
	}
	return Video[0]
}

// Find returns the quality with a name, or Unknown.
func Find(list []Quality, name string) Quality {
	for _, q := range list {
		if strings.EqualFold(q.Name, name) {
			return q
		}
	}
	return Quality{Name: Unknown}
}
