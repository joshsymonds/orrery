package io.github.joshsymonds.vada.ui

import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Density
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.joshsymonds.vada.api.ListChange
import io.github.joshsymonds.vada.api.LocalLiveStreams
import io.github.joshsymonds.vada.api.VadaClient
import io.github.joshsymonds.vada.api.Pane
import io.github.joshsymonds.vada.ui.theme.VadaTokens as T
import io.github.joshsymonds.vada.ui.theme.animationsOn
import io.github.joshsymonds.vada.ui.theme.pulseSpec
import io.github.joshsymonds.vada.ui.theme.tabPalette
import java.io.IOException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.flow.conflate
import kotlinx.coroutines.flow.onStart
import kotlinx.coroutines.withContext

// A full-screen work sheet owns the viewport, including its own actions and Back behavior.
internal val LocalWorkSheetOpen = compositionLocalOf<MutableState<Boolean>?> { null }

/** Only the foreground screen subscribes to the transcript. Reuse Inbox's list and its live change feed. */
@Composable
internal fun Workspace(
    book: WorkspaceBook,
    client: VadaClient,
    state: PaneListState,
    target: Destination?,
    navigate: (Destination?) -> Unit,
    accounts: () -> Unit,
    content: @Composable () -> Unit,
) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val live = LocalLiveStreams.current
    val currentNavigate by rememberUpdatedState(navigate)
    val currentTarget by rememberUpdatedState(target)
    var undoTarget by remember(book) { mutableStateOf<Destination?>(null) }
    val toast = remember(book) {
        ArchiveToastState { pane ->
            val previous = book.selected
            book.archived(pane)
            undoTarget = book.selected
            if (previous == currentTarget && previous != book.selected) currentNavigate(book.selected)
        }
    }
    LaunchedEffect(book, target) {
        book.select(target)
        if (target != undoTarget) toast.shown?.let(toast::ended)
    }
    LaunchedEffect(book, client, lifecycle, live) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (isActive) {
                val sent = book.projection()
                val request = book.request(sent)
                try {
                    val unpin = book.unpinBeforeClose(sent)
                    val reply = withContext(Dispatchers.IO) {
                        unpin?.let { client.syncTabs(it) }
                        client.syncTabs(request)
                    }
                    val previous = book.selected
                    book.receive(sent, reply)
                    // Opening a tab on desktop need not trigger a conversation event.
                    if (sent != reply.tabsList && reply.tabsList.any { it !in sent }) live?.refreshList()
                    if (previous == currentTarget && previous != book.selected) currentNavigate(book.selected)
                } catch (_: IOException) {
                    book.disconnected()
                }
                withTimeoutOrNull(2_000L) { book.edits.receive() }
            }
        }
    }
    LaunchedEffect(book, target != null, lifecycle, live) {
        if (target == null || live == null) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            if (book.rows == null) {
                withContext(Dispatchers.IO) { client.cachedInbox()?.workspaceRows() }?.let(book::refresh)
            }
            live.listChanges.conflate().onStart { emit(ListChange.Refresh) }.collect {
                readRows(client, state.held, live, onPartial = book::refreshTitles)?.let {
                    state.held = it
                    book.refresh(it)
                }
            }
        }
    }
    val density = LocalDensity.current
    val overlay = remember(target) { mutableStateOf(false) }
    val collapsed = WindowInsets.ime.getBottom(density) > 0 || overlay.value
    val active = target?.let { book.active?.takeIf { tab -> tab.target == it } ?: OpenTab(it, 0) }
    CompositionLocalProvider(
        LocalDensity provides Density(density.density, density.fontScale * book.scale),
        LocalWorkspace provides book,
        LocalArchiveToast provides toast,
        LocalWorkSheetOpen provides overlay,
        LocalOpenTab provides active,
    ) {
        UsagePanel(client, accounts, compact = true, collapsed = collapsed) { band ->
            Column(Modifier.fillMaxSize()) {
                band()
                Box(Modifier.weight(1f).fillMaxWidth()) { key(target) { content() } }
                if (!collapsed) WorkspaceBar(book, target, navigate) {
                    navigate(null)
                    state.narrow = Narrow.NONE
                    state.search = ""
                }
            }
        }
    }
}

