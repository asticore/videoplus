package music

import (
	"slices"
	"strings"
	"testing"

	"github.com/asticore/videoplus/internal/arr"
	"github.com/asticore/videoplus/internal/library"
	"github.com/asticore/videoplus/internal/media"
	"github.com/asticore/videoplus/internal/nodes"
)

func TestPlace(t *testing.T) {
	for _, c := range []struct {
		rel  string
		tags tags
		want string // artist | album | year | disc | track | title | track artist
	}{
		{"Radiohead/1997 - OK Computer [FLAC]/01 - Airbag.flac", tags{}, "Radiohead|OK Computer|1997|1|1|Airbag|"},
		{"Radiohead/OK Computer (1997)/CD2/03. Lull.mp3", tags{}, "Radiohead|OK Computer|1997|2|3|Lull|"},
		{"Radiohead - OK Computer (1997)/02 Paranoid Android.mp3", tags{}, "Radiohead|OK Computer|1997|1|2|Paranoid Android|"},
		{"x/y.mp3", tags{Artist: "Björk", Album: "Homogenic", Title: "Jóga", Year: 1997, Track: 2, Disc: 1}, "Björk|Homogenic|1997|1|2|Jóga|"},
		{"Now 1/01.mp3", tags{Artist: "Blur", AlbumArtist: "Various Artists", Album: "Now 1", Title: "Song 2", Track: 1}, "Various Artists|Now 1|0|1|1|Song 2|Blur"},
		{"Mix/01.mp3", tags{Artist: "Blur", Compilation: true, Album: "Mix", Title: "Song 2", Track: 1}, "Various Artists|Mix|0|1|1|Song 2|Blur"},
		{"Gorillaz/Demon Days/05.mp3", tags{Artist: "Gorillaz feat. De La Soul", Album: "Demon Days", Title: "Feel Good Inc.", Track: 5}, "Gorillaz|Demon Days|0|1|5|Feel Good Inc.|Gorillaz feat. De La Soul"},
		{"some song.mp3", tags{}, "Unknown artist|Other songs|0|1|0|some song|"},
		{"Blur - Song 2.mp3", tags{}, "Blur|Other songs|0|1|0|Song 2|"},
		{"Box/203 - Three.flac", tags{Artist: "A", Album: "Box", Title: "Three"}, "A|Box|0|2|3|Three|"},
	} {
		p := place(library.File{Location: nodes.Location{Rel: c.rel}, Siblings: func(string) []string { return nil }}, c.tags)
		al, tr := p.Parents[1], p.Items[0]
		n := 0
		if tr.Number != nil {
			n = *tr.Number
		}
		by, _ := strings.CutPrefix(string(tr.Extra), `{"artist":"`)
		got := strings.Join([]string{p.Parents[0].Title, al.Title, itoa(int64(al.Year)), itoa(int64(*tr.Season)), itoa(int64(n)), tr.Title, strings.TrimSuffix(by, `"}`)}, "|")
		if got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.rel, got, c.want)
		}
	}
}

func unit(title, released, kind string) arr.Unit {
	return arr.Unit{Season: 1, Number: number(title + released), Title: title, Released: released, Monitored: true, Extra: map[string]string{"kind": kind}}
}

