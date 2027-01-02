package io.github.asticore.videoplus.e2e

import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.BySelector
import androidx.test.uiautomator.Configurator
import androidx.test.uiautomator.StaleObjectException
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.UiObject2
import androidx.test.uiautomator.Until
import org.junit.Test
import org.junit.runner.RunWith
import java.io.ByteArrayOutputStream
import java.util.regex.Pattern

/** Needs the server, account and files that e2e.sh prepares. */
@RunWith(AndroidJUnit4::class)
class WatchTest {
    private val args = InstrumentationRegistry.getArguments()
    private val device = UiDevice.getInstance(InstrumentationRegistry.getInstrumentation())
    private val clock: Pattern = Pattern.compile("""(\d+):(\d\d) / 10:00""")
    private val wait = (args.getString("wait") ?: "60").toLong() * 1000
    private var shots = 0

    @Test fun connectSignInWatchAndDownload() {
        // The moving time would otherwise keep every step waiting for the screen to be still.
        Configurator.getInstance().waitForIdleTimeout = 500
        device.executeShellCommand("am start -W -n io.github.asticore.videoplus/.MainActivity")

        shot("connect")
        find(By.clazz("android.widget.EditText")).text = args.getString("server") ?: "10.0.2.2:8990"
        find(By.text("Connect")).click()

        find(By.textContains("Sign in to Video Plus"))
        device.findObjects(By.clazz("android.widget.EditText")).let { it[0].text = "matt"; it[1].text = "test-password" }
        shot("sign-in")
        find(By.text("Sign in").clazz("android.widget.Button")).click()

        // Plays as it is.
        open("Direct")
        shot("home-item")
        label("Play").click()
        plays("direct", 0)
        jump(5) // forward 50 seconds
        plays("direct-later", 50)
        device.pressBack()

        // Goes on from there.
        label("Resume")
        find(By.text("Download")).click()
        // Off Wi-Fi the app asks before downloading.
        device.wait(Until.findObject(By.res("android:id/button1")), 5_000)?.click()
        find(By.text("Downloads")).click()
        find(By.textContains("Ready to watch"))
        shot("downloads")
        find(By.text("Direct")).click()
        plays("offline", 50)
        device.pressBack()
        // Once for the Home tab, and again for its front page. The back button is no use here: the movie
        // page reloads after a video, and going back while it loads does nothing.
        tab("Home")
        tab("Home")

        // Has to be converted, and going far ahead starts a new conversion.
        open("Convert")
        label("Play").click()
        plays("converted", 0)
        jump(30)
        plays("converted-later", 300)
        device.pressBack()
        label("Resume")

        backUp()
        liveTv()
    }

    /** Signs in to the made-up provider of e2e.sh, plays a channel, and signs out. */
    private fun liveTv() {
        device.pressBack()
        tab("Server")
        find(By.text("Live TV on this device")).click()
        find(By.clazz("android.widget.EditText"))
        device.findObjects(By.clazz("android.widget.EditText"))[0].text = args.getString("tv") ?: "10.0.2.2:8991/list.m3u"
        shot("tv-sign-in")
        find(By.text("Sign in").clazz("android.widget.Button")).click()
        find(By.text("Channel One"))
        shot("tv-channels")
        find(By.text("Channel One")).click()
        Thread.sleep(8_000)
        if (device.hasObject(By.text("This channel could not be played."))) throw failure("the channel did not play")
        shot("tv-playing")
        device.pressBack()
        find(By.text("Sign out")).click()
        find(By.res("android:id/button1")).click()
        find(By.text("Live TV on this device"))
    }

    /** Backs up the photo that e2e.sh put on the phone, then frees its space. */
    private fun backUp() {
        tab("Server")
        find(By.text("Photo backup")).click()
        find(By.text("Only on Wi-Fi")).click()
        find(By.text("Back up this phone")).click()
        find(By.textContains("1 of 1 are on your server"))
        shot("backup")
        device.swipe(device.displayWidth / 2, device.displayHeight * 3 / 4, device.displayWidth / 2, device.displayHeight / 4, 20)
        find(By.text("Free up space")).click()
        find(By.text("Remove from this phone?"))
        find(By.res("android:id/button1")).click()
        // Android's own question.
        find(By.text("Allow")).click()
        find(By.textContains("Removed from this phone"))
        shot("freed")
        val left = device.executeShellCommand("ls /sdcard/DCIM/Camera")
        if ("e2e-photo" in left) throw failure("the photo is still on the phone")
    }

