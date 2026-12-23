package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.layout.SubcomposeLayout
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.TextUnit
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase
import kotlin.math.cos
import kotlin.math.sin

/** Semantics key: a Block's rail's tone, named as the web names it (you, engine, ok, bad, quiet). */
val ShapeToneKey = SemanticsPropertyKey<String>("ShapeTone")

/** The tone a Block draws in: its rail's and its label's. */
internal enum class BlockTone { You, Engine, Ok, Bad, Quiet }

/** The icon a Block's label line leads with, and the host icon the machine band's label leads with. */
internal enum class BlockIcon { Person, Phone, Gear, Clock, Check, Cross, Stop, Host }

/** A step end's chip words. An end not named here is drawn as it is written. */
private val END_WORDS: Map<String, String> = mapOf(
    "checks_failed" to "checks failed",
    "engine_restarted" to "engine restarted",
)

// endToneOf is a step end's tone: done and returned pass, stopped is quiet, and every other end failed.
private fun endToneOf(end: String): BlockTone = when (end) {
    "done", "returned" -> BlockTone.Ok
    "stopped" -> BlockTone.Quiet
    else -> BlockTone.Bad
}

/**
 * A user's message; while it is being sent it is drawn as SENDING, dashed, with no time. A message sent from the phone
 * app, when [phone] is set, is drawn with the phone's icon and the words from your phone. Its head, YOU beside the time,
 * leads the first line of its words when they open on a paragraph, so the message takes no line of its own for its
 * head; words that open on anything else start under the head.
 */
@Composable
fun YouBlock(text: String, time: String? = null, sending: Boolean = false, marks: EntryMarks? = null, phone: Boolean = false) {
    val leads = remember(text) { parseMarkdown(text).firstOrNull().let { it is MdBlock.Paragraph && it.lead == 0 } }
    Block(
        kind = "you",
        tone = BlockTone.You,
        icon = if (phone) BlockIcon.Phone else BlockIcon.Person,
        label = if (sending) "SENDING" else "YOU",
        words = if (phone) "· from your phone" else null,
        pending = sending,
        time = if (sending) null else time,
        body = { Prose(text, OrreryTokens.Ink.one, marks) },
        leadBody = if (leads) { indent -> Prose(text, OrreryTokens.Ink.one, marks, firstIndent = indent) } else null,
    )
}

/** What the engine sent; a cron prompt is drawn as CRON with the clock. */
@Composable
fun EventBlock(text: String, time: String? = null, cron: Boolean = false, marks: EntryMarks? = null) {
    Block(
        kind = "event",
        tone = BlockTone.Engine,
        icon = if (cron) BlockIcon.Clock else BlockIcon.Gear,
        label = if (cron) "CRON" else "EVENT",
        words = if (cron) null else "from the engine",
        time = time,
        body = { Prose(text, OrreryTokens.Ink.one, marks) },
    )
}

/**
 * A step that ended: its rail is its end's tone, its end chip says how it ended, and its [summary] sits under them. It is
 * named by its id, with its [agent] beside it as words when it names one.
 */
@Composable
fun StepEndBlock(
    step: String,
    agent: String,
    end: String,
    summary: String,
    time: String? = null,
    marks: EntryMarks? = null,
) {
    val tone = endToneOf(end)
    Block(
        kind = "stepend",
        tone = tone,
        icon = when (tone) {
            BlockTone.Ok -> BlockIcon.Check
            BlockTone.Bad -> BlockIcon.Cross
            else -> BlockIcon.Stop
        },
        label = "STEP ENDED",
        who = step,
        words = agent.takeIf { it.isNotEmpty() },
        time = time,
        end = { Chip(END_WORDS[end] ?: end, chipToneOf(tone)) },
        body = { Prose(summary, OrreryTokens.Ink.one, marks) },
    )
}

