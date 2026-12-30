package io.github.asticore.videoplus

import android.annotation.SuppressLint
import android.content.Context
import android.content.SharedPreferences
import android.webkit.CookieManager
import androidx.core.content.edit
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL

/** The message can be shown to the person. status is 0 when nothing answered. */
class ServerError(message: String, val status: Int) : IOException(message)

/**
 * The Video Plus server this phone is connected to. People sign in on the web pages shown in
 * the app, and requests made here use the same session cookie.
 */
@SuppressLint("StaticFieldLeak") // the application context
object Server {
    private lateinit var context: Context
    private lateinit var prefs: SharedPreferences

    fun init(app: Context) {
        context = app
        prefs = app.getSharedPreferences("server", Context.MODE_PRIVATE)
    }

    /** Such as http://192.168.1.20:8990, or null before the first connection. */
    var base: String?
        get() = prefs.getString("base", null)
        set(value) = prefs.edit { putString("base", value) }

    fun cookie(): String? = base?.let { CookieManager.getInstance().getCookie(it) }

    /** Every address this server has said it answers on. */
    var addresses: List<String>
        get() = prefs.getString("addresses", null)?.split('\n')?.filter { it.isNotEmpty() }.orEmpty()
        set(value) = prefs.edit { putString("addresses", value.joinToString("\n")) }

    /** Signs this phone in with a code made on a signed-in device. */
    suspend fun restore(origin: String, code: String, device: String) = withContext(Dispatchers.IO) {
        val c = URL("$origin/api/network/restore/redeem").openConnection() as HttpURLConnection
        try {
            c.connectTimeout = 4000
            c.readTimeout = 15000
            c.requestMethod = "POST"
            c.instanceFollowRedirects = false
            c.doOutput = true
            c.setRequestProperty("Content-Type", "application/json")
            c.outputStream.use { it.write(JSONObject().put("code", code).put("device", device).toString().toByteArray()) }
            if (c.responseCode == 404) throw ServerError(context.getString(R.string.restore_missing), 404)
            if (c.responseCode != 200) throw ServerError(context.getString(R.string.restore_bad), c.responseCode)
            val token = JSONObject(c.inputStream.reader().readText()).getString("token")
            CookieManager.getInstance().apply {
                setCookie(origin, "videoplus_session=$token; Path=/; Max-Age=5184000; HttpOnly; SameSite=Lax")
                flush()
            }
        } catch (_: JSONException) {
            throw ServerError(context.getString(R.string.no_server), 0)
        } finally {
            c.disconnect()
        }
    }

    /** Remembers this server's other addresses, so that a change of one does not cut the phone off. */
    suspend fun learnAddresses() {
        val here = base ?: return
        try {
            val answer = call("GET", "/api/network/servers")
            val mine = answer.optString("serverId")
            val all = answer.optJSONArray("servers") ?: return
            for (i in 0 until all.length()) {
                val s = all.getJSONObject(i)
                if (s.optString("id") != mine) continue
                val urls = s.getJSONArray("urls")
                addresses = (listOf(here) + (0 until urls.length()).mapNotNull { Address.origin(urls.getString(it)) }).distinct()
            }
        } catch (_: IOException) {
        } catch (_: JSONException) {
        }
    }

    /**
     * Moves to another known address when the usual one is silent. Only https is moved to,
     * because the session cookie goes with it.
     */
    suspend fun failOver(): Boolean {
        val old = base ?: return false
        val session = cookie()?.split(';')?.map { it.trim() }?.firstOrNull { it.startsWith("videoplus_session=") } ?: return false
        for (other in addresses) {
            if (other == old || !other.startsWith("https://")) continue
            if (find(other) == null) continue
            CookieManager.getInstance().setCookie(other, "$session; Path=/; Max-Age=5184000; HttpOnly; Secure; SameSite=Lax")
            base = other
            return true
        }
        return false
    }

    /** Finds the server at a typed address. Returns null when nothing there is Video Plus. */
    suspend fun find(typed: String): String? = withContext(Dispatchers.IO) {
        Address.candidates(typed).firstNotNullOfOrNull { probe(it, true) }
    }

