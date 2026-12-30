package io.github.joshsymonds.vada.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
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
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.graphics.Color
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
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
import io.github.joshsymonds.vada.api.HostStatus
import io.github.joshsymonds.vada.api.VadaClient
import io.github.joshsymonds.vada.ui.theme.VadaTokens as T
import io.github.joshsymonds.vada.ui.theme.UsageColors
import java.io.IOException
import java.util.UUID
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** A new session id: 32 lowercase hex digits. */
private fun newSessionId(): String = UUID.randomUUID().toString().replace("-", "")

@Composable
internal fun MobileSheetTitle(
    title: String, tag: String, action: @Composable () -> Unit = {}, onClose: () -> Unit,
) {
    Row(Modifier.fillMaxWidth().padding(start = T.Space.sixteen, end = T.Space.four), verticalAlignment = Alignment.CenterVertically) {
        Text(title, Modifier.weight(1f).testTag(tag), style = T.Type.title, color = T.Ink.one)
        action()
        IconButton(Glyph.CLOSE, "Close", onClose)
    }
}

private val fieldShape = RoundedCornerShape(T.Radius.three)

@Composable
private fun FieldLabel(label: String, hint: String = "") {
    Row(Modifier.fillMaxWidth().padding(bottom = T.Space.four), verticalAlignment = Alignment.CenterVertically) {
        Text(label, Modifier.weight(1f), style = T.Type.small, fontWeight = FontWeight.Bold, color = T.Ink.one)
        if (hint.isNotEmpty()) Text(hint, style = T.Type.small, color = T.Ink.two)
    }
}

@Composable
private fun fieldColors(container: Color = T.Surface.well, line: Color = T.Line.firm) =
    OutlinedTextFieldDefaults.colors(
        focusedContainerColor = container, unfocusedContainerColor = container,
        focusedBorderColor = if (line == Color.Transparent) line else T.Role.focus, unfocusedBorderColor = line,
        focusedTextColor = T.Ink.one, unfocusedTextColor = T.Ink.one,
    )

@Composable
private fun HarnessField(choice: HarnessChoice, enabled: Boolean, onSelect: (HarnessChoice) -> Unit) {
    var expanded by remember { mutableStateOf(false) }
    FieldLabel("Harness")
    Box {
        Row(
            Modifier.fillMaxWidth().heightIn(min = T.Size.controlTouch + T.Space.eight).clip(fieldShape).background(T.Surface.well)
                .border(T.Size.hairline, T.Line.firm, fieldShape).testTag("start-harness")
                .semantics { contentDescription = "Harness: ${choice.label}" }
                .clickable(enabled = enabled) { expanded = true }.padding(horizontal = T.Space.eight),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(choice.label, Modifier.weight(1f), style = T.Type.small, color = T.Ink.one)
            GlyphIcon(Glyph.CHEVRON_DOWN, T.Ink.two)
        }
        DropdownMenu(expanded = expanded, onDismissRequest = { expanded = false }) {
            HarnessChoice.entries.forEach { option ->
                DropdownMenuItem(
                    text = { Text(option.label) },
                    onClick = { onSelect(option); expanded = false },
                    modifier = Modifier.testTag("start-harness:${option.id}"),
                )
            }
        }
    }
}

