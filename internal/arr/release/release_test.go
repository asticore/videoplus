package release

import (
	"bufio"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

type expected struct {
	Name       string    `json:"name"`
	Title      *string   `json:"title"`
	Year       *int      `json:"year"`
	Seasons    []int     `json:"seasons"`
	Episodes   []int     `json:"episodes"` // seasonal or absolute
	Source     string    `json:"source"`
	Resolution int       `json:"resolution"`
	Group      *string   `json:"group"`
	Date       string    `json:"date"`
	Codec      string    `json:"codec"`
	Proper     *bool     `json:"proper"`
	Languages  *[]string `json:"languages"`
}

// TestCorpus checks real release names. See testdata/README.md.
func TestCorpus(t *testing.T) {
	f, err := os.Open("testdata/corpus.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n, bad := 0, map[string]int{}
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		var e expected
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		n++
		r := ParseFile(e.Name)
		check := func(field string, ok bool, got, want any) {
			if !ok {
				bad[field]++
				t.Errorf("%s of %q = %v, want %v", field, e.Name, got, want)
			}
		}
		if e.Title != nil {
			check("title", Key(r.Title) == Key(*e.Title), r.Title, *e.Title)
		}
		if e.Year != nil {
			check("year", r.Year == *e.Year, r.Year, *e.Year)
		}
		if e.Seasons != nil {
			check("seasons", slices.Equal(r.Seasons, e.Seasons), r.Seasons, e.Seasons)
		}
		if e.Episodes != nil {
			got := append(slices.Clone(r.Episodes), r.Absolute...)
			check("episodes", slices.Equal(got, e.Episodes), got, e.Episodes)
		}
		if e.Source != "" {
			got := string(r.Quality.Source)
			if r.Quality.Modifier == ModRemux {
				got = "remux"
			}
			check("source", got == e.Source, got, e.Source)
		}
		if e.Resolution != 0 {
			got := parseResolution(e.Name)
			check("resolution", got == e.Resolution, got, e.Resolution)
		}
		if e.Group != nil {
			check("group", strings.EqualFold(r.Group, *e.Group), r.Group, *e.Group)
		}
		if e.Date != "" {
			check("date", r.Date == e.Date, r.Date, e.Date)
		}
		if e.Codec != "" {
			check("codec", r.Codec == e.Codec, r.Codec, e.Codec)
		}
		if e.Proper != nil {
			check("proper", (r.Revision > 1) == *e.Proper, r.Revision, *e.Proper)
		}
		if e.Languages != nil {
			var got []string
			for _, l := range r.Languages {
				got = append(got, strings.TrimSuffix(strings.TrimSuffix(l, "-br"), "-419")) // the corpus does not tell them apart
			}
			slices.Sort(got)
			got, want := slices.Compact(got), *e.Languages
			check("languages", slices.Equal(got, want), got, want)
		}
	}
	t.Logf("%d names, problems: %v", n, bad)
	if n < 700 {
		t.Errorf("only %d names were tested", n)
	}
}

func TestCommonNames(t *testing.T) {
	for _, c := range []struct {
		name, title, quality, group string
		year                        int
		seasons, episodes           []int
	}{
		{"The.Matrix.1999.2160p.UHD.BluRay.REMUX.HDR.HEVC.TrueHD.7.1.Atmos-FraMeSToR", "The Matrix", "Remux-2160p", "FraMeSToR", 1999, nil, nil},
		{"The.Matrix.1999.1080p.BluRay.x264.DTS-FGT", "The Matrix", "Bluray-1080p", "FGT", 1999, nil, nil},
		{"1917.2019.1080p.WEB-DL.DD5.1.H264-FGT", "1917", "WEBDL-1080p", "FGT", 2019, nil, nil},
		{"2001.A.Space.Odyssey.1968.720p.BluRay.x264-GRP", "2001 A Space Odyssey", "Bluray-720p", "GRP", 1968, nil, nil},
		{"Blade.Runner.2049.2017.1080p.WEBRip.x265-RARBG", "Blade Runner 2049", "WEBRip-1080p", "RARBG", 2017, nil, nil},
		{"The.French.Dispatch.2021.1080p.AMZN.WEB-DL.DDP5.1.H.264-CMRG", "The French Dispatch", "WEBDL-1080p", "CMRG", 2021, nil, nil},
		{"The.Italian.Job.2003.720p.HDTV.x264-GRP", "The Italian Job", "HDTV-720p", "GRP", 2003, nil, nil},
		{"Dune.Part.Two.2024.COMPLETE.UHD.BLURAY-SURCODE", "Dune Part Two", "BR-DISK", "SURCODE", 2024, nil, nil},
		{"Some.Movie.2024.HDCAM.x264-GRP", "Some Movie", "CAM", "GRP", 2024, nil, nil},
		{"Some.Movie.2024.1080p.HDTS.x264-GRP", "Some Movie", "TELESYNC", "GRP", 2024, nil, nil},
		{"Heat.1995.DVDRip.XviD-GRP", "Heat", "DVD", "GRP", 1995, nil, nil},
		{"Show.Name.S01E02.1080p.WEB.h264-GRP", "Show Name", "WEBDL-1080p", "GRP", 0, []int{1}, []int{2}},
		{"Show.Name.S01E02E03.720p.HDTV.x264-GRP", "Show Name", "HDTV-720p", "GRP", 0, []int{1}, []int{2, 3}},
		{"Show.Name.S01E01-E04.720p.HDTV.x264-GRP", "Show Name", "HDTV-720p", "GRP", 0, []int{1}, []int{1, 2, 3, 4}},
		{"Show.Name.2020.S03.2160p.NF.WEB-DL.DDP5.1.DV.H.265-GRP", "Show Name", "WEBDL-2160p", "GRP", 2020, []int{3}, nil},
		{"Show.Name.S01-S05.1080p.BluRay.x265-GRP", "Show Name", "Bluray-1080p", "GRP", 0, []int{1, 2, 3, 4, 5}, nil},
		{"24.S01E01.480p.WEB-DL.x264-GRP", "24", "WEBDL-480p", "GRP", 0, []int{1}, []int{1}},
	} {
		r := Parse(c.name)
		if r.Title != c.title || r.Quality.Name != c.quality || r.Group != c.group || r.Year != c.year || !slices.Equal(r.Seasons, c.seasons) || !slices.Equal(r.Episodes, c.episodes) {
			t.Errorf("%s: got %q %s %q %d %v %v", c.name, r.Title, r.Quality.Name, r.Group, r.Year, r.Seasons, r.Episodes)
		}
	}
	if r := Parse("The.Daily.Show.2024.03.05.Guest.1080p.WEB.h264-GRP"); r.Date != "2024-03-05" || r.Title != "The Daily Show" {
		t.Errorf("daily: %q %q", r.Date, r.Title)
	}
	if r := Parse("[SubsPlease] Sousou no Frieren - 12 (1080p) [ABCD1234].mkv"); !slices.Equal(r.Absolute, []int{12}) || r.Title != "Sousou no Frieren" || r.Group != "SubsPlease" || r.Quality.Resolution != 1080 {
		t.Errorf("anime: %+v", r)
	}
	if r := Parse("Show.S01E01.PROPER.REPACK.1080p.WEB.h264-GRP"); r.Revision < 2 || !r.Repack {
		t.Errorf("proper: %+v", r)
	}
	if Key("The Lord of the Rings: The Two Towers") != Key("Lord.of.the.Rings.the.Two.Towers") || Key("Amélie") != "amelie" || Key("Fast & Furious") != Key("Fast and Furious") {
		t.Error("keys differ")
	}
}
