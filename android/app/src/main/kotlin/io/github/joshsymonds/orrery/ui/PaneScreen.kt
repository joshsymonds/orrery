package io.github.joshsymonds.orrery.ui

import android.util.Log
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.Dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.Conversation
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ConversationAck
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.HostEntry
import io.github.joshsymonds.orrery.api.HostStat
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryCallException
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.api.StepRow
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.animationsOn
import io.github.joshsymonds.orrery.ui.theme.spec
import java.io.IOException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull

private const val TAG = "PaneScreen"
private const val POLL_INTERVAL_MILLIS = 1_000L
private const val STREAM_RECONNECT_MILLIS = 1_000L
/**
 * Consecutive streams that fail without a delta before the screen polls until its next start. A stream that ends
 * UNAVAILABLE does not count.
 */
private const val STREAM_FAILURES_BEFORE_POLL = 3
private val BODY_GAP_BELOW_HEADER = OrreryTokens.Space.four + OrreryTokens.Space.two

/** The note a conversation's screen draws when a refresh fails: under the head, or alone when there is no pane. */
internal const val REFRESH_FAILED = "could not refresh"

/** The note a conversation's screen draws for a refresh that failed with [reason]. */
internal fun refreshFailedText(reason: String): String = "$REFRESH_FAILED: $reason"

/**
 * What a failed call says of itself, for the refresh note: its message, which for a call the server failed is the
 * server's message or its code's name, or the kind of failure when it carries none.
 */
internal fun failureReason(e: Throwable): String = e.message?.takeIf { it.isNotBlank() } ?: e.javaClass.simpleName

/** The draft field never takes more than this share of the screen above the keyboard. */
private const val COMPOSE_MAX_SHARE = 1f / 3f

/** Nor less than this, so a very short screen still shows a line or two of the draft. */
private val COMPOSE_MIN_CAP = OrreryTokens.Size.controlTouch

/** One tick's pane reads. `conversation` is null when the pane has none. */
private class Snapshot(val pane: Pane?, val conversation: Conversation?)

/**
 * A `Host.Status` read: the serving host's name, which is empty when the host answers not_found, the serving host's
 * [stats] the serving host's own stats as the status gave them, and the hosts the status lists, with their reach and
 * their own stats, which the machine's band draws.
 */
internal class HostRead(val host: String, val hosts: List<HostEntry> = emptyList(), val stats: List<HostStat> = emptyList())

/**
 * One tick's pane reads: the pane list, then the conversation when the pane's state is non-empty. The pane is the
 * listed one with [paneId] on [host], or the first with [paneId] when [host] is empty, and its conversation is read
 * from the host the list names for it. A failure when a call fails, so the tick keeps what was shown and says why.
 */
private suspend fun fetchSnapshot(client: OrreryClient, paneId: String, host: String): Result<Snapshot> =
    withContext(Dispatchers.IO) {
        try {
            val pane = client.panes().firstOrNull { it.id == paneId && (host.isEmpty() || it.host == host) }
            val conversation = if (pane == null || pane.state.isEmpty()) null else client.conversation(paneId, pane.host)
            Result.success(Snapshot(pane, conversation))
        } catch (e: IOException) {
            Result.failure(e)
        }
    }

/** The designs the server lists, or null when the call fails, so the head keeps what it showed. */
internal suspend fun fetchHeadDesigns(client: OrreryClient): List<DesignRow>? =
    withContext(Dispatchers.IO) {
        try {
            client.designs()
        } catch (e: IOException) {
            null
        }
    }

/** The contracts the server lists, or null when the call fails, so the head keeps what it showed. */
internal suspend fun fetchHeadContracts(client: OrreryClient): List<ContractRow>? =
    withContext(Dispatchers.IO) {
        try {
            client.contracts()
        } catch (e: IOException) {
            null
        }
    }

/**
 * One `Host.Status` read of the serving host's name, its stats and the hosts' reach. Null when the call fails, so the
 * head keeps the name, the meters and the reach it showed.
 */
internal suspend fun fetchHost(client: OrreryClient): HostRead? =
    withContext(Dispatchers.IO) {
        try {
            val status = client.host()
            HostRead(status?.host.orEmpty(), status?.hosts.orEmpty(), status?.stats.orEmpty())
        } catch (e: IOException) {
            null
        }
    }

