package io.github.asticore.videoplus

import java.net.URI

/** Turns what a person types into the addresses worth trying, best first. */
object Address {
    const val PORT = 8990

    class Bad : Exception()

    fun candidates(typed: String): List<String> {
        val text = typed.trim()
        val scheme = Regex("^(https?)://", RegexOption.IGNORE_CASE).find(text)?.groupValues?.get(1)?.lowercase()
        if (scheme == null && "://" in text) throw Bad()
        val uri = try { URI(if (scheme == null) "http://$text" else text) } catch (_: Exception) { throw Bad() }
        val host = uri.host ?: throw Bad()
        val port = if (uri.port > 0) ":${uri.port}" else ""
        return when {
            scheme != null -> listOf("$scheme://$host$port")
            // Never send a password over the internet without encryption unless asked to.
            !isPrivate(host) -> listOf("https://$host$port")
            port != "" -> listOf("http://$host$port", "https://$host$port")
            else -> listOf("http://$host:$PORT", "https://$host", "http://$host")
        }
    }

    /** True for names and addresses that only exist on a home network or a VPN. */
    fun isPrivate(host: String): Boolean {
        val h = host.lowercase().removeSurrounding("[", "]")
        if (':' in h) return h == "::1" || h.startsWith("fc") || h.startsWith("fd") || Regex("^fe[89ab]").containsMatchIn(h)
        val ip = h.split('.').map { it.toIntOrNull() ?: -1 }
        if (ip.size == 4 && ip.all { it in 0..255 }) {
            return ip[0] == 10 || ip[0] == 127 || ip[0] == 192 && ip[1] == 168 || ip[0] == 172 && ip[1] in 16..31 ||
                ip[0] == 169 && ip[1] == 254 || ip[0] == 100 && ip[1] in 64..127
        }
        return '.' !in h || listOf(".local", ".lan", ".home", ".internal", ".home.arpa").any { h.endsWith(it) }
    }

    /** scheme://host:port of a URL, without a port that is the usual one. */
    fun origin(url: String): String? {
        val u = try { URI(url) } catch (_: Exception) { return null }
        val scheme = u.scheme?.lowercase() ?: return null
        val host = u.host?.lowercase() ?: return null
        val usual = if (scheme == "https") 443 else 80
        return "$scheme://$host" + if (u.port > 0 && u.port != usual) ":${u.port}" else ""
    }
}