func TestMatch(t *testing.T) {
	artists := map[string]arr.Title{}
	units := map[string][]arr.Unit{
		"Radiohead":         {unit("OK Computer", "1997-05-21", "album"), unit("OK Computer OKNOTOK 1997 2017", "2017-06-23", "album"), unit("Kid A", "2000-10-02", "album"), unit("The Bends", "1995-03-13", "album"), unit("I Might Be Wrong: Live Recordings", "2001-11-12", "live")},
		"Weezer":            {unit("Weezer", "1994-05-10", "album"), unit("Weezer", "2001-05-15", "album"), unit("Pinkerton", "1996-09-24", "album")},
		"Taylor Swift":      {unit("1989", "2014-10-27", "album"), unit("1989 (Taylor’s Version)", "2023-10-27", "album"), unit("Red", "2012-10-22", "album")},
		"Sigur Rós":         {unit("( )", "2002-10-28", "album"), unit("Ágætis byrjun", "1999-06-12", "album")},
		"R.E.M.":            {unit("Automatic for the People", "1992-10-05", "album")},
		"AC/DC":             {unit("Back in Black", "1980-07-25", "album")},
		"Guns N’ Roses":     {unit("Appetite for Destruction", "1987-07-21", "album")},
		"Simon & Garfunkel": {unit("Bridge Over Troubled Water", "1970-01-26", "album")},
	}
	for a := range units {
		artists[a] = arr.Title{Info: arr.Info{Title: a}}
	}
	for _, c := range []struct{ name, artist, want, quality string }{
		{"Radiohead-OK_Computer-CD-FLAC-1997-GRP", "Radiohead", "OK Computer 1997", "FLAC"},
		{"Radiohead - OK Computer (1997) [FLAC 24-96]", "Radiohead", "OK Computer 1997", "FLAC 24bit"},
		{"Radiohead - OK Computer (Collector's Edition) 2009 MP3 320", "Radiohead", "OK Computer 1997", "MP3-320"},
		{"Radiohead-OK_Computer_OKNOTOK_1997_2017-24BIT-WEB-FLAC-2017-GRP", "Radiohead", "OK Computer OKNOTOK 1997 2017 2017", "FLAC 24bit"},
		{"(Alternative Rock) [CD] Radiohead - 2000 - Kid A, FLAC (tracks+.cue), lossless", "Radiohead", "Kid A 2000", "FLAC"},
		{"Radiohead.The.Bends.1995.MP3.V0", "Radiohead", "The Bends 1995", "MP3-V0"},
		{"Radiohead - Kid A Mnesia [FLAC]", "Radiohead", "", "FLAC"},
		{"Radiohead - Kid A Live at Oxford [FLAC]", "Radiohead", "", "FLAC"},
		{"Radiohead - Kid A FLAC Live", "Radiohead", "", "FLAC"},
		{"Radiohead Tribute - Kid A [FLAC]", "Radiohead", "", "FLAC"},
		{"Radiohead - I Might Be Wrong Live Recordings (2001) [320]", "Radiohead", "I Might Be Wrong: Live Recordings 2001", "MP3-320"},
		{"1997 - OK Computer [FLAC]", "Radiohead", "OK Computer 1997", "FLAC"},
		{"Weezer - Weezer (Blue Album) [FLAC]", "Weezer", "", "FLAC"},
		{"Weezer - Weezer (2001) [FLAC]", "Weezer", "Weezer 2001", "FLAC"},
		{"Weezer-Weezer-CD-FLAC-1994-GRP", "Weezer", "Weezer 1994", "FLAC"},
		{"Weezer - Weezer [FLAC]", "Weezer", "", "FLAC"},
		{"Weezer - Pinkerton [ALAC]", "Weezer", "Pinkerton 1996", "ALAC"},
		{"Taylor Swift - 1989 (2014) [MP3]", "Taylor Swift", "1989 2014", "MP3"},
		{"Taylor_Swift-1989_(Taylors_Version)-WEB-2023-GRP", "Taylor Swift", "1989 (Taylor’s Version) 2023", "Unknown"},
		{"Taylor Swift - 1989 (Taylor's Version) [Hi-Res FLAC]", "Taylor Swift", "1989 (Taylor’s Version) 2023", "FLAC 24bit"},
		{"Taylor Swift - Red (Taylor's Version) [FLAC]", "Taylor Swift", "", "FLAC"},
		{"Sigur_Ros-Agaetis_Byrjun-CD-FLAC-1999-GRP", "Sigur Rós", "Ágætis byrjun 1999", "FLAC"},
		{"R.E.M. - Automatic For The People (1992) [FLAC]", "R.E.M.", "Automatic for the People 1992", "FLAC"},
		{"REM-Automatic_for_the_People-1992-GRP", "R.E.M.", "Automatic for the People 1992", "Unknown"},
		{"AC-DC-Back_In_Black-REMASTERED-CD-FLAC-2003-GRP", "AC/DC", "Back in Black 1980", "FLAC"},
		{"ACDC - Back in Black (1980) MP3 256kbps", "AC/DC", "Back in Black 1980", "MP3-256"},
		{"Guns_N_Roses-Appetite_For_Destruction-FLAC-1987-GRP", "Guns N’ Roses", "Appetite for Destruction 1987", "FLAC"},
		{"Simon and Garfunkel - Bridge over Troubled Water [WavPack]", "Simon & Garfunkel", "Bridge Over Troubled Water 1970", "WavPack"},
		{"Radiohead - Discography (1995-2000) [FLAC]", "Radiohead", "OK Computer 1997+Kid A 2000+The Bends 1995", "FLAC"},
	} {
		r := parse(c.name)
		if r.Quality.Name != c.quality {
			t.Errorf("%s: quality %q, want %q", c.name, r.Quality.Name, c.quality)
		}
		if c.artist+" - " != "" && !strings.HasPrefix(c.name, "1997") && !slices.ContainsFunc(r.Titles, func(s string) bool { return key(s) == key(c.artist) }) {
			t.Errorf("%s: the artist is not in %q", c.name, r.Titles)
		}
		got, why := match(artists[c.artist], units[c.artist], r)
		var names []string
		for _, u := range got {
			names = append(names, u.Title+" "+u.Released[:4])
		}
		if s := strings.Join(names, "+"); s != c.want {
			t.Errorf("%s: %q (%s), want %q", c.name, s, why, c.want)
		}
	}
}

