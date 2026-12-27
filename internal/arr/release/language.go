package release

import (
	"regexp"
	"slices"
	"strings"
)

type language struct {
	code, name string
	re         *regexp.Regexp
}

// The words are matched without looking at case. Short codes that are also
// ordinary words are left out unless they are written in capitals.
func lang(code, name, words, capitals string) language {
	body := `(?i:` + words + `)`
	if capitals != "" {
		body += `|` + capitals
	}
	return language{code, name, regexp.MustCompile(`(?:^|[^\pL0-9])(?:` + body + `)(?:$|[^\pL])`)}
}

var known = []language{
	lang("en", "English", `english?|en ?sub(?:s|bed)?|eng(?:sub|dub)?s?|ingles|inglés|engsubs?|esubs?`, `EN|GB|US`),
	lang("fr", "French", `(?:true|sub)?french|fran[cç]ais|vostfr|vost|vff|vfi|vfq|vf2|vfstfr|fre|fra`, `VF|FR`),
	lang("de", "German", `german|deutsch|videomann|ger|deu`, `DE`),
	lang("es", "Spanish", `spanish|espa[nñ]ol|castellano|esp|spa|subesp`, `ES|CAST`),
	lang("es-419", "Latin American Spanish", `latino|esp?-?lat(?:ino)?|lat`, ``),
	lang("it", "Italian", `italian|italiano|ita|subita`, `IT|iTA`),
	lang("pt", "Portuguese", `dublado|legendad[oa]s?|legendas|portugu[eê]se?|portuguesa?|por|legendado|leg`, `PT`),
	lang("pt-br", "Brazilian Portuguese", `dublado|brazilian|pt-?br|brasil(?:eiro)?`, `BR`),
	lang("nl", "Dutch", `dutch|dut|nederlands|flemish|vlaams|nlsubs?|nl[ ._-]?subs?`, `NL|DUT`),
	lang("da", "Danish", `danish|dansk[ae]?|dansub`, `DK|DAN|DA|Da`),
	lang("no", "Norwegian", `norwegian|norsk|nor|bokm[aå]l`, `NO|No`),
	lang("sv", "Swedish", `swedish|svenska?|svensk|swe(?:sub(?:bed)?)?`, `SE|SV|Sv`),
	lang("fi", "Finnish", `finnish|finsk|suomi|finsub|fin`, `FI|Fi`),
	lang("is", "Icelandic", `icelandic|ice`, ``),
	lang("ru", "Russian", `russian|rus?|русский|дубляж|mvo|dvo|avo|dub русс?`, `RU`),
	lang("uk", "Ukrainian", `ukrainian|ukr|укр`, `UA`),
	lang("pl", "Polish", `polish|polski|lek(?:tor)?(?:[ ]?pl)?|pldub|plsub|dub(?:bing)?pl|napisy(?:pl)?|pol|dubbing pl`, `PL`),
	lang("cs", "Czech", `czech|cze|cesky|česky|csfd`, `CZ`),
	lang("sk", "Slovak", `slovak|slo(?:subs?)?|slk`, `SK`),
	lang("hu", "Hungarian", `hungarian|magyar|hun`, `HU|HUN`),
	lang("ro", "Romanian", `romanian|rom|rosub(?:bed)?|rum`, `RO`),
	lang("bg", "Bulgarian", `bulgarian|bgaudio|bul`, `BG`),
	lang("sr", "Serbian", `serbian|srp`, ``),
	lang("hr", "Croatian", `croatian|hrv|hrvatski`, ``),
	lang("sl", "Slovenian", `slovenian|slv`, `SI|SL`),
	lang("el", "Greek", `greek|ell?|gre`, `GR`),
	lang("lt", "Lithuanian", `lithuanian|lit`, `LT`),
	lang("lv", "Latvian", `latvian|lav`, `LV`),
	lang("et", "Estonian", `estonian|eesti`, `ET|EE`),
	lang("tr", "Turkish", `turkish|t[uü]rk[cç]e|tur`, `TR`),
	lang("ar", "Arabic", `arabic|arab|ara`, `AR`),
	lang("he", "Hebrew", `hebrew|heb|hebdub|hebsub`, `HE`),
	lang("fa", "Persian", `persian|farsi|fas`, ``),
	lang("hi", "Hindi", `hindi|hin`, ``),
	lang("te", "Telugu", `telugu|tel`, ``),
	lang("ta", "Tamil", `tamil|tam`, ``),
	lang("ml", "Malayalam", `malayalam|mal`, ``),
	lang("kn", "Kannada", `kannada|kan`, ``),
	lang("mr", "Marathi", `marathi|mar`, ``),
	lang("bn", "Bengali", `bengali|bangla`, ``),
	lang("pa", "Punjabi", `punjabi`, ``),
	lang("gu", "Gujarati", `gujarati|guj`, ``),
	lang("ja", "Japanese", `japanese|jap|jpn|nihongo`, `JP|JA`),
	lang("ko", "Korean", `korean|kor(?:sub)?`, `KR|KO`),
	lang("zh", "Chinese", `chinese|mandarin|cantonese|chi|chs|cht|chn|big5|gb|简体|繁體|简繁|中字|国语|中文`, `CN|ZH|CHS|CHT|GB`),
	lang("vi", "Vietnamese", `vietnamese|vie`, ``),
	lang("th", "Thai", `thai|tha`, ``),
	lang("id", "Indonesian", `indonesian|indo|ind`, ``),
	lang("ms", "Malay", `malay|may`, ``),
}

func languages(s string) []string {
	out := []string{}
	for _, l := range known {
		if l.re.MatchString(s) && !slices.Contains(out, l.code) {
			out = append(out, l.code)
		}
	}
	return out
}

// Language is a language a release can be in.
type Language struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Languages lists every language the parser knows.
func Languages() []Language {
	out := make([]Language, len(known))
	for i, l := range known {
		out[i] = Language{l.code, l.name}
	}
	return out
}

// LanguageCode turns a name or a three-letter code into a two-letter code.
func LanguageCode(s string) string {
	t := strings.ToLower(strings.TrimSpace(s))
	for _, l := range known {
		if t == l.code || t == strings.ToLower(l.name) {
			return l.code
		}
	}
	for _, l := range known {
		if t != "" && l.re.MatchString(t) {
			return l.code
		}
	}
	return ""
}
