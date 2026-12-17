package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

/** The colour a line's thread is drawn in, read by tests from the thread's node. */
internal val LineColourKey = SemanticsPropertyKey<Color>("LineColour")

/**
 * A line: the hairline thread down its left edge, in the live tone while [live] and in the firm line otherwise, then its
 * [head] row and what it [opened] under the head. The head row is the line's `line:<kind>` node, merged so its words read
 * together, and it is pressed when [onTap] is set; a line with nothing to open has no [onTap]. A line draws no rail.
 */
@Composable
private fun LineFrame(
    kind: String,
    live: Boolean = false,
    accent: Color? = null,
    fill: Color? = null,
    onTap: (() -> Unit)? = null,
    opened: @Composable () -> Unit = {},
    head: @Composable RowScope.() -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .height(IntrinsicSize.Min)
            .let { if (fill == null) it else it.background(Brush.horizontalGradient(0f to fill, 0.75f to Color.Transparent)) }
            .padding(vertical = OrreryTokens.Space.four),
    ) {
        val threadColour = accent ?: if (live) OrreryTokens.Role.live else OrreryTokens.Line.firm
        Box(
            modifier = Modifier
                .testTag("line-thread")
                .semantics { this[LineColourKey] = threadColour }
                .width(OrreryTokens.Size.hairline)
                .fillMaxHeight()
                .background(threadColour),
        )
        Column(modifier = Modifier.weight(1f).padding(start = OrreryTokens.Space.eight + OrreryTokens.Space.two)) {
            Row(
                modifier = Modifier
                    .testTag("line:$kind")
                    .semantics(mergeDescendants = true) {}
                    .fillMaxWidth()
                    .let { if (onTap != null) it.clickable(onClick = onTap) else it },
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                content = head,
            )
            opened()
        }
    }
}

/** What a line opens under its head: its text, in [colour], with the find's marks drawn from [base] in the entry's text. */
@Composable
private fun OpenedText(text: String, colour: Color, marks: EntryMarks? = null, base: Int = 0) {
    FindText(
        text = markedText(AnnotatedString(text), base, marks),
        modifier = Modifier.fillMaxWidth().padding(top = OrreryTokens.Space.two),
        color = colour,
        style = OrreryTokens.Type.small,
    )
}

/** The caret of a line that opens: a chevron turned down while it is open. */
@Composable
private fun LineCaret(isOpen: Boolean) {
    Text(
        text = "›",
        modifier = Modifier
            .width(OrreryTokens.Space.eight)
            .graphicsLayer { rotationZ = if (isOpen) 90f else 0f },
        color = OrreryTokens.Ink.four,
        style = OrreryTokens.Type.small,
        maxLines = 1,
    )
}

@Composable
private fun LineMark(symbol: String, colour: Color) {
    Text(text = symbol, color = colour, style = OrreryTokens.Type.small, maxLines = 1)
}

/** The tool's glyph, described by its kind word for a reader of the tree. */
@Composable
private fun ToolGlyph(kind: String) {
    Box(modifier = Modifier.testTag("glyph").semantics { contentDescription = kind }) {
        Text(text = glyphSymbolOf(kind), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small, maxLines = 1)
    }
}

/** The kind of glyph a tool's line draws: a doc, an edit, a shell, a search, an agent, or a gear for any other tool. */
internal fun toolGlyphKindOf(name: String): String = when (toolLabel(name)) {
    "Read" -> "doc"
    "Write", "Edit", "MultiEdit", "NotebookEdit" -> "edit"
    "Bash", "Shell" -> "shell"
    "Grep", "Glob" -> "search"
    "Agent", "Task" -> "agent"
    else -> "gear"
}

private fun glyphSymbolOf(kind: String): String = when (kind) {
    "doc" -> "▤"
    "edit" -> "✎"
    "shell" -> "❯"
    "search" -> "⌕"
    "agent" -> "◇"
    else -> "⚙"
}

/**
 * A tool call as one line: its tool's glyph, its name and its input, the lines it added and removed when either is above
 * 0 (in the ok and bad tones), then a done or failed mark, or the word running while [running], whose thread is drawn in
 * the live tone. A call with a result opens it under the line on a tap, and a second tap folds it again; a failed result
 * is drawn in the bad tone. A design's or a contract's call is drawn compactly, its short name and the words of its input
 * a reader needs in reading type (see [compactToolOf]), and [tail], when given, ends its line: the running clock of the
 * step it started.
 */
