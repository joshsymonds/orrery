package io.github.joshsymonds.orrery.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.api.HostEntry
import io.github.joshsymonds.orrery.api.HostStatus
import io.github.joshsymonds.orrery.api.ListChange
import io.github.joshsymonds.orrery.api.LiveStreams
import io.github.joshsymonds.orrery.api.LlmAccount
import io.github.joshsymonds.orrery.api.LlmRoutes
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.animationsOn
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.conflate
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.io.IOException

/** The fixed delay the inbox waits before it reads again after a read that did not answer. */
internal const val RETRY_DELAY_MILLIS = 5_000L

/** The fixed delay between the inbox's reads of Host.Status while it is started. */
internal const val TICK_MILLIS = 5_000L

/**
 * The inbox's state: the chip on, the search words (null while the search is closed), the folded projects, the projects
 * whose ended line is open, the conversations whose ended epics are open, the view (the inbox or the archived tree), and
 * the tree of the last read that answered. The caller keeps one above the screens it switches between, so all of it
 * survives opening a conversation and coming back.
 */
class PaneListState {
    internal var narrow by mutableStateOf(Narrow.NONE)
    internal var search by mutableStateOf<String?>(null)
    internal var folded by mutableStateOf(emptySet<String>())
    internal var endedOpen by mutableStateOf(emptySet<String>())
    internal var foldOpen by mutableStateOf(emptySet<String>())
    internal var view by mutableStateOf(TreeView.INBOX)
    internal var held: TreeData? = null

    /** Where the last answered read drew each conversation, null until the first answer. */
    internal var spots: Map<String, Placed>? = null

    /** The key of the entry the owner last opened from the inbox, which any later open replaces. */
    internal var opened: String? = null

    /** The conversation the open entry hold keeps drawn in its tree place, or null when no entry is held. */
    internal var heldKey: String? = null

    /** The conversations the owner moved by hand from the inbox since the last answer, which are not moves. */
    internal var handMoved: Set<String> = emptySet()

    /**
     * Takes [answer]'s spots as the last answer: its moves are the rows that moved since the last answer, less those the
     * owner moved by hand, and the first answer moves nothing. The open entry is held when this answer moves it out of
     * the tree, and stays held until the owner opens another entry. Returns the moves.
     */
    internal fun answered(answer: Map<String, Placed>): List<Moved> {
        val before = spots
        val moved = if (before == null) emptyList() else movesBetween(before, answer).filter { it.key !in handMoved }
        val open = opened
        val line = open?.let { answer[it]?.spot?.line }
        val away = line == RowLine.ENDED || line == RowLine.ARCHIVED
        val wasInTree = open != null && before?.get(open)?.spot?.line == RowLine.TREE
        heldKey = if (open != null && away && (wasInTree || heldKey == open)) open else null
        spots = answer
        handMoved = emptySet()
        return moved
    }

    internal fun toggleFolded(key: String) {
        folded = if (key in folded) folded - key else folded + key
    }

    internal fun toggleEnded(key: String) {
        endedOpen = if (key in endedOpen) endedOpen - key else endedOpen + key
    }

    internal fun toggleFold(key: String) {
        foldOpen = if (key in foldOpen) foldOpen - key else foldOpen + key
    }
}

/** A [PaneListState] that the composition remembers, for a caller that keeps none of its own. */
@Composable
internal fun rememberPaneListState(): PaneListState = remember { PaneListState() }

/**
 * What one read of the lists, the epics and their details, the contracts, the host, the designs and the hosts the host
 * status lists answered with, and the [records] of the designs that are not finished, by id, with the [recordKeys] each
 * was read on: a record is read again once its key moves. [lefts] are what each proposed contract still needs before it
 * can be accepted, by id, from Contracts.Get, with the [leftKeys] each was read on.
 */
internal class TreeData(
    val panes: List<Pane>,
    val archived: Set<String>,
    val epics: List<EpicRow>,
    val details: Map<String, EpicDetail>,
    val contracts: List<ContractRow>,
    val host: String,
    val designs: List<DesignRow> = emptyList(),
    val hosts: List<HostEntry> = emptyList(),
    val records: Map<String, DesignRecordRow> = emptyMap(),
    val recordKeys: Map<String, String> = emptyMap(),
    val lefts: Map<String, List<ContractLeftRow>> = emptyMap(),
    val leftKeys: Map<String, String> = emptyMap(),
)

