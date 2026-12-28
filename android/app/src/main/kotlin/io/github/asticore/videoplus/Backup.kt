package io.github.asticore.videoplus

import android.Manifest
import android.annotation.SuppressLint
import android.content.ContentUris
import android.content.Context
import android.content.SharedPreferences
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.MediaStore
import androidx.core.content.ContextCompat
import androidx.core.content.edit
import androidx.work.Constraints
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.io.IOException
import java.security.MessageDigest
import java.util.concurrent.TimeUnit

/** A photo or video on the phone. */
class Media(val uri: Uri, val name: String, val size: Long, val modified: Long) {
    val key get() = "${uri.lastPathSegment}:$size:$modified"
}

/**
 * Copies the phone's photos into the signed-in person's own space on the server. The server is
 * asked each time what it has; the phone only remembers checksums, so as not to work them out again.
 */
@SuppressLint("StaticFieldLeak") // the application context
object Backup {
    private const val PERIODIC = "backup"
    private const val NOW = "backup-now"
    private const val BATCH = 200

    private lateinit var context: Context
    private lateinit var prefs: SharedPreferences
    private lateinit var sums: SharedPreferences
    private val running = Mutex()

    fun init(app: Context) {
        context = app
        prefs = app.getSharedPreferences("backup", Context.MODE_PRIVATE)
        sums = app.getSharedPreferences("checksums", Context.MODE_PRIVATE)
    }

    val enabled get() = prefs.getBoolean("enabled", false)
    var wifiOnly: Boolean
        get() = prefs.getBoolean("wifiOnly", true)
        set(v) { prefs.edit { putBoolean("wifiOnly", v) }; schedule() }
    var videos: Boolean
        get() = prefs.getBoolean("videos", true)
        set(v) = prefs.edit { putBoolean("videos", v) }

    /** What happened last, for the screen. */
    var status: String
        get() = prefs.getString("status", "").orEmpty()
        private set(v) = prefs.edit { putString("status", v) }

    /** What must be allowed first. Without the location permission Android removes where a photo was taken. */
    fun permissions(): Array<String> = buildList {
        if (Build.VERSION.SDK_INT >= 33) {
            add(Manifest.permission.READ_MEDIA_IMAGES)
            add(Manifest.permission.READ_MEDIA_VIDEO)
        } else add(Manifest.permission.READ_EXTERNAL_STORAGE)
        if (Build.VERSION.SDK_INT >= 29) add(Manifest.permission.ACCESS_MEDIA_LOCATION)
    }.toTypedArray()

    private fun granted(p: String) = ContextCompat.checkSelfPermission(context, p) == PackageManager.PERMISSION_GRANTED

    fun allowed(): Boolean {
        // Android 14 lets people share only some photos. Those are then backed up.
        val some = Build.VERSION.SDK_INT >= 34 && granted(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED)
        return permissions().all { granted(it) || some && (it == Manifest.permission.READ_MEDIA_IMAGES || it == Manifest.permission.READ_MEDIA_VIDEO) }
    }

    /** Turns backup on for the person who is signed in now, and only for them. */
    suspend fun enable() {
        val me = Server.call("GET", "/api/me")
        prefs.edit { putBoolean("enabled", true).putString("server", Server.base).putLong("user", me.getLong("id")) }
        status = ""
        schedule()
        now()
    }

    fun disable() {
        prefs.edit { putBoolean("enabled", false) }
        status = ""
        WorkManager.getInstance(context).run { cancelUniqueWork(PERIODIC); cancelUniqueWork(NOW) }
    }

    private fun constraints() = Constraints.Builder().setRequiredNetworkType(if (wifiOnly) NetworkType.UNMETERED else NetworkType.CONNECTED).build()

    private fun schedule() {
        if (!enabled) return
        WorkManager.getInstance(context).enqueueUniquePeriodicWork(PERIODIC, ExistingPeriodicWorkPolicy.UPDATE,
            PeriodicWorkRequestBuilder<BackupWorker>(1, TimeUnit.HOURS).setConstraints(constraints()).build())
    }

    fun now() {
        if (!enabled) return
        // Replacing skips the wait after a failed try, but must not stop a file that is being sent.
        val policy = if (running.isLocked) ExistingWorkPolicy.KEEP else ExistingWorkPolicy.REPLACE
        WorkManager.getInstance(context).enqueueUniqueWork(NOW, policy, OneTimeWorkRequestBuilder<BackupWorker>().setConstraints(constraints()).build())
    }

    /** Refuses to send one person's photos to whoever signed in after them. */
    private suspend fun checkAccount() {
        if (prefs.getString("server", null) != Server.base || Server.call("GET", "/api/me").getLong("id") != prefs.getLong("user", 0)) {
            throw ServerError(context.getString(R.string.backup_other_account), 403)
        }
    }

