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
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.style.TextOverflow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.ui.theme.OrreryMono
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import java.time.Instant
import java.time.ZoneId

// The held sheet of a thing running for a conversation or one of its designs (round 8, D11, section 4): opened from its
// line above the composer or its row in the tree, it says what the thing is for and what it is doing, in place of round 6's
// bottom sheet of a conversation's lists.

/** The kind word of a running thing's head. */
private const val RUNNING_WORDS = "running"

/** The note under what a running thing is doing: where it goes when it ends. */
internal const val RUNNING_NOTE = "When it ends, its line above the composer goes, and it is a line in the conversation where it ended."

/** The tag of a running thing's brief on its sheet. */
internal const val RUNNING_BRIEF_TAG = "running-brief"

/** The tag of the note under a running thing's brief: what started it, and when. */
internal const val RUNNING_STARTER_TAG = "running-starter"

/** The tag of what a running thing is doing, on its sheet. */
internal const val RUNNING_DOING_TAG = "running-doing"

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

/** The running thing [subject] names in [record], or null when nothing of its id runs any more. */
internal fun runningThingIn(subject: SheetSubject.Running, record: SheetRecord): RunningThing? {
    val records = runningRecordsOf(subject, record)
    val line = activityOf(record.background, records).firstOrNull { it.key == subject.id }
    return runningThingOf(line, stepOfRecords(records, subject.id), record.items)
}

/**
 * The view of a running thing: its head is its glyph, the word running, who it is and what it is for, with its clock in
 * the live tone; a design's step names its design as the head's up when the conversation links that design. Null once the
 * thing no longer runs, so the sheet folds back.
 */
internal fun runningViewOf(subject: SheetSubject.Running, record: SheetRecord): SheetView? {
    val thing = runningThingIn(subject, record) ?: return null
    val up = record.work.firstOrNull { it.kind == WorkKind.DESIGN && it.id == thing.design && thing.design.isNotEmpty() }
    val head = SheetHead(
        face = null,
        faceKey = subject.key,
        up = up?.name,
        name = "${thing.who} · ${thing.what}",
        state = "running · ${clock(record.now - thing.started)}",
        glyph = if (thing.kind == RunKind.SHELL) "idle" else "working",
        kind = RUNNING_WORDS,
        live = true,
    )
    return SheetView(subject, head, up)
}

/**
 * A running thing's body on the sheet. "What it is for" is its brief, as Markdown, a shell's command as machine text, then
 * a note that says what started it and when. "What it is doing" is the last thing it reported, as a running tool line with
 * its tool and its argument and the thing's clock; a thing that has reported nothing says it is running, with its clock.
 * A note says its line goes when it ends. A sub-agent's own tool lines are not served, so the line is its last report alone.
 */
@Composable
internal fun RunningBody(subject: SheetSubject.Running, record: SheetRecord) {
    val thing = runningThingIn(subject, record) ?: return
    val now = record.now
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
            MarkdownBody(parseMarkdown(thing.brief), Modifier.testTag(RUNNING_BRIEF_TAG), color = OrreryTokens.Ink.one)
        }
        val verb = if (shell) "Left running by" else "Started by"
        InlineNote("$verb ${thing.starter} at ${clockOfDay(thing.started)}.", NoteTone.Quiet, Modifier.testTag(RUNNING_STARTER_TAG))
        RunningSection(Glyph.CLOCK, "What it is doing", OrreryTokens.Role.live)
        Row(
            modifier = Modifier.fillMaxWidth().testTag(RUNNING_DOING_TAG),
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            val elapsed = clock(now - thing.started)
            if (thing.doing.isNotEmpty()) {
                val tool = thing.doing.substringBefore(' ')
                val rest = thing.doing.substringAfter(' ', "")
                Text(
                    tool,
                    style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                    color = OrreryTokens.Ink.two,
                )
                Text(
                    rest,
                    modifier = Modifier.weight(1f),
                    style = OrreryTokens.Type.small.copy(fontFamily = OrreryMono),
                    color = OrreryTokens.Ink.two,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(elapsed, style = OrreryTokens.Type.small, color = OrreryTokens.Role.live)
            } else {
                StateGlyph(if (shell) "idle" else "working")
                Text("running for $elapsed", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
            }
        }
        InlineNote(RUNNING_NOTE, NoteTone.Quiet)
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
        Text(name, style = OrreryTokens.Type.label, color = OrreryTokens.Ink.two)
    }
}

// A time of day as the clock reads it, HH:mm in the device's zone.
private fun clockOfDay(time: Long): String = Instant.ofEpochSecond(time).atZone(ZoneId.systemDefault()).format(CLOCK_TIME)