/**
 * The inbox: the [InboxHead], round 6's phone head of the Orrery mark, Search, the Notices bell, Pools, Settings and
 * New; then, while search is open, its field; then the two chips and each project as a card, its conversations hanging
 * under it with what steers them, each conversation's ended epics folded under its row, and the project's ended line.
 * The chips narrow the tree, search narrows what the chips left, and a folded card says what waits in it. The foot
 * opens the archived tree and returns from it. A tap on a conversation calls [onOpenPane] with its pane. A tap on a
 * design's head, a contract, an epic, one of an epic's steps, or a design's running step whose conversation the tree draws
 * calls [onOpenSheet] with that conversation's pane and the thing as its phone sheet, so the conversation opens with the
 * thing held over it; one on its own row, with no conversation drawn, opens its page: [onOpenEpic], [onOpenContract] or
 * [onOpenDesign]. A tap on a project's name calls [onOpenProject] with its key. A long press on a conversation or an epic opens its sheet, where the owner
 * marks it seen, renames it or archives it, and a landed change reads the tree again; a landed archive also shows the [ArchiveToast]
 * at the foot, whose Undo reads the tree again. An answer that moved rows marks them in the tree and shows no toast.
 * New opens the Starter as a bottom sheet, and a start it answers opens that session through [onStartedSession]. The Hosts button opens the hosts view through [onOpenHosts],
 * and the Pools button the pools view through [onOpenPools]. The bell counts the unread alerts in the alert book of the
 * live streams, which the streams read as they open Inbox.Take, and opens the notices through [onOpenNotices]. Under the head, the usage band shows provider
 * quota or the legacy stored accounts; a tap on it opens the accounts sheet, whose Accounts and routes calls
 * [onOpenAccounts]. A Use on that sheet opens the confirm sheet, whose Make default sets the default account.
 *
 * Until the first answer the inbox says it is loading. A read that fails, the panes, a headless or archived list, or an
 * epic or its detail, shows that the server did not answer, and reads again after [RETRY_DELAY_MILLIS] or at once on
 * Try now. A failed contracts read keeps the contracts last read, and a failed host read keeps the host last read.
 *
 * While the inbox is at least started, it reads Host.Status every [TICK_MILLIS] once an answer has landed, and draws the
 * host and hosts it gives; when a host's reach changed, the three row lists are read again. While a [LiveStreams] is
 * provided, each list change it reports reads the row lists again. A row read keeps the epics, details, contracts and
 * host of the held answer, and its answer goes through the same move marks as a full read. A read that does not answer
 * keeps what is drawn and waits for the next change or tick, and it does not show the server did not answer. The reads
 * stop when the lifecycle drops below started, and start again when it is started again.
 */