/** Rank on the selected machine only. Keep inventory order for ties and for an empty query. */
internal fun folderMatches(folders: List<String>, query: String): List<String> {
    val term = query.trim().lowercase()
    if (term.isEmpty()) return folders
    // A trailing slash asks for descendants of that directory, including with a relative path.
    val search = if (term.endsWith('/') && !term.startsWith('/')) "/$term" else term
    data class Match(val path: String, val rank: Int, val depth: Int, val length: Int)
    return folders.mapNotNull { path ->
        val lower = path.lowercase()
        if (search !in lower) return@mapNotNull null
        val name = lower.substringAfterLast('/')
        val rank = when {
            name == term || lower == term -> 0
            name.startsWith(term) -> 1
            term in name -> 2
            else -> 3
        }
        Match(path, rank, path.count { it == '/' }, name.length)
    }.sortedWith(compareBy(Match::rank, Match::depth, Match::length)).map { it.path }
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
    val search = remember { FocusRequester() }
    val show = focused && enabled
    val choices = if (folder.startsWith('/') && folder !in matches) listOf(folder) + matches else matches
    val folderHeight = T.Size.controlTouch + T.Space.sixteen
    val height = if (LocalConfiguration.current.screenHeightDp < 780) folderHeight * 2 else folderHeight * 3
    Column {
        FieldLabel("Directory", if (show) "${choices.size} " + if (choices.size == 1) "folder" else "folders" else "")
        Column(
            Modifier.fillMaxWidth().clip(fieldShape).background(T.Surface.well)
                .border(T.Size.hairline, if (show) T.Role.focus else T.Line.firm, fieldShape),
        ) {
            OutlinedTextField(
                value = folder, onValueChange = change, enabled = enabled,
                modifier = Modifier.fillMaxWidth().testTag("start-dir").focusRequester(search)
                    .semantics { contentDescription = "Directory" }.onFocusChanged { focused = it.isFocused },
                placeholder = { Text("Search folders or enter a path", style = T.Type.small, color = T.Ink.three) },
                leadingIcon = { GlyphIcon(Glyph.SEARCH, if (show) T.Role.focus else T.Ink.two) },
                trailingIcon = if (enabled && folder.isNotEmpty()) ({
                    IconButton(Glyph.CLOSE, "Clear directory", { change(""); search.requestFocus() })
                }) else null,
                textStyle = T.Type.body, colors = fieldColors(line = Color.Transparent), singleLine = true,
                keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, imeAction = ImeAction.Next),
                keyboardActions = KeyboardActions(onNext = {
                    if (matches.size == 1 && folder.isNotBlank() && !folder.startsWith('/')) choose(matches.single()) else prompt.requestFocus()
                }),
            )
            if (show && choices.isNotEmpty()) {
                // Keyed items would otherwise keep a previously visible match at the top.
                val results = remember(folders, folder) { LazyListState() }
                LazyColumn(Modifier.fillMaxWidth().heightIn(max = height).testTag("folder-options"), state = results) {
                    items(choices, key = { it }) { path ->
                        Column {
                            HorizontalDivider(color = T.Line.soft)
                            Row(
                                Modifier.fillMaxWidth().heightIn(min = folderHeight - T.Size.hairline).testTag("folder-option:$path")
                                    .clickable { choose(path) }.padding(horizontal = T.Space.twelve, vertical = T.Space.eight),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(T.Space.twelve),
                            ) {
                                GlyphIcon(Glyph.FOLDER, T.Role.focus, Modifier.size(T.Size.glyph))
                                Column(Modifier.weight(1f)) {
                                    val clean = path.trimEnd('/')
                                    Text(clean.substringAfterLast('/').ifEmpty { "/" }, style = T.Type.body,
                                        fontWeight = FontWeight.Bold, color = T.Ink.one)
                                    Text(clean.substringBeforeLast('/').ifEmpty { "/" }, style = T.Type.code, color = T.Ink.two)
                                }
                                GlyphIcon(Glyph.CHEVRON_RIGHT, T.Ink.three)
                            }
                        }
                    }
                }
            } else if (folder.isNotEmpty() && !folder.startsWith('/')) {
                Text("Select a folder or enter an absolute path.", Modifier.padding(T.Space.twelve), style = T.Type.small, color = T.Ink.two)
            }
        }
    }
}

