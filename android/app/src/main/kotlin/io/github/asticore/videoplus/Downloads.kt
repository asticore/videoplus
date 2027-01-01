package io.github.asticore.videoplus

import android.annotation.SuppressLint
import android.app.Activity
import android.app.AlertDialog
import android.app.DownloadManager
import android.content.Context
import android.content.SharedPreferences
import android.net.ConnectivityManager
import android.widget.Toast
import androidx.core.content.edit
import androidx.core.net.toUri
import org.json.JSONObject
import java.io.File

/** One downloaded title. key is unique across servers. */
class Download(val key: String, private val json: JSONObject) {
    val server: String get() = json.getString("server")
    val item: Long get() = json.getLong("item")
    val title: String get() = json.getString("title")
    val detail: String get() = json.getString("detail")
    val task: Long get() = json.getLong("task")
    val file: String get() = json.getString("file")
    val position: Long get() = json.optLong("position")
    fun at(position: Long) = Download(key, JSONObject(json.toString()).put("position", position))
    override fun toString() = json.toString()
}

/** Whole files kept on the phone. Android's own download service fetches them, so they continue in the background. */
@SuppressLint("StaticFieldLeak") // the application context
object Downloads {
    private const val FOLDER = "videos"
    private lateinit var context: Context
    private lateinit var prefs: SharedPreferences
    private val manager get() = context.getSystemService(DownloadManager::class.java)

    fun init(app: Context) {
        context = app
        prefs = app.getSharedPreferences("downloads", Context.MODE_PRIVATE)
    }

    fun all(): List<Download> = prefs.all.map { Download(it.key, JSONObject(it.value as String)) }.sortedWith(compareBy({ it.title }, { it.detail }))

    fun get(key: String): Download? = prefs.getString(key, null)?.let { Download(key, JSONObject(it)) }

    fun file(d: Download) = File(context.getExternalFilesDir(FOLDER), d.file)

    fun setPosition(key: String, position: Long) { get(key)?.let { prefs.edit { putString(key, it.at(position).toString()) } } }

    fun delete(d: Download) {
        manager.remove(d.task) // also stops it, and deletes what has arrived
        file(d).delete()
        prefs.edit { remove(d.key) }
    }

    /** Looks up an item and downloads its original file. Asks first when that would use mobile data. */
    suspend fun start(activity: Activity, item: Long) {
        try {
            val server = Server.base ?: return
            val key = "$server|$item"
            val info = Server.call("GET", "/api/items/$item")
            val (title, detail) = names(info)
            if (get(key) != null) return say(context.getString(R.string.download_exists, title))
            val files = info.getJSONArray("files")
            if (files.length() == 0) return say(context.getString(R.string.download_nothing, title))
            val file = files.getJSONObject(0)
            val bytes = file.getLong("size")
            val free = context.getExternalFilesDir(FOLDER)?.usableSpace ?: 0
            // Leave some room, because phones misbehave when they are completely full.
            if (free < bytes + 200_000_000) return say(context.getString(R.string.download_space, title, size(bytes), size(free)))
            val id = file.getLong("id")
            val name = "$item-$id-${System.currentTimeMillis()}." + file.getString("name").substringAfterLast('.', "mp4")
            val go = {
                val request = DownloadManager.Request("$server/api/files/$id/stream?download=1".toUri())
                    .addRequestHeader("Cookie", Server.cookie().orEmpty())
                    .setTitle(listOf(title, detail).filter { it.isNotEmpty() }.joinToString(" · "))
                    .setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED)
                    .setDestinationInExternalFilesDir(context, FOLDER, name)
                val json = JSONObject().put("server", server).put("item", item).put("title", title).put("detail", detail)
                    .put("file", name).put("task", manager.enqueue(request)).put("position", info.optLong("position"))
                prefs.edit { putString(key, json.toString()) }
                say(context.getString(R.string.download_started, title))
            }
            if (!context.getSystemService(ConnectivityManager::class.java).isActiveNetworkMetered) go()
            else if (!activity.isFinishing) AlertDialog.Builder(activity).setMessage(context.getString(R.string.download_metered, size(bytes)))
                .setPositiveButton(R.string.download) { _, _ -> go() }.setNegativeButton(R.string.cancel, null).show()
        } catch (e: ServerError) {
            say(e.message.orEmpty())
        }
    }

    class State(val text: String, val ready: Boolean, val running: Boolean)

    fun state(d: Download): State {
        manager.query(DownloadManager.Query().setFilterById(d.task))?.use { c ->
            if (!c.moveToFirst()) return@use
            fun long(name: String) = c.getLong(c.getColumnIndexOrThrow(name))
            val done = long(DownloadManager.COLUMN_BYTES_DOWNLOADED_SO_FAR)
            when (long(DownloadManager.COLUMN_STATUS).toInt()) {
                DownloadManager.STATUS_PENDING -> return State(context.getString(R.string.waiting), false, true)
                DownloadManager.STATUS_PAUSED -> return State(context.getString(R.string.waiting_network), false, true)
                DownloadManager.STATUS_RUNNING ->
                    return State(context.getString(R.string.downloading, size(done), size(maxOf(done, long(DownloadManager.COLUMN_TOTAL_SIZE_BYTES)))), false, true)
                DownloadManager.STATUS_FAILED -> return State(context.getString(R.string.download_failed), false, false)
            }
            val f = file(d)
            return if (f.exists()) State(context.getString(R.string.downloaded, size(f.length())), true, false) else State(context.getString(R.string.file_gone), false, false)
        }
        // Android forgets finished downloads after a while. An unfinished one would be shorter, but it is never forgotten.
        val f = file(d)
        return if (f.exists()) State(context.getString(R.string.downloaded, size(f.length())), true, false) else State(context.getString(R.string.download_failed), false, false)
    }

    private fun say(text: String) = Toast.makeText(context, text, Toast.LENGTH_LONG).show()
}