    /** One of the app's own tabs. The web page can have the same words, but the tab bar is at the bottom. */
    private fun tab(name: String) {
        find(By.text(name))
        device.findObjects(By.text(name)).maxByOrNull { it.visibleBounds.top }!!.click()
    }

    private fun open(title: String) {
        // The card, "Direct 2020". The front page also shows the bare title above its own buttons.
        // A link's words may be its text or its description, as in label().
        val words = Pattern.compile("""$title 20\d\d\s*""")
        val end = System.currentTimeMillis() + wait
        var card: UiObject2? = null
        while (card == null) {
            closeOtherAppsDialog()
            card = device.findObject(By.desc(words)) ?: device.findObject(By.text(words))
            if (card == null) {
                if (System.currentTimeMillis() > end) throw failure("no card for $title")
                // The shelves below "Continue watching" start off the screen.
                device.swipe(device.displayWidth / 2, device.displayHeight * 3 / 4, device.displayWidth / 2, device.displayHeight / 3, 20)
                Thread.sleep(700)
            }
        }
        shot("before-$title")
        card.click()
    }

    /** Checks that the time moves on, starting at or after a second. */
    private fun plays(name: String, from: Int) {
        val first = time { it >= from + 1 }
        time { it >= first + 3 }
        shot(name)
    }

    private fun time(ok: (Int) -> Boolean): Int {
        val end = System.currentTimeMillis() + wait
        var last = "nothing"
        while (System.currentTimeMillis() < end) {
            closeOtherAppsDialog()
            val text = try { device.findObject(By.text(clock))?.text } catch (_: Exception) { null }
            if (text == null) { device.click(device.displayWidth / 2, device.displayHeight / 2); Thread.sleep(700); continue }
            last = text
            val m = clock.matcher(text)
            if (m.matches()) (m.group(1)!!.toInt() * 60 + m.group(2)!!.toInt()).let { if (ok(it)) return it }
            Thread.sleep(300)
        }
        throw failure("the video did not play on, last seen: $last")
    }

    /** Presses the button, bringing the controls back if they have hidden themselves. */
    private fun jump(times: Int) = repeat(times) {
        val end = System.currentTimeMillis() + wait
        while (true) {
            try {
                val button = device.wait(Until.findObject(By.desc("Forward 10 seconds")), 3_000)
                if (button != null) { button.click(); break }
            } catch (_: StaleObjectException) {
                // The controls hid just as it was found.
            }
            if (System.currentTimeMillis() > end) throw failure("no forward button")
            closeOtherAppsDialog()
            device.click(device.displayWidth / 2, device.displayHeight / 2)
        }
    }

    /** A slow emulator puts "isn't responding" over the screen for its own apps. Ours is left to fail the test. */
    private fun closeOtherAppsDialog() {
        val close = device.findObject(By.res("android:id/aerr_close")) ?: return
        if (device.findObject(By.textStartsWith("Video Plus isn")) == null) close.click()
    }

    private fun find(what: BySelector): UiObject2 {
        val end = System.currentTimeMillis() + wait
        while (System.currentTimeMillis() < end) {
            device.wait(Until.findObject(what), 3_000)?.let { return it }
            closeOtherAppsDialog()
        }
        throw failure("not on screen: $what")
    }

    /**
     * A link in the web app. Whether it reports as clickable, and whether its words are its text or
     * its description, depends on the phone's WebView. A tap on the words works either way.
     */
    private fun label(words: String): UiObject2 {
        val end = System.currentTimeMillis() + wait
        while (System.currentTimeMillis() < end) {
            closeOtherAppsDialog()
            (device.findObject(By.text(words)) ?: device.findObject(By.desc(words)))?.let { return it }
            Thread.sleep(300)
        }
        throw failure("not on screen: $words")
    }

    private fun shot(name: String) {
        device.executeShellCommand("screencap -p $SHOTS/%02d-%s.png".format(++shots, name))
    }

    private fun failure(what: String): AssertionError {
        shot("failed")
        val screen = ByteArrayOutputStream().also { device.dumpWindowHierarchy(it) }.toString()
        val words = Regex(""" (?:text|content-desc)="([^"]+)"""").findAll(screen).map { it.groupValues[1] }.toList()
        return AssertionError("$what. The screen says: $words")
    }

    private companion object { const val SHOTS = "/data/local/tmp/videoplus" }
}
