package app.talaria.ui.screens

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.PrimaryTabRow
import androidx.compose.material3.Tab
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import app.talaria.data.CardDto
import app.talaria.data.ProjectDto
import app.talaria.data.ProjectPageDto
import app.talaria.data.ProjectsDto
import app.talaria.data.Repo
import app.talaria.ui.components.Button
import app.talaria.ui.components.EmptyState
import app.talaria.ui.components.ErrorNote
import app.talaria.ui.components.Gap
import app.talaria.ui.components.Markdown
import app.talaria.ui.components.OutlinedTextField
import app.talaria.ui.components.Panel
import app.talaria.ui.components.Pill
import app.talaria.ui.components.SecondaryButton
import app.talaria.ui.components.SectionTitle
import app.talaria.ui.components.TextButton
import app.talaria.ui.components.Tone
import app.talaria.ui.rememberPolled
import app.talaria.ui.theme.Ti
import app.talaria.ui.theme.extra
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private val statusNames = mapOf("active" to "Active", "paused" to "Paused", "archived" to "Archived")

private fun dollars(d: Double) = "$" + String.format(java.util.Locale.US, "%.2f", d)

/** The projects: work kept apart, each with its own board, folder and daily budget. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun ProjectsTab(repo: Repo, onOpen: (String) -> Unit, onNew: () -> Unit) {
    val list = rememberPolled(8000, "projects") { repo.api.getJson<ProjectsDto>("/api/projects") }
    val scope = rememberCoroutineScope()
    var refreshing by remember { mutableStateOf(false) }
    val d = list.value
    PullToRefreshBox(refreshing, onRefresh = { scope.launch { refreshing = true; list.refresh(); kotlinx.coroutines.delay(500); refreshing = false } }, modifier = Modifier.fillMaxSize()) {
        LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp)) {
            when {
                d == null && list.loading -> item { Gap(8.dp); app.talaria.ui.components.SkeletonCard(lines = 3) }
                d != null && !d.available -> item { EmptyState("No projects here", "This server does not have projects set up.") }
                d != null -> {
                    val open = d.projects.filter { it.status != "archived" }
                    val shelved = d.projects.filter { it.status == "archived" }
                    item {
                        Gap(8.dp)
                        SecondaryButton(onClick = onNew, enabled = open.size < d.max_projects, shape = MaterialTheme.shapes.large, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                            Icon(Ti.Plus, null); Text("New project", Modifier.padding(start = 8.dp))
                        }
                        Text(
                            "Work you keep apart, each with its own board, folder and daily budget. Every task on a project is given its brief.",
                            Modifier.padding(top = 10.dp, start = 4.dp, end = 4.dp), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                    item { SectionTitle("Your projects") { Pill("${open.size} of ${d.max_projects}") } }
                    if (open.isEmpty()) item { Text("No projects yet. Make one, or ask in the chat: “make a project for my shoe shop, \$5 a day”.", Modifier.padding(4.dp), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
                    items(open, key = { it.id }) { p -> ProjectRow(p) { onOpen(p.id) }; Gap(8.dp) }
                    if (shelved.isNotEmpty()) {
                        item { SectionTitle("Archived") }
                        items(shelved, key = { it.id }) { p -> ProjectRow(p) { onOpen(p.id) }; Gap(8.dp) }
                    }
                }
            }
            list.error?.let { item { Gap(8.dp); ErrorNote(it) } }
            item { Gap(24.dp) }
        }
    }
}

@Composable
private fun ProjectRow(p: ProjectDto, onOpen: () -> Unit) {
    Panel(Modifier.fillMaxWidth().clip(MaterialTheme.shapes.large).clickable(onClick = onOpen)) {
        Row(Modifier.padding(horizontal = 16.dp, vertical = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(p.name, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(
                    "${dollars(p.spent_today)} of ${dollars(p.spend_per_day)} today · ${p.cards} ${if (p.cards == 1) "card" else "cards"}" +
                        (if (p.running_now > 0) " · ${p.running_now} running" else "") + (if (p.waiting > 0) " · ${p.waiting} to review" else ""),
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Pill(statusNames[p.status] ?: p.status, if (p.status == "active") Tone.Ok else Tone.Neutral)
        }
    }
}

/** Make a project, or change one: its name, brief, daily limit and how many of its tasks run at once. */
@OptIn(ExperimentalMaterial3Api::class, androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
@Composable
fun ProjectFormScreen(repo: Repo, project: ProjectDto?, onDone: (String?) -> Unit, modifier: Modifier = Modifier) {
    var name by remember { mutableStateOf(project?.name.orEmpty()) }
    var brief by remember { mutableStateOf(project?.brief.orEmpty()) }
    var spend by remember { mutableStateOf(project?.spend_per_day?.let { if (it > 0) String.format(java.util.Locale.US, "%.2f", it) else "" }.orEmpty()) }
    var running by remember { mutableIntStateOf(project?.running ?: 2) }
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val limit = spend.trim().toDoubleOrNull()
    Column(modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text(if (project == null) "New project" else "Brief and settings", style = MaterialTheme.typography.titleLarge) },
            navigationIcon = { IconButton(onClick = { onDone(null) }) { Icon(Ti.Back, "Back") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
        )
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 8.dp)) {
            OutlinedTextField(name, { name = it.take(60) }, label = { Text("Name") }, singleLine = true, modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium)
            Gap(12.dp)
            OutlinedTextField(
                spend, { spend = it.filter { c -> c.isDigit() || c == '.' }.take(8) }, label = { Text("Daily spending limit (\$)") }, singleLine = true,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                supportingText = { Text("Its work runs while nobody watches, so it needs a limit. It pauses for the day when it is reached.") },
                modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium,
            )
            Gap(12.dp)
            OutlinedTextField(
                brief, { brief = it.take(4000) }, label = { Text("Brief") }, supportingText = { Text("What it is, its goals and what is off-limits. Every task on the project is given it. ${brief.length} / 4000") },
                minLines = 5, maxLines = 14, modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium,
            )
            Gap(16.dp)
            Text("Tasks at once", style = MaterialTheme.typography.labelLarge)
            Gap(8.dp)
            androidx.compose.foundation.layout.FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                (1..3).forEach { n -> FilterChip(selected = running == n, onClick = { running = n }, label = { Text("$n") }) }
            }
            error?.let { Gap(12.dp); ErrorNote(it) }
            Gap(20.dp)
            Button(
                onClick = {
                    busy = true; error = null
                    scope.launch {
                        try {
                            val body = buildJsonObject {
                                put("action", if (project == null) "add" else "update")
                                if (project != null) put("id", project.id)
                                put("name", name.trim()); put("brief", brief.trim()); put("spend_per_day", limit ?: 0.0); put("running", running)
                            }
                            val d = app.talaria.data.AppJson.decodeFromString(ProjectsDto.serializer(), repo.api.postJson("/api/projects", body))
                            onDone(d.project)
                        } catch (e: Exception) { error = e.message }
                        busy = false
                    }
                },
                enabled = name.isNotBlank() && (limit ?: 0.0) > 0 && !busy, shape = MaterialTheme.shapes.large, modifier = Modifier.fillMaxWidth().heightIn(min = 52.dp),
            ) { Text(if (project == null) "Make project" else "Save") }
            Gap(24.dp)
        }
    }
}

