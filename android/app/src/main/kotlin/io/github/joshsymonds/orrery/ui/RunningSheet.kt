package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntRect
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupPositionProvider
import androidx.compose.ui.window.PopupProperties
import io.github.joshsymonds.orrery.api.BackgroundTask
import io.github.joshsymonds.orrery.api.ConversationItem
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase
import java.time.ZoneId

/** The running thing's sheet's root node: the scrim and the sheet over the conversation. */
internal const val RUNNING_SHEET_TAG = "running-sheet"

/** The running thing's sheet's close control, at the right of its head. */
internal const val RUNNING_CLOSE_TAG = "running-close"

private const val TYPE_AGENT = "agent"
private const val TYPE_SHELL = "shell"

/**
 * A running thing as its sheet draws it (round 8, D11, section 4; web/src/runningcard.tsx): its [key], the task's id; its
 * [type]; [who] it is and [what] it is for, which the sheet's head names; its [brief], what it was started to do, in full
 * where the transcript holds it; when it [started], in unix seconds; and what it is [doing] now, "" when it says nothing.
 */
internal data class RunningThing(
    val key: String,
    val type: String,
    val who: String,
    val what: String,
    val brief: String,
    val started: Long,
    val doing: String,
)

/**
 * The running thing of [task], with the [items] of its conversation. An agent is who its sub-agent type names, or agent
 * when it names none, and a shell is who shell. Its brief is the input of the call that started it, read from the
 * transcript by its tool use's id when the transcript holds it, else what the line says it is for.
 */
internal fun runningThingOf(task: BackgroundTask, items: List<ConversationItem>): RunningThing {
    val call = task.toolUseId.takeIf { it.isNotEmpty() }?.let { id -> items.firstOrNull { it.kind == "tool" && it.id == id } }
    return RunningThing(
        key = task.id,
        type = task.type,
        who = if (task.type == TYPE_AGENT) task.subagentType.ifEmpty { TYPE_AGENT } else TYPE_SHELL,
        what = task.description,
        brief = call?.input?.takeIf { it.isNotEmpty() } ?: task.description,
        started = task.started,
        doing = task.activity,
    )
}

/** The pill of the sheet's head's second line: that the thing runs, with its clock at [now], in the live tone (D11). */
internal fun runningPill(thing: RunningThing, now: Long): HeldPill = HeldPill("running · ${elapsedText(now - thing.started)}", WordTone.LIVE)

/** The note under the brief: what started the thing and when, at the clock of [zone]. */
internal fun startedWords(thing: RunningThing, zone: ZoneId): String {
    val verb = if (thing.type == TYPE_SHELL) "Left running by" else "Started by"
    return "$verb this conversation’s turn at ${noticeClockOf(thing.started, zone)}."
}

/** What the sheet says under what the thing is doing, as round 8 words it. */
internal const val RUNNING_END_WORDS =
    "When it ends, its line above the composer goes, and it is a line in the conversation where it ended."

/**
 * The sheet a running thing's line above the composer opens (round 8, activityPage on touch; design.css
 * .sheet-scrim.rec.act): over the dimmed conversation, with a gap above it, rounded at its top, on the side's ground with
 * the bracket's spine down its left. Its head is the working glyph (idle for a shell), the kind word "running" set off by
 * a hairline, who and what for in bold, and the X; its second line is the live pill with its clock. Its body says what it
 * is for (the brief, and what started it and when) and what it is doing (its last report as a running line, or that it
 * runs, with its clock), then that its line goes when it ends. A sub-agent's own tool lines are not served, so the line
 * is its last report alone. The X, a tap on the scrim and the back gesture call [onClose]. [now] is unix seconds.
 */
@Composable
internal fun RunningSheet(thing: RunningThing, now: Long, onClose: () -> Unit, zone: ZoneId = ZoneId.systemDefault()) {
    Popup(popupPositionProvider = WindowOrigin, onDismissRequest = onClose, properties = PopupProperties(focusable = true)) {
        Column(modifier = Modifier.fillMaxSize().testTag(RUNNING_SHEET_TAG)) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(OrreryTokens.Space.twentyFour)
                    .background(Color.Black.copy(alpha = OrreryTokens.Alpha.scrim))
                    .testTag("running-scrim")
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = onClose,
                    ),
            )
            val top = RoundedCornerShape(topStart = OrreryTokens.Radius.three, topEnd = OrreryTokens.Radius.three)
            Box(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .clip(top)
                    .background(OrreryTokens.Surface.raised)
                    .padding(start = OrreryTokens.Space.eight),
            ) {
                Column(
                    modifier = Modifier
                        .fillMaxSize()
                        .clip(RoundedCornerShape(topEnd = OrreryTokens.Radius.three))
                        .background(OrreryTokens.Surface.side),
                ) {
                    RunningHead(thing, now, onClose)
                    RunningBody(thing, now, zone)
                }
            }
        }
    }
}

