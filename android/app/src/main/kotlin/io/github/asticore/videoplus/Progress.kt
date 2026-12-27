package io.github.asticore.videoplus

import android.content.Context
import android.content.SharedPreferences
import androidx.core.content.edit
import kotlinx.coroutines.launch
import org.json.JSONObject

/** Sends watch positions to the server, and keeps those it could not send for later. */
object Progress {
    private lateinit var unsent: SharedPreferences

    fun init(app: Context) { unsent = app.getSharedPreferences("progress", Context.MODE_PRIVATE) }

    fun save(server: String, item: Long, position: Long, length: Long) {
        val body = JSONObject().put("position", position).put("length", length)
        unsent.edit { putString("$server|$item", body.toString()) }
        send()
    }

    fun send() {
        val base = Server.base ?: return
        App.scope.launch {
            for ((key, value) in unsent.all) {
                val (server, item) = key.split('|')
                if (server != base) continue
                try {
                    Server.call("PUT", "/api/items/$item/progress", JSONObject(value as String))
                } catch (e: ServerError) {
                    if (e.status == 0 || e.status == 401 || e.status >= 500) return@launch // try again another time
                }
                // A newer position may have been saved meanwhile.
                if (unsent.getString(key, null) == value) unsent.edit { remove(key) }
            }
        }
    }
}