/** One project: how its day is going, its board, what its work reported, and its controls. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProjectScreen(
    repo: Repo, id: String, onBack: () -> Unit, onEdit: (ProjectDto) -> Unit, onWatch: (String) -> Unit,
    onOpenCard: (CardDto) -> Unit, onNewCard: () -> Unit, modifier: Modifier = Modifier,
) {
    val page = rememberPolled(6000, "project-$id") { repo.api.getJson<ProjectPageDto>("/api/projects/" + java.net.URLEncoder.encode(id, "UTF-8")) }
    var view by remember { mutableIntStateOf(0) }
    var error by remember { mutableStateOf<String?>(null) }
    var confirmDelete by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val p = page.value?.project
    fun act(body: JsonObject, then: () -> Unit = {}) = scope.launch {
        try { repo.api.postJson("/api/projects", body); error = null; page.refresh(); then() } catch (e: Exception) { error = e.message }
    }
    fun status(s: String) = act(buildJsonObject { put("action", "update"); put("id", id); put("status", s) })
    Column(modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text(p?.name ?: "Project", style = MaterialTheme.typography.titleLarge, maxLines = 1, overflow = TextOverflow.Ellipsis) },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Ti.Back, "Back") } },
            actions = { if (p != null) TextButton(onClick = { onEdit(p) }) { Text("Edit") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
        )
        if (p == null) {
            if (page.loading) app.talaria.ui.components.SkeletonCard(lines = 3, modifier = Modifier.padding(16.dp))
            page.error?.let { ErrorNote(it, Modifier.padding(16.dp)) }
            return@Column
        }
        Column(Modifier.padding(horizontal = 16.dp)) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Pill(statusNames[p.status] ?: p.status, if (p.status == "active") Tone.Ok else Tone.Neutral)
                Text("${dollars(p.spent_today)} of ${dollars(p.spend_per_day)} today · ${p.running_now} of ${p.running} running", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
            }
            if (p.spent_today >= p.spend_per_day) { Gap(6.dp); Text("It has used today’s limit, so its cards wait until tomorrow (or until you raise the limit).", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.extra.bad) }
            Gap(8.dp)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                when (p.status) {
                    "active" -> { SecondaryButton(onClick = { status("paused") }, shape = MaterialTheme.shapes.medium) { Text("Pause") }; SecondaryButton(onClick = { status("archived") }, shape = MaterialTheme.shapes.medium) { Text("Archive") } }
                    "paused" -> { Button(onClick = { status("active") }, shape = MaterialTheme.shapes.medium) { Text("Resume") }; SecondaryButton(onClick = { status("archived") }, shape = MaterialTheme.shapes.medium) { Text("Archive") } }
                    else -> { Button(onClick = { status("paused") }, shape = MaterialTheme.shapes.medium) { Text("Restore") }; SecondaryButton(onClick = { confirmDelete = true }, shape = MaterialTheme.shapes.medium) { Text("Delete") } }
                }
            }
            error?.let { Gap(8.dp); ErrorNote(it) }
        }
        PrimaryTabRow(selectedTabIndex = view, containerColor = MaterialTheme.colorScheme.background, contentColor = MaterialTheme.colorScheme.onSurface, modifier = Modifier.padding(top = 8.dp)) {
            listOf("Board", "Reports", "Brief").forEachIndexed { i, t -> Tab(selected = view == i, onClick = { view = i }, text = { Text(t, style = MaterialTheme.typography.labelLarge) }) }
        }
        when (view) {
            0 -> BoardTab(repo, onWatch = onWatch, onOpenCard = onOpenCard, onNewCard = onNewCard, project = id)
            1 -> LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(16.dp)) {
                val feed = page.value?.feed.orEmpty()
                if (feed.isEmpty()) item { Text("Nothing yet. When a card’s task finishes, what it reported shows here and on the card.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
                items(feed) { e ->
                    Panel(Modifier.fillMaxWidth()) {
                        Column(Modifier.padding(14.dp)) {
                            Text(app.talaria.ui.ago(e.at), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                            Gap(4.dp)
                            Markdown(e.text.take(1200))
                        }
                    }
                    Gap(8.dp)
                }
            }
            else -> Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp)) {
                if (p.brief.isBlank()) Text("No brief yet. Tap Edit to say what the project is, its goals and what is off-limits.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                else Panel(Modifier.fillMaxWidth()) { Column(Modifier.padding(14.dp)) { Markdown(p.brief) } }
                Gap(12.dp)
                Text("Its files are kept in the folder ${page.value?.folder.orEmpty()} of wherever its tasks run.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
    if (confirmDelete && p != null) AlertDialog(
        onDismissRequest = { confirmDelete = false },
        title = { Text("Delete this project?") },
        text = { Text("“${p.name}” and its board are removed for good. Its folder of files is left where it is.") },
        confirmButton = { TextButton(onClick = { confirmDelete = false; act(buildJsonObject { put("action", "delete"); put("id", id) }, onBack) }) { Text("Delete") } },
        dismissButton = { TextButton(onClick = { confirmDelete = false }) { Text("Keep") } },
    )
}
