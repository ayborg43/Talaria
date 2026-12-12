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
import androidx.compose.foundation.layout.wrapContentWidth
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
import app.talaria.data.HireDto
import app.talaria.data.ProposalDto
import app.talaria.data.StaffDto
import app.talaria.data.ProjectsDto
import app.talaria.data.ProjectTemplateDto
import app.talaria.data.ProjectDayDto
import app.talaria.data.*
import app.talaria.data.Repo
import app.talaria.ui.components.Button
import app.talaria.ui.components.EmptyState
import app.talaria.ui.components.ErrorNote
import app.talaria.ui.components.Gap
import androidx.compose.foundation.layout.isImeVisible
import androidx.compose.foundation.layout.width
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
    var importNote by remember { mutableStateOf<String?>(null) }
    var importError by remember { mutableStateOf<String?>(null) }
    val ctx = androidx.compose.ui.platform.LocalContext.current
    val pick = androidx.activity.compose.rememberLauncherForActivityResult(androidx.activity.result.contract.ActivityResultContracts.OpenDocument()) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        scope.launch {
            try {
                val text = kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
                    ctx.contentResolver.openInputStream(uri)?.use { it.readBytes() } ?: ByteArray(0)
                }
                if (text.size > 8 shl 20) throw Exception("That file is too large to be a project export.")
                val got = app.talaria.data.AppJson.decodeFromString(ProjectsDto.serializer(), repo.api.post("/api/projects/import", String(text)))
                importError = null
                importNote = (listOf("Imported, paused. Read its brief and staff instructions before you resume it: they steer its staff.") + got.notes).joinToString(" ")
                list.refresh(); onOpen(got.project)
            } catch (e: Exception) { importError = e.message }
        }
    }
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
                    item {
                        TextButton(onClick = { pick.launch(arrayOf("application/json", "text/plain", "application/octet-stream")) }, enabled = open.size < d.max_projects) { Text("Import a project from a file…") }
                        importNote?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 4.dp)) }
                        importError?.let { ErrorNote(it) }
                    }
                    if (open.size > 1) item { Overview(open) }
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

private fun waits(p: ProjectDto) = buildList {
    if (p.needs_you > 0) add("${p.needs_you} to allow")
    if (p.proposed > 0) add("${p.proposed} planned ${if (p.proposed == 1) "card" else "cards"}")
    if (p.questions > 0) add("${p.questions} ${if (p.questions == 1) "question" else "questions"}")
    if (p.waiting > 0) add("${p.waiting} to review")
}

/** Every open project at a glance: what it spends and what waits for you. */
@Composable
private fun Overview(open: List<ProjectDto>) {
    val asks = open.sumOf { it.needs_you + it.proposed + it.questions }
    SectionTitle("Overview") { Pill(if (asks > 0) "$asks waiting for you" else "nothing waiting", if (asks > 0) Tone.Brass else Tone.Neutral) }
    Panel(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(14.dp)) {
            open.forEach { p ->
                val w = waits(p)
                Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(p.name, style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                    Text(dollars(p.spent_today) + " / " + dollars(p.spend_per_day), style = MaterialTheme.typography.bodySmall,
                        color = if (p.spent_today >= p.spend_per_day) MaterialTheme.extra.bad else MaterialTheme.colorScheme.onSurfaceVariant)
                }
                Text((if (w.isEmpty()) "Nothing waiting" else w.joinToString(" · ")) + " · ${p.staff} staff · ${dollars(p.spent_month)} this month",
                    style = MaterialTheme.typography.bodySmall, color = if (w.isEmpty()) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.onSurface)
                Gap(6.dp)
            }
            androidx.compose.material3.HorizontalDivider()
            Gap(6.dp)
            Text("All: ${dollars(open.sumOf { it.spent_today })} of ${dollars(open.sumOf { it.spend_per_day })} today · ${dollars(open.sumOf { it.spent_month })} this month · ${open.sumOf { it.staff }} staff",
                style = MaterialTheme.typography.labelLarge)
        }
    }
    Gap(4.dp)
}

/** The template a project was just made from, so its Team tab can propose the template's staff once. */
internal object PendingTemplate { var project = ""; var template = "" }

@Composable
private fun ProjectRow(p: ProjectDto, onOpen: () -> Unit) {
    Panel(Modifier.fillMaxWidth().clip(MaterialTheme.shapes.large).clickable(onClick = onOpen)) {
        Row(Modifier.padding(horizontal = 16.dp, vertical = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(p.name, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(
                    "${dollars(p.spent_today)} of ${dollars(p.spend_per_day)} today · ${p.cards} ${if (p.cards == 1) "card" else "cards"}" +
                        (if (p.running_now > 0) " · ${p.running_now} running" else "") + waits(p).joinToString("") { " · $it" },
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
    var dayStart by remember { mutableStateOf(project?.hours?.start ?: "09:00") }
    var dayEnd by remember { mutableStateOf(project?.hours?.end ?: "17:00") }
    var weekends by remember { mutableStateOf(project?.hours?.weekends ?: true) }
    var autoPlan by remember { mutableStateOf(project?.auto_plan ?: false) }
    var template by remember { mutableStateOf<ProjectTemplateDto?>(null) }
    var templates by remember { mutableStateOf<List<ProjectTemplateDto>>(emptyList()) }
    if (project == null) LaunchedEffect(Unit) { templates = runCatching { repo.api.getJson<ProjectsDto>("/api/projects").templates }.getOrDefault(emptyList()) }
    val blanks = template?.let { t -> Regex("""\[[^\]]+]""").findAll(t.brief).map { it.value }.filter { brief.contains(it) }.toList() }.orEmpty()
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
            if (templates.isNotEmpty()) {
                Text("Start from", style = MaterialTheme.typography.labelLarge)
                Gap(8.dp)
                androidx.compose.foundation.layout.FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    FilterChip(selected = template == null, onClick = { if (template != null && brief == template?.brief) brief = ""; template = null }, label = { Text("Blank") })
                    templates.forEach { t ->
                        FilterChip(selected = template?.id == t.id, onClick = {
                            if (brief.isBlank() || brief == template?.brief) brief = t.brief
                            template = t
                        }, label = { Text(t.name) })
                    }
                }
                template?.let { t ->
                    Text(t.about + " Staff to hire, which you can change first: " + t.staff.joinToString { "${it.name} (${it.role})" } + ". Fill in the parts of the brief in [square brackets].",
                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 4.dp))
                }
                Gap(12.dp)
            }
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
            Gap(16.dp)
            Text("Working hours", style = MaterialTheme.typography.labelLarge)
            Gap(8.dp)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(dayStart, { dayStart = it.filter { c -> c.isDigit() || c == ':' }.take(5) }, label = { Text("Starts") }, placeholder = { Text("09:00") }, singleLine = true, modifier = Modifier.weight(1f), shape = MaterialTheme.shapes.medium)
                OutlinedTextField(dayEnd, { dayEnd = it.filter { c -> c.isDigit() || c == ':' }.take(5) }, label = { Text("Ends") }, placeholder = { Text("17:00") }, singleLine = true, modifier = Modifier.weight(1f), shape = MaterialTheme.shapes.medium)
            }
            Text("Each of its staff plans at the start and reports at the end; their cards run only within these hours.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 4.dp))
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth().padding(top = 8.dp)) {
                Text("Weekends are working days", style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                androidx.compose.material3.Switch(weekends, { weekends = it })
            }
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth().padding(top = 4.dp)) {
                Text("Start plans without waiting for my approval", style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                androidx.compose.material3.Switch(autoPlan, { autoPlan = it })
            }
            error?.let { Gap(12.dp); ErrorNote(it) }
            if (blanks.isNotEmpty()) Text("Fill in ${blanks.first()} in the brief: every task is given it.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.extra.bad, modifier = Modifier.padding(top = 12.dp))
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
                                put("hours", buildJsonObject { put("start", dayStart.trim()); put("end", dayEnd.trim()); put("weekends", weekends) })
                                put("auto_plan", autoPlan)
                            }
                            val d = app.talaria.data.AppJson.decodeFromString(ProjectsDto.serializer(), repo.api.postJson("/api/projects", body))
                            if (project == null && template != null) { PendingTemplate.project = d.project; PendingTemplate.template = template!!.id }
                            onDone(d.project)
                        } catch (e: Exception) { error = e.message }
                        busy = false
                    }
                },
                enabled = name.isNotBlank() && (limit ?: 0.0) > 0 && blanks.isEmpty() && !busy, shape = MaterialTheme.shapes.large, modifier = Modifier.fillMaxWidth().heightIn(min = 52.dp),
            ) { Text(if (project == null) "Make project" else "Save") }
            Gap(24.dp)
        }
    }
}

