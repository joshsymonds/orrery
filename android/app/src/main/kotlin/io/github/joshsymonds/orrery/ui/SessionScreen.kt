package io.github.joshsymonds.orrery.ui

import android.util.Log
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.TextButton
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyListLayoutInfo
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import io.github.joshsymonds.orrery.api.ConversationAck
import io.github.joshsymonds.orrery.api.HostEntry
import io.github.joshsymonds.orrery.api.HostStat
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.spec
import java.io.IOException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

private const val TAG = "SessionScreen"
private const val RECONNECT_DELAY_MILLIS = 1_000L
private const val CLOCK_TICK_MILLIS = 1_000L

// Following the tail is an intention. A new reply can arrive before the list has
// laid it out or scrolled to it. Match the drawn row, including after a window reset.
private fun LazyListLayoutInfo.visibleAnswer(entries: List<ConvoEntry>, keys: List<String>): String {
    val reply = entries.indexOfLast { it is ConvoEntry.Reply }
    if (reply < 0) return ""
    val row = visibleItemsInfo.firstOrNull { it.index == reply } ?: return ""
    val end = viewportEndOffset - afterContentPadding
    // Require the whole reply, or the final screenful for a reply taller than the window.
    val bottom = row.offset + row.size
    if (row.key != keys[reply] || row.size <= 0 || end <= 0 || bottom > end || bottom < minOf(row.size, end)) return ""
    val id = (entries[reply] as ConvoEntry.Reply).promptId
    if (id.isNotEmpty()) return id
    // Older servers omit reply IDs. Only a single prompt is unambiguous.
    return entries.subList(0, reply).asReversed().asSequence()
        .takeWhile { it !is ConvoEntry.Reply }.filterIsInstance<ConvoEntry.Prompt>().singleOrNull()?.promptId.orEmpty()
}

/**
 * A headless session's screen: its conversation, streamed while the screen is started. Each delta is
 * folded into what the screen holds, and a failed stream reconnects after the seq it holds, so the
 * conversation resumes where it stopped. A stream that ends without error reconnects the same way.
 *
 * The screen shows the session's head, whose machine's band draws the host it runs on. The conversation follows with each
 * unfinished main-thread block after the items (a thinking block as a line, a text block as a live reply) and each message
 * it sent that the conversation does not hold yet as a sending block, then the open request's Ask after the last item. A
 * running background task is no line of the transcript; it is a line there once an item says it finished. Above the dock
 * what runs for the session are lines: a line opens its running thing as the phone sheet, over the conversation, and is lit
 * while it is open, and "and N more running" opens the first of the rest. The host is read while the screen is started,
 * and the head folds as the pane screen's does. The dock under the conversation says the session's state from the stream,
 * with its controls and its queue; Send posts the draft as a prompt through [SessionSender]. Reading the conversation
 * marks the session seen. [reason] is the listed row's summary, which the dock shows when the session failed.
 */