@Composable
internal fun PaneListScreen(
    client: OrreryClient,
    onOpenPane: (Pane) -> Unit,
    onStartedSession: (String) -> Unit,
    onOpenSettings: () -> Unit,
    modifier: Modifier = Modifier,
    onOpenHosts: () -> Unit = {},
    onOpenPools: () -> Unit = {},
    onOpenNotices: () -> Unit = {},
    onOpenAccounts: () -> Unit = {},
    onOpenEpic: (String) -> Unit = {},
    onOpenProject: (String) -> Unit = {},
    onOpenContract: (String) -> Unit = {},
    onOpenSheet: (Pane, SheetSubject) -> Unit = { _, _ -> },
    onOpenDesign: (String) -> Unit = {},
    now: () -> Long = LocalUsageReadEnvironment.current.now,
    state: PaneListState = rememberPaneListState(),
) {
    val usage = rememberUsageReads(client, now)
    var usageOpen by remember(client) { mutableStateOf(false) }
    val quota by usage.quota.presentation
    val accounts = usage.accounts
    val eligible = usage.eligibleUse
    // A confirmation belongs to this controller, stored selection and verified links, not a display name.
    val links = quota.storedLinks()
    val defaults = quota.rows.filter { it.isDefault == true }.map { it.identity }.toSet()
    var useTarget by remember(client, accounts?.defaultAccount, eligible, links, defaults) { mutableStateOf<LlmAccount?>(null) }
    var useRefusal by remember(client, accounts?.defaultAccount, eligible, links, defaults) { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    var data by remember(client) { mutableStateOf<TreeData?>(null) }
    var failed by remember(client) { mutableStateOf(false) }
    // Whether this client's first answer has landed. A refresh the streams signal before it is that answer's read.
    var answered by remember(client) { mutableStateOf(false) }
    var generation by remember(client) { mutableIntStateOf(0) }
    var picking by remember { mutableStateOf(false) }
    var sheet by remember { mutableStateOf<SheetRow?>(null) }
    // The moves marked for Move.LAYOUT's length, by row key. A mark clears only while it is still the move that set it.
    var marking by remember { mutableStateOf(emptyMap<String, Moved>()) }
    val animated = animationsOn()
    val toast = rememberArchiveToast()
    // The reads take turns, so an answer that began earlier never lands after one that began later.
    val reads = remember(client) { Mutex() }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val live = LocalLiveStreams.current
    // The bell's count: the unread rows of the alert book the live streams keep, none when no streams are provided.
    val unread = live?.book?.rows?.collectAsState()?.value?.count { !it.read } ?: 0

    // Takes [read] as the answer the inbox draws: an answer that moved rows marks the moved rows, and shows no toast.
    val land: (TreeData) -> Unit = { read ->
        val moved = state.answered(spotsOfRead(read))
        // Reduced motion marks nothing; the rows still land where the answer put them.
        if (animated) {
            for (move in moved.filter { it.key != state.heldKey }) {
                marking = marking + (move.key to move)
                scope.launch {
                    delay(Move.LAYOUT.millis.toLong())
                    if (marking[move.key] === move) marking = marking - move.key
                }
            }
        }
        data = read
        state.held = read
        failed = false
        answered = true
    }

    LaunchedEffect(client, generation) {
        val read = reads.withLock { readTree(client, state.held, live) }
        if (read == null) {
            failed = true
            delay(RETRY_DELAY_MILLIS)
            generation++
        } else {
            land(read)
        }
    }

    LaunchedEffect(client, lifecycle, live) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            coroutineScope {
                // Changes that arrive while a read runs collapse into one read after it, so a burst is read once more, not once per change.
                launch {
                    live?.listChanges?.conflate()?.collect { change ->
                        // A refresh signalled before this client's first answer is covered by that answer, which reads after the streams start.
                        if (change == ListChange.Refresh && !answered) return@collect
                        reads.withLock {
                            state.held?.let { held -> readRows(client, held, live)?.let(land) }
                        }
                    }
                }
                while (true) {
                    delay(TICK_MILLIS)
                    reads.withLock {
                        // A tick keeps the held answer's epics, details and contracts, so it waits for the first answer.
                        val held = state.held ?: return@withLock
                        // A Host.Status read that fails keeps the host and hosts drawn, and the next tick reads again.
                        val status = try {
                            withContext(Dispatchers.IO) { client.host() }
                        } catch (error: IOException) {
                            return@withLock
                        }
                        val drawn = held.withHost(status?.host.orEmpty(), status?.hosts.orEmpty())
                        if (reachOf(drawn.hosts) != reachOf(held.hosts)) {
                            readRows(client, drawn, live)?.let(land)
                        } else if (drawn.host != held.host || drawn.hosts != held.hosts) {
                            land(drawn)
                        }
                    }
                }
            }
        }
    }

    BackHandler(enabled = state.search != null) { state.search = null }

    // Once a snapshot has arrived, even a complete empty inventory supersedes field 1.
    val at = now()
    val legacy = accounts?.takeIf { quota.revision == null && it.accounts.isNotEmpty() }
        ?.let { usageRows(it.accounts, it.defaultAccount, usage.readings.orEmpty(), at) }
    val showQuota = quota.revision != null || (quota.readFailed && legacy == null)
    val spend = usage.spend?.let { spendTotals(it, accounts?.routes ?: LlmRoutes("", emptyList(), emptyList())) }

    Box(modifier = modifier.fillMaxSize()) {
        Column(modifier = Modifier.fillMaxSize()) {
            InboxHead(
                unread = unread,
                onSearch = { state.search = state.search ?: "" },
                onNotices = onOpenNotices,
                onHosts = onOpenHosts,
                onPools = onOpenPools,
                onSettings = onOpenSettings,
                onNew = { picking = true },
            )
            if (showQuota) {
                SnapshotQuotaViews.Band(quota, spend, onOpen = { usageOpen = true })
            } else if (legacy != null) {
                UsageBand(legacy, spend, at, onOpen = { usageOpen = true }, unavailable = quota.readFailed)
            }
            state.search?.let { words ->
                SearchField(
                    words = words,
                    onWords = { state.search = it },
                    onClear = { state.search = null },
                    modifier = Modifier.padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.four),
                )
            }
            if (picking) {
                PickerPanel(
                    client = client,
                    onStarted = { sessionId ->
                        picking = false
                        onStartedSession(sessionId)
                    },
                    onClose = { picking = false },
                )
            }
            sheet?.let { row ->
                val rowKey = (row as? SheetRow.Conversation)?.let { convoKeyOf(it.pane) }.orEmpty()
                InboxSheet(
                    row = row,
                    client = client,
                    onArchived = { title, kind, id -> toast.showArchive(title, kind, id, rowKey) },
                    onLanded = {
                        // A row the owner archived or marked here is not a move: the next answer leaves it out.
                        (row as? SheetRow.Conversation)?.let { state.handMoved = state.handMoved + convoKeyOf(it.pane) }
                        sheet = null
                        generation++
                    },
                    onRenamed = { title ->
                        // The row draws the new title at once; the read after it takes the title the server holds.
                        data = data?.renamed(rowKey, title)
                        sheet = null
                        generation++
                    },
                    onClose = { sheet = null },
                )
            }
            val loaded = data
            when {
                failed -> DidNotAnswer(onTryNow = { generation++ })
                loaded == null -> Text(
                    "loading…",
                    color = OrreryTokens.Ink.three,
                    modifier = Modifier.padding(OrreryTokens.Space.sixteen),
                )
                else -> InboxBody(
                    data = loaded,
                    state = state,
                    marking = marking,
                    now = now(),
                    opener = TreeOpener(onOpenPane, onOpenSheet, onOpenEpic, onOpenContract, onOpenDesign),
                    onOpenProject = onOpenProject,
                    onNew = { picking = true },
                    onLongPress = { sheet = it },
                )
            }
        }
        if (usageOpen) {
            val close = { usageOpen = false }
            val openAccounts = {
                close()
                onOpenAccounts()
            }
            val confirm: (LlmAccount) -> Unit = { account ->
                close()
                useRefusal = null
                useTarget = eligible[account.id]
            }
            if (showQuota) {
                SnapshotQuotaViews.Sheet(quota, eligible, close, openAccounts, confirm, accounts)
            } else if (legacy != null) {
                UsageSheet(legacy, at, close, openAccounts, { confirm(it.account) }, unavailable = quota.readFailed)
            } else {
                LaunchedEffect(Unit) { close() }
            }
        }
        val target = useTarget
        if (target != null) {
            UsageConfirmSheet(
                target = target,
                refusal = useRefusal,
                onCancel = {
                    useTarget = null
                    useRefusal = null
                },
                onMakeDefault = {
                    scope.launch {
                        val refusal = withContext(Dispatchers.IO) { useAccount(client, target.id) }
                        if (refusal == null) {
                            useTarget = null
                            useRefusal = null
                        } else {
                            useRefusal = refusal
                        }
                        usage.read()
                    }
                },
            )
        }
        ArchiveToast(
            state = toast,
            client = client,
            onUndone = { generation++ },
            modifier = Modifier.align(Alignment.BottomCenter),
            // The rows an Undo brings back are the owner's doing, not moves: the read after the Undo does not notice them.
            onRowsBack = { keys -> state.handMoved = state.handMoved + keys },
        )
    }
}

