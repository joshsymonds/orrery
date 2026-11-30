package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.style.TextOverflow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import java.time.Instant
import java.time.ZoneId

/** The tone of a card: attention for what waits on you, live for what is building, none for the rest. */
internal enum class CardTone { NONE, LIVE, ATTENTION }

/** One part of a card's track: done, the part it is in now, or still ahead. */
internal enum class TrackState { DONE, NOW, AHEAD }

/**
 * What a WorkCard says of a [Hung] at a time: its item [key], its [slug], its [mark] (null for a contract), its [tone],
 * its [state] words, its five-part [track] (contract, planning, building, releasing, report), its [now] line, its [asks]
 * with the [act] that answers them (both empty when nothing asks), its [count], and the [host] it runs on, named
 * inline.
 */
internal data class WorkCardWords(
    val key: String,
    val slug: String,
    val mark: EpicMarkModel?,
    val tone: CardTone,
    val state: String,
    val track: List<TrackState>,
    val now: String,
    val asks: String,
    val act: String,
    val count: String,
    val host: String = "",
)

private const val CONTRACT_PROPOSED = "proposed"
private const val WAITS_ON_ACCEPT = "waits for you to accept"
private const val READ_AND_DECIDE = "Read and decide"
private const val ANSWER = "Answer"
private const val DECIDE = "Decide"
private const val OPEN = "Open"
private const val OPEN_DESIGN = "Open the design"
private val TRACK_PARTS = listOf("contract", "planning", "building", "releasing", "report")

/**
 * What a card says of [hung] at [now], in unix seconds. A proposed contract, and an epic whose contract is proposed,
 * draw as the contract; every other epic draws as its row says it, with its track from its phase.
 */
internal fun workCardOf(hung: Hung, now: Long): WorkCardWords = when (hung) {
    is ContractNode -> contractCardOf(hung.key, hung.contract, hung.host)
    is EpicNode -> hung.contract?.takeIf { it.state == CONTRACT_PROPOSED }
        ?.let { contractCardOf(hung.key, it, hung.host) }
        ?: epicCardOf(hung, now)
}

private fun contractCardOf(key: String, contract: ContractRow, host: String): WorkCardWords {
    val waiting = contract.state == CONTRACT_PROPOSED
    return WorkCardWords(
        key = key,
        slug = contract.id.substringAfterLast('/'),
        mark = null,
        tone = if (waiting) CardTone.ATTENTION else CardTone.NONE,
        state = if (contract.care.isEmpty()) contract.state else "${contract.care} care",
        track = trackAt(0),
        now = contract.title,
        asks = when {
            !waiting -> ""
            contract.openDecisions > 0 -> decisionsWords(contract.openDecisions)
            else -> WAITS_ON_ACCEPT
        },
        act = if (waiting) READ_AND_DECIDE else "",
        count = "v${contract.version}",
        host = host,
    )
}

private fun decisionsWords(open: Long): String =
    if (open == 1L) "1 decision left to answer" else "$open decisions left to answer"

// An epic that is live and unarchived draws its tone from its first need: attention with that need's ask, else live.
// Any other epic has no tone and asks nothing. Its track is the part its phase is in, the contract always done before it.
private fun epicCardOf(node: EpicNode, now: Long): WorkCardWords {
    val epic = node.epic
    val detail = node.detail
    val words = epicRowWords(node, now)
    val active = epic.live && !epic.archived
    val need = detail?.takeIf { active }?.let { epicNeedsOf(listOf(epic), mapOf(epic.id to it)).firstOrNull() }
    val questionId = need?.takeIf { it.kind == NeedKind.QUESTION }?.question
    val questionText = detail?.questions?.firstOrNull { it.id == questionId }?.text.orEmpty()
    val part = detail?.let { trackPartOf(epic.outcome, it) }
    return WorkCardWords(
        key = node.key,
        slug = words.name,
        mark = words.mark,
        tone = when {
            !active -> CardTone.NONE
            need != null -> CardTone.ATTENTION
            else -> CardTone.LIVE
        },
        state = words.words,
        track = part?.let { trackAt(TRACK_PARTS.indexOf(it)) } ?: trackAt(1, hasNow = false),
        now = detail?.let { nowSentenceOf(it) }.orEmpty(),
        asks = when {
            need == null -> ""
            questionId != null -> questionText
            else -> words.blocker
        },
        act = when {
            need == null -> ""
            questionId != null -> ANSWER
            else -> DECIDE
        },
        count = words.count,
        host = epic.host,
    )
}

