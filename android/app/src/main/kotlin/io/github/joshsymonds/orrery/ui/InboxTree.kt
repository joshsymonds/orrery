package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.api.HostEntry
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.reachableOf

/**
 * A thing drawn under a conversation's row or on its own row: a listed epic, or a contract that no drawn epic carries.
 * [host] is the host the thing runs on, named by its row or its work card; empty when none is known.
 */
internal sealed interface Hung {
    val key: String
    val host: String
}

/**
 * A listed epic hung under its conversation. [detail] is its loaded detail, null until it loads; [contract] is the
 * contract of its id when Contracts.List holds one, drawn with the epic. Its host is the epic's own, with an empty one
 * read as the serving host when the tree is placed. [hosts] is the host status the tree was read with, which says
 * whether the epic's host and the hosts of its steps answer. [left] is what Contracts.Get says that contract still
 * needs before it can be accepted, null when it was not read.
 */
internal data class EpicNode(
    val epic: EpicRow,
    val detail: EpicDetail?,
    val contract: ContractRow?,
    val hosts: List<HostEntry> = emptyList(),
    val left: List<ContractLeftRow>? = null,
) : Hung {
    override val key: String = "epic:${epic.id}"
    override val host: String get() = epic.host
}

/**
 * A contract hung under the conversation that wrote it, or on its own row, on the host of that conversation. [left] is
 * what Contracts.Get says it still needs before it can be accepted, null when it was not read.
 */
internal data class ContractNode(
    val contract: ContractRow,
    override val host: String = "",
    val left: List<ContractLeftRow>? = null,
) : Hung {
    override val key: String = "contract:${contract.id}"
}

/**
 * A design drawn in the tree: its [design] row, the [kids] hung under it, and its [record] from Designs.Get when the
 * inbox holds it, which says what it asks and what of its stage runs. Not a [Hung]: a design is a block of its own, not
 * a row that hangs under a conversation.
 */
internal data class DesignBlock(val design: DesignRow, val kids: List<Hung>, val record: DesignRecordRow? = null) {
    val key: String = "design:${design.id}"
}

/**
 * One row of a project. [pane] is the conversation's pane or headless session, null for the own row of a thing or a
 * design with no drawn conversation, which holds just that thing or that design. [hung] is what hangs under the row.
 * [folded] is the ended epics of a conversation in the tree, newest first, which fold under the row; a conversation
 * behind the ended line keeps its ended epics in [hung] and has none folded. [designs] are the design blocks drawn on
 * the row, none by default. [presence] is the presence of the host the pane runs on, with the pane's own unreachable flag,
 * at the clock the tree was placed at; null for an own row, which has no pane.
 */
internal data class Convo(
    val key: String,
    val pane: Pane?,
    val hung: List<Hung>,
    val folded: List<EpicNode>,
    val designs: List<DesignBlock> = emptyList(),
    val presence: HostPresence? = null,
)

/** What hangs under a row: its own hung things, then the kids of each design block drawn on it. */
internal val Convo.allHung: List<Hung> get() = hung + designs.flatMap { it.kids }

/**
 * A card of the tree: [convos] in the tree's order, and [ended] behind its ended line, newest ended first. [dir] is the
 * absolute directory, empty for a repository card and the No directory card; [path] is the directory with home as ~.
 * [presence] is the presence of [host] at the clock the tree was placed at, which the card's head draws.
 */
internal data class Project(
    val key: String,
    val dir: String,
    val name: String,
    val path: String,
    val host: String,
    val convos: List<Convo>,
    val ended: List<Convo>,
    val presence: HostPresence? = null,
)

/** The inbox lists what is not archived; the archived view lists what is. */
internal enum class TreeView { INBOX, ARCHIVED }

/** A row is unseen while its newest reply is after the owner last saw it. */
internal fun Pane.unread(): Boolean = newestReply > seen

private const val SHELL_SESSION_PREFIX = "_orrery-shell-"
private const val STATE_WAITING = "waiting"
private const val CONTRACT_PROPOSED = "proposed"
private const val CONTRACT_ACCEPTED = "accepted"
private const val NO_DIRECTORY_KEY = "nodir"
private const val NO_DIRECTORY_NAME = "No directory"
private val HOME_PARENTS = setOf("home", "Users")
private val WORKTREE_SUFFIXES = listOf(".worktrees", "-worktrees")
private val HEX_SUFFIX = Regex("-[0-9a-f]{7}$")