/**
 * Reads the lists, every live epic's detail, the contracts, the host status and the designs. Null when a list or an epic
 * did not answer. A contracts read that fails keeps the contracts of [held], a host read that fails keeps the host and
 * the hosts of [held], and a designs read that fails keeps the designs of [held].
 */
internal suspend fun readTree(
    client: OrreryClient,
    held: TreeData?,
    live: LiveStreams? = null,
): TreeData? = withContext(Dispatchers.IO) {
    try {
        val rows = readRowLists(client, live)
        val epics = client.epics()
        val details = detailsOf(client, epics)
        val contracts = try {
            client.contracts()
        } catch (error: IOException) {
            held?.contracts ?: emptyList()
        }
        // One host status read gives the serving host and the hosts it lists; a failed read keeps both of [held].
        val status = try {
            client.host()
        } catch (error: IOException) {
            held?.let { HostStatus(it.host, emptyList(), it.hosts) }
        }
        val designs = try {
            client.designs()
        } catch (error: IOException) {
            held?.designs ?: emptyList()
        }
        val records = readRecords(client, designs, rows.panes, held)
        val lefts = readLefts(client, contracts, held)
        TreeData(
            rows.panes,
            rows.archived,
            epics,
            details,
            contracts,
            status?.host.orEmpty(),
            designs,
            status?.hosts.orEmpty(),
            records.records,
            records.keys,
            lefts.records,
            lefts.keys,
        )
    } catch (error: IOException) {
        null
    }
}

