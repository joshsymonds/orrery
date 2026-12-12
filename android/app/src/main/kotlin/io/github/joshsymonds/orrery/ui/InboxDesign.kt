package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import io.github.joshsymonds.orrery.api.DesignDraftRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.ui.theme.OrreryMono
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** Where a child's mark begins: under the first letter of the design's name, past the tab's start and the mark's cell. */
private val NAME_AT: Dp = OrreryTokens.Space.four + OrreryTokens.Size.gauge + OrreryTokens.Space.eight

/** The small curve at the tab's right foot, where the tab opens into its page (D18). */
private val FOOT_CURVE: Dp = OrreryTokens.Space.eight

/** The words a design's head is named by for the reader: a press on it opens the design. */
internal fun designHeadWords(design: DesignRow): String = "Open the design ${design.title.ifBlank { contractSlug(design.id) }}"

/**
 * A design in the inbox's tree, as round 8 draws it (D13, D17, D18, D22): a block a step in from its conversation's, on
 * the well's ground. Its head is two parts that open the design as one press target: the tab, which holds the design's
 * mark, its short name in the link colour and the chevron that says it opens, and, under the tab with no gap, the first
 * line of its page, the design's title, what it is building, on up to two lines across the well's width. A press on the
 * head calls [onOpen] with the design's key. Under the summary is what the design asks of the owner, in attention and
 * led by the question mark; a design that owns nothing says instead where it stands. Then its own running steps, each a
 * small row whose press calls [onOpen] with its running:<id> key, then its [block] kids: each a row under the name, in
 * regular weight, which a tap or a long press works as it does in the conversation. An epic the design's start order
 * holds says what it waits for, and a contract's blocker counts the design's questions about it. Then its drafts, each a
 * row being drafted whose press calls [onOpen] with its draft:<id> key. A design that owns only drafts owns something.
 */
