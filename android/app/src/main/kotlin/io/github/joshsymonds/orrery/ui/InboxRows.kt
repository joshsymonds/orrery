package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.currentTool
import io.github.joshsymonds.orrery.ui.theme.OrreryMono
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** The view box a state glyph is drawn in, and its stroke, in those units. */
private const val GLYPH_VIEW = 16f
private const val GLYPH_STROKE = 1.5f

/** The length of each dash, and each gap, of the offline glyph's ring, in the glyph's view units. */
private const val OFFLINE_DASH = 2.5f

private const val STATE_WAITING = "waiting"
private const val STATE_WORKING = "working"
private const val STATE_BROKEN = "broken"
private const val STATE_OFFLINE = "offline"
private const val UNSEEN_WORDS = "new since you looked"

/** Semantics key: the colour a state glyph is drawn in, on the glyph's node. */
internal val GlyphColourKey = SemanticsPropertyKey<Color>("GlyphColour")

/**
 * A conversation's name on the inbox: its stored title, written once from its opening. A pane with no title yet draws
 * its directory alone. Its summary never names it.
 */
internal fun inboxTitleOf(pane: Pane): String =
    pane.label.ifEmpty { if (pane.cwd.isEmpty()) "" else lastPathElement(pane.cwd) }

/**
 * One conversation's row. A tap calls [onOpen] with its key; a long press calls [onLongPress] with its pane. [moving]
 * marks the row as moving to a new place.
 */