    private fun list(): List<Media> {
        val tables = buildList {
            add(MediaStore.Images.Media.EXTERNAL_CONTENT_URI)
            if (videos) add(MediaStore.Video.Media.EXTERNAL_CONTENT_URI)
        }
        val columns = arrayOf(MediaStore.MediaColumns._ID, MediaStore.MediaColumns.DISPLAY_NAME, MediaStore.MediaColumns.SIZE, MediaStore.MediaColumns.DATE_MODIFIED)
        return tables.flatMap { table ->
            buildList {
                context.contentResolver.query(table, columns, "${MediaStore.MediaColumns.SIZE} > 0", null, "${MediaStore.MediaColumns.DATE_MODIFIED} DESC")?.use { c ->
                    while (c.moveToNext()) add(Media(ContentUris.withAppendedId(table, c.getLong(0)), c.getString(1) ?: continue, c.getLong(2), c.getLong(3) * 1000))
                }
            }
        }
    }

    private fun open(m: Media) = context.contentResolver.openInputStream(if (Build.VERSION.SDK_INT >= 29) MediaStore.setRequireOriginal(m.uri) else m.uri)
        ?: throw IOException("cannot open ${m.name}")

    /** The checksum and true length of the file as it would be sent. */
    private suspend fun sum(m: Media): Pair<String, Long> {
        sums.getString(m.key, null)?.split(' ')?.let { return it[0] to it[1].toLong() }
        val digest = MessageDigest.getInstance("SHA-256")
        var length = 0L
        open(m).use { input ->
            val buffer = ByteArray(1 shl 16)
            while (true) {
                currentCoroutineContext().ensureActive()
                val n = input.read(buffer)
                if (n < 0) break
                digest.update(buffer, 0, n)
                length += n
            }
        }
        val sha = digest.digest().joinToString("") { "%02x".format(it) }
        sums.edit { putString(m.key, "$sha $length") }
        return sha to length
    }

    /** Asks the server about some files. A file that cannot be read is left out. */
    private suspend fun check(files: List<Media>): List<Triple<Media, Pair<String, Long>, String>> {
        val known = files.mapNotNull { m -> try { m to sum(m) } catch (_: IOException) { null } catch (_: SecurityException) { null } }
        if (known.isEmpty()) return emptyList()
        val body = JSONArray(known.map { JSONObject().put("sha256", it.second.first).put("size", it.second.second) })
        val states = Server.list("POST", "/api/photos/uploads/check", JSONObject().put("files", body))
        return known.mapIndexed { i, (m, s) -> Triple(m, s, states.getJSONObject(i).getString("state")) }
    }

    /** Sends what the server does not have. Returns false when it is worth trying again later. */
    suspend fun run(): Boolean = withContext(Dispatchers.IO) {
        running.withLock {
            if (!enabled) return@withLock true
            if (!allowed()) { status = context.getString(R.string.backup_no_permission); return@withLock true }
            try {
                checkAccount()
                status = context.getString(R.string.backup_checking)
                var sent = 0
                var safe = 0
                var failed = 0
                var problem = ""
                val files = list()
                for (batch in files.chunked(BATCH)) {
                    for ((m, s, state) in check(batch)) {
                        currentCoroutineContext().ensureActive()
                        // "deleted" was binned on the server on purpose, so it is not sent again.
                        if (state == "here") safe++
                        if (state != "missing") continue
                        if (!enabled) return@withLock true
                        status = context.getString(R.string.backup_sending, m.name)
                        try {
                            val answer = open(m).use { Server.upload("/api/photos/uploads?name=${Uri.encode(m.name)}&modified=${m.modified}", it, s.second) }
                            if (answer.getString("sha256") != s.first) {
                                sums.edit { remove(m.key) } // it changed since it was read
                                throw ServerError(context.getString(R.string.backup_changed, m.name), 409)
                            }
                            sent++
                            safe++
                        } catch (e: ServerError) {
                            if (e.status == 0) sums.edit { remove(m.key) } // in case the file is not what was read before
                            if (e.status == 0 || e.status == 401) throw e
                            failed++
                            problem = e.message.orEmpty()
                        } catch (e: IOException) {
                            failed++
                            problem = e.message.orEmpty()
                        }
                    }
                }
                status = if (failed > 0) context.getString(R.string.backup_some_failed, safe, files.size, problem)
                else context.getString(R.string.backup_done, safe, files.size, sent)
                true
            } catch (e: ServerError) {
                status = e.message.orEmpty()
                e.status != 0 // try again when the server cannot be reached
            }
        }
    }

    /**
     * The files that can leave the phone: those the server says it has, complete, right now.
     * Also returns how many bytes they take up.
     */
    suspend fun removable(limit: Int): Pair<List<Uri>, Long> = withContext(Dispatchers.IO) {
        running.withLock {
            checkAccount()
            val out = mutableListOf<Uri>()
            var bytes = 0L
            for (batch in list().chunked(BATCH)) {
                for ((m, _, state) in check(batch)) {
                    if (state != "here" || out.size >= limit) continue
                    out += m.uri
                    bytes += m.size
                }
                if (out.size >= limit) break
            }
            out to bytes
        }
    }
}
