package app.talaria.local

import android.content.Context
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject
import java.io.File

data class LocalMsg(val role: String, val text: String, val at: Long = System.currentTimeMillis(), val note: String = "")

/**
 * The conversation with the phone's own model. It stays on the phone, in one file, and never reaches the server:
 * it is for when the server cannot be reached, or for something the person would rather keep here.
 */
class LocalChat(ctx: Context, private val model: LocalModel) {
    private val file = File(ctx.filesDir, "local_chat.json")
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val _msgs = MutableStateFlow(load())
    val messages: StateFlow<List<LocalMsg>> = _msgs.asStateFlow()
    private val _writing = MutableStateFlow<String?>(null)
    /** The reply as it is being written, or null. */
    val writing: StateFlow<String?> = _writing.asStateFlow()
    private var job: Job? = null

    fun send(text: String) {
        val t = text.trim()
        if (t.isEmpty() || job?.isActive == true) return
        _msgs.value = _msgs.value + LocalMsg("user", t)
        save()
        job = scope.launch {
            _writing.value = ""
            val history = listOf("system" to SYSTEM) + _msgs.value.takeLast(MAX_TURNS).filter { it.role != "error" }.map { it.role to it.text }
            val reply = runCatching { model.reply(history) { piece -> _writing.value = (_writing.value ?: "") + piece } }
            _msgs.value = _msgs.value + reply.fold(
                { r -> LocalMsg("assistant", r.text.ifBlank { "(no answer)" }, note = r.model + if (r.truncated) " · cut off" else "") },
                { e -> if (e is kotlinx.coroutines.CancellationException) LocalMsg("assistant", (_writing.value ?: "").trim().ifBlank { "(stopped)" }, note = "stopped") else LocalMsg("error", e.message ?: "The model could not answer.") },
            )
            _writing.value = null
            save()
        }
    }

    fun stop() { model.stop(); job?.cancel() }

    fun clear() { stop(); _msgs.value = emptyList(); save() }

    private fun save() {
        val a = JSONArray()
        _msgs.value.takeLast(200).forEach { a.put(JSONObject().put("role", it.role).put("text", it.text).put("at", it.at).put("note", it.note)) }
        runCatching { file.writeText(a.toString()) }
    }

    private fun load(): List<LocalMsg> = runCatching {
        val a = JSONArray(file.readText())
        (0 until a.length()).map { a.getJSONObject(it).let { o -> LocalMsg(o.getString("role"), o.getString("text"), o.optLong("at"), o.optString("note")) } }
    }.getOrDefault(emptyList())

    companion object {
        const val MAX_TURNS = 20
        const val SYSTEM = "You are Talaria, a helpful assistant, running on the person's own phone without the internet. " +
            "Answer clearly and briefly. You cannot look anything up or use tools here; if something needs that, say it can wait until Talaria's server is reachable again."
    }
}
