package io.github.asticore.videoplus

import android.app.Application
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob

class App : Application() {
    override fun onCreate() {
        super.onCreate()
        Server.init(this)
        Downloads.init(this)
        Progress.init(this)
        Backup.init(this)
        Tv.init(this)
    }

    companion object {
        /** For small requests that must finish after their screen has closed. */
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    }
}