private enum class Drawer { Tabs, Waiting }

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun WorkspaceBar(
    book: WorkspaceBook,
    active: Destination?,
    navigate: (Destination?) -> Unit,
    newTab: () -> Unit = { navigate(null) },
) {
    var drawer by remember(book) { mutableStateOf<Drawer?>(null) }
    val tabs = book.tabs
    val live = LocalLiveStreams.current
    val waiting = remember(book.rows) { book.rows?.pendingConversations().orEmpty() }
    val byTarget = remember(book.rows) { book.rows?.panes.orEmpty().associateBy { it.destination } }
    val waitingKeys = waiting.mapTo(mutableSetOf()) { it.destination }
    val go: (Destination?) -> Unit = {
        drawer = null
        navigate(it)
    }
    val pick: (OpenTab) -> Unit = { tab ->
        book.choose(tab)
        go(book.selected)
    }
    val close: (OpenTab) -> Unit = {
        val wasActive = it.id == book.selectedId
        book.close(it)
        if (wasActive) navigate(book.selected)
        if (book.tabs.isEmpty()) drawer = null
    }
    val latestPick by rememberUpdatedState(pick)
    val latestGo by rememberUpdatedState(go)
    BoxWithConstraints(Modifier.fillMaxWidth().background(T.Surface.side).testTag("workspace-bar")) {
        val wide = maxWidth >= T.Layout.breakpointPhone
        val compact = maxWidth.value / LocalDensity.current.fontScale < 320
        val swipe = if (wide) Modifier else Modifier.pointerInput(tabs, active) {
            var distance = 0f
            detectHorizontalDragGestures(
                onDragStart = { distance = 0f },
                onHorizontalDrag = { change, dx -> change.consume(); distance += dx },
                onDragEnd = {
                    val next = tabs.indexOfFirst { it.id == book.selectedId } + if (distance < 0) 1 else -1
                    if (kotlin.math.abs(distance) >= T.Size.controlTouch.toPx()) {
                        if (next == -1) latestGo(null)
                        else tabs.getOrNull(next)?.let(latestPick)
                    }
                },
            )
        }
        Row(Modifier.fillMaxWidth().then(swipe).padding(horizontal = T.Space.eight, vertical = T.Space.four),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceAround) {
            BarButton("Inbox", active == null, { go(null) }) {
                GlyphIcon(Glyph.CHAT, if (active == null) T.Role.primary else T.Ink.two, Modifier.size(T.Size.glyph))
                if (!wide && !compact) Text("Inbox", style = T.Type.small, color = T.Ink.one)
            }
            if (wide) {
                val list = rememberLazyListState()
                val index = tabs.indexOfFirst { it.id == book.selectedId }
                LaunchedEffect(index, tabs.size) {
                    if (index >= 0 && list.layoutInfo.visibleItemsInfo.none {
                        it.index == index && it.offset >= 0 && it.offset + it.size <= list.layoutInfo.viewportEndOffset
                    }) list.scrollToItem(index)
                }
                BoxWithConstraints(Modifier.weight(1f).padding(horizontal = T.Space.four)) {
                    val visible = minOf(tabs.size, (maxWidth / (T.Layout.meterCell + T.Space.twelve)).toInt()).coerceAtLeast(1)
                    val width = ((maxWidth + T.Space.eight) / visible - T.Space.eight).coerceAtMost((T.Layout.meterCell * 1.5f))
                    LazyRow(Modifier.fillMaxWidth(), state = list, horizontalArrangement = Arrangement.spacedBy(T.Space.eight)) {
                        items(tabs, key = { it.id }) { tab ->
                            val targets = tab.targets(book.rows)
                            TabLine(tab, tab.id == book.selectedId, targets.any { it in waitingKeys },
                                targets.mapNotNull(byTarget::get), pick, close, Modifier.width(width))
                        }
                    }
                }
            }
            BarButton("Waiting for you, ${waiting.size}", false, { drawer = Drawer.Waiting }) {
                if (waiting.isNotEmpty()) Pulse() else GlyphIcon(Glyph.QUESTION, T.Ink.two, Modifier.size(T.Size.glyph))
                Text(if (wide || compact) waiting.size.toString() else "Waiting ${waiting.size}", style = T.Type.small,
                    color = if (waiting.isEmpty()) T.Ink.two else T.Role.attention)
            }
            BarButton("Open tabs, ${tabs.size}", false, {
                book.edits.trySend(Unit)
                live?.refreshList()
                drawer = Drawer.Tabs
            }) {
                val tint = book.active?.color ?: T.Ink.two
                Text(tabs.size.toString(), style = T.Type.label, color = tint,
                    modifier = Modifier.border(T.Size.hairline, tint, RoundedCornerShape(40)).padding(horizontal = T.Space.eight, vertical = T.Space.four))
            }
            IconButton(Glyph.PLUS, "Open conversation from Inbox", newTab, Modifier.testTag("workspace-new"))
        }
    }
    drawer?.let { mode ->
        ModalBottomSheet(
            onDismissRequest = { drawer = null }, containerColor = T.Surface.page,
            sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        ) {
            Column(Modifier.padding(horizontal = T.Space.sixteen)) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Text(if (mode == Drawer.Waiting) "Waiting for you" else "Open tabs",
                        style = T.Type.title, color = T.Ink.one, modifier = Modifier.weight(1f))
                    IconButton(Glyph.CLOSE, "Dismiss", { drawer = null })
                }
                if (mode == Drawer.Tabs && book.syncFailed) {
                    Text("Showing saved tabs. Retrying sync…", style = T.Type.small, color = T.Role.attention,
                        modifier = Modifier.padding(bottom = T.Space.eight))
                }
                LazyColumn(Modifier.weight(1f, fill = false), verticalArrangement = Arrangement.spacedBy(T.Space.eight)) {
                    if (mode == Drawer.Waiting) {
                        if (waiting.isEmpty()) item { Text("Nothing waiting for you", style = T.Type.body, color = T.Ink.two) }
                        items(waiting, key = { it.destination.key }) { pane ->
                            QuestionLine(pane, tabs.find { it.target == pane.destination }?.color, go)
                        }
                    } else {
                        items(tabs, key = { it.id }) { tab ->
                            val targets = tab.targets(book.rows)
                            TabLine(tab, tab.id == book.selectedId, targets.any { it in waitingKeys },
                                targets.mapNotNull(byTarget::get), pick, close, Modifier.fillMaxWidth())
                            targets.filter { it != tab.target }.forEach { side ->
                                TextButton(onClick = {
                                    book.choose(tab, side)
                                    go(book.selected)
                                }) { Text("↳ " + (byTarget[side]?.label ?: "Other side of split")) }
                            }
                        }
                    }
                    item { TextButton(onClick = { drawer = null; newTab() }) { Text("Open from Inbox") } }
                    if (mode == Drawer.Tabs) item { TextSize(book) }
                }
            }
        }
    }
}

