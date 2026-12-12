package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDraftRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

/** The kind of thing a work link names: a design, an epic, or a contract. */
internal enum class WorkKind { DESIGN, EPIC, CONTRACT }

/**
 * The face a work link draws before its name (round 8, D9): a design's dots, one per contract in its tone (its icon while
 * it has none); an epic's rim, from the detail its row's mark reads; a contract's doc, in its state's tone.
 */
internal sealed interface WorkFace {
    data class Design(val dots: List<DotTone>) : WorkFace

    data class Epic(val mark: EpicMarkModel) : WorkFace

    data class Contract(val tone: ContractTone) : WorkFace
}

/**
 * One thing a conversation works on, as its title row names it: its [key] as the tree keys it, its [kind], its [id], the
 * [name] the link shows (a design's short name, an epic's or a contract's slug) and the [face] it leads with.
 */
internal data class WorkLink(val key: String, val kind: WorkKind, val id: String, val name: String, val face: WorkFace)

/** The [WorkLinks] lit value that names the "+N" link: the list of all of them is open. */
private const val ALL_LIT = "all"

private const val STATE_PROPOSED = "proposed"
private const val STATE_ACCEPTED = "accepted"
private const val OUTCOME_RELEASED = "released"

/**
 * The work links of a conversation [conversationId], in order, as the web's workLinksOf reads them: each design the
 * conversation works, by when it was created, then each epic it steers ([held]'s, live ones first) and each proposed
 * contract it wrote that none of those designs holds. Only the stand-in design the server makes for a contract proposed
 * with no design is left out, so its contract or epic is linked on its own; a real design with one contract is linked as
 * a design. An empty id names no conversation, so it gives none.
 */
internal fun workLinksOf(
    conversationId: String,
    designs: List<DesignRow>,
    held: HeadEpics,
    contracts: List<ContractRow>,
): List<WorkLink> {
    if (conversationId.isEmpty()) return emptyList()
    val own = ownDesignsOf(conversationId, designs)
    val designLinks = own.map(::designLinkOf)
    val epicLinks = held.steered.filterNot { heldBy(own, it.id) }.map { epic -> epicLinkOf(epic, held.details[epic.id]) }
    val contractLinks = contracts
        .filter { it.state == STATE_PROPOSED && it.conversation == conversationId && !heldBy(own, it.id) }
        .map { contract ->
            WorkLink(
                "contract:${contract.id}",
                WorkKind.CONTRACT,
                contract.id,
                contractSlug(contract.id),
                WorkFace.Contract(contractFaceTone(contract)),
            )
        }
    return designLinks + epicLinks + contractLinks
}

// The designs [conversationId] works, the stand-ins left out, by when they were created and then by id.
private fun ownDesignsOf(conversationId: String, designs: List<DesignRow>): List<DesignRow> =
    designs.filter { it.conversation == conversationId && !isStandIn(it) }
        .sortedWith(compareBy<DesignRow> { it.created }.thenBy { it.id })

// Whether a design of [own] holds the thing with [id], as one of its contracts' id or epic.
private fun heldBy(own: List<DesignRow>, id: String): Boolean =
    own.any { design -> design.contracts.any { it.id == id || it.epic == id } }

/** A design's link: named by its short name and faced by its dots. */
internal fun designLinkOf(design: DesignRow): WorkLink =
    WorkLink("design:${design.id}", WorkKind.DESIGN, design.id, contractSlug(design.id), WorkFace.Design(designDots(design)))

/**
 * An epic's link: named by its slug and faced by its rim, read as its inbox row's mark reads it: its detail while it is
 * live, and, once it has ended, the mark of how it ended.
 */
internal fun epicLinkOf(epic: EpicRow, detail: EpicDetail?): WorkLink {
    val centre = when {
        epic.live -> detail?.centre.orEmpty()
        epic.outcome == OUTCOME_RELEASED -> "shipped"
        else -> "ended_short"
    }
    val mark = epicMarkOf(detail?.requirements.orEmpty(), centre)
    return WorkLink("epic:${epic.id}", WorkKind.EPIC, epic.id, epic.slug, WorkFace.Epic(mark))
}

