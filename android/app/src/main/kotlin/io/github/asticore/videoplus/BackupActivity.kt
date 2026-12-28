package io.github.asticore.videoplus

import android.app.Activity
import android.app.AlertDialog
import android.os.Build
import android.os.Bundle
import android.provider.MediaStore
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.IntentSenderRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.isVisible
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import io.github.asticore.videoplus.databinding.BackupBinding
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** Settings for photo backup, and freeing up the space of photos that are on the server. */
class BackupActivity : ComponentActivity() {
    private lateinit var ui: BackupBinding

    private val ask = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        if (Backup.allowed()) turnOn() else { ui.on.isChecked = false; say(getString(R.string.backup_no_permission)) }
    }
    private val remove = registerForActivityResult(ActivityResultContracts.StartIntentSenderForResult()) {
        say(getString(if (it.resultCode == Activity.RESULT_OK) R.string.freed else R.string.nothing_removed))
    }
    private var message = ""

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        enableEdgeToEdge()
        ui = BackupBinding.inflate(layoutInflater)
        setContentView(ui.root)
        ViewCompat.setOnApplyWindowInsetsListener(ui.root) { v, insets ->
            val i = insets.getInsets(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout())
            v.setPadding(i.left, i.top, i.right, i.bottom)
            WindowInsetsCompat.CONSUMED
        }
        ui.on.isChecked = Backup.enabled
        ui.wifi.isChecked = Backup.wifiOnly
        ui.videos.isChecked = Backup.videos
        ui.on.setOnClickListener {
            if (!ui.on.isChecked) { Backup.disable(); say("") }
            else if (Backup.allowed()) turnOn()
            else ask.launch(Backup.permissions() + if (Build.VERSION.SDK_INT >= 33) arrayOf(android.Manifest.permission.POST_NOTIFICATIONS) else emptyArray())
        }
        ui.wifi.setOnClickListener { Backup.wifiOnly = ui.wifi.isChecked }
        ui.videos.setOnClickListener { Backup.videos = ui.videos.isChecked }
        ui.now.setOnClickListener { say(""); Backup.now() }
        // Android 11 is the first that can ask once for many files.
        ui.free.isVisible = Build.VERSION.SDK_INT >= 30
        ui.freeHelp.isVisible = Build.VERSION.SDK_INT >= 30
        ui.free.setOnClickListener { freeUp() }
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.STARTED) {
                while (true) {
                    ui.status.text = message.ifEmpty { Backup.status }
                    ui.now.isEnabled = Backup.enabled
                    ui.free.isEnabled = Backup.enabled
                    delay(500)
                }
            }
        }
    }

    private fun say(text: String) {
        message = text
        ui.status.text = text.ifEmpty { Backup.status }
    }

    private fun turnOn() {
        lifecycleScope.launch {
            try {
                Backup.enable()
                say("")
            } catch (e: ServerError) {
                ui.on.isChecked = false
                say(if (e.status == 401) getString(R.string.backup_sign_in) else e.message.orEmpty())
            }
        }
    }

    private fun freeUp() {
        if (Build.VERSION.SDK_INT < 30) return
        if (!Backup.allowed()) return say(getString(R.string.backup_no_permission))
        say(getString(R.string.backup_checking))
        lifecycleScope.launch {
            try {
                // One request cannot name any number of files. Press again for the rest.
                val (files, bytes) = Backup.removable(500)
                if (files.isEmpty()) return@launch say(getString(R.string.nothing_to_free))
                say("")
                if (isFinishing) return@launch
                AlertDialog.Builder(this@BackupActivity).setTitle(R.string.free_title).setMessage(getString(R.string.free_confirm, files.size, size(bytes)))
                    .setPositiveButton(R.string.free_space) { _, _ ->
                        // Android shows the files and asks once more before it deletes them.
                        remove.launch(IntentSenderRequest.Builder(MediaStore.createDeleteRequest(contentResolver, files).intentSender).build())
                    }
                    .setNegativeButton(R.string.cancel, null).show()
            } catch (e: ServerError) {
                say(e.message.orEmpty())
            }
        }
    }
}