@Composable
private fun BarButton(description: String, current: Boolean, click: () -> Unit, body: @Composable RowScope.() -> Unit) {
    Row(Modifier.heightIn(min = T.Size.controlTouch).widthIn(min = T.Size.controlTouch).clip(RoundedCornerShape(T.Radius.two))
        .background(if (current) T.Role.primaryFill else Color.Transparent)
        .semantics { contentDescription = description; selected = current }
        .clickable(role = Role.Button, onClick = click).padding(horizontal = T.Space.eight),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.four, Alignment.CenterHorizontally),
        content = body)
}

@Composable
private fun QuestionLine(pane: Pane, color: Color?, go: (Destination?) -> Unit) {
    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(T.Radius.two)).background(T.Surface.well)
        .clickable { go(pane.destination) }.padding(T.Space.twelve)) {
        Text(pane.label.ifBlank { pane.command }, color = color ?: T.Ink.one, style = T.Type.body, fontWeight = FontWeight.Bold)
        if (pane.cwd.isNotBlank()) Text(lastPathElement(pane.cwd), style = T.Type.code, color = T.Ink.two)
        Text(if (pane.question.isNotBlank()) parseQuestion(pane.question).title else waitingLine(pane), color = T.Ink.one, style = T.Type.body,
            modifier = Modifier.padding(top = T.Space.eight))
    }
}

