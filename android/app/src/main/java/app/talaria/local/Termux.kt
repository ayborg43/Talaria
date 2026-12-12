package app.talaria.local

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.content.ContextCompat
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import java.util.concurrent.atomic.AtomicInteger
import kotlin.coroutines.resume

/**
 * Running a command in Termux, the Linux command line for Android, which Talaria cannot do itself: Android lets an
 * app run nothing it has downloaded, and nothing outside its own folder. Termux runs the command as its own (with its
 * packages: python, git, curl...) and sends the output back. It needs, once: Termux installed, "allow-external-apps =
 * true" in ~/.termux/termux.properties, and Android's "Run commands in Termux environment" permission for Talaria.
 */
object Termux {
    const val PACKAGE = "com.termux"
    const val PERMISSION = "com.termux.permission.RUN_COMMAND"
    private const val HOME = "/data/data/com.termux/files/home"
    private const val BASH = "/data/data/com.termux/files/usr/bin/bash"
    const val MAX_OUTPUT = 4000
    private val next = AtomicInteger(1)

    data class Result(val stdout: String, val stderr: String, val exitCode: Int?, val error: String) {
        /** What the model (or the server) is told: the output, cut to fit, and how it ended. */
        fun words(): String = buildString {
            if (error.isNotBlank()) { append("Termux could not run it: ").append(error.trim()); return@buildString }
            append("exit code ").append(exitCode ?: "unknown").append('\n')
            if (stdout.isNotBlank()) append("output:\n").append(cut(stdout))
            if (stderr.isNotBlank()) append("\nerrors:\n").append(cut(stderr))
            if (stdout.isBlank() && stderr.isBlank()) append("(no output)")
        }
        private fun cut(s: String) = if (s.length > MAX_OUTPUT) s.take(MAX_OUTPUT) + "\n[cut: ${s.length - MAX_OUTPUT} more characters]" else s.trimEnd()
    }

    fun installed(ctx: Context): Boolean = runCatching { ctx.packageManager.getPackageInfo(PACKAGE, 0); true }.getOrDefault(false)
    fun permitted(ctx: Context): Boolean = ContextCompat.checkSelfPermission(ctx, PERMISSION) == PackageManager.PERMISSION_GRANTED
    fun ready(ctx: Context) = installed(ctx) && permitted(ctx)

    /** What stands in the way, in words for the person, or null when commands can run. */
    fun missing(ctx: Context): String? = when {
        !installed(ctx) -> "Termux is not installed on this phone."
        !permitted(ctx) -> "Talaria has not been allowed to run commands in Termux (Android asks once)."
        else -> null
    }

    /**
     * Runs [command] with bash in Termux's home folder and waits up to [timeoutMs] for it to finish. The command is
     * passed to bash as one argument; Talaria adds nothing to it.
     */
    suspend fun run(ctx: Context, command: String, timeoutMs: Long = 120_000): Result {
        missing(ctx)?.let { return Result("", "", null, it) }
        val app = ctx.applicationContext
        val action = "app.talaria.TERMUX_RESULT_" + next.getAndIncrement()
        return withTimeoutOrNull(timeoutMs) {
            suspendCancellableCoroutine { cont ->
                val receiver = object : BroadcastReceiver() {
                    override fun onReceive(c: Context, i: Intent) {
                        runCatching { app.unregisterReceiver(this) }
                        val b = i.getBundleExtra("result")
                        val r = if (b == null) Result("", "", null, "Termux sent no result.")
                        else Result(b.getString("stdout").orEmpty(), b.getString("stderr").orEmpty(),
                            if (b.containsKey("exitCode")) b.getInt("exitCode") else null,
                            b.getString("errmsg").orEmpty().takeIf { b.getInt("err", -1).let { e -> e > 0 } }.orEmpty())
                        if (cont.isActive) cont.resume(r)
                    }
                }
                ContextCompat.registerReceiver(app, receiver, IntentFilter(action), ContextCompat.RECEIVER_NOT_EXPORTED)
                cont.invokeOnCancellation { runCatching { app.unregisterReceiver(receiver) } }
                // Termux fills in the result, so the intent must be mutable; it names this app, so only this app hears it.
                val back = PendingIntent.getBroadcast(app, 0, Intent(action).setPackage(app.packageName),
                    PendingIntent.FLAG_ONE_SHOT or (if (Build.VERSION.SDK_INT >= 31) PendingIntent.FLAG_MUTABLE else 0))
                val run = Intent("com.termux.RUN_COMMAND").setClassName(PACKAGE, "com.termux.app.RunCommandService")
                    .putExtra("com.termux.RUN_COMMAND_PATH", BASH)
                    .putExtra("com.termux.RUN_COMMAND_ARGUMENTS", arrayOf("-c", command))
                    .putExtra("com.termux.RUN_COMMAND_WORKDIR", HOME)
                    .putExtra("com.termux.RUN_COMMAND_BACKGROUND", true)
                    .putExtra("com.termux.RUN_COMMAND_PENDING_INTENT", back)
                val started = runCatching { app.startService(run) }.recoverCatching { if (Build.VERSION.SDK_INT >= 26) app.startForegroundService(run) else throw it }
                started.exceptionOrNull()?.let { e ->
                    runCatching { app.unregisterReceiver(receiver) }
                    if (cont.isActive) cont.resume(Result("", "", null, when (e) {
                        is SecurityException -> "Termux refused. In Termux, run: mkdir -p ~/.termux && echo 'allow-external-apps = true' >> ~/.termux/termux.properties"
                        else -> e.message ?: "Termux could not be started."
                    }))
                }
            }
        } ?: Result("", "", null, "It was still running after ${timeoutMs / 1000} seconds, so Talaria stopped waiting (it may still be running in Termux).")
    }
}
