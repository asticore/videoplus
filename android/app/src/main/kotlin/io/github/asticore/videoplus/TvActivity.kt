package io.github.asticore.videoplus

import android.app.AlertDialog
import android.os.Bundle
import android.view.View
import android.view.ViewGroup
import android.widget.ArrayAdapter
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.isVisible
import androidx.core.widget.doAfterTextChanged
import androidx.lifecycle.lifecycleScope
import io.github.asticore.videoplus.databinding.TvBinding
import io.github.asticore.videoplus.databinding.TvRowBinding
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/** Signing in to a TV provider, and picking a channel. */
class TvActivity : ComponentActivity() {
    private lateinit var ui: TvBinding
    private var loading: Job? = null
    private var shown = emptyList<Int>() // positions in Tv.channels

    private val rows by lazy {
        object : ArrayAdapter<Int>(this, 0, ArrayList()) {
            override fun getView(at: Int, old: View?, parent: ViewGroup): View {
                val row = if (old == null) TvRowBinding.inflate(layoutInflater, parent, false) else TvRowBinding.bind(old)
                val c = Tv.channels[getItem(at)!!]
                row.name.text = c.name
                row.group.text = c.group
                row.group.isVisible = c.group.isNotEmpty()
                return row.root
            }
        }
    }

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        enableEdgeToEdge()
        ui = TvBinding.inflate(layoutInflater)
        setContentView(ui.root)
        ViewCompat.setOnApplyWindowInsetsListener(ui.root) { v, insets ->
            val i = insets.getInsets(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout() or WindowInsetsCompat.Type.ime())
            v.setPadding(i.left, i.top, i.right, i.bottom)
            WindowInsetsCompat.CONSUMED
        }
        ui.save.setOnClickListener { save() }
        ui.retry.setOnClickListener { Tv.login?.let(::load) }
        ui.remove.setOnClickListener {
            AlertDialog.Builder(this).setTitle(R.string.tv_remove_title).setMessage(R.string.tv_remove_help)
                .setPositiveButton(R.string.tv_remove) { _, _ -> loading?.cancel(); Tv.login = null; form() }.setNegativeButton(R.string.cancel, null).show()
        }
        ui.list.adapter = rows
        ui.list.setOnItemClickListener { _, _, at, _ -> startActivity(TvPlayerActivity.channel(this, shown[at])) }
        ui.search.doAfterTextChanged { filter() }

        val saved = Tv.login
        if (saved == null) form() else if (Tv.channels.isEmpty()) load(saved) else list()
    }

    private fun form() {
        ui.form.isVisible = true
        ui.channels.isVisible = false
        ui.address.text.clear()
        ui.user.text.clear()
        ui.password.text.clear()
        ui.error.isVisible = false
    }

    private fun save() {
        val login = TvLogin(ui.address.text.toString().trim(), ui.user.text.toString().trim(), ui.password.text.toString())
        if (login.address.isEmpty()) {
            ui.error.setText(R.string.tv_no_address)
            ui.error.isVisible = true
            return
        }
        // Kept only once it has worked, so that a typing mistake is not saved.
        ui.error.isVisible = false
        ui.save.isEnabled = false
        ui.save.setText(R.string.connecting)
        loading = lifecycleScope.launch {
            try {
                Tv.channels = Tv.load(login)
                Tv.login = login
                ui.password.text.clear()
                list()
            } catch (e: TvError) {
                ui.error.setText(e.text)
                ui.error.isVisible = true
            } finally {
                ui.save.isEnabled = true
                ui.save.setText(R.string.tv_save)
            }
        }
    }

    private fun list() {
        ui.form.isVisible = false
        ui.channels.isVisible = true
        ui.retry.isVisible = false
        ui.status.isVisible = false
        filter()
    }

    private fun load(login: TvLogin) {
        list()
        ui.status.setText(R.string.tv_loading)
        ui.status.isVisible = true
        loading = lifecycleScope.launch {
            try {
                Tv.channels = Tv.load(login)
                list()
            } catch (e: TvError) {
                ui.status.setText(e.text)
                ui.retry.isVisible = true
            }
        }
    }

    private fun filter() {
        val want = ui.search.text.toString().trim()
        shown = Tv.channels.indices.filter { Tv.channels[it].run { name.contains(want, true) || group.contains(want, true) } }
        rows.clear()
        rows.addAll(shown)
    }
}