@Composable
private fun Block(
    kind: String,
    tone: BlockTone,
    icon: BlockIcon,
    label: String,
    pending: Boolean = false,
    who: String? = null,
    words: String? = null,
    time: String? = null,
    end: (@Composable () -> Unit)? = null,
    leadBody: (@Composable (TextUnit) -> Unit)? = null,
    body: @Composable () -> Unit,
) {
    val ink = inkOf(tone)
    val tint = tintOf(tone)
    Box(
        modifier = Modifier
            .testTag("block:$kind")
            .fillMaxWidth()
            .padding(top = OrreryTokens.Space.eight + OrreryTokens.Space.two, bottom = OrreryTokens.Space.twelve)
            .clip(RoundedCornerShape(topEnd = OrreryTokens.Radius.two, bottomEnd = OrreryTokens.Radius.two))
            .background(OrreryTokens.Surface.well)
            .then(if (tint != null) Modifier.background(tint) else Modifier),
    ) {
        Rail(tone, pending)
        Column(
            modifier = Modifier.padding(
                start = OrreryTokens.Size.rail + OrreryTokens.Space.twelve,
                end = OrreryTokens.Space.twelve,
                top = OrreryTokens.Space.eight,
                bottom = OrreryTokens.Space.eight,
            ),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        ) {
            val head = @Composable {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                ) {
                    BlockGlyph(icon, ink)
                    Text(text = label.inLabelCase(), color = ink, style = OrreryTokens.Type.label)
                    if (who != null) {
                        // A step's id is long, so it gives way to the words, the time and the end chip after it.
                        Text(
                            text = who,
                            modifier = Modifier.weight(1f, fill = false),
                            color = OrreryTokens.Ink.one,
                            style = OrreryTokens.Type.small,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    if (words != null) Text(text = words, color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small)
                    if (time != null) {
                        Text(
                            text = time,
                            modifier = Modifier.testTag("at"),
                            color = OrreryTokens.Ink.four,
                            style = OrreryTokens.Type.small,
                        )
                    }
                    end?.invoke()
                }
            }
            if (leadBody == null) {
                head()
                body()
            } else {
                HeadLeading(head, leadBody)
            }
        }
    }
}

/**
 * Draws [head] at the start of the first line of [body], which is given the indent that clears the head and the gap after
 * it. The head sits centred on that line; a body shorter than the head takes the head's height.
 */
@Composable
private fun HeadLeading(head: @Composable () -> Unit, body: @Composable (TextUnit) -> Unit) {
    val density = LocalDensity.current
    val line = with(density) { OrreryTokens.Type.body.lineHeight.roundToPx() }
    val gap = with(density) { OrreryTokens.Space.eight.roundToPx() }
    SubcomposeLayout { constraints ->
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val heads = subcompose("head", head).map { it.measure(loose) }
        val headWidth = heads.maxOfOrNull { it.width } ?: 0
        val headHeight = heads.maxOfOrNull { it.height } ?: 0
        val indent = with(density) { (headWidth + gap).toSp() }
        val bodies = subcompose("body") { body(indent) }.map { it.measure(loose) }
        val width = maxOf(headWidth, bodies.maxOfOrNull { it.width } ?: 0).coerceIn(constraints.minWidth, constraints.maxWidth)
        val headTop = maxOf(0, (line - headHeight) / 2)
        val height = maxOf(headTop + headHeight, bodies.maxOfOrNull { it.height } ?: 0)
        layout(width, height) {
            bodies.forEach { it.place(0, 0) }
            heads.forEach { it.place(0, headTop) }
        }
    }
}

// A Block's rail down the left of its box, in its tone, named by its tone for a reader of the tree.
@Composable
private fun BoxScope.Rail(tone: BlockTone, pending: Boolean = false) {
    val ink = inkOf(tone)
    Canvas(
        modifier = Modifier
            .matchParentSize()
            .wrapContentWidth(Alignment.Start)
            .width(OrreryTokens.Size.rail)
            .testTag("rail")
            .semantics { set(ShapeToneKey, tone.name.lowercase()) },
    ) {
        drawRail(ink, pending)
    }
}

// A Block's rail: a solid bar in its tone, or a dashed one while the message is still being sent.
private fun DrawScope.drawRail(ink: Color, pending: Boolean) {
    if (!pending) {
        drawRect(ink)
        return
    }
    val dash = OrreryTokens.Space.four.toPx()
    drawLine(
        color = ink,
        start = Offset(size.width / 2f, 0f),
        end = Offset(size.width / 2f, size.height),
        strokeWidth = size.width,
        pathEffect = PathEffect.dashPathEffect(floatArrayOf(dash, dash)),
    )
}

/** A text as Markdown, with the find's marks drawn in it. */
@Composable
private fun Prose(text: String, color: Color, marks: EntryMarks? = null, firstIndent: TextUnit = TextUnit.Unspecified) {
    MarkdownBody(
        blocks = remember(text, marks) { markedBlocks(parseMarkdown(text), marks) },
        color = color,
        firstIndent = firstIndent,
    )
}

@Composable
internal fun BlockGlyph(icon: BlockIcon, ink: Color) {
    Canvas(modifier = Modifier.size(OrreryTokens.Size.icon).testTag("icon:${icon.name.lowercase()}")) {
        drawBlockIcon(icon, ink)
    }
}

// An icon's drawing in its 16-unit box.
private fun DrawScope.drawBlockIcon(icon: BlockIcon, ink: Color) {
    val unit = size.minDimension / 16f
    val stroke = Stroke(width = (OrreryTokens.Size.hairline * 2).toPx(), cap = StrokeCap.Round)
    fun point(x: Float, y: Float) = Offset(x * unit, y * unit)
    fun line(x1: Float, y1: Float, x2: Float, y2: Float) =
        drawLine(ink, point(x1, y1), point(x2, y2), stroke.width, StrokeCap.Round)
    when (icon) {
        BlockIcon.Person -> {
            drawCircle(ink, 2.75f * unit, point(8f, 5.25f), style = stroke)
            drawArc(
                color = ink,
                startAngle = 0f,
                sweepAngle = 180f,
                useCenter = false,
                topLeft = point(4.5f, 9f),
                size = Size(7f * unit, 7f * unit),
                style = stroke,
            )
        }
        BlockIcon.Phone -> {
            drawRoundRect(
                color = ink,
                topLeft = point(5f, 2f),
                size = Size(6f * unit, 12f * unit),
                cornerRadius = CornerRadius(1.5f * unit),
                style = stroke,
            )
            line(7.5f, 11.5f, 8.5f, 11.5f)
        }
        BlockIcon.Gear -> {
            drawCircle(ink, 3.25f * unit, point(8f, 8f), style = stroke)
            for (spoke in 0 until 8) {
                val angle = spoke * Math.PI / 4
                val (cosine, sine) = cos(angle).toFloat() to sin(angle).toFloat()
                line(8f + 5f * cosine, 8f + 5f * sine, 8f + 6.75f * cosine, 8f + 6.75f * sine)
            }
        }
        BlockIcon.Clock -> {
            drawCircle(ink, 6.25f * unit, point(8f, 8f), style = stroke)
            line(8f, 8f, 8f, 4.5f)
            line(8f, 8f, 10.5f, 8f)
        }
        BlockIcon.Check -> {
            line(4.5f, 8.5f, 7f, 11f)
            line(7f, 11f, 11.5f, 5.5f)
        }
        BlockIcon.Cross -> {
            line(5f, 5f, 11f, 11f)
            line(11f, 5f, 5f, 11f)
        }
        BlockIcon.Stop -> drawRect(ink, point(5f, 5f), Size(6f * unit, 6f * unit))
        BlockIcon.Host -> {
            // Two stacked units, each with its light: the web's host glyph.
            drawRect(ink, point(3f, 3f), Size(10f * unit, 4f * unit), style = stroke)
            drawRect(ink, point(3f, 9f), Size(10f * unit, 4f * unit), style = stroke)
            line(5.5f, 5f, 6f, 5f)
            line(5.5f, 11f, 6f, 11f)
        }
    }
}

private fun inkOf(tone: BlockTone): Color = when (tone) {
    BlockTone.You -> OrreryTokens.Role.you
    BlockTone.Engine -> OrreryTokens.Role.engine
    BlockTone.Ok -> OrreryTokens.Role.ok
    BlockTone.Bad -> OrreryTokens.Role.bad
    BlockTone.Quiet -> OrreryTokens.Ink.three
}

// A Block's ground is its rail's tint over the well; a quiet block has no tint.
private fun tintOf(tone: BlockTone): Color? = when (tone) {
    BlockTone.You -> OrreryTokens.Role.youFill
    BlockTone.Engine -> OrreryTokens.Role.engineFill
    BlockTone.Ok -> OrreryTokens.Role.okFill
    BlockTone.Bad -> OrreryTokens.Role.badFill
    BlockTone.Quiet -> null
}

private fun chipToneOf(tone: BlockTone): ChipTone = when (tone) {
    BlockTone.Ok -> ChipTone.Ok
    BlockTone.Bad -> ChipTone.Bad
    else -> ChipTone.Neutral
}
