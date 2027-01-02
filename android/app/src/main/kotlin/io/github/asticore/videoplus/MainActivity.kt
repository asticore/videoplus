package io.github.asticore.videoplus

import android.annotation.SuppressLint
import android.app.AlertDialog
import android.app.SearchManager
import android.app.DownloadManager
import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Environment
import android.provider.MediaStore
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import android.webkit.CookieManager
import android.webkit.URLUtil
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.BaseAdapter
import android.widget.FrameLayout
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.addCallback
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.net.toUri
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.core.view.isVisible
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import io.github.asticore.videoplus.databinding.DownloadBinding
import io.github.asticore.videoplus.databinding.MainBinding
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.json.JSONException
import org.json.JSONObject
import java.io.IOException

/** Shows the server's web app, with native screens for connecting and for downloads. */
class MainActivity : ComponentActivity() {
    private enum class Tab { HOME, DOWNLOADS, SERVER }

    private lateinit var ui: MainBinding
    private var web: WebView? = null
    private var tab = Tab.HOME
    private var offline = false
    private var fullscreen: View? = null
    private var leaveFullscreen: WebChromeClient.CustomViewCallback? = null
    private var choosing: ValueCallback<Array<Uri>>? = null
    private val rows = Rows()

    private val chooser = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) {
        choosing?.onReceiveValue(WebChromeClient.FileChooserParams.parseResult(it.resultCode, it.data))
        choosing = null
    }

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        enableEdgeToEdge()
        ui = MainBinding.inflate(layoutInflater)
        setContentView(ui.root)
        ViewCompat.setOnApplyWindowInsetsListener(ui.root) { v, insets ->
            val i = insets.getInsets(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout() or WindowInsetsCompat.Type.ime())
            v.setPadding(i.left, i.top, i.right, i.bottom)
            ui.tabs.isVisible = !insets.isVisible(WindowInsetsCompat.Type.ime())
            WindowInsetsCompat.CONSUMED
        }
        ui.tabHome.setOnClickListener { if (tab == Tab.HOME) openHome() else show(Tab.HOME) }
        ui.tabDownloads.setOnClickListener { show(Tab.DOWNLOADS) }
        ui.tabServer.setOnClickListener { show(Tab.SERVER) }
        ui.retry.setOnClickListener { openHome() }
        ui.connectButton.setOnClickListener { connect() }
        ui.backup.setOnClickListener { startActivity(Intent(this, BackupActivity::class.java)) }
        ui.tv.setOnClickListener { startActivity(Intent(this, TvActivity::class.java)) }
        ui.address.setOnEditorActionListener { _, action, _ -> (action == EditorInfo.IME_ACTION_GO).also { if (it) connect() } }
        ui.restoreCode.setOnEditorActionListener { _, action, _ -> (action == EditorInfo.IME_ACTION_GO).also { if (it) connect() } }
        ui.list.adapter = rows
        ui.list.setOnItemClickListener { _, _, at, _ -> rows.items[at].let { if (Downloads.state(it).ready) startActivity(PlayerActivity.download(this, it.key)) } }

        val back = onBackPressedDispatcher
        back.addCallback(this) {
            val w = web
            when {
                fullscreen != null -> closeFullscreen()
                tab != Tab.HOME && Server.base != null -> show(Tab.HOME)
                tab == Tab.HOME && !offline && w != null && w.canGoBack() -> w.goBack()
                else -> moveTaskToBack(true)
            }
        }
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.STARTED) {
                while (true) {
                    if (tab == Tab.DOWNLOADS) rows.refresh()
                    delay(1000)
                }
            }
        }
        if (Server.base == null) show(Tab.SERVER) else { openHome(); show(Tab.HOME) }
        if (state == null) playSpoken(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        playSpoken(intent)
    }

    /** A voice assistant asked for a title by name. */
    private fun playSpoken(intent: Intent) {
        if (intent.action != MediaStore.INTENT_ACTION_MEDIA_PLAY_FROM_SEARCH || Server.base == null) return
        val title = intent.getStringExtra(SearchManager.QUERY).orEmpty().trim()
        if (title.isEmpty()) return
        lifecycleScope.launch {
            try {
                val id = Server.call("GET", "/api/voice/find?title=" + Uri.encode(title)).optLong("itemId")
                if (id > 0) startActivity(PlayerActivity.item(this@MainActivity, id))
            } catch (e: IOException) {
                Toast.makeText(this@MainActivity, e.message, Toast.LENGTH_LONG).show()
            }
        }
    }

    override fun onStart() {
        super.onStart()
        Progress.send()
        lifecycleScope.launch { Server.learnAddresses() }
        Backup.now()
        // The page still shows the position from before the video was watched.
        if (PlayerActivity.watched) {
            PlayerActivity.watched = false
            val path = web?.url?.toUri()?.path.orEmpty()
            if (path == "/" || path.startsWith("/item/")) web?.reload()
        }
    }

    override fun onStop() {
        super.onStop()
        CookieManager.getInstance().flush() // keeps people signed in if Android ends the app
    }

    override fun onDestroy() {
        web?.destroy()
        super.onDestroy()
    }

    private fun show(to: Tab) {
        tab = to
        ui.web.isVisible = to == Tab.HOME && !offline
        ui.offline.isVisible = to == Tab.HOME && offline
        ui.downloads.isVisible = to == Tab.DOWNLOADS
        ui.connect.isVisible = to == Tab.SERVER
        ui.tabHome.isSelected = to == Tab.HOME
        ui.tabDownloads.isSelected = to == Tab.DOWNLOADS
        ui.tabServer.isSelected = to == Tab.SERVER
        ui.tabHome.isEnabled = Server.base != null
        ui.backup.isVisible = Server.base != null
        if (to == Tab.DOWNLOADS) rows.refresh()
        if (to == Tab.SERVER) ui.address.setText(Server.base.orEmpty())
    }

    private fun connect() {
        val typed = ui.address.text.toString()
        fun fail(text: String) { ui.connectError.text = text; ui.connectError.isVisible = true }
        if (typed.isBlank()) return fail(getString(R.string.address_empty))
        ui.connectError.isVisible = false
        ui.connectButton.isEnabled = false
        ui.connectButton.setText(R.string.connecting)
        lifecycleScope.launch {
            try {
                val found = Server.find(typed)
                if (found == null) {
                    val tried = Address.candidates(typed)
                    fail(getString(if ("://" !in typed && tried.all { it.startsWith("https") }) R.string.not_found_public else R.string.not_found, typed.trim()))
                } else {
                    val code = ui.restoreCode.text.toString().trim()
                    if (code.isNotEmpty()) Server.restore(found, code, Build.MODEL)
                    ui.restoreCode.text.clear()
                    // Another server's addresses must never get this one's session.
                    Server.addresses = emptyList()
                    Server.base = found
                    dropWeb()
                    openHome()
                    show(Tab.HOME)
                    WindowInsetsControllerCompat(window, ui.root).hide(WindowInsetsCompat.Type.ime())
                }
            } catch (e: ServerError) {
                fail(e.message.orEmpty())
            } catch (_: Address.Bad) {
                fail(getString(R.string.address_bad))
            } finally {
                ui.connectButton.isEnabled = true
                ui.connectButton.setText(R.string.connect)
            }
        }
    }

    private fun dropWeb() {
        ui.web.removeAllViews()
        web?.destroy()
        web = null
    }

    private fun openHome() {
        val base = Server.base ?: return
        offline = false
        (web ?: makeWeb(base).also { web = it; ui.web.addView(it) }).loadUrl("$base/")
        show(Tab.HOME)
    }

    @SuppressLint("SetJavaScriptEnabled") // it is the web app of the person's own server
    private fun makeWeb(base: String): WebView {
        val w = WebView(this)
        w.layoutParams = FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
        w.setBackgroundColor(getColor(R.color.bg))
        w.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            allowFileAccess = false
            allowContentAccess = false
            mediaPlaybackRequiresUserGesture = false
            userAgentString += " VideoPlusAndroid"
        }
        // web/src/lib/native.ts uses this. Pages from anywhere else do not get it.
        if (WebViewFeature.isFeatureSupported(WebViewFeature.WEB_MESSAGE_LISTENER)) {
            WebViewCompat.addWebMessageListener(w, "VideoPlusAndroid", setOf(base)) { _, message, _, mainFrame, _ -> if (mainFrame) receive(message.data.orEmpty()) }
        }
        w.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                if (!request.isForMainFrame || Address.origin(request.url.toString()) == base) return false
                if (request.url.scheme in listOf("http", "https", "mailto")) {
                    try { startActivity(Intent(Intent.ACTION_VIEW, request.url)) } catch (_: ActivityNotFoundException) {}
                }
                return true
            }

            override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                if (!request.isForMainFrame) return
                offline = true
                ui.offlineText.text = getString(R.string.offline_help, base)
                show(tab)
                lifecycleScope.launch {
                    if (Server.base == base && Server.failOver()) {
                        dropWeb()
                        openHome()
                    }
                }
            }
        }
        w.webChromeClient = object : WebChromeClient() {
            override fun onShowCustomView(view: View, callback: CustomViewCallback) {
                if (fullscreen != null) return callback.onCustomViewHidden()
                fullscreen = view
                leaveFullscreen = callback
                view.setBackgroundColor(android.graphics.Color.BLACK)
                (window.decorView as ViewGroup).addView(view, ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
                bars(false)
            }

            override fun onHideCustomView() = closeFullscreen()

            override fun onShowFileChooser(view: WebView, callback: ValueCallback<Array<Uri>>, params: FileChooserParams): Boolean {
                choosing?.onReceiveValue(null)
                choosing = callback
                return try {
                    // createIntent leaves this out.
                    chooser.launch(params.createIntent().putExtra(Intent.EXTRA_ALLOW_MULTIPLE, params.mode == FileChooserParams.MODE_OPEN_MULTIPLE))
                    true
                } catch (_: ActivityNotFoundException) {
                    choosing = null
                    false
                }
            }
        }
        w.setDownloadListener { url, _, disposition, mime, _ -> if (Address.origin(url) == base) saveFile(url, disposition, mime) }
        return w
    }

    private fun receive(text: String) {
        val m = try { JSONObject(text) } catch (_: JSONException) { return }
        val type = m.optString("type")
        if (type in listOf("pause", "resume", "stop")) return PlayerActivity.control(type)
        val id = m.optLong("id")
        if (id <= 0) return
        when (type) {
            "play" -> startActivity(PlayerActivity.item(this, id))
            "download" -> lifecycleScope.launch { Downloads.start(this@MainActivity, id) }
        }
    }

    /** Files that a page offers for saving, such as books and photos. */
    private fun saveFile(url: String, disposition: String?, mime: String?) {
        val name = URLUtil.guessFileName(url, disposition, mime)
        val request = DownloadManager.Request(url.toUri()).addRequestHeader("Cookie", Server.cookie().orEmpty()).setMimeType(mime).setTitle(name)
            .setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED)
        // Older versions need a permission to write to the shared folder.
        if (Build.VERSION.SDK_INT >= 29) request.setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS, name)
        else request.setDestinationInExternalFilesDir(this, Environment.DIRECTORY_DOWNLOADS, name)
        getSystemService(DownloadManager::class.java).enqueue(request)
        Toast.makeText(this, getString(R.string.saving_file, name), Toast.LENGTH_LONG).show()
    }

    private fun bars(visible: Boolean) = WindowInsetsControllerCompat(window, ui.root).run {
        systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        if (visible) show(WindowInsetsCompat.Type.systemBars()) else hide(WindowInsetsCompat.Type.systemBars())
    }

    private fun closeFullscreen() {
        val view = fullscreen ?: return
        fullscreen = null
        (window.decorView as ViewGroup).removeView(view)
        leaveFullscreen?.onCustomViewHidden()
        leaveFullscreen = null
        bars(true)
    }

    private inner class Rows : BaseAdapter() {
        var items = emptyList<Download>()

        private var shown = emptyList<String>()

        // Redrawing throws away a tap in progress, so only when something on the rows has changed.
        fun refresh() {
            val all = Downloads.all()
            val now = all.map { "${it.key}|${Downloads.state(it).text}" }
            ui.empty.isVisible = all.isEmpty()
            if (now == shown) return
            items = all
            shown = now
            notifyDataSetChanged()
        }

        override fun getCount() = items.size
        override fun getItem(at: Int) = items[at]
        override fun getItemId(at: Int) = at.toLong()
        override fun getView(at: Int, old: View?, parent: ViewGroup): View {
            val row = if (old == null) DownloadBinding.inflate(layoutInflater, parent, false) else DownloadBinding.bind(old)
            val d = items[at]
            row.title.text = d.title
            row.detail.text = d.detail
            row.detail.isVisible = d.detail.isNotEmpty()
            row.state.text = Downloads.state(d).text
            row.delete.contentDescription = getString(R.string.delete) + " " + d.title
            row.delete.setOnClickListener {
                AlertDialog.Builder(this@MainActivity).setTitle(R.string.delete_title).setMessage(getString(R.string.delete_help, d.title))
                    .setPositiveButton(R.string.delete) { _, _ -> Downloads.delete(d); refresh() }.setNegativeButton(R.string.cancel, null).show()
            }
            return row.root
        }
    }
}
