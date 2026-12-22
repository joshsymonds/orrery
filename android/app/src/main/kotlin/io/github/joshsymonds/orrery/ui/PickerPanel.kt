package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.api.HostStatus
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import java.io.IOException
import java.util.UUID
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** A new session id: 32 lowercase hex digits. */
private fun newSessionId(): String = UUID.randomUUID().toString().replace("-", "")

@Composable
private fun HarnessField(choice: HarnessChoice, enabled: Boolean, onSelect: (HarnessChoice) -> Unit) {
    var expanded by remember { mutableStateOf(false) }
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text("Harness", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
        Box {
            TextButton(
                onClick = { expanded = true },
                enabled = enabled,
                modifier = Modifier.testTag("start-harness").semantics { contentDescription = "Harness: ${choice.label}" },
            ) {
                Text(choice.label)
            }
            DropdownMenu(expanded = expanded, onDismissRequest = { expanded = false }) {
                HarnessChoice.entries.forEach { option ->
                    DropdownMenuItem(
                        text = { Text(option.label) },
                        onClick = {
                            onSelect(option)
                            expanded = false
                        },
                        modifier = Modifier.testTag("start-harness:${option.id}"),
                    )
                }
            }
        }
    }
}

/** Filter the selected node's inventory locally. An absolute path can go deeper than its heartbeat. */
internal fun folderMatches(folders: List<String>, query: String): List<String> {
    val term = query.trim()
    if (term.isEmpty()) return folders
    return folders.filter { it.contains(term, ignoreCase = true) }
        .sortedBy { !it.substringAfterLast('/').startsWith(term, ignoreCase = true) }
}

@Composable
private fun DirectoryField(
    folder: String,
    folders: List<String>,
    enabled: Boolean,
    prompt: FocusRequester,
    change: (String) -> Unit,
) {
    var focused by remember { mutableStateOf(false) }
    val matches = remember(folders, folder) { folderMatches(folders, folder) }
    fun choose(path: String) {
        change(path)
        prompt.requestFocus()
    }
    OutlinedTextField(
        value = folder, onValueChange = change, enabled = enabled,
        modifier = Modifier.fillMaxWidth().testTag("start-dir").onFocusChanged { focused = it.isFocused },
        label = { Text("Directory") },
        placeholder = { Text("Search folders or enter an absolute path") },
        singleLine = true,
        keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, imeAction = ImeAction.Next),
        keyboardActions = KeyboardActions(onNext = {
            if (matches.size == 1 && folder.isNotBlank() && !folder.startsWith('/')) choose(matches.single()) else prompt.requestFocus()
        }),
    )
    if (focused && enabled && matches.isNotEmpty()) {
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 172.dp).testTag("folder-options")) {
            items(matches, key = { it }) { path ->
                Column(Modifier.fillMaxWidth().testTag("folder-option:$path")
                    .clickable { choose(path) }.padding(vertical = OrreryTokens.Space.eight)) {
                    Text(path.substringAfterLast('/'), style = OrreryTokens.Type.label)
                    Text(path, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
                }
            }
        }
    } else if (focused && folder.isNotEmpty() && !folder.startsWith('/')) {
        Text("Enter an absolute path on this machine.", style = OrreryTokens.Type.small)
    }
}

