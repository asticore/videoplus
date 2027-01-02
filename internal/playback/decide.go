package playback

import (
	"fmt"
	"slices"

	"github.com/asticore/videoplus/internal/media"
)

// Client says what the player can handle without help.
type Client struct {
	Containers []string `json:"containers"` // mp4, webm, mkv
	Video      []string `json:"video"`      // h264, hevc, vp9, av1
	Audio      []string `json:"audio"`      // aac, mp3, opus, flac, ac3
}

// plan is how a file will be sent. A direct plan sends the file as it is.
type plan struct {
	direct    bool
	copyVideo bool
	copyAudio bool
	video     *media.Video
	audio     *media.Audio
	beside    string // the ffmpeg input of a track saved beside the video
	height    int    // 0 keeps the original height
	delayMs   int    // moves the sound later, or earlier when below zero
	small     bool   // compress harder than the server's setting
	reason    string
}

// decide picks the least work that plays: the file as it is, then a new
// container, then converting only the audio, then converting the video.
func decide(p media.Probe, c Client, audioIndex *int, maxHeight int) plan {
	pl := plan{video: p.Video, audio: pickAudio(p.Audio, audioIndex)}
	if p.Container == "" {
		// FFmpeg was missing during the scan, so all we can do is try.
		return plan{direct: true}
	}
	videoOK := p.Video == nil || slices.Contains(c.Video, p.Video.Codec) && !(p.Video.Codec == "h264" && p.Video.BitDepth > 8)
	if p.Video != nil && maxHeight > 0 && p.Video.Height > maxHeight {
		pl.height, videoOK = maxHeight, false
	}
	audioOK := pl.audio == nil || slices.Contains(c.Audio, pl.audio.Codec)
	// A browser plays the first track it finds, so any other needs a new container.
	first := pl.audio == nil || len(p.Audio) == 1 || pl.audio.Index == p.Audio[0].Index
	switch {
	case !videoOK:
		pl.reason = "The video has to be converted for this device."
	case !audioOK:
		pl.reason = "The sound has to be converted for this device."
	case !slices.Contains(c.Containers, p.Container):
		pl.reason = "The file has to be repackaged for this device."
	case !first:
		pl.reason = "Another audio track was chosen."
	default:
		pl.direct = true
		return pl
	}
	// These are the codecs that also work inside an HLS stream.
	pl.copyVideo = videoOK && p.Video != nil && (p.Video.Codec == "h264" || p.Video.Codec == "hevc")
	pl.copyAudio = pl.audio != nil && pl.audio.Codec == "aac" && audioOK
	if pl.audio != nil && pl.audio.File != "" {
		pl.direct, pl.copyAudio, pl.reason = false, false, "Another audio track was chosen."
	}
	return pl
}

// adjust applies what the viewer chose: moving the sound to match the picture,
// or a smaller stream. Both need a conversion.
func adjust(pl plan, p media.Probe, delayMs int, small bool) plan {
	if p.Container == "" {
		return pl // FFmpeg was missing during the scan
	}
	if pl.audio == nil {
		delayMs = 0
	}
	delayMs = max(-maxDelayMs, min(delayMs, maxDelayMs))
	if delayMs == 0 && (!small || p.Video == nil) {
		return pl
	}
	if pl.direct {
		pl.direct = false
		pl.copyVideo = p.Video != nil && (p.Video.Codec == "h264" || p.Video.Codec == "hevc")
		pl.copyAudio = pl.audio != nil && pl.audio.Codec == "aac"
	}
	if delayMs != 0 {
		pl.delayMs, pl.copyAudio = delayMs, false
		pl.reason = "The sound is being moved to match the picture."
	}
	if small && p.Video != nil {
		pl.small, pl.copyVideo = true, false
		pl.reason = "The video is being compressed to use less data."
	}
	return pl
}

const maxDelayMs = 10_000

// audioFilter moves the sound by delayMs. It counts samples, not timestamps, so
// that it also works part of the way into a file.
func audioFilter(delayMs int) string {
	if delayMs > 0 {
		return fmt.Sprintf("adelay=%d:all=1", delayMs)
	}
	return fmt.Sprintf("aresample=48000,atrim=start_sample=%d,asetpts=PTS-%.3f/TB", -delayMs*48, float64(-delayMs)/1000)
}

func pickAudio(tracks []media.Audio, index *int) *media.Audio {
	if len(tracks) == 0 {
		return nil
	}
	pick := &tracks[0]
	for i := range tracks {
		if index != nil && tracks[i].Index == *index {
			return &tracks[i]
		}
		if tracks[i].Default && !pick.Default {
			pick = &tracks[i]
		}
	}
	return pick
}