@Composable
internal fun ToolLine(
    call: ToolCall,
    running: Boolean = false,
    expanded: Set<String>,
    onToggle: (String) -> Unit,
    marks: EntryMarks? = null,
    base: Int = 0,
    tail: String? = null,
    now: () -> Long = { 0L },
) {
    val isOpen = call.id in expanded
    val result = call.result
    val compact = compactToolOf(call.name, call.input)
    val original = compact?.words ?: call.command.ifEmpty { call.input }
    val shell = isShell(call.name)
    val full = (shell && isOpen) || holdsMatch(marks, base, original.length)
    val input = if (full) original else commandPreview(call.name, original, call.command.isEmpty())
    val tap: (() -> Unit)? = if (result != null || shell) ({ onToggle(call.id) }) else null
    LineFrame(
        kind = "tool",
        live = running,
        onTap = tap,
        opened = {
            if (isOpen && result != null) {
                OpenedText(
                    result,
                    if (call.error) OrreryTokens.Role.bad else OrreryTokens.Ink.two,
                    marks,
                    base + original.length + 1,
                )
            }
        },
    ) {
        ToolGlyph(toolGlyphKindOf(call.name))
        Text(
            text = compact?.name ?: transcriptToolName(call.name),
            color = OrreryTokens.Ink.two,
            style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
            maxLines = 1,
        )
        // An input that holds a match draws whole, so the match is on the line rather than past its ellipsis.
        FindText(
            text = markedText(AnnotatedString(input), base, marks),
            modifier = Modifier.weight(1f),
            color = OrreryTokens.Ink.three,
            style = if (compact == null) OrreryTokens.Type.code else OrreryTokens.Type.small,
            maxLines = if (full) Int.MAX_VALUE else 1,
            overflow = TextOverflow.Ellipsis,
        )
        if (call.added > 0 || call.removed > 0) {
            Text(text = "+${call.added}", color = OrreryTokens.Role.ok, style = OrreryTokens.Type.small, maxLines = 1)
            Text(text = "−${call.removed}", color = OrreryTokens.Role.bad, style = OrreryTokens.Type.small, maxLines = 1)
        }
        when {
            running -> LineMark("running", OrreryTokens.Role.live)
            call.error -> LineMark("✗", OrreryTokens.Role.bad)
            result != null -> LineMark("✓", OrreryTokens.Role.ok)
        }
        if (tail == null) {
            ActivityTime(call.time, if (running) now() else call.ended, when {
                running -> OrreryTokens.Role.live
                call.error -> OrreryTokens.Role.bad
                else -> OrreryTokens.Role.ok
            })
        } else {
            Text(
                text = tail,
                modifier = Modifier.testTag("step-clock"),
                color = OrreryTokens.Role.live,
                style = OrreryTokens.Type.small,
                maxLines = 1,
            )
        }
    }
}

@Composable
private fun ActivityTime(start: Long, end: Long, colour: Color) {
    if (start > 0 && end >= start) LineMark(elapsedText(end - start), colour)
}

// Group expansion and the first call's result must be independent, including during search.
internal fun runFoldKey(calls: List<ToolCall>): String = "run:${calls.first().id}"

