package io.github.asticore.videoplus

import android.net.Uri
import androidx.media3.common.C
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.IOException

private val timing = Regex("""^((?:\d+:)?\d\d:\d\d\.\d{3})[ \t]+-->[ \t]+((?:\d+:)?\d\d:\d\d\.\d{3})(.*)$""", RegexOption.MULTILINE)

/** Moves WebVTT cues earlier by ms, and drops those that end before the start. */
fun shiftVtt(text: String, ms: Long): String {
    if (ms == 0L) return text
    return text.replace("\r\n", "\n").split(Regex("\n{2,}")).mapNotNull { block ->
        val m = timing.find(block) ?: return@mapNotNull block
        val end = millis(m.groupValues[2]) - ms
        if (end <= 0) return@mapNotNull null
        block.replaceRange(m.range, "${stamp(maxOf(0, millis(m.groupValues[1]) - ms))} --> ${stamp(end)}${m.groupValues[3]}")
    }.joinToString("\n\n")
}

private fun millis(t: String): Long = t.substringBefore('.').split(':').fold(0L) { sum, part -> sum * 60 + part.toLong() } * 1000 + t.substringAfter('.').toLong()

private fun stamp(ms: Long) = "%02d:%02d:%02d.%03d".format(java.util.Locale.ROOT, ms / 3_600_000, ms / 60_000 % 60, ms / 1000 % 60, ms % 1000)

private const val SHIFT = "vp-shift"

/** Marks a subtitle address so that [SubtitleSource] handles it. */
fun shifted(url: Uri, ms: Long): Uri = url.buildUpon().appendQueryParameter(SHIFT, ms.toString()).build()

/**
 * Reads everything through [up]. Subtitles are moved to match a stream that starts part of the
 * way in, and ones that fail to load are left empty so that the video keeps playing.
 */
@UnstableApi
class SubtitleSource(private val up: DataSource, private val failed: () -> Unit) : DataSource by up {
    private var body: ByteArrayInputStream? = null
    private var uri: Uri? = null

    override fun open(spec: DataSpec): Long {
        val shift = if (spec.uri.isHierarchical) spec.uri.getQueryParameter(SHIFT)?.toLong() else null
        if (shift == null) return up.open(spec)
        uri = spec.uri
        val raw = try {
            up.open(DataSpec(spec.uri.buildUpon().clearQuery().build()))
            val all = ByteArrayOutputStream()
            val part = ByteArray(16 * 1024)
            while (true) {
                val n = up.read(part, 0, part.size)
                if (n == C.RESULT_END_OF_INPUT) break
                all.write(part, 0, n)
            }
            shiftVtt(all.toString("UTF-8"), shift)
        } catch (e: IOException) {
            if (Thread.interrupted() || e is java.io.InterruptedIOException && e !is java.net.SocketTimeoutException) throw e // the player closed
            failed()
            "WEBVTT\n"
        } finally {
            try { up.close() } catch (_: IOException) {}
        }.toByteArray()
        val from = minOf(spec.position, raw.size.toLong()).toInt()
        body = ByteArrayInputStream(raw, from, raw.size - from)
        return (raw.size - from).toLong()
    }

    override fun read(buffer: ByteArray, offset: Int, length: Int): Int = body?.read(buffer, offset, length) ?: up.read(buffer, offset, length)

    override fun getUri(): Uri? = if (body != null) uri else up.uri

    override fun getResponseHeaders(): Map<String, List<String>> = if (body != null) emptyMap() else up.responseHeaders

    override fun close() {
        if (body != null) body = null else up.close()
    }
}
