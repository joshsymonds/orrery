package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRow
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
        const val DESIGN_ID = "example-repo/tide-alerts"
        val NOW: Long = LocalDateTime.of(2026, 11, 20, 14, 0).toEpochSecond(ZoneOffset.UTC)
    }

    private fun row(
        pane: String = "",
        session: String = "",
        epic: String = "",
        alert: String = "",
        state: String = "",
        title: String = "",
        blockKind: String = "",
        body: String = "",
        design: String = "",
        designEpic: String = "",
        designContract: String = "",
        designQuestion: String = "",
        designStep: String = "",
    ): NoticeRow = NoticeRow(
        pane = pane,
        session = session,
        epic = epic,
        alert = alert,
        state = state,
        title = title,
        body = body,
        blockKind = blockKind,
        blockRef = "",
        time = NOW,
        read = false,
        design = design,
        designEpic = designEpic,
        designContract = designContract,
        designQuestion = designQuestion,
        designStep = designStep,
    )

    private fun epic(id: String, outcome: String, live: Boolean): EpicRow = EpicRow(
        id = id,
        repository = "example-repo",
        slug = id.substringAfter('/'),
        outcome = outcome,
        changed = NOW,
        live = live,
        runningSteps = emptyList(),
        endedSteps = 0,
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
        vararg epics: EpicRow,
        panes: List<Pane> = emptyList(),
        archived: Set<String> = emptySet(),
        details: Map<String, EpicDetail> = emptyMap(),
        designs: List<DesignRow> = emptyList(),
    ): TreeData = TreeData(panes, archived, epics.toList(), details, emptyList(), "", designs)

    // Round 8 (audit 1 N5; scenarios-notice.js N): a design's notice leads by what of the design it is about, names the
    // directory of the conversation that works the design, says the server's title, and waits on him unless it is a
    // release, which is ok.
    @Test
    fun aDesignsNoticesLeadByWhatTheyAreAboutAndNameItsConversationsDirectory() {
        val design = DesignRow(
            id = DESIGN_ID,
            title = "tide-alerts",
            conversation = SESSION_ID,
            created = NOW,
            ofOne = false,
            state = "",
            contracts = emptyList(),
        )
        val tree = treeOf(
            panes = listOf(pane(SESSION_ID, "/home/user/tidepool", state = "working", headless = true)),
            designs = listOf(design),
        )
        val rows = listOf(
            row(design = DESIGN_ID, designQuestion = "Q1", state = "waiting", title = "tide-alerts · Q1", body = "Who hears?\nmore"),
            row(design = DESIGN_ID, designStep = "example-step", state = "waiting", title = "tide-alerts · steelman"),
            row(design = DESIGN_ID, designContract = "example-repo/change-feed", state = "waiting", title = "change-feed"),
            row(design = DESIGN_ID, designEpic = "example-repo/change-feed", state = "done", title = "change-feed"),
            row(design = DESIGN_ID, designEpic = "example-repo/alert-history", state = "waiting", title = "alert-history cannot start"),
        )

        val words = rows.map { noticeWordsOf(it, tree, NOW) }

        assertEquals(
            listOf(
                NoticeLead.State("waiting"),
                NoticeLead.Icon(Glyph.STEEL),
                NoticeLead.Icon(Glyph.DOC),
                NoticeLead.Icon(Glyph.CHECK),
                NoticeLead.Icon(Glyph.QUESTION),
            ),
            words.map { it.lead },
        )
        assertEquals(List(5) { "tidepool" }, words.map { it.dir })
        assertEquals(rows.map { it.title }, words.map { it.what })
        assertEquals(
            listOf(NoticeTone.ATTENTION, NoticeTone.ATTENTION, NoticeTone.ATTENTION, NoticeTone.OK, NoticeTone.ATTENTION),
            words.map { it.tone },
        )
        assertEquals("Who hears?", words.first().body)
    }

    @Test
    fun aDesignNoListedConversationWorksNamesNoDirectory() {
        val words = noticeWordsOf(row(design = DESIGN_ID, designContract = "example-repo/change-feed", state = "waiting", title = "change-feed"), treeOf(), NOW)

        assertEquals("", words.dir)
        assertEquals("change-feed", words.what)
    }

    // detailOf is an epic's detail with its centre state, and no requirements.
    private fun detailOf(epic: EpicRow, centre: String): EpicDetail =
        EpicDetail(epic = epic, steps = emptyList(), centre = centre)

    // Round 8 (web/src/noticewords.ts noticeHead, audit 1 N1 and N2): an epic's notice says its slug and its block's words
    // as one bold line, with no directory, where it was a name over its words.
    @Test
    fun aShippedEpicLeadsWithItsCheckMarkAndSaysItsSlugAndBlockWords() {
        val shipped = epic("example-repo/example-epic", outcome = "released", live = false)
        val tree = treeOf(shipped, details = mapOf(shipped.id to detailOf(shipped, "shipped")))

        val words = noticeWordsOf(row(epic = "example-repo/example-epic", blockKind = "question"), tree, NOW)

        val mark = EpicMarkModel(
            rim = emptyList(),
            centre = CentreMark("shipped", CentreTone.OK, CentreGlyph.CHECK),
            label = "no requirements yet, shipped",
        )
        assertEquals(NoticeLead.Mark(mark), words.lead)
        assertEquals("", words.dir)
        assertEquals("example-epic asks you a question", words.what)
    }

    @Test
    fun anEpicEndedShortLeadsWithItsDashMark() {
        val stopped = epic("example-repo/example-epic", outcome = "stopped", live = false)
        val tree = treeOf(stopped, details = mapOf(stopped.id to detailOf(stopped, "ended_short")))

        val words = noticeWordsOf(row(epic = "example-repo/example-epic"), tree, NOW)

        val mark = EpicMarkModel(
            rim = emptyList(),
            centre = CentreMark("ended short", CentreTone.QUIET, CentreGlyph.DASH),
            label = "no requirements yet, ended short",
        )
        assertEquals(NoticeLead.Mark(mark), words.lead)
    }

    @Test
    fun anEpicsBlockKindIsWordedAsTheWebWordsIt() {
        val tree = treeOf(epic("example-repo/example-epic", outcome = "released", live = false))
        val kinds = listOf("question", "release_step", "report", "contract", "")

        val words = kinds.map { kind ->
            noticeWordsOf(row(epic = "example-repo/example-epic", blockKind = kind), tree, NOW).what
        }

        assertEquals(
            listOf(
                "example-epic asks you a question",
                "example-epic a release step failed",
                "example-epic finished",
                "example-epic has a contract for you",
                "example-epic waits on you",
            ),
            words,
        )
    }

    // Round 8 (audit 1 N1): an epic's notice waits on him unless its block is a report, ok, or a failed release step, bad.
    @Test
    fun anEpicsToneIsAttentionUnlessItsBlockIsAReportOrAFailedReleaseStep() {
        val tree = treeOf(epic("example-repo/example-epic", outcome = "released", live = false))
        val kinds = listOf("question", "release_step", "report", "contract", "")

        val tones = kinds.map { kind -> noticeWordsOf(row(epic = "example-repo/example-epic", blockKind = kind), tree, NOW).tone }

        assertEquals(
            listOf(NoticeTone.ATTENTION, NoticeTone.BAD, NoticeTone.OK, NoticeTone.ATTENTION, NoticeTone.ATTENTION),
            tones,
        )
    }

    // Round 8 (audit 1 N3): an epic no listed project holds leads with its block's icon, where it led with the bell for all.
    @Test
    fun anUnlistedEpicLeadsWithItsBlocksIconAndSaysTheTextAfterTheLastSlash() {
        val kinds = listOf("contract", "report", "question", "release_step", "")

        val leads = kinds.map { kind -> noticeWordsOf(row(epic = "example-repo/example-epic", blockKind = kind), treeOf(), NOW).lead }

        assertEquals(
            listOf(Glyph.DOC, Glyph.CHECK, Glyph.QUESTION, Glyph.WARN, Glyph.BELL).map { NoticeLead.Icon(it) },
            leads,
        )
        assertEquals("example-epic waits on you", noticeWordsOf(row(epic = "example-repo/example-epic"), treeOf(), NOW).what)
    }

    @Test
    fun aListedSessionLeadsWithItsStateAndNamesItsDirectoryLastElement() {
        val tree = treeOf(panes = listOf(pane(SESSION_ID, "/home/user/alpha/", state = "waiting", headless = true)))

        val words = noticeWordsOf(
            row(session = SESSION_ID, state = "waiting", title = "/home/user/alpha · a1b2c3d4"),
            tree,
            NOW,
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

        val words = noticeWordsOf(row(pane = "%7", state = "done", title = "beta · %7"), tree, NOW)

        assertEquals(NoticeLead.State("done"), words.lead)
        assertEquals("beta", words.dir)
        assertEquals("done", words.what)
        assertEquals(NoticeTone.NONE, words.tone)
    }

    @Test
    fun aWaitingPaneThatWaitsOnYouKeepsItsStateAndItsWords() {
        val tree = treeOf(panes = listOf(pane("%7", "/home/user/beta", state = "waiting", headless = false)))

        val words = noticeWordsOf(row(pane = "%7", state = "waiting", title = "beta · %7"), tree, NOW)

        assertEquals(NoticeLead.State("waiting"), words.lead)
        assertEquals("waiting on you", words.what)
    }

    @Test
    fun aWaitingPaneNotListedKeepsTheNoticesOwnStateAndWords() {
        val words = noticeWordsOf(row(pane = "%9", state = "waiting", title = "beta · %9"), treeOf(), NOW)

        assertEquals(NoticeLead.State("waiting"), words.lead)
        assertEquals("beta", words.dir)
        assertEquals("waiting on you", words.what)
    }

    // Round 8 (audit 1 N1): a quiet waiting row is untoned, as the inbox draws it quiet.
    @Test
    fun aPutOffWaitingPaneLeadsWithTheIdleStateSaysItWaitsOnAQuestionPutOffAndIsUntoned() {
        val tree = treeOf(panes = listOf(pane("%7", "/home/user/beta", state = "waiting", headless = false, putOff = true)))

        val words = noticeWordsOf(row(pane = "%7", state = "waiting", title = "beta · %7"), tree, NOW)

        assertEquals(NoticeLead.State("idle"), words.lead)
        assertEquals("beta", words.dir)
        assertEquals("waiting on a question you put off", words.what)
        assertEquals(NoticeTone.NONE, words.tone)
    }

    @Test
    fun anArchivedWaitingHeadlessSessionLeadsWithTheIdleStateAndItsWord() {
        val tree = treeOf(panes = listOf(pane(SESSION_ID, "/home/user/alpha", state = "waiting", headless = true, archived = true)))

        val words = noticeWordsOf(row(session = SESSION_ID, state = "waiting", title = "/home/user/alpha · $SESSION_ID"), tree, NOW)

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

        val words = noticeWordsOf(row(pane = "%7", state = "waiting", title = "beta · %7"), tree, NOW)

        assertEquals(NoticeLead.State("idle"), words.lead)
        assertEquals("idle", words.what)
    }

    @Test
    fun aDoneNoticeWhosePaneIsWaitingAndPutOffKeepsItsStateAndWords() {
        val tree = treeOf(panes = listOf(pane("%7", "/home/user/beta", state = "waiting", headless = false, putOff = true)))

        val words = noticeWordsOf(row(pane = "%7", state = "done", title = "beta · %7"), tree, NOW)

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

        val words = noticeWordsOf(row(pane = "%7", state = "waiting", title = "beta · %7"), tree, NOW)

        assertEquals(NoticeLead.State("idle"), words.lead)
        assertEquals("waiting on a question you put off", words.what)
    }

    @Test
    fun anUnlistedSessionNamesItsTitleBeforeTheSeparatorNeverItsIdAndAFailureIsBad() {
        val words = noticeWordsOf(
            row(session = SESSION_ID, state = "failed", title = "/home/user/gamma · $SESSION_ID"),
            treeOf(),
            NOW,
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

        val words = noticeWordsOf(row(pane = "%7", state = "done", title = "Released v0.47.0 to the fleet"), tree, NOW)

        assertEquals("beta", words.dir)
        assertEquals("Released v0.47.0 to the fleet", words.what)
        assertEquals(NoticeLead.State("done"), words.lead)
    }

    // Round 8 (audit 1 N2): the second line is the first line of the notice's body.
    @Test
    fun theBodyIsItsFirstLine() {
        val words = noticeWordsOf(
            row(epic = "example-repo/example-epic", body = "Q1. Bump the embedded tz database?\nThe rest of the question."),
            treeOf(),
            NOW,
        )

        assertEquals("Q1. Bump the embedded tz database?", words.body)
    }

    @Test
    fun aSessionStateIsWordedAsTheSystemStateTableWordsIt() {
        val states = listOf("waiting", "done", "failed", "interrupted", "stopped")

        val words = states.map { state ->
            noticeWordsOf(row(session = SESSION_ID, state = state, title = "/home/user/gamma · $SESSION_ID"), treeOf(), NOW).what
        }

        assertEquals(listOf("waiting on you", "done", "failed", "cut off", "stopped"), words)
    }

    @Test
    fun anAlertLeadsWithTheBellSaysItsTitleAndIsBad() {
        val words = noticeWordsOf(row(alert = "disk", title = "Disk alert"), treeOf(), NOW)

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

        assertEquals("14:31", contractClock(time, ZoneOffset.UTC))
        assertEquals("23:31", contractClock(time, ZoneId.of("Asia/Tokyo")))
    }
}
