package app.talaria.ui.screens

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import app.talaria.data.AppJson
import app.talaria.data.Repo
import app.talaria.ui.components.Button
import app.talaria.ui.components.EmptyState
import app.talaria.ui.components.ErrorNote
import app.talaria.ui.components.Gap
import app.talaria.ui.components.OutlinedTextField
import app.talaria.ui.components.Panel
import app.talaria.ui.components.Pill
import app.talaria.ui.components.SecondaryButton
import app.talaria.ui.components.SkeletonCard
import app.talaria.ui.components.TextButton
import app.talaria.ui.components.Tone
import app.talaria.ui.components.faceHash
import app.talaria.ui.rememberPolled
import app.talaria.ui.theme.Ti
import app.talaria.ui.theme.extra
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/** One saved login as the server lists it: never its password. */
@Serializable
data class VaultLoginDto(val name: String = "", val kind: String = "", val username: String = "", val sites: List<String> = emptyList())

/** The part of Settings about the vault. */
@Serializable
data class VaultViewDto(val vault: List<VaultLoginDto> = emptyList(), val vault_status: String = "", val vault_none: Boolean = false)

@Serializable private data class VaultSaved(val name: String = "", val key_file: String = "")

private fun VaultLoginDto.site(): String = (sites.firstOrNull() ?: name).removePrefix("https://").removePrefix("http://").removePrefix("www.")

