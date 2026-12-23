package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.NoticeRow
import io.github.joshsymonds.orrery.api.Pane
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

/** What leads a notice row: a session's or pane's state glyph, or an icon by the notice's kind. */
internal sealed interface NoticeLead {
    data class State(val state: String) : NoticeLead

    data class Icon(val glyph: Glyph) : NoticeLead
}

/**
 * The tone a notice's rail and its lead take (round 8): attention while it waits on the owner, bad for
 * a failure, and none otherwise.
 */
internal enum class NoticeTone { ATTENTION, BAD, NONE }

/**
 * What a notice row says, as round 8's flat notice draws it (web/src/noticewords.ts noticeHead): its [lead], the [dir] its
 * first line begins with in the place colour (empty for an alert and an account),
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
private const val STATE_WAITING = "waiting"
private const val STATE_FAILED = "failed"
private const val STATE_IDLE = "idle"
private val DAY_HEAD: DateTimeFormatter = DateTimeFormatter.ofPattern("EEEE d MMMM", Locale.ENGLISH)

/** What a notice row says against the [tree] read, null when no tree was read. */
internal fun noticeWordsOf(row: NoticeRow, tree: TreeData?): NoticeWords {
    val body = row.body.substringBefore('\n')
    return when {
        // An account's question about its limit leads with the clock and says its title, untoned.
        row.account.isNotEmpty() -> NoticeWords(NoticeLead.Icon(Glyph.CLOCK), "", row.title, NoticeTone.NONE, body)
        row.alert.isNotEmpty() -> NoticeWords(NoticeLead.Icon(Glyph.BELL), "", row.title, NoticeTone.BAD, body)
        else -> conversationNoticeWords(row, tree, body)
    }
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


/** A time in unix seconds as the clock reads it in [zone], "13:04": no time reads as nothing. */
internal fun clockTime(time: Long, zone: ZoneId = ZoneId.systemDefault()): String =
    if (time <= 0L) "" else CLOCK_TIME.format(Instant.ofEpochSecond(time).atZone(zone))
