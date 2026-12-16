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
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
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
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ConversationAck
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.HostEntry
import io.github.joshsymonds.orrery.api.HostStat
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.api.StepRow
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.animationsOn
import io.github.joshsymonds.orrery.ui.theme.spec
import java.io.IOException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private const val TAG = "SessionScreen"
private const val RECONNECT_DELAY_MILLIS = 1_000L
private const val HEAD_POLL_MILLIS = 1_000L
private const val CLOCK_TICK_MILLIS = 1_000L
private val ENDED_STATES = setOf(STEER_STOPPED, STEER_FAILED)

/** The states a conversation has ended in: a contract it proposed opens read-only from it. */
internal val ENDED_CONVERSATION_STATES = setOf("stopped", "failed")

/** Whether a contract the conversation shows opens live: the conversation is shown and has not stopped or failed. */
internal fun conversationLive(pane: Pane?): Boolean = pane != null && pane.state !in ENDED_CONVERSATION_STATES

/** The key of the phone sheet's list that "+N" opens: the lit value of "+N" while the list is open. */
internal const val WORK_ALL = "all"

/**
 * A labelled step's session on the step screen: its owner's calls are Hold and Stop, and a message to it
 * is a nudge. [held] is the step's held state, so a held step shows no Hold. [label] names the step in the dock,
 * and [doing] says what the step is doing there. [epic] is the id of the epic the step belongs to and [task] the id of
 * its task: the screen reads the epic, and the step's title, state and end come from its record once it is read.
 * Until then [label], [held] and [doing] stand. [host] is the name of the step's host, which its title row names; empty
 * reads as the serving host.
 */
data class StepMode(
    val held: Boolean,
    val label: String,
    val doing: String = "",
    val epic: String = "",
    val task: String = "",
    val host: String = "",
)

/**
 * A step's page title row: back, then, once the step's epic [detail] is read, the crumbs of its epic and of its task
 * (the task's [title], which opens the task at [phase]), then its own session's crumb. The step's host is labelled
 * inline; [StepMode.host] names it, and an empty one reads as [servingHost]. The label carries the words [presence] gives
 * at [nowSeconds], an offline host's offline words and when it was last heard among them. [onFind] is the row's More's
 * Find.
 */
@Composable
internal fun StepTitleRow(
    step: StepMode,
    detail: EpicDetail?,
    title: String,
    phase: Phase,
    servingHost: String,
    onBack: () -> Unit,
    onOpenEpic: (String) -> Unit,
    onOpenTask: (String, Phase) -> Unit,
    onFind: () -> Unit,
    presence: HostPresence? = null,
    nowSeconds: Long = 0L,
) {
    TitleRow(
        crumbs = buildList {
            if (detail != null) {
                add(Crumb(label = detail.epic.slug, onGo = { onOpenEpic(step.epic) }))
                add(Crumb(label = title, onGo = { onOpenTask(step.task, phase) }))
            }
            add(Crumb(label = "Worker session"))
        },
        onBack = onBack,
        onFind = onFind,
        host = step.host.ifEmpty { servingHost },
        presence = presence,
        nowSeconds = nowSeconds,
    )
}