/**
 * Reads only the three row lists, and keeps the epics, details, contracts, host, hosts and designs of [held]. A design
 * whose conversation's row changed has its record read again. Null when a list did not answer.
 */
private suspend fun readRows(client: OrreryClient, held: TreeData, live: LiveStreams?): TreeData? = withContext(Dispatchers.IO) {
    try {
        val rows = readRowLists(client, live)
        val records = readRecords(client, held.designs, rows.panes, held)
        TreeData(
            rows.panes,
            rows.archived,
            held.epics,
            held.details,
            held.contracts,
            held.host,
            held.designs,
            held.hosts,
            records.records,
            records.keys,
            held.lefts,
            held.leftKeys,
        )
    } catch (error: IOException) {
        null
    }
}

/** What a read holds of each of some things, by id, with the key each was read on. */
private class Records<T>(val records: Map<String, T>, val keys: Map<String, String>)

/**
 * The key a design's record is read again on: its listing as Designs.List gives it, and when the row of its conversation
 * last changed. A new step, a step's end, a question asked or answered each reaches the design's conversation, so its row
 * changes then; a change of a contract or an epic changes the listing.
 */
internal fun designReadKey(design: DesignRow, panes: List<Pane>): String {
    val row = conversationOfDesign(design.conversation, panes)
    return "$design|${row?.changed ?: 0L}"
}

/**
 * The records of each design that is not finished, each read at once: the record [held] has when its key has not moved,
 * else a new read of Designs.Get. A read that fails keeps the record [held] has, with no key, so the next read tries it
 * again; a design Designs.Get does not have holds none.
 */
private suspend fun readRecords(
    client: OrreryClient,
    designs: List<DesignRow>,
    panes: List<Pane>,
    held: TreeData?,
): Records<DesignRecordRow> = coroutineScope {
    val reads = designs.filter { readsRecord(it) }.map { design ->
        val key = designReadKey(design, panes)
        val kept = held?.records?.get(design.id)
        async(Dispatchers.IO) {
            if (kept != null && held.recordKeys[design.id] == key) {
                Triple(design.id, kept, key)
            } else {
                try {
                    client.design(design.id)?.let { Triple(design.id, it, key) }
                } catch (error: IOException) {
                    kept?.let { Triple(design.id, it, "") }
                }
            }
        }
    }
    val read = reads.awaitAll().filterNotNull()
    Records(read.associate { it.first to it.second }, read.associate { it.first to it.third })
}

/**
 * What each proposed contract still needs before it can be accepted, each read at once from Contracts.Get: what [held]
 * has when the contract's version and change have not moved, else a new read. A read that fails keeps what [held] has,
 * with no key, so the next read tries it again; a contract Contracts.Get does not have holds nothing.
 */
private suspend fun readLefts(client: OrreryClient, contracts: List<ContractRow>, held: TreeData?): Records<List<ContractLeftRow>> =
    coroutineScope {
        val reads = contracts.filter { it.state == "proposed" }.map { contract ->
            val key = "${contract.version}|${contract.changed}"
            val kept = held?.lefts?.get(contract.id)
            async(Dispatchers.IO) {
                if (kept != null && held.leftKeys[contract.id] == key) {
                    Triple(contract.id, kept, key)
                } else {
                    try {
                        client.contract(contract.id)?.let { Triple(contract.id, it.stage.left, key) }
                    } catch (error: IOException) {
                        kept?.let { Triple(contract.id, it, "") }
                    }
                }
            }
        }
        val read = reads.awaitAll().filterNotNull()
        Records(read.associate { it.first to it.second }, read.associate { it.first to it.third })
    }

/**
 * The rows the three lists answered with: the panes with their sessions' ended marks and context, and the archived
 * sessions.
 */
private class RowLists(val panes: List<Pane>, val archived: Set<String>)

