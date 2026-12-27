package nodes

import (
	"strings"
	"testing"
)

func TestConvertOptions(t *testing.T) {
	good := []string{
		"-map 0 -c copy -c:v libx265 -crf 22 -preset medium -tag:v hvc1 -c:a aac -b:a 192k -ac 2",
		"-map 0:v:0 -map 0:a? -sn -dn -c:v h264_nvenc -cq 23 -movflags +faststart -map_metadata 0",
		"-vf scale='min(1920,iw)':-2,format=yuv420p -c:v libsvtav1 -svtav1-params tune=0:film-grain=8",
		"-vf zscale=t=linear:npl=100,format=gbrpf32le,tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=tv,format=yuv420p",
		"-init_hw_device vaapi=va:/dev/dri/renderD128 -filter_hw_device va -vf format=nv12,hwupload,scale_vaapi=w=1280:h=-2",
		"-vf scale=iw/2:ih/2 -af loudnorm=I=-16:TP=-1.5:LRA=11 -r 24000/1001 -f matroska",
	}
	for _, g := range good {
		if err := checkArgs(strings.Fields(g), "Film.mkv"); err != nil {
			t.Errorf("%s: %v", g, err)
		}
	}
	bad := []string{
		"-i /etc/passwd", "/tmp/other.mkv", "-c copy /tmp/other.mkv", "-dump_attachment:t:0 /tmp/x", "-attach /etc/passwd",
		"-filter_complex movie=/etc/passwd", "-vf movie=/etc/passwd", "-vf scale=1280:-2,subtitles=/etc/passwd", "-vf null,movie=x",
		"-vf scale=/w=/etc/passwd", "-vf scale=w=1:/h=/etc/passwd", `-vf m\ovie=x`, "-vf [in]movie=x[out]", "-vf null;movie=x",
		"-/filter:v /etc/passwd", "-f tee", "-f hls", "-passlogfile x", "-vstats_file /tmp/x", "-progress /tmp/x", "-c",
		"-x265-params csv=/tmp/x", `-x264-params stats=C:\x`, "-init_hw_device vaapi=va:/etc/passwd", "-vf lut3d=x.cube", "-report", "-",
		"-af loudnorm=stats_file=x", "-vf 'movie'=x", "-bsf:v trace_headers,/x",
	}
	for _, b := range bad {
		if checkArgs(strings.Fields(b), "Film.mkv") == nil {
			t.Errorf("%s was accepted", b)
		}
	}
	for _, name := range []string{"x.m3u8", "x.sh", "x", ".bashrc"} {
		if checkArgs(nil, name) == nil {
			t.Errorf("an output called %s was accepted", name)
		}
	}
}

func TestJoinLink(t *testing.T) {
	id, err := ParseIdentity(NewSeed())
	if err != nil {
		t.Fatal(err)
	}
	code := NewCode()
	b, c, h, err := parseJoinLink(" " + JoinLink("https://media.example.com:8443/", code, id) + "\n")
	if err != nil || b != "https://media.example.com:8443" || c != code || h != id.Fingerprint {
		t.Fatalf("got %q %q %q %v", b, c, h, err)
	}
	for _, bad := range []string{"", "https://media.example.com", "https://media.example.com/join/short", "ftp://x/join/" + code + id.Fingerprint} {
		if _, _, _, err := parseJoinLink(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
