package app.talaria.local

import android.content.Context
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.util.concurrent.TimeUnit
import kotlin.coroutines.coroutineContext

/** A model the phone can download. Sizes are of the file, as Hugging Face reports them. */
data class ModelChoice(val id: String, val name: String, val url: String, val bytes: Long, val about: String) {
    val file: String get() = "$id.gguf"
}

object Catalog {
    val all = listOf(
        ModelChoice("gemma3-1b", "Gemma 3 1B", "https://huggingface.co/unsloth/gemma-3-1b-it-GGUF/resolve/main/gemma-3-1b-it-Q4_K_M.gguf", 806_058_272,
            "Google's small model. A good first choice: quick on a recent phone, about 1 GB of memory while it answers."),
        ModelChoice("llama32-1b", "Llama 3.2 1B", "https://huggingface.co/bartowski/Llama-3.2-1B-Instruct-GGUF/resolve/main/Llama-3.2-1B-Instruct-Q4_K_M.gguf", 807_694_464,
            "Meta's small model. About as quick as Gemma 3 1B."),
        ModelChoice("qwen25-1.5b", "Qwen 2.5 1.5B", "https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF/resolve/main/qwen2.5-1.5b-instruct-q4_k_m.gguf", 1_117_320_736,
            "A little larger and better at following instructions; a little slower."),
        ModelChoice("llama32-3b", "Llama 3.2 3B", "https://huggingface.co/bartowski/Llama-3.2-3B-Instruct-GGUF/resolve/main/Llama-3.2-3B-Instruct-Q4_K_M.gguf", 2_019_377_696,
            "The most capable here, and the slowest: about 2.5 GB of memory while it answers. For phones with 8 GB or more."),
        ModelChoice("qwen25-0.5b", "Qwen 2.5 0.5B", "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf", 491_400_032,
            "The smallest that can use tools (web lookup, the phone, Termux). Fast, and often wrong: for trying tools."),
        ModelChoice("smollm2-135m", "SmolLM2 135M (test)", "https://huggingface.co/bartowski/SmolLM2-135M-Instruct-GGUF/resolve/main/SmolLM2-135M-Instruct-Q8_0.gguf", 144_811_360,
            "Tiny and fast, and not very clever: for trying that everything works."),
    )
    fun byId(id: String?) = all.firstOrNull { it.id == id }
}

sealed interface Fetch {
    data object Idle : Fetch
    data class Running(val id: String, val done: Long, val total: Long) : Fetch
    data class Failed(val id: String, val why: String) : Fetch
}

/** A tool call the model wrote: [arguments] is JSON text. */
data class ToolCall(val id: String, val name: String, val arguments: String)

/** One turn of a conversation, as the model is given it. */
data class Turn(val role: String, val content: String, val toolCalls: List<ToolCall> = emptyList(), val toolCallId: String = "") {
    fun json(): JSONObject = JSONObject().put("role", role).put("content", content).apply {
        if (toolCalls.isNotEmpty()) put("tool_calls", JSONArray().also { a ->
            toolCalls.forEach { c -> a.put(JSONObject().put("id", c.id).put("type", "function").put("function", JSONObject().put("name", c.name).put("arguments", c.arguments))) }
        })
        if (toolCallId.isNotEmpty()) put("tool_call_id", toolCallId)
    }
}

/** What the model wrote (its text, and any tool calls), and what it counted. */
data class LocalReply(val text: String, val tokensIn: Int, val tokensOut: Int, val truncated: Boolean, val model: String, val toolCalls: List<ToolCall> = emptyList())

class LocalModelException(message: String) : Exception(message)

/**
 * The model on this phone. It is loaded only when something asks it for a reply, one reply at a time, and let go of
 * after a short while with nothing to do, so its memory (1–3 GB) is not held while the phone is used for other things.
 */
class LocalModel(private val ctx: Context) {
    private val prefs = ctx.getSharedPreferences("local_model", Context.MODE_PRIVATE)
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val http = OkHttpClient.Builder().connectTimeout(20, TimeUnit.SECONDS).readTimeout(60, TimeUnit.SECONDS).build()
    val dir: File = File(ctx.filesDir, "models").apply { mkdirs() }

    private val _fetch = MutableStateFlow<Fetch>(Fetch.Idle)
    val fetch: StateFlow<Fetch> = _fetch.asStateFlow()
    private var fetchJob: Job? = null

    private val _installed = MutableStateFlow(scan())
    /** The ids of the models on the phone. */
    val installed: StateFlow<Set<String>> = _installed.asStateFlow()

    private val _selected = MutableStateFlow(prefs.getString("selected", null))
    val selected: StateFlow<String?> = _selected.asStateFlow()

    /** "Loading", "Writing", or null when the model is not in memory. */
    private val _busy = MutableStateFlow<String?>(null)
    val busy: StateFlow<String?> = _busy.asStateFlow()