/** Live runs preview recent and still-running calls. Opening a result pins the group across replies. */
@Composable
internal fun ToolRun(
    calls: List<ToolCall>,
    expanded: Set<String>,
    onToggle: (String) -> Unit,
    runningIds: Set<String> = emptySet(),
    marks: EntryMarks? = null,
    tailOf: (ToolCall) -> String? = { null },
    title: String = "",
    live: Boolean = false,
    now: () -> Long = { 0L },
) {
    val key = runFoldKey(calls)
    val pinned = key in expanded
    val closed = "closed:$key"
    val preview = live && !pinned && closed !in expanded
    val isOpen = preview || pinned
    fun running(call: ToolCall) = call.id in runningIds || (live && call.result == null)
    val active = calls.any(::running)
    val flags = calls.count { it.error }
    val complete = calls.all { it.result != null }
    val tone = activityTone(active, flags, complete)
    val (accent, fill) = when (tone) {
        "live" -> OrreryTokens.Role.live to OrreryTokens.Role.liveFill
        "flagged" -> OrreryTokens.Role.attention to OrreryTokens.Role.attentionFill
        "ok" -> OrreryTokens.Role.ok to OrreryTokens.Role.okFill
        else -> null to null
    }
    LineFrame(
        kind = "run",
        accent = accent,
        fill = fill,
        onTap = {
            if (isOpen && live && closed !in expanded) onToggle(closed)
            if (!preview) onToggle(key)
        },
        opened = {
            if (isOpen) {
                val bases = callBases(calls, title)
                val visible = calls.indices.filter { !preview || previewCall(running(calls[it]), it, calls.size) }
                val earlier = calls.size - visible.size
                Column(modifier = Modifier.padding(top = OrreryTokens.Space.two)) {
                    if (earlier > 0) {
                        Text(
                            if (earlier == 1) "1 earlier operation" else "$earlier earlier operations",
                            modifier = Modifier.clickable { onToggle(key) }.padding(vertical = OrreryTokens.Space.four),
                            color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small,
                        )
                    }
                    visible.forEach { index ->
                        val call = calls[index]
                        ToolLine(
                            call, running = running(call), expanded = expanded,
                            onToggle = { id ->
                                if (preview) onToggle(key)
                                onToggle(id)
                            },
                            marks = marks, base = bases[index], tail = tailOf(call), now = now,
                        )
                    }
                }
            }
        },
    ) {
        LineCaret(isOpen)
        Column(modifier = Modifier.weight(1f)) {
            val count = activityCount(calls.size)
            FindText(
                text = markedText(AnnotatedString(title.ifEmpty { count }), 0, if (title.isEmpty()) null else marks),
                color = OrreryTokens.Ink.two,
                style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
            )
            Text(
                text = if (title.isEmpty()) toolCounts(calls) else count,
                color = OrreryTokens.Ink.three,
                style = OrreryTokens.Type.small,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Column(horizontalAlignment = Alignment.End) {
            Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
                if (active) LineMark("running", OrreryTokens.Role.live)
                if (tone == "ok") LineMark("✓", OrreryTokens.Role.ok)
                if (flags > 0) LineMark("$flags flagged", OrreryTokens.Role.attention)
                val end = if (active) now() else if (complete) calls.maxOf { it.ended } else 0L
                ActivityTime(calls.first().time, end, accent ?: OrreryTokens.Ink.three)
            }
            Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
                val added = calls.sumOf { it.added }
                val removed = calls.sumOf { it.removed }
                if (added > 0) LineMark("+$added", OrreryTokens.Role.ok)
                if (removed > 0) LineMark("−$removed", OrreryTokens.Role.bad)
                if (showActivityTrail(live, title.isNotEmpty(), calls.size)) {
                    calls.forEach { call -> CallDot(dotColourOf(call, runningIds)) }
                }
            }
        }
    }
}

@Composable
private fun CallDot(colour: Color) {
    Box(
        modifier = Modifier
            .testTag("dot")
            .size(OrreryTokens.Size.dot)
            .clip(CircleShape)
            .background(colour),
    )
}

/**
 * A call's dot: the live tone while it runs, the bad tone when it failed, the quiet tone when it finished, and the firm
 * line when it has no result and is not running.
 */
private fun dotColourOf(call: ToolCall, runningIds: Set<String>): Color = when {
    call.id in runningIds -> OrreryTokens.Role.live
    call.result == null -> OrreryTokens.Line.firm
    call.error -> OrreryTokens.Role.bad
    else -> OrreryTokens.Ink.four
}

/**
 * Names the calls' tools in order of first appearance, with a count when a name repeats, joined with commas. A design's or
 * a contract's tool goes by its short name, as its line does.
 */
private fun toolCounts(calls: List<ToolCall>): String {
    val counts = LinkedHashMap<String, Int>()
    calls.forEach { counts.merge(shownNameOf(it), 1, Int::plus) }
    return counts.entries.joinToString(", ") { (name, count) ->
        if (count > 1) "$name ×$count" else name
    }
}