/**
 * A headless session's screen: its conversation, streamed while the screen is started. Each delta is
 * folded into what the screen holds, and a failed stream reconnects after the seq it holds, so the
 * conversation resumes where it stopped. A stream that ends without error reconnects the same way.
 *
 * The screen shows the session's head, whose title row names the work the session links (each design it works, the epics
 * it steers and the contracts it proposed that no design holds) and whose machine's band draws the host it runs on. A link
 * opens its design, contract or epic as the phone sheet under the head, over the chat, the activity lines and the dock;
 * "+N" opens the list of every design and what has no design. The sheet's epic and contract bodies open a step, a task's
 * phase or a contract through [onOpenStep], [onOpenPhase] and [onOpenContract], and steer through [onSteered].
 * The conversation follows with each unfinished main-thread block after the items (a thinking block as a line, a text
 * block as a live reply) and each message it sent that the conversation does not hold yet as a sending block, then the
 * open request's Ask after the last item. A running task is no line of the transcript; it is a line there once an item
 * says it finished. Its design records are lines whose links open the sheet. Above the dock what runs for it are lines,
 * its designs' steps first: a line opens its running thing as the phone sheet and is lit while it is open, and "and N
 * more running" opens the first of the rest. [openSheet] is the sheet the screen opens on, as a press on a design,
 * contract, epic or running step in the inbox's tree or on a project's page opens it over its conversation; null opens
 * the chat. [openAsked] is a question a design's notice brings the chat to, once the conversation draws where the
 * Director asked it. The head's epics, designs and host are read while the screen is started, and the head folds as the
 * pane screen's does. The dock under the
 * conversation says the session's state from the stream, with its controls and its queue; Send posts the
 * draft as a prompt through [SessionSender]. Reading the conversation marks the session seen.
 *
 * With [step] set the screen is a step's: under its title row, the crumbs of its epic, its task and its own session, the
 * band of its epic draws over the conversation, and the dock's Hold and Stop post to the step, the open request's Ask
 * is not drawn, and Send posts the draft as a nudge through [StepCalls]. A step that has ended has no dock, and its
 * end is the conversation's last block. [onOpenTask] is a task crumb's or chip's tap, with the phase the task is in.
 * [reason] is the listed row's summary, which the dock shows when the session failed.
 *
 * A contract the conversation shows on a transcript line calls [onOpenContract] with its id
 * and whether it opens live. [about] is the row's About the dock shows; a send posts it as [aboutMessage] and then
 * calls [onClearAbout], and the dock's Not about this calls [onClearAbout] too.
 * A headless session that has stopped or failed, or a session no pane or headless session carries any more, while it
 * steers a live orreryd epic has no way to answer that epic's questions, so the [EndedBar] of the epic takes the dock's
 * place. [onSteered] hears each steering
 * the bar settles on.
 */
