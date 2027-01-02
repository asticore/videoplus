package io.github.asticore.videoplus

import android.annotation.SuppressLint
import android.app.AlertDialog
import android.app.PictureInPictureParams
import android.content.Context
import android.content.Intent
import android.content.res.Configuration
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.util.Rational
import android.view.GestureDetector
import android.view.KeyEvent
import android.view.MotionEvent
import android.widget.SeekBar
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.annotation.OptIn
import androidx.core.net.toUri
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.core.view.isVisible
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.ForwardingPlayer
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.TrackSelectionOverride
import androidx.media3.common.Tracks
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DefaultDataSource
import androidx.media3.datasource.DefaultHttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.session.MediaSession
import io.github.asticore.videoplus.databinding.PlayerBinding
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.lang.ref.WeakReference
import org.json.JSONArray
import org.json.JSONObject
import java.util.Locale

/** Plays one item from the server, or one download. */
@OptIn(UnstableApi::class)
class PlayerActivity : ComponentActivity() {
    private lateinit var ui: PlayerBinding
    private lateinit var exo: ExoPlayer
    private lateinit var session: MediaSession

    private var item = 0L
    private var download: Download? = null // set when playing from the phone
    private var play: JSONObject? = null // the server's answer, null for a download
    private var opening: Job? = null
    private var next: Long? = null
    private var title = ""
    private var detail = ""

    // What the person picked, kept when the stream is opened again.
    private var fileId = 0L
    private var audioIndex: Int? = null
    private var maxHeight = 0
    private var textKey: String? = null // null follows the file, "" is off

    private var safe = false // the original did not play, so ask for a conversion
    private var retried = false
    private var pickTracks = false // the tracks of a new stream have not been chosen yet
    private var startAt = 0L
    private var dragging = false
    private var saved = 0L
    private var hideAt = 0L

