package app.talaria.local

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class LocalModelTest {
    @Test fun thinkingIsLeftOut() {
        assertEquals("Paris.", LocalModel.clean("<think>\nthe user asks</think>\n\nParis."))
        assertEquals("Paris.", LocalModel.clean("<think>\n\n</think>Paris."))
        assertEquals("unfinished", LocalModel.clean("<think>unfinished"))
    }

    @Test fun sizesReadPlainly() {
        assertEquals("806 MB", LocalModel.gb(806_058_272))
        assertEquals("2.0 GB", LocalModel.gb(2_019_377_696))
    }

    @Test fun everyModelIsAGgufFromHuggingFace() {
        Catalog.all.forEach { m ->
            assertTrue(m.id, m.url.startsWith("https://huggingface.co/") && m.url.endsWith(".gguf") && m.bytes > 100_000_000)
        }
        assertEquals(Catalog.all.size, Catalog.all.map { it.id }.toSet().size)
    }
}