/** The link of a design's contract: the contract itself, named by its slug and faced by its doc in its listed state's tone. */
internal fun contractLinkOf(contract: DesignContractRow): WorkLink {
    val tone = when (contract.state) {
        STATE_ACCEPTED -> ContractTone.OK
        "set_aside" -> ContractTone.ASIDE
        else -> ContractTone.ATTENTION
    }
    return WorkLink("contract:${contract.id}", WorkKind.CONTRACT, contract.id, contractSlug(contract.id), WorkFace.Contract(tone))
}

/**
 * A draft's link: the contract its design's stage is writing, keyed and named as that contract, faced by its doc in the
 * fourth ink, as a contract that does not ask anything yet.
 */
internal fun draftLinkOf(draft: DesignDraftRow): WorkLink =
    WorkLink("contract:${draft.id}", WorkKind.CONTRACT, draft.id, contractSlug(draft.id), WorkFace.Contract(ContractTone.ASIDE))

/**
 * A conversation's work links on its title row's project line, as round 8 draws them on touch: the first link's face and
 * its name in bold, a plain link that calls [onOpen] with it, then "+N" for the rest in regular ink 2, which calls [onAll].
 * [lit] is the key of the link whose thing is open, or "all" while the list of all of them is open; that one sits on the
 * raised ground and is selected. It draws nothing for no links.
 */
@Composable
internal fun WorkLinks(links: List<WorkLink>, lit: String?, onOpen: (WorkLink) -> Unit, onAll: () -> Unit) {
    if (links.isNotEmpty()) {
        val first = links.first()
        Row(
            modifier = Modifier.testTag("work-links"),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            WorkLinkItem(first, isLit = lit == first.key, onClick = { onOpen(first) })
            if (links.size > 1) {
                WorkMoreItem(count = links.size - 1, isLit = lit == ALL_LIT, onClick = onAll)
            }
        }
    }
}

