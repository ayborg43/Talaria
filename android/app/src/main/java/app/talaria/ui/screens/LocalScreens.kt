package app.talaria.ui.screens

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import app.talaria.TalariaApp
import app.talaria.local.Catalog
import app.talaria.local.Fetch
import app.talaria.local.LocalModel
import app.talaria.phone.Op
import app.talaria.ui.components.Button
import app.talaria.ui.components.ErrorNote
import app.talaria.ui.components.Gap
import app.talaria.ui.components.Markdown
import app.talaria.ui.components.OutlinedTextField
import app.talaria.ui.components.Panel
import app.talaria.ui.components.Pill
import app.talaria.ui.components.RoundIconButton
import app.talaria.ui.components.SecondaryButton
import app.talaria.ui.components.SectionTitle
import app.talaria.ui.components.TextButton
import app.talaria.ui.components.Tone
import app.talaria.ui.theme.Ti
import kotlinx.coroutines.launch

/** Choosing, downloading and setting up the model that runs on this phone. */
@Composable
fun LocalModelScreen(onBack: () -> Unit, onChat: () -> Unit, modifier: Modifier = Modifier) {
    BackHandler(onBack = onBack)
    val app = LocalContext.current.applicationContext as TalariaApp
    val local = app.local
    val fetch by local.fetch.collectAsState()
    val installed by local.installed.collectAsState()
    val selected by local.selected.collectAsState()
    val busy by local.busy.collectAsState()
    val ops by app.phone.ops.collectAsState()
    val scope = rememberCoroutineScope()
    var offline by remember { mutableStateOf(local.offlineChat) }
    var ctxSize by remember { mutableStateOf(local.contextSize) }
    var threads by remember { mutableStateOf(local.threads) }
    val ram = remember {
        val mi = android.app.ActivityManager.MemoryInfo()
        (app.getSystemService(android.app.ActivityManager::class.java)).getMemoryInfo(mi)
        mi.totalMem
    }

    Column(modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text("On-phone model", style = MaterialTheme.typography.titleLarge) },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Ti.Back, "Back") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
        )
        LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(horizontal = 16.dp, vertical = 4.dp)) {
            item {
                Text(
                    "A small model that runs on this phone, with no internet and no cost. It can chat when the server is out of reach, and your server can ask it for short jobs. It is much less capable than the models your server uses, and cannot use tools.",
                    style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 4.dp),
                )
                if (!local.supported) { Gap(8.dp); ErrorNote("This phone does not have a 64-bit Arm processor, so it cannot run the model.") }
                Gap(4.dp)
                Text(
                    "This phone has ${LocalModel.gb(ram)} of memory." + (busy?.let { " The model is ${it.lowercase()}" + (if (it == "Ready") ", and is let go of after two minutes with nothing to do." else ".") } ?: " No model is loaded now."),
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 4.dp),
                )
            }

            item { SectionTitle("Models") }
            items(Catalog.all, key = { it.id }) { m ->
                val have = m.id in installed
                val running = (fetch as? Fetch.Running)?.takeIf { it.id == m.id }
                val failed = (fetch as? Fetch.Failed)?.takeIf { it.id == m.id }
                Panel(Modifier.fillMaxWidth().padding(bottom = 8.dp)) {
                    Column(Modifier.padding(16.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(m.name, style = MaterialTheme.typography.titleMedium, modifier = Modifier.weight(1f))
                            if (have && selected == m.id) Pill("In use", Tone.Brass) else Text(LocalModel.gb(m.bytes), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                        Gap(4.dp)
                        Text(m.about, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        running?.let {
                            Gap(10.dp)
                            LinearProgressIndicator(progress = { if (it.total > 0) it.done.toFloat() / it.total else 0f }, Modifier.fillMaxWidth())
                            Gap(4.dp)
                            Text("${LocalModel.gb(it.done)} of ${LocalModel.gb(it.total)}. Keep Talaria open until it is done; if it stops, it carries on from there.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                        failed?.let { Gap(8.dp); ErrorNote(it.why) }
                        Gap(8.dp)
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            when {
                                running != null -> SecondaryButton(onClick = { local.cancelDownload() }) { Text("Pause download") }
                                !have -> SecondaryButton(onClick = { local.download(m) }, enabled = local.supported && fetch !is Fetch.Running) {
                                    Text(if (local.partBytes(m) > 0) "Carry on downloading" else "Download")
                                }
                                else -> {
                                    if (selected != m.id) SecondaryButton(onClick = { local.select(m.id) }) { Text("Use this one") }
                                    TextButton(onClick = { scope.launch { local.delete(m) } }) { Text("Delete") }
                                }
                            }
                        }
                    }
                }
            }

            item {
                SectionTitle("What it is used for")
                Panel(Modifier.fillMaxWidth()) {
                    Column {
                        ToggleRow("Chat with it when offline", "When the server cannot be reached, the chat offers a conversation with this model instead. That conversation stays on this phone.", offline) { offline = it; local.offlineChat = it }
                        HorizontalDivider(Modifier.padding(horizontal = 16.dp), color = MaterialTheme.colorScheme.outlineVariant.copy(alpha = 0.5f))
                        ToggleRow(
                            "Let the server use it",
                            "Your server may send this model a conversation and get its answer, over the same link as Your phone. On the server, add a model of type \"This phone\" under AI models, and give it the jobs you want done here. It only answers while this phone is linked.",
                            Op.MODEL in ops, enabled = local.supported,
                        ) { on -> app.phone.setOps(if (on) ops + Op.MODEL else ops - Op.MODEL) }
                    }
                }
                Gap(8.dp)
                Button(onClick = onChat, enabled = local.current != null, modifier = Modifier.fillMaxWidth()) { Text("Chat with it now") }
            }

            item {
                SectionTitle("How much it reads at once")
                Text("A longer memory lets it read more of a conversation, and uses more of the phone's memory.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 4.dp))
                Gap(6.dp)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    listOf(2048 to "Short", 4096 to "Medium", 8192 to "Long").forEach { (n, label) ->
                        FilterChip(selected = ctxSize == n, onClick = { ctxSize = n; local.contextSize = n }, label = { Text(label) })
                    }
                }
                SectionTitle("Processor cores it uses")
                Text("More is faster up to a point, and warmer. Four suits most phones.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 4.dp))
                Gap(6.dp)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    listOf(2, 4, 6).forEach { n -> FilterChip(selected = threads == n, onClick = { threads = n; local.threads = n }, label = { Text("$n") }) }
                }
                Gap(24.dp)
            }
        }
    }
}

/** A conversation with the phone's own model, kept on the phone. */
@Composable
fun LocalChatScreen(onBack: () -> Unit, onSetup: () -> Unit, modifier: Modifier = Modifier) {
    BackHandler(onBack = onBack)
    val app = LocalContext.current.applicationContext as TalariaApp
    val chat = app.localChat
    val msgs by chat.messages.collectAsState()
    val writing by chat.writing.collectAsState()
    val busy by app.local.busy.collectAsState()
    val installed by app.local.installed.collectAsState()
    var text by remember { mutableStateOf("") }
    val list = rememberLazyListState()
    LaunchedEffect(msgs.size, writing?.length) { val n = msgs.size + (if (writing != null) 1 else 0); if (n > 0) list.scrollToItem(n) }

    Column(modifier.fillMaxSize()) {
        TopAppBar(
            title = {
                Column {
                    Text("On-phone chat", style = MaterialTheme.typography.titleLarge)
                    Text(app.local.current?.name ?: "No model yet", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Ti.Back, "Back") } },
            actions = {
                IconButton(onClick = onSetup) { Icon(Ti.Sliders, "Set up the model") }
                IconButton(onClick = { chat.clear() }, enabled = msgs.isNotEmpty()) { Icon(Ti.Trash, "Clear this conversation") }
            },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
        )
        LazyColumn(Modifier.weight(1f).fillMaxWidth(), state = list, contentPadding = PaddingValues(horizontal = 12.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            item {
                Text(
                    if (installed.isEmpty() || app.local.current == null) "No model is on this phone yet. Download one first (it is a large file, so Wi-Fi is best)."
                    else "This conversation runs on this phone and stays here. The model has no internet and no tools, and makes more mistakes than your server's models.",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(4.dp),
                )
                if (app.local.current == null) Button(onClick = onSetup) { Text("Choose a model") }
            }
            items(msgs) { m -> Bubble(m.role, m.text, m.note) }
            writing?.let { w -> item { Bubble("assistant", w.ifBlank { if (busy == "Loading") "Loading the model…" else "…" }, "") } }
        }
        Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedTextField(text, { text = it }, Modifier.weight(1f), placeholder = { Text("Ask the phone's model") }, maxLines = 5, enabled = app.local.current != null)
            if (writing != null) RoundIconButton(Ti.Stop, "Stop", onClick = { chat.stop() })
            else RoundIconButton(Ti.Send, "Send", onClick = { chat.send(text); text = "" }, enabled = text.isNotBlank() && app.local.current != null)
        }
    }
}

@Composable
private fun Bubble(role: String, text: String, note: String) {
    val mine = role == "user"
    Box(Modifier.fillMaxWidth(), contentAlignment = if (mine) Alignment.CenterEnd else Alignment.CenterStart) {
        when (role) {
            "error" -> ErrorNote(text)
            else -> Surface(
                shape = MaterialTheme.shapes.large,
                color = if (mine) MaterialTheme.colorScheme.surfaceContainerHigh else MaterialTheme.colorScheme.surfaceContainerLow,
                modifier = Modifier.widthIn(max = 520.dp),
            ) {
                Column(Modifier.padding(horizontal = 14.dp, vertical = 10.dp)) {
                    if (mine) Text(text, style = MaterialTheme.typography.bodyLarge) else Markdown(text)
                    if (note.isNotBlank()) { Gap(4.dp); Text(note, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
                }
            }
        }
    }
}
