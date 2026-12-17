package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.currentTool

/**
 * What an epic or contract row says: its [name], a contract's [version] (empty for an epic), an epic's [count] (empty
 * with no detail, and for a contract), its state [words], its [blocker] (empty when nothing blocks it), its [newest]
 * sentence (empty when the server gives none, and for a contract), and its [mark], which a contract's row does not draw.
 */
internal data class EpicRowWords(
    val name: String,
    val version: String,
    val count: String,
    val words: String,
    val blocker: String,
    val newest: String,
    val mark: EpicMarkModel?,
)

private const val QUESTION_LEAD = "? "
private const val CONTRACT_PROPOSED = "proposed"
private const val READY_TO_ACCEPT = "ready for you to read and accept"
private const val SET_ASIDE = "set_aside"
private const val ENDED_WITH_GAPS = "ended_with_gaps"
private const val RELEASED = "released"
private const val PAUSED_BY_LIMIT = "limit"
private const val RELEASE_FAILED = "failed"
private const val STATE_WAITING = "waiting"
private const val STATE_WORKING = "working"
private const val TERMINAL_WORDS = "a terminal with no conversation"
private const val WAITS_ON_YOU = "waits on you"
private const val RELEASING = "releasing"

/**
 * What a row says of its epic or contract at [now], in unix seconds. A proposed contract draws as the contract, its
 * blocker counting the [questions] of its design that concern it. Under a design, [orderWait] is what the design's start
 * order holds an epic for: its second line says that in place of its state and its count, and its mark reaches no
 * requirement, so its rim is grey until it starts.
 */
internal fun epicRowWords(hung: Hung, now: Long, questions: Int = 0, orderWait: String = ""): EpicRowWords = when (hung) {
    is ContractNode -> contractWords(hung.contract, questions, hung.left)
    is EpicNode -> hung.contract?.takeIf { it.state == CONTRACT_PROPOSED }?.let { contractWords(it, questions, hung.left) }
        ?: epicWords(hung, now).let { words ->
            if (orderWait.isEmpty()) {
                words
            } else {
                words.copy(words = orderWait, count = "", mark = unreachedMarkOf(hung.detail))
            }
        }
}

/** A row's second line: its state words, then an epic's count after a middot. */
internal fun secondLineOf(words: EpicRowWords): String =
    listOf(words.words, words.count).filter { it.isNotEmpty() }.joinToString(" · ")

/** A row's third line: its blocker led by a question mark, else its newest sentence; empty when neither is there. */
internal fun thirdLineOf(words: EpicRowWords): String =
    if (words.blocker.isNotEmpty()) QUESTION_LEAD + words.blocker else words.newest

/** The words an unbound pane's row says, with the command the owner runs to bind it again. */
internal const val UNBOUND_COMMAND = "claude --resume"
internal const val UNBOUND_LINE = "Not bound to a conversation. Restart it with $UNBOUND_COMMAND."

/** A design's name as a work link and the phone sheet's head draw it: its title, or its id when the title is blank. */
internal fun designNameOf(design: DesignRow): String = design.title.ifBlank { design.id }

/** A design's state line on the phone sheet's head: "design · " and its state as served. */
internal fun designStateLineOf(design: DesignRow): String = "design · ${deliveryStatus(design.state)?.pill?.text ?: design.state}"

