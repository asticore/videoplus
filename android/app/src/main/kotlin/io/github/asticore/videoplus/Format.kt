package io.github.asticore.videoplus

import org.json.JSONObject
import java.util.Locale

fun clock(ms: Long): String {
    val s = maxOf(0, ms / 1000)
    return if (s >= 3600) "%d:%02d:%02d".format(Locale.ROOT, s / 3600, s / 60 % 60, s % 60) else "%d:%02d".format(Locale.ROOT, s / 60, s % 60)
}

fun size(bytes: Long): String {
    val units = listOf("B", "KB", "MB", "GB", "TB")
    var n = bytes.toDouble()
    var i = 0
    while (n >= 1000 && i < units.lastIndex) { n /= 1000; i++ }
    return (if (n < 10 && i > 0) "%.1f" else "%.0f").format(n) + " " + units[i]
}

/** The first and second line that name an item: a show and its episode, or a movie and its year. */
fun names(item: JSONObject): Pair<String, String> {
    val title = item.getString("title")
    if (item.getString("type") == "episode") {
        return item.optString("parentTitle").ifEmpty { title } to "S${item.optInt("season")} E${item.optInt("number")} · $title"
    }
    return title to item.optInt("year").let { if (it > 0) it.toString() else "" }
}