@Composable
internal fun SessionScreen(
    sessionId: String,
    client: OrreryClient,
    onBack: () -> Unit = {},
    onOpenEpic: (String) -> Unit = {},
    onOpenTask: (task: String, phase: Phase) -> Unit = { _, _ -> },
    step: StepMode? = null,
    reason: String = "",
    about: RowAbout? = null,
    onClearAbout: () -> Unit = {},
    onOpenContract: (id: String, live: Boolean) -> Unit = { _, _ -> },
    clock: () -> Long = { System.currentTimeMillis() / 1000 },
    onSteered: (String) -> Unit = {},
    onOpenStep: (epic: String, step: StepRow) -> Unit = { _, _ -> },
    onOpenPhase: (epic: String, task: String, phase: Phase) -> Unit = { _, _, _ -> },
    listedSteerer: (steering: String) -> Pane? = { _ -> null },
    onAbout: (RowAbout) -> Unit = {},
    openSheet: SheetSubject? = null,
    openAsked: AskedQuestion? = null,
) {
    val recent = LocalRecentConversations.current
    val history = remember(client.controllerKey, recent, sessionId) {
        ConversationHistory("session:$sessionId", recent) { asked ->
            client.sessionOlder(sessionId, asked.oldest, limit = 100)
        }
    }
    // Why the session's stream last failed, or null once a delta has arrived since.
    var refreshFailure by remember(sessionId) { mutableStateOf<String?>(null) }
    val refreshFailed = refreshFailure != null
    // Whether no pane or headless session carries this session any more, read once its watch has failed. An unlisted
    // session has ended (P4), so one that steers a live epic draws the ended bar.
    var unlisted by remember(sessionId) { mutableStateOf(false) }
    var seenAtOpen by remember(sessionId) { mutableStateOf<Long?>(null) }
    // The messages the screen sent, until the conversation holds each one.
    var sentTexts by remember(sessionId) { mutableStateOf<List<SentText>>(emptyList()) }
    // The designs the conversation works, as Designs.List serves them while the screen is started: its work links name them.
    var designs by remember(sessionId) { mutableStateOf<List<DesignRow>>(emptyList()) }
    // The phone sheet a work link opened: the thing it is open on, or All for the list "+N" opens. Null while it is closed.
    var sheet by remember(sessionId) { mutableStateOf(openSheet) }
    // Whether the phone sheet is drawn: it stays drawn while a close folds it away, and the chat returns after that.
    var sheetDrawn by remember(sessionId) { mutableStateOf(false) }
    // Whether the sheet last open was a running thing's, which stands over the conversation while it folds away too. It is
    // read and written in composition, alongside the view it follows, so it is no state of its own.
    val lastSheet = remember(sessionId) { LastSheet() }
    // The find bar while it is open: its query, and the current match of the matches the transcript holds.
    var finding by remember(sessionId) { mutableStateOf<FindSession?>(null) }
    val searchCache = remember { MarkdownCache() }
    var headEpics by remember(sessionId) { mutableStateOf(HeadEpics(emptyList(), emptyMap())) }
    // A step's epic, read while the screen is started and again when the step's session changes state. [stepRead] is
    // whether the first read has finished, failed or not: the step's dock waits for it, so its label and state are the
    // epic's.
    var stepDetail by remember(sessionId) { mutableStateOf<EpicDetail?>(null) }
    var stepRead by remember(sessionId) { mutableStateOf(false) }
    var contracts by remember(sessionId) { mutableStateOf<List<ContractRow>>(emptyList()) }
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
    val stepCalls = remember(sessionId) { StepCalls(client, sessionId) }

    LaunchedEffect(Unit) {
        while (true) {
            nowSeconds = clock()
            delay(CLOCK_TICK_MILLIS)
        }
    }

    LaunchedEffect(sessionId, refreshFailed) {
        unlisted = refreshFailed && try {
            withContext(Dispatchers.IO) { steererOf(client.panes() + client.headless(), sessionId) == null }
        } catch (e: IOException) {
            false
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
                            // The epics, designs and contracts reads are before the host read, as the pane screen's poll reads them.
                            val epics = fetchHeadEpics(client, sessionId)
                            val designList = fetchHeadDesigns(client)
                            val listed = fetchHeadContracts(client)
                            val host = fetchHost(client)
                            epics?.let { headEpics = it }
                            designList?.let { designs = it }
                            listed?.let { contracts = it }
                            host?.let {
                                servingHost = it.host
                                hosts = it.hosts
                                hostStats = it.stats
                            }
                            delay(HEAD_POLL_MILLIS)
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
    ConversationWindowTitle(pane?.label.orEmpty())
    // The session's usage: read as the screen opens and again when its turn ends, and drawn by the head's title row.
    val usage = rememberSessionUsage(client, sessionId, pane?.state.orEmpty())
    val stepEpic = step?.epic.orEmpty()
    LaunchedEffect(stepEpic, pane?.state) {
        if (stepEpic.isNotEmpty()) {
            try {
                withContext(Dispatchers.IO) { client.epic(stepEpic) }?.let { stepDetail = it }
            } catch (e: IOException) {
                Log.w(TAG, "could not read epic $stepEpic", e)
            }
        }
        stepRead = true
    }
    val stepRecord = step?.let { s -> stepDetail?.let { detail -> recordTasksOf(detail).taskOfStep(s.task) } }
    val stepRow = if (step != null) stepDetail?.steps?.find { it.id == sessionId } else null
    val stepEnded = stepRow?.end?.isNotEmpty() == true
    val stepTitle = stepRecord?.title ?: step?.label.orEmpty()
    val stepPhase = stepRecord?.let { phaseOfPlace(it.place, it.integrated) } ?: Phase.IMPLEMENTING
    val stepDock = step?.let { DockStep(stepTitle, stepRow?.held ?: it.held, stepRow?.doing ?: it.doing) }
    // The host the screen's title row and dock name: a step's own, else the session's.
    val screenHost = if (step != null) step.host.ifEmpty { servingHost } else pane?.host.orEmpty().ifEmpty { servingHost }
    // The host's presence at the screen's clock, flagged by the pane's own unreachable flag. The title row and the head
    // say its words.
    val presence = presenceOf(hosts, screenHost, nowSeconds, flagged = pane?.unreachable == true)
    val unsent = held?.let { unsentTexts(sentTexts, it.conversation.items, it.queued) }.orEmpty()
    val folded = remember(conversation?.items, held?.queued, held?.unsent) {
        held?.let { foldConversation(it.shownItems(), now = nowSeconds) }.orEmpty()
    }
    val entries = remember(folded, held?.unfinished, unsent) {
        if (held == null || (held.unfinished.isEmpty() && unsent.isEmpty())) folded
        else folded + unfinishedEntries(held.unfinished) + unsent.map { message -> ConvoEntry.Sending(message.text) }
    }
    val epicDetails = questionEpicDetails(entries, headEpics.details, client)
    val found = remember(entries, finding?.query) { transcriptMatches(entries, finding?.query.orEmpty(), searchCache) }
    val foundCurrent = finding?.let { if (found.isEmpty()) -1 else it.current.coerceIn(0, found.lastIndex) } ?: -1
    val ask = if (step == null) held?.request?.let { open -> pane?.let { sessionAsk(it, open) } } else null
    // The stream redraws the session once its answer lands, so the Ask needs no refresh of its own.
    // The Ask's answer lives per session, outside the footer item that draws the Ask, so scrolling that item away keeps it.
    val askLife = rememberAskLife(sessionId)
    // The archive toast a stale Ask's Archive this session shows; it leaves with this page's composition.
    val toast = remember(sessionId) { ArchiveToastState() }
    val onArchived: (kind: String, id: String) -> Unit = { kind, id ->
        pane?.let { toast.show(it.label.ifEmpty { it.command }, kind, id) }
    }
    // A step's footer is its end once it has ended; a session's is its Ask.
    val footer: (@Composable () -> Unit)? = if (step != null) {
        stepRow?.takeIf { it.end.isNotEmpty() }?.let { ended ->
            val content: @Composable () -> Unit = {
                StepEndBlock(agent = ended.agent, end = ended.end, summary = ended.summary, facts = null)
            }
            content
        }
    } else {
        val content: @Composable () -> Unit = {
            AskHost(
                model = ask,
                client = client,
                now = nowSeconds,
                onRefresh = {},
                onArchived = onArchived,
                life = askLife,
            )
        }
        content
    }
    val draft = rememberDockDraft(sessionId)
    val sender = remember(client, sessionId, draft) { SessionSender(client, sessionId, draft) }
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
    // The work link and the transcript line of a contract the conversation proposed open live while it runs. A transcript
    // line also needs the contract listed as this conversation's, so a line of another's stays read-only.
    val live = conversationLive(pane)
    val openTranscriptContract: (String) -> Unit = { id ->
        onOpenContract(id, live && contracts.any { it.id == id && it.conversation == sessionId })
    }
    // The head's More: the machine's band, and Archive while the inbox offers it for this conversation. A landed archive
    // shows its toast with Undo; one that did not land leaves its note under the title row.
    val archive = headArchiveOf(pane, client, scope, toast) { headNote = it }
    val menu = HeadMenu(
        machineShown = !machineHidden.value,
        onToggleMachine = { machineHidden.value = !machineHidden.value },
        onArchive = archive,
    )
    val machine = pane?.let { machineOf(it.host, servingHost, hostStats, hosts, presence, nowSeconds) }
    // The work links of the conversation, and the phone sheet one of them opened: the link it lights is lit while it is open.
    val work = workLinksOf(sessionId, designs, headEpics, contracts)
    val stages = remember(client, sessionId) { DesignStages(client, scope) }
    val gets = remember(client, sessionId) { ContractGets() }
    val background = conversation?.background.orEmpty()
    val record = SheetRecord(
        client,
        sessionId,
        work,
        designs,
        headEpics,
        contracts,
        nowSeconds,
        stages,
        gets,
        pane,
        background,
        conversation?.items.orEmpty(),
        held?.blocking,
    )
    // The entry a design's thread asked the conversation to bring into view, each ask a step of its own.
    var convoReveal by remember(sessionId) { mutableStateOf<ConvoReveal?>(null) }
    val revealInConversation: (String) -> Unit = { key -> convoReveal = ConvoReveal(key, (convoReveal?.step ?: 0) + 1) }
    RevealAsked(openAsked, entries, revealInConversation)
    val running = sheet as? SheetSubject.Running
    val activity = conversationActivity(sheet, record)
    val openActivity: (String) -> Unit = { key -> sheet = runningSheetAfter(sheet, key, activity) }
    // What the transcript's design records, epic events and step ends read; a record's link opens the sheet.
    val transcriptRecords = transcriptDesignRecords(stages, entries, designs.filter { it.conversation == sessionId }.map { it.id })
    val transcriptNow = remember(sessionId) { { nowSeconds } }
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

    val keys = Modifier.conversationKeys(listState, held != null && view == null && !sheetDrawn && finding == null) {
        endRequests++
    }
    Column(modifier = keys.fillMaxSize()) {
        refreshFailure?.takeIf { pane == null }?.let {
            Text(refreshFailedText(it), modifier = Modifier.padding(horizontal = OrreryTokens.Space.twelve + OrreryTokens.Space.two))
        }
        if (step != null) {
            val detail = stepDetail
            StepTitleRow(
                step = step,
                detail = detail,
                title = stepTitle,
                phase = stepPhase,
                servingHost = servingHost,
                onBack = onBack,
                onOpenEpic = onOpenEpic,
                onOpenTask = onOpenTask,
                onFind = { finding = FindSession(query = "") },
                presence = presence,
                nowSeconds = nowSeconds,
            )
            EngineLine(engineLabel(pane, stepRow))
            detail?.let { shown ->
                ContextBand(
                    detail = shown,
                    currentTask = step.task,
                    now = nowSeconds,
                    onOpenEpic = { onOpenEpic(step.epic) },
                    onOpenTask = onOpenTask,
                    modifier = Modifier.fillMaxWidth().background(OrreryTokens.Surface.page),
                    servingHost = servingHost,
                )
            }
        }
        pane?.takeIf { step == null }?.let { shown ->
            AnimatedVisibility(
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
        // A running thing's sheet stands over the dimmed conversation, which stays drawn under it (design.css
        // .sheet-scrim.rec.act); a design's, a contract's or an epic's takes the conversation's place.
        if (view != null) lastSheet.running = view.subject is SheetSubject.Running
        val sheetOpen = view != null || sheetDrawn
        val drawSheet: @Composable (Modifier) -> Unit = { sheetModifier ->
            PhoneSheet(
                view = view,
                animated = animated,
                onClose = { sheet = null },
                onUp = onUp,
                modifier = sheetModifier,
                onDrawn = { sheetDrawn = it },
            ) { subject -> SheetBody(subject, record, actions) }
        }
        if (sheetOpen && !lastSheet.running) {
            drawSheet(Modifier.weight(1f).fillMaxWidth())
        } else {
            Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
                Column(modifier = Modifier.fillMaxSize()) {
                    Box(modifier = Modifier.weight(1f).fillMaxWidth().clipToBounds()) {
                        if (held != null) {
                            ConversationView(
                                entries,
                                images = ConversationImages(client, session = sessionId),
                                listState = listState,
                                endRequests = endRequests,
                                history = history,
                                onFollowing = { atNewest = it },
                                footer = footer,
                                checks = stepRow?.checks.orEmpty(),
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
                    val ended = pane?.state.orEmpty() in ENDED_STATES || (pane == null && unlisted)
                    val endedEpic = if (step == null && ended) {
                        headEpics.steered.firstOrNull(::steersLive)
                    } else {
                        null
                    }
                    if (endedEpic != null) {
                        EndedBar(
                            client = client,
                            epic = endedEpic,
                            repository = headEpics.details[endedEpic.id]?.repository.orEmpty(),
                            lead = endedLead(endedEpic.slug),
                            onSteered = onSteered,
                            // The head drops the epic once it moves, and the bar with it, so its calls run in the screen's scope.
                            scope = scope,
                        )
                    } else if (!stepEnded && (step == null || stepRead)) {
                        ActivityLines(
                            lines = activity,
                            now = nowSeconds,
                            open = running?.id,
                            onOpen = openActivity,
                        )
                        // Sends the dock's text; [given] is a kept reply's id, or null for the sender to name one.
                        val sendDraft: (String, String?) -> SentMessage = { text, given ->
                            val sent = about?.let { aboutMessage(it.id, it.text, text) } ?: text
                            val after = held?.conversation?.items?.lastOrNull()
                            val answer = if (step != null) {
                                stepCalls.nudge(sent)
                                scope.launch { sentTexts = sentTexts + SentText(sent, after) }
                                // A nudge names no message id, so the dock watches no receipts for it.
                                SentMessage(id = "", queued = false)
                            } else {
                                sendToSession(
                                    sender = sender,
                                    client = client,
                                    scope = scope,
                                    text = sent,
                                    id = given,
                                    show = { promptId ->
                                        scope.launch { sentTexts = sentTexts + SentText(sent, after, promptId) }
                                    },
                                    hide = { promptId ->
                                        scope.launch { sentTexts = sentTexts.filterNot { it.promptId == promptId } }
                                    },
                                )
                            }
                            if (about != null) onClearAbout()
                            answer
                        }
                        Dock(
                            facts = dockFactsOf(
                                kind = if (step != null) DockKind.STEP else DockKind.SESSION,
                                name = pane?.cwd.orEmpty().trimEnd('/').substringAfterLast('/'),
                                pane = pane,
                                streamed = held,
                                reason = reason,
                                step = stepDock,
                            ),
                            nowSeconds = nowSeconds,
                            client = client,
                            draft = draft,
                            send = { text -> sendDraft(text, null) },
                            sendWithId = { text, id -> sendDraft(text, id) },
                            sessionId = sessionId,
                            queued = held?.queued.orEmpty(),
                            pending = held?.pending.orEmpty(),
                            stepCalls = if (step != null) stepCalls else null,
                            about = about?.let { "${it.id} ${it.text}" },
                            onClearAbout = onClearAbout,
                        )
                    }
                }
                if (sheetOpen) drawSheet(Modifier.fillMaxSize())
            }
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

// Whether the sheet last open on a conversation's screen was a running thing's.
private class LastSheet {
    var running = false
}