/** A conversation's second line at [now], in unix seconds; a row with no pane has none, its own row draws its thing. */
internal fun convoLineOf(convo: Convo, now: Long): String {
    val pane = convo.pane ?: return ""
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

// A contract reads its version, then "contract", its state and its level of care, and, while it is proposed, what it
// leaves for its owner.
private fun contractWords(contract: ContractRow, questions: Int, left: List<ContractLeftRow>?): EpicRowWords {
    val state = if (contract.state == SET_ASIDE) "set aside" else contract.state
    val care = if (contract.care.isEmpty()) "" else "${contract.care} care"
    return EpicRowWords(
        name = contract.id.substringAfter('/'),
        version = "v${contract.version}",
        count = "",
        words = listOf("contract", state, care).filter { it.isNotEmpty() }.joinToString(" · "),
        blocker = if (contract.state == CONTRACT_PROPOSED) contractLeftWords(contract, questions, left) else "",
        newest = "",
        mark = null,
    )
}

/**
 * What a proposed [contract] leaves for its owner, as its row's blocker names it: its open decisions, the [questions] of
 * its design that concern it, and, from what Contracts.Get says is [left], its additions neither kept nor struck, a step
 * that cannot be undone and has not been shown, a refused write and a working copy not yet proposed, joined by middots:
 * "1 decision · 1 added row · a step that cannot be undone". With none, it is ready to be read and accepted. A [left]
 * not read yet names only the decisions and the questions.
 */
internal fun contractLeftWords(contract: ContractRow, questions: Int, left: List<ContractLeftRow>?): String {
    fun count(kind: String): Int = left.orEmpty().count { it.kind == kind }
    val decisions = contract.openDecisions.toInt()
    val unshown = count("not_shown")
    val refused = count("refused")
    val parts = listOf(
        if (decisions == 0) "" else pluralOf(decisions, "decision"),
        if (questions == 0) "" else pluralOf(questions, "question"),
        count("addition").let { if (it == 0) "" else pluralOf(it, "added row") },
        when (unshown) {
            0 -> ""
            1 -> "a step that cannot be undone"
            else -> "$unshown steps that cannot be undone"
        },
        when (refused) {
            0 -> ""
            1 -> "a refused write"
            else -> "$refused refused writes"
        },
        if (count("revising") == 0) "" else "a working copy not yet proposed",
    ).filter { it.isNotEmpty() }
    return if (parts.isEmpty()) READY_TO_ACCEPT else parts.joinToString(" · ")
}

// An epic reads its count, its state word with the time since its phase began, its blocker, its newest sentence, and its
// mark.
internal fun epicWords(node: EpicNode, now: Long): EpicRowWords {
    val listed = node.epic
    val detail = node.detail
    val state = stateWordOf(listed, detail)
    val timed = sinceText(listed.phaseAt, now, listed.live)
    val blocker = blockerWordsOf(listed, detail, now)
    return EpicRowWords(
        name = listed.slug,
        version = "",
        count = detail?.let { rowCountOf(it, now) }.orEmpty(),
        words = if (state.isEmpty()) "" else listOf(state, timed).filter { it.isNotEmpty() }.joinToString(" · "),
        blocker = blocker,
        newest = detail?.newest.orEmpty(),
        mark = epicMarkOf(detail?.requirements.orEmpty(), detail?.centre.orEmpty()),
    )
}

// An epic row's count, as the web's epicLine counts it: the requirements the server states as proven, out of all of them,
// as the epic's mark counts them, else its line's count of build tasks done.
private fun rowCountOf(detail: EpicDetail, now: Long): String {
    val requirements = detail.requirements
    if (requirements.isEmpty()) return epicLineOf(detail, now).count
    return "${requirements.count { it.state == PROVEN }} of ${requirements.size} proven"
}

private const val PROVEN = "proven"

// The state word of an epic: ended with gaps once its outcome says so, live or not; once it has ended, released and the
// version it released (shipped when it holds no release tag) or ended short; paused by you or on a usage limit, then
// parked; then the part of its track its phase is in. An epic with no detail has none while it is live.
private fun stateWordOf(listed: EpicRow, detail: EpicDetail?): String {
    if (listed.outcome == ENDED_WITH_GAPS) return "ended with gaps"
    if (!listed.live) {
        if (listed.outcome != RELEASED) return "ended short"
        return if (listed.releaseTag.isEmpty()) "shipped" else releasedWordsOf(listed.releaseTag)
    }
    if (listed.paused) return if (listed.pauseSource == PAUSED_BY_LIMIT) "paused on a usage limit" else "paused by you"
    if (listed.parked.isNotEmpty()) return "parked"
    return if (detail == null) "" else trackPartOf(listed.outcome, detail) ?: ""
}

// The track part a phase is in: planning or building while accepted, building while built, reviewing or correcting,
// releasing while clean, releasing or stopped, and report once released or closed. Null for any other phase.
internal fun trackPartOf(phase: String, detail: EpicDetail): String? = when (phase) {
    "accepted" -> if (detail.buildTasks.isEmpty()) "planning" else "building"
    "built", "reviewing", "correcting" -> "building"
    "clean", "releasing", "stopped" -> RELEASING
    "released", "done", "ended_with_gaps", "closed_superseded", "closed_shipped", "closed_abandoned" ->
        "report"
    else -> null
}

// The first thing an epic waits on, as its row says it: a question with its wait, a failed release step with its
// reason, a park's reason, or any other blocker's text. An ended epic waits on nothing.
private fun blockerWordsOf(listed: EpicRow, detail: EpicDetail?, now: Long): String {
    if (detail == null) return ""
    val need = epicNeedsOf(listOf(listed), mapOf(listed.id to detail)).firstOrNull() ?: return ""
    return when (need.kind) {
        NeedKind.QUESTION -> blockerOf(detail)?.let { blockerTextOf(it, now) }.orEmpty()
        NeedKind.RELEASE -> detail.releaseProof.firstOrNull { it.state == RELEASE_FAILED }
            ?.let { "Release step ${it.position} failed: ${it.reason}" }.orEmpty()
        NeedKind.PARK -> detail.parked
        NeedKind.OTHER -> otherBlockerOf(detail)?.text.orEmpty()
    }
}

// The question led by a question mark when a pane waits on you; a waiting pane with no question waits on you.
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

// An elapsed time since a stamp: "49 min" while live, "49 min ago" once ended. A stamp of zero reads none, and a clock
// behind the stamp reads zero.
private fun sinceText(since: Long, now: Long, live: Boolean): String {
    if (since <= 0L) return ""
    val elapsed = durationText((now - since).coerceAtLeast(0L))
    return if (live) elapsed else "$elapsed ago"
}