@Composable
internal fun ConvoRowItem(
    convo: Convo,
    now: Long,
    onOpen: (String) -> Unit,
    onLongPress: (Pane) -> Unit,
    modifier: Modifier = Modifier,
    moving: Boolean = false,
) {
    val pane = convo.pane
    if (pane.serviceRole == "scheduler" || pane.serviceRole == "shipper") {
        ServiceRow(pane, modifier, onOpen = { onOpen(convo.key) })
        return
    }
    val unseen = pane.unread()
    val offline = convo.presence?.offline == true
    Row(
        modifier = modifier
            .fillMaxWidth()
            .testTag("convo:${convo.key}")
            .then(if (moving) Modifier.semantics { this.moving = true } else Modifier)
            .arrival(moving)
            .combinedClickable(onClick = { onOpen(convo.key) }, onLongClick = { onLongPress(pane) })
            .padding(vertical = OrreryTokens.Space.eight),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalAlignment = Alignment.Top,
    ) {
        NewDot(unseen)
        StateGlyph(glyphOfRow(pane, offline), Modifier.padding(top = OrreryTokens.Space.four))
        Column(modifier = Modifier.weight(1f)) {
            Text(
                inboxTitleOf(pane),
                style = OrreryTokens.Type.body.copy(
                    fontWeight = if (unseen) OrreryTokens.Font.Weight.bold else OrreryTokens.Font.Weight.regular,
                ),
                color = LocalWorkspace.current?.tabs?.find { it.target == pane.destination }?.color ?: if (unseen) OrreryTokens.Ink.one else OrreryTokens.Ink.two,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
            if (pane.placementReason.isNotBlank()) {
                Text(pane.placement(), style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
            }
            if (keepsOneLine(pane, offline)) {
                Text(
                    convoLineText(convo, now),
                    style = OrreryTokens.Type.small,
                    color = if (pane.state == STATE_WAITING && !offline) {
                        OrreryTokens.Role.attention
                    } else {
                        OrreryTokens.Ink.three
                    },
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            } else if (pane.conversationSummary.isNotEmpty()) {
                Text(
                    pane.conversationSummary,
                    style = OrreryTokens.Type.small,
                    color = OrreryTokens.Ink.three,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (pane.changed != 0L) {
            Text(
                ageOf((now - pane.changed).coerceAtLeast(0L)),
                style = OrreryTokens.Type.small,
                color = if (unseen) OrreryTokens.Role.new else OrreryTokens.Ink.three,
            )
        }
    }
}

/**
 * Whether a row keeps today's one second line: its host is [offline], its pane is unbound, it waits on you, it failed, or
 * it runs a tool. Every other row draws its stored conversation summary as its second line instead.
 */
internal fun keepsOneLine(pane: Pane, offline: Boolean): Boolean =
    offline || pane.unbound || pane.state == STATE_WAITING || pane.state == "failed" ||
        (pane.state == STATE_WORKING && pane.currentTool()?.name?.isNotEmpty() == true)

/**
 * A one-line row's second line; an unbound pane's command is set in the mono family. A row whose host is offline says the
 * offline words, its host's presence at [now], since what it is doing is not known.
 */
internal fun convoLineText(convo: Convo, now: Long): AnnotatedString {
    val offlineWords = convo.presence?.takeIf { it.offline }?.let { presenceWords(it, now) }
    if (offlineWords != null) return AnnotatedString(offlineWords)
    val line = convoLineOf(convo, now)
    val command = if (convo.pane.unbound) line.indexOf(UNBOUND_COMMAND) else -1
    return buildAnnotatedString {
        append(line)
        if (command >= 0) addStyle(SpanStyle(fontFamily = OrreryMono), command, command + UNBOUND_COMMAND.length)
    }
}

/**
 * A conversation's glyph: offline for a row whose host is [offline], broken for a session that failed or a pane with no
 * Claude session bound to it, else its state's.
 */
internal fun glyphOfRow(pane: Pane, offline: Boolean): String = when {
    offline -> STATE_OFFLINE
    pane.state == "failed" || pane.unbound -> STATE_BROKEN
    else -> pane.state
}

/** The new dot: drawn only for a row unseen since its owner last looked, else a gap of the same width. */
@Composable
internal fun NewDot(unseen: Boolean) {
    if (unseen) {
        Box(
            modifier = Modifier
                .padding(top = OrreryTokens.Space.four + OrreryTokens.Space.two)
                .size(OrreryTokens.Size.dot)
                .background(OrreryTokens.Role.new, CircleShape)
                .semantics { contentDescription = UNSEEN_WORDS },
        )
    } else {
        Spacer(modifier = Modifier.width(OrreryTokens.Size.dot))
    }
}

// A state glyph in the state's colour, named by the state's words, with its colour on the semantics key; an unknown state
// draws idle.
@Composable
internal fun StateGlyph(state: String, modifier: Modifier = Modifier) {
    val color = glyphColorOf(state)
    val word = glyphWordOf(state)
    Canvas(
        modifier = modifier.size(OrreryTokens.Size.glyph).semantics {
            contentDescription = word
            set(GlyphColourKey, color)
        },
    ) {
        drawGlyph(state, color)
    }
}

private fun glyphColorOf(state: String): Color = when (state) {
    "working" -> OrreryTokens.State.working
    "waiting" -> OrreryTokens.State.waiting
    "limited" -> OrreryTokens.State.limited
    "done" -> OrreryTokens.State.done
    "interrupted", "lost" -> OrreryTokens.State.interrupted
    "interrupting" -> OrreryTokens.State.interrupting
    "failed", STATE_BROKEN -> OrreryTokens.State.failed
    "stopped" -> OrreryTokens.State.stopped
    STATE_OFFLINE -> OrreryTokens.Ink.three
    else -> OrreryTokens.State.idle
}

internal fun glyphWordOf(state: String): String = when (state) {
    "working" -> "working"
    "waiting" -> "waiting on you"
    "limited" -> "waiting on a limit"
    "done" -> "done"
    "interrupted" -> "cut off"
    "lost" -> "lost its process"
    "interrupting" -> "interrupting"
    "failed" -> "failed"
    STATE_BROKEN -> STATE_BROKEN
    "stopped" -> "stopped"
    STATE_OFFLINE -> STATE_OFFLINE
    else -> "idle"
}

// A glyph's drawing in its 16-unit box: a ring with a mark inside it, except working (a track with an arc), waiting (a
// solid disc with a question mark), stopped (a ring with a square) and offline (a dashed hollow ring, which nothing
// stopped, since the host is offline).
private fun DrawScope.drawGlyph(state: String, color: Color) {
    val stroke = Stroke(width = glyphPx(GLYPH_STROKE), cap = StrokeCap.Round, join = StrokeJoin.Round)
    val centre = Offset(glyphPx(8f), glyphPx(8f))
    val radius = glyphPx(6.25f)
    fun ring(ringColor: Color) = drawCircle(ringColor, radius, centre, style = stroke)
    when (state) {
        "working" -> {
            ring(OrreryTokens.Line.firm)
            drawArc(
                color = color,
                startAngle = -90f,
                sweepAngle = 90f,
                useCenter = false,
                topLeft = Offset(centre.x - radius, centre.y - radius),
                size = Size(radius * 2, radius * 2),
                style = stroke,
            )
        }
        "waiting" -> {
            drawCircle(color, glyphPx(7f), centre)
            val hook = Path().apply {
                moveTo(glyphPx(6.1f), glyphPx(6.3f))
                cubicTo(glyphPx(6.4f), glyphPx(4.6f), glyphPx(9.6f), glyphPx(4.6f), glyphPx(9.6f), glyphPx(6.4f))
                cubicTo(glyphPx(9.6f), glyphPx(7.6f), glyphPx(8f), glyphPx(7.4f), glyphPx(8f), glyphPx(8.9f))
            }
            drawPath(hook, OrreryTokens.Ink.onAccent, style = stroke)
            drawCircle(OrreryTokens.Ink.onAccent, glyphPx(0.9f), Offset(glyphPx(8f), glyphPx(11.6f)))
        }
        "limited" -> {
            ring(color)
            glyphLine(color, 6.5f, 5.5f, 6.5f, 10.5f, stroke.width)
            glyphLine(color, 9.5f, 5.5f, 9.5f, 10.5f, stroke.width)
        }
        "done" -> {
            ring(color)
            drawPath(
                Path().apply {
                    moveTo(glyphPx(5f), glyphPx(8.2f))
                    lineTo(glyphPx(7.1f), glyphPx(10.3f))
                    lineTo(glyphPx(11.1f), glyphPx(5.9f))
                },
                color,
                style = stroke,
            )
        }
        "interrupted", "interrupting", "lost" -> {
            ring(color)
            glyphLine(color, 8f, 4.6f, 8f, 8.8f, stroke.width)
            glyphLine(color, 8f, 11.1f, 8f, 11.3f, stroke.width)
        }
        "failed" -> {
            ring(color)
            glyphLine(color, 5.8f, 5.8f, 10.2f, 10.2f, stroke.width)
            glyphLine(color, 10.2f, 5.8f, 5.8f, 10.2f, stroke.width)
        }
        STATE_BROKEN -> {
            // The ring is open at its top, and a jagged line runs across the inside where a crack would.
            drawArc(
                color = color,
                startAngle = -80f,
                sweepAngle = 320f,
                useCenter = false,
                topLeft = Offset(centre.x - radius, centre.y - radius),
                size = Size(radius * 2, radius * 2),
                style = stroke,
            )
            drawPath(
                Path().apply {
                    moveTo(glyphPx(5f), glyphPx(8f))
                    lineTo(glyphPx(6.5f), glyphPx(6.2f))
                    lineTo(glyphPx(7.9f), glyphPx(9.8f))
                    lineTo(glyphPx(9.4f), glyphPx(6.2f))
                    lineTo(glyphPx(11f), glyphPx(8f))
                },
                color,
                style = stroke,
            )
        }
        "stopped" -> {
            ring(color)
            drawRect(color, topLeft = Offset(glyphPx(5.75f), glyphPx(5.75f)), size = Size(glyphPx(4.5f), glyphPx(4.5f)))
        }
        STATE_OFFLINE -> {
            val dash = glyphPx(OFFLINE_DASH)
            val dashed = Stroke(
                width = stroke.width,
                cap = StrokeCap.Round,
                join = StrokeJoin.Round,
                pathEffect = PathEffect.dashPathEffect(floatArrayOf(dash, dash)),
            )
            drawCircle(color, radius, centre, style = dashed)
        }
        else -> ring(color)
    }
}

private fun DrawScope.glyphPx(view: Float): Float = view * size.width / GLYPH_VIEW

private fun DrawScope.glyphLine(color: Color, x1: Float, y1: Float, x2: Float, y2: Float, width: Float) {
    drawLine(
        color,
        Offset(glyphPx(x1), glyphPx(y1)),
        Offset(glyphPx(x2), glyphPx(y2)),
        strokeWidth = width,
        cap = StrokeCap.Round,
    )
}

// The age of a stamp in seconds: "30s", "12m", "3h", "2d".
private fun ageOf(seconds: Long): String = when {
    seconds < 60 -> "${seconds}s"
    seconds < 3_600 -> "${seconds / 60}m"
    seconds < 86_400 -> "${seconds / 3_600}h"
    else -> "${seconds / 86_400}d"
}
