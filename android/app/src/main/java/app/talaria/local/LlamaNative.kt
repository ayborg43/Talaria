package app.talaria.local

/** The JNI bridge to llama.cpp (src/main/cpp/talaria_llama.cpp). Text crosses as UTF-8 bytes. */
object LlamaNative {
    /** Told each new piece of the reply's visible text; returns false to stop. */
    fun interface Sink { fun onPiece(utf8: ByteArray): Boolean }

    @Volatile private var ready = false

    /** Loads the native code once. False on a phone it was not built for (not 64-bit Arm). */
    @Synchronized fun ensure(libDir: String): Boolean {
        if (ready) return true
        return try {
            System.loadLibrary("talaria_llama")
            init(libDir)
            ready = true
            true
        } catch (_: UnsatisfiedLinkError) { false }
    }

    @JvmStatic external fun init(libDir: String)
    @JvmStatic external fun load(path: String, nCtx: Int, nThreads: Int): Long
    @JvmStatic external fun free(h: Long)
    @JvmStatic external fun contextSize(h: Long): Int
    @JvmStatic external fun describe(h: Long): String
    /** Lays out OpenAI-style messages and tools (JSON, or empty) in the model's own format; the tokens it came to, or -1. */
    @JvmStatic external fun prepare(h: Long, messages: ByteArray, tools: ByteArray): Int
    @JvmStatic external fun stop(h: Long)
    /** Writes the reply to what [prepare] laid out: {tokens read, written, cut off (1), error}. */
    @JvmStatic external fun generate(h: Long, maxTokens: Int, temp: Float, sink: Sink): IntArray
    /** The last reply, parsed, as JSON: content and tool_calls. */
    @JvmStatic external fun result(h: Long): ByteArray
}