/** The model's thinking as one line, its word `thinking`; a tap opens its text under the line, and a second tap folds it. */
@Composable
internal fun ThinkingLine(text: String, key: String, expanded: Set<String>, onToggle: (String) -> Unit) {
    val isOpen = key in expanded
    LineFrame(
        kind = "thinking",
        onTap = { onToggle(key) },
        opened = { if (isOpen) OpenedText(text, OrreryTokens.Ink.three) },
    ) {
        LineCaret(isOpen)
        Text(text = "thinking", color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small, maxLines = 1)
    }
}

/**
 * A step's brief, or an engine prompt, folded to one line: `Brief` with `from the engine`, or `Engine` with the text's
 * first line. A tap opens the whole text under the line, and a second tap folds it.
 */
@Composable
internal fun EngineFold(
    brief: Boolean,
    text: String,
    key: String,
    expanded: Set<String>,
    onToggle: (String) -> Unit,
    marks: EntryMarks? = null,
) {
    val isOpen = key in expanded
    val words = if (brief) AnnotatedString("from the engine") else markedText(AnnotatedString(text.lineSequence().first()), 0, marks)
    LineFrame(
        kind = "fold",
        onTap = { onToggle(key) },
        opened = { if (isOpen) OpenedText(text, OrreryTokens.Ink.three, marks) },
    ) {
        LineCaret(isOpen)
        Text(
            text = if (brief) "Brief" else "Engine",
            color = OrreryTokens.Ink.two,
            style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
            maxLines = 1,
        )
        FindText(
            text = words,
            modifier = Modifier.weight(1f),
            color = OrreryTokens.Ink.three,
            style = OrreryTokens.Type.small,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * A task that ended, as the line of the conversation where it ended: its agent or shell glyph, its name (the subagent's
 * type, or `shell`), its description, and its end word, in the bad tone when it failed. A running task is no line of the
 * transcript; it is a line above the composer.
 */
@Composable
internal fun TaskLine(type: String, subagentType: String, description: String, status: String, marks: EntryMarks? = null) {
    val name = taskNameOf(type, subagentType)
    val endColour = if (status == "failed") OrreryTokens.Role.bad else OrreryTokens.Ink.three
    val descriptionBase = name.length + 1
    LineFrame(kind = "task") {
        ToolGlyph(if (type == "shell") "shell" else "agent")
        FindText(
            text = markedText(AnnotatedString(name), 0, marks),
            color = OrreryTokens.Ink.two,
            style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
            maxLines = 1,
        )
        // A description that holds a match draws whole, so the match is on the line rather than past its ellipsis.
        FindText(
            text = markedText(AnnotatedString(description), descriptionBase, marks),
            modifier = Modifier.weight(1f),
            color = OrreryTokens.Ink.three,
            style = OrreryTokens.Type.small,
            maxLines = if (holdsMatch(marks, descriptionBase, description.length)) Int.MAX_VALUE else 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(text = taskEndWordOf(status), color = endColour, style = OrreryTokens.Type.small, maxLines = 1)
    }
}

/** The name a task line draws: `shell` for a shell, else the subagent's type, or `agent` when it has none. */
internal fun taskNameOf(type: String, subagentType: String): String =
    if (type == "shell") "shell" else subagentType.ifEmpty { "agent" }

/** The word a task's line ends with: a finished task reads `finished`, and every other status reads as it is. */
private fun taskEndWordOf(status: String): String = if (status == "done") "finished" else status

/**
 * A session event as one line: its notice word as the label, then its text. An error is drawn in the bad tone and marked
 * with a cross.
 */
@Composable
internal fun NoticeLine(notice: ConvoEntry.Notice, marks: EntryMarks? = null) {
    val tone = if (notice.error) OrreryTokens.Role.bad else OrreryTokens.Ink.three
    val label = noticeLabel(notice.sort).inLabelCase()
    LineFrame(kind = "notice") {
        FindText(
            text = markedText(AnnotatedString(label), 0, marks),
            color = tone,
            style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
            maxLines = 1,
        )
        // The text follows the label and a line break, as findParts joins them.
        FindText(
            text = markedText(AnnotatedString(notice.text), label.length + 1, marks),
            modifier = Modifier.weight(1f),
            color = tone,
            style = OrreryTokens.Type.small,
        )
        if (notice.error) LineMark("✗", OrreryTokens.Role.bad)
    }
}
