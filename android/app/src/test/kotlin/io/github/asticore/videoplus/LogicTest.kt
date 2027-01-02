package io.github.asticore.videoplus

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class LogicTest {
    @Test fun privateAddressesTryTheUsualPortFirst() {
        assertEquals(listOf("http://192.168.1.20:8990", "https://192.168.1.20", "http://192.168.1.20"), Address.candidates(" 192.168.1.20/ "))
        assertEquals(listOf("http://nas:9000", "https://nas:9000"), Address.candidates("nas:9000"))
    }

    @Test fun publicAddressesNeverFallBackToHttp() {
        assertEquals(listOf("https://video.example.com"), Address.candidates("video.example.com"))
        assertEquals(listOf("https://video.example.com:8990"), Address.candidates("video.example.com:8990/library/1"))
        assertEquals(listOf("http://video.example.com"), Address.candidates("http://video.example.com"))
    }

    @Test fun nonsenseIsRefused() {
        for (bad in listOf("my server", "ftp://nas", "http://", "")) assertThrows(bad, Address.Bad::class.java) { Address.candidates(bad) }
    }

    @Test fun privateRanges() {
        for (h in listOf("10.0.0.1", "172.31.0.1", "100.100.1.1", "nas", "nas.local", "[fd00::1]")) assertTrue(h, Address.isPrivate(h))
        for (h in listOf("172.32.0.1", "8.8.8.8", "example.com", "10.example.com", "[2001:db8::1]")) assertFalse(h, Address.isPrivate(h))
    }

    @Test fun originDropsTheUsualPort() {
        assertEquals("https://a.example", Address.origin("https://A.example:443/x?y"))
        assertEquals("http://a.example:8990", Address.origin("http://a.example:8990/x"))
    }

    @Test fun subtitlesMoveWithTheStream() {
        val vtt = "WEBVTT\n\n00:01.000 --> 00:02.000\nGone\n\n2\n00:09.500 --> 00:11.000 line:0\nCut\n\n01:00:10.000 --> 01:00:12.250\nTwo\nlines\n"
        assertEquals("WEBVTT\n\n2\n00:00:00.000 --> 00:00:01.000 line:0\nCut\n\n01:00:00.000 --> 01:00:02.250\nTwo\nlines\n", shiftVtt(vtt, 10_000))
        assertEquals(vtt, shiftVtt(vtt, 0))
    }

    @Test fun times() {
        assertEquals("0:05", clock(5_400))
        assertEquals("1:02:03", clock(3_723_000))
    }

    @Test fun channelListsAreRead() {
        val list = """
            #EXTM3U
            #EXTINF:-1 tvg-id="one" group-title="News, local",One
            #EXTVLCOPT:http-user-agent=Player/1
            http://tv.example.com/one.m3u8|x=y
            #EXTINF:-1,A film
            http://tv.example.com/movie/u/p/1.mkv
            #EXTINF:-1,Radio over UDP
            udp://@239.0.0.1:1234
            https://tv.example.com/live/two.ts?token=1
        """.trimIndent()
        assertEquals(
            listOf(
                TvChannel("One", "http://tv.example.com/one.m3u8", "News, local", "Player/1"),
                TvChannel("two", "https://tv.example.com/live/two.ts?token=1"),
            ),
            TvList.m3u(list.reader().buffered()),
        )
    }

    @Test fun xtreamAddresses() {
        assertEquals("http://tv.example.com:8080", TvList.xtreamBase(" http://tv.example.com:8080/get.php?username=a&password=b "))
        assertEquals("http://h/live/a%20b/p%2Fq/7.ts", TvList.xtreamStream("http://h", "a b", "p/q", 7, "ts"))
    }
}