/** Reads the panes, the headless sessions and the session marks. Throws [IOException] when one of them did not answer. */
private fun readRowLists(client: OrreryClient, live: LiveStreams?): RowLists {
    val tmux = client.panes()
    val headless = client.headless()
    val list = client.sessionList()
    // The seq this list reflects is the newest the streams resume their events from.
    live?.sessionsListed(list.seq)
    val marks = list.marks
    val byId = marks.associateBy { it.id }
    val panes = tmux.map { pane ->
        byId[pane.orreryId]?.let {
            pane.copy(
                ended = it.ended,
                endedAt = it.endedAt,
                started = it.started,
                conversationSummary = pane.conversationSummary.ifEmpty { it.conversationSummary },
                context = it.context,
            )
        } ?: pane
    } + headless
    val archived = marks.filter { it.archived }.map { it.id }.toSet()
    return RowLists(panes, archived)
}

/** Where a read draws each conversation, in the inbox and in the archived view, without the open entry's hold. */
private fun spotsOfRead(data: TreeData): Map<String, Placed> = spotsOf(
    inboxTree(
        data.panes,
        data.archived,
        data.epics,
        data.details,
        data.contracts,
        data.host,
        TreeView.INBOX,
        data.designs,
        data.hosts,
        data.records,
        data.lefts,
    ),
    inboxTree(
        data.panes,
        data.archived,
        data.epics,
        data.details,
        data.contracts,
        data.host,
        TreeView.ARCHIVED,
        data.designs,
        data.hosts,
        data.records,
        data.lefts,
    ),
)

/**
 * The read with [held]'s conversation drawn in its tree place: unarchived and not ended, as it was before the answer
 * moved it out of the tree. The read itself is not changed.
 */
private fun TreeData.holding(held: String?): TreeData {
    val pane = held?.let { key -> panes.firstOrNull { convoKeyOf(it) == key } } ?: return this
    return TreeData(
        panes = panes.map { if (it === pane) it.copy(ended = false, archived = false) else it },
        archived = archived - pane.orreryId,
        epics = epics,
        details = details,
        contracts = contracts,
        host = host,
        designs = designs,
        hosts = hosts,
        records = records,
        recordKeys = recordKeys,
        lefts = lefts,
        leftKeys = leftKeys,
    )
}

/**
 * The read with the conversation keyed [key] titled [title], as the owner renamed it. The next read replaces it with the
 * title the server holds.
 */
private fun TreeData.renamed(key: String, title: String): TreeData = TreeData(
    panes = panes.map { if (convoKeyOf(it) == key) it.copy(label = title) else it },
    archived = archived,
    epics = epics,
    details = details,
    contracts = contracts,
    host = host,
    designs = designs,
    hosts = hosts,
    records = records,
    recordKeys = recordKeys,
    lefts = lefts,
    leftKeys = leftKeys,
)

/** The read with its [host] and [hosts] as given, the rest as it is: what a Host.Status tick draws. */
private fun TreeData.withHost(host: String, hosts: List<HostEntry>): TreeData = TreeData(
    panes = panes,
    archived = archived,
    epics = epics,
    details = details,
    contracts = contracts,
    host = host,
    designs = designs,
    hosts = hosts,
    records = records,
    recordKeys = recordKeys,
    lefts = lefts,
    leftKeys = leftKeys,
)

/** Each host's reach by its name, which a tick compares to tell that a host's reach changed. */
private fun reachOf(hosts: List<HostEntry>): Map<String, Boolean> = hosts.associate { it.name to it.reachable }

/**
 * Whether a row drawn at [spot] is drawn on the screen now: a tree row in the inbox, a row behind an open ended line in
 * the inbox, or an archived row in the archived view.
 */
private fun drawnAt(spot: Spot, state: PaneListState): Boolean = when (spot.line) {
    RowLine.TREE -> state.view == TreeView.INBOX
    RowLine.ENDED -> state.view == TreeView.INBOX && spot.project in state.endedOpen
    RowLine.ARCHIVED -> state.view == TreeView.ARCHIVED
}

/** The detail of every live epic, each read at once. A detail whose read fails fails the whole read. */
private suspend fun detailsOf(client: OrreryClient, epics: List<EpicRow>): Map<String, EpicDetail> = coroutineScope {
    val reads = epics.filter { it.live }.map { epic ->
        async(Dispatchers.IO) { client.epic(epic.id)?.let { epic.id to it } }
    }
    reads.awaitAll().filterNotNull().toMap()
}

/**
 * The tree as the inbox draws it, or as the archived view draws it: the chips, the cards, the nothing-running line when the
 * inbox has no project, and the foot that switches between the two views.
 */
