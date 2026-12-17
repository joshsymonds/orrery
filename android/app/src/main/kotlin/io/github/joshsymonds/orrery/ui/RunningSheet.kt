package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.ui.theme.OrreryMono
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase
import java.time.ZoneId

// The held sheet of a thing running for a conversation or one of its designs (round 8, D11, section 4; activityPage on
// touch, design.css .sheet-scrim.rec.act): opened from its line above the composer or its row in the tree, it is the phone
// sheet on a running subject, whose head is the thing's state glyph, the kind word "running", who and what for, and the
// live pill with its clock, over the dimmed conversation; its body says what the thing is for and what it is doing.

/** The kind word of a running thing's head. */
private const val RUNNING_WORDS = "running"

/** The note under what a running thing is doing: where it goes when it ends. */
internal const val RUNNING_NOTE = "When it ends, its line above the composer goes, and it is a line in the conversation where it ended."

/** The dimmed strip of the conversation above a running thing's sheet, which closes the sheet when pressed. */
internal const val RUNNING_SCRIM_TAG = "running-scrim"

/** The tag of a running thing's brief on its sheet. */
internal const val RUNNING_BRIEF_TAG = "running-brief"

/** The tag of the note under a running thing's brief: what started it, and when. */
internal const val RUNNING_STARTER_TAG = "running-starter"

/** The tag of what a running thing is doing, on its sheet. */
internal const val RUNNING_DOING_TAG = "running-doing"

/** The tag of the list of a running sub-agent's own tool calls, on its sheet. */
internal const val RUNNING_CALLS_TAG = "running-calls"

/**
 * The design records [record]'s design stages hold for the designs a running [subject] or the conversation's running
 * steps run for, by id. A record not read yet is left out.
 */
internal fun runningRecordsOf(subject: SheetSubject.Running?, record: SheetRecord): Map<String, DesignRecordRow> =
    (listOfNotNull(subject?.design) + record.background.map { it.design })
        .filter { it.isNotEmpty() }
        .distinct()
        .mapNotNull { design -> (record.stages.loadOf(design) as? DesignLoad.Loaded)?.let { design to it.record } }
        .toMap()

/**
 * The activity lines of a conversation whose phone sheet is open on [sheet]: one for each thing [record]'s background
 * tasks say runs, as [activityOf] gives them, and the line of [record]'s blocking call while one is open. The designs of
 * its running steps, and of a running step the sheet is open on, are read into [record]'s stages, so the lines and the
 * sheet name each step by its record. A headless session and a pane both read theirs this way.
 */
@Composable
internal fun conversationActivity(sheet: SheetSubject?, record: SheetRecord): List<ActivityLine> {
    val running = sheet as? SheetSubject.Running
    val stepDesigns = (record.background.map { it.design } + listOfNotNull(running?.design)).filter { it.isNotEmpty() }.toSet()
    LaunchedEffect(stepDesigns) { stepDesigns.forEach(record.stages::start) }
    return activityOf(record.background, runningRecordsOf(running, record), record.blocking)
}

/**
 * The sheet a press on the activity line [key] of [lines] leaves open over the conversation: none when [sheet] was open on
 * that thing, else that thing's running sheet.
 */
internal fun runningSheetAfter(sheet: SheetSubject?, key: String, lines: List<ActivityLine>): SheetSubject? =
    if ((sheet as? SheetSubject.Running)?.id == key) {
        null
    } else {
        SheetSubject.Running(key, lines.firstOrNull { it.key == key }?.design.orEmpty())
    }

/** The running thing [subject] names in [record], or null when nothing of its id runs any more. */
internal fun runningThingIn(subject: SheetSubject.Running, record: SheetRecord): RunningThing? {
    val records = runningRecordsOf(subject, record)
    val line = activityOf(record.background, records, record.blocking).firstOrNull { it.key == subject.id }
    return runningThingOf(line, stepOfRecords(records, subject.id), record.items)
}

/** The pill of a running thing's head: that it runs, with its clock at [now], in the live tone (D11). */
internal fun runningPill(thing: RunningThing, now: Long): HeldPill = HeldPill("running · ${clock(now - thing.started)}", WordTone.LIVE)

/** The note under a running thing's brief: what started it, and when, at the clock of [zone]. */
internal fun startedWords(thing: RunningThing, zone: ZoneId): String {
    val verb = if (thing.kind == RunKind.SHELL) "Left running by" else "Started by"
    return "$verb ${thing.starter} at ${contractClock(thing.started, zone)}."
}

/**
 * The head of a running [thing] at [now]: its state glyph (idle for a shell), the kind word running, who it is and what it
 * is for, and its live pill; [up] names the design a step runs for when the conversation links it.
 */
internal fun runningHeadOf(thing: RunningThing, now: Long, key: String, up: String? = null): SheetHead = SheetHead(
    face = null,
    faceKey = key,
    faceId = "",
    up = up,
    name = "${thing.who} · ${thing.what}",
    pills = listOf(runningPill(thing, now)),
    glyph = if (thing.kind == RunKind.SHELL) "idle" else "working",
    kind = RUNNING_WORDS,
)

