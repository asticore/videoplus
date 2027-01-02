package io.github.asticore.videoplus

import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.view.KeyEvent
import android.view.View
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.annotation.OptIn
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.core.view.isVisible
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DefaultHttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.ui.PlayerView
import io.github.asticore.videoplus.databinding.TvPlayerBinding

/** Plays a channel straight from the provider. Nothing goes through the Video Plus server. */
@OptIn(UnstableApi::class)
class TvPlayerActivity : ComponentActivity() {
    private lateinit var ui: TvPlayerBinding
    private lateinit var exo: ExoPlayer
    private val http = DefaultHttpDataSource.Factory().setAllowCrossProtocolRedirects(true)
    private var at = 0
    private var asHls = false

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        at = state?.getInt(AT) ?: intent.getIntExtra(AT, 0)
        // The list is only in memory. If Android ended the app, go back and load it again.
        if (at !in Tv.channels.indices) return finish()
        enableEdgeToEdge()
        ui = TvPlayerBinding.inflate(layoutInflater)
        setContentView(ui.root)
        WindowInsetsControllerCompat(window, ui.root).run {
            systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            hide(WindowInsetsCompat.Type.systemBars())
        }
        exo = ExoPlayer.Builder(this).setMediaSourceFactory(DefaultMediaSourceFactory(this).setDataSourceFactory(http))
            .setHandleAudioBecomingNoisy(true)
            .setAudioAttributes(AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_MOVIE).build(), true).build()
        exo.addListener(object : Player.Listener {
            override fun onPlayerError(error: PlaybackException) = failed(error)
        })
        ui.video.player = exo
        ui.video.setControllerVisibilityListener(PlayerView.ControllerVisibilityListener { ui.top.visibility = it })
        ui.back.setOnClickListener { finish() }
        ui.previous.setOnClickListener { zap(-1) }
        ui.next.setOnClickListener { zap(1) }
        ui.retry.setOnClickListener { tune() }
    }

    override fun onStart() {
        super.onStart()
        if (::exo.isInitialized) tune()
    }

    // Stopping, not pausing, gives the provider its connection back.
    override fun onStop() {
        super.onStop()
        if (::exo.isInitialized) exo.stop()
    }

    override fun onDestroy() {
        if (::exo.isInitialized) exo.release()
        super.onDestroy()
    }

    override fun onSaveInstanceState(state: Bundle) {
        super.onSaveInstanceState(state)
        state.putInt(AT, at)
    }

    private fun tune() {
        asHls = false
        start()
    }

    private fun start() {
        val c = Tv.channels[at]
        ui.title.text = c.name
        ui.problem.isVisible = false
        http.setUserAgent(c.userAgent.ifEmpty { null })
        http.setDefaultRequestProperties(if (c.referrer.isEmpty()) emptyMap() else mapOf("Referer" to c.referrer))
        val media = MediaItem.Builder().setUri(c.url)
        if (asHls) media.setMimeType(MimeTypes.APPLICATION_M3U8)
        exo.setMediaItem(media.build())
        exo.prepare()
        exo.play()
    }

    private fun failed(error: PlaybackException) {
        when {
            error.errorCode == PlaybackException.ERROR_CODE_BEHIND_LIVE_WINDOW -> start()
            // Some HLS addresses do not end in .m3u8, so they are not recognised at first.
            !asHls && error.errorCode == PlaybackException.ERROR_CODE_PARSING_CONTAINER_UNSUPPORTED -> { asHls = true; start() }
            else -> {
                ui.problem.isVisible = true
                ui.retry.requestFocus()
            }
        }
    }

    private fun zap(by: Int) {
        at = Math.floorMod(at + by, Tv.channels.size)
        tune()
        ui.video.showController()
    }

    // For TV remotes. Up and down change channel while the controls are hidden.
    @SuppressLint("RestrictedApi") // a known false alarm: the method is Android's own
    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        val hidden = ui.top.visibility != View.VISIBLE
        val by = when (event.keyCode) {
            KeyEvent.KEYCODE_CHANNEL_UP -> 1
            KeyEvent.KEYCODE_CHANNEL_DOWN -> -1
            KeyEvent.KEYCODE_DPAD_UP -> if (hidden && !ui.problem.isVisible) 1 else 0
            KeyEvent.KEYCODE_DPAD_DOWN -> if (hidden && !ui.problem.isVisible) -1 else 0
            else -> 0
        }
        if (by != 0) {
            if (event.action == KeyEvent.ACTION_DOWN && event.repeatCount == 0) zap(by)
            return true
        }
        if (hidden && event.keyCode != KeyEvent.KEYCODE_BACK && !ui.problem.isVisible) return ui.video.dispatchKeyEvent(event)
        return super.dispatchKeyEvent(event)
    }

    companion object {
        private const val AT = "at"
        fun channel(context: Context, at: Int): Intent = Intent(context, TvPlayerActivity::class.java).putExtra(AT, at)
    }
}