    var contextSize: Int
        get() = prefs.getInt("ctx", 4096)
        set(v) { prefs.edit().putInt("ctx", v).apply(); scope.launch { unload() } }
    var threads: Int
        get() = prefs.getInt("threads", defaultThreads())
        set(v) { prefs.edit().putInt("threads", v).apply(); scope.launch { unload() } }
    /** Whether the on-phone chat may search and read the web. */
    var webLookup: Boolean
        get() = prefs.getBoolean("web", true)
        set(v) { prefs.edit().putBoolean("web", v).apply() }
    /** Whether the on-phone chat may run commands in Termux (each one still asked). */
    var termux: Boolean
        get() = prefs.getBoolean("termux", false)
        set(v) { prefs.edit().putBoolean("termux", v).apply() }
    /** Whether the chat offers the phone's model while the server cannot be reached. */
    var offlineChat: Boolean
        get() = prefs.getBoolean("offline", true)
        set(v) { prefs.edit().putBoolean("offline", v).apply() }

    /** The model that answers: the one chosen, if it is on the phone. */
    val current: ModelChoice? get() = Catalog.byId(_selected.value)?.takeIf { it.id in _installed.value }
    val supported: Boolean get() = android.os.Build.SUPPORTED_64_BIT_ABIS.contains("arm64-v8a")

    fun select(id: String) {
        prefs.edit().putString("selected", id).apply()
        _selected.value = id
        scope.launch { unload() }
    }

    private fun scan(): Set<String> = Catalog.all.filter { File(dir, it.file).isFile }.map { it.id }.toSet()

    private fun defaultThreads(): Int = (Runtime.getRuntime().availableProcessors() / 2).coerceIn(2, 4)

    // ---- downloading ----

    fun download(m: ModelChoice) {
        if (fetchJob?.isActive == true) return
        fetchJob = scope.launch(Dispatchers.IO) {
            val part = File(dir, m.file + ".part")
            try {
                val free = dir.usableSpace
                if (free < m.bytes - part.length() + 200_000_000) throw LocalModelException("Not enough free space: it needs ${gb(m.bytes)} and ${gb(free)} is free.")
                var have = part.length()
                _fetch.value = Fetch.Running(m.id, have, m.bytes)
                val req = Request.Builder().url(m.url).apply { if (have > 0) header("Range", "bytes=$have-") }.build()
                http.newCall(req).execute().use { res ->
                    if (res.code == 416) { have = m.bytes; return@use }  // already whole
                    if (!res.isSuccessful) throw LocalModelException("The download was refused (${res.code}).")
                    if (res.code != 206) have = 0  // the server sent it all again: start the file over
                    val body = res.body ?: throw LocalModelException("The download came back empty.")
                    FileOutputStream(part, have > 0).use { out ->
                        body.byteStream().use { inp ->
                            val buf = ByteArray(256 * 1024)
                            var last = 0L
                            while (true) {
                                coroutineContext.ensureActive()
                                val n = inp.read(buf)
                                if (n < 0) break
                                out.write(buf, 0, n)
                                have += n
                                if (have - last > 4_000_000) { last = have; _fetch.value = Fetch.Running(m.id, have, m.bytes) }
                            }
                        }
                    }
                }
                if (part.length() != m.bytes) throw LocalModelException("The download stopped early. Try again to carry on from where it was.")
                if (!part.renameTo(File(dir, m.file))) throw LocalModelException("The model could not be saved.")
                _installed.value = scan()
                if (current == null) select(m.id)
                _fetch.value = Fetch.Idle
            } catch (e: kotlinx.coroutines.CancellationException) {
                _fetch.value = Fetch.Idle
                throw e
            } catch (e: LocalModelException) {
                _fetch.value = Fetch.Failed(m.id, e.message.orEmpty())
            } catch (e: Exception) {
                _fetch.value = Fetch.Failed(m.id, "The download failed: ${e.message ?: "no connection"}. Try again to carry on from where it was.")
            }
        }
    }

    /** Stops a download; what has arrived is kept, so the next try carries on. */
    fun cancelDownload() { fetchJob?.cancel() }

    suspend fun delete(m: ModelChoice) {
        if (_selected.value == m.id) unload()
        File(dir, m.file).delete()
        File(dir, m.file + ".part").delete()
        _installed.value = scan()
    }

    fun partBytes(m: ModelChoice): Long = File(dir, m.file + ".part").length()

    // ---- answering ----

    private val lock = Mutex()
    @Volatile private var handle = 0L
    private var loadedId: String? = null
    private var idleJob: Job? = null
    @Volatile private var writing = false

    /** Writes a reply to plain [messages] (role to text, system first), with no tools. */
    suspend fun reply(messages: List<Pair<String, String>>, maxTokens: Int = 768, onPiece: (String) -> Unit = {}): LocalReply =
        reply(messages.map { Turn(it.first, it.second) }, null, maxTokens, onPiece)