/** The key a conversation is drawn and named by: its headless session's id, or its tmux pane's host and id. */
internal fun convoKeyOf(pane: Pane): String =
    if (pane.headless) "session:${pane.id}" else "pane:${pane.host}:${pane.id}"

/** The id epics, contracts and designs name a conversation by: its headless session's id, or its tmux pane's orrery id. */
internal fun conversationIdOf(pane: Pane): String = if (pane.headless) pane.id else pane.orreryId

/** A conversation: a tmux pane or a headless session, with the id that epics and contracts name it by, and its host's presence. */
private class Conversation(val pane: Pane, val archived: Boolean, val place: CardPlace, val presence: HostPresence) {
    val id: String = conversationIdOf(pane)
    val key: String = convoKeyOf(pane)
}

/**
 * Where a card sits: its key, absolute directory, name, shown path, and its host, which the card names on its heading.
 * [noDirectory] marks the No directory card, which sorts last.
 */
private data class CardPlace(
    val key: String,
    val dir: String,
    val name: String,
    val path: String,
    val host: String,
    val noDirectory: Boolean = false,
)

/** One row being built: its place, its key within the place, and what hangs under it. */
private class Slot(
    val place: CardPlace,
    val key: String,
    val pane: Pane?,
    val ended: Boolean,
    val presence: HostPresence? = null,
) {
    val hung = mutableListOf<Hung>()
    val folded = mutableListOf<EpicNode>()
    val designs = mutableListOf<DesignBlock>()

    fun toConvo(): Convo =
        Convo(key, pane, hung.toList(), folded.sortedByDescending { it.epic.changed }, designs.toList(), presence)
}

/** A card of a tree with the mark that sorts the No directory card last. */
private class Card(val project: Project, val noDirectory: Boolean)

/** The rows of a tree, keyed by the card they sit in, whether they are ended, and their key. */
private class Slots {
    private val rows = LinkedHashMap<Triple<Boolean, String, String>, Slot>()

    fun conversation(conversation: Conversation, ended: Boolean): Slot =
        rows.getOrPut(Triple(ended, conversation.place.key, conversation.key)) {
            Slot(conversation.place, conversation.key, conversation.pane, ended, conversation.presence)
        }

    /** The own row of a thing with no drawn conversation: keyed by the thing's key, it holds just that thing. */
    fun own(place: CardPlace, hung: Hung, ended: Boolean) {
        rows.getOrPut(Triple(ended, place.key, hung.key)) { Slot(place, hung.key, null, ended) }.hung.add(hung)
    }

    /** The own row of a design with no drawn conversation: keyed design:<id>, it holds just that design. */
    fun ownDesign(place: CardPlace, block: DesignBlock, ended: Boolean) {
        rows.getOrPut(Triple(ended, place.key, block.key)) { Slot(place, block.key, null, ended) }.designs.add(block)
    }

    fun projects(): List<Project> {
        val cards = rows.values.groupBy { it.place.key }.values.map { slots ->
            val place = slots.first().place
            val convos = treeOrder(slots.filterNot { it.ended }.map { it.toConvo() })
            val ended = slots.filter { it.ended }.map { it.toConvo() }
                .sortedWith(compareByDescending<Convo> { endedAtOf(it) }.thenBy { it.key })
            Card(Project(place.key, place.dir, place.name, place.path, place.host, convos, ended), place.noDirectory)
        }
        return cards
            .sortedWith(
                compareBy<Card> { it.noDirectory }
                    .thenBy { it.project.name.lowercase() }
                    .thenBy { it.project.path }
                    .thenBy { it.project.host }
                    .thenBy { it.project.key },
            )
            .map { it.project }
    }
}

/**
 * The lookups every placement reads: the conversations by id, the listed epics and contracts, the serving host, and the
 * host status whose reach each epic carries.
 */