@Composable
internal fun DesignBlockItem(
    block: DesignBlock,
    now: Long,
    onOpen: (String) -> Unit,
    onLongPress: (SheetRow) -> Unit,
    modifier: Modifier = Modifier,
) {
    val design = block.design
    val owns = block.kids.isNotEmpty() || design.drafts.isNotEmpty()
    val status = deliveryStatus(design.state)
    val asks = if (owns || status != null) designAsks(design, block.record) else ""
    val state = when {
        status != null && asks.isEmpty() -> listOf(StatePart(status.pill.text, asks = false))
        owns || status != null -> emptyList()
        else -> ownsNothingState(design, block.record, now)
    }
    val steps = runningStepsOf(design.id, block.record)
    Column(
        modifier = modifier
            .testTag("design:${design.id}")
            .fillMaxWidth()
            .padding(start = OrreryTokens.Space.twelve, top = OrreryTokens.Space.two, bottom = OrreryTokens.Space.two)
            .background(OrreryTokens.Surface.well, RoundedCornerShape(OrreryTokens.Radius.two))
            .padding(OrreryTokens.Space.four),
    ) {
        Column(
            modifier = Modifier
                .testTag("design-head:${design.id}")
                .fillMaxWidth()
                .semantics(mergeDescendants = true) { contentDescription = designHeadWords(design) }
                .clickable(role = Role.Button, onClick = { onOpen(block.key) }),
        ) {
            DesignTab(design)
            Text(
                design.title,
                modifier = Modifier
                    .testTag("design-summary:${design.id}")
                    .fillMaxWidth()
                    .background(OrreryTokens.Surface.side)
                    .padding(
                        start = OrreryTokens.Space.four,
                        top = OrreryTokens.Space.four,
                        end = OrreryTokens.Space.eight,
                        bottom = OrreryTokens.Space.four,
                    ),
                style = OrreryTokens.Type.small,
                color = OrreryTokens.Ink.two,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Column(
            modifier = Modifier
                .testTag("design-well:${design.id}")
                .fillMaxWidth()
                .background(
                    OrreryTokens.Surface.side,
                    RoundedCornerShape(bottomStart = OrreryTokens.Radius.two, bottomEnd = OrreryTokens.Radius.two),
                )
                .padding(start = NAME_AT, end = OrreryTokens.Space.eight, bottom = OrreryTokens.Space.four),
        ) {
            if (asks.isNotEmpty()) DesignAsksLine(design.id, asks)
            if (state.isNotEmpty()) DesignStateLine(design.id, state)
            for (step in steps) RunRow(step, onOpen)
            for (kid in block.kids) {
                HungRow(
                    kid,
                    now,
                    onOpen,
                    onLongPress,
                    inDesign = true,
                    orderWait = orderWaitOf(design, idOfHung(kid)),
                    questions = designContractOf(design, idOfHung(kid))?.let { contractQuestionsOf(block.record, it.id) } ?: 0,
                )
            }
            for (draft in design.drafts) DraftRow(draft, onOpen)
        }
    }
}

/** The prefix of a draft's key in the tree: draft:<id>. */
internal const val DRAFT_KEY_PREFIX = "draft:"

/** The words a draft's row says under its name (round 8, D.rowOf's DOT_WORDS.draft). */
internal const val DRAFT_ROW_WORDS = "contract · being drafted"

/**
 * A draft of a design as a row of its well, after its contracts and epics (round 8, D.rowOf's "contract · being
 * drafted"): its contract's mark, dashed in the fourth ink, its short name in regular weight, and that it is being
 * drafted. A press calls [onOpen] with its draft:<id> key. The row carries the hung:draft:<id> tag a kid's row would.
 */
@Composable
internal fun DraftRow(draft: DesignDraftRow, onOpen: (String) -> Unit) {
    val key = DRAFT_KEY_PREFIX + draft.id
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag("hung:$key")
            .clickable(role = Role.Button, onClick = { onOpen(key) })
            .padding(vertical = OrreryTokens.Space.four),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalAlignment = Alignment.Top,
    ) {
        ContractMark(key, CONTRACT_DRAFTING)
        Column(modifier = Modifier.weight(1f)) {
            Text(
                contractSlug(draft.id),
                style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.regular),
                color = OrreryTokens.Ink.one,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(DRAFT_ROW_WORDS, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

/** The id a hung thing is named by: an epic's id, or a contract's. */
internal fun idOfHung(hung: Hung): String = when (hung) {
    is EpicNode -> hung.epic.id
    is ContractNode -> hung.contract.id
}

// The tab, on the block's ground: the design's mark, its short name in bold in the link colour, cut by an ellipsis, and
// the chevron, as wide as its name up to the row's width less its foot's curve, which opens the tab into its page.
@Composable
private fun DesignTab(design: DesignRow) {
    BoxWithConstraints(modifier = Modifier.fillMaxWidth()) {
        val tabMost = maxWidth - FOOT_CURVE
        Row(verticalAlignment = Alignment.Bottom) {
            Row(
                modifier = Modifier
                    .testTag("design-tab:${design.id}")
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
                Box(modifier = Modifier.size(OrreryTokens.Size.gauge), contentAlignment = Alignment.Center) {
                    GlyphIcon(Glyph.DESIGN, OrreryTokens.Ink.two)
                }
                Text(
                    contractSlug(design.id),
                    modifier = Modifier.weight(1f, fill = false).testTag("design-name:${design.id}"),
                    style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                    color = OrreryTokens.Role.ref,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three, Modifier.testTag("design-chevron:${design.id}"))
            }
            FootCurve()
        }
    }
}

// The small inner curve at the tab's right foot: the page's ground in the corner where the tab meets the page, with the
// block's ground cut from it by a quarter circle, so the tab's edge runs into the page's top by a curve.
@Composable
private fun FootCurve() {
    val side = OrreryTokens.Surface.side
    val well = OrreryTokens.Surface.well
    Canvas(modifier = Modifier.size(FOOT_CURVE)) {
        drawRect(side)
        drawCircle(well, radius = size.width, center = Offset(size.width, 0f))
    }
}

// What a design that owns something asks of the owner, in attention and led by the question mark, on up to two lines.
@Composable
private fun DesignAsksLine(id: String, asks: String) {
    Row(
        modifier = Modifier.fillMaxWidth().testTag("design-asks:$id").padding(bottom = OrreryTokens.Space.four),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        verticalAlignment = Alignment.Top,
    ) {
        GlyphIcon(Glyph.QUESTION, OrreryTokens.Role.attention, Modifier.padding(top = OrreryTokens.Space.two))
        Text(
            asks,
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Role.attention,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

// Where a design that owns nothing stands: its parts joined by middots, a part that asks the owner in attention.
@Composable
private fun DesignStateLine(id: String, parts: List<StatePart>) {
    Text(
        buildAnnotatedString {
            parts.forEachIndexed { index, part ->
                if (index > 0) append(" · ")
                if (part.asks) withStyle(SpanStyle(color = OrreryTokens.Role.attention)) { append(part.text) } else append(part.text)
            }
        },
        modifier = Modifier.fillMaxWidth().testTag("design-state:$id").padding(vertical = OrreryTokens.Space.four),
        style = OrreryTokens.Type.small,
        color = OrreryTokens.Ink.three,
        maxLines = 2,
        overflow = TextOverflow.Ellipsis,
    )
}

/**
 * A running step of a design as a small row in its well, before its children (D11, D13, D18): the working glyph, who it
 * is (scout, reproduce or steelman), what it looks into, and what it is doing now, its current tool call in machine text,
 * on one line. A press calls [onOpen] with its running:<id> key.
 */
@Composable
internal fun RunRow(step: RunningStep, onOpen: (String) -> Unit) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(step.key)
            .clickable(role = Role.Button, onClick = { onOpen(step.key) })
            .padding(vertical = OrreryTokens.Space.four),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        StateGlyph("working")
        Text(
            step.who,
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.one,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(
            step.what,
            modifier = Modifier.weight(1f),
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.three,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        if (step.doing.isNotEmpty()) {
            Text(
                step.doing,
                modifier = Modifier.weight(1f, fill = false).testTag(RUN_ROW_DOING_TAG_PREFIX + step.id),
                style = OrreryTokens.Type.small.copy(fontFamily = OrreryMono),
                color = OrreryTokens.Ink.three,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

/** The tag prefix of what a design's running step is doing, on its row in the tree, followed by the step's id. */
internal const val RUN_ROW_DOING_TAG_PREFIX = "run-row-doing:"