@Composable
private fun InboxBody(
    data: TreeData,
    state: PaneListState,
    marking: Map<String, Moved>,
    now: Long,
    opener: TreeOpener,
    onOpenProject: (String) -> Unit,
    onNew: () -> Unit,
    onLongPress: (SheetRow) -> Unit,
) {
    val projects = remember(data, state.view, state.heldKey, now) {
        val drawn = if (state.view == TreeView.INBOX) data.holding(state.heldKey) else data
        inboxTree(
            drawn.panes,
            drawn.archived,
            drawn.epics,
            drawn.details,
            drawn.contracts,
            drawn.host,
            state.view,
            drawn.designs,
            drawn.hosts,
            drawn.records,
            drawn.lefts,
            nowSeconds = now,
        )
    }
    // The rows and ended lines drawn with a mark: a move lands in a place drawn here, or behind a shut ended line.
    val markedRows = marking.values.filter { drawnAt(it.to, state) }.mapTo(HashSet()) { it.key }
    val markedLines = marking.values
        .filter { it.to.line == RowLine.ENDED && state.view == TreeView.INBOX && it.to.project !in state.endedOpen }
        .mapTo(HashSet()) { it.to.project }
    val query = state.search.orEmpty()
    val counts = remember(projects) { countsOf(projects) }
    val waitingOf = remember(projects) { projects.associate { it.key to projectWaiting(it) } }
    // A chip that has nothing left to narrow to is not drawn, so it is not on either: the tree shows whole.
    val chip = when (state.narrow) {
        Narrow.WAITING -> if (counts.waiting > 0) Narrow.WAITING else Narrow.NONE
        Narrow.NEW -> if (counts.fresh > 0) Narrow.NEW else Narrow.NONE
        Narrow.NONE -> Narrow.NONE
    }
    val shown = remember(projects, chip, query) {
        narrow(projects, chip).let { if (query.isBlank()) it else search(it, query) }
    }
    val epicOfStep = remember(data) { epicOfStepOf(data) }
    val onOpen: (String) -> Unit = { key ->
        state.opened = key
        treeOpeningOf(key, projects, epicOfStep)?.let(opener::open)
    }

    Column(modifier = Modifier.fillMaxSize()) {
        if (projects.isEmpty() && query.isBlank()) {
            // The archived view with nothing archived draws no words, as the web does; only the inbox says nothing runs.
            if (state.view == TreeView.INBOX) NothingRunning(onNew = onNew)
        } else {
            LazyColumn(modifier = Modifier.weight(1f)) {
                item(key = "chips") {
                    InboxChips(
                        counts = counts,
                        narrow = chip,
                        onNarrow = { state.narrow = it },
                        modifier = Modifier.padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.four),
                    )
                }
                if (query.isNotBlank() && shown.isEmpty()) {
                    item(key = "no-match") { NothingMatches(words = query) }
                }
                items(shown, key = { it.key }) { project ->
                    ProjectCard(
                        project = project,
                        folded = project.key in state.folded,
                        waiting = waitingOf[project.key] ?: 0,
                        endedOpen = project.key in state.endedOpen,
                        onFold = { state.toggleFolded(project.key) },
                        onEnded = { state.toggleEnded(project.key) },
                        foldOpen = state.foldOpen,
                        onConvoFold = { state.toggleFold(it) },
                        convo = { convo, open, onFold ->
                            ConvoRowItem(
                                convo = convo,
                                now = now,
                                foldOpen = open,
                                onFold = onFold,
                                onOpen = onOpen,
                                onLongPress = onLongPress,
                                moving = convo.key in markedRows,
                            )
                        },
                        modifier = Modifier.padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.four),
                        onOpenProject = onOpenProject,
                        endedMoving = project.key in markedLines,
                        nowSeconds = now,
                    )
                }
            }
        }
        ViewFoot(view = state.view, onView = { state.view = it })
    }
}

/** The foot of the inbox: Archived opens the archived tree, and Back to the inbox returns from it. */
@Composable
private fun ViewFoot(view: TreeView, onView: (TreeView) -> Unit) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.four),
    ) {
        when (view) {
            TreeView.INBOX -> TextButton(
                onClick = { onView(TreeView.ARCHIVED) },
                modifier = Modifier.testTag("open-archived"),
            ) {
                Text("Archived")
            }
            TreeView.ARCHIVED -> TextButton(
                onClick = { onView(TreeView.INBOX) },
                modifier = Modifier.testTag("back-to-inbox"),
            ) {
                Text("Back to the inbox")
            }
        }
    }
}