private class Index(
    val host: String,
    val details: Map<String, EpicDetail>,
    val epics: List<EpicRow>,
    val contracts: List<ContractRow>,
    val conversations: List<Conversation>,
    val hosts: List<HostEntry>,
    private val lefts: Map<String, List<ContractLeftRow>>,
) {
    /** The No directory card on the serving host, where a design with nothing else to place it by sits. */
    val noDirectory: CardPlace = CardPlace("$host|$NO_DIRECTORY_KEY", "", NO_DIRECTORY_NAME, "", host, noDirectory = true)

    private val byId: Map<String, Conversation> = conversations.filter { it.id.isNotEmpty() }.associateBy { it.id }
    private val contractsById: Map<String, ContractRow> = contracts.associateBy { it.id }
    private val listedIds: Set<String> = epics.map { it.id }.toSet()

    /** The contracts shown: proposed, or accepted while no listed epic has the id. Set-aside ones never show. */
    val shownContracts: List<ContractRow> = contracts.filter {
        it.state == CONTRACT_PROPOSED || (it.state == CONTRACT_ACCEPTED && it.id !in listedIds)
    }

    /** The conversation an id names, or null when none does; an empty id names none. */
    fun target(id: String): Conversation? = byId[id]

    /** The conversation an id names when a view draws it: archived for the archived view, unarchived for the inbox. */
    fun drawnTarget(id: String, archived: Boolean): Conversation? = target(id)?.takeIf { it.archived == archived }

    fun node(epic: EpicRow): EpicNode {
        val proposed = contractsById[epic.id]?.takeIf { it.state == CONTRACT_PROPOSED }
        return EpicNode(epic, details[epic.id], proposed, hosts, proposed?.let { lefts[it.id] })
    }

    /** The host a contract runs on: its conversation's when one is listed, else the serving host. */
    fun hostOfContract(contract: ContractRow): String =
        target(contract.conversation)?.pane?.host?.ifEmpty { host } ?: host

    fun contractNode(contract: ContractRow): ContractNode =
        ContractNode(contract, hostOfContract(contract), lefts[contract.id])

    /** An epic's card is on its own host, which [inboxTree] has read the serving host into when the epic had none. */
    fun placeOfEpic(epic: EpicRow): CardPlace =
        if (epic.path.startsWith("/")) {
            placeOfDirectory(epic.path, epic.host)
        } else {
            placeOfRepository(epic.repository, epic.host)
        }

    fun placeOfContract(contract: ContractRow): CardPlace {
        val hosted = hostOfContract(contract)
        return if (contract.repository.startsWith("/")) {
            placeOfDirectory(contract.repository, hosted)
        } else {
            placeOfRepository(contract.repository, hosted)
        }
    }
}

/**
 * A thing one view draws: its [hung] node, its [place], whether it has [ended], and the conversation row it hangs under,
 * null when the view draws no conversation it names.
 */
private class Item(val hung: Hung, val place: CardPlace, val ended: Boolean, val row: Conversation?)

/**
 * A design a view draws: its [block], the conversation row it sits on (null for its own row), the [kids] it takes, and
 * the [place] its own row sits in.
 */
private class PlannedDesign(val block: DesignBlock, val row: Conversation?, val kids: List<Item>, val place: CardPlace)

/**
 * Places each conversation and what hangs under it in the inbox: live work and the ended line. An epic or contract whose
 * conversation is not listed, or is archived, draws on its own row in its project. Each conversation draws in one row,
 * behind the ended line when serve marks it ended and in the tree otherwise.
 */
private fun placeInbox(index: Index, slots: Slots, designs: List<DesignRow>, records: Map<String, DesignRecordRow>) {
    // An ended epic carrying a proposed contract stays in the tree: the contract's ask is live work.
    val proposedIds = index.shownContracts.filter { it.state == CONTRACT_PROPOSED }.map { it.id }.toSet()
    val liveShown = index.epics.filter { !it.archived && (it.live || it.id in proposedIds) }
    val endedShown = index.epics.filter { !it.archived && !it.live && it.id !in proposedIds }
    val carried = (liveShown + endedShown).map { it.id }.toSet()
    val contractItems = index.shownContracts.filterNot { it.id in carried }

    // Serve decides the ended line: an archived conversation draws only in the archived view, and one serve marks ended
    // draws behind its project's ended line.
    val behind = index.conversations.filter { !it.archived && it.pane.ended }.toSet()
    val inTree = index.conversations.filter { !it.archived && it !in behind }
    for (conversation in inTree) slots.conversation(conversation, ended = false)
    for (conversation in behind) slots.conversation(conversation, ended = true)

    val items = buildList {
        for (epic in liveShown) {
            add(Item(index.node(epic), index.placeOfEpic(epic), ended = false, row = index.drawnTarget(epic.steering, false)))
        }
        for (epic in endedShown) {
            add(Item(index.node(epic), index.placeOfEpic(epic), ended = true, row = index.drawnTarget(epic.steering, false)))
        }
        for (contract in contractItems) {
            add(
                Item(
                    index.contractNode(contract),
                    index.placeOfContract(contract),
                    ended = false,
                    row = index.drawnTarget(contract.conversation, false),
                ),
            )
        }
    }
    val planned = planDesigns(index, items, designs, records, inbox = true)
    placeItems(slots, items, takenKeys(planned), behind)
    placeDesigns(slots, planned, behind)
}

