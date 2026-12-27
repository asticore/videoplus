package io.github.asticore.videoplus.e2e

import android.content.Intent
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.BySelector
import androidx.test.uiautomator.Configurator
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.UiObject2
import androidx.test.uiautomator.Until
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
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
        val context = InstrumentationRegistry.getInstrumentation().context
        val app = "io.github.asticore.videoplus"
        context.startActivity(checkNotNull(context.packageManager.getLaunchIntentForPackage(app)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK))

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
        find(By.textContains("Play").clickable(true)).click()
        plays("direct", 0)
        jump(5) // forward 50 seconds
        plays("direct-later", 50)
        device.pressBack()

        // Goes on from there.
        find(By.textContains("Resume"))
        find(By.text("Download")).click()
        find(By.text("Downloads")).click()
        find(By.textContains("Ready to watch"))
        shot("downloads")
        find(By.text("Direct")).click()
        plays("offline", 50)
        device.pressBack()
        find(By.text("Home")).click()

        // Has to be converted, and going far ahead starts a new conversion.
        find(By.text("Home"))
        device.wait(Until.hasObject(By.textContains("Resume")), 5_000)
        device.pressBack()
        open("Convert")
        find(By.textContains("Play").clickable(true)).click()
        plays("converted", 0)
        jump(30)
        plays("converted-later", 300)
        device.pressBack()
        find(By.textContains("Resume"))
    }

    private fun open(title: String) {
        val card = find(By.textContains(title))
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
            val text = try { device.findObject(By.text(clock))?.text } catch (_: Exception) { null }
            if (text == null) { device.click(device.displayWidth / 2, device.displayHeight / 2); Thread.sleep(700); continue }
            last = text
            val m = clock.matcher(text)
            if (m.matches()) (m.group(1)!!.toInt() * 60 + m.group(2)!!.toInt()).let { if (ok(it)) return it }
            Thread.sleep(300)
        }
        shot("failed")
        throw AssertionError("the video did not play on, last seen: $last")
    }

    private fun jump(times: Int) = repeat(times) {
        if (!device.hasObject(By.desc("Forward 10 seconds"))) device.click(device.displayWidth / 2, device.displayHeight / 2)
        find(By.desc("Forward 10 seconds")).click()
    }

    private fun find(what: BySelector): UiObject2 {
        val found = device.wait(Until.findObject(what), wait)
        if (found == null) shot("failed")
        assertTrue("not on screen: $what", found != null)
        return found
    }

    private fun shot(name: String) {
        val dir = InstrumentationRegistry.getInstrumentation().context.getExternalFilesDir(null)
        device.takeScreenshot(File(dir, "%02d-%s.png".format(++shots, name)))
        if (name == "failed") device.dumpWindowHierarchy(File(dir, "failed.xml"))
    }

}