/**
 * The logins the agent may sign in with, as on the web: each says its site, who it signs in as and where it works,
 * with Edit and Remove; Add a login opens the form. A password is typed once and never shown again.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun VaultScreen(repo: Repo, onBack: () -> Unit, modifier: Modifier = Modifier) {
    val base by repo.base.collectAsState()
    var seed by remember { mutableStateOf(0) }
    val fetched = rememberPolled(0, "vault$base$seed") { repo.api.getJson<VaultViewDto>("/api/settings") }
    var view by remember { mutableStateOf<VaultViewDto?>(null) }
    LaunchedEffect(fetched.value) { fetched.value?.let { view = it } }
    var form by remember { mutableStateOf<VaultLoginDto?>(null) } // a login to edit, or one with no name for a new one
    var removing by remember { mutableStateOf<VaultLoginDto?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var note by remember { mutableStateOf<String?>(null) }
    var query by remember { mutableStateOf("") }
    val scope = rememberCoroutineScope()
    BackHandler { if (form != null) form = null else onBack() }

    fun send(body: kotlinx.serialization.json.JsonObject, done: (String) -> String?, after: () -> Unit = {}) {
        error = null; note = null
        scope.launch {
            try {
                val saved = AppJson.decodeFromString<VaultSaved>(repo.api.postJson("/api/settings", buildJsonObject { put("vault_credential", body) }))
                note = done(saved.key_file.ifEmpty { saved.name })
                after(); seed++
            } catch (e: Exception) { error = e.message ?: "That could not be saved." }
        }
    }

    Column(modifier.fillMaxSize().imePadding()) {
        TopAppBar(
            title = { Text("Saved logins", style = MaterialTheme.typography.titleLarge) },
            navigationIcon = { IconButton(onClick = { if (form != null) form = null else onBack() }) { Icon(Ti.Back, "Back") } },
            actions = { if (view?.let { !it.vault_none && it.vault_status.isEmpty() } == true && form == null) TextButton(onClick = { note = null; error = null; form = VaultLoginDto() }) { Text("Add") } },
            colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
        )
        val v = view
        LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 24.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            item {
                Text("Website logins the agent can sign in with. Passwords and keys are never shown again once saved: the agent types them straight into the page, only on the sites listed, and asks you each time.",
                    style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            fetched.error?.let { e -> if (v == null) item { ErrorNote(e) } }
            error?.let { e -> item { ErrorNote(e) } }
            note?.let { n -> item { Panel(Modifier.fillMaxWidth(), tint = MaterialTheme.extra.okTint, edge = MaterialTheme.extra.okLine) { Text(n, Modifier.padding(14.dp), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.extra.ok) } } }
            when {
                v == null -> if (fetched.error == null) item { SkeletonCard(lines = 3) }
                v.vault_none -> item {
                    EmptyState("No vault yet", "The vault keeps your logins encrypted on your server. Making it writes a key file, vault.key, beside your settings: keep a copy of it apart from your backups, since a backup without it cannot open the vault.") {
                        Button(onClick = { send(buildJsonObject { put("op", "init") }, { k -> if (k.isNotEmpty()) "The vault is made. Its key is in $k: keep a copy somewhere safe." else "The vault is made." }) { form = VaultLoginDto() } }) { Text("Make the vault") }
                    }
                }
                v.vault_status.isNotEmpty() -> item { ErrorNote(v.vault_status) }
                else -> {
                    form?.let { f -> item(key = "form") { LoginForm(f, onCancel = { form = null }) { body, editing ->
                        send(body, { n -> if (editing) "Saved." else "Saved as “$n”. It works at once." }) { form = null }
                    } } }
                    if (v.vault.isEmpty() && form == null) item {
                        EmptyState("No logins saved", "Add the sites you want the agent to sign in to: X, LinkedIn, your shop’s dashboard.") {
                            Button(onClick = { form = VaultLoginDto() }) { Text("Add a login") }
                        }
                    }
                    if (v.vault.size > 5) item {
                        OutlinedTextField(query, { query = it }, Modifier.fillMaxWidth(), placeholder = { Text("Find a login") }, singleLine = true)
                    }
                    val q = query.trim().lowercase()
                    val shown = v.vault.filter { q.isEmpty() || (listOf(it.name, it.username) + it.sites).joinToString(" ").lowercase().contains(q) }
                        .sortedWith(compareBy({ it.site() }, { it.name }))
                    items(shown, key = { it.name }) { login -> LoginRow(login, editing = form?.name == login.name, onEdit = { form = login }, onRemove = { removing = login }) }
                    if (shown.isEmpty() && v.vault.isNotEmpty()) item { Text("No login matches.", color = MaterialTheme.colorScheme.onSurfaceVariant) }
                }
            }
        }
    }
    removing?.let { r ->
        AlertDialog(
            onDismissRequest = { removing = null },
            title = { Text("Remove ${r.name}?") },
            text = { Text("The agent can no longer sign in with it, and its password is gone.") },
            confirmButton = { TextButton(onClick = { removing = null; send(buildJsonObject { put("op", "delete"); put("name", r.name) }, { "Login removed." }) { if (form?.name == r.name) form = null } }) { Text("Remove") } },
            dismissButton = { TextButton(onClick = { removing = null }) { Text("Keep") } },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun LoginRow(v: VaultLoginDto, editing: Boolean, onEdit: () -> Unit, onRemove: () -> Unit) {
    val site = v.site()
    val hue = ((faceHash(site) % 24) * 15).toFloat()
    Panel(Modifier.fillMaxWidth(), tint = if (editing) MaterialTheme.extra.brassSoft else MaterialTheme.colorScheme.surfaceContainerLow) {
        Column(Modifier.padding(start = 14.dp, top = 12.dp, end = 4.dp, bottom = 2.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Box(Modifier.size(40.dp).clip(RoundedCornerShape(11.dp)).background(Color.hsl(hue, .55f, .92f)), contentAlignment = Alignment.Center) {
                    Text(site.take(1).uppercase(), style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.Bold, color = Color.hsl(hue, .45f, .32f))
                }
                Column(Modifier.weight(1f)) {
                    Text(site, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text((if (v.kind == "secret") "API key or token" else v.username) + " · " + v.name, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            if (v.sites.size > 1) {
                Gap(8.dp)
                FlowRow(Modifier.padding(start = 52.dp), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) { v.sites.forEach { Pill(it, Tone.Info) } }
            }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                TextButton(onClick = onEdit) { Text("Edit") }
                TextButton(onClick = onRemove, colors = androidx.compose.material3.ButtonDefaults.textButtonColors(contentColor = MaterialTheme.colorScheme.error)) { Text("Remove") }
            }
        }
    }
}

/** The form to add a login (one with no name) or change one: a password left blank on an edit keeps the saved one. */
@Composable
private fun LoginForm(v: VaultLoginDto, onCancel: () -> Unit, onSave: (kotlinx.serialization.json.JsonObject, Boolean) -> Unit) {
    val editing = v.name.isNotEmpty()
    var key by remember(v) { mutableStateOf(editing && v.kind == "secret") }
    var sites by remember(v) { mutableStateOf(v.sites.joinToString(", ")) }
    var user by remember(v) { mutableStateOf(v.username) }
    var pass by remember(v) { mutableStateOf("") }
    var label by remember(v) { mutableStateOf("") }
    var show by remember(v) { mutableStateOf(false) }
    var problem by remember(v) { mutableStateOf<String?>(null) }
    Panel(Modifier.fillMaxWidth(), tint = MaterialTheme.extra.brassSoft, edge = MaterialTheme.extra.brassLine) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text(if (editing) "Edit ${v.name}" else "Add a login", style = MaterialTheme.typography.titleMedium)
            if (!editing) Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                listOf(false to "Website login", true to "API key or token").forEach { (k, t) ->
                    if (k == key) Button(onClick = {}, contentPadding = PaddingValues(horizontal = 14.dp, vertical = 6.dp)) { Text(t, style = MaterialTheme.typography.labelLarge) }
                    else SecondaryButton(onClick = { key = k }, contentPadding = PaddingValues(horizontal = 14.dp, vertical = 6.dp)) { Text(t, style = MaterialTheme.typography.labelLarge) }
                }
            }
            OutlinedTextField(sites, { sites = it }, Modifier.fillMaxWidth(), label = { Text("Website") }, placeholder = { Text("x.com") }, singleLine = true,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri),
                supportingText = { Text("x.com also covers its subdomains. Separate several with commas.") })
            if (!key) OutlinedTextField(user, { user = it }, Modifier.fillMaxWidth(), label = { Text("Username or email") }, singleLine = true,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Email))
            OutlinedTextField(pass, { pass = it }, Modifier.fillMaxWidth(), label = { Text(if (key) "Key or token" else "Password") },
                placeholder = { if (editing) Text("Leave blank to keep it") }, singleLine = true,
                visualTransformation = if (show) VisualTransformation.None else PasswordVisualTransformation(),
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password),
                trailingIcon = { TextButton(onClick = { show = !show }) { Text(if (show) "Hide" else "Show") } },
                supportingText = if (editing) null else ({ Text("Typed once: it is never shown again, to you or the agent.") }))
            if (!editing) OutlinedTextField(label, { label = it }, Modifier.fillMaxWidth(), label = { Text("Label (optional)") }, placeholder = { Text("made from the site and username") }, singleLine = true,
                supportingText = { Text("Two logins on one site need different labels.") })
            problem?.let { ErrorNote(it) }
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                Button(onClick = {
                    problem = when {
                        sites.isBlank() -> "Say which site it is for, such as x.com."
                        !key && user.isBlank() -> "Give the username or email it signs in with."
                        !editing && pass.isEmpty() -> if (key) "Paste the key or token." else "Give its password."
                        else -> null
                    }
                    if (problem == null) onSave(buildJsonObject {
                        put("op", if (editing) "edit" else "add")
                        put("name", if (editing) v.name else label.trim())
                        put("username", if (key) "" else user.trim())
                        put("password", pass)
                        put("sites", sites.trim())
                    }, editing)
                }) { Text(if (editing) "Save changes" else "Save login") }
                SecondaryButton(onClick = onCancel) { Text("Cancel") }
            }
        }
    }
}