/** The epic of each running step of the read's epics, by the step's id. */
internal fun epicOfStepOf(data: TreeData): Map<String, String> =
    data.epics.flatMap { epic -> epic.runningSteps.map { step -> step.id to epic.id } }.toMap()

/**
 * What a press in the tree opens: a conversation through [onOpenPane], a thing over its conversation through
 * [onOpenSheet], and a thing on its own row through its page's opener.
 */
internal class TreeOpener(
    private val onOpenPane: (Pane) -> Unit,
    private val onOpenSheet: (Pane, SheetSubject) -> Unit,
    private val onOpenEpic: (String) -> Unit,
    private val onOpenContract: (String) -> Unit,
    private val onOpenDesign: (String) -> Unit,
) {
    fun open(opening: TreeOpening) {
        when (opening) {
            is TreeOpening.Conversation -> onOpenPane(opening.pane)
            is TreeOpening.Sheet -> onOpenSheet(opening.pane, opening.subject)
            is TreeOpening.Epic -> onOpenEpic(opening.id)
            is TreeOpening.Contract -> onOpenContract(opening.id)
            is TreeOpening.Design -> onOpenDesign(opening.id)
        }
    }
}

/** The empty inbox: nothing is running, and New starts a session. */
@Composable
private fun NothingRunning(onNew: () -> Unit) {
    Column(
        modifier = Modifier.fillMaxWidth().padding(OrreryTokens.Space.sixteen),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Text("Nothing is running.", style = OrreryTokens.Type.body, color = OrreryTokens.Ink.three)
        Text(
            "Start a session in a directory and it shows here, grouped by that directory.",
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.three,
        )
        TextButton(onClick = onNew, modifier = Modifier.testTag("empty-new")) {
            Text("New")
        }
    }
}

/**
 * The search field under the head: the words typed, a placeholder that names what search finds, and Clear, which empties
 * the field and closes it. The field takes focus when it opens.
 */
@Composable
private fun SearchField(words: String, onWords: (String) -> Unit, onClear: () -> Unit, modifier: Modifier) {
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { focus.requestFocus() }
    val shape = RoundedCornerShape(OrreryTokens.Radius.two)
    Row(
        modifier = modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        BasicTextField(
            value = words,
            onValueChange = onWords,
            modifier = Modifier
                .weight(1f)
                .focusRequester(focus)
                .testTag("search-field")
                .semantics { contentDescription = SEARCH_LABEL }
                .background(OrreryTokens.Surface.well, shape)
                .border(OrreryTokens.Size.hairline, OrreryTokens.Line.firm, shape),
            textStyle = OrreryTokens.Type.body.copy(color = OrreryTokens.Ink.one),
            cursorBrush = SolidColor(OrreryTokens.Role.focus),
            singleLine = true,
            decorationBox = { inner ->
                Box(
                    modifier = Modifier.padding(
                        horizontal = OrreryTokens.Space.twelve,
                        vertical = OrreryTokens.Space.eight,
                    ),
                ) {
                    if (words.isEmpty()) {
                        Text(SEARCH_LABEL, color = OrreryTokens.Ink.three, style = OrreryTokens.Type.body)
                    }
                    inner()
                }
            },
        )
        TextButton(onClick = onClear, modifier = Modifier.testTag("clear-search")) {
            Text("Clear")
        }
    }
}

/** The search found no project: the words searched, and what search looks at. */
@Composable
private fun NothingMatches(words: String) {
    Column(
        modifier = Modifier.fillMaxWidth().padding(OrreryTokens.Space.sixteen),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Text("Nothing matches “$words”.", style = OrreryTokens.Type.body, color = OrreryTokens.Ink.three)
        Text(
            "Search looks at titles, directories, hosts, states, and the names of Changes and contracts.",
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.three,
        )
    }
}

/** The inbox's error state: the server did not answer, the inbox is trying again, and Try now reads at once. */
@Composable
private fun DidNotAnswer(onTryNow: () -> Unit) {
    Column(
        modifier = Modifier.fillMaxWidth().padding(OrreryTokens.Space.sixteen),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        Text("The server did not answer.", style = OrreryTokens.Type.body, color = OrreryTokens.Role.bad)
        Text("Trying again…", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
        TextButton(onClick = onTryNow, modifier = Modifier.testTag("try-now")) {
            Text("Try now")
        }
    }
}
