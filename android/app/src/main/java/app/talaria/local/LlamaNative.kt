package app.talaria.local

/** The JNI bridge to llama.cpp (src/main/cpp/talaria_llama.cpp). Text crosses as UTF-8 bytes. */
object LlamaNative {
    /** Told each finished piece of the reply; returns false to stop. */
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
    @JvmStatic external fun format(h: Long, roles: Array<ByteArray>, contents: Array<ByteArray>): ByteArray?
    @JvmStatic external fun count(h: Long, text: ByteArray): Int
    @JvmStatic external fun stop(h: Long)
    @JvmStatic external fun generate(h: Long, prompt: ByteArray, maxTokens: Int, temp: Float, sink: Sink): IntArray
}