/** The last element of a pane's cwd, which the head names as its directory; "/" for the root. */
internal fun lastPathElement(path: String): String = path.trimEnd('/').substringAfterLast('/').ifEmpty { "/" }

/**
 * A pane, followed while the screen is at least started: its conversation stream delivers each change,
 * and once that stream gives up for this start, the pane is read every second instead. Each poll also reads the
 * epics the pane steers and the host. A pane with a conversation shows it, with the pane's Ask after the last item; a
 * pane without one shows a line saying so, with the Ask below it. The pane's dock sits at the foot of the
 * screen, always in view, and says the pane's state. Each newer read time the conversation reports is sent to the
 * server as the pane's read-up-to time.
 *
 * The head overlays the body, clipped to the body's bounds. It opens at the newest line, with the machine's band under its
 * title row, folds to its title row alone while the reader is away from the newest line, and stays folded when the owner
 * hides it until he shows it again from More. Its title row names the work the pane's conversation links. While
 * the software keyboard is up the head folds away entirely, and the draft field is capped at a third of the screen
 * above the keyboard, so the conversation keeps the room between them. The quick keys
 * hide while the draft has text, so a reply in progress is one row above the keyboard.
 *
 * A work link opens its design, contract or epic as the phone sheet under the head, which covers the chat and the dock
 * and the quick keys while it is open; "+N" opens the list of every design and what has no design. The sheet's epic
 * and contract bodies open a step, a task's phase or a contract through [onOpenStep], [onOpenPhase] and [onOpenContract],
 * steer through [onSteered], and set the conversation's About through [onAbout]. [openSheet] is the sheet the screen
 * opens on, as a press on a design, contract, epic or running step in the inbox's tree or on a project's page opens it
 * over its conversation; null opens the chat. [openAsked] is a question a design's notice brings the chat to, once the
 * conversation draws where the Director asked it.
 *
 * Above the dock what runs for the pane's conversation are lines, as a headless session's screen draws them: the
 * background tasks its stream reports, its designs' steps first. A line opens its running thing as the phone sheet and
 * is lit while it is open; that sheet stands over the conversation, its lines and the dock, which stay drawn under it.
 *
 * [host] is the host the pane runs on, which every pane call names: pane ids repeat across hosts. An empty [host], as a
 * notice of the controller's own pane gives, takes the pane listed first with [paneId], and its calls name the host the
 * list gives it, or the serving host until the list is read.
 */
