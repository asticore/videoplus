package io.github.asticore.videoplus

import android.annotation.SuppressLint
import android.content.Context
import android.content.SharedPreferences
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import android.util.JsonReader
import android.util.JsonToken
import androidx.core.content.edit
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONException
import org.json.JSONObject
import java.io.BufferedReader
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL
import java.net.URLEncoder
import java.security.GeneralSecurityException
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** A person's own TV provider: a channel list address, or an Xtream server with a user name. */
data class TvLogin(val address: String, val user: String = "", val password: String = "")

data class TvChannel(val name: String, val url: String, val group: String = "", val userAgent: String = "", val referrer: String = "")

/** Why the channels could not be loaded, as a string resource. It never holds the address, which can contain the password. */
class TvError(val text: Int) : IOException()

/**
 * Live TV that the phone fetches and plays itself. Nothing here talks to the Video Plus server,
 * and the login never leaves the phone except to go to the provider.
 */
@SuppressLint("StaticFieldLeak") // the application context
object Tv {
    private const val KEY = "tv"
    private lateinit var prefs: SharedPreferences

    /** The loaded list, shared with the player. Kept in memory only, since addresses can hold the password. */
    var channels = emptyList<TvChannel>()

    fun init(app: Context) {
        prefs = app.getSharedPreferences("tv", Context.MODE_PRIVATE)
    }

    // The key is made inside Android's key store and cannot be read out of it.
    private fun key(): SecretKey {
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (store.getKey(KEY, null) as SecretKey?)?.let { return it }
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore").apply {
            init(
                KeyGenParameterSpec.Builder(KEY, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                    .setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build(),
            )
        }.generateKey()
    }

    var login: TvLogin?
        get() = try {
            prefs.getString("login", null)?.let { saved ->
                val (iv, data) = saved.split(':').map { Base64.decode(it, Base64.NO_WRAP) }
                val c = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, iv)) }
                val o = JSONObject(String(c.doFinal(data)))
                TvLogin(o.getString("address"), o.optString("user"), o.optString("password"))
            }
        } catch (_: GeneralSecurityException) {
            null // the key is gone, so ask again
        } catch (_: JSONException) {
            null
        }
        set(value) {
            if (value == null) {
                channels = emptyList()
                return prefs.edit { clear() }
            }
            val c = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.ENCRYPT_MODE, key()) }
            val data = c.doFinal(JSONObject().put("address", value.address).put("user", value.user).put("password", value.password).toString().toByteArray())
            prefs.edit { putString("login", Base64.encodeToString(c.iv, Base64.NO_WRAP) + ":" + Base64.encodeToString(data, Base64.NO_WRAP)) }
        }

    suspend fun load(login: TvLogin): List<TvChannel> = withContext(Dispatchers.IO) {
        try {
            val found = if (login.user.isEmpty()) fetch(withScheme(login.address)) { TvList.m3u(it.bufferedReader()) } else xtream(login)
            found.ifEmpty { throw TvError(R.string.tv_none) }
        } catch (e: TvError) {
            throw e
        } catch (_: IOException) {
            throw TvError(R.string.tv_unreachable)
        } catch (_: JSONException) {
            throw TvError(R.string.tv_not_xtream)
        } catch (_: IllegalStateException) { // JsonReader's answer to the wrong shape
            throw TvError(R.string.tv_not_xtream)
        }
    }

    private fun withScheme(address: String) = if ("://" in address) address else "http://$address"

    private fun <T> fetch(url: String, read: (InputStream) -> T): T {
        val c = URL(url).openConnection() as? HttpURLConnection ?: throw TvError(R.string.tv_unreachable)
        try {
            c.connectTimeout = 15_000
            c.readTimeout = 60_000
            if (c.responseCode == 401 || c.responseCode == 403) throw TvError(R.string.tv_refused)
            if (c.responseCode != 200) throw TvError(R.string.tv_unreachable)
            return c.inputStream.use(read)
        } finally {
            c.disconnect()
        }
    }

    private fun xtream(login: TvLogin): List<TvChannel> {
        val base = TvList.xtreamBase(withScheme(login.address))
        val api = "$base/player_api.php?username=${URLEncoder.encode(login.user, "UTF-8")}&password=${URLEncoder.encode(login.password, "UTF-8")}"
        val account = fetch(api) { JSONObject(it.reader().readText()) }.getJSONObject("user_info")
        if (account.optString("auth") !in listOf("1", "true")) throw TvError(R.string.tv_refused)
        val formats = account.optJSONArray("allowed_output_formats")?.let { a -> List(a.length()) { a.optString(it) } }.orEmpty()
        val ext = if ("m3u8" in formats) "m3u8" else "ts"

        val groups = rows("$api&action=get_live_categories").associate { it["category_id"].orEmpty() to it["category_name"].orEmpty() }
        return rows("$api&action=get_live_streams").mapNotNull {
            val id = it["stream_id"]?.toLongOrNull() ?: return@mapNotNull null
            TvChannel(it["name"].orEmpty().trim(), TvList.xtreamStream(base, login.user, login.password, id, ext), groups[it["category_id"]].orEmpty())
        }
    }

    /** A list of objects, read one at a time because these lists reach tens of thousands. */
    private fun rows(url: String): List<Map<String, String>> = fetch(url) { input ->
        JsonReader(input.reader()).use { r ->
            val all = ArrayList<Map<String, String>>()
            r.beginArray()
            while (r.hasNext()) {
                val row = HashMap<String, String>()
                r.beginObject()
                while (r.hasNext()) {
                    val name = r.nextName()
                    // Panels send the same field as a number or as text.
                    when (r.peek()) {
                        JsonToken.STRING, JsonToken.NUMBER -> row[name] = r.nextString()
                        else -> r.skipValue()
                    }
                }
                r.endObject()
                all += row
            }
            r.endArray()
            all
        }
    }
}

