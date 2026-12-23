package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.currentTool

private const val STATE_WAITING = "waiting"
private const val STATE_WORKING = "working"
private const val TERMINAL_WORDS = "a terminal with no conversation"
private const val WAITS_ON_YOU = "waits on you"

/** The words an unbound pane's row says, with the command the owner runs to bind it again. */
internal const val UNBOUND_COMMAND = "claude --resume"
internal const val UNBOUND_LINE = "Not bound to a conversation. Restart it with $UNBOUND_COMMAND."

/** A conversation's second line at [now], in unix seconds. */
internal fun convoLineOf(convo: Convo, now: Long): String {
    val pane = convo.pane
    if (pane.unbound) return UNBOUND_LINE
    return when (pane.state) {
        "" -> TERMINAL_WORDS
        STATE_WAITING -> waitingLine(pane)
        STATE_WORKING -> workingLine(pane, now)
        else -> lastWords(pane)
    }
}

// A headless session's last words; a tmux pane's summary is its title, so a pane has none here.
private fun lastWords(pane: Pane): String = if (pane.headless) pane.summary else ""

// What a waiting row asks: its question's title led by "?", else a headless session's last words, else that it waits on
// you. A tmux pane's summary is its title, so a pane never repeats it here.
internal fun waitingLine(pane: Pane): String = when {
    pane.question.isNotEmpty() -> "? ${parseQuestion(pane.question).title}"
    pane.headless && pane.summary.isNotEmpty() -> pane.summary
    else -> WAITS_ON_YOU
}

// The tool and its argument with a clock while a pane works: the clock runs from the tool's start, and a tool with no
// start draws none. A working row with no tool reads its last words.
private fun workingLine(pane: Pane, now: Long): String {
    val tool = pane.currentTool()
    if (tool == null || tool.name.isEmpty()) return lastWords(pane)
    val call = listOf(
        transcriptToolName(tool.name.substringAfterLast("__")),
        commandPreview(tool.name, tool.input, clipped = true),
    ).filter { it.isNotEmpty() }.joinToString(" ")
    val clock = if (tool.start > 0L) clockText((now - tool.start).coerceAtLeast(0L)) else ""
    return listOf(call, clock).filter { it.isNotEmpty() }.joinToString(" · ")
}

// A running tool's clock, minutes and seconds: "0:46", "12:05".
private fun clockText(seconds: Long): String = "${seconds / 60}:${(seconds % 60).toString().padStart(2, '0')}"