// One link: its face and its name in one row, tagged by its key, on the raised ground while it is lit.
@Composable
private fun WorkLinkItem(link: WorkLink, isLit: Boolean, onClick: () -> Unit) {
    Row(
        modifier = Modifier.chip("work-link:${link.key}", isLit, onClick),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        WorkFaceMark(link.key, link.id, link.face, OrreryTokens.Size.glyph)
        Text(
            link.name,
            color = OrreryTokens.Ink.one,
            style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** A work link's [face], drawn at [size] for an epic's rim: a design's dots, an epic's mark, or a contract's doc. */
@Composable
internal fun WorkFaceMark(key: String, id: String, face: WorkFace, size: Dp) {
    when (face) {
        is WorkFace.Design -> DesignFace(face.dots)
        is WorkFace.Epic -> EpicMark(id, face.mark, size)
        is WorkFace.Contract -> ContractDoc(key, face.tone)
    }
}

// The "+N" link for the links past the first, on the raised ground while the list of all of them is open.
@Composable
private fun WorkMoreItem(count: Int, isLit: Boolean, onClick: () -> Unit) {
    Text(
        "+$count",
        modifier = Modifier.chip("work-link-all", isLit, onClick),
        color = OrreryTokens.Ink.two,
        style = OrreryTokens.Type.small,
        maxLines = 1,
    )
}

// A link's tag, its selection, its tap and its padding, with the raised ground behind it while it is lit.
private fun Modifier.chip(tag: String, isLit: Boolean, onClick: () -> Unit): Modifier {
    val ground = Modifier.background(OrreryTokens.Surface.raised, RoundedCornerShape(OrreryTokens.Radius.one))
    return this
        .testTag(tag)
        .semantics { selected = isLit }
        .clickable(onClick = onClick)
        .padding(horizontal = OrreryTokens.Space.four, vertical = OrreryTokens.Space.two)
        .then(if (isLit) ground else Modifier)
}

/**
 * The design blocks [conversation] draws in its work sheet, by when each design was created: each design it works that is
 * not a stand-in, with its kids in the order of their positions. A kid is the held epic its contract names, as the inbox
 * tree draws it, else the contract when Contracts.List holds it proposed, or accepted with no held epic of its id. A
 * contract that is neither is left out.
 */
internal fun designBlocksOf(
    conversation: String,
    designs: List<DesignRow>,
    held: HeadEpics,
    contracts: List<ContractRow>,
): List<DesignBlock> {
    if (conversation.isEmpty()) return emptyList()
    val heldIds = held.steered.map { it.id }.toSet()
    return ownDesignsOf(conversation, designs).map { design ->
        val kids: List<Hung> = design.contracts.sortedBy { it.position }.mapNotNull { contract ->
            val epic = held.steered.firstOrNull { it.id == contract.epic }
            if (epic != null) {
                epicNodeOf(epic, held, contracts)
            } else {
                contracts.firstOrNull { it.id == contract.id && isShownContract(it, heldIds) }?.let { ContractNode(it) }
            }
        }
        DesignBlock(design, kids)
    }
}

/**
 * What [conversation] steers or wrote that no design of it holds, as its work sheet lists it under "with no design": the
 * epics it steers, live ones first, then the proposed contracts it wrote, a stand-in's included, as the work links name
 * them.
 */
internal fun looseEpicsOf(
    conversation: String,
    designs: List<DesignRow>,
    held: HeadEpics,
    contracts: List<ContractRow>,
): List<Hung> {
    if (conversation.isEmpty()) return emptyList()
    val own = ownDesignsOf(conversation, designs)
    val epics = held.steered.filterNot { heldBy(own, it.id) }.map { epicNodeOf(it, held, contracts) }
    val proposed = contracts
        .filter { it.state == STATE_PROPOSED && it.conversation == conversation && !heldBy(own, it.id) }
        .filterNot { contract -> held.steered.any { it.id == contract.id } }
        .map { ContractNode(it) }
    return epics + proposed
}

// The node of a held epic, with its detail when it is held and the proposed contract of its id, as the inbox tree draws it.
private fun epicNodeOf(epic: EpicRow, held: HeadEpics, contracts: List<ContractRow>): EpicNode =
    EpicNode(epic, held.details[epic.id], contracts.firstOrNull { it.id == epic.id }?.takeIf { it.state == STATE_PROPOSED })

// Whether a listed contract is shown in the tree: proposed, or accepted with no held epic of its id.
private fun isShownContract(contract: ContractRow, heldIds: Set<String>): Boolean =
    contract.state == STATE_PROPOSED || (contract.state == STATE_ACCEPTED && contract.id !in heldIds)

/** The tab's share of a design's head at most: its name is cut with an ellipsis past it, so the kind word has room. */
private const val TAB_SHARE = 0.6f

/** Where a kid's row begins in a design's well: under the first letter of the design's name, past the face's cell. */
private val NAME_AT: Dp = OrreryTokens.Space.four + OrreryTokens.Size.gauge + OrreryTokens.Space.eight

/**
 * What a design's head in the list says (round 8, designWords): how many contracts it has, then where it stands as its
 * held head's pills say it, and, under that, what it asks, which is those pills in attention. A design with no contracts
 * whose record is not read yet says the state the server gives it. [tone] is attention while it asks and live while a pill
 * is.
 */
internal data class DesignLine(val words: String, val asks: String, val tone: WordTone?)

/** The line of [design]'s head in the list, read from its [record] when it is read, at [now] in unix seconds. */
internal fun designLineOf(design: DesignRow, record: DesignRecordRow?, now: Long): DesignLine {
    val pills = designPills(design, record, now, conversationEnded = false)
    val asks = pills.filter { it.tone == WordTone.ATTENTION }
    val stands = pills.filter { it.tone != WordTone.ATTENTION }
    val count = design.contracts.size
    val parts = buildList {
        if (count > 0) add(if (count == 1) "1 contract" else "$count contracts")
        if (pills.isEmpty()) add(design.state) else addAll(stands.map { it.text })
    }.filter { it.isNotEmpty() }
    val tone = when {
        asks.isNotEmpty() -> WordTone.ATTENTION
        pills.any { it.tone == WordTone.LIVE } -> WordTone.LIVE
        else -> null
    }
    return DesignLine(parts.joinToString(" · "), asks.joinToString(" · ") { it.text }, tone)
}

/**
 * The body of the list "+N" opens, as the phone sheet hosts it (round 8, designsPage and holdRows, D18's list form): each
 * design as a block of its own, headed by a tab of its face and short name with the word "design" beside it, its line on
 * the side's ground under the tab and what it asks in attention under that, then its contracts and epics in a well; then
 * what the conversation steers or wrote with no design, under a label that says what they are. A press on a design's head
 * calls [onOpenDesign] with its block, and a press on a row calls [onOpen] with the key of the thing it names. [recordOf]
 * is each design's record once it is read, or null.
 */
@Composable
internal fun WorkSheetBody(
    designs: List<DesignBlock>,
    loose: List<Hung>,
    now: Long,
    recordOf: (String) -> DesignRecordRow?,
    onOpenDesign: (DesignBlock) -> Unit,
    onOpen: (String) -> Unit,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        for (block in designs) {
            ListDesignBlock(block, designLineOf(block.design, recordOf(block.design.id), now), now, onOpenDesign, onOpen)
        }
        if (loose.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
                Text(
                    looseLabelOf(loose).inLabelCase(),
                    modifier = Modifier.testTag("work-sheet-loose"),
                    color = OrreryTokens.Ink.three,
                    style = OrreryTokens.Type.label,
                )
                for (hung in loose) ListThingRow(hung, now, onOpen)
            }
        }
    }
}

/** What the group of things with no design says it is: epics, contracts, or both, by how many. */
internal fun looseLabelOf(loose: List<Hung>): String = when {
    loose.all { it is EpicNode } -> if (loose.size == 1) "a Change with no design" else "Changes with no design"
    loose.all { it is ContractNode } -> if (loose.size == 1) "a contract with no design" else "contracts with no design"
    else -> "with no design"
}

// A design's block in the list: its head, a press target that opens the design, then its kids in a well.
@Composable
private fun ListDesignBlock(
    block: DesignBlock,
    line: DesignLine,
    now: Long,
    onOpenDesign: (DesignBlock) -> Unit,
    onOpen: (String) -> Unit,
) {
    val design = block.design
    Column(
        modifier = Modifier
            .testTag("list-design:${design.id}")
            .fillMaxWidth()
            .background(OrreryTokens.Surface.well, RoundedCornerShape(OrreryTokens.Radius.two))
            .padding(OrreryTokens.Space.four),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .testTag("list-design-head:${design.id}")
                .clickable(role = Role.Button, onClick = { onOpenDesign(block) }),
        ) {
            ListDesignTab(design)
            val ground = Modifier
                .fillMaxWidth()
                .background(OrreryTokens.Surface.side)
                .padding(start = NAME_AT, end = OrreryTokens.Space.eight)
            if (line.words.isNotEmpty()) {
                Text(
                    line.words,
                    modifier = ground.padding(top = OrreryTokens.Space.two, bottom = OrreryTokens.Space.four).testTag("list-design-words"),
                    style = OrreryTokens.Type.small,
                    color = if (line.tone == WordTone.LIVE) OrreryTokens.Role.live else OrreryTokens.Ink.three,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            if (line.asks.isNotEmpty()) {
                Row(
                    modifier = ground.padding(bottom = OrreryTokens.Space.four).testTag("list-design-asks"),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                ) {
                    GlyphIcon(Glyph.QUESTION, OrreryTokens.Role.attention)
                    Text(
                        line.asks,
                        style = OrreryTokens.Type.small,
                        color = OrreryTokens.Role.attention,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
        if (block.kids.isNotEmpty()) {
            Column(modifier = Modifier.fillMaxWidth().padding(start = NAME_AT - OrreryTokens.Space.eight, top = OrreryTokens.Space.four)) {
                for (kid in block.kids) ListThingRow(kid, now, onOpen, inDesign = true)
            }
        }
    }
}

// The tab of a design's head: its face and its short name in bold on the side's ground, with "design" beside it.
@Composable
private fun ListDesignTab(design: DesignRow) {
    BoxWithConstraints(modifier = Modifier.fillMaxWidth()) {
        val tabMost = maxWidth * TAB_SHARE
        Row(verticalAlignment = Alignment.CenterVertically) {
            Row(
                modifier = Modifier
                    .testTag("list-design-tab:${design.id}")
                    .widthIn(max = tabMost)
                    .background(
                        OrreryTokens.Surface.side,
                        RoundedCornerShape(topStart = OrreryTokens.Radius.two, topEnd = OrreryTokens.Radius.two),
                    )
                    .padding(
                        start = OrreryTokens.Space.four,
                        top = OrreryTokens.Space.four,
                        end = OrreryTokens.Space.twelve,
                        bottom = OrreryTokens.Space.four,
                    ),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                Box(modifier = Modifier.widthIn(min = OrreryTokens.Size.gauge), contentAlignment = Alignment.Center) {
                    DesignFace(designDots(design))
                }
                Text(
                    contractSlug(design.id),
                    style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                    color = OrreryTokens.Ink.one,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Box(modifier = Modifier.weight(1f), contentAlignment = Alignment.CenterEnd) {
                Text(
                    "design".inLabelCase(),
                    modifier = Modifier.padding(start = OrreryTokens.Space.twelve, end = OrreryTokens.Space.eight),
                    style = OrreryTokens.Type.label,
                    color = OrreryTokens.Ink.three,
                    maxLines = 1,
                )
            }
        }
    }
}

/**
 * A contract or an epic of the list (round 8, hrow): its mark (an epic's rim, a contract's doc), its name, its words, and
 * what blocks it, led by the question icon in attention, under them. A press calls [onOpen] with its key. Under a design
 * ([inDesign]) the name is in regular weight: the design's name is the only bold one in its block.
 */
@Composable
private fun ListThingRow(hung: Hung, now: Long, onOpen: (String) -> Unit, inDesign: Boolean = false) {
    val words = epicRowWords(hung, now)
    val mark = words.mark
    val line = if (mark == null) listOf(words.count, words.words) else listOf(words.words, words.count)
    val said = line.filter { it.isNotEmpty() }.joinToString(" · ")
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = OrreryTokens.Size.controlTouch)
            .testTag("list-thing:${hung.key}")
            .clickable(role = Role.Button, onClick = { onOpen(hung.key) })
            .padding(vertical = OrreryTokens.Space.four, horizontal = OrreryTokens.Space.eight),
        verticalAlignment = Alignment.Top,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Box(modifier = Modifier.size(OrreryTokens.Size.gauge), contentAlignment = Alignment.Center) {
            if (hung is EpicNode && mark != null) {
                EpicMark(hung.epic.id, mark, OrreryTokens.Size.gauge)
            } else if (hung is ContractNode) {
                ContractDoc(hung.key, contractFaceTone(hung.contract))
            }
        }
        Column(modifier = Modifier.weight(1f)) {
            Text(
                words.name,
                style = OrreryTokens.Type.body.copy(
                    fontWeight = if (inDesign) OrreryTokens.Font.Weight.regular else OrreryTokens.Font.Weight.bold,
                ),
                color = OrreryTokens.Ink.one,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (said.isNotEmpty()) {
                Text(said, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            if (words.blocker.isNotEmpty()) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
                    GlyphIcon(Glyph.QUESTION, OrreryTokens.Role.attention)
                    Text(
                        words.blocker,
                        style = OrreryTokens.Type.small,
                        color = OrreryTokens.Role.attention,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }
    }
}