/** Direct Control.Start. Keep the form's id through a retry so a lost response cannot duplicate a session. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PickerPanel(
    client: OrreryClient,
    onStarted: (String) -> Unit,
    onClose: () -> Unit,
    startIn: String? = null,
    startHost: String? = null,
    now: () -> Long = { System.currentTimeMillis() / 1000 },
) {
    var text by remember { mutableStateOf("") }
    var starting by remember { mutableStateOf(false) }
    var host by remember { mutableStateOf(startHost.orEmpty()) }
    var folder by remember { mutableStateOf(startIn.orEmpty()) }
    var harness by remember { mutableStateOf(HarnessChoice.DEFAULT) }
    var model by remember { mutableStateOf("") }
    var status by remember { mutableStateOf<HostStatus?>(null) }
    var observed by remember { mutableLongStateOf(0L) }
    var loading by remember { mutableStateOf(true) }
    var hostMenu by remember { mutableStateOf(false) }
    var failure by remember { mutableStateOf<String?>(null) }
    val id = remember { newSessionId() }
    val scope = rememberCoroutineScope()
    val prompt = remember { FocusRequester() }
    val hosts = status?.hosts.orEmpty()
    val reachable = hosts.filter { !presenceOf(hosts, it.name, observed).offline }
    val available = hosts.isEmpty() || reachable.any { it.name == host }
    val folders = reachable.firstOrNull { it.name == host }?.folders.orEmpty()
    val canStart = !loading && available && text.isNotBlank() && folder.startsWith('/') && !starting

    LaunchedEffect(client.controllerKey) {
        val read = try {
            withContext(Dispatchers.IO) { client.host(includeFolders = true) }
        } catch (_: IOException) { null }
        observed = now()
        status = read
        if (host.isEmpty() && read != null) {
            val live = read.hosts.filter { !presenceOf(read.hosts, it.name, observed).offline }
            host = live.firstOrNull { it.name == read.host }?.name ?: live.firstOrNull()?.name ?: read.host
        }
        loading = false
    }

    fun start() {
        if (!canStart || starting) return
        starting = true
        failure = null
        scope.launch {
            val answer = try {
                withContext(Dispatchers.IO) { client.start(folder, text, id, host, harness.id, model.trim()) }
            } catch (_: IOException) {
                failure = "The session did not start."
                null
            }
            starting = false
            answer?.let(onStarted)
        }
    }

    ModalBottomSheet(
        onDismissRequest = { if (!starting) onClose() },
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            modifier = Modifier.fillMaxWidth().testTag("start-form").verticalScroll(rememberScrollState())
                .padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            Text("Start a session", style = OrreryTokens.Type.title, modifier = Modifier.testTag("picker-title"))
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("Machine", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
                Box {
                    TextButton(
                        onClick = { hostMenu = true },
                        enabled = !starting && reachable.isNotEmpty(),
                        modifier = Modifier.testTag("picker-host"),
                    ) {
                        if (host.isNotEmpty()) HostLabel(host) else Text(if (loading) "Loading…" else "Controller")
                        GlyphIcon(Glyph.CHEVRON_DOWN, OrreryTokens.Ink.two)
                    }
                    DropdownMenu(expanded = hostMenu, onDismissRequest = { hostMenu = false }) {
                        reachable.forEach { entry ->
                            DropdownMenuItem(
                                text = { HostLabel(entry.name) },
                                onClick = {
                                    if (host != entry.name && folder.startsWith('/') && folder !in entry.folders) folder = ""
                                    host = entry.name
                                    failure = null
                                    hostMenu = false
                                },
                                modifier = Modifier.testTag("picker-host-option:${entry.name}"),
                            )
                        }
                    }
                }
            }
            if (!loading && !available) Text("Machine offline", color = OrreryTokens.Role.bad)
            if (!loading && status == null) Text("Machine list unavailable. Enter a full path.", style = OrreryTokens.Type.small)
            DirectoryField(folder, folders, !starting, prompt) { folder = it }
            OutlinedTextField(
                value = text, onValueChange = { text = it },
                modifier = Modifier.fillMaxWidth().testTag("picker-text").focusRequester(prompt),
                label = { Text("First prompt") }, minLines = 3, maxLines = 6, enabled = !starting,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                keyboardActions = KeyboardActions(onSend = { start() }),
            )
            HarnessField(harness, enabled = !starting) { harness = it }
            OutlinedTextField(
                value = model, onValueChange = { model = it },
                modifier = Modifier.fillMaxWidth().testTag("start-model"),
                label = { Text("Model (optional)") },
                placeholder = { Text("Native model ID") },
                keyboardOptions = KeyboardOptions(autoCorrectEnabled = false),
                singleLine = true, enabled = !starting,
            )
            failure?.let { reason ->
                Text(reason, modifier = Modifier.testTag("picker-error").semantics { liveRegion = LiveRegionMode.Polite },
                    color = OrreryTokens.Role.bad)
            }
            Button(onClick = { start() }, enabled = canStart, modifier = Modifier.fillMaxWidth().testTag("start-submit")) {
                if (starting) Text("starting…", Modifier.testTag("start-starting")) else Text("Start session")
            }
        }
    }
}
