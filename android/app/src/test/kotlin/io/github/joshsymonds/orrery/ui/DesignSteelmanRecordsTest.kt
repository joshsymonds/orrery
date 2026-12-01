package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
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
import io.github.joshsymonds.orrery.api.DesignDispositionRow
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignRowRefRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignSteelmanConcernRow
import io.github.joshsymonds.orrery.api.DesignSteelmanReturnRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import java.util.TimeZone
import org.junit.After
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// What round8-steelman-records serves, on a design's page as the web draws it (SteelmanReturnWeb in
// web/src/designsteelmanreturn.test.tsx): each pass from its typed return, with what it did not inspect, closure's request
// and what blocked a blocked pass; a finding's rows by contract, the question it waits on, its by-line's time from when it
// was disposed, its revision note, its earlier dispositions and its after-closure row; and a closure concern's evidence and
// smallest change from its return. The design is invented: a lock's schedule with the contracts lock-schedule and
// gate-alarm. Read through the semantics tree at a fixed clock, in UTC.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class DesignSteelmanRecordsTest {
    private companion object {
        // 22:13:20 UTC; each minute after it is BASE + 60 × n.
        const val BASE = 1_700_000_000L
        const val NOW = BASE + 30 * 60L
        const val SCHEDULE = "example-owner/lock-schedule"
        const val ALARM = "example-owner/gate-alarm"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val originalZone: TimeZone = TimeZone.getDefault()

    @Before
    fun useUtc() {
        TimeZone.setDefault(TimeZone.getTimeZone("UTC"))
    }

    @After
    fun restoreZone() {
        TimeZone.setDefault(originalZone)
    }

    private val director = RecordMakerRow(kind = "conversation", reason = "only the text changes")
    private val owner = RecordMakerRow(kind = "owner_serve")

    // at is the unix time n minutes after BASE.
    private fun at(minutes: Int): Long = BASE + minutes * 60L

    // returned is a pass that returned and counted, with its kept return and no report text, ended at the minute given.
    private fun returned(kind: String, verdict: String, steelman: DesignSteelmanReturnRow, ended: Int = 7) = DesignStepRow(
        step = "step-$kind",
        kind = kind,
        status = "done",
        verdict = verdict,
        counted = true,
        created = BASE,
        ended = at(ended),
        steelman = steelman.copy(pass = kind, verdict = verdict),
    )

    // blocked is a discovery pass that came back blocked, not counted, ended at minute 6, with its kept return.
    private fun blocked(steelman: DesignSteelmanReturnRow) = DesignStepRow(
        step = "step-discovery",
        kind = "discovery",
        status = "blocked",
        verdict = "BLOCKED",
        created = BASE,
        ended = at(6),
        steelman = steelman,
    )

    private val revise = returned("discovery", "REVISE", DesignSteelmanReturnRow(status = "done"))

    // finding is a ledger item of discovery, open unless it is given otherwise.
    private fun finding(id: String, contract: String = "R1", disposition: String = "open") =
        DesignLedgerItemRow(id = id, contract = contract, origin = "discovery", impact = "Impact $id", disposition = disposition)

    private fun draw(stage: DesignStageRow) {
        val record = DesignRecordRow(
            design = DesignRow("example-owner/lockkeeper", "Lock keeper", "example-session", BASE, false, "", emptyList()),
            stage = stage,
        )
        composeRule.setContent {
            MaterialTheme {
                DesignPage(record = record, now = NOW, thread = {}, onOpenContract = {})
            }
        }
    }

    @Test
    fun aReturnedPassDrawsItsCaseItsAlternativeAndWhatItDidAndDidNotInspectFromItsTypedReturn() {
        val discovery = DesignSteelmanReturnRow(
            status = "done",
            strongestCase = "A berth list copied from the gate schedule can never disagree with it.",
            strongestAlternative = "A printed board at the gate wins if the schedule cannot be shared.",
            evidenceAndCoverage = "Read lockkeeper/schedule.go and the two drafts.",
            notInspected = "The gate controller’s firmware, which is another repository.",
        )

        draw(DesignStageRow(steps = listOf(returned("discovery", "REVISE", discovery))))

        composeRule.onNodeWithTag(DESIGN_RETURN_TAG_PREFIX + "case:discovery")
            .assertTextEquals("STRONGEST CASE FOR THIS DESIGN", "A berth list copied from the gate schedule can never disagree with it.")
        composeRule.onNodeWithTag(DESIGN_RETURN_TAG_PREFIX + "alternative:discovery")
            .assertTextEquals("STRONGEST ALTERNATIVE, AND WHEN IT WINS", "A printed board at the gate wins if the schedule cannot be shared.")
        composeRule.onNodeWithTag(DESIGN_RETURN_TAG_PREFIX + "coverage:discovery").performScrollTo().assertTextEquals(
            "EVIDENCE AND COVERAGE",
            "Read lockkeeper/schedule.go and the two drafts.",
            "NOT INSPECTED",
            "The gate controller’s firmware, which is another repository.",
        )
    }

    @Test
    fun aPassThatNamesOnlyWhatItDidNotInspectDrawsThatAlone() {
        draw(DesignStageRow(steps = listOf(returned("discovery", "REVISE", DesignSteelmanReturnRow(status = "done", notInspected = "the firmware")))))

        composeRule.onNodeWithTag(DESIGN_RETURN_TAG_PREFIX + "coverage:discovery").performScrollTo().assertTextEquals("NOT INSPECTED", "the firmware")
    }

    @Test
    fun closuresRequestIsDrawnInTheClosureBlockUnderWhatItAsksFor() {
        val closure = DesignSteelmanReturnRow(
            status = "done",
            evidenceAndCoverage = "Read the drafts as revised.",
            asksFor = "Whether a missed change is sent late, or reported and not sent.",
        )

        draw(DesignStageRow(steps = listOf(revise, returned("closure", "STILL_OPEN", closure, ended = 20)), frozen = true))

        composeRule.onNodeWithTag(DESIGN_RETURN_TAG_PREFIX + "asks:closure").performScrollTo()
            .assertTextEquals("WHAT IT ASKS FOR", "Whether a missed change is sent late, or reported and not sent.")
        composeRule.onNodeWithTag(DESIGN_RETURN_TAG_PREFIX + "coverage:closure").performScrollTo()
            .assertTextEquals("EVIDENCE AND COVERAGE", "Read the drafts as revised.")
    }

    @Test
    fun aBlockedPassKeepsItsRedCellWithWhenItCameBackAndItsNoteSaysWhatItIsBlockedOn() {
        val blockedOn = "The gate’s own log has no rows under “What it sends”."

        draw(DesignStageRow(steps = listOf(blocked(DesignSteelmanReturnRow(status = "blocked", pass = "discovery", verdict = "BLOCKED", blockedOn = blockedOn)))))

        composeRule.onNodeWithTag(DESIGN_BUDGET_TAG_PREFIX + "discovery")
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, "blocked"))
            .assertTextEquals("Discovery · 1", "came back blocked 22:19 · still 1 left")
        composeRule.onNodeWithText("Blocked on: $blockedOn").assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Error))
    }

    @Test
    fun aBlockedPassWithNoBlockedOnAsAnOlderReturnGivesItSaysItExaminedNothing() {
        draw(DesignStageRow(steps = listOf(blocked(DesignSteelmanReturnRow(status = "blocked", pass = "discovery", verdict = "BLOCKED")))))

        composeRule.onNodeWithText("Discovery came back blocked: it examined nothing.").assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Error))
    }

    @Test
    fun aFindingsAffectsDrawsEachContractAsItsDocChipWithItsRowIdsAfterItGroupedByContract() {
        val item = finding("S1").copy(
            affects = listOf(DesignRowRefRow(SCHEDULE, "R1"), DesignRowRefRow(ALARM, "R3"), DesignRowRefRow(SCHEDULE, "R2")),
        )

        draw(DesignStageRow(steps = listOf(revise), ledger = listOf(item)))

        composeRule.onNodeWithTag(DESIGN_FINDING_AFFECTS_TAG_PREFIX + "S1").performScrollTo()
            .assertTextEquals("AFFECTS", "lock-schedule", "R1", "R2", "gate-alarm", "R3")
        composeRule.onNodeWithText("lock-schedule", useUnmergedTree = true).assert(SemanticsMatcher.expectValue(ChipGlyphKey, Glyph.DOC))
    }

    @Test
    fun aFindingThatNamesNoRowAffectsItsContractByItsShortName() {
        draw(DesignStageRow(steps = listOf(revise), ledger = listOf(finding("S1", contract = SCHEDULE))))

        composeRule.onNodeWithTag(DESIGN_FINDING_AFFECTS_TAG_PREFIX + "S1").performScrollTo().assertTextEquals("AFFECTS", "lock-schedule")
        composeRule.onAllNodesWithTag("idc:R1", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun anOpenFindingWithAQuestionWaitsOnThatQuestion() {
        draw(DesignStageRow(steps = listOf(revise), ledger = listOf(finding("S2").copy(question = 3L), finding("S3"))))

        composeRule.onNodeWithTag(DESIGN_FINDING_WAITS_TAG_PREFIX + "S2").performScrollTo().assertTextEquals(
            "Waits on",
            "Q3",
            ", which has its own box under Questions and in the conversation. The Director recommends an answer.",
        )
        composeRule.onNodeWithTag("idc:Q3", useUnmergedTree = true).assertExists()
        composeRule.onAllNodesWithTag(DESIGN_FINDING_WAITS_TAG_PREFIX + "S3").assertCountEquals(0)
    }

    @Test
    fun aSettledFindingsByLineTakesItsTimeFromWhenItWasDisposed() {
        val item = finding("S1", disposition = "adopted").copy(
            maker = director,
            disposed = at(20),
            dispositions = listOf(DesignDispositionRow("adopted", maker = director, time = at(20))),
        )

        draw(DesignStageRow(steps = listOf(revise), ledger = listOf(item)))

        composeRule.onNodeWithText("Adopted by the Director · 22:33").assertExists()
        composeRule.onAllNodesWithTag(DESIGN_FINDING_EARLIER_TAG_PREFIX + "S1:0").assertCountEquals(0)
    }

    @Test
    fun aSettledFindingsRevisionNoteIsDrawnUnderItsByLine() {
        val item = finding("S1", disposition = "adopted").copy(
            maker = director,
            revised = "The schedule gives each berth its own light.",
            disposed = at(20),
            dispositions = listOf(DesignDispositionRow("adopted", revised = "The schedule gives each berth its own light.", maker = director, time = at(20))),
        )

        draw(DesignStageRow(steps = listOf(revise), ledger = listOf(item)))

        composeRule.onNodeWithTag(DESIGN_FINDING_REVISED_TAG_PREFIX + "S1").performScrollTo().assertTextEquals("The schedule gives each berth its own light.")
    }

    @Test
    fun aSettledFindingListsTheDispositionsBeforeItsNewestOldestFirstEachWithItsVerbWhoAndTime() {
        val item = finding("S1", disposition = "adopted").copy(
            maker = director,
            disposed = at(27),
            dispositions = listOf(
                DesignDispositionRow("rejected", reason = "The gate has one light by design.", maker = owner, time = at(10)),
                DesignDispositionRow("deferred", boundary = "the gate is rebuilt", maker = director, time = at(15)),
                DesignDispositionRow("adopted", maker = director, time = at(27)),
            ),
        )

        draw(DesignStageRow(steps = listOf(revise), ledger = listOf(item)))

        composeRule.onNodeWithText("Adopted by the Director · 22:40").assertExists()
        composeRule.onNodeWithTag(DESIGN_FINDING_EARLIER_TAG_PREFIX + "S1:0").performScrollTo()
            .assertTextEquals("Rejected by you · 22:23")
            .assert(SemanticsMatcher.expectValue(MakerKey, WHO_YOU))
        composeRule.onNodeWithTag(DESIGN_FINDING_EARLIER_TAG_PREFIX + "S1:1").performScrollTo()
            .assertTextEquals("Deferred by the Director · 22:28")
            .assert(SemanticsMatcher.expectValue(MakerKey, WHO_DIRECTOR))
        composeRule.onAllNodesWithTag(DESIGN_FINDING_EARLIER_TAG_PREFIX + "S1:2").assertCountEquals(0)
    }

    @Test
    fun anItemSettledAfterClosureSaysSoInItsHeadChipAndInAnAfterClosureRowWithWhoAndWhy() {
        val cases = listOf(
            listOf("revised_after_closure", "revised; no pass read it", "by the Director", "The contract now marks the late send."),
            listOf("accepted_as_risk", "accepted as a risk", "by you", "A late send once a month is acceptable."),
        )
        var drawn by mutableStateOf(0)
        val stages = cases.map { (disposition, _, by, reason) ->
            val maker = if (by == "by you") owner else director.copy(reason = reason)
            DesignStageRow(
                steps = listOf(revise),
                closureSkipped = true,
                frozen = true,
                ledger = listOf(
                    finding("S4", contract = "R4", disposition = disposition).copy(
                        maker = maker,
                        reason = reason,
                        disposed = at(29),
                        dispositions = listOf(DesignDispositionRow(disposition, reason = reason, maker = maker, time = at(29))),
                    ),
                ),
            )
        }
        val design = DesignRow("example-owner/lockkeeper", "Lock keeper", "example-session", BASE, false, "", emptyList())
        composeRule.setContent {
            MaterialTheme {
                DesignPage(record = DesignRecordRow(design = design, stage = stages[drawn]), now = NOW, thread = {}, onOpenContract = {})
            }
        }

        cases.forEachIndexed { index, (_, word, by, reason) ->
            drawn = index
            composeRule.waitForIdle()
            composeRule.onNodeWithTag(DESIGN_LEDGER_ITEM_TAG_PREFIX + "S4").assert(SemanticsMatcher.expectValue(DispositionKey, word))
            composeRule.onNodeWithText(word, useUnmergedTree = true).assertExists()
            composeRule.onNodeWithTag(DESIGN_FINDING_HEAD_TAG_PREFIX + "S4").performScrollTo().performClick()
            composeRule.onNodeWithTag(DESIGN_FINDING_AFTER_TAG_PREFIX + "S4").performScrollTo().assertTextEquals("AFTER CLOSURE", word, by, reason)
            composeRule.onNodeWithTag(DESIGN_FINDING_HEAD_TAG_PREFIX + "S4").performScrollTo().performClick()
        }
    }

    @Test
    fun aClosureConcernDrawsTheEvidenceAndSmallestChangeItsClosurePassReturnedForIt() {
        val closure = DesignSteelmanReturnRow(
            status = "done",
            evidenceAndCoverage = "Read the drafts as revised.",
            concerns = listOf(
                DesignSteelmanConcernRow(
                    id = "C1",
                    contract = "R2",
                    text = "A late send after a long outage comes all at once.",
                    evidence = "lockkeeper/send.go:44 sends every held change in one batch",
                    change = "Send each held change in its own message, in order.",
                    affects = listOf(DesignRowRefRow(ALARM, "R2")),
                ),
            ),
        )
        val concern = DesignLedgerItemRow(
            id = "C1",
            contract = "R2",
            origin = "closure",
            impact = "A late send after a long outage comes all at once.",
            disposition = "adopted",
            maker = director,
            disposed = at(25),
        )

        draw(DesignStageRow(steps = listOf(revise, returned("closure", "CHANGE_INDUCED_CONCERN", closure, ended = 20)), ledger = listOf(concern), frozen = true))

        composeRule.onNodeWithTag(DESIGN_LEDGER_ITEM_TAG_PREFIX + "C1").performScrollTo()
        composeRule.onNodeWithText("lockkeeper/send.go:44 sends every held change in one batch").assertExists()
        composeRule.onNodeWithText("Send each held change in its own message, in order.").assertExists()
        composeRule.onNodeWithTag(DESIGN_FINDING_AFFECTS_TAG_PREFIX + "C1").assertTextEquals("AFFECTS", "gate-alarm", "R2")
    }
}
