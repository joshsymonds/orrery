package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import io.github.joshsymonds.orrery.api.BackgroundTask
import io.github.joshsymonds.orrery.api.BlockingCall
import io.github.joshsymonds.orrery.api.ConversationItem
import io.github.joshsymonds.orrery.ui.theme.OrreryMono
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

// How many running things get a line before the rest fold into one count.
private const val LINE_CAP = 3

private const val RUNNING = "running"

// The key prefix of a blocking call's line, which its tool use id follows.
private const val CALL_KEY_PREFIX = "call:"

/**
 * What a running thing is: a sub-agent, a shell left running, or a main-conversation call that blocks the conversation
 * while it is open.
 */
internal enum class RunKind { AGENT, SHELL, CALL }

/**
 * One line of a conversation's activity: a sub-agent, a shell left running or a blocking call, with [who] runs it, [what]
 * it is for, what it is [doing], and when it [started], in unix seconds. [key] is the background task's id. [mono] says
 * what it is for is machine text, as a shell's command is. [toolUseId] is the tool use that started it, "" for none.
 */
internal data class ActivityLine(
    val key: String,
    val kind: RunKind,
    val who: String,
    val what: String,
    val doing: String,
    val started: Long,
    val mono: Boolean,
    val toolUseId: String,
)

/**
 * The activity lines of a conversation's [tasks]: one per task that is running, the agents, then the shells, each kind in
 * the order its tasks started. While the conversation's [blocking] call is open, its line comes last: its tool is who it
 * is, and its label what it is for.
 */
internal fun activityOf(
    tasks: List<BackgroundTask>,
    blocking: BlockingCall? = null,
): List<ActivityLine> {
    val running = tasks.filter { it.status == RUNNING }
    fun of(kind: RunKind) = running.filter { kindOf(it) == kind }.sortedBy { it.started }.map { lineOf(it, kind) }
    return of(RunKind.AGENT) + of(RunKind.SHELL) + listOfNotNull(blocking?.let(::callLineOf))
}

// callLineOf is the line of a blocking call: its tool is who, its label is what it is for, machine text for a Bash call,
// and it started when the call did.
private fun callLineOf(call: BlockingCall): ActivityLine = ActivityLine(
    key = "$CALL_KEY_PREFIX${call.toolUseId}",
    kind = RunKind.CALL,
    who = transcriptToolName(call.tool),
    what = commandPreview(call.tool, call.label, clipped = true),
    doing = "",
    started = call.start,
    mono = toolGlyphKindOf(call.tool) == "shell",
    toolUseId = call.toolUseId,
)

private fun kindOf(task: BackgroundTask): RunKind = if (task.type == "agent") RunKind.AGENT else RunKind.SHELL

private fun lineOf(task: BackgroundTask, kind: RunKind): ActivityLine = ActivityLine(
    key = task.id,
    kind = kind,
    who = if (kind == RunKind.AGENT) task.subagentType.ifEmpty { "agent" } else "shell",
    what = task.description,
    doing = task.activity,
    started = task.started,
    mono = kind == RunKind.SHELL,
    toolUseId = task.toolUseId,
)

/**
 * A running thing as the phone sheet draws it (round 8, D11, section 4): its line's [key]; its [kind]; [who] it
 * is and [what] it is for, which the sheet's head names; its [brief], what it was started to do, in full where that is
 * held; when it [started], in unix seconds; what it is [doing] now, "" when it says nothing; and the [calls] its
 * sub-agent made, oldest first, which its sheet lists, empty for a thing with no calls held.
 */
internal data class RunningThing(
    val key: String,
    val kind: RunKind,
    val who: String,
    val what: String,
    val brief: String,
    val started: Long,
    val doing: String,
    val calls: List<ToolCall> = emptyList(),
)

/**
 * The running thing of an activity [line], with the [items] of its conversation. An agent's brief is
 * the input of the Agent call that started it, read from the transcript by the tool use's id, and a shell's the call's
 * input the same way; else the brief is what the line says it is for. A blocking call's brief is its label, in full. Its
 * sub-agent's own calls are the tool items whose parent is the tool use that started it, in the order the items hold
 * them, as the web's runningcard reads them.
 */
