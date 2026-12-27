package io.github.asticore.videoplus

import android.media.MediaCodecList
import org.json.JSONArray
import org.json.JSONObject

/** What this phone can play, for the server to decide how to send a file. */
object Device {
    // The names on the left are FFmpeg's, which the server uses.
    private val video = mapOf(
        "h264" to "video/avc", "hevc" to "video/hevc", "vp8" to "video/x-vnd.on2.vp8", "vp9" to "video/x-vnd.on2.vp9",
        "av1" to "video/av01", "mpeg4" to "video/mp4v-es", "mpeg2video" to "video/mpeg2", "h263" to "video/3gpp",
    )
    private val audio = mapOf(
        "aac" to "audio/mp4a-latm", "mp3" to "audio/mpeg", "opus" to "audio/opus", "vorbis" to "audio/vorbis", "flac" to "audio/flac",
        "ac3" to "audio/ac3", "eac3" to "audio/eac3", "ac4" to "audio/ac4", "alac" to "audio/alac",
    )
    private val containers = listOf("mp4", "mkv", "webm", "mpegts", "mpeg", "mp3", "aac", "flac", "ogg", "wav", "flv")

    private val decoders by lazy {
        MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.filter { !it.isEncoder }.flatMap { it.supportedTypes.asList() }.map { it.lowercase() }.toSet()
    }

    /** With safe set, only what every phone plays, for a file that turned out not to work. */
    fun client(safe: Boolean): JSONObject = if (safe) {
        JSONObject().put("containers", JSONArray()).put("video", JSONArray(listOf("h264"))).put("audio", JSONArray(listOf("aac")))
    } else {
        JSONObject()
            .put("containers", JSONArray(containers))
            .put("video", JSONArray(video.filterValues { it in decoders }.keys))
            .put("audio", JSONArray(audio.filterValues { it in decoders }.keys + "pcm_s16le"))
    }
}