/**
 * The view of a running thing: its head (runningHeadOf); a design's step names its design as the head's up when the
 * conversation links that design. Null once the thing no longer runs, so the sheet folds back.
 */
internal fun runningViewOf(subject: SheetSubject.Running, record: SheetRecord): SheetView? {
    val thing = runningThingIn(subject, record) ?: return null
    val up = record.work.firstOrNull { it.kind == WorkKind.DESIGN && it.id == thing.design && thing.design.isNotEmpty() }
    return SheetView(subject, runningHeadOf(thing, record.now, subject.key, up?.name), up)
}

/**
 * A running thing's body on the sheet. "What it is for" is its brief, as Markdown, a shell's command as machine text, then
 * a note that says what started it and when. "What it is doing" lists its sub-agent's own tool calls, oldest first, each
 * as a tool line; the last one is running, with the thing's clock. A thing with no calls held draws the last thing it
 * reported, as a running line with its tool and its argument and the thing's clock; a thing that has reported nothing
 * says it is running, with its clock. A note says its line goes when it ends.
 */
@Composable
internal fun RunningBody(subject: SheetSubject.Running, record: SheetRecord) {
    val thing = runningThingIn(subject, record) ?: return
    RunningThingBody(thing, record.now)
}

/** The body of a running [thing] at [now], as [RunningBody] describes it; the note's clock reads in [zone]. */
@Composable
internal fun RunningThingBody(thing: RunningThing, now: Long, zone: ZoneId = ZoneId.systemDefault()) {
    val shell = thing.kind == RunKind.SHELL
    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(OrreryTokens.Space.sixteen),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        RunningSection(Glyph.GOAL, "What it is for", OrreryTokens.Ink.three)
        if (shell) {
            Text(
                thing.brief,
                modifier = Modifier.testTag(RUNNING_BRIEF_TAG),
                style = OrreryTokens.Type.small.copy(fontFamily = OrreryMono),
                color = OrreryTokens.Ink.one,
            )
        } else {
            // The brief is read as one thing, its blocks merged, as a shell's command is one line.
            MarkdownBody(
                parseMarkdown(thing.brief),
                Modifier.testTag(RUNNING_BRIEF_TAG).semantics(mergeDescendants = true) {},
                color = OrreryTokens.Ink.one,
            )
        }
        InlineNote(startedWords(thing, zone), NoteTone.Quiet, Modifier.testTag(RUNNING_STARTER_TAG))
        RunningSection(Glyph.CLOCK, "What it is doing", OrreryTokens.Role.live)
        if (thing.calls.isNotEmpty()) {
            RunningCalls(thing.calls, clock(now - thing.started))
        } else {
            RunningReport(thing, now)
        }
        InlineNote(RUNNING_NOTE, NoteTone.Quiet)
    }
}

// The sub-agent's own [calls], oldest first, each as its tool line; the last is running, with the thing's [elapsed] clock.
@Composable
private fun RunningCalls(calls: List<ToolCall>, elapsed: String) {
    val expanded = remember { mutableStateListOf<String>() }
    Column(modifier = Modifier.fillMaxWidth().testTag(RUNNING_CALLS_TAG)) {
        calls.forEachIndexed { index, call ->
            val last = index == calls.lastIndex
            ToolLine(
                call, running = last, expanded = expanded.toSet(),
                onToggle = { id -> if (!expanded.remove(id)) expanded.add(id) },
                tail = if (last) elapsed else null,
            )
        }
    }
}

// The last thing a running [thing] reported at [now], as a running line with its tool, its argument and the thing's clock,
// or that it is running, with its clock, when it has reported nothing.
@Composable
private fun RunningReport(thing: RunningThing, now: Long) {
    val shell = thing.kind == RunKind.SHELL
    Row(
        modifier = Modifier.fillMaxWidth().testTag(RUNNING_DOING_TAG),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        val elapsed = clock(now - thing.started)
        StateGlyph(if (shell) "idle" else "working")
        if (thing.doing.isNotEmpty()) {
            val tool = thing.doing.substringBefore(' ')
            val rest = thing.doing.substringAfter(' ', "")
            Text(
                transcriptToolName(tool),
                style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                color = OrreryTokens.Ink.two,
            )
            Text(
                commandPreview(tool, rest, clipped = true),
                modifier = Modifier.weight(1f),
                style = OrreryTokens.Type.small.copy(fontFamily = OrreryMono),
                color = OrreryTokens.Ink.two,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(elapsed, style = OrreryTokens.Type.small, color = OrreryTokens.Role.live)
        } else {
            Text("running for $elapsed", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
        }
    }
}

// A section's head on a running thing's sheet: its icon in [tone] and its name.
@Composable
private fun RunningSection(glyph: Glyph, name: String, tone: Color) {
    Row(
        modifier = Modifier.fillMaxWidth().padding(top = OrreryTokens.Space.eight),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        GlyphIcon(glyph, tone)
        Text(name.inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.three)
    }
}
