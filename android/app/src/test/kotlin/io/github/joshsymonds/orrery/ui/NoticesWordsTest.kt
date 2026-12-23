package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.NoticeRow
import io.github.joshsymonds.orrery.api.Pane
import java.time.LocalDate
import java.time.LocalDateTime
import java.time.ZoneId
import java.time.ZoneOffset
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class NoticesWordsTest {
    private companion object {
        const val SESSION_ID = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
        val NOW: Long = LocalDateTime.of(2026, 11, 20, 14, 0).toEpochSecond(ZoneOffset.UTC)
    }

    private fun row(
        pane: String = "",
        session: String = "",
        alert: String = "",
        state: String = "",
        title: String = "",
        body: String = "",
    ): NoticeRow = NoticeRow(
        pane = pane,
        session = session,
        alert = alert,
        state = state,
        title = title,
        body = body,
        time = NOW,
        read = false,
    )

    private fun pane(
        id: String,
        cwd: String,
        state: String,
        headless: Boolean,
        orreryId: String = "",
        archived: Boolean = false,
        putOff: Boolean = false,
    ): Pane = Pane(
        id = id,
        host = "example-host",
        session = "example-session",
        window = 0,
        pane = 0,
        cwd = cwd,
        command = "claude",
        state = state,
        summary = "",
        label = "",
        changed = NOW,
        seen = 0L,
        question = "",
        questionHash = "",
        headless = headless,
        orreryId = orreryId,
        archived = archived,
        putOff = putOff,
    )

    private fun treeOf(
        panes: List<Pane> = emptyList(),
        archived: Set<String> = emptySet(),
    ): TreeData = TreeData(panes, archived)

    @Test
    fun aListedSessionLeadsWithItsStateAndNamesItsDirectoryLastElement() {
        val tree = treeOf(panes = listOf(pane(SESSION_ID, "/home/user/alpha/", state = "waiting", headless = true)))

        val words = noticeWordsOf(
            row(session = SESSION_ID, state = "waiting", title = "/home/user/alpha · a1b2c3d4"),
            tree,
        )

        assertEquals(NoticeLead.State("waiting"), words.lead)
        assertEquals("alpha", words.dir)
        assertEquals("waiting on you", words.what)
        assertEquals(NoticeTone.ATTENTION, words.tone)
        assertFalse(SESSION_ID in words.dir || SESSION_ID in words.what)
    }

    @Test
    fun aListedPaneLeadsWithItsStateAndNamesItsDirectoryLastElement() {
        val tree = treeOf(panes = listOf(pane("%7", "/home/user/beta", state = "done", headless = false)))

        val words = noticeWordsOf(row(pane = "%7", state = "done", title = "beta · %7"), tree)

        assertEquals(NoticeLead.State("done"), words.lead)
        assertEquals("beta", words.dir)
        assertEquals("done", words.what)
        assertEquals(NoticeTone.NONE, words.tone)
    }

    @Test
    fun aWaitingPaneThatWaitsOnYouKeepsItsStateAndItsWords() {
        val tree = treeOf(panes = listOf(pane("%7", "/home/user/beta", state = "waiting", headless = false)))

        val words = noticeWordsOf(row(pane = "%7", state = "waiting", title = "beta · %7"), tree)

        assertEquals(NoticeLead.State("waiting"), words.lead)
        assertEquals("waiting on you", words.what)
    }

    @Test
    fun aWaitingPaneNotListedKeepsTheNoticesOwnStateAndWords() {
        val words = noticeWordsOf(row(pane = "%9", state = "waiting", title = "beta · %9"), treeOf())

        assertEquals(NoticeLead.State("waiting"), words.lead)
        assertEquals("beta", words.dir)
        assertEquals("waiting on you", words.what)
    }

    // Round 8 (audit 1 N1): a quiet waiting row is untoned, as the inbox draws it quiet.
    @Test
    fun aPutOffWaitingPaneLeadsWithTheIdleStateSaysItWaitsOnAQuestionPutOffAndIsUntoned() {
        val tree = treeOf(panes = listOf(pane("%7", "/home/user/beta", state = "waiting", headless = false, putOff = true)))

        val words = noticeWordsOf(row(pane = "%7", state = "waiting", title = "beta · %7"), tree)

        assertEquals(NoticeLead.State("idle"), words.lead)
        assertEquals("beta", words.dir)
        assertEquals("waiting on a question you put off", words.what)
        assertEquals(NoticeTone.NONE, words.tone)
    }

    @Test
    fun anArchivedWaitingHeadlessSessionLeadsWithTheIdleStateAndItsWord() {
        val tree = treeOf(panes = listOf(pane(SESSION_ID, "/home/user/alpha", state = "waiting", headless = true, archived = true)))

        val words = noticeWordsOf(row(session = SESSION_ID, state = "waiting", title = "/home/user/alpha · $SESSION_ID"), tree)

        assertEquals(NoticeLead.State("idle"), words.lead)
        assertEquals("idle", words.what)
    }

    @Test
    fun anArchivedWaitingTmuxPaneLeadsWithTheIdleStateAndItsWord() {
        val orreryId = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
        val tree = treeOf(
            panes = listOf(pane("%7", "/home/user/beta", state = "waiting", headless = false, orreryId = orreryId)),
            archived = setOf(orreryId),
        )

        val words = noticeWordsOf(row(pane = "%7", state = "waiting", title = "beta · %7"), tree)

        assertEquals(NoticeLead.State("idle"), words.lead)
        assertEquals("idle", words.what)
    }

    @Test
    fun aDoneNoticeWhosePaneIsWaitingAndPutOffKeepsItsStateAndWords() {
        val tree = treeOf(panes = listOf(pane("%7", "/home/user/beta", state = "waiting", headless = false, putOff = true)))

        val words = noticeWordsOf(row(pane = "%7", state = "done", title = "beta · %7"), tree)

        assertEquals(NoticeLead.State("done"), words.lead)
        assertEquals("done", words.what)
    }

    @Test
    fun aPaneBothArchivedAndPutOffReadsPutOff() {
        val orreryId = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
        val tree = treeOf(
            panes = listOf(
                pane("%7", "/home/user/beta", state = "waiting", headless = false, orreryId = orreryId, archived = true, putOff = true),
            ),
            archived = setOf(orreryId),
        )
        val listed = tree.panes.single()
        assertTrue(archivedOf(listed, tree.archived))

        val words = noticeWordsOf(row(pane = "%7", state = "waiting", title = "beta · %7"), tree)

        assertEquals(NoticeLead.State("idle"), words.lead)
        assertEquals("waiting on a question you put off", words.what)
    }

    @Test
    fun anUnlistedSessionNamesItsTitleBeforeTheSeparatorNeverItsIdAndAFailureIsBad() {
        val words = noticeWordsOf(
            row(session = SESSION_ID, state = "failed", title = "/home/user/gamma · $SESSION_ID"),
            treeOf(),
        )

        assertEquals(NoticeLead.State("failed"), words.lead)
        assertEquals("/home/user/gamma", words.dir)
        assertEquals("failed", words.what)
        assertEquals(NoticeTone.BAD, words.tone)
        assertFalse(SESSION_ID in words.dir || SESSION_ID in words.what)
    }

    // Round 8 (audit 1 N2): a title the server sends with no key separator is the notice's own words, read in place of the
    // state's word, where the phone named the row by it and said the state's word.
    @Test
    fun aTitleWithNoSeparatorIsTheNoticesOwnWords() {
        val tree = treeOf(panes = listOf(pane("%7", "/home/user/beta", state = "done", headless = false)))

        val words = noticeWordsOf(row(pane = "%7", state = "done", title = "Released v0.47.0 to the fleet"), tree)

        assertEquals("beta", words.dir)
        assertEquals("Released v0.47.0 to the fleet", words.what)
        assertEquals(NoticeLead.State("done"), words.lead)
    }

    // Round 8 (audit 1 N2): the second line is the first line of the notice's body.
    @Test
    fun theBodyIsItsFirstLine() {
        val words = noticeWordsOf(
            row(session = SESSION_ID, body = "Q1. Bump the embedded tz database?\nThe rest of the question."),
            treeOf(),
        )

        assertEquals("Q1. Bump the embedded tz database?", words.body)
    }

    @Test
    fun aSessionStateIsWordedAsTheSystemStateTableWordsIt() {
        val states = listOf("waiting", "done", "failed", "interrupted", "stopped")

        val words = states.map { state ->
            noticeWordsOf(row(session = SESSION_ID, state = state, title = "/home/user/gamma · $SESSION_ID"), treeOf()).what
        }

        assertEquals(listOf("waiting on you", "done", "failed", "cut off", "stopped"), words)
    }

    @Test
    fun anAlertLeadsWithTheBellSaysItsTitleAndIsBad() {
        val words = noticeWordsOf(row(alert = "disk", title = "Disk alert"), treeOf())

        assertEquals(NoticeLead.Icon(Glyph.BELL), words.lead)
        assertEquals("", words.dir)
        assertEquals("Disk alert", words.what)
        assertEquals(NoticeTone.BAD, words.tone)
    }

    @Test
    fun dayHeadsAreTodayYesterdayThenTheWeekdayAndDate() {
        val today = LocalDate.of(2026, 11, 20)

        assertEquals("Today", dayHeadOf(today, today))
        assertEquals("Yesterday", dayHeadOf(today.minusDays(1), today))
        assertEquals("Monday 16 November", dayHeadOf(LocalDate.of(2026, 11, 16), today))
    }

    @Test
    fun theClockIsHoursAndMinutesInTheGivenZone() {
        val time = LocalDateTime.of(2026, 11, 16, 14, 31).toEpochSecond(ZoneOffset.UTC)

        assertEquals("14:31", clockTime(time, ZoneOffset.UTC))
        assertEquals("23:31", clockTime(time, ZoneId.of("Asia/Tokyo")))
    }
}