/**
 * Places the archived view: each archived conversation with every epic and contract it steered, and each archived epic
 * whose conversation is not archived on its own row. A contract shows here only under an archived conversation, and a
 * design only on its archived conversation's row.
 */
private fun placeArchived(index: Index, slots: Slots, designs: List<DesignRow>, records: Map<String, DesignRecordRow>) {
    for (conversation in index.conversations.filter { it.archived }) slots.conversation(conversation, ended = false)

    val visible = index.epics.filter { epic -> index.target(epic.steering)?.archived == true || epic.archived }
    val carried = visible.map { it.id }.toSet()
    val items = buildList {
        for (epic in visible) {
            add(
                Item(
                    index.node(epic),
                    index.placeOfEpic(epic),
                    ended = false,
                    row = index.drawnTarget(epic.steering, true),
                ),
            )
        }
        for (contract in index.shownContracts) {
            if (contract.id in carried) continue
            val row = index.drawnTarget(contract.conversation, true) ?: continue
            add(Item(index.contractNode(contract), index.placeOfContract(contract), ended = false, row = row))
        }
    }
    val planned = planDesigns(index, items, designs, records, inbox = false)
    placeItems(slots, items, takenKeys(planned), emptySet())
    placeDesigns(slots, planned, emptySet())
}

/**
 * Plans the designs a view draws, in the order they were created: each design of a conversation the view draws, and in
 * the inbox also each design whose conversation is not drawn but whose kids are, or whose record holds questions open,
 * since it still waits on the owner (an archived conversation's design among them). Only the stand-in the server makes
 * for a contract proposed with no design is left out. A design takes the items its contracts name, by id or by epic, in
 * position order, and an item one design takes is no other design's kid.
 */
private fun planDesigns(
    index: Index,
    items: List<Item>,
    designs: List<DesignRow>,
    records: Map<String, DesignRecordRow>,
    inbox: Boolean,
): List<PlannedDesign> {
    val claimed = mutableSetOf<String>()
    val planned = mutableListOf<PlannedDesign>()
    val ordered = designs.filterNot { isStandIn(it) }.sortedWith(compareBy<DesignRow> { it.created }.thenBy { it.id })
    for (design in ordered) {
        val row = index.drawnTarget(design.conversation, archived = !inbox)
        val kids = kidsOf(design, items, claimed)
        val record = records[design.id]
        val asks = recordQuestionsOf(record).isNotEmpty()
        if (row == null && (!inbox || (kids.isEmpty() && !asks))) continue
        claimed += kids.map { it.hung.key }
        // A design on its own row sits in the project of its first kid; one with none, placed because it waits, in its
        // conversation's project when the list holds that conversation, and in No directory otherwise.
        val place = kids.firstOrNull()?.place ?: index.target(design.conversation)?.place ?: index.noDirectory
        planned += PlannedDesign(DesignBlock(design, kids.map { it.hung }, record), row, kids, place)
    }
    return planned
}

/**
 * A design's kids: for each of its contracts in position order, the items its id names and then the items its epic
 * names, each once, and never one that another design took. The things of each contract whose epic shipped come after
 * the rest, in the same order, so a released epic is quiet at the foot of its design.
 */