func TestPackIsWorthIt(t *testing.T) {
	units := []arr.Unit{unit("A", "1990-01-01", "album"), unit("B", "1991-01-01", "album"), unit("C", "1992-01-01", "album")}
	units[1].Monitored, units[2].Monitored = false, false
	if got, why := match(arr.Title{Info: arr.Info{Title: "X"}}, units, parse("X - Discography [FLAC]")); got != nil || why == "" {
		t.Error("it takes everything for one album")
	}
}

func TestPick(t *testing.T) {
	al := func(id, title, date, primary string, secondary ...string) mbAlbum {
		a := mbAlbum{ID: id, Title: title, Released: date, Primary: primary, Secondary: secondary}
		a.Credit = []mbCredit{{Name: "Metallica"}}
		return a
	}
	list := []mbAlbum{al("1", "Metallica", "1991-08-12", "Album"), al("2", "Metallica", "1996", "Album", "Live"), al("3", "Metallica", "", "Single")}
	for _, c := range []struct {
		title, artist string
		year          int
		want          string
	}{{"Metallica (Remastered)", "Metallica", 0, "1"}, {"Metallica", "Metallica", 1996, "2"}, {"Metallica", "Megadeth", 0, ""}, {"Load", "Metallica", 0, ""}, {"Metallica", variousName, 1991, "1"}} {
		got := ""
		if p := pick(list, c.title, c.artist, c.year); p != nil {
			got = p.ID
		}
		if got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
}

func TestLyrics(t *testing.T) {
	l := parseLyrics("[ar:Someone]\r\n[offset:+500]\r\n[00:10.50]First <00:11.00>line\r\n[00:01.5][01:02:250]Chorus\r\n[00:20]\r\n", "file")
	if !l.Timed || len(l.Lines) != 4 || l.Lines[0] != (Line{1000, "Chorus"}) || l.Lines[1] != (Line{10000, "First line"}) || l.Lines[3] != (Line{61750, "Chorus"}) {
		t.Errorf("%+v", l)
	}
	if l := parseLyrics("\n[Verse 1]\nHello\n\nThere\n", "tags"); l.Timed || len(l.Lines) != 4 || l.Lines[0].Text != "[Verse 1]" || l.From != "tags" {
		t.Errorf("%+v", l)
	}
	if l := parseLyrics(" \n", "tags"); len(l.Lines) != 0 || l.From != "" {
		t.Errorf("%+v", l)
	}
}

func TestHeard(t *testing.T) {
	for _, c := range []struct {
		codec string
		kbps  int64
		bits  int
		want  string
	}{{"flac", 900, 16, "FLAC"}, {"flac", 900, 24, "FLAC 24bit"}, {"flac", 2800, 0, "FLAC 24bit"}, {"flac", 1000, 0, "FLAC"}, {"mp3", 320, 0, "MP3-320"}, {"mp3", 256, 0, "MP3-256"}, {"mp3", 245, 0, "MP3-V0"}, {"mp3", 192, 0, "MP3-192"}, {"mp3", 128, 0, "MP3-128"}, {"pcm_s16le", 1411, 0, "WAV"}, {"aac", 256, 0, "AAC"}, {"new", 1, 0, ""}} {
		if got := heard(media.Probe{Bitrate: c.kbps * 1000, Audio: []media.Audio{{Codec: c.codec, Channels: 2}}}, c.bits); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
	for _, p := range starters() {
		if len(p.Steps) != len(qualities) || !slices.ContainsFunc(p.Steps, func(s arr.Step) bool { return s.Name == p.Cutoff && s.Allowed }) {
			t.Errorf("%s: its goal is not allowed", p.Name)
		}
	}
}