internal fun runningThingOf(line: ActivityLine, items: List<ConversationItem>): RunningThing {
    val call = if (line.toolUseId.isEmpty()) null else items.firstOrNull { it.kind == "tool" && it.id == line.toolUseId }
    val calls = if (line.toolUseId.isEmpty()) {
        emptyList()
    } else {
        items.filter { it.kind == "tool" && it.parent == line.toolUseId }
            .map { ToolCall(id = it.id, name = it.tool, input = it.input, result = null, error = false, time = it.time, command = it.command) }
    }
    return RunningThing(
        key = line.key,
        kind = line.kind,
        who = line.who,
        what = line.what,
        brief = if (line.kind == RunKind.CALL) line.what else call?.input?.ifEmpty { null } ?: line.what,
        started = line.started,
        doing = line.doing,
        calls = calls,
    )
}

/**
 * The lines above the composer: one for each thing that runs, as [activityOf] gives them, naming who it is, what it is
 * for (a shell's command as machine text) and how long, as round 8 draws it on touch. The first [LINE_CAP] lines are drawn,
 * and the [open] thing's line too when it is past them; the rest fold into one line that counts them. The open thing's
 * line, and only its, is lit on the bracket's ground with a firm hairline (round 8, .act.on). Tapping a line calls
 * [onOpen] with its key; tapping the count calls it with the first folded line's key. Nothing running draws nothing.
 */
@Composable
internal fun ActivityLines(
    lines: List<ActivityLine>,
    now: Long,
    open: String?,
    onOpen: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    if (lines.isEmpty()) return
    val shown = lines.filterIndexed { index, line -> index < LINE_CAP || line.key == open }
    val folded = lines.filterNot { it in shown }
    Column(modifier.fillMaxWidth().testTag("activity-lines")) {
        shown.forEach { line -> ActivityLineRow(line, now, line.key == open, onOpen) }
        if (folded.isNotEmpty()) ActivityMore(folded.size) { onOpen(folded.first().key) }
    }
}

@Composable
private fun ActivityLineRow(line: ActivityLine, now: Long, lit: Boolean, onOpen: (String) -> Unit) {
    val ground = RoundedCornerShape(OrreryTokens.Radius.two)
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = OrreryTokens.Size.controlTouch)
            .clip(ground)
            .background(if (lit) OrreryTokens.Surface.raised else OrreryTokens.Surface.well, ground)
            .then(if (lit) Modifier.border(OrreryTokens.Size.hairline, OrreryTokens.Line.firm, ground) else Modifier)
            .padding(horizontal = OrreryTokens.Space.eight)
            .testTag("activity:${line.key}")
            .clickable(role = Role.Button, onClick = { onOpen(line.key) })
            .semantics(mergeDescendants = true) { selected = lit },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        StateGlyph(if (line.kind == RunKind.SHELL) "idle" else "working")
        Text(
            text = line.who,
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.one,
            fontWeight = OrreryTokens.Font.Weight.bold,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(
            text = line.what,
            style = if (line.mono) OrreryTokens.Type.small.copy(fontFamily = OrreryMono) else OrreryTokens.Type.small,
            color = OrreryTokens.Ink.one,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f).testTag("activity-what:${line.key}"),
        )
        Text(text = clock(now - line.started), style = OrreryTokens.Type.small, color = OrreryTokens.Ink.four)
        GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.four, Modifier.testTag("activity-chevron"))
    }
}

@Composable
private fun ActivityMore(count: Int, onMore: () -> Unit) {
    Row(
        Modifier
            .fillMaxWidth()
            .padding(vertical = OrreryTokens.Space.eight)
            .testTag("activity-more")
            .clickable(role = Role.Button, onClick = onMore),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Text(
            text = "and $count more running",
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.three,
        )
        GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.four, Modifier.testTag("activity-chevron"))
    }
}

/** Elapsed seconds as m:ss. */
internal fun clock(seconds: Long): String {
    val total = seconds.coerceAtLeast(0L)
    return "%d:%02d".format(total / 60, total % 60)
}