private fun kidsOf(design: DesignRow, items: List<Item>, taken: Set<String>): List<Item> {
    val kids = mutableListOf<Item>()
    val shipped = mutableListOf<Item>()
    for (contract in design.contracts.sortedBy { it.position }) {
        val into = if (standOf(contract, design.contracts).key == StandKey.RELEASED) shipped else kids
        for (id in listOf(contract.id, contract.epic)) {
            for (item in items) {
                val drawn = item in kids || item in shipped
                if (id.isNotEmpty() && idOf(item.hung) == id && item.hung.key !in taken && !drawn) into.add(item)
            }
        }
    }
    return kids + shipped
}

/** The keys of every kid the planned designs take. */
private fun takenKeys(planned: List<PlannedDesign>): Set<String> = planned.flatMap { it.kids }.map { it.hung.key }.toSet()

/** The id a thing is named by: an epic's id, or a contract's. */
private fun idOf(hung: Hung): String = when (hung) {
    is EpicNode -> hung.epic.id
    is ContractNode -> hung.contract.id
}

/**
 * Draws each item no design took: under its drawn row, folded when it is an ended epic of a row in the tree, or on its
 * own row when no conversation it names is drawn.
 */
private fun placeItems(slots: Slots, items: List<Item>, taken: Set<String>, behind: Set<Conversation>) {
    for (item in items) {
        if (item.hung.key in taken) continue
        val row = item.row
        val hung = item.hung
        if (row == null) {
            slots.own(item.place, hung, ended = item.ended)
        } else if (hung is EpicNode && item.ended && row !in behind) {
            slots.conversation(row, ended = false).folded.add(hung)
        } else {
            slots.conversation(row, ended = row in behind).hung.add(hung)
        }
    }
}

/**
 * Draws each planned design: on its conversation's row, wherever serve places that row, or on its own row in its place,
 * behind the ended line only when it has kids and every one has ended.
 */
private fun placeDesigns(slots: Slots, planned: List<PlannedDesign>, behind: Set<Conversation>) {
    for (design in planned) {
        val row = design.row
        if (row != null) {
            slots.conversation(row, ended = row in behind).designs.add(design.block)
        } else {
            val ended = design.kids.isNotEmpty() && design.kids.all { it.ended }
            slots.ownDesign(design.place, design.block, ended = ended)
        }
    }
}

/**
 * Places the archived view or the inbox, and returns the tree the view draws from the rows, epics, contracts and designs:
 * conversations grouped by project, with what steers each hung under it, each design a block under the conversation
 * that works it, the ended line behind each project, and both in the tree's order. [hosts] is the host status the tree
 * reads reach from: a card, a headless session, an epic and a step on a host that does not answer draw its offline words.
 * [records] are the designs' records from Designs.Get the inbox holds, by id: a design's block reads what it asks and
 * what runs for it from its record, and a design whose record asks is kept with nothing under it. [lefts] are what each
 * proposed contract still needs before it can be accepted, by id, which its row's blocker names. [nowSeconds] is the clock
 * the hosts' presence reads, which each row and card carries; placement does not read it.
 */
internal fun inboxTree(
    panes: List<Pane>,
    archivedIds: Set<String>,
    epics: List<EpicRow>,
    details: Map<String, EpicDetail>,
    contracts: List<ContractRow>,
    host: String,
    view: TreeView,
    designs: List<DesignRow> = emptyList(),
    hosts: List<HostEntry> = emptyList(),
    records: Map<String, DesignRecordRow> = emptyMap(),
    lefts: Map<String, List<ContractLeftRow>> = emptyMap(),
    nowSeconds: Long = 0L,
): List<Project> {
    val drawn = panes.filterNot { it.session.startsWith(SHELL_SESSION_PREFIX) }.filter { drawsAsConversation(it) }
    val conversations = drawn.map { pane ->
        val archived = archivedOf(pane, archivedIds)
        // The convo's pane carries the archived flag a tmux pane takes from Sessions.List, so readers of the tree need no
        // archivedIds of their own. It carries the unreachable flag the same way, which a headless session takes from hosts.
        val listed = pane.copy(archived = archived, unreachable = unreachableOf(pane, host, hosts))
        Conversation(
            listed,
            archived,
            placeOfConversation(pane, host),
            rowPresenceOf(hosts, listed.host.ifEmpty { host }, nowSeconds, listed.unreachable),
        )
    }
    val index = Index(host, details, epics.map { it.hostedOn(host) }, contracts, conversations, hosts, lefts)
    val slots = Slots()
    when (view) {
        TreeView.INBOX -> placeInbox(index, slots, designs, records)
        TreeView.ARCHIVED -> placeArchived(index, slots, designs, records)
    }
    return slots.projects().map { it.copy(presence = presenceOf(hosts, it.host, nowSeconds)) }
}