    /** Where the stream begins in the video. Converted streams start where they were asked to. */
    private val offset get() = play?.optLong("startMs") ?: 0
    private val direct get() = play?.optString("mode") != "hls"
    private val total get() = play?.optLong("durationMs")?.takeIf { it > 0 } ?: exo.duration.takeIf { it != C.TIME_UNSET } ?: 0
    private val now get() = if (exo.playbackState == Player.STATE_IDLE || opening?.isActive == true) startAt else offset + exo.currentPosition

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        enableEdgeToEdge()
        ui = PlayerBinding.inflate(layoutInflater)
        setContentView(ui.root)
        WindowInsetsControllerCompat(window, ui.root).run {
            systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            hide(WindowInsetsCompat.Type.systemBars())
        }
        ViewCompat.setOnApplyWindowInsetsListener(ui.root) { _, insets ->
            val i = insets.getInsets(WindowInsetsCompat.Type.displayCutout() or WindowInsetsCompat.Type.mandatorySystemGestures())
            val pad = (16 * resources.displayMetrics.density).toInt()
            ui.top.setPadding(maxOf(pad, i.left), pad / 2, maxOf(pad, i.right), ui.top.paddingBottom)
            ui.bottom.setPadding(maxOf(pad, i.left), ui.bottom.paddingTop, maxOf(pad, i.right), maxOf(pad / 2, i.bottom))
            insets
        }
        makePlayer()
        makeControls()
        current = WeakReference(this)
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.STARTED) {
                while (true) { tick(); delay(500) }
            }
        }
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.STARTED) {
                while (true) {
                    delay(30_000)
                    val id = play?.optString("sessionId").orEmpty()
                    if (id.isNotEmpty()) try { Server.call("POST", "/api/streams/$id/ping") } catch (_: ServerError) {}
                }
            }
        }
        begin(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        leave()
        setIntent(intent)
        begin(intent)
    }

    private fun makePlayer() {
        val http = DefaultHttpDataSource.Factory().setConnectTimeoutMs(10_000).setReadTimeoutMs(60_000)
        Server.cookie()?.let { http.setDefaultRequestProperties(mapOf("Cookie" to it)) }
        val files = DefaultDataSource.Factory(this, http)
        val source = DataSource.Factory {
            SubtitleSource(files.createDataSource()) { runOnUiThread { Toast.makeText(this, R.string.subtitles_failed, Toast.LENGTH_LONG).show() } }
        }
        exo = ExoPlayer.Builder(this).setMediaSourceFactory(DefaultMediaSourceFactory(source)).setHandleAudioBecomingNoisy(true)
            .setAudioAttributes(AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_MOVIE).build(), true).build()
        exo.addListener(object : Player.Listener {
            override fun onPlayerError(error: PlaybackException) = failed(error)
            override fun onTracksChanged(tracks: Tracks) = chooseTracks(tracks)
            override fun onPlayWhenReadyChanged(playing: Boolean, reason: Int) {
                ui.toggle.setText(if (playing) R.string.pause else R.string.play)
                ui.root.keepScreenOn = playing
                if (playing) wake() else { controls(true); save() }
                updatePip()
            }
            override fun onPlaybackStateChanged(state: Int) { if (state == Player.STATE_ENDED) ended() }
        })
        ui.video.player = exo
        session = MediaSession.Builder(this, Whole()).build()
    }

    /** What lock screens and headphones see: the whole video, not only the part being streamed. */
    private inner class Whole : ForwardingPlayer(exo) {
        override fun getDuration() = total
        override fun getContentDuration() = total
        override fun getCurrentPosition() = now
        override fun getContentPosition() = now
        override fun getBufferedPosition() = offset + exo.bufferedPosition
        override fun getContentBufferedPosition() = offset + exo.bufferedPosition
        override fun isCurrentMediaItemSeekable() = true
        override fun isCurrentMediaItemLive() = false
        override fun seekTo(positionMs: Long) = seek(positionMs)
        override fun seekTo(mediaItemIndex: Int, positionMs: Long) = seek(positionMs)
        override fun seekBack() = seek(now - 10_000)
        override fun seekForward() = seek(now + 10_000)
    }

    private fun makeControls() {
        ui.back.setOnClickListener { finish() }
        ui.toggle.setOnClickListener { toggle() }
        ui.rewind.setOnClickListener { seek(now - 10_000) }
        ui.forward.setOnClickListener { seek(now + 10_000) }
        ui.next.setOnClickListener { next?.let { startActivity(item(this, it)) } }
        ui.options.setOnClickListener { options() }
        ui.problemRetry.setOnClickListener { retried = false; open(now) }
        ui.seek.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(bar: SeekBar, value: Int, byUser: Boolean) {
                if (!byUser) return
                wake()
                if (dragging) showTime(value * 1000L) else seek(value * 1000L) // keys move it without dragging
            }
            override fun onStartTrackingTouch(bar: SeekBar) { dragging = true }
            override fun onStopTrackingTouch(bar: SeekBar) { dragging = false; seek(bar.progress * 1000L) }
        })
        val taps = GestureDetector(this, object : GestureDetector.SimpleOnGestureListener() {
            override fun onDown(e: MotionEvent) = true
            override fun onSingleTapConfirmed(e: MotionEvent): Boolean {
                if (ui.controls.isVisible) controls(false) else wake()
                return true
            }
            override fun onDoubleTap(e: MotionEvent): Boolean {
                seek(now + if (e.x < ui.root.width / 2f) -10_000 else 10_000)
                wake()
                return true
            }
        })
        @Suppress("ClickableViewAccessibility") // the buttons do the same things
        ui.root.setOnTouchListener { _, e -> taps.onTouchEvent(e) }
        // A screen reader or a remote control moves between buttons without touching the screen.
        ui.root.setOnClickListener { wake() }
    }

    @SuppressLint("RestrictedApi") // a known false alarm: the method is Android's own
    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (event.keyCode != KeyEvent.KEYCODE_BACK && !ui.controls.isVisible && event.action == KeyEvent.ACTION_DOWN) {
            wake()
            if (event.keyCode == KeyEvent.KEYCODE_DPAD_CENTER || event.keyCode == KeyEvent.KEYCODE_SPACE) toggle()
            ui.toggle.requestFocus()
            return true
        }
        wake()
        return super.dispatchKeyEvent(event)
    }

    // Pressing a button keeps the controls up. A button keeps the touch to itself, so it is noted here.
    override fun dispatchTouchEvent(event: MotionEvent): Boolean {
        hideAt = System.currentTimeMillis() + 4000
        return super.dispatchTouchEvent(event)
    }

    private fun begin(intent: Intent) {
        opening?.cancel()
        exo.stop()
        exo.clearMediaItems()
        play = null
        next = null
        fileId = 0
        audioIndex = null
        safe = false
        retried = false
        saved = 0
        startAt = 0
        ui.next.isVisible = false
        ui.problem.isVisible = false
        download = intent.getStringExtra(DOWNLOAD)?.let { Downloads.get(it) }
        item = download?.item ?: intent.getLongExtra(ITEM, 0)
        wake()
        val d = download
        if (d != null) {
            name(d.title, d.detail)
            if (!Downloads.file(d).exists()) problem(getString(R.string.file_gone)) else open(d.position)
            return
        }
        opening = lifecycleScope.launch {
            try {
                val info = Server.call("GET", "/api/items/$item")
                names(info).let { (a, b) -> name(a, b) }
                open(info.optLong("position"))
                if (info.getString("type") == "episode") {
                    next = findNext(info)
                    ui.next.isVisible = next != null
                }
            } catch (e: ServerError) { problem(e.message.orEmpty()) }
        }
    }

    private fun name(first: String, second: String) {
        title = first
        detail = second
        ui.title.text = first
        ui.detail.text = second
        ui.detail.isVisible = second.isNotEmpty()
    }

    private suspend fun findNext(episode: JSONObject): Long? = try {
        fun after(list: JSONArray, id: Long) = (0 until list.length()).firstOrNull { list.getJSONObject(it).getLong("id") == id }?.let { list.optJSONObject(it + 1) }
        val season = Server.call("GET", "/api/items/${episode.getLong("parentId")}")
        after(season.getJSONArray("children"), episode.getLong("id"))?.getLong("id") ?: run {
            if (season.isNull("parentId")) return@run null
            val show = Server.call("GET", "/api/items/${season.getLong("parentId")}")
            val later = after(show.getJSONArray("children"), season.getLong("id")) ?: return@run null
            Server.call("GET", "/api/items/${later.getLong("id")}").getJSONArray("children").optJSONObject(0)?.getLong("id")
        }
    } catch (_: ServerError) { null }

    /** Starts the stream at a position in the video. */
    private fun open(from: Long) {
        val replaces = play?.optString("sessionId").orEmpty()
        startAt = from
        ui.problem.isVisible = false
        val d = download
        if (d != null) {
            start(MediaItem.Builder().setUri(Uri.fromFile(Downloads.file(d))), from)
            return
        }
        exo.pauseAtEndOfMediaItems = false
        opening = lifecycleScope.launch {
            try {
                val ask = JSONObject().put("client", Device.client(safe)).put("fileId", fileId).put("startMs", from).put("maxHeight", maxHeight).put("replaces", replaces)
                audioIndex?.let { ask.put("audioIndex", it) }
                val p = Server.call("POST", "/api/items/$item/playback", ask)
                play = p
                val base = Server.base
                val media = MediaItem.Builder().setUri(base + p.getString("url"))
                if (!direct) media.setMimeType(MimeTypes.APPLICATION_M3U8)
                media.setSubtitleConfigurations(objects(p, "subtitles").filter {
                    // In the original file the player reads the embedded ones itself. The rest are separate files.
                    !direct || "/subtitles/x" in it.getString("url")
                }.map {
                    val flags = (if (it.optBoolean("default")) C.SELECTION_FLAG_DEFAULT else 0) or (if (it.optBoolean("forced")) C.SELECTION_FLAG_FORCED else 0)
                    MediaItem.SubtitleConfiguration.Builder(shifted((base + it.getString("url")).toUri(), offset)).setMimeType(MimeTypes.TEXT_VTT)
                        .setLanguage(it.optString("language").ifEmpty { null }).setLabel(it.optString("title").ifEmpty { null }).setSelectionFlags(flags).build()
                })
                start(media, from - offset)
            } catch (e: ServerError) { problem(e.message.orEmpty()) }
        }
    }

    private fun start(media: MediaItem.Builder, at: Long) {
        // A growing stream looks live. Never speed up or skip to catch up with it.
        media.setLiveConfiguration(MediaItem.LiveConfiguration.Builder().setMinPlaybackSpeed(1f).setMaxPlaybackSpeed(1f).build())
        media.setMediaMetadata(MediaMetadata.Builder().setTitle(title).setSubtitle(detail).setArtist(detail).build())
        pickTracks = true
        exo.trackSelectionParameters = exo.trackSelectionParameters.buildUpon().clearOverrides().setTrackTypeDisabled(C.TRACK_TYPE_TEXT, textKey == "").build()
        exo.setMediaItem(media.build(), maxOf(0, at))
        exo.prepare()
        exo.play()
    }

    private fun seek(to: Long) {
        val end = total
        val at = to.coerceIn(0, if (end > 1000) end - 1000 else maxOf(0, to))
        val inside = at - offset
        // A converted stream only reaches as far as it has been converted.
        if (direct || inside >= 0 && exo.duration != C.TIME_UNSET && inside < exo.duration - 1000) exo.seekTo(maxOf(0, inside)) else open(at)
        showTime(at)
    }

    private fun toggle() = if (exo.playWhenReady) exo.pause() else exo.play()

    private fun failed(error: PlaybackException) {
        val at = now
        if (!retried) {
            retried = true
            // 3000 to 4999 are files or codecs this phone cannot handle. The rest are connection problems and streams that ended.
            if (error.errorCode in 3000..4999 && download == null) safe = true
            if (download == null) return open(at)
        }
        startAt = at
        val url = play?.optString("url")
        lifecycleScope.launch { problem((if (download == null && url != null) Server.explain(url) else null) ?: getString(R.string.cannot_play)) }
    }

    private fun problem(text: String) {
        ui.problemText.text = text
        ui.problem.isVisible = true
        controls(true)
    }

    private fun ended() {
        startAt = total
        save(true)
        val n = next
        if (n != null) startActivity(item(this, n)) else finish()
    }

    // Tracks

    private fun groups(type: Int) = exo.currentTracks.groups.filter { it.type == type && it.length > 0 }

    private fun key(g: Tracks.Group) = g.getTrackFormat(0).run { "$language|$label|${selectionFlags and C.SELECTION_FLAG_FORCED}" }

    private fun chooseTracks(tracks: Tracks) {
        if (!pickTracks || tracks.isEmpty) return
        pickTracks = false
        // Android would pick by the phone's language. Use the track the server says is the main one.
        val p = play
        if (p != null && direct && !p.isNull("audioIndex")) {
            val at = objects(p, "audio").indexOfFirst { it.getInt("index") == p.getInt("audioIndex") }
            groups(C.TRACK_TYPE_AUDIO).getOrNull(at)?.let(::select)
        }
        textKey?.let { want -> groups(C.TRACK_TYPE_TEXT).firstOrNull { key(it) == want }?.let(::select) }
    }

    private fun select(g: Tracks.Group) {
        exo.trackSelectionParameters = exo.trackSelectionParameters.buildUpon().setTrackTypeDisabled(g.type, false)
            .setOverrideForType(TrackSelectionOverride(g.mediaTrackGroup, 0)).build()
    }

    // Options

    private fun options() {
        val p = play
        val list = mutableListOf<Pair<Int, () -> Unit>>()
        val text = groups(C.TRACK_TYPE_TEXT).filter { it.isTrackSupported(0) }
        if (text.isNotEmpty()) list += R.string.subtitles to {
            choose(R.string.subtitles, listOf(getString(R.string.off)) + text.mapIndexed { i, g -> label(g, i) }, text.indexOfFirst { it.isSelected } + 1) {
                textKey = if (it == 0) "" else key(text[it - 1])
                if (it == 0) exo.trackSelectionParameters = exo.trackSelectionParameters.buildUpon().setTrackTypeDisabled(C.TRACK_TYPE_TEXT, true).build() else select(text[it - 1])
            }
        }
        val sound = groups(C.TRACK_TYPE_AUDIO)
        val known = if (p != null) objects(p, "audio") else emptyList()
        if (sound.size > 1) list += R.string.audio to {
            choose(R.string.audio, sound.mapIndexed { i, g -> label(g, i) }, sound.indexOfFirst { it.isSelected }) {
                select(sound[it])
                if (known.size == sound.size) audioIndex = known[it].getInt("index")
            }
        } else if (known.size > 1) list += R.string.audio to {
            choose(R.string.audio, known.mapIndexed { i, a -> label(a.optString("language"), a.optString("title"), false, i) }, known.indexOfFirst { it.getInt("index") == p!!.optInt("audioIndex", -1) }) {
                audioIndex = known[it].getInt("index")
                open(now)
            }
        }
        if (p != null) {
            val height = p.optInt("height")
            val heights = listOf(0) + listOf(1440, 1080, 720, 480, 360).filter { it < height }
            if (heights.size > 1) list += R.string.quality to {
                choose(R.string.quality, heights.map { if (it == 0) "${getString(R.string.original)}, ${height}p" else "${it}p" }, heights.indexOf(maxHeight)) { maxHeight = heights[it]; open(now) }
            }
        }
        val speeds = listOf(0.5f, 0.75f, 1f, 1.25f, 1.5f, 2f)
        list += R.string.speed to { choose(R.string.speed, speeds.map { "$it×" }, speeds.indexOf(exo.playbackParameters.speed)) { exo.setPlaybackSpeed(speeds[it]) } }
        val versions = if (p != null) objects(p, "versions") else emptyList()
        if (versions.size > 1) list += R.string.version to {
            choose(R.string.version, versions.map { it.getString("name") }, versions.indexOfFirst { it.getLong("fileId") == p!!.getLong("fileId") }) {
                fileId = versions[it].getLong("fileId")
                audioIndex = null
                safe = false
                open(now)
            }
        }
        val chapters = if (p != null) objects(p, "chapters") else emptyList()
        if (chapters.size > 1) list += R.string.chapters to {
            choose(R.string.chapters, chapters.mapIndexed { i, c -> clock(c.getLong("startMs")) + "  " + c.optString("title").ifEmpty { getString(R.string.chapter, i + 1) } },
                chapters.indexOfLast { it.getLong("startMs") <= now }) { seek(chapters[it].getLong("startMs")) }
        }
        AlertDialog.Builder(this).setTitle(R.string.options).setItems(list.map { getString(it.first) }.toTypedArray()) { _, i -> list[i].second() }.show()
    }

    private fun choose(title: Int, names: List<String>, current: Int, done: (Int) -> Unit) {
        AlertDialog.Builder(this).setTitle(title).setSingleChoiceItems(names.toTypedArray(), current) { box, i -> box.dismiss(); done(i) }.show()
    }

    private fun label(g: Tracks.Group, i: Int) = g.getTrackFormat(0).run { label(language, label, selectionFlags and C.SELECTION_FLAG_FORCED != 0, i) }

    private fun label(language: String?, title: String?, forced: Boolean, i: Int): String {
        val name = if (language.isNullOrEmpty() || language == "und") null else Locale.forLanguageTag(language).displayLanguage
        return listOfNotNull(name, title, if (forced) getString(R.string.forced) else null).filter { it.isNotEmpty() }.joinToString(", ").ifEmpty { getString(R.string.track, i + 1) }
    }

    // Controls and progress

    private fun tick() {
        if (exo.isPlaying) {
            if (System.currentTimeMillis() - saved > 10_000) save()
            if (exo.currentPosition > 10_000) retried = false
        }
        if (!dragging) {
            showTime(now)
            ui.seek.max = (total / 1000).toInt()
            ui.seek.progress = (now / 1000).toInt()
        }
        if (System.currentTimeMillis() > hideAt && exo.playWhenReady && !dragging && !ui.problem.isVisible) controls(false)
    }

    private fun showTime(at: Long) { ui.time.text = getString(R.string.time, clock(at), clock(total)) }

    private fun wake() {
        hideAt = System.currentTimeMillis() + 4000
        controls(true)
    }

    private fun controls(visible: Boolean) { ui.controls.isVisible = visible && !isInPictureInPictureMode }

    private fun save(finished: Boolean = false) {
        val at = now
        val length = total
        if (length <= 0 || !finished && at < 5000) return
        saved = System.currentTimeMillis()
        watched = true
        // Once it is finished, start from the beginning next time.
        download?.let { Downloads.setPosition(it.key, if (at * 100 >= length * 92) 0 else at) }
        Progress.save(download?.server ?: Server.base ?: return, item, at, length)
    }

    // Picture in picture

    private fun pipParams(): PictureInPictureParams = PictureInPictureParams.Builder().apply {
        val s = exo.videoSize
        // Android refuses shapes outside this range.
        if (s.width > 0 && s.height > 0 && s.width.toFloat() / s.height in 0.42f..2.38f) setAspectRatio(Rational(s.width, s.height))
        if (Build.VERSION.SDK_INT >= 31) setAutoEnterEnabled(exo.playWhenReady)
    }.build()

    private val canPip by lazy { packageManager.hasSystemFeature(android.content.pm.PackageManager.FEATURE_PICTURE_IN_PICTURE) }

    private fun updatePip() { if (canPip) setPictureInPictureParams(pipParams()) }

    override fun onUserLeaveHint() {
        super.onUserLeaveHint()
        if (canPip && Build.VERSION.SDK_INT < 31 && exo.isPlaying) enterPictureInPictureMode(pipParams())
    }

    override fun onPictureInPictureModeChanged(inside: Boolean, config: Configuration) {
        super.onPictureInPictureModeChanged(inside, config)
        if (inside) controls(false) else wake()
    }

    override fun onStop() {
        super.onStop()
        exo.pause()
        save()
        // Closing the small window does not close the activity by itself.
        if (isInPictureInPictureMode) finish()
    }

    /** Stops the current video for good. */
    private fun leave() {
        if (exo.playbackState != Player.STATE_ENDED) save()
        val id = play?.optString("sessionId").orEmpty()
        play = null
        if (id.isNotEmpty()) App.scope.launch { try { Server.call("DELETE", "/api/streams/$id") } catch (_: ServerError) {} }
    }

    override fun onDestroy() {
        leave()
        session.release()
        exo.release()
        super.onDestroy()
    }

    /** pause, resume or stop, from a voice command. */
    private fun obey(action: String) {
        if (isDestroyed || isFinishing) return
        when (action) {
            "pause" -> exo.pause()
            "resume" -> exo.play()
            "stop" -> finish()
        }
    }

    companion object {
        private var current = WeakReference<PlayerActivity>(null)

        fun control(action: String) { current.get()?.obey(action) }

        private const val ITEM = "item"
        private const val DOWNLOAD = "download"

        /** Set once a position has been saved, so the page behind can be refreshed. */
        var watched = false

        fun item(context: Context, id: Long): Intent = Intent(context, PlayerActivity::class.java).putExtra(ITEM, id)
        fun download(context: Context, key: String): Intent = Intent(context, PlayerActivity::class.java).putExtra(DOWNLOAD, key)

        private fun objects(o: JSONObject, name: String): List<JSONObject> = o.optJSONArray(name)?.let { a -> List(a.length()) { a.getJSONObject(it) } }.orEmpty()
    }
}
