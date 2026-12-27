package video

import (
	"reflect"
	"testing"
)

func TestParseTitle(t *testing.T) {
	for in, want := range map[string]struct {
		title string
		year  int
	}{
		"The.Matrix.1999.1080p.BluRay.x264-GROUP": {"The Matrix", 1999},
		"The Matrix (1999)":                       {"The Matrix", 1999},
		"2001 A Space Odyssey (1968)":             {"2001 A Space Odyssey", 1968},
		"1917":                                    {"1917", 0},
		"1917.2019.2160p.WEB-DL":                  {"1917", 2019},
		"Blade.Runner.2049.2017.1080p":            {"Blade Runner 2049", 2017},
		"Heat (1995) {tmdb-949}":                  {"Heat", 1995},
		"Some Film 1080p WEB-DL":                  {"Some Film", 0},
		"Wall-E (2008)":                           {"Wall-E", 2008},
		"Webster (1983)":                          {"Webster", 1983},
	} {
		if got := parseTitle(in); got.Title != want.title || got.Year != want.year {
			t.Errorf("%q = %q %d, want %q %d", in, got.Title, got.Year, want.title, want.year)
		}
	}
	if got := parseTitle("Heat (1995) {tmdb-949}"); got.External["tmdb"] != "949" {
		t.Errorf("tmdb id = %v", got.External)
	}
}

func TestParseEpisode(t *testing.T) {
	for in, want := range map[string]name{
		"The.Wire.S01E02.720p.HDTV":         {Title: "The Wire", Season: 1, Episodes: []int{2}},
		"The Wire - s01e02 - The Detail":    {Title: "The Wire", Season: 1, Episodes: []int{2}},
		"Show.S01E01E02.1080p":              {Title: "Show", Season: 1, Episodes: []int{1, 2}},
		"Show.S01E01-E03.WEB":               {Title: "Show", Season: 1, Episodes: []int{1, 2, 3}},
		"Show S01E01-03":                    {Title: "Show", Season: 1, Episodes: []int{1, 2, 3}},
		"Show.S01E05.1080p.WEB":             {Title: "Show", Season: 1, Episodes: []int{5}},
		"Show.S01E05.720p":                  {Title: "Show", Season: 1, Episodes: []int{5}},
		"Show - S01E05 - 24 Hours":          {Title: "Show", Season: 1, Episodes: []int{5}},
		"Show 1x07":                         {Title: "Show", Season: 1, Episodes: []int{7}},
		"The.Daily.Show.2024.03.15.Guest":   {Title: "The Daily Show", Season: 2024, Episodes: []int{315}, Date: "2024-03-15"},
		"[Group] Frieren - 05 [1080p][ABC]": {Title: "Frieren", Season: -1, Episodes: []int{5}},
		"[Group] Frieren - 05v2 (1080p)":    {Title: "Frieren", Season: -1, Episodes: []int{5}},
		"Doctor Who (2005) S01E01":          {Title: "Doctor Who", Year: 2005, Season: 1, Episodes: []int{1}},
	} {
		got, ok := parseEpisode(in)
		got.External = nil
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %+v %v, want %+v", in, got, ok, want)
		}
	}
	if _, ok := parseEpisode("Holiday video"); ok {
		t.Error("a name without numbers should not be an episode")
	}
}

func TestSeasonOf(t *testing.T) {
	for in, want := range map[string]int{"Season 02": 2, "S3": 3, "Specials": 0, "Season 1 (1080p)": 1} {
		if got, ok := seasonOf(in); !ok || got != want {
			t.Errorf("%q = %d %v, want %d", in, got, ok, want)
		}
	}
	if _, ok := seasonOf("Stargate"); ok {
		t.Error("Stargate is not a season")
	}
}