    private fun probe(origin: String, follow: Boolean): String? {
        val c = URL("$origin/api/status").openConnection() as HttpURLConnection
        try {
            c.connectTimeout = 4000
            c.readTimeout = 6000
            c.instanceFollowRedirects = false
            if (c.responseCode in 300..399) {
                // Usually http to https on the same host.
                val to = c.getHeaderField("Location")?.let { Address.origin(URL(c.url, it).toString()) }
                return if (follow && to != null) probe(to, false) else null
            }
            if (c.responseCode != 200) return null
            return if (JSONObject(c.inputStream.reader().readText()).has("needsSetup")) Address.origin(origin) else null
        } catch (_: IOException) {
            return null
        } catch (_: JSONException) {
            return null
        } finally {
            c.disconnect()
        }
    }

    /** Calls the server. An empty answer gives an empty object. */
    suspend fun call(method: String, path: String, body: JSONObject? = null): JSONObject =
        try { JSONObject(text(method, path, body)) } catch (_: JSONException) { JSONObject() }

    /** For answers that are a list. */
    suspend fun list(method: String, path: String, body: JSONObject? = null): JSONArray =
        try { JSONArray(text(method, path, body)) } catch (_: JSONException) { throw ServerError(context.getString(R.string.no_server), 0) }

    /** Sends a file as it is read, so that a large video does not have to fit in memory. */
    fun upload(path: String, from: InputStream, length: Long): JSONObject {
        val c = URL((base ?: throw ServerError(context.getString(R.string.no_server), 0)) + path).openConnection() as HttpURLConnection
        try {
            c.requestMethod = "PUT"
            c.connectTimeout = 10_000
            c.readTimeout = 120_000
            cookie()?.let { c.setRequestProperty("Cookie", it) }
            c.setRequestProperty("Content-Type", "application/octet-stream")
            c.doOutput = true
            c.setFixedLengthStreamingMode(length)
            c.outputStream.use { from.copyTo(it, 1 shl 16) }
            val status = c.responseCode
            val text = (if (status < 400) c.inputStream else c.errorStream)?.reader()?.use { it.readText() }.orEmpty()
            val json = try { JSONObject(text) } catch (_: JSONException) { JSONObject() }
            if (status !in 200..299) throw ServerError(json.optString("error").ifEmpty { context.getString(R.string.server_answered, status) }, status)
            return json
        } catch (e: ServerError) {
            throw e
        } catch (_: IOException) {
            throw ServerError(context.getString(R.string.no_server), 0)
        } finally {
            c.disconnect()
        }
    }

    private suspend fun text(method: String, path: String, body: JSONObject?): String {
        val base = base ?: throw ServerError(context.getString(R.string.no_server), 0)
        val cookie = cookie()
        return withContext(Dispatchers.IO) {
            val c = URL(base + path).openConnection() as HttpURLConnection
            try {
                c.requestMethod = method
                c.connectTimeout = 10_000
                c.readTimeout = 40_000 // starting a conversion can take a while
                if (cookie != null) c.setRequestProperty("Cookie", cookie)
                if (body != null) {
                    c.doOutput = true
                    c.setRequestProperty("Content-Type", "application/json")
                    c.outputStream.use { it.write(body.toString().toByteArray()) }
                }
                val status = c.responseCode
                val text = (if (status < 400) c.inputStream else c.errorStream)?.reader()?.use { it.readText() }.orEmpty()
                val json = try { JSONObject(text) } catch (_: JSONException) { JSONObject() }
                if (status !in 200..299) throw ServerError(json.optString("error").ifEmpty { context.getString(R.string.server_answered, status) }, status)
                text
            } catch (e: ServerError) {
                throw e
            } catch (_: IOException) {
                throw ServerError(context.getString(R.string.no_server), 0)
            } finally {
                c.disconnect()
            }
        }
    }

    /** The server knows why a stream failed. The player only knows that it did. */
    suspend fun explain(path: String): String? = try {
        val cookie = cookie()
        withContext(Dispatchers.IO) {
            val c = URL(base + path).openConnection() as HttpURLConnection
            try {
                c.connectTimeout = 10_000
                c.readTimeout = 40_000
                c.setRequestProperty("Range", "bytes=0-0")
                if (cookie != null) c.setRequestProperty("Cookie", cookie)
                if (c.responseCode < 400) null else JSONObject(c.errorStream.reader().readText()).optString("error").ifEmpty { null }
            } finally {
                c.disconnect()
            }
        }
    } catch (_: IOException) {
        context.getString(R.string.no_server)
    } catch (_: JSONException) {
        null
    }
}
