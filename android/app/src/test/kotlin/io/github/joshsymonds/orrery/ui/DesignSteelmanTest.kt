package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignSteelmanReturnRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import java.util.TimeZone
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// The steelman's records on a design's page as round 8 draws them (O.steelman, O.budget, O.ledger, O.finding;
// web/src/designsteelman.tsx): the budget's cells, each pass's line and return read as its fields, the ledger and its
// findings, closure under its own head, and the last line. Read through the semantics tree at a fixed clock, in UTC.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class DesignSteelmanTest {
    private companion object {
        const val BASE = 1_700_000_000L
        const val NOW = BASE + 192L

        // The typed return of a discovery pass that needs a decision, as round8-steelman-records serves it on its step.
        val RETURN = DesignSteelmanReturnRow(
            status = "done",
            pass = "discovery",
            verdict = "NEEDS_DECISION",
            strongestCase = "one store serves all four",
            strongestAlternative = "two stores, once alerts outgrow it",
            evidenceAndCoverage = "read all four drafts",
        )
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val originalZone: TimeZone = TimeZone.getDefault()
    private val abouts = mutableListOf<RowAbout>()

    @Before
    fun useUtc() {
        TimeZone.setDefault(TimeZone.getTimeZone("UTC"))
    }

    @After
    fun restoreZone() {
        TimeZone.setDefault(originalZone)
    }

    private fun step(id: String, kind: String, status: String = "done", verdict: String = "", counted: Boolean = false, steelman: DesignSteelmanReturnRow? = null) =
        DesignStepRow(step = id, kind = kind, subject = "", created = BASE, status = status, verdict = verdict, counted = counted, steelman = steelman)

    private fun item(
        id: String,
        disposition: String = "open",
        kind: String = "",
        reason: String = "",
        origin: String = "discovery",
        closureWord: String = "",
        closureNote: String = "",
        disposed: Long = 0L,
    ) = DesignLedgerItemRow(
        id = id,
        contract = "example-owner/office-alerts",
        origin = origin,
        impact = "Impact $id",
        evidence = "file.go:3",
        change = "Change $id",
        disposition = disposition,
        reason = reason,
        maker = if (kind.isEmpty()) null else RecordMakerRow(kind = kind, reason = if (kind == "conversation") "only the text changes" else ""),
        closureWord = closureWord,
        closureNote = closureNote,
        disposed = disposed,
    )

    private fun draw(stage: DesignStageRow, log: List<DesignLogRow> = emptyList(), talk: Boolean = true) {
        val record = DesignRecordRow(
            design = DesignRow("example-owner/tide-alerts", "Tide alerts", "example-session", BASE, false, "", emptyList()),
            log = log,
            stage = stage,
        )
        composeRule.setContent {
            MaterialTheme {
                DesignPage(record = record, now = NOW, thread = {}, onOpenContract = {}, onAbout = if (talk) ({ abouts += it }) else null)
            }
        }
    }

    private fun assertCell(pass: String, state: String, vararg text: String) {
        composeRule.onNodeWithTag(DESIGN_BUDGET_TAG_PREFIX + pass)
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, state))
            .assertTextEquals(*text)
    }

    @Test
    fun aRunningDiscoveryIsReadingTheDraftsWithItsClock() {
        draw(DesignStageRow(steps = listOf(step("d", "discovery", status = "running"))))

        assertCell("discovery", "running", "Discovery · 1", "running · 3:12")
        assertCell("closure", "left", "Closure · at most 1", "1 left · after discovery")
        composeRule.onNodeWithTag(DESIGN_PASS_TAG_PREFIX + "discovery").assertTextEquals("Discovery", "is reading the drafts · 3:12")
        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "steelman").assertTextEquals("STEELMAN", "discovery running")
    }

    // Re-specified for round 8 S2/S3/S4: a used pass says how it came back and no time, since the time it was used is not
    // served (the step's start is not it), and its line draws the verdict as a toned chip.
    @Test
    fun aUsedDiscoveryIsUsedWithItsVerdictAndItsReturnIsReadAsItsFields() {
        val stage = DesignStageRow(steps = listOf(step("d", "discovery", verdict = "NEEDS_DECISION", counted = true, steelman = RETURN)), ledger = listOf(item("D1")))

        draw(stage)

        assertCell("discovery", "used", "Discovery · 1", "used · needs your decision")
        assertCell("closure", "left", "Closure · at most 1", "1 left · the Director runs it after revising")
        composeRule.onNodeWithTag(DESIGN_PASS_TAG_PREFIX + "discovery").assertTextEquals("Discovery", "returned", "needs your decision")
        composeRule.onNodeWithText("needs your decision", useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(ChipToneKey, ChipTone.Attention))
            .assert(SemanticsMatcher.expectValue(ChipGlyphKey, Glyph.QUESTION))
        composeRule.onNode(SemanticsMatcher.expectValue(VerdictKey, "NEEDS_DECISION"), useUnmergedTree = true).assertExists()
        composeRule.onNodeWithTag(DESIGN_RETURN_TAG_PREFIX + "case:discovery").assertTextEquals("STRONGEST CASE FOR THIS DESIGN", "one store serves all four")
        composeRule.onNodeWithTag(DESIGN_RETURN_TAG_PREFIX + "alternative:discovery")
            .assertTextEquals("STRONGEST ALTERNATIVE, AND WHEN IT WINS", "two stores, once alerts outgrow it")
        composeRule.onNodeWithTag(DESIGN_RETURN_TAG_PREFIX + "coverage:discovery").performScrollTo()
            .assertTextEquals("EVIDENCE AND COVERAGE", "read all four drafts")
        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "steelman")
            .assertTextEquals("STEELMAN", "discovery used · 1 finding waits on you")
            .assert(SemanticsMatcher.expectValue(AttentionKey, true))
    }

    // Re-specified for round8-steelman-records R1: what blocked a pass is its return's own blocked_on, served typed, where
    // it was read from the report's evidence and coverage before that field existed.
    @Test
    fun aBlockedDiscoveryIsInRedWithThePassStillLeft() {
        val blocked = DesignSteelmanReturnRow(status = "blocked", pass = "discovery", verdict = "BLOCKED", blockedOn = "the drafts are not whole")

        draw(DesignStageRow(steps = listOf(step("d", "discovery", verdict = "BLOCKED", steelman = blocked))))

        assertCell("discovery", "blocked", "Discovery · 1", "came back blocked · still 1 left")
        composeRule.onNodeWithText("Blocked on: the drafts are not whole")
            .assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Error))
        composeRule.onNodeWithText("Nothing was examined, so the pass is still left.").assertExists()
    }

    @Test
    fun aFailedDiscoveryStartedAgainSaysSo() {
        draw(DesignStageRow(steps = listOf(step("d1", "discovery", status = ""), step("d2", "discovery", status = "running"))))

        composeRule.onNodeWithText("The discovery step failed: it ended with no return.")
            .assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Error))
        composeRule.onNodeWithText("Nothing was examined, so the pass is still left. The Director has started it again.").assertExists()
    }

    // Re-specified for round 8 S2: a skipped closure is locked and says the reason the skip was logged with.
    @Test
    fun aSkippedClosureIsNotUsedWithTheSkipsReason() {
        val log = listOf(DesignLogRow(seq = 4L, time = BASE + 60L, maker = RecordMakerRow(kind = "conversation"), what = "closure skipped", words = "only words changed"))

        draw(DesignStageRow(steps = listOf(step("d", "discovery", verdict = "READY", counted = true)), frozen = true, closureSkipped = true), log)

        assertCell("closure", "not used", "Closure · at most 1", "not used: only words changed")
        composeRule.onNodeWithTag(DESIGN_STEELMAN_END_TAG)
            .assertTextEquals("Closure was skipped by the Director: “only words changed”. No pass read the revisions.")
    }

    @Test
    fun aReadyDiscoveryWithNoFindingsSaysThereIsNothingToChange() {
        draw(DesignStageRow(steps = listOf(step("d", "discovery", verdict = "READY", counted = true))))

        composeRule.onNodeWithText("No findings. Nothing to change, and closure has nothing to check.").assertExists()
    }

    // Re-specified for round 8 S12–S15: the ledger's head counts what waits on you in attention; an open finding is on the
    // attention rail with its body open; a settled one folds to its head and by-line, the Director's on the engine's rail,
    // and its head opens it; its body is a labelled list. Re-specified for round8-steelman-records R4: the by-line's time is
    // when the item was disposed, as the item serves it, where it was read from the log's disposed line before.
    @Test
    fun theLedgerCountsItsFindingsAndEachFindingIsDrawnByItsDisposition() {
        val stage = DesignStageRow(
            steps = listOf(step("d", "discovery", verdict = "NEEDS_DECISION", counted = true)),
            ledger = listOf(item("D1"), item("D2", "adopted", "conversation", disposed = BASE + 60L), item("D3", "rejected", "owner_serve", reason = "out of scope")),
        )

        draw(stage)

        composeRule.onNodeWithTag(DESIGN_LEDGER_TAG)
            .assertTextEquals("LEDGER", "3 findings · 1 adopted · 1 rejected · 1 wait on you · 1 decided by you")
            .assert(SemanticsMatcher.expectValue(AttentionKey, true))
        composeRule.onNodeWithTag(DESIGN_LEDGER_ITEM_TAG_PREFIX + "D1")
            .assert(SemanticsMatcher.expectValue(RailKey, Rail.ATTENTION))
            .assert(SemanticsMatcher.expectValue(DispositionKey, "open"))
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, "open"))
        composeRule.onNodeWithTag(DESIGN_LEDGER_ITEM_TAG_PREFIX + "D2")
            .assert(SemanticsMatcher.expectValue(RailKey, Rail.ENGINE))
            .assert(SemanticsMatcher.expectValue(MakerKey, "director"))
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, "folded"))
        composeRule.onNodeWithText("Adopted by the Director · 22:14").assertExists()
        composeRule.onNodeWithText("only the text changes").assertExists()
        composeRule.onNodeWithText("Rejected because: out of scope").assertExists()
        composeRule.onNodeWithTag(DESIGN_FINDING_HEAD_TAG_PREFIX + "D2").performScrollTo().performClick()
        composeRule.onNodeWithTag(DESIGN_LEDGER_ITEM_TAG_PREFIX + "D2")
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, "open"))
    }

    @Test
    fun anOpenFindingIsTalkedAboutAsTheDesignsRowInTheComposer() {
        draw(DesignStageRow(steps = listOf(step("d", "discovery", verdict = "NEEDS_DECISION", counted = true)), ledger = listOf(item("D5"))))

        composeRule.onNodeWithTag(DESIGN_FINDING_TALK_TAG_PREFIX + "D5").performScrollTo().assertTextEquals("Talk about this finding").performClick()

        assertEquals(listOf(RowAbout("tide-alerts D5", "Impact D5")), abouts)
    }

    @Test
    fun aFrozenLedgerSaysWhenItFrozeAndOffersNoTalk() {
        val steps = listOf(step("d", "discovery", verdict = "REVISE", counted = true), step("c", "closure", status = "running"))
        val log = listOf(DesignLogRow(seq = 5L, time = BASE + 120L, maker = RecordMakerRow(kind = "conversation"), what = "steelman started", ids = listOf("c"), words = "D1 is fixed in R4"))

        draw(DesignStageRow(steps = steps, ledger = listOf(item("D1")), frozen = true), log)

        composeRule.onNodeWithTag(DESIGN_LEDGER_TAG).assertTextEquals("LEDGER, FROZEN", "1 finding · 1 open", "frozen 22:15, when closure started")
        composeRule.onAllNodesWithTag(DESIGN_FINDING_TALK_TAG_PREFIX + "D1").assertCountEquals(0)
        composeRule.onNodeWithTag(DESIGN_PASS_TAG_PREFIX + "closure").performScrollTo()
            .assertTextEquals("Closure", "is reading the drafts as revised, and the ledger · 3:12")
        composeRule.onNodeWithText("WHAT IT WAS TOLD CHANGED").assertTextEquals("WHAT IT WAS TOLD CHANGED", "D1 is fixed in R4")
    }

    @Test
    fun closuresConcernsAreDrawnOpenUnderTheirOwnHead() {
        val steps = listOf(step("d", "discovery", verdict = "REVISE", counted = true), step("c", "closure", verdict = "CHANGE_INDUCED_CONCERN", counted = true))
        val ledger = listOf(item("D1", "adopted", "conversation", closureWord = "satisfied", closureNote = "R4 holds"), item("C1", "adopted", "conversation", origin = "closure"))

        draw(DesignStageRow(steps = steps, ledger = ledger, frozen = true))

        composeRule.onNodeWithTag(DESIGN_LEDGER_ITEM_TAG_PREFIX + "C1").performScrollTo()
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, "open"))
        composeRule.onNodeWithText("CONCERNS THE CHANGES RAISED", substring = true).assertExists()
        composeRule.onNodeWithTag(DESIGN_STEELMAN_END_TAG).assertTextEquals("Both passes are used. Closure raised 1 concern about a revision.")
    }

    @Test
    fun aFinishedSteelmanEndsOnTheOkLine() {
        val steps = listOf(step("d", "discovery", verdict = "READY", counted = true), step("c", "closure", verdict = "READY", counted = true))

        draw(DesignStageRow(steps = steps, frozen = true))

        composeRule.onNodeWithTag(DESIGN_STEELMAN_END_TAG)
            .assertTextEquals("The steelman is finished. Both passes are used.")
            .assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Ok))
        composeRule.onNodeWithText("Every adopted finding is satisfied, nothing is left open, and the changes raised no concern.").assertExists()
        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "steelman").assertTextEquals("STEELMAN", "discovery and closure used · ready")
    }
}