// Places the sheet at the window's top left, wherever the screen composes it: a popup is otherwise placed at the spot in
// its parent where it is called, which is the foot of the conversation's column.
private object WindowOrigin : PopupPositionProvider {
    override fun calculatePosition(
        anchorBounds: IntRect,
        windowSize: IntSize,
        layoutDirection: LayoutDirection,
        popupContentSize: IntSize,
    ): IntOffset = IntOffset.Zero
}

// The sheet's head: the glyph and the kind word, who and what for, the X, then the live pill.
@Composable
private fun RunningHead(thing: RunningThing, now: Long, onClose: () -> Unit) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .testTag("running-head")
            .drawBehind {
                val edge = OrreryTokens.Size.hairline.toPx()
                drawLine(OrreryTokens.Line.soft, Offset(0f, size.height - edge / 2), Offset(size.width, size.height - edge / 2), edge)
            }
            .padding(horizontal = OrreryTokens.Space.twelve + OrreryTokens.Space.two, vertical = OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            Row(
                modifier = Modifier
                    .drawBehind {
                        val edge = OrreryTokens.Size.hairline.toPx()
                        drawLine(OrreryTokens.Line.soft, Offset(size.width - edge / 2, 0f), Offset(size.width - edge / 2, size.height), edge)
                    }
                    .padding(end = OrreryTokens.Space.twelve),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                StateGlyph(if (thing.type == TYPE_SHELL) "idle" else "working")
                Text("running".inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.three, maxLines = 1)
            }
            Text(
                "${thing.who} · ${thing.what}",
                modifier = Modifier.weight(1f).testTag("running-name"),
                style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                color = OrreryTokens.Ink.one,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Box(
                modifier = Modifier
                    .testTag(RUNNING_CLOSE_TAG)
                    .size(OrreryTokens.Size.controlTouch)
                    .clickable(role = Role.Button, onClick = onClose)
                    .semantics { contentDescription = "Close" },
                contentAlignment = Alignment.Center,
            ) {
                GlyphIcon(Glyph.CLOSE, OrreryTokens.Ink.two)
            }
        }
        val pill = runningPill(thing, now)
        Chip(pill.text, chipToneOf(pill.tone), Modifier.testTag("running-pill"))
    }
}

// The sheet's body: what the thing is for, then what it is doing.
@Composable
private fun RunningBody(thing: RunningThing, now: Long, zone: ZoneId) {
    val shell = thing.type == TYPE_SHELL
    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.twelve),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.sixteen),
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            RunningSection(Glyph.GOAL, "What it is for", OrreryTokens.Ink.three)
            Text(
                thing.brief,
                modifier = Modifier.testTag("running-brief"),
                style = if (shell) OrreryTokens.Type.code else OrreryTokens.Type.body,
                color = OrreryTokens.Ink.two,
            )
            InlineNote(startedWords(thing, zone), NoteTone.Quiet, Modifier.testTag("running-started"))
        }
        Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            RunningSection(Glyph.CLOCK, "What it is doing", OrreryTokens.Role.live)
            val clock = elapsedText(now - thing.started)
            Row(
                modifier = Modifier.fillMaxWidth().testTag("running-doing"),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                StateGlyph(if (shell) "idle" else "working")
                if (thing.doing.isNotEmpty()) {
                    val tool = thing.doing.substringBefore(' ')
                    val rest = thing.doing.substringAfter(' ', "")
                    Text(tool, style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold), color = OrreryTokens.Ink.one)
                    Text(
                        rest,
                        modifier = Modifier.weight(1f),
                        style = OrreryTokens.Type.code,
                        color = OrreryTokens.Ink.two,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(clock, style = OrreryTokens.Type.small, color = OrreryTokens.Role.live)
                } else {
                    Text("running for $clock", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
                }
            }
            InlineNote(RUNNING_END_WORDS, NoteTone.Quiet)
        }
    }
}

// A section's head on the sheet: its icon in [hue], then its title in the label face.
@Composable
private fun RunningSection(glyph: Glyph, title: String, hue: Color) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        GlyphIcon(glyph, hue)
        Text(title.inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.three)
    }
}