/**
 * Whether a pane draws unreachable: its own flag, which serve sets when the pane's host did not answer, or a headless
 * session whose host [hosts] says does not answer. A headless session with no host is on [serving].
 */
private fun unreachableOf(pane: Pane, serving: String, hosts: List<HostEntry>): Boolean =
    pane.unreachable || (pane.headless && !reachableOf(hosts, pane.host.ifEmpty { serving }))

/**
 * The presence of a conversation's [host] at [nowSeconds], with the pane's own unreachable [flagged] keeping the row offline
 * when the host status does not name the host: serve flagged the pane, so it is offline whatever the status lists.
 */
private fun rowPresenceOf(hosts: List<HostEntry>, host: String, nowSeconds: Long, flagged: Boolean): HostPresence {
    val presence = presenceOf(hosts, host, nowSeconds, flagged)
    return if (flagged && !presence.offline) presence.copy(offline = true, quiet = false) else presence
}

/** Whether a row or epic waits on you: an epic with a need while live and not archived, or a proposed contract. */
internal fun waits(hung: Hung): Boolean = when (hung) {
    is EpicNode -> {
        val needs = hung.detail?.let { epicNeedsOf(listOf(hung.epic), mapOf(hung.epic.id to it)) }.orEmpty()
        (hung.epic.live && !hung.epic.archived && needs.isNotEmpty()) || hung.contract?.state == CONTRACT_PROPOSED
    }
    is ContractNode -> hung.contract.state == CONTRACT_PROPOSED
}

/**
 * Whether a pane draws as a conversation: a headless session always does, and a tmux pane only while a Claude session is
 * bound to it or claude runs in it unbound. A plain terminal draws no row.
 */
internal fun drawsAsConversation(pane: Pane): Boolean = pane.headless || pane.claudeSession.isNotEmpty() || pane.unbound

/** Whether a pane is archived: a headless session by its own flag, a tmux pane by its orrery_id's place in [archivedIds]. */
internal fun archivedOf(pane: Pane, archivedIds: Set<String>): Boolean =
    if (pane.headless) pane.archived else pane.orreryId.isNotEmpty() && pane.orreryId in archivedIds

/** Whether a pane waits on you: it is waiting, not archived, and its owner has not put its question off. */
internal fun waitsOnYou(pane: Pane): Boolean = pane.state == STATE_WAITING && !pane.archived && !pane.putOff

/** Whether a design waits on you of itself: its record holds questions with no answer yet. */
internal fun designWaits(block: DesignBlock): Boolean = recordQuestionsOf(block.record).isNotEmpty()

// The states of a row whose conversation is at rest: it is not working, and has neither failed nor stopped, so the owner
// can answer it.
private val RESTING_STATES = setOf("", "done", "idle", "waiting", "interrupted")

/**
 * Whether a conversation's row turns to waiting because a design it works has questions open (round 8, section 4): its
 * row is drawn and at rest, and is not archived, put off or ended, and one of its designs waits. The design's questions
 * are asked in this conversation, so it is the conversation that waits while they are open.
 */
internal fun asksThroughDesign(convo: Convo): Boolean {
    val pane = convo.pane ?: return false
    val resting = pane.state in RESTING_STATES && !pane.archived && !pane.putOff && !pane.ended
    return resting && convo.designs.any { designWaits(it) }
}

/** Whether a conversation's own row waits on you: the row waits, or it turns to waiting through its design. */
internal fun rowWaits(convo: Convo): Boolean = convo.pane?.let { waitsOnYou(it) } == true || asksThroughDesign(convo)

/**
 * Whether a conversation waits on you: its row waits on you, something hung under it or under its designs does, or, with
 * no row, the design it is waits.
 */
internal fun convoWaits(convo: Convo): Boolean =
    rowWaits(convo) || convo.allHung.any { waits(it) } || (convo.pane == null && convo.designs.any { designWaits(it) })