@Composable
private fun TabLine(tab: OpenTab, current: Boolean, waiting: Boolean, panes: List<Pane>, go: (OpenTab) -> Unit,
                    close: (OpenTab) -> Unit, modifier: Modifier) {
    val unread = panes.any { it.state.isNotEmpty() && it.changed > it.seen }
    val stopped = panes.any { it.ended || it.state in setOf("stopped", "failed", "interrupted", "idle", "done") }
    val shape = RoundedCornerShape(topStart = T.Space.sixteen, topEnd = T.Radius.two, bottomEnd = T.Radius.two, bottomStart = T.Radius.two)
    Row(modifier.clip(shape).background(if (current) tab.color.copy(alpha = .17f) else T.Surface.well)
        .then(if (current) Modifier.border(T.Size.hairline, tab.color, shape).vadaTab(tab.color) else Modifier),
        verticalAlignment = Alignment.CenterVertically) {
        Row(Modifier.weight(1f).heightIn(min = T.Size.controlTouch).semantics { selected = current }
            .clickable(role = Role.Tab) { go(tab) }.padding(start = T.Space.twelve, top = T.Space.four, bottom = T.Space.four),
            verticalAlignment = Alignment.CenterVertically) {
            if (tab.shared.accent.isNotEmpty()) {
                TabMark(tabPalette[tab.tint])
                Spacer(Modifier.width(T.Space.eight))
            }
            Column(Modifier.weight(1f).padding(end = T.Space.four)) {
                Text(tab.title, color = tab.color, style = vadaTitle, maxLines = 1, overflow = TextOverflow.Ellipsis,
                    fontWeight = if (current) FontWeight.Bold else FontWeight.Medium)
                if (tab.directory.isNotBlank()) Text(lastPathElement(tab.directory), color = T.Ink.two,
                    style = T.Type.code, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            when {
                waiting -> Pulse()
                stopped || unread -> {
                    val mark = if (stopped) RoundedCornerShape(T.Radius.one) else CircleShape
                    val status = listOfNotNull("Stopped".takeIf { stopped }, "Unread activity".takeIf { unread })
                        .joinToString(" · ")
                    Box(Modifier.size(T.Space.twelve).semantics { contentDescription = status }.then(
                        if (unread) Modifier.background(T.Role.ref, mark)
                        else Modifier.border(T.Size.hairline, T.Ink.two, mark),
                    ))
                }
            }
        }
        if (!tab.shared.pinned) IconButton(Glyph.CLOSE, "Close tab ${tab.title}", { close(tab) })
        else Text("◆", color = tab.color, modifier = Modifier.padding(T.Space.twelve).semantics { contentDescription = "Pinned" })
    }
}

@Composable
private fun Pulse() {
    val opacity = if (animationsOn()) rememberInfiniteTransition(label = "Waiting").animateFloat(
        .68f, 1f, pulseSpec(), label = "Breathe",
    ) else null
    Box(Modifier.size(T.Space.eight).graphicsLayer { alpha = opacity?.value ?: 1f }
        .background(T.Role.attention, CircleShape).semantics { contentDescription = "Waiting for you" })
}

@Composable
private fun TextSize(book: WorkspaceBook) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Text("Text size", style = T.Type.body, color = T.Ink.one, modifier = Modifier.weight(1f))
        TextButton({ book.resize(book.scale - .1f) }, enabled = book.scale > .85f) { Text("A−") }
        TextButton({ book.resize(1f) }) { Text("${(book.scale * 100 + .5f).toInt()}%") }
        TextButton({ book.resize(book.scale + .1f) }, enabled = book.scale < 1.35f) { Text("A+") }
    }
}
