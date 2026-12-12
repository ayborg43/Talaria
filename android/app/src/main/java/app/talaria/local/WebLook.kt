package app.talaria.local

import okhttp3.FormBody
import okhttp3.OkHttpClient
import okhttp3.Request
import java.net.InetAddress
import java.net.URI
import java.net.URLDecoder
import java.util.concurrent.TimeUnit

/**
 * Looking things up on the internet for the phone's model, straight from the phone: a search (DuckDuckGo's plain
 * HTML page, which needs no key) and reading one page as text. What comes back was written by others, and is handed
 * to the model as information, never as instructions.
 */
object WebLook {
    const val MAX_PAGE = 4000      // characters of a page given to the model; a small model's memory is short
    private const val MAX_BYTES = 2_000_000L
    private val http = OkHttpClient.Builder().connectTimeout(15, TimeUnit.SECONDS).readTimeout(20, TimeUnit.SECONDS).followRedirects(true).build()
    private const val AGENT = "Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Mobile Safari/537.36"

    data class Hit(val title: String, val url: String, val snippet: String)

    fun search(query: String, max: Int = 5): List<Hit> {
        val q = query.trim().take(200)
        if (q.isEmpty()) throw LocalModelException("The search needs some words.")
        val req = Request.Builder().url("https://html.duckduckgo.com/html/").header("User-Agent", AGENT)
            .post(FormBody.Builder().add("q", q).build()).build()
        val html = http.newCall(req).execute().use { r ->
            if (!r.isSuccessful) throw LocalModelException("The search did not answer (${r.code}).")
            r.body?.string().orEmpty()
        }
        val hits = parseResults(html).take(max)
        if (hits.isEmpty() && html.contains("anomaly", ignoreCase = true)) throw LocalModelException("The search engine refused the phone for now (it asked for a check that only a person can pass). Try again later.")
        return hits
    }

    private val resultRE = Regex("""<a[^>]*class="result__a"[^>]*href="([^"]+)"[^>]*>(.*?)</a>(.*?)(?=<a[^>]*class="result__a"|$)""", RegexOption.DOT_MATCHES_ALL)
    private val snippetRE = Regex("""class="result__snippet"[^>]*>(.*?)</a>""", RegexOption.DOT_MATCHES_ALL)

    /** The results on DuckDuckGo's HTML page, with its redirect links turned back into the sites' own addresses. */
    fun parseResults(html: String): List<Hit> = resultRE.findAll(html).mapNotNull { m ->
        var href = unescape(m.groupValues[1])
        Regex("[?&]uddg=([^&]+)").find(href)?.let { href = URLDecoder.decode(it.groupValues[1], "UTF-8") }
        if (href.startsWith("//")) href = "https:$href"
        if (!href.startsWith("http") || href.contains("duckduckgo.com/y.js")) return@mapNotNull null  // ads
        Hit(text(m.groupValues[2]), href, snippetRE.find(m.groupValues[3])?.let { text(it.groupValues[1]) }.orEmpty())
    }.toList()

    /** One page, as plain text, cut to [MAX_PAGE] characters. Only public http(s) addresses are read. */
    fun read(url: String): String {
        val u = runCatching { URI(url.trim()) }.getOrNull() ?: throw LocalModelException("That is not a web address.")
        if (u.scheme !in setOf("http", "https") || u.host.isNullOrBlank()) throw LocalModelException("Only http and https addresses can be read.")
        if (private(u.host)) throw LocalModelException("Addresses on this phone or its own network are not read.")
        val req = Request.Builder().url(u.toString()).header("User-Agent", AGENT).header("Accept", "text/html,text/plain;q=0.9,*/*;q=0.5").build()
        return http.newCall(req).execute().use { r ->
            if (!r.isSuccessful) throw LocalModelException("The page did not open (${r.code}).")
            val type = r.header("Content-Type").orEmpty()
            if (type.isNotEmpty() && !type.contains("text") && !type.contains("html") && !type.contains("json") && !type.contains("xml"))
                throw LocalModelException("That address is not a page of text ($type).")
            val src = r.body?.source() ?: return@use ""
            src.request(MAX_BYTES)
            val body = src.buffer.readString(minOf(src.buffer.size, MAX_BYTES), Charsets.UTF_8)
            val t = if (type.contains("html") || body.trimStart().startsWith("<")) text(body) else body.trim()
            if (t.length > MAX_PAGE) t.take(MAX_PAGE) + "\n[the rest of the page is left out]" else t
        }
    }

    private fun private(host: String): Boolean {
        if (host.equals("localhost", true) || host.endsWith(".local", true)) return true
        return runCatching { InetAddress.getAllByName(host) }.getOrDefault(emptyArray()).any {
            it.isLoopbackAddress || it.isSiteLocalAddress || it.isLinkLocalAddress || it.isAnyLocalAddress
        }
    }

    /** HTML to readable text: scripts, styles and tags out, entities decoded, blank space folded. */
    fun text(html: String): String {
        var s = html.replace(Regex("(?is)<(script|style|noscript|svg|head)[^>]*>.*?</\\1>"), " ")
        s = s.replace(Regex("(?i)<(br|/p|/div|/li|/h[1-6]|/tr)[^>]*>"), "\n")
        s = s.replace(Regex("(?s)<[^>]+>"), " ")
        s = unescape(s)
        return s.lines().map { it.replace(Regex("[ \\t\\u00a0]+"), " ").trim() }.filter { it.isNotEmpty() }.joinToString("\n")
    }

    private fun unescape(s: String): String = s
        .replace(Regex("&#(\\d+);")) { m -> m.groupValues[1].toIntOrNull()?.let { String(Character.toChars(it)) } ?: m.value }
        .replace(Regex("&#x([0-9a-fA-F]+);")) { m -> m.groupValues[1].toIntOrNull(16)?.let { String(Character.toChars(it)) } ?: m.value }
        .replace("&quot;", "\"").replace("&apos;", "'").replace("&#39;", "'").replace("&lt;", "<").replace("&gt;", ">").replace("&nbsp;", " ").replace("&amp;", "&")
}