/**
 * The order of a project's rows in the tree. No state a conversation takes moves its row: conversations come by when they
 * started, newest first, a conversation with no start after every one that has one, ties by key; then the stand-ins, the
 * rows with no conversation, oldest first by the earliest thing each holds, ties by key.
 */
private fun treeOrder(rows: List<Convo>): List<Convo> {
    val (conversations, standIns) = rows.partition { it.pane != null }
    return conversations.sortedWith(compareByDescending<Convo> { it.pane?.started ?: 0L }.thenBy { it.key }) +
        standIns.sortedWith(compareBy<Convo> { createdOf(it) }.thenBy { it.key })
}

/** When a stand-in was first made: the earliest epic, contract or design it holds, a design's kids included. */
private fun createdOf(convo: Convo): Long =
    (convo.allHung.map { createdOfHung(it) } + convo.designs.map { it.design.created }).minOrNull() ?: 0L

private fun createdOfHung(hung: Hung): Long = when (hung) {
    is EpicNode -> hung.epic.created
    is ContractNode -> hung.contract.created
}

/** A row's ended-line time: its conversation's ended time, or a stand-in's newest phase among its ended epics. */
private fun endedAtOf(convo: Convo): Long =
    convo.pane?.endedAt ?: convo.allHung.filterIsInstance<EpicNode>().maxOfOrNull { it.epic.phaseAt } ?: 0L

/**
 * The card a conversation sits in: its directory on its host, or the No directory card on its host when it has none. A
 * conversation whose pane names no host is on the serving one.
 */
private fun placeOfConversation(pane: Pane, serving: String): CardPlace {
    val host = pane.host.ifEmpty { serving }
    return if (pane.cwd.isEmpty()) {
        CardPlace("$host|$NO_DIRECTORY_KEY", "", NO_DIRECTORY_NAME, "", host, noDirectory = true)
    } else {
        placeOfDirectory(pane.cwd, host)
    }
}

/**
 * The card of a directory on [host]: a `<repo>.worktrees/<x>` or `<repo>-worktrees/<x>` pair folds to `<repo>`, and
 * home is shown as ~ under /home/<user> or /Users/<user>. Its key carries the host, so one folder on two hosts is two
 * cards.
 */
private fun placeOfDirectory(dir: String, host: String): CardPlace {
    val parts = dir.split('/').filter { it.isNotEmpty() }
    val homed = parts.size >= 2 && parts[0] in HOME_PARENTS
    val head = if (homed) parts.take(2) else emptyList()
    val folders = foldWorktrees(if (homed) parts.drop(2) else parts)
    val absolute = "/" + (head + folders).joinToString("/")
    val path = when {
        !homed -> absolute
        folders.isEmpty() -> "~"
        else -> "~/" + folders.joinToString("/")
    }
    val name = when {
        folders.isNotEmpty() -> folders.last()
        homed -> "~"
        else -> "/"
    }
    return CardPlace("$host|$absolute", absolute, name, path, host)
}

/**
 * The card of a repository named by no absolute path, on [host]: its name, without the hex suffix a repository name
 * carries.
 */
private fun placeOfRepository(repository: String, host: String): CardPlace =
    CardPlace("$host|repo:$repository", "", repository.replace(HEX_SUFFIX, ""), "", host)

/** The epic with its host read as [serving] when it has none, and each running step's host read the same way. */
private fun EpicRow.hostedOn(serving: String): EpicRow = copy(
    host = host.ifEmpty { serving },
    runningSteps = runningSteps.map { step -> step.copy(host = step.host.ifEmpty { serving }) },
)

private fun foldWorktrees(parts: List<String>): List<String> {
    val folders = mutableListOf<String>()
    var index = 0
    while (index < parts.size) {
        val repo = if (index + 1 < parts.size) repoOf(parts[index]) else null
        if (repo != null) {
            folders.add(repo)
            index += 2
        } else {
            folders.add(parts[index])
            index += 1
        }
    }
    return folders
}

/** The repo a `<repo>.worktrees` or `<repo>-worktrees` segment belongs to, or null for any other name. */
private fun repoOf(name: String): String? {
    for (suffix in WORKTREE_SUFFIXES) {
        if (name.endsWith(suffix) && name.length > suffix.length) return name.dropLast(suffix.length)
    }
    return null
}