// The track with its part at [current] now, the parts before it done and the parts after it ahead. With no part now
// ([hasNow] false) the part at [current] is ahead too: an epic whose phase the track does not name has its contract
// done and nothing now.
private fun trackAt(current: Int, hasNow: Boolean = true): List<TrackState> = TRACK_PARTS.indices.map { index ->
    when {
        index < current -> TrackState.DONE
        index == current && hasNow -> TrackState.NOW
        else -> TrackState.AHEAD
    }
}

/**
 * A WorkCard of the project page: its mark and slug with its state, its host inline, its track, its now line, its asks
 * with the act that answers them, and its count with Open. A tap on the card, on its act or on Open calls [onOpen] with
 * the item key.
 */
@Composable
internal fun WorkCard(card: WorkCardWords, onOpen: (String) -> Unit, modifier: Modifier = Modifier) {
    val tone = toneColorOf(card.tone)
    Column(
        modifier = modifier
            .testTag("card:${card.key}")
            .fillMaxWidth()
            .clip(RoundedCornerShape(OrreryTokens.Radius.three))
            .background(OrreryTokens.Surface.well)
            .clickable { onOpen(card.key) }
            .padding(OrreryTokens.Space.twelve),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            card.mark?.let { EpicMark(card.key, it, OrreryTokens.Size.gauge) }
            Text(
                card.slug,
                modifier = Modifier.weight(1f),
                style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                color = OrreryTokens.Ink.one,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (card.state.isNotEmpty()) {
                Text(card.state, style = OrreryTokens.Type.small, color = tone, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        if (card.host.isNotEmpty()) {
            HostLabel(name = card.host)
        }
        TrackBar(card.track, tone)
        if (card.now.isNotEmpty()) {
            Text(card.now, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
        }
        if (card.asks.isNotEmpty()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                Text(
                    card.asks,
                    modifier = Modifier.weight(1f),
                    style = OrreryTokens.Type.small,
                    color = OrreryTokens.Role.attention,
                )
                Button(onClick = { onOpen(card.key) }, modifier = Modifier.testTag("card-act:${card.key}")) {
                    Text(card.act)
                }
            }
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            Text(card.count, modifier = Modifier.weight(1f), style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
            TextButton(onClick = { onOpen(card.key) }, modifier = Modifier.testTag("card-open:${card.key}")) {
                Text(OPEN)
            }
        }
    }
}

@Composable
private fun TrackBar(track: List<TrackState>, tone: Color) {
    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
        track.forEach { state ->
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(OrreryTokens.Size.meterBarHeight)
                    .background(trackColorOf(state, tone), RoundedCornerShape(OrreryTokens.Radius.one)),
            )
        }
    }
}

/**
 * One contract of a design's card: the [key] its line opens, which is the tree's thing for the contract, or the design's
 * own when the tree holds none; its [name]; its [mark], an epic's rim, or null for the contract's document drawn in its
 * [contractState]'s tone; its state in [words] with its [tone]; and when it [start]s in the design's order.
 */
internal data class DesignLine(
    val key: String,
    val name: String,
    val mark: EpicMarkModel?,
    val contractState: String,
    val words: String,
    val tone: ChildTone,
    val start: String,
)

/**
 * A design's card on its project's page (round 8, section 4; D17, D18): the [key] the card opens, the design's short
 * [name], the card's [tone], its [state] pill's words, what it is doing [now] in a sentence, a line for each contract,
 * what it [asks] of the owner (empty when nothing), and its [foot]: when it started and how many contracts it has.
 */
internal data class DesignCardWords(
    val key: String,
    val name: String,
    val tone: DesignTone,
    val state: String,
    val now: String,
    val lines: List<DesignLine>,
    val asks: String,
    val foot: String,
)

/** The tone of a design's card: attention while it asks, live while it builds or runs a step, ok once all released. */
internal enum class DesignTone { NONE, LIVE, ATTENTION, OK }

/**
 * The card of [block] at [now], in unix seconds. Its lines are its contracts in their start order; a contract whose epic
 * the tree holds leads with the epic's rim, grey while the start order holds it, and the rest with the contract's
 * document. The card asks in attention when the design asks something, is live while a contract is built or a step of its
 * stage runs, and ok once every contract not set aside has released.
 */
internal fun designCardOf(block: DesignBlock, now: Long): DesignCardWords {
    val design = block.design
    val contracts = inStartOrder(design)
    val lines = contracts.map { contract ->
        val hung = block.kids.firstOrNull { idOfHung(it) == contract.id || (contract.epic.isNotEmpty() && idOfHung(it) == contract.epic) }
        val epic = (hung as? EpicNode)?.takeIf { it.contract?.state != "proposed" }
        val held = epic != null && orderWaitOf(design, contract.id).isNotEmpty()
        val state = childState(design, contract)
        DesignLine(
            key = hung?.key ?: block.key,
            name = contractSlug(contract.id),
            mark = epic?.let { if (held) unreachedMarkOf(it.detail) else epicMarkOf(it.detail?.requirements.orEmpty(), it.detail?.centre.orEmpty()) },
            contractState = contract.state,
            words = state.words,
            tone = state.tone,
            start = startWords(contract),
        )
    }
    val asks = designAsks(design, block.record)
    val open = contracts.filter { it.state != "set_aside" }
    val live = lines.any { it.tone == ChildTone.LIVE } || runningStepsOf(design.id, block.record).isNotEmpty()
    val released = open.isNotEmpty() && lines.all { it.words == "released" || it.words == "set aside" }
    val accepted = open.isNotEmpty() && open.all { it.state == "accepted" }
    val count = if (contracts.size == 1) "1 contract" else "${contracts.size} contracts"
    return DesignCardWords(
        key = block.key,
        name = designShortName(design.id),
        tone = when {
            asks.isNotEmpty() -> DesignTone.ATTENTION
            live -> DesignTone.LIVE
            released -> DesignTone.OK
            else -> DesignTone.NONE
        },
        state = designStateWords(design, block.record, now),
        now = designNowSentence(design, block.record),
        lines = lines,
        asks = asks,
        foot = listOf(
            "started ${clockOfDay(design.created)}",
            if (contracts.isEmpty()) "" else if (accepted) "$count, all accepted" else count,
        ).filter { it.isNotEmpty() }.joinToString(" · "),
    )
}

// A time of day as the clock reads it, HH:mm in the device's zone.
private fun clockOfDay(time: Long): String = Instant.ofEpochSecond(time).atZone(ZoneId.systemDefault()).format(CLOCK_TIME)

/**
 * A design on its project's page as one card, never a card per contract (D17, D18; round 8, section 4). Its top is the
 * design's tab, its mark and short name, with its state as a pill toned by the card's tone; under the tab, on the well's
 * ground, its page: what it is doing, then a line for each contract, led by its mark (the epic's rim once it has one,
 * else the contract's document), with its name, its state in words toned as it stands, when it starts, and a chevron.
 * Then what it asks of the owner with Open, and its foot: when it started and its contracts, with Open the design. The
 * card, Open and Open the design each call [onOpen] with the design's key, and a line with its own key.
 */
@Composable
internal fun DesignWorkCard(card: DesignCardWords, onOpen: (String) -> Unit, modifier: Modifier = Modifier) {
    Column(
        modifier = modifier
            .testTag("card:${card.key}")
            .fillMaxWidth()
            .clip(RoundedCornerShape(OrreryTokens.Radius.three))
            .background(OrreryTokens.Surface.well)
            .clickable { onOpen(card.key) }
            .padding(OrreryTokens.Space.twelve),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            GlyphIcon(Glyph.DESIGN, designMarkColorOf(card.tone))
            Text(
                card.name,
                modifier = Modifier.weight(1f),
                style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                color = OrreryTokens.Ink.one,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (card.state.isNotEmpty()) {
                Chip(card.state, chipToneOf(card.tone), Modifier.testTag("card-state:${card.key}"))
            }
        }
        if (card.now.isNotEmpty() || card.lines.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(OrreryTokens.Surface.side, RoundedCornerShape(OrreryTokens.Radius.two))
                    .padding(OrreryTokens.Space.eight),
                verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            ) {
                if (card.now.isNotEmpty()) {
                    Text(card.now, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
                }
                for (line in card.lines) DesignLineRow(line, onOpen)
            }
        }
        if (card.asks.isNotEmpty()) {
            Row(
                modifier = Modifier.fillMaxWidth().testTag("card-asks:${card.key}"),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                GlyphIcon(Glyph.QUESTION, OrreryTokens.Role.attention)
                Text(card.asks, modifier = Modifier.weight(1f), style = OrreryTokens.Type.small, color = OrreryTokens.Role.attention)
                Button(onClick = { onOpen(card.key) }, modifier = Modifier.testTag("card-act:${card.key}")) {
                    Text(OPEN)
                }
            }
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            Text(card.foot, modifier = Modifier.weight(1f), style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
            TextButton(onClick = { onOpen(card.key) }, modifier = Modifier.testTag("card-open:${card.key}")) {
                Text(OPEN_DESIGN)
            }
        }
    }
}

// One contract's line on a design's card: its mark, name, state words in their tone, when it starts, and a chevron. A
// press opens the line's key.
@Composable
private fun DesignLineRow(line: DesignLine, onOpen: (String) -> Unit) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag("card-line:${line.name}")
            .clickable { onOpen(line.key) }
            .padding(vertical = OrreryTokens.Space.four),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        val mark = line.mark
        if (mark != null) EpicMark(line.key, mark, OrreryTokens.Size.gauge) else ContractMark(line.key, line.contractState)
        Text(
            line.name,
            modifier = Modifier.weight(1f, fill = false),
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.one,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(line.words, style = OrreryTokens.Type.small, color = childToneColorOf(line.tone), maxLines = 1)
        Text(
            line.start,
            modifier = Modifier.weight(1f),
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.three,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three)
    }
}

private fun designMarkColorOf(tone: DesignTone): Color = when (tone) {
    DesignTone.ATTENTION -> OrreryTokens.Role.attention
    DesignTone.LIVE -> OrreryTokens.Role.live
    DesignTone.OK, DesignTone.NONE -> OrreryTokens.Ink.two
}

private fun chipToneOf(tone: DesignTone): ChipTone = when (tone) {
    DesignTone.ATTENTION -> ChipTone.Attention
    DesignTone.LIVE -> ChipTone.Live
    DesignTone.OK -> ChipTone.Ok
    DesignTone.NONE -> ChipTone.Neutral
}

/** The colour a contract's state is drawn in on a design's card. */
internal fun childToneColorOf(tone: ChildTone): Color = when (tone) {
    ChildTone.ATTENTION -> OrreryTokens.Role.attention
    ChildTone.LIVE -> OrreryTokens.Role.live
    ChildTone.OK -> OrreryTokens.Role.ok
    ChildTone.QUIET -> OrreryTokens.Ink.three
}

private fun toneColorOf(tone: CardTone): Color = when (tone) {
    CardTone.ATTENTION -> OrreryTokens.Role.attention
    CardTone.LIVE -> OrreryTokens.Role.live
    CardTone.NONE -> OrreryTokens.Ink.three
}

private fun trackColorOf(state: TrackState, tone: Color): Color = when (state) {
    TrackState.DONE -> OrreryTokens.Ink.three
    TrackState.NOW -> tone
    TrackState.AHEAD -> OrreryTokens.Line.soft
}
