package playback

import (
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