/** One project: how its day is going, its board, what its work reported, and its controls. */
@OptIn(ExperimentalMaterial3Api::class, androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
@Composable
fun ProjectScreen(
    repo: Repo, id: String, onBack: () -> Unit, onEdit: (ProjectDto) -> Unit, onWatch: (String) -> Unit,
    onOpenCard: (CardDto) -> Unit, onNewCard: () -> Unit, modifier: Modifier = Modifier,
) {
    val page = rememberPolled(6000, "project-$id") { repo.api.getJson<ProjectPageDto>("/api/projects/" + java.net.URLEncoder.encode(id, "UTF-8")) }
    var view by remember { mutableIntStateOf(0) }
    var error by remember { mutableStateOf<String?>(null) }
    var confirmDelete by remember { mutableStateOf(false) }
    var staff by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    staff?.let { StaffScreen(repo, id, it, onBack = { staff = null; page.refresh() }, onWatch = onWatch); return }
    val p = page.value?.project
    fun act(body: JsonObject, then: () -> Unit = {}) = scope.launch {
        try { repo.api.postJson("/api/projects", body); error = null; page.refresh(); then() } catch (e: Exception) { error = e.message }
    }
    fun status(s: String) = act(buildJsonObject { put("action", "update"); put("id", id); put("status", s) })
    val ctx = androidx.compose.ui.platform.LocalContext.current
    // Export writes its brief, settings, staff, notes and journal to a file you choose, to move or share it.
    val exporter = androidx.activity.compose.rememberLauncherForActivityResult(androidx.activity.result.contract.ActivityResultContracts.CreateDocument("application/json")) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        scope.launch {
            try {
                val bytes = repo.api.getBytes("/api/projects/" + java.net.URLEncoder.encode(id, "UTF-8") + "/export")
                kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { ctx.contentResolver.openOutputStream(uri)?.use { it.write(bytes) } }
                error = null
                android.widget.Toast.makeText(ctx, "Exported. It leaves out the board and the project’s files.", android.widget.Toast.LENGTH_LONG).show()
            } catch (e: Exception) { error = e.message }
        }
    }
    // While the keyboard is up in the chat, the project's head and tabs fold away, so the messages and what you type
    // keep the screen: on a short phone the head alone took half of what the keyboard left.
    val typing = view == 0 && androidx.compose.foundation.layout.WindowInsets.isImeVisible
    Column(modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text(p?.name ?: "Project", style = MaterialTheme.typography.titleLarge, maxLines = 1, overflow = TextOverflow.Ellipsis) },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Ti.Back, "Back") } },
            actions = {
                if (p != null) {
                    TextButton(onClick = { exporter.launch("talaria-project-" + p.name.lowercase().map { if (it.isLetterOrDigit()) it else '-' }.joinToString("") + ".json") }) { Text("Export") }
                    TextButton(onClick = { onEdit(p) }) { Text("Edit") }
                }
            },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
        )
        if (p == null) {
            if (page.loading) app.talaria.ui.components.SkeletonCard(lines = 3, modifier = Modifier.padding(16.dp))
            page.error?.let { ErrorNote(it, Modifier.padding(16.dp)) }
            return@Column
        }
        if (!typing) Column(Modifier.padding(horizontal = 16.dp)) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Pill(statusNames[p.status] ?: p.status, if (p.status == "active") Tone.Ok else Tone.Neutral)
                Text("${dollars(p.spent_today)} of ${dollars(p.spend_per_day)} today · ${dollars(p.spent_month)} this month · ${p.running_now} of ${p.running} running", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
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
        if (!typing) androidx.compose.material3.PrimaryScrollableTabRow(selectedTabIndex = view, containerColor = MaterialTheme.colorScheme.background, contentColor = MaterialTheme.colorScheme.onSurface, edgePadding = 8.dp, modifier = Modifier.padding(top = 8.dp)) {
            listOf("Chat", "Today", "Board", "Team", "Journal", "Brief").forEachIndexed { i, t -> Tab(selected = view == i, onClick = { view = i }, text = { Text(t, style = MaterialTheme.typography.labelLarge) }) }
        }
        when (view) {
            0 -> ChatTab(repo, id, typing)
            1 -> page.value?.let { TodayTab(repo, it, onChanged = { page.refresh() }, onWatch = onWatch, onOpenStaff = { a -> staff = a }) }
            2 -> BoardTab(repo, onWatch = onWatch, onOpenCard = onOpenCard, onNewCard = onNewCard, project = id)
            3 -> page.value?.let { TeamTab(repo, it, onChanged = { page.refresh() }) }
            4 -> LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(16.dp)) {
                val journal = page.value?.journal.orEmpty()
                if (journal.isNotEmpty()) {
                    var lastDay = ""
                    journal.forEach { e ->
                        if (e.day != lastDay) { lastDay = e.day; item { Text(e.day, style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(top = 8.dp, bottom = 6.dp)) } }
                        item {
                            Panel(Modifier.fillMaxWidth()) {
                                Column(Modifier.padding(14.dp)) {
                                    Text(e.at.drop(11).take(5) + " · " + e.who.ifEmpty { "you" } + " · " + (entryKinds[e.kind] ?: e.kind), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                                    Gap(4.dp)
                                    Text(e.text.take(900), style = MaterialTheme.typography.bodyMedium)
                                }
                            }
                            Gap(8.dp)
                        }
                    }
                    item { Text("What its cards reported", style = MaterialTheme.typography.labelLarge, modifier = Modifier.padding(top = 12.dp, bottom = 6.dp)) }
                }
                val feed = page.value?.feed.orEmpty()
                if (feed.isEmpty()) item { Text("Nothing yet. Plans, what each card came to, reports and your instructions are kept here, day by day, for 90 days.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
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
                Gap(16.dp)
                page.value?.let { pg ->
                    NotesPanel("Project notes", "What the whole team is given at the start of every session. They add to it as they work; you can change it.", pg.notes, pg.max_notes, false) {
                        act(buildJsonObject { put("action", "set_notes"); put("id", id); put("text", it) })
                    }
                }
                Gap(16.dp)
                val ctx = androidx.compose.ui.platform.LocalContext.current
                var onWidget by remember { mutableStateOf(repo.store.widgetProject == id) }
                Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.fillMaxWidth()) {
                    Column(Modifier.weight(1f)) {
                        Text("Show on the board widget", style = MaterialTheme.typography.bodyMedium)
                        Text("The home-screen board widget counts this project’s cards instead of the main board’s.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    androidx.compose.material3.Switch(onWidget, { on ->
                        onWidget = on
                        repo.store.widgetProject = if (on) id else ""
                        repo.store.widgetProjectName = if (on) p.name else ""
                        scope.launch { app.talaria.widget.BoardWidget.refresh(ctx) }
                    })
                }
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

private fun staffCost(pg: ProjectPageDto, profiles: List<String>): Pair<Double, Boolean> {
    var total = 0.0
    var known = true
    for (prof in profiles) {
        val m = if (prof.isEmpty()) (pg.models.firstOrNull { !it.no_tools } ?: pg.models.firstOrNull()) else pg.models.firstOrNull { it.name == prof }
        if (m == null || !m.priced) { known = false; continue }
        total += m.session * pg.sessions_per_day
    }
    return total to known
}

private fun costLine(c: Pair<Double, Boolean>, limit: Double) =
    (if (c.second) "About ${dollars(c.first)} a day if each works a few sessions." else "A model it uses has no price, so the cost cannot be estimated.") +
        " Its limit stays ${dollars(limit)} a day."

/** A project's staff: who works on it, a proposal to tick and change before anyone is hired, pause and let go. */
@OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
@Composable
private fun TeamTab(repo: Repo, pg: ProjectPageDto, onChanged: () -> Unit) {
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    var proposal by remember { mutableStateOf<List<HireDto>?>(null) }
    var ticked by remember { mutableStateOf(setOf<Int>()) }
    var editing by remember { mutableStateOf<StaffDto?>(null) }
    var letGo by remember { mutableStateOf<StaffDto?>(null) }
    val id = pg.project.id
    suspend fun post(body: JsonObject): String = repo.api.postJson("/api/projects", body)
    fun act(body: JsonObject, then: () -> Unit = {}) = scope.launch {
        busy = true
        try { post(body); error = null; onChanged(); then() } catch (e: Exception) { error = e.message }
        busy = false
    }
    val room = pg.max_team - pg.team.size
    fun fromTemplate(t: String) = scope.launch {
        busy = true; error = null
        try {
            val d = app.talaria.data.AppJson.decodeFromString(ProposalDto.serializer(), post(buildJsonObject { put("action", "propose_staff"); put("id", id); put("template", t) }))
            proposal = d.proposal; ticked = d.proposal.indices.toSet()
        } catch (e: Exception) { error = e.message }
        busy = false
    }
    LaunchedEffect(id) {
        if (PendingTemplate.project == id) { val t = PendingTemplate.template; PendingTemplate.project = ""; fromTemplate(t) }
    }
    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(16.dp)) {
        item {
            Text(
                if (pg.team.isEmpty()) "Nobody works here yet. Staff are agents kept to this project: each has a role and a model, and does the cards it is given. You see the roster before anyone is hired."
                else "${pg.team.size} of ${pg.max_team} staff. " + costLine(pg.team_cost to pg.team_cost_known, pg.project.spend_per_day),
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            Gap(10.dp)
        }
        items(pg.team, key = { it.id }) { a ->
            Panel(Modifier.fillMaxWidth()) {
                Column(Modifier.padding(14.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        app.talaria.ui.components.AgentAvatar(a.id, a.name, 40.dp)
                        Column(Modifier.weight(1f)) {
                            Text("${a.name} · ${a.role}", style = MaterialTheme.typography.titleSmall)
                            Text(
                                (a.profile.ifEmpty { "the chat’s model" }) + " · " + (if (a.read_only) "looks only" else "can act, asking as usual") +
                                    (if (a.scopes.isNotEmpty()) " · " + a.scopes.joinToString(", ") else ""),
                                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                        if (a.paused) Pill("Paused")
                        if (pg.project.lead == a.id) Pill("Lead", Tone.Brass)
                    }
                    Gap(8.dp)
                    androidx.compose.foundation.layout.FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        SecondaryButton(onClick = { editing = a }, shape = MaterialTheme.shapes.medium) { Text("Edit") }
                        SecondaryButton(onClick = { act(buildJsonObject { put("action", "pause_staff"); put("id", id); put("agent", a.id); put("paused", !a.paused) }) }, enabled = !busy, shape = MaterialTheme.shapes.medium) { Text(if (a.paused) "Resume" else "Pause") }
                        SecondaryButton(onClick = { letGo = a }, enabled = !busy, shape = MaterialTheme.shapes.medium) { Text("Let go") }
                        val leads = pg.project.lead == a.id
                        SecondaryButton(onClick = { act(buildJsonObject { put("action", "set_lead"); put("id", id); put("agent", if (leads) "" else a.id) }) }, enabled = !busy, shape = MaterialTheme.shapes.medium) { Text(if (leads) "No lead" else "Make lead") }
                    }
                }
            }
            Gap(8.dp)
        }
        val prop = proposal
        if (prop == null) {
            if (room > 0 && pg.can_propose) item {
                Button(
                    onClick = {
                        busy = true; error = null
                        scope.launch {
                            try {
                                val d = app.talaria.data.AppJson.decodeFromString(ProposalDto.serializer(), post(buildJsonObject { put("action", "propose_staff"); put("id", id) }))
                                proposal = d.proposal; ticked = d.proposal.indices.toSet()
                            } catch (e: Exception) { error = e.message }
                            busy = false
                        }
                    },
                    enabled = !busy, shape = MaterialTheme.shapes.large, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                ) { Text(if (busy) "Thinking about who it needs…" else if (pg.team.isEmpty()) "Employ the staff this needs" else "Propose more staff") }
            }
            if (room > 0 && pg.templates.isNotEmpty()) item {
                Text("Or start from a template’s staff:", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 10.dp, bottom = 4.dp))
                androidx.compose.foundation.layout.FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    pg.templates.forEach { t -> SecondaryButton(onClick = { fromTemplate(t.id) }, enabled = !busy, shape = MaterialTheme.shapes.medium) { Text(t.name) } }
                }
            }
        } else {
            item {
                SectionTitle("Proposed staff") { Pill("nobody hired yet") }
                Text("Untick anyone it does not need, and pick each one’s model.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Gap(8.dp)
            }
            items(prop.size) { i ->
                val x = prop[i]
                Panel(Modifier.fillMaxWidth()) {
                    Column(Modifier.padding(14.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            androidx.compose.material3.Checkbox(checked = i in ticked, onCheckedChange = { ticked = if (it) ticked + i else ticked - i })
                            Column(Modifier.weight(1f)) {
                                Text("${x.name} · ${x.role}", style = MaterialTheme.typography.titleSmall)
                                Text(if (x.read_only) "looks only" else "can act, asking as usual", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                            }
                        }
                        Text(x.instructions, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(start = 12.dp, top = 4.dp))
                        if (pg.models.size > 1) {
                            Gap(6.dp)
                            androidx.compose.foundation.layout.FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                pg.models.forEach { m ->
                                    FilterChip(selected = x.profile == m.name, onClick = { proposal = prop.toMutableList().also { it[i] = x.copy(profile = m.name) } }, label = { Text(if (m.no_tools) "${m.name} · no tools" else m.name) })
                                }
                            }
                        }
                    }
                }
                Gap(8.dp)
            }
            item {
                val chosen = prop.filterIndexed { i, _ -> i in ticked }
                Text(costLine(staffCost(pg, chosen.map { it.profile }), pg.project.spend_per_day), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Gap(8.dp)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(
                        onClick = {
                            act(buildJsonObject {
                                put("action", "hire"); put("id", id)
                                put("staff", app.talaria.data.AppJson.encodeToJsonElement(kotlinx.serialization.builtins.ListSerializer(HireDto.serializer()), chosen))
                            }) { proposal = null }
                        },
                        enabled = chosen.isNotEmpty() && !busy, shape = MaterialTheme.shapes.medium,
                    ) { Text(if (chosen.isEmpty()) "Tick someone" else "Hire ${chosen.size}") }
                    SecondaryButton(onClick = { proposal = null }, shape = MaterialTheme.shapes.medium) { Text("Discard") }
                }
            }
        }
        error?.let { item { Gap(8.dp); ErrorNote(it) } }
        item { Gap(24.dp) }
    }
    editing?.let { a ->
        var role by remember(a.id) { mutableStateOf(a.role) }
        var name by remember(a.id) { mutableStateOf(a.name) }
        var how by remember(a.id) { mutableStateOf(a.instructions) }
        AlertDialog(
            onDismissRequest = { editing = null },
            title = { Text("Edit ${a.name}") },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    OutlinedTextField(role, { role = it.take(40) }, label = { Text("Role") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                    Gap(8.dp)
                    OutlinedTextField(name, { name = it.take(30) }, label = { Text("Name") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                    Gap(8.dp)
                    OutlinedTextField(how, { how = it.take(1500) }, label = { Text("What they do") }, minLines = 4, modifier = Modifier.fillMaxWidth())
                }
            },
            confirmButton = {
                TextButton(onClick = {
                    editing = null
                    act(buildJsonObject {
                        put("action", "update_staff"); put("id", id); put("agent", a.id)
                        put("member", buildJsonObject {
                            put("role", role); put("name", name); put("instructions", how); put("profile", a.profile); put("read_only", a.read_only)
                            put("scopes", kotlinx.serialization.json.JsonArray(a.scopes.map { kotlinx.serialization.json.JsonPrimitive(it) }))
                            a.hours?.let { h -> put("hours", buildJsonObject { put("start", h.start); put("end", h.end); put("weekends", h.weekends) }) } // kept as set on the web
                        })
                    })
                }) { Text("Save") }
            },
            dismissButton = { TextButton(onClick = { editing = null }) { Text("Cancel") } },
        )
    }
    letGo?.let { a ->
        AlertDialog(
            onDismissRequest = { letGo = null },
            title = { Text("Let ${a.name} go?") },
            text = { Text("${a.name} leaves the project. Cards given to them stay on the board for someone else.") },
            confirmButton = { TextButton(onClick = { letGo = null; act(buildJsonObject { put("action", "let_go"); put("id", id); put("agent", a.id) }) }) { Text("Let go") } },
            dismissButton = { TextButton(onClick = { letGo = null }) { Text("Keep") } },
        )
    }
}

private val planStates = mapOf("drafting" to "Planning its day…", "waiting" to "Plan waiting for you", "approved" to "Plan approved", "declined" to "Plan declined", "idle" to "Nothing planned today")
/**
 * A project's chat: its staff's plans, results and reports as they happen, with what you write to one of them or to
 * everyone and their answers. Each one written to answers in a short session of its own as soon as the project has
 * room; answering never starts work, so anything asked for goes into their next plan, for you to approve.
 */
@OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
@Composable
private fun ChatTab(repo: Repo, id: String, typing: Boolean) {
    val path = "/api/projects/" + java.net.URLEncoder.encode(id, "UTF-8") + "/chat"
    val chat = rememberPolled(4000, "chat-$id") { repo.api.getJson<ProjectChatDto>(path) }
    var work by remember { mutableStateOf(true) }
    var to by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val list = androidx.compose.foundation.lazy.rememberLazyListState()
    val c = chat.value
    val shown = c?.entries.orEmpty().filter { work || it.kind == "chat" || it.kind == "answer" }
    LaunchedEffect(shown.lastOrNull()?.id, typing) { // the newest at the foot, kept in sight when the keyboard opens, as in any chat: day headings and an error line are items too
        if (shown.isNotEmpty()) list.scrollToItem(shown.size + shown.map { it.day }.distinct().size - 1 + (if (chat.error != null) 1 else 0))
    }
    Column(Modifier.fillMaxSize()) {
        if (!typing) Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
            Text("With the team, and what they are doing", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
            FilterChip(selected = work, onClick = { work = !work }, label = { Text("Work updates") })
        }
        LazyColumn(Modifier.weight(1f).fillMaxWidth(), state = list, contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            if (c == null && chat.loading) item { app.talaria.ui.components.SkeletonCard(lines = 3) }
            chat.error?.let { item { ErrorNote(it) } }
            if (c != null && shown.isEmpty()) item {
                Text(if (work) "Nothing yet. Write to one of the staff or to everyone. Their plans, results and reports show here as they happen." else "No messages yet.",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            var lastDay = ""
            shown.forEach { e ->
                if (e.day != lastDay) {
                    lastDay = e.day
                    item(key = "day-" + e.day) { Text(e.day, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.fillMaxWidth().padding(top = 4.dp), textAlign = androidx.compose.ui.text.style.TextAlign.Center) }
                }
                item(key = e.id) { ChatLine(e) }
            }
        }
        if (c != null) {
            val queued = c.pending.filter { it.state != "answering" }.map { it.name }
            val answering = c.pending.filter { it.state == "answering" }.map { it.name }
            val parts = buildList {
                if (answering.isNotEmpty()) add(names(answering) + (if (answering.size > 1) " are" else " is") + " answering…")
                if (queued.isNotEmpty()) add(if (c.status == "active") names(queued) + " will answer when there is room." else names(queued) + " will answer once the project is active again (it is ${c.status}).")
            }
            if (parts.isNotEmpty()) Text(parts.joinToString(" "), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
            error?.let { ErrorNote(it, Modifier.padding(horizontal = 16.dp)) }
            val live = c.staff.filter { !it.paused }
            if (c.staff.isEmpty()) Text("Hire staff to chat with them: their updates show here as they work.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(16.dp))
            else Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                androidx.compose.foundation.layout.FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    FilterChip(selected = to == "", onClick = { to = "" }, label = { Text("Everyone") })
                    live.forEach { a -> FilterChip(selected = to == a.id, onClick = { to = a.id }, label = { Text(a.name) }) }
                }
                SendBox(if (to == "") "Write to everyone…" else "Write to " + (live.firstOrNull { it.id == to }?.name ?: "them") + "…", !busy) { text, clear ->
                    busy = true
                    scope.launch {
                        try {
                            repo.api.postJson("/api/projects", buildJsonObject { put("action", "chat"); put("id", id); put("agent", to); put("text", text) })
                            error = null; clear(); chat.refresh()
                        } catch (e: Exception) { error = e.message }
                        busy = false
                    }
                }
            }
        }
    }
}

private fun names(l: List<String>): String = if (l.size < 2) l.joinToString("") else l.dropLast(1).joinToString(", ") + " and " + l.last()

/** One line of the chat: yours on the right, a staff member's answer on the left, their work as a quiet note. */
@Composable
private fun ChatLine(e: JournalDto) {
    val time = e.at.drop(11).take(5)
    when (e.kind) {
        "chat", "answer" -> {
            val mine = e.kind == "chat"
            Row(Modifier.fillMaxWidth(), horizontalArrangement = if (mine) Arrangement.End else Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.Bottom) {
                if (!mine) app.talaria.ui.components.AgentAvatar(e.agent.ifEmpty { e.who }, e.who, 30.dp)
                androidx.compose.material3.Surface(
                    shape = MaterialTheme.shapes.large,
                    color = if (mine) MaterialTheme.colorScheme.primaryContainer else MaterialTheme.colorScheme.surface,
                    border = androidx.compose.foundation.BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant),
                    modifier = Modifier.fillMaxWidth(0.85f).wrapContentWidth(if (mine) Alignment.End else Alignment.Start),
                ) {
                    Column(Modifier.padding(horizontal = 12.dp, vertical = 8.dp)) {
                        Text((e.who.ifEmpty { "You" }) + " · " + time, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        if (mine) Text(e.text, style = MaterialTheme.typography.bodyMedium) else Markdown(e.text.take(4000))
                    }
                }
            }
        }
        else -> Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.Top) {
            // A work update: what a staff member planned, finished or reported, as a card of its own beside its face.
            if (e.agent.isNotEmpty()) app.talaria.ui.components.AgentAvatar(e.agent, e.who, 30.dp)
            else androidx.compose.foundation.layout.Spacer(Modifier.width(30.dp))
            var open by remember(e.id) { mutableStateOf(false) }
            val long = e.text.length > 280
            androidx.compose.material3.Surface(
                onClick = { if (long) open = !open },
                shape = MaterialTheme.shapes.large,
                color = MaterialTheme.colorScheme.surfaceContainerLow,
                border = androidx.compose.foundation.BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant.copy(alpha = 0.6f)),
                modifier = Modifier.fillMaxWidth(0.92f),
            ) {
                Column(Modifier.padding(horizontal = 12.dp, vertical = 10.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Pill(entryKinds[e.kind] ?: e.kind, kindTone(e.kind))
                        Text(e.who.ifEmpty { "You" } + " · " + time, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    Gap(6.dp)
                    Markdown(if (open || !long) e.text.take(4000) else e.text.take(280).trimEnd() + "…")
                    if (long) Text(if (open) "Show less" else "Show all", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.extra.brassText, modifier = Modifier.padding(top = 4.dp))
                }
            }
        }
    }
}

private fun kindTone(kind: String) = when (kind) {
    "result", "approved" -> Tone.Ok
    "action", "question" -> Tone.Brass
    "declined" -> Tone.Bad
    "plan", "report", "handoff" -> Tone.Info
    else -> Tone.Neutral
}

private val entryKinds = mapOf("plan" to "Plan", "approved" to "Approved", "declined" to "Declined", "result" to "Card", "report" to "Report", "instruction" to "Instruction", "question" to "Question", "reply" to "Your answer", "handoff" to "Handed on", "action" to "Needs you", "chat" to "Chat", "answer" to "Answer")

/** A text box with Send: a word to a staff member, to the whole team, or an answer to a question. */
@Composable
private fun SendBox(label: String, enabled: Boolean, send: (String, () -> Unit) -> Unit) {
    var text by remember { mutableStateOf("") }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        OutlinedTextField(text, { text = it.take(2000) }, placeholder = { Text(label) }, minLines = 1, maxLines = 4, modifier = Modifier.weight(1f), shape = MaterialTheme.shapes.medium)
        SecondaryButton(onClick = { send(text.trim()) { text = "" } }, enabled = enabled && text.isNotBlank(), shape = MaterialTheme.shapes.medium) { Text("Send") }
    }
}

private val actionStates = mapOf("allowed" to "Allowed, starts soon", "running" to "Running", "done" to "Done", "failed" to "Failed", "refused" to "Not allowed", "expired" to "Not answered in a week")
private val staffStates = mapOf("working" to "Working", "waiting" to "Plan waiting", "idle" to "Idle", "off" to "Off now", "paused" to "Paused")

/** Posting to a project's page, with what is going on, for the day's panels and dialogs. */
private class DayActions(val id: String, val busy: Boolean, val post: (JsonObject, () -> Unit) -> Unit) {
    fun act(vararg pairs: Pair<String, Any?>, then: () -> Unit = {}) = post(buildJsonObject {
        put("id", id)
        for ((k, v) in pairs) when (v) {
            is String -> put(k, v); is Long -> put(k, v); is Int -> put(k, v); is Boolean -> put(k, v); null -> {}
        }
    }, then)
}

/** One staff member's day: how it is now (with Watch), its plan, the plan's cards to change, and a word to it. */
@OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
@Composable
private fun DayPanel(t: ProjectDayDto, pg: ProjectPageDto, a: DayActions, onWatch: (String) -> Unit, onOpen: (() -> Unit)?, onDecline: (ProjectDayDto) -> Unit, onChange: (ProjectDayDto, CardDto) -> Unit) {
    val plan = t.plan
    Panel(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(14.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text("${t.name} · ${t.role}", style = MaterialTheme.typography.titleSmall)
                    Text(t.hours, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                Pill(staffStates[t.status] ?: t.status, when (t.status) { "working" -> Tone.Ok; "waiting" -> Tone.Brass; else -> Tone.Neutral })
            }
            t.running?.let { c ->
                Gap(6.dp)
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text("On “${c.title}”", style = MaterialTheme.typography.bodySmall, modifier = Modifier.weight(1f), maxLines = 2, overflow = TextOverflow.Ellipsis)
                    if (c.job.isNotEmpty()) TextButton(onClick = { onWatch(c.job) }) { Text("Watch") }
                }
            }
            if (plan != null) {
                Gap(6.dp)
                Text((planStates[plan.status] ?: plan.status) + if (plan.why.isNotBlank()) ": " + plan.why else "", style = MaterialTheme.typography.bodyMedium)
            }
            if (t.proposed.isNotEmpty()) {
                Gap(6.dp)
                t.proposed.forEachIndexed { i, c ->
                    Text("${i + 1}. " + c.title + (if (c.by.isNotEmpty()) " (from ${c.by})" else "") + (if (c.body.isNotBlank()) " — " + c.body.take(160) else ""), style = MaterialTheme.typography.bodySmall)
                    androidx.compose.foundation.layout.FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                        TextButton(onClick = { a.act("action" to "plan_card_move", "card" to c.id, "dir" to "up") }, enabled = !a.busy && i > 0) { Text("Earlier") }
                        TextButton(onClick = { a.act("action" to "plan_card_move", "card" to c.id, "dir" to "down") }, enabled = !a.busy && i < t.proposed.size - 1) { Text("Later") }
                        TextButton(onClick = { onChange(t, c) }, enabled = !a.busy) { Text("Change") }
                        TextButton(onClick = { a.act("action" to "plan_card_remove", "card" to c.id) }, enabled = !a.busy) { Text("Take out") }
                    }
                }
            }
            if (t.proposed.isNotEmpty() || plan?.status == "waiting") {
                Gap(4.dp)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(onClick = { a.act("action" to "approve_plan", "agent" to t.agent, "day" to pg.day) }, enabled = !a.busy, shape = MaterialTheme.shapes.medium) {
                        Text(if (t.proposed.isEmpty()) "Approve" else "Approve ${t.proposed.size}")
                    }
                    if (plan?.status == "waiting") SecondaryButton(onClick = { onDecline(t) }, enabled = !a.busy, shape = MaterialTheme.shapes.medium) { Text("Decline") }
                }
            }
            Gap(10.dp)
            SendBox("Tell ${t.name}…", !a.busy) { text, done -> a.act("action" to "instruct", "agent" to t.agent, "text" to text, then = done) }
            if (onOpen != null) TextButton(onClick = onOpen) { Text("Open ${t.name}’s page") }
        }
    }
}

/** The dialogs a day's panels open: decline a plan, and change one of its cards. */
@Composable
private fun DayDialogs(pg: ProjectPageDto, a: DayActions, declining: ProjectDayDto?, onDeclined: () -> Unit, changing: Pair<ProjectDayDto, CardDto>?, onChanged: () -> Unit) {
    declining?.let { t ->
        var why by remember(t.agent) { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = onDeclined,
            title = { Text("Decline ${t.name}’s plan?") },
            text = {
                Column {
                    Text("Its cards are removed. Say why if you like: ${t.name} reads it before planning again.", style = MaterialTheme.typography.bodySmall)
                    Gap(8.dp)
                    OutlinedTextField(why, { why = it.take(2000) }, placeholder = { Text("Why (optional)") }, modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium)
                }
            },
            confirmButton = { TextButton(onClick = { onDeclined(); a.act("action" to "decline_plan", "agent" to t.agent, "day" to pg.day, "why" to why.trim()) }) { Text("Decline") } },
            dismissButton = { TextButton(onClick = onDeclined) { Text("Keep") } },
        )
    }
    changing?.let { (t, c) ->
        var title by remember(c.id) { mutableStateOf(c.title) }
        var body by remember(c.id) { mutableStateOf(c.body) }
        var who by remember(c.id) { mutableStateOf(c.agent) }
        var word by remember(c.id) { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = onChanged,
            title = { Text("Change a planned card") },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    OutlinedTextField(title, { title = it.take(120) }, label = { Text("Title") }, singleLine = true, modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium)
                    Gap(8.dp)
                    OutlinedTextField(body, { body = it.take(4000) }, label = { Text("What to do") }, minLines = 3, maxLines = 8, modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium)
                    Gap(8.dp)
                    Text("Who does it", style = MaterialTheme.typography.labelLarge)
                    @OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
                    androidx.compose.foundation.layout.FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        pg.team.forEach { m -> FilterChip(selected = who.equals(m.name, true), onClick = { who = m.name }, label = { Text(m.name) }) }
                    }
                    Gap(8.dp)
                    OutlinedTextField(word, { word = it.take(2000) }, label = { Text("A word to them (optional)") }, minLines = 1, maxLines = 4, modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium)
                }
            },
            confirmButton = {
                TextButton(onClick = {
                    onChanged()
                    a.act("action" to "plan_card", "card" to c.id, "title" to title, "body" to body, "who" to who) {
                        val to = pg.team.firstOrNull { it.name.equals(who, true) }
                        if (word.isNotBlank() && to != null) a.act("action" to "instruct", "agent" to to.id, "text" to "About “${title.trim()}”: ${word.trim()}")
                    }
                }, enabled = title.isNotBlank()) { Text("Save") }
            },
            dismissButton = { TextButton(onClick = onChanged) { Text("Cancel") } },
        )
    }
}

/** A project's day: each staff member's plan to approve, change or decline, their questions, and words to one or to everyone. */
@Composable
private fun TodayTab(repo: Repo, pg: ProjectPageDto, onChanged: () -> Unit, onWatch: (String) -> Unit, onOpenStaff: (String) -> Unit) {
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    var declining by remember { mutableStateOf<ProjectDayDto?>(null) }
    var changing by remember { mutableStateOf<Pair<ProjectDayDto, CardDto>?>(null) }
    var refusing by remember { mutableStateOf<ActionDto?>(null) }
    val a = DayActions(pg.project.id, busy) { body, then ->
        scope.launch {
            busy = true
            try { repo.api.postJson("/api/projects", body); error = null; onChanged(); then() } catch (e: Exception) { error = e.message }
            busy = false
        }
    }
    refusing?.let { x ->
        var why by remember(x.id) { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = { refusing = null },
            title = { Text("Don’t allow it?") },
            text = { OutlinedTextField(why, { why = it.take(2000) }, placeholder = { Text("Tell ${x.who} why (optional)") }, modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium) },
            confirmButton = { TextButton(onClick = { refusing = null; a.act("action" to "refuse_action", "action_id" to x.id, "why" to why.trim()) }) { Text("Don’t allow") } },
            dismissButton = { TextButton(onClick = { refusing = null }) { Text("Back") } },
        )
    }
    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(16.dp)) {
        error?.let { item { ErrorNote(it); Gap(8.dp) } }
        val waiting = pg.actions.filter { it.status == "pending" }
        if (waiting.isNotEmpty()) {
            item {
                Text("Needs you", style = MaterialTheme.typography.labelLarge)
                Text("Your staff wanted to do these, which need your OK. Each is kept exactly as asked: allowing it does just that.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Gap(6.dp)
            }
            items(waiting, key = { "a" + it.id }) { x ->
                Panel(Modifier.fillMaxWidth()) {
                    Column(Modifier.padding(14.dp)) {
                        val isPost = x.tool == "social_post"
                        // A post can be changed before it is allowed: it goes out exactly as it is left here.
                        val orig = remember(x.id) { if (isPost) x.post else "" }
                        var post by remember(x.id) { mutableStateOf(orig) }
                        Text("${x.who} · ${if (isPost) "a post" else x.tool}", style = MaterialTheme.typography.titleSmall)
                        Text(app.talaria.ui.ago(x.at), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        if (x.flagged) { Gap(4.dp); Text("Asked after reading outside content: check it was not steered.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.extra.bad) }
                        Gap(6.dp)
                        if (isPost) {
                            Text(x.shown.lineSequence().first() + " You can change it first: it goes out exactly as you leave it.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                            Gap(4.dp)
                            OutlinedTextField(post, { post = it.take(5000) }, minLines = 3, maxLines = 12, modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium)
                            if (x.post_add.isNotBlank()) Text("Then, on a line of its own: " + x.post_add, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                            if (x.post_image.isNotBlank()) Text((x.shown.lineSequence().firstOrNull { it.startsWith("With the picture:") } ?: "With a picture") + " (see it on the web page)", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        } else Text(x.shown.take(1500), style = MaterialTheme.typography.bodySmall.copy(fontFamily = androidx.compose.ui.text.font.FontFamily.Monospace))
                        if (x.why.isNotBlank()) { Gap(4.dp); Text(x.why, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
                        Gap(8.dp)
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Button(onClick = {
                                if (isPost && post.trim() != orig.trim()) a.act("action" to "allow_action", "action_id" to x.id, "text" to post)
                                else a.act("action" to "allow_action", "action_id" to x.id)
                            }, enabled = !busy && (!isPost || post.isNotBlank()), shape = MaterialTheme.shapes.medium) { Text(if (isPost) "Allow and post" else "Allow") }
                            SecondaryButton(onClick = { refusing = x }, enabled = !busy, shape = MaterialTheme.shapes.medium) { Text("Don’t allow") }
                        }
                    }
                }
                Gap(8.dp)
            }
        }
        val moving = pg.actions.filter { it.status != "pending" }.take(6)
        if (moving.isNotEmpty()) item {
            moving.forEach { x ->
                Text("${x.who} · ${actionStates[x.status] ?: x.status} · ${x.tool}: ${x.shown.take(120)}", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Gap(10.dp)
        }
        if (pg.today.isEmpty()) item {
            Text("Nobody works here yet. Once you have staff, each plans at the start of its hours (${pg.project.hours.start}–${pg.project.hours.end}), works its cards and reports at the end.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (pg.questions.isNotEmpty()) {
            item { Text("Questions for you", style = MaterialTheme.typography.labelLarge); Gap(6.dp) }
            items(pg.questions, key = { "q" + it.id }) { q ->
                Panel(Modifier.fillMaxWidth()) {
                    Column(Modifier.padding(14.dp)) {
                        Text(q.who + ": " + q.text, style = MaterialTheme.typography.bodyMedium)
                        Gap(8.dp)
                        SendBox("Your answer to ${q.who}…", !busy) { text, done -> a.act("action" to "reply", "question" to q.id, "text" to text, then = done) }
                    }
                }
                Gap(8.dp)
            }
        }
        items(pg.today, key = { it.agent }) { t ->
            DayPanel(t, pg, a, onWatch, onOpen = { onOpenStaff(t.agent) }, onDecline = { declining = it }, onChange = { tt, c -> changing = tt to c })
            Gap(8.dp)
        }
        if (pg.today.isNotEmpty()) item {
            Text("The whole team", style = MaterialTheme.typography.labelLarge)
            Gap(6.dp)
            SendBox("Tell everyone… (read at their next session)", !busy) { text, done -> a.act("action" to "instruct", "text" to text, then = done) }
        }
    }
    DayDialogs(pg, a, declining, { declining = null }, changing, { changing = null })
}

/** Notes you can change: the project's, or one staff member's own. */
@Composable
private fun NotesPanel(title: String, about: String, text: String, max: Int, busy: Boolean, onSave: (String) -> Unit) {
    var draft by remember(text) { mutableStateOf(text) }
    Text(title, style = MaterialTheme.typography.labelLarge)
    Text(about, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    Gap(6.dp)
    OutlinedTextField(draft, { draft = it.take(max) }, placeholder = { Text("Nothing yet.") }, minLines = 3, maxLines = 12, modifier = Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.medium)
    Gap(6.dp)
    SecondaryButton(onClick = { onSave(draft) }, enabled = !busy && draft != text, shape = MaterialTheme.shapes.medium) { Text("Save") }
}

/** One staff member's page: its day, what it wants to do next, what waits for its next plan, its notes, what you told it and its journal. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun StaffScreen(repo: Repo, project: String, agent: String, onBack: () -> Unit, onWatch: (String) -> Unit) {
    val page = rememberPolled(6000, "staff-$project-$agent") {
        repo.api.getJson<ProjectPageDto>("/api/projects/" + java.net.URLEncoder.encode(project, "UTF-8") + "?days=14&agent=" + java.net.URLEncoder.encode(agent, "UTF-8"))
    }
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    var declining by remember { mutableStateOf<ProjectDayDto?>(null) }
    var changing by remember { mutableStateOf<Pair<ProjectDayDto, CardDto>?>(null) }
    val a = DayActions(project, busy) { body, then ->
        scope.launch {
            busy = true
            try { repo.api.postJson("/api/projects", body); error = null; page.refresh(); then() } catch (e: Exception) { error = e.message }
            busy = false
        }
    }
    androidx.activity.compose.BackHandler(onBack = onBack)
    val pg = page.value
    val t = pg?.today?.firstOrNull { it.agent == agent }
    Column(Modifier.fillMaxSize()) {
        TopAppBar(
            title = { Text(t?.name ?: "Staff", style = MaterialTheme.typography.titleLarge, maxLines = 1, overflow = TextOverflow.Ellipsis) },
            navigationIcon = { IconButton(onClick = onBack) { Icon(Ti.Back, "Back") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
        )
        if (pg == null || t == null) {
            if (page.loading) app.talaria.ui.components.SkeletonCard(lines = 3, modifier = Modifier.padding(16.dp))
            else Text("They are not on this project’s staff.", modifier = Modifier.padding(16.dp))
            return@Column
        }
        LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(16.dp)) {
            error?.let { item { ErrorNote(it); Gap(8.dp) } }
            item { DayPanel(t, pg, a, onWatch, onOpen = null, onDecline = { declining = it }, onChange = { tt, c -> changing = tt to c }); Gap(16.dp) }
            item {
                Text("Wants to do next", style = MaterialTheme.typography.labelLarge)
                if (t.next.isEmpty()) Text("Its next report says.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                t.next.forEach { x ->
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(x, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                        TextButton(onClick = { a.act("action" to "wish", "agent" to agent, "text" to x) }, enabled = !busy && t.wishes.none { it.text == x }) { Text("Add to next plan") }
                    }
                }
                Gap(16.dp)
                Text("For its next plan", style = MaterialTheme.typography.labelLarge)
                Text("Given to it when it next plans its day; each becomes a card, or it says why not.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                t.wishes.forEach { w ->
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(w.text, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                        TextButton(onClick = { a.act("action" to "drop_wish", "agent" to agent, "wish" to w.id) }, enabled = !busy) { Text("Remove") }
                    }
                }
                Gap(6.dp)
                SendBox("Something to put in its next plan…", !busy) { text, done -> a.act("action" to "wish", "agent" to agent, "text" to text, then = done) }
                Gap(16.dp)
                NotesPanel("Its working notes", "Given to it at the start of every session; it adds to them as it works.", pg.own_notes, pg.max_own_notes, busy) { a.act("action" to "set_notes", "agent" to agent, "text" to it) }
                Gap(16.dp)
                Text("What you told it", style = MaterialTheme.typography.labelLarge)
                if (pg.told.isEmpty()) Text("Nothing yet.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                pg.told.forEach { m ->
                    Gap(4.dp)
                    Text(app.talaria.ui.ago(m.at) + (if (m.team) " · to everyone" else "") + if (m.read) " · read" else " · not read yet", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    Text(m.text, style = MaterialTheme.typography.bodyMedium)
                }
                Gap(16.dp)
                Text("Journal", style = MaterialTheme.typography.labelLarge)
                if (pg.journal.isEmpty()) Text("Nothing in the last 14 days.", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            items(pg.journal, key = { "j" + it.id }) { e ->
                Gap(6.dp)
                Text(e.day + " " + e.at.drop(11).take(5) + " · " + e.who.ifEmpty { "you" } + " · " + (entryKinds[e.kind] ?: e.kind), style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Text(e.text.take(900), style = MaterialTheme.typography.bodyMedium)
            }
        }
    }
    DayDialogs(pg ?: ProjectPageDto(), a, declining, { declining = null }, changing, { changing = null })
}

/** The Projects tab of the bottom bar: the list, one project's page, its forms, a card of its board and a run. */
@OptIn(androidx.compose.material3.ExperimentalMaterial3Api::class)
@Composable
fun ProjectsHost(repo: Repo, modifier: Modifier) {
    var run by remember { mutableStateOf<String?>(null) }
    var card by remember { mutableStateOf<app.talaria.data.CardDto?>(null) }
    var newCard by remember { mutableStateOf(false) }
    var project by androidx.compose.runtime.saveable.rememberSaveable { mutableStateOf<String?>(null) }
    var projectForm by remember { mutableStateOf<app.talaria.data.ProjectDto?>(null) }
    var newProject by remember { mutableStateOf(false) }
    androidx.activity.compose.BackHandler(enabled = run != null) { run = null }
    androidx.activity.compose.BackHandler(enabled = run == null && (card != null || newCard)) { card = null; newCard = false }
    androidx.activity.compose.BackHandler(enabled = run == null && card == null && !newCard && (projectForm != null || newProject)) { projectForm = null; newProject = false }
    androidx.activity.compose.BackHandler(enabled = run == null && card == null && !newCard && projectForm == null && !newProject && project != null) { project = null }
    when {
        run != null -> RunDetailScreen(repo, run!!, onBack = { run = null }, modifier = modifier)
        card != null || newCard -> CardFormScreen(repo, card, onDone = { card = null; newCard = false }, onWatch = { run = it }, modifier = modifier, project = project.orEmpty())
        projectForm != null || newProject -> ProjectFormScreen(repo, projectForm, onDone = { made -> if (newProject && made != null) project = made; projectForm = null; newProject = false }, modifier = modifier)
        project != null -> ProjectScreen(repo, project!!, onBack = { project = null }, onEdit = { projectForm = it }, onWatch = { run = it },
            onOpenCard = { card = it }, onNewCard = { newCard = true }, modifier = modifier)
        else -> Column(modifier.fillMaxSize()) {
            androidx.compose.material3.TopAppBar(
                title = { Text("Projects", style = MaterialTheme.typography.headlineSmall) },
                colors = androidx.compose.material3.TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
            )
            ProjectsTab(repo, onOpen = { project = it }, onNew = { newProject = true })
        }
    }
}
