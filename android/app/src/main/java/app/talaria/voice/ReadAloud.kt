package app.talaria.voice

import android.content.Context
import android.os.Bundle
import android.speech.tts.TextToSpeech
import android.speech.tts.UtteranceProgressListener
import app.talaria.ui.components.plainText
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import java.util.Locale

/**
 * Reads one reply aloud with this phone's own voice: nothing is sent anywhere. The speech engine is started when a
 * reply is first read and let go once reading ends, so it holds no memory while nothing is being read. [reading] is the
 * id of the reply being read, or null.
 */
object ReadAloud {
    private val _reading = MutableStateFlow<String?>(null)
    val reading: StateFlow<String?> = _reading
    private var tts: TextToSpeech? = null
    private var last = ""

    fun toggle(context: Context, id: String, markdown: String) {
        if (_reading.value == id) { stop(); return }
        stop()
        val parts = plainText(markdown).split(Regex("(?<=[.!?])\\s+")).flatMap { it.chunked(400) }.filter { it.isNotBlank() }
        if (parts.isEmpty()) return
        _reading.value = id
        last = "$id-${parts.size - 1}"
        tts = TextToSpeech(context.applicationContext) { status ->
            val engine = tts
            if (status != TextToSpeech.SUCCESS || engine == null || _reading.value != id) { stop(); return@TextToSpeech }
            engine.language = Locale.getDefault().takeIf { engine.isLanguageAvailable(it) >= 0 } ?: Locale.US
            engine.setOnUtteranceProgressListener(object : UtteranceProgressListener() {
                override fun onStart(u: String?) {}
                override fun onDone(u: String?) { if (u == last) stop() }
                @Deprecated("Deprecated in Java") override fun onError(u: String?) { stop() }
                override fun onStop(u: String?, interrupted: Boolean) {}
            })
            parts.forEachIndexed { i, p -> engine.speak(p, TextToSpeech.QUEUE_ADD, Bundle(), "$id-$i") }
        }
    }

    fun stop() {
        _reading.value = null
        tts?.let { it.stop(); it.shutdown() }
        tts = null
    }
}