@Composable
internal fun PaneScreen(
    paneId: String,
    host: String,
    client: OrreryClient,
    modifier: Modifier = Modifier,
    onBack: () -> Unit = {},
    onOpenEpic: (String) -> Unit = {},
    about: RowAbout? = null,
    onClearAbout: () -> Unit = {},
    onOpenContract: (id: String, live: Boolean) -> Unit = { _, _ -> },
    clock: () -> Long = { System.currentTimeMillis() / 1000 },
    onAbout: (RowAbout) -> Unit = {},
    onOpenStep: (epic: String, step: StepRow) -> Unit = { _, _ -> },
    onOpenPhase: (epic: String, task: String, phase: Phase) -> Unit = { _, _, _ -> },
    listedSteerer: (steering: String) -> Pane? = { _ -> null },
    onSteered: (String) -> Unit = {},
    openSheet: SheetSubject? = null,
    openAsked: AskedQuestion? = null,
) {
    var pane by remember(paneId, host) { mutableStateOf<Pane?>(null) }
    var polledConversation by remember(paneId, host) { mutableStateOf<Conversation?>(null) }
    var servingHost by remember(paneId, host) { mutableStateOf("") }
    // The hosts the status lists with their reach, as the last Host.Status read gave them.
    var hosts by remember(paneId, host) { mutableStateOf<List<HostEntry>>(emptyList()) }
    // The serving host's stats as Host.Status gave them, null until it has answered; the band draws each host's from its entry.
    var hostStats by remember(paneId, host) { mutableStateOf<List<HostStat>?>(null) }
    // The note a head command that did not land leaves under the title row, empty for none.
    var headNote by remember(paneId, host) { mutableStateOf("") }
    var headEpics by remember(paneId, host) { mutableStateOf(HeadEpics(emptyList(), emptyMap())) }
    var contracts by remember(paneId, host) { mutableStateOf<List<ContractRow>>(emptyList()) }
    // The designs the pane's conversation works, as Designs.List serves them while the screen is started.
    var designs by remember(paneId, host) { mutableStateOf<List<DesignRow>>(emptyList()) }
    // The phone sheet a work link opened: the thing it is open on, or All for the list "+N" opens. Null while it is closed.
    var sheet by remember(paneId, host) { mutableStateOf(openSheet) }
    var nowSeconds by remember(paneId, host) { mutableLongStateOf(0L) }
    // Why the last refresh failed, by its stream or its poll, or null while the last one landed.
    var refreshFailure by remember(paneId, host) { mutableStateOf<String?>(null) }
    var seenAtOpen by remember(paneId, host) { mutableStateOf<Long?>(null) }
    // The messages the screen sent, until the conversation holds each one.
    var sentTexts by remember(paneId, host) { mutableStateOf<List<SentText>>(emptyList()) }
    // What the stream holds, kept across starts so the next start resumes from its transcript and seq.
    val recent = LocalRecentConversations.current
    val history = remember(client.controllerKey, recent, paneId, host) {
        ConversationHistory("pane:$host:$paneId", recent) { asked ->
            client.paneOlder(paneId, asked.pane?.host.orEmpty().ifEmpty { host }, asked.transcript, asked.oldest)
        }
    }
    val refreshRequests = remember(paneId, host) { Channel<Unit>(Channel.CONFLATED) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val streams = LocalLiveStreams.current
    val scope = rememberCoroutineScope()

    DisposableEffect(history, lifecycle, streams) {
        var poller: Job? = null
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_START -> {
                    poller = scope.launch {
                        // Set once the stream gives up; the rest of this start polls.
                        var polling = false
                        coroutineScope {
                            launch {
                                var failures = 0
                                while (!polling) {
                                    // The stream's end comes back as a value, as fetchSnapshot and fetchHost return
                                    // theirs, so this coroutine resumes from the IO hop the same way they do.
                                    val ended: IOException? = withContext(Dispatchers.IO) {
                                        try {
                                            // The host is read for each stream, so a reconnect names the host the
                                            // pane's last read gave it.
                                            val streamHost = pane?.host.orEmpty().ifEmpty { host }.ifEmpty { servingHost }
                                            client.watchConversation(
                                                paneId,
                                                streamHost,
                                                history.resume?.transcript.orEmpty(),
                                                history.resume?.seq ?: 0L,
                                            ) { delta ->
                                                withContext(Dispatchers.Main) {
                                                    failures = 0
                                                    refreshFailure = null
                                                    // Read before the delta's conversation is shown, as the poll reads its clock.
                                                    nowSeconds = clock()
                                                    val next = history.accept(delta)
                                                    // The position the stream now holds, which the live streams ack, named by the pane and the host it runs on.
                                                    streams?.conversationRead(
                                                        ConversationAck(
                                                            pane = paneId,
                                                            host = next.pane?.host.orEmpty().ifEmpty { host }.ifEmpty { servingHost },
                                                            session = "",
                                                            transcript = next.transcript,
                                                            seq = next.seq,
                                                        ),
                                                    )
                                                    // Forget delivered messages before a transcript reset can bring their sending rows back.
                                                    sentTexts = unsentTexts(sentTexts, next.conversation.items, queued = emptyList())
                                                    pane = next.pane
                                                    seenAtOpen = seenAtOpen ?: next.pane?.seen
                                                    polledConversation = null
                                                }
                                            }
                                            null
                                        } catch (e: IOException) {
                                            e
                                        }
                                    }
                                    if (ended != null) refreshFailure = failureReason(ended)
                                    // A pane that is gone, or a stream the server refuses, is not asked for again:
                                    // the poll shows the pane, or that it cannot be read.
                                    val gaveUp = ended is OrreryCallException &&
                                        (ended.code == Code.NOT_FOUND || ended.code == Code.INVALID_ARGUMENT)
                                    // An UNAVAILABLE end is the server restarting, so the reconnect does not count.
                                    val restarting = ended is OrreryCallException && ended.code == Code.UNAVAILABLE
                                    if (!gaveUp && !restarting) failures++
                                    if (gaveUp || failures >= STREAM_FAILURES_BEFORE_POLL) {
                                        // The poll shows the pane from now on, so what the stream held is stale.
                                        polledConversation = history.current?.conversation?.takeIf { pane?.state?.isNotEmpty() == true }
                                        history.forget()
                                        polling = true
                                        refreshRequests.trySend(Unit)
                                    } else {
                                        delay(STREAM_RECONNECT_MILLIS)
                                    }
                                }
                            }
                            launch {
                                while (true) {
                                    // This read answers every wake asked for before it starts: the stream's give-up, or
                                    // a refresh. Left queued, a wake would start a second read the moment this one ends.
                                    refreshRequests.tryReceive()
                                    val polled = polling
                                    val snapshot = if (polled) fetchSnapshot(client, paneId, host) else null
                                    // The epics, designs and contracts reads are before the host read, which stays the read's last call.
                                    val epics = fetchHeadEpics(client, pane?.orreryId.orEmpty())
                                    val designList = fetchHeadDesigns(client)
                                    val listed = fetchHeadContracts(client)
                                    val status = fetchHost(client)
                                    // Read before the snapshot's conversation is shown, so its time rows
                                    // never see the zero clock the state starts with.
                                    nowSeconds = clock()
                                    snapshot?.onFailure { refreshFailure = failureReason(it) }
                                    snapshot?.onSuccess { read ->
                                        pane = read.pane
                                        // Kept from the first read that finds the pane, so a later read's newer
                                        // seen time does not move the divider.
                                        seenAtOpen = seenAtOpen ?: read.pane?.seen
                                        polledConversation = read.conversation
                                        read.conversation?.let { sentTexts = unsentTexts(sentTexts, it.items, queued = emptyList()) }
                                        refreshFailure = null
                                    }
                                    epics?.let { headEpics = it }
                                    designList?.let { designs = it }
                                    listed?.let { contracts = it }
                                    status?.let {
                                        servingHost = it.host
                                        hosts = it.hosts
                                        hostStats = it.stats
                                    }
                                    withTimeoutOrNull(POLL_INTERVAL_MILLIS) { refreshRequests.receive() }
                                }
                            }
                        }
                    }
                }
                Lifecycle.Event.ON_STOP -> {
                    poller?.cancel()
                    poller = null
                }
                else -> Unit
            }
        }
        lifecycle.addObserver(observer)
        onDispose {
            lifecycle.removeObserver(observer)
            poller?.cancel()
        }
    }

    val current = pane
    val held = history.current
    val conversation = if (held != null) held.conversation.takeIf { current?.state?.isNotEmpty() == true } else polledConversation
    ConversationWindowTitle(current?.label.orEmpty())
    val ask = current?.let(::paneAsk)
    val refresh: () -> Unit = { refreshRequests.trySend(Unit) }
    val unsent = unsentTexts(sentTexts, conversation?.items.orEmpty(), queued = emptyList())
    val entries = remember(conversation, unsent) {
        foldConversation(conversation?.items.orEmpty(), now = nowSeconds) +
            unsent.map { message -> ConvoEntry.Sending(message.text) }
    }
    val epicDetails = questionEpicDetails(entries, headEpics.details, client)
    // The find bar while it is open: its query, and the current match of the matches the transcript holds.
    var finding by remember(paneId, host) { mutableStateOf<FindSession?>(null) }
    val searchCache = remember { MarkdownCache() }
    val found = remember(entries, finding?.query) { transcriptMatches(entries, finding?.query.orEmpty(), searchCache) }
    val foundCurrent = finding?.let { if (found.isEmpty()) -1 else it.current.coerceIn(0, found.lastIndex) } ?: -1

    val density = LocalDensity.current
    val showingConversation = conversation != null
    // Keyed by pane, so a pane switch starts at the newest line instead of where another pane was left.
    val listState = remember(paneId, host) { LazyListState() }
    // The Ask's answer lives per pane, outside the footer item that draws the Ask, so scrolling that item away keeps it.
    val askLife = rememberAskLife(paneId)
    // The archive toast a stale Ask's Archive this session shows; it leaves with this page's composition.
    val toast = remember(paneId, host) { ArchiveToastState() }
    val onArchived: (kind: String, id: String) -> Unit = { kind, id ->
        current?.let { toast.show(it.label.ifEmpty { it.command }, kind, id) }
    }
    var endRequests by remember(paneId, host) { mutableIntStateOf(0) }
    var headHeightPx by remember { mutableIntStateOf(0) }
    var headMeasured by remember { mutableStateOf(false) }
    val bodyTop = with(density) { headHeightPx.toDp() } + BODY_GAP_BELOW_HEADER
    val ime = WindowInsets.ime
    val keyboardUp by remember(ime, density) { derivedStateOf { ime.getBottom(density) > 0 } }
    var screenHeightPx by remember { mutableIntStateOf(0) }
    var draftPresent by remember(paneId, host) { mutableStateOf(false) }
    val composeCap = if (screenHeightPx > 0) {
        maxOf(with(density) { screenHeightPx.toDp() } * COMPOSE_MAX_SHARE, COMPOSE_MIN_CAP)
    } else {
        Dp.Unspecified
    }
    val bodyReady = current == null || headMeasured

    val headHidden = rememberHeadHidden()
    val machineHidden = rememberMachineHidden()
    var tapped by remember(paneId, host) { mutableStateOf(false) }
    // Whether the reader is at the newest line, as the conversation view follows it.
    var atNewest by remember(paneId, host) { mutableStateOf(true) }
    // Show the header from More holds only until the reader next moves between the newest line and the rest.
    LaunchedEffect(atNewest) { tapped = false }
    val fold = headFold(hidden = headHidden.value, atNewest = atNewest, tapped = tapped)
    // The work link and the transcript line of a contract the conversation proposed open live while it runs. A transcript
    // line also needs the contract listed as this conversation's, so a line of another's stays read-only.
    val conversationId = current?.orreryId.orEmpty()
    // The conversation's usage: read as the screen opens and again when its turn ends, and drawn by the head's title row.
    val usage = rememberSessionUsage(client, conversationId, current?.state.orEmpty())
    val live = conversationLive(current)
    val openTranscriptContract: (String) -> Unit = { id ->
        onOpenContract(id, live && contracts.any { it.id == id && it.conversation == conversationId })
    }
    // The work links of the conversation, and the phone sheet one of them opened: the link it lights is lit while it is open.
    val work = workLinksOf(conversationId, designs, headEpics, contracts)
    val stages = remember(client, paneId) { DesignStages(client, scope) }
    val gets = remember(client, paneId) { ContractGets() }
    val record = SheetRecord(
        client,
        conversationId,
        work,
        designs,
        headEpics,
        contracts,
        nowSeconds,
        stages,
        gets,
        current,
        conversation?.background.orEmpty(),
        conversation?.items.orEmpty(),
    )
    // The entry a design's thread asked the conversation to bring into view, each ask a step of its own.
    var convoReveal by remember(paneId) { mutableStateOf<ConvoReveal?>(null) }
    val revealInConversation: (String) -> Unit = { key -> convoReveal = ConvoReveal(key, (convoReveal?.step ?: 0) + 1) }
    RevealAsked(openAsked, entries, revealInConversation)
    // What runs for the conversation: its lines above the dock, and the running thing a line opens as the sheet.
    val activity = conversationActivity(sheet, record)
    val openActivity: (String) -> Unit = { key -> sheet = runningSheetAfter(sheet, key, activity) }
    // What the transcript's design records, epic events and step ends read; a record's link opens the sheet.
    val transcriptRecords = transcriptDesignRecords(
        stages,
        entries,
        designs.filter { conversationId.isNotEmpty() && it.conversation == conversationId }.map { it.id },
    )
    val transcriptNow = remember(paneId, host) { { nowSeconds } }
    val transcriptWork = TranscriptWork(transcriptRecords, epicDetails, onOpen = { sheet = it }, now = transcriptNow)
    val view = sheetViewOf(sheet, record)
    val workLit = workLitOf(view, work)
    val openWork: (WorkLink) -> Unit = { link -> sheet = if (workLit == link.key) null else SheetSubject.Thing(link) }
    val openAllWork: () -> Unit = { sheet = if (workLit == WORK_ALL) null else SheetSubject.All }
    val onUp: (WorkLink) -> Unit = { up -> sheet = SheetSubject.Thing(up) }
    val actions = SheetActions(
        show = { sheet = it },
        fold = { sheet = null },
        live = live,
        onOpenStep = onOpenStep,
        onOpenPhase = onOpenPhase,
        onOpenContract = onOpenContract,
        listedSteerer = listedSteerer,
        onSteered = onSteered,
        onAbout = onAbout,
        inConversation = { design, question ->
            threadInConversation(entries, design, question, fold = { sheet = null }, reveal = revealInConversation)
        },
    )
    val animated = animationsOn()
    // The host the title row and the dock name.
    val paneHost = current?.host.orEmpty().ifEmpty { host }.ifEmpty { servingHost }
    // The host's presence at the screen's clock, flagged by the pane's own unreachable flag: the head's label says it.
    val presence = presenceOf(hosts, paneHost, nowSeconds, flagged = current?.unreachable == true)
    // The head's More: the machine's band, and Archive while the inbox offers it for this pane. A landed archive shows its
    // toast with Undo; one that did not land leaves its note under the title row.
    val archive = headArchiveOf(current, client, scope, toast) { headNote = it }
    val menu = HeadMenu(
        machineShown = !machineHidden.value,
        onToggleMachine = { machineHidden.value = !machineHidden.value },
        onArchive = archive,
    )
    val machine = current?.let { machineOf(paneHost, servingHost, hostStats, hosts, presence, nowSeconds) }

    // A running thing's sheet stands over the conversation, its lines above the dock and the dock, which stay drawn under
    // it (design.css .sheet-scrim.rec.act); any other sheet covers the chat and takes the dock's place.
    val dockDrawn = view == null || view.subject is SheetSubject.Running
    val keys = modifier.conversationKeys(listState, showingConversation && view == null && finding == null) {
        endRequests++
    }
    Column(modifier = keys.fillMaxSize().onSizeChanged { screenHeightPx = it.height }) {
        refreshFailure?.takeIf { current == null }?.let { Text(refreshFailedText(it)) }
        Box(modifier = Modifier.weight(1f).fillMaxWidth().clipToBounds()) {
            Column(modifier = Modifier.fillMaxSize()) {
                Box(modifier = Modifier.weight(1f).fillMaxWidth().clipToBounds()) {
                    // The body waits for the head's height, so its first layout already clears the head.
                    // Later changes of the padding (the head folding for the keyboard) are followed by
                    // the conversation while the reader is at the newest end.
                    if (bodyReady && showingConversation) {
                        val footer: @Composable () -> Unit = {
                            AskHost(
                                model = ask,
                                client = client,
                                now = nowSeconds,
                                onRefresh = refresh,
                                onArchived = onArchived,
                                life = askLife,
                            )
                        }
                        ConversationView(
                            entries,
                            images = ConversationImages(client, host = host, pane = paneId),
                            listState = listState,
                            history = history,
                            onFollowing = { atNewest = it },
                            contentPadding = PaddingValues(top = bodyTop),
                            footer = footer,
                            endRequests = endRequests,
                            seen = seenAtOpen,
                            contracts = contracts,
                            onOpenContract = openTranscriptContract,
                            onOpenEpic = onOpenEpic,
                            epicQuestion = { epic, question ->
                                EpicQuestion(epicDetails[epic], question, nowSeconds, client)
                            },
                            designQuestion = { design, question ->
                                ConversationDesignQuestion(stages, design, question, threadInDesign(work, stages, design, question) { sheet = it })
                            },
                            find = finding?.let { TranscriptFind(found, foundCurrent, it.step) },
                            revealEntry = convoReveal,
                            work = transcriptWork,
                            onRead = { readUpTo ->
                                scope.launch(Dispatchers.IO) {
                                    try {
                                        client.markSeen(paneId, paneHost, readUpTo)
                                    } catch (e: IOException) {
                                        Log.w(TAG, "could not mark $paneId seen", e)
                                    }
                                }
                            },
                        )
                    } else if (bodyReady && current != null) {
                        Column(modifier = Modifier.fillMaxSize()) {
                            Text(
                                text = "no conversation",
                                modifier = Modifier
                                    .testTag("no-conversation")
                                    .weight(1f)
                                    .fillMaxWidth()
                                    .padding(
                                        start = OrreryTokens.Space.twelve + OrreryTokens.Space.two,
                                        end = OrreryTokens.Space.twelve + OrreryTokens.Space.two,
                                        top = bodyTop,
                                    ),
                            )
                            AskHost(
                                model = ask,
                                client = client,
                                now = nowSeconds,
                                onRefresh = refresh,
                                onArchived = onArchived,
                                life = askLife,
                            )
                        }
                    } else if (current == null && held == null) {
                        ConversationPreview(client, history, clock())
                    }
                    // At the foot of the body, above the dock, so it never covers the dock's input.
                    ArchiveToast(
                        state = toast,
                        client = client,
                        onUndone = refresh,
                        modifier = Modifier.align(Alignment.BottomCenter),
                    )
                }
                val draft = rememberDockDraft(paneId to host)
                JoinKeptReplies(draft = draft, host = paneHost, kind = "pane", id = paneId)
                if (dockDrawn) {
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
                        open = (sheet as? SheetSubject.Running)?.id,
                        onOpen = openActivity,
                    )
                    // Sends the dock's text to the pane; [given] is a kept reply's id, or null for the client to name one.
                    val sendDraft: (String, String?) -> SentMessage = { text, given ->
                        val sent = about?.let { aboutMessage(it.id, it.text, text) } ?: text
                        val after = conversation?.items?.lastOrNull()
                        // The id is named before the send, so the message is held by the prompt item that carries it.
                        val id = given ?: client.paneTextId(paneId, paneHost, sent)
                        val entry = SentText(sent, after, messageId = id)
                        scope.launch { sentTexts = sentTexts + entry }
                        val receipt = try {
                            client.sendComposed(paneId, paneHost, sent, id)
                        } catch (error: IOException) {
                            // A refused send or one with no answer takes its entry back out; the dock keeps the draft.
                            scope.launch { sentTexts = sentTexts.filterNot { it === entry } }
                            throw error
                        }
                        if (about != null) onClearAbout()
                        // A failed receipt that comes later takes the entry back out, as the dock puts its text back.
                        val later = client.receipts.laterReceipts(receipt.id)
                        scope.launch {
                            val final = later.first { it.state == ReceiptState.DELIVERED || it.state == ReceiptState.FAILED }
                            if (final.state == ReceiptState.FAILED) sentTexts = sentTexts.filterNot { it === entry }
                        }
                        SentMessage(id = receipt.id, queued = receipt.queued)
                    }
                    Dock(
                        facts = dockFactsOf(
                            kind = if (current?.state.orEmpty().isEmpty()) DockKind.SHELL else DockKind.PANE,
                            name = current?.cwd.orEmpty().trimEnd('/').substringAfterLast('/'),
                            pane = current,
                            streamed = held,
                        ),
                        nowSeconds = nowSeconds,
                        client = client,
                        draft = draft,
                        send = { text -> sendDraft(text, null) },
                        sendWithId = { text, id -> sendDraft(text, id) },
                        paneId = paneId,
                        paneHost = paneHost,
                        about = about?.let { "${it.id} ${it.text}" },
                        onClearAbout = onClearAbout,
                        waiting = conversation?.waiting.orEmpty(),
                        maxFieldHeight = composeCap,
                        onDraftPresent = { draftPresent = it },
                        onSend = { endRequests++ },
                    )
                    QuickKeys(
                        paneId,
                        paneHost,
                        client,
                        state = current?.state.orEmpty(),
                        changed = current?.changed ?: 0L,
                        draftPresent = draftPresent,
                    )
                }
            }
            // The sheet sits under the head, from the head's bottom down over the chat, and the head draws over it.
            PhoneSheet(
                view = view,
                animated = animated,
                onClose = { sheet = null },
                onUp = onUp,
                modifier = Modifier
                    .align(Alignment.TopCenter)
                    .fillMaxSize()
                    .padding(top = with(density) { headHeightPx.toDp() }),
            ) { subject -> SheetBody(subject, record, actions) }
            current?.let { shown ->
                Column(
                    modifier = Modifier
                        .align(Alignment.TopCenter)
                        .fillMaxWidth()
                        .onSizeChanged {
                            headHeightPx = it.height
                            headMeasured = true
                        },
                ) {
                    AnimatedVisibility(
                        visible = !keyboardUp,
                        enter = expandVertically(Move.LAYOUT.spec(animated = true)) + fadeIn(Move.LAYOUT.spec(animated = true)),
                        exit = shrinkVertically(Move.LAYOUT.spec(animated = true)) + fadeOut(Move.LAYOUT.spec(animated = true)),
                        label = "head",
                    ) {
                        Column {
                        Head(
                            dir = lastPathElement(shown.cwd),
                            host = shown.host.ifEmpty { servingHost },
                            title = shown.label.ifEmpty { shown.command },
                            context = conversation?.context,
                            note = refreshFailure?.let(::refreshFailedText) ?: headNote,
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
                            work = work,
                            workLit = workLit,
                            onOpenWork = openWork,
                            onAllWork = openAllWork,
                            usage = usage.readout,
                            onUsage = { usage.open = true },
                            presence = presence,
                            nowSeconds = nowSeconds,
                            modifier = Modifier.fillMaxWidth().background(OrreryTokens.Surface.page),
                        )
                        }
                    }
                }
            }
        }
        usage.SheetIfOpen()
    }
}