@Composable
internal fun SessionScreen(
    sessionId: String,
    client: OrreryClient,
    onBack: () -> Unit = {},
    reason: String = "",
    onSwitch: (String) -> Unit = {},
    clock: () -> Long = { System.currentTimeMillis() / 1000 },
) {
    val recent = LocalRecentConversations.current
    val history = remember(client.controllerKey, recent, sessionId) {
        ConversationHistory("session:$sessionId", recent) { asked ->
            client.sessionOlder(sessionId, asked.oldest, limit = 100)
        }
    }
    // Why the session's stream last failed, or null once a delta has arrived since.
    var refreshFailure by remember(sessionId) { mutableStateOf<String?>(null) }
    var seenAtOpen by remember(sessionId) { mutableStateOf<Long?>(null) }
    // The messages the screen sent, until the conversation holds each one.
    var sentTexts by remember(sessionId) { mutableStateOf<List<SentText>>(emptyList()) }
    // The key of the running thing the phone sheet is open on. Null while it is closed.
    var sheet by remember(sessionId) { mutableStateOf<String?>(null) }
    // Whether the phone sheet is drawn: it stays drawn while a close folds it away.
    var sheetDrawn by remember(sessionId) { mutableStateOf(false) }
    // The find bar while it is open: its query, and the current match of the matches the transcript holds.
    var finding by remember(sessionId) { mutableStateOf<FindSession?>(null) }
    val searchCache = remember { MarkdownCache() }
    var servingHost by remember(sessionId) { mutableStateOf("") }
    // The hosts the status lists with their reach, as the last Host.Status read gave them.
    var hosts by remember(sessionId) { mutableStateOf<List<HostEntry>>(emptyList()) }
    // The serving host's stats as Host.Status gave them, null until it has answered; the band draws each host's from its entry.
    var hostStats by remember(sessionId) { mutableStateOf<List<HostStat>?>(null) }
    // The note a head command that did not land leaves under the title row, empty for none.
    var headNote by remember(sessionId) { mutableStateOf("") }
    var nowSeconds by remember { mutableLongStateOf(clock()) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val streams = LocalLiveStreams.current
    val scope = rememberCoroutineScope()

    LaunchedEffect(Unit) {
        while (true) {
            nowSeconds = clock()
            delay(CLOCK_TICK_MILLIS)
        }
    }

    DisposableEffect(history, lifecycle, streams) {
        var stream: Job? = null
        var headPoll: Job? = null
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_START -> {
                    stream = scope.launch {
                        while (true) {
                            try {
                                client.watchSession(sessionId, after = history.resume?.seq ?: 0L) { delta ->
                                    val next = history.accept(delta)
                                    // The position the stream now holds, which the live streams ack, named by the session.
                                    streams?.conversationRead(
                                        ConversationAck(pane = "", host = "", session = sessionId, transcript = next.transcript, seq = next.seq),
                                    )
                                    // Forget delivered messages before a transcript reset can bring their sending rows back.
                                    sentTexts = unsentTexts(sentTexts, next.conversation.items, next.queued)
                                    seenAtOpen = seenAtOpen ?: next.pane?.seen
                                    refreshFailure = null
                                }
                            } catch (e: IOException) {
                                refreshFailure = failureReason(e)
                            }
                            delay(RECONNECT_DELAY_MILLIS)
                        }
                    }
                    headPoll = scope.launch {
                        while (true) {
                            val host = fetchHost(client)
                            host?.let {
                                servingHost = it.host
                                hosts = it.hosts
                                hostStats = it.stats
                            }
                            delay(TICK_MILLIS)
                        }
                    }
                }
                Lifecycle.Event.ON_STOP -> {
                    stream?.cancel()
                    stream = null
                    headPoll?.cancel()
                    headPoll = null
                }
                else -> Unit
            }
        }
        lifecycle.addObserver(observer)
        onDispose {
            lifecycle.removeObserver(observer)
            stream?.cancel()
            headPoll?.cancel()
        }
    }

    val held = history.current
    val conversation = held?.conversation
    val pane = held?.pane
    ConversationWindowTitle(pane?.roleTitle ?: pane?.label.orEmpty())
    // The session's usage: read as the screen opens and again when its turn ends, and drawn by the head's title row.
    val usage = rememberSessionUsage(client, sessionId, pane?.state.orEmpty())
    // The host the screen's title row names.
    val screenHost = pane?.host.orEmpty().ifEmpty { servingHost }
    // The host's presence at the screen's clock, flagged by the pane's own unreachable flag. The title row and the head
    // say its words.
    val presence = presenceOf(hosts, screenHost, nowSeconds, flagged = pane?.unreachable == true)
    val unsent = held?.let { unsentTexts(sentTexts, it.conversation.items, it.queued) }.orEmpty()
    val watching = held?.watchingCalls() == true
    val shownItems = remember(conversation?.items, held?.queued, held?.unsent) { held?.shownItems().orEmpty() }
    val folded = remember(shownItems, watching) {
        foldConversation(shownItems, now = nowSeconds, watching = watching)
    }
    val entries = remember(folded, held?.unfinished, unsent) {
        if (held == null || (held.unfinished.isEmpty() && unsent.isEmpty())) folded
        else folded + unfinishedEntries(held.unfinished) + unsent.map { message -> ConvoEntry.Sending(message.text) }
    }
    val rowKeys = remember(entries) { entryKeys(entries) }
    val found = remember(entries, finding?.query) { transcriptMatches(entries, finding?.query.orEmpty(), searchCache) }
    val foundCurrent = finding?.let { if (found.isEmpty()) -1 else it.current.coerceIn(0, found.lastIndex) } ?: -1
    val ask = held?.request?.let { open -> pane?.let { sessionAsk(it, open) } }
    // The stream redraws the session once its answer lands, so the Ask needs no refresh of its own.
    // The Ask's answer lives per session, outside the footer item that draws the Ask, so scrolling that item away keeps it.
    val askLife = rememberAskLife(sessionId)
    // The archive toast a stale Ask's Archive this session shows; it leaves with this page's composition.
    val toast = remember(sessionId) { ArchiveToastState() }
    val onArchived: (kind: String, id: String) -> Unit = { kind, id ->
        pane?.let { toast.show(it.label.ifEmpty { it.command }, kind, id) }
    }
    val footer: @Composable () -> Unit = {
        AskHost(
            model = ask,
            client = client,
            now = nowSeconds,
            onRefresh = {},
            onArchived = onArchived,
            life = askLife,
        )
    }
    val draft = rememberDockDraft(sessionId)
    val observedPromptId = draft.observedPromptId
    val sender = remember(client, sessionId, draft, observedPromptId) {
        SessionSender(client, sessionId, draft, observedPromptId)
    }
    JoinKeptReplies(draft = draft, host = pane?.host.orEmpty().ifEmpty { servingHost }, kind = "session", id = sessionId)

    val headHidden = rememberHeadHidden()
    val machineHidden = rememberMachineHidden()
    val density = LocalDensity.current
    val ime = WindowInsets.ime
    val keyboardUp by remember(ime, density) { derivedStateOf { ime.getBottom(density) > 0 } }
    val listState = rememberLazyListState()
    var endRequests by remember(sessionId) { mutableIntStateOf(0) }
    var tapped by remember(sessionId) { mutableStateOf(false) }
    // Whether the reader is at the newest line, as the conversation view follows it.
    var atNewest by remember(sessionId) { mutableStateOf(true) }
    // Show the header from More holds only until the reader next moves between the newest line and the rest.
    LaunchedEffect(atNewest) { tapped = false }
    val fold = headFold(hidden = headHidden.value, atNewest = atNewest, tapped = tapped)
    // The head's More: the machine's band, and Archive while the inbox offers it for this conversation. A landed archive
    // shows its toast with Undo; one that did not land leaves its note under the title row.
    val archive = headArchiveOf(pane, client, scope, toast) { headNote = it }
    val menu = HeadMenu(
        machineShown = !machineHidden.value,
        onToggleMachine = { machineHidden.value = !machineHidden.value },
        onArchive = archive,
    )
    val machine = pane?.let { machineOf(it.host, servingHost, hostStats, hosts, presence, nowSeconds) }
    val transcriptNow = remember(sessionId) { { nowSeconds } }
    val activity = activityOf(conversation?.background.orEmpty(), held?.blocking)
    val running = sheet?.takeIf { key -> activity.any { it.key == key } }

    val keys = Modifier.conversationKeys(listState, held != null && running == null && !sheetDrawn && finding == null) {
        endRequests++
    }
    Column(modifier = keys.fillMaxSize()) {
        refreshFailure?.takeIf { pane == null }?.let {
            Text(refreshFailedText(it), modifier = Modifier.padding(horizontal = OrreryTokens.Space.twelve + OrreryTokens.Space.two))
        }
        pane?.let { shown ->
            if (shown.roleTitle != null) {
                BoxWithConstraints {
                    // After IME padding, leave room for the dock's state, field and padding.
                    // Collapse the two-row header when it would crowd out Send.
                    val touch = OrreryTokens.Size.controlTouch
                    val title = with(density) { OrreryTokens.Type.body.lineHeight.toDp() }
                    val header = OrreryTokens.Space.thirtyTwo * 2 + title + touch
                    if (maxHeight >= header + touch * 3) {
                        ServiceHead(shown, refreshFailure?.let(::refreshFailedText), onBack, onSwitch) {
                            finding = FindSession(query = "")
                        }
                    }
                }
            } else AnimatedVisibility(
                visible = !keyboardUp,
                enter = expandVertically(Move.LAYOUT.spec(animated = true)) + fadeIn(Move.LAYOUT.spec(animated = true)),
                exit = shrinkVertically(Move.LAYOUT.spec(animated = true)) + fadeOut(Move.LAYOUT.spec(animated = true)),
                label = "head",
            ) {
                Column(modifier = Modifier.fillMaxWidth()) {
                    Head(
                        dir = lastPathElement(shown.cwd),
                        host = shown.host.ifEmpty { servingHost },
                        title = shown.label.ifEmpty { shown.command },
                        engine = engineLabel(shown),
                        context = conversation?.context,
                        note = listOfNotNull(
                            refreshFailure?.let(::refreshFailedText), headNote.takeIf(String::isNotEmpty),
                            shown.startFailure.takeIf(String::isNotBlank),
                        ).joinToString("\n"),
                        fold = fold,
                        onBack = onBack,
                        machine = machine,
                        menu = menu,
                        onHide = { headHidden.value = true },
                        onShow = {
                            headHidden.value = false
                            tapped = true
                        },
                        onFind = { finding = FindSession(query = "") },
                        usage = usage.readout,
                        onUsage = { usage.open = true },
                        presence = presence,
                        nowSeconds = nowSeconds,
                        modifier = Modifier.fillMaxWidth().background(OrreryTokens.Surface.page),
                    )
                    if (shown.placementReason.isNotBlank()) {
                        Text(shown.placement(), Modifier.padding(horizontal = OrreryTokens.Space.twelve),
                            color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
                    }
                }
            }
        }
        // A running thing's sheet stands over the dimmed conversation, which stays drawn under it (design.css
        // .sheet-scrim.rec.act).
        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            Column(modifier = Modifier.fillMaxSize()) {
                Box(modifier = Modifier.weight(1f).fillMaxWidth().clipToBounds()) {
                    if (held != null) {
                        ConversationView(
                            entries,
                            keys = rowKeys,
                            images = ConversationImages(client, session = sessionId),
                            listState = listState,
                            endRequests = endRequests,
                            history = history,
                            onFollowing = { atNewest = it },
                            footer = footer,
                            seen = seenAtOpen,
                            find = finding?.let { TranscriptFind(found, foundCurrent, it.step) },
                            now = transcriptNow,
                            onRead = { _ ->
                                scope.launch(Dispatchers.IO) {
                                    try {
                                        client.sessionSeen(sessionId)
                                    } catch (e: IOException) {
                                        Log.w(TAG, "could not mark $sessionId seen", e)
                                    }
                                }
                            },
                        )
                    } else {
                        ConversationPreview(client, history, nowSeconds)
                    }
                    // At the foot of the body, above the dock, so it never covers the dock's input.
                    ArchiveToast(
                        state = toast,
                        client = client,
                        onUndone = {},
                        modifier = Modifier.align(Alignment.BottomCenter),
                    )
                }
                finding?.let { session ->
                    FindBar(
                        query = session.query,
                        count = found.size,
                        current = foundCurrent,
                        onQuery = { finding = FindSession(query = it, step = session.step + 1) },
                        onNext = { finding = session.copy(current = stepFind(foundCurrent, found.size, 1), step = session.step + 1) },
                        onPrevious = { finding = session.copy(current = stepFind(foundCurrent, found.size, -1), step = session.step + 1) },
                        onClose = { finding = null },
                        modifier = Modifier.padding(horizontal = OrreryTokens.Space.twelve, vertical = OrreryTokens.Space.four),
                    )
                }
                ActivityLines(
                    lines = activity,
                    now = nowSeconds,
                    open = running,
                    onOpen = { key -> sheet = runningSheetAfter(running, key) },
                )
                // Sends the dock's text; [given] is a kept reply's id, or null for the sender to name one.
                val sendDraft: (String, String?) -> SentMessage = { text, given ->
                    val after = held?.conversation?.items?.lastOrNull()
                    sendToSession(
                        sender = sender,
                        client = client,
                        scope = scope,
                        text = text,
                        id = given,
                        show = { promptId ->
                            scope.launch { sentTexts = sentTexts + SentText(text, after, promptId) }
                        },
                        hide = { promptId ->
                            scope.launch { sentTexts = sentTexts.filterNot { it.promptId == promptId } }
                        },
                    )
                }
                if (pane != null && pane.goalSummary.isNotEmpty()) {
                    var expanded by remember(sessionId) { mutableStateOf(false) }
                    Column(Modifier.heightIn(max = OrreryTokens.Space.twentyFour * 7).verticalScroll(rememberScrollState())) {
                        Text(pane.goalSummary)
                        Row {
                            TextButton(onClick = { expanded = !expanded }) { Text("History") }
                            pane.goalActions.forEach { action ->
                                TextButton(onClick = {
                                    scope.launch {
                                        try {
                                            kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
                                                sender.send("/goal $action", null) { }
                                            }
                                        } catch (e: Exception) {
                                            if (e is kotlinx.coroutines.CancellationException) throw e
                                            headNote = e.message ?: "Goal action failed"
                                        }
                                    }
                                }) { Text(action) }
                            }
                        }
                        if (expanded) pane.goalHistory.forEach { Text(it) }
                    }
                }
                Dock(
                    facts = dockFactsOf(
                        kind = DockKind.SESSION,
                        name = when (pane?.serviceRole) {
                            "scheduler" -> "Scheduler"
                            "shipper" -> "Shipper"
                            else -> pane?.cwd.orEmpty().trimEnd('/').substringAfterLast('/')
                        },
                        pane = pane,
                        streamed = held,
                        reason = reason,
                    ),
                    nowSeconds = nowSeconds,
                    client = client,
                    draft = draft,
                    visiblePrompt = {
                        if (pane?.serviceRole == "shipper" && atNewest && !listState.isScrollInProgress) {
                            listState.layoutInfo.visibleAnswer(entries, rowKeys)
                        } else ""
                    },
                    send = { text -> sendDraft(text, null) },
                    sendWithId = { text, id -> sendDraft(text, id) },
                    sessionId = sessionId,
                    queued = held?.queued.orEmpty(),
                    pending = held?.pending.orEmpty(),
                )
            }
            RunningSheet(
                open = running,
                lines = activity,
                items = conversation?.items.orEmpty(),
                now = nowSeconds,
                onClose = { sheet = null },
                modifier = Modifier.fillMaxSize(),
                onDrawn = { sheetDrawn = it },
            )
        }
        usage.SheetIfOpen()
    }
}

/**
 * Sends [text] to the session as a prompt through [sender], under [id] when a kept reply names it. [show] hears the prompt
 * id before the send goes out, so the message shows as sending from then; [hide] hears the id again when the message is
 * taken back, which is when the send fails, now or in a receipt the message gets after it. The receipts after the send
 * are watched in [scope]. A failure is rethrown, so the dock keeps the draft and shows it.
 */
private fun sendToSession(
    sender: SessionSender,
    client: OrreryClient,
    scope: CoroutineScope,
    text: String,
    id: String?,
    show: (String) -> Unit,
    hide: (String) -> Unit,
): SentMessage {
    var promptId = ""
    val sent = try {
        sender.send(text, id) { announced ->
            promptId = announced
            show(announced)
        }
    } catch (error: IOException) {
        hide(promptId)
        throw error
    }
    // Taken now, so the watch hears only the receipts the message gets after this send.
    val later = client.receipts.laterReceipts(sent.id)
    scope.launch {
        val final = later.first { it.state == ReceiptState.DELIVERED || it.state == ReceiptState.FAILED }
        if (final.state == ReceiptState.FAILED) hide(sent.id)
    }
    return sent
}
