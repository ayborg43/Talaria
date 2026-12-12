package app.talaria

import android.app.Application
import android.app.Activity
import android.os.Bundle
import app.talaria.data.Repo
import kotlinx.coroutines.flow.debounce
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import app.talaria.service.Notifier

class TalariaApp : Application() {
    lateinit var repo: Repo
        private set
    lateinit var notifier: Notifier
        private set
    lateinit var phone: app.talaria.phone.PhoneLink
        private set
    val voice: app.talaria.voice.VoiceController by lazy { app.talaria.voice.VoiceController(this, repo) }
    /** The model on this phone, loaded only while it is answering. */
    val local: app.talaria.local.LocalModel by lazy { app.talaria.local.LocalModel(this) }
    val localChat: app.talaria.local.LocalChat by lazy { app.talaria.local.LocalChat(this, local, app.talaria.local.LocalTools(this, local) { phone.ops.value }) }

    override fun onCreate() {
        super.onCreate()
        repo = Repo(this)
        notifier = Notifier(this, repo)
        notifier.start()
        repo.start()
        phone = app.talaria.phone.PhoneLink(this, repo).also { it.start() }
        keepWidgetCurrent()
        // When the network comes back the connection is retried at once instead of at the end of its wait.
        runCatching {
            getSystemService(android.net.ConnectivityManager::class.java).registerDefaultNetworkCallback(object : android.net.ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: android.net.Network) { repo.nudge() }
            })
        }
        // Whether a screen is showing decides if a reply is worth a notification.
        var started = 0
        registerActivityLifecycleCallbacks(object : ActivityLifecycleCallbacks {
            override fun onActivityStarted(activity: Activity) { started++; repo.foreground = true; notifier.cancelAll() }
            override fun onActivityStopped(activity: Activity) { started--; if (started <= 0) repo.foreground = false }
            override fun onActivityCreated(a: Activity, b: Bundle?) {}
            override fun onActivityResumed(a: Activity) {}
            override fun onActivityPaused(a: Activity) {}
            override fun onActivitySaveInstanceState(a: Activity, b: Bundle) {}
            override fun onActivityDestroyed(a: Activity) {}
        })
    }
}

@OptIn(kotlinx.coroutines.FlowPreview::class)
private fun TalariaApp.keepWidgetCurrent() {
    // While the app is alive it tells the widget what is going on; when it is not, the widget asks the server itself now and then.
    val scope = kotlinx.coroutines.CoroutineScope(kotlinx.coroutines.SupervisorJob() + kotlinx.coroutines.Dispatchers.Default)
    scope.launch {
        kotlinx.coroutines.flow.combine(repo.conn, repo.workers, repo.messages) { conn, workers, messages ->
            // Until the first look at the server arrives (or while it is out of reach) the widget keeps what it last said.
            if (conn is app.talaria.data.Conn.Connecting || conn is app.talaria.data.Conn.Offline) null
            else app.talaria.widget.WidgetState(
                signedIn = conn !is app.talaria.data.Conn.SignedOut,
                pending = messages.count { it.role == "approval" && it.state == "pending" },
                tasks = workers.count { it.kind != "main" },
            )
        }.filterNotNull().distinctUntilChanged().debounce(1_500).collect {
            app.talaria.widget.Widget.push(this@keepWidgetCurrent, it)
            // A task starting or finishing is usually a card moving on the board: let the board widget look too (it does nothing
            // unless that widget is on a home screen), and say so at once when signed out.
            if (!it.signedIn) app.talaria.widget.BoardWidget.push(this@keepWidgetCurrent, app.talaria.widget.BoardWidgetState())
            else scope.launch { app.talaria.widget.BoardWidget.refresh(this@keepWidgetCurrent) }
        }
    }
}

val Activity.repo: Repo get() = (application as TalariaApp).repo