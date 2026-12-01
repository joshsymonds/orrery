package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.NoticeRow
import io.github.joshsymonds.orrery.api.Pane
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

/** What leads a notice row: an epic's mark, a session's or pane's state glyph, or an icon by the notice's kind. */
internal sealed interface NoticeLead {
    data class Mark(val mark: EpicMarkModel) : NoticeLead

    data class State(val state: String) : NoticeLead

    data class Icon(val glyph: Glyph) : NoticeLead
}

/**
 * The tone a notice's rail and its lead take (round 8): attention while it waits on the owner, ok for an epic's report or a
 * design's release, bad for a failure, and none otherwise.
 */
internal enum class NoticeTone { ATTENTION, OK, BAD, NONE }

/**
 * What a notice row says, as round 8's flat notice draws it (web/src/noticewords.ts noticeHead): its [lead], the [dir] its
 * first line begins with in the place colour (empty for an epic, an alert and a design no listed conversation works),
 * [what] it says in bold, the [tone] of its rail and its lead, and the [body] under it, the first line of what the server
 * sent.
 */
internal data class NoticeWords(
    val lead: NoticeLead,
    val dir: String,
    val what: String,
    val tone: NoticeTone,
    val body: String,
)

// A session's or pane's title the server builds by its key joins its directory and its id with this. A title without it
// is the notice's own words.
private const val TITLE_SEPARATOR = " · "
private const val BLOCK_QUESTION = "question"
private const val BLOCK_RELEASE_STEP = "release_step"
private const val BLOCK_REPORT = "report"
private const val BLOCK_CONTRACT = "contract"
private const val STATE_WAITING = "waiting"
private const val STATE_FAILED = "failed"
private const val STATE_DONE = "done"
private const val STATE_IDLE = "idle"
private val DAY_HEAD: DateTimeFormatter = DateTimeFormatter.ofPattern("EEEE d MMMM", Locale.ENGLISH)

/** What a notice row says at [now], in unix seconds, against the [tree] read, null when no tree was read. */
internal fun noticeWordsOf(row: NoticeRow, tree: TreeData?, now: Long): NoticeWords {
    val body = row.body.substringBefore('\n')
    return when {
        // An account's question about its limit leads with the clock and says its title, untoned.
        row.account.isNotEmpty() -> NoticeWords(NoticeLead.Icon(Glyph.CLOCK), "", row.title, NoticeTone.NONE, body)
        row.alert.isNotEmpty() -> NoticeWords(NoticeLead.Icon(Glyph.BELL), "", row.title, NoticeTone.BAD, body)
        row.epic.isNotEmpty() -> epicNoticeWords(row, tree, now, body)
        row.design.isNotEmpty() -> designNoticeWords(row, tree, body)
        else -> conversationNoticeWords(row, tree, body)
    }
}

// A design's notice (round 8, scenarios-notice.js N) leads by what of the design it is about: a question with the waiting
// glyph, the steelman's return with the steel icon, a proposed contract with the doc, a released epic with the check and
// an epic that cannot start with the question icon. It names the directory of the conversation that works the design,
// else none, and says the server's title. It waits on the owner while it says waiting, and a release is ok.
private fun designNoticeWords(row: NoticeRow, tree: TreeData?, body: String): NoticeWords {
    val listed = tree?.designs?.firstOrNull { it.id == row.design }
    val pane = listed?.let { conversationOfDesign(it.conversation, tree.panes) }
    val dir = pane?.cwd.orEmpty().trimEnd('/').substringAfterLast('/')
    val lead = when {
        row.designQuestion.isNotEmpty() -> NoticeLead.State(STATE_WAITING)
        row.designStep.isNotEmpty() -> NoticeLead.Icon(Glyph.STEEL)
        row.designContract.isNotEmpty() -> NoticeLead.Icon(Glyph.DOC)
        row.state == STATE_DONE -> NoticeLead.Icon(Glyph.CHECK)
        else -> NoticeLead.Icon(Glyph.QUESTION)
    }
    val tone = when (row.state) {
        STATE_WAITING -> NoticeTone.ATTENTION
        STATE_DONE -> NoticeTone.OK
        else -> NoticeTone.NONE
    }
    return NoticeWords(lead, dir, row.title, tone, body)
}