    /**
     * Writes the next turn of [turns] (system first). [tools] is an OpenAI-style tool list the model may call, or null.
     * [onPiece] is told each piece of the visible text as it comes. Only one reply is written at a time; another caller
     * waits its turn.
     */
    suspend fun reply(turns: List<Turn>, tools: JSONArray?, maxTokens: Int = 768, onPiece: (String) -> Unit = {}): LocalReply = lock.withLock {
        val m = current ?: throw LocalModelException("No model is on this phone yet: download one in Settings, On-phone model.")
        if (!supported || !LlamaNative.ensure(ctx.applicationInfo.nativeLibraryDir)) throw LocalModelException("This phone cannot run the model (it needs a 64-bit Arm processor).")
        idleJob?.cancel()
        try {
            withContext(Dispatchers.Default) {
                if (handle == 0L || loadedId != m.id) {
                    release()
                    _busy.value = "Loading"
                    handle = LlamaNative.load(File(dir, m.file).absolutePath, contextSize, threads)
                    if (handle == 0L) throw LocalModelException("${m.name} could not be loaded. The file may be damaged: delete it and download it again.")
                    loadedId = m.id
                }
                _busy.value = "Writing"
                val h = handle
                val room = LlamaNative.contextSize(h)
                val max = maxTokens.coerceAtMost(room / 2)
                fit(h, turns, tools, room - max)
                writing = true
                val job = coroutineContext[Job]
                val res = LlamaNative.generate(h, max, 0.4f) { bytes ->
                    onPiece(String(bytes, Charsets.UTF_8))
                    job?.isActive != false  // a caller that gave up stops the writing
                }
                writing = false
                when (res[3]) {
                    1 -> throw LocalModelException("The model failed while writing.")
                    2 -> throw LocalModelException("The conversation is too long for the model's memory.")
                    3 -> throw LocalModelException("${m.name} could not lay this conversation out in its own format.")
                }
                val out = runCatching { JSONObject(String(LlamaNative.result(h), Charsets.UTF_8)) }.getOrDefault(JSONObject())
                val calls = out.optJSONArray("tool_calls")?.let { a ->
                    (0 until a.length()).mapNotNull { i ->
                        val f = a.optJSONObject(i)?.optJSONObject("function") ?: return@mapNotNull null
                        val args = f.opt("arguments")?.let { if (it is JSONObject) it.toString() else it.toString() }.orEmpty().ifBlank { "{}" }
                        ToolCall(a.optJSONObject(i)?.optString("id").orEmpty().ifBlank { "call_$i" }, f.optString("name"), args)
                    }.filter { it.name.isNotBlank() }
                }.orEmpty()
                val text = if (out.isNull("content")) "" else out.optString("content")
                LocalReply(clean(text), res[0], res[1], res[2] == 1, m.name, calls)
            }
        } finally {
            writing = false
            _busy.value = if (handle != 0L) "Ready" else null
            idleJob = scope.launch { delay(IDLE_MS); unload() }
        }
    }

    /** Asks a reply that is being written to stop where it is. */
    fun stop() { val h = handle; if (h != 0L && writing) LlamaNative.stop(h) }

    /** Lets go of the model's memory now (it loads again when next asked). */
    suspend fun unload() = lock.withLock { withContext(Dispatchers.Default) { release() } }

    private fun release() {
        if (handle != 0L) { LlamaNative.free(handle); handle = 0L; loadedId = null }
        _busy.value = null
    }

    /**
     * Lays the conversation out for the model, shortened until it fits in [budget] tokens: the oldest exchanges are
     * dropped first (the system prompt and the newest question are kept, with what followed it), then the longest
     * text is cut. A model whose format cannot take tools is laid out without them.
     */
    private fun fit(h: Long, turns: List<Turn>, tools: JSONArray?, budget: Int) {
        val system = turns.firstOrNull()?.takeIf { it.role == "system" }
        var rest = if (system != null) turns.drop(1) else turns
        var sys = system
        var toolText = tools?.takeIf { it.length() > 0 }?.toString().orEmpty()
        repeat(80) {
            val list = listOfNotNull(sys) + rest
            val n = LlamaNative.prepare(h, JSONArray().also { a -> list.forEach { a.put(it.json()) } }.toString().toByteArray(), toolText.toByteArray())
            if (n < 0) {
                if (toolText.isNotEmpty()) { toolText = ""; return@repeat }  // this model's format has no place for tools
                throw LocalModelException("The model's chat format could not take this conversation.")
            }
            if (n <= budget) return
            val users = rest.indices.filter { rest[it].role == "user" }
            val longest = (listOfNotNull(sys) + rest).maxByOrNull { it.content.length }
            when {
                users.size > 1 -> rest = rest.drop(users[1])  // the oldest exchange, with its tool calls and results
                longest != null && longest.content.length > 400 -> {
                    val cut = longest.copy(content = longest.content.take(longest.content.length / 2) + "\n[cut to fit]")
                    if (longest === sys) sys = cut else rest = rest.map { if (it === longest) cut else it }
                }
                else -> return  // as short as it goes: generate says if it is still too long
            }
        }
    }

    companion object {
        const val IDLE_MS = 120_000L
        fun gb(b: Long) = if (b >= 1_000_000_000) "%.1f GB".format(b / 1e9) else "${b / 1_000_000} MB"
        /** A model that thinks out loud first leaves its thinking in the text: only the answer is kept. */
        fun clean(s: String) = s.replace(Regex("(?s)<think>.*?</think>"), "").replace("<think>", "").trim()
    }
}