/** Direct Control.Start. Keep the form's id through a retry so a lost response cannot duplicate a session. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PickerPanel(
    client: VadaClient,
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
    val solDaybreak = "gpt-6-sol+daybreak"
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
    // Keep an omitted host empty on the wire even when we know which folders to suggest.
    val defaultHost = status?.let { it.defaultHost.ifEmpty { it.host } }.orEmpty()
    val selected = host.ifEmpty { defaultHost }
    val available = hosts.isEmpty() || reachable.any { it.name == selected }
    val folders = reachable.firstOrNull { it.name == selected }?.folders.orEmpty()
    var retry by remember { mutableIntStateOf(0) }
    val canStart = !loading && available && text.isNotBlank() && folder.startsWith('/') && !starting

    LaunchedEffect(client.controllerKey, retry) {
        val read = try {
            withContext(Dispatchers.IO) { client.host(includeFolders = true) }
        } catch (_: IOException) { null }
        observed = now()
        status = read
        loading = false
    }

    fun start() {
        if (!canStart || starting) return
        starting = true
        failure = null
        scope.launch {
            val answer = try {
                withContext(Dispatchers.IO) { client.start(folder, text, id, host, harness.id, model.trim()) }
            } catch (e: IOException) {
                failure = failureReason(e)
                null
            }
            starting = false
            answer?.let(onStarted)
        }
    }

    ModalBottomSheet(
        onDismissRequest = { if (!starting) onClose() },
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        containerColor = T.Surface.page, shape = RoundedCornerShape(topStart = T.Space.twentyFour, topEnd = T.Space.twentyFour),
        dragHandle = { Box(Modifier.padding(top = T.Space.eight).size(T.Size.controlDesk, T.Space.four).background(T.Line.firm, fieldShape)) },
    ) {
        val tight = LocalConfiguration.current.screenHeightDp < 680 || LocalConfiguration.current.screenWidthDp < 346
        var options by remember { mutableStateOf(!tight) }
        val stacked = LocalConfiguration.current.screenWidthDp / LocalDensity.current.fontScale < 346
        MobileSheetTitle("Start a session", "picker-title") { if (!starting) onClose() }
        Column(
            modifier = Modifier.fillMaxWidth().weight(1f, fill = false).testTag("start-form")
                .verticalScroll(rememberScrollState()).padding(horizontal = T.Space.sixteen, vertical = T.Space.eight),
            verticalArrangement = Arrangement.spacedBy(if (tight) T.Space.eight else T.Space.twelve),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.eight)) {
                BlockGlyph(BlockIcon.Host, T.Ink.two)
                Text("Machine", style = T.Type.small, color = T.Ink.two)
                Box(Modifier.weight(1f), contentAlignment = Alignment.CenterEnd) {
                    Row(
                        Modifier.heightIn(min = T.Size.controlTouch).testTag("picker-host")
                            .clickable(enabled = !starting && !loading && (host.isNotEmpty() || reachable.isNotEmpty())) { hostMenu = true },
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(T.Space.eight),
                    ) {
                        if (reachable.any { it.name == selected }) Box(Modifier.size(T.Space.eight).background(UsageColors.active, fieldShape))
                        Text(host.ifEmpty {
                            when {
                                loading -> "Loading…"
                                defaultHost.isEmpty() -> "Default"
                                else -> "Default · $defaultHost"
                            }
                        }, Modifier.weight(1f, fill = false),
                            style = T.Type.small, fontWeight = FontWeight.Bold, color = T.Ink.one)
                        GlyphIcon(Glyph.CHEVRON_DOWN, T.Ink.two)
                    }
                    DropdownMenu(expanded = hostMenu, onDismissRequest = { hostMenu = false }) {
                        DropdownMenuItem(
                            text = { Text("Default · $defaultHost") },
                            onClick = {
                                if (selected != defaultHost && folder.startsWith('/')) folder = ""
                                host = ""
                                failure = null
                                hostMenu = false
                            },
                            modifier = Modifier.testTag("picker-host-default"),
                        )
                        reachable.forEach { entry ->
                            DropdownMenuItem(
                                text = { HostLabel(entry.name) },
                                onClick = {
                                    if (selected != entry.name && folder.startsWith('/') && folder !in entry.folders) folder = ""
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
            HorizontalDivider(color = T.Line.soft)
            if (!loading && (status == null || !available)) {
                if (status == null) {
                    Text("Machine list unavailable. Enter a full path.", style = T.Type.small)
                } else {
                    Text("$selected is unavailable. Retry or choose another machine.", color = T.Role.bad)
                }
                TextButton(onClick = { failure = null; loading = true; retry++ }) { Text("Retry") }
            }
            DirectoryField(folder, folders, !starting, prompt) { folder = it }
            Column {
                FieldLabel("First prompt")
                OutlinedTextField(
                    value = text, onValueChange = { text = it },
                    modifier = Modifier.fillMaxWidth().testTag("picker-text").focusRequester(prompt)
                        .semantics { contentDescription = "First prompt" },
                    placeholder = { Text("What would you like to work on?", style = T.Type.body, color = T.Ink.three) },
                    shape = fieldShape, colors = fieldColors(), textStyle = T.Type.body,
                    minLines = if (tight) 2 else 3, maxLines = 6, enabled = !starting,
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                    keyboardActions = KeyboardActions(onSend = { start() }),
                )
            }
            if (tight || !options) {
                Row(Modifier.fillMaxWidth().heightIn(min = T.Size.controlTouch).clickable { options = !options },
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.eight)) {
                    GlyphIcon(Glyph.GEAR, T.Ink.two)
                    Text(harness.label, Modifier.weight(1f), style = T.Type.small, color = T.Ink.two)
                    GlyphIcon(Glyph.CHEVRON_DOWN, T.Ink.two)
                }
            }
            if (options) {
                val modelField: @Composable () -> Unit = {
                    FieldLabel("Model", "Optional")
                    OutlinedTextField(
                        value = model, onValueChange = { model = it },
                        modifier = Modifier.fillMaxWidth().testTag("start-model").semantics { contentDescription = "Model (optional)" },
                        placeholder = { Text("Native model ID", style = T.Type.small, color = T.Ink.three) },
                        textStyle = T.Type.small, shape = fieldShape, colors = fieldColors(),
                        keyboardOptions = KeyboardOptions(autoCorrectEnabled = false),
                        singleLine = true, enabled = !starting,
                    )
                }
                val selectHarness: (HarnessChoice) -> Unit = {
                    if (it != HarnessChoice.CODEX && model.trim() == solDaybreak) model = ""
                    harness = it
                }
                if (stacked) {
                    Column { HarnessField(harness, !starting, selectHarness) }
                    Column { modelField() }
                } else {
                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(T.Space.twelve)) {
                        Column(Modifier.weight(1.12f)) { HarnessField(harness, !starting, selectHarness) }
                        Column(Modifier.weight(1f)) { modelField() }
                    }
                }
                if (harness == HarnessChoice.DEFAULT || harness == HarnessChoice.CODEX) {
                    TextButton(
                        onClick = {
                            harness = HarnessChoice.CODEX
                            model = solDaybreak
                        },
                        enabled = !starting,
                        modifier = Modifier.testTag("start-sol-daybreak"),
                    ) { Text("GPT-6 Sol + Daybreak", style = T.Type.small, color = T.Ink.one) }
                }
            }
            failure?.let { reason ->
                Text(reason, modifier = Modifier.testTag("picker-error").semantics { liveRegion = LiveRegionMode.Polite },
                    color = T.Role.bad)
            }
        }
        HorizontalDivider(color = T.Line.soft)
        Button(
            onClick = { start() }, enabled = canStart, shape = RoundedCornerShape(T.Radius.three),
            modifier = Modifier.fillMaxWidth().padding(horizontal = T.Space.sixteen, vertical = T.Space.eight)
                .heightIn(min = T.Size.controlTouch).testTag("start-submit"),
        ) {
            if (starting) Text("starting…", Modifier.testTag("start-starting")) else {
                Text("Start session", fontWeight = FontWeight.Bold)
                Spacer(Modifier.width(T.Space.eight))
                GlyphIcon(Glyph.FORWARD, androidx.compose.material3.LocalContentColor.current)
            }
        }
    }
}
