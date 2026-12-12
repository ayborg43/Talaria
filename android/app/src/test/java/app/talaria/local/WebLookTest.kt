package app.talaria.local

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class WebLookTest {
    private val page = """
        <div class="result"><h2><a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fen.wikipedia.org%2Fwiki%2FParis&amp;rut=abc">Paris &amp; its <b>history</b></a></h2>
        <a class="result__snippet" href="x">Paris is the <b>capital</b> of France.</a></div>
        <div class="result"><h2><a rel="nofollow" class="result__a" href="https://duckduckgo.com/y.js?ad_provider=x">An ad</a></h2></div>
        <div class="result"><h2><a rel="nofollow" class="result__a" href="https://example.org/p">Second</a></h2>
        <a class="result__snippet" href="y">Two &#39;quoted&#39;</a></div>
    """

    @Test fun resultsComeBackWithTheSitesOwnAddresses() {
        val hits = WebLook.parseResults(page)
        assertEquals(2, hits.size)
        assertEquals("https://en.wikipedia.org/wiki/Paris", hits[0].url)
        assertEquals("Paris & its history", hits[0].title)
        assertEquals("Paris is the capital of France.", hits[0].snippet)
        assertEquals("Two 'quoted'", hits[1].snippet)
    }

    @Test fun pagesBecomePlainText() {
        val t = WebLook.text("<html><head><title>x</title><script>var a=1</script></head><body><h1>Hello</h1><p>One&nbsp;two</p><style>p{}</style></body></html>")
        assertEquals("Hello\nOne two", t)
        assertFalse(t.contains("var a"))
    }

    @Test fun commandOutputIsCutAndSaysHowItEnded() {
        val long = Termux.Result("x".repeat(Termux.MAX_OUTPUT + 10), "", 0, "").words()
        assertTrue(long.startsWith("exit code 0"))
        assertTrue(long.contains("[cut: 10 more characters]"))
        assertTrue(Termux.Result("", "", null, "not installed").words().contains("could not run it"))
    }
}