/** Reading addresses and channel lists, free of Android so that it can be tested anywhere. */
object TvList {
    private val attribute = Regex("""([A-Za-z0-9_-]+)="([^"]*)"""")

    /** Accepts a server address, or any address copied from a provider. */
    fun xtreamBase(address: String): String {
        var base = address.trim().substringBefore('?').trimEnd('/')
        for (end in listOf("/player_api.php", "/get.php", "/xmltv.php", "/c")) base = base.removeSuffix(end)
        return base
    }

    private fun segment(s: String) = URLEncoder.encode(s, "UTF-8").replace("+", "%20")

    fun xtreamStream(base: String, user: String, password: String, id: Long, ext: String) = "$base/live/${segment(user)}/${segment(password)}/$id.$ext"

    /** The channels in an M3U list. Films, episodes and kinds of address the player cannot open are left out. */
    fun m3u(text: BufferedReader): List<TvChannel> {
        val all = ArrayList<TvChannel>()
        var next: TvChannel? = null
        for (raw in text.lineSequence()) {
            val line = raw.trim().removePrefix("\uFEFF")
            when {
                line.startsWith("#EXTINF:") -> {
                    var quoted = false
                    val comma = line.indices.firstOrNull { if (line[it] == '"') quoted = !quoted; line[it] == ',' && !quoted } ?: line.lastIndexOf(',')
                    val info = if (comma < 0) line else line.substring(0, comma)
                    val a = attribute.findAll(info).associate { it.groupValues[1].lowercase() to it.groupValues[2].trim() }
                    val name = if (comma < 0) "" else line.substring(comma + 1).trim()
                    next = TvChannel(name.ifEmpty { a["tvg-name"].orEmpty() }, "", a["group-title"].orEmpty(), a["user-agent"].orEmpty(), a["referrer"].orEmpty())
                }
                line.startsWith("#EXTGRP:") -> next?.let { if (it.group.isEmpty()) next = it.copy(group = line.substringAfter(':').trim()) }
                line.startsWith("#EXTVLCOPT:") -> next?.let {
                    val value = line.substringAfter('=', "")
                    when (line.substringAfter(':').substringBefore('=').lowercase()) {
                        "http-user-agent" -> next = it.copy(userAgent = value)
                        "http-referrer" -> next = it.copy(referrer = value)
                    }
                }
                line.isEmpty() || line.startsWith("#") -> {}
                else -> {
                    val url = line.substringBefore('|')
                    val path = url.substringBefore('?').lowercase()
                    val web = url.startsWith("http://", true) || url.startsWith("https://", true)
                    val film = "/movie/" in path || "/series/" in path || listOf(".mp4", ".mkv", ".avi", ".mov", ".m4v", ".wmv").any { path.endsWith(it) }
                    if (web && !film) {
                        val c = next ?: TvChannel("", "")
                        all += c.copy(name = c.name.ifEmpty { path.substringAfterLast('/').substringBeforeLast('.') }, url = url)
                    }
                    next = null
                }
            }
        }
        return all
    }
}