// An epic leads with the mark its inbox card draws and says its slug and its block's words. An epic the tree does not list
// leads with its block's icon and says the text after the last / of its id. It waits on the owner unless its block is a
// report (ok) or a failed release step (bad).
private fun epicNoticeWords(row: NoticeRow, tree: TreeData?, now: Long, body: String): NoticeWords {
    val words = blockWordsOf(row.blockKind)
    val tone = blockToneOf(row.blockKind)
    val listed = tree?.epics?.firstOrNull { it.id == row.epic }
        ?: return NoticeWords(NoticeLead.Icon(blockIconOf(row.blockKind)), "", "${row.epic.substringAfterLast('/')} $words", tone, body)
    val node = EpicNode(listed, tree.details[listed.id], contract = null)
    val lead = epicWords(node, now).mark?.let(NoticeLead::Mark) ?: NoticeLead.Icon(blockIconOf(row.blockKind))
    return NoticeWords(lead, "", "${listed.slug} $words", tone, body)
}

// A session or a pane leads with its state's glyph and names its listed directory's last element, else the title before
// the separator; it says its state's words, or the title itself when the server sent one with no separator, which is the
// notice's own words. Its id is never named. A listed pane that is quiet leads with the idle glyph, says its quiet words
// and is untoned; else waiting on the owner is attention and a failure bad.
private fun conversationNoticeWords(row: NoticeRow, tree: TreeData?, body: String): NoticeWords {
    val key = row.pane.ifEmpty { row.session }
    val pane = tree?.panes?.firstOrNull { it.id == key }
    val directory = pane?.cwd.orEmpty()
    val separated = TITLE_SEPARATOR in row.title
    val titled = if (separated) row.title.substringBefore(TITLE_SEPARATOR) else ""
    val dir = directory.trimEnd('/').substringAfterLast('/').ifEmpty { titled }
    val quiet = if (tree != null && pane != null && row.state == STATE_WAITING) quietWordsOf(pane, tree.archived) else null
    if (quiet != null) return NoticeWords(NoticeLead.State(STATE_IDLE), dir, quiet, NoticeTone.NONE, body)
    val own = row.title.isNotEmpty() && !separated
    val tone = when (row.state) {
        STATE_WAITING -> NoticeTone.ATTENTION
        STATE_FAILED -> NoticeTone.BAD
        else -> NoticeTone.NONE
    }
    return NoticeWords(NoticeLead.State(row.state), dir, if (own) row.title else stateWordsOf(row.state), tone, body)
}

// The icon an epic's notice leads with when no listed project holds the epic, by its block kind: a doc for a contract, a
// check for a report, a question for a question, a warning for a failed release step, and the bell for none.
private fun blockIconOf(kind: String): Glyph = when (kind) {
    BLOCK_CONTRACT -> Glyph.DOC
    BLOCK_REPORT -> Glyph.CHECK
    BLOCK_QUESTION -> Glyph.QUESTION
    BLOCK_RELEASE_STEP -> Glyph.WARN
    else -> Glyph.BELL
}

// The tone of an epic's notice by its block kind: a report is ok, a failed release step bad, and any other waits on him.
private fun blockToneOf(kind: String): NoticeTone = when (kind) {
    BLOCK_REPORT -> NoticeTone.OK
    BLOCK_RELEASE_STEP -> NoticeTone.BAD
    else -> NoticeTone.ATTENTION
}

// A waiting pane that does not wait on you, by the inbox's waitsOnYou on the pane as the inbox reads it, is quiet: its words
// are the put-off words, or the idle word when it is archived. A put-off and archived pane reads put off. Null when it is not
// quiet.
private fun quietWordsOf(pane: Pane, archivedIds: Set<String>): String? {
    val read = pane.copy(archived = archivedOf(pane, archivedIds))
    return when {
        pane.state != STATE_WAITING || waitsOnYou(read) -> null
        pane.putOff -> PUT_OFF_WORDS
        else -> glyphWordOf(STATE_IDLE)
    }
}

// The words of an epic's block, as the web's notice says them; a notice with no block waits on you.
private fun blockWordsOf(kind: String): String = when (kind) {
    BLOCK_QUESTION -> "asks you a question"
    BLOCK_RELEASE_STEP -> "a release step failed"
    BLOCK_REPORT -> "finished"
    BLOCK_CONTRACT -> "has a contract for you"
    else -> "waits on you"
}

// The words of a session's or pane's state, as SYSTEM.md's state table words them.
private fun stateWordsOf(state: String): String = when (state) {
    "waiting" -> "waiting on you"
    "done" -> "done"
    "failed" -> "failed"
    "interrupted" -> "cut off"
    "lost" -> "lost its process"
    "stopped" -> "stopped"
    else -> ""
}

/** The head of a day of notices: "Today", "Yesterday", else the weekday and date, as "Monday 16 November". */
internal fun dayHeadOf(day: LocalDate, today: LocalDate): String = when (day) {
    today -> "Today"
    today.minusDays(1) -> "Yesterday"
    else -> DAY_HEAD.format(day)
}

