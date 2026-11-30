package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.ContractRequirementTaskRow
import io.github.joshsymonds.orrery.api.ContractRequirementWorkRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicQuestionRow
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.api.EvidenceRunRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// The work of an accepted contract seen from the contract (O.contractWork in contract.js, web/src/contractwork.tsx), read
// through the semantics tree. The clock is a fixture: no time is read.
private const val CW_NOW = 1_700_000_000L
private const val CW_EPIC = "example-epic"

private fun work(id: String, state: String, tasks: List<ContractRequirementTaskRow> = emptyList()) =
    ContractRequirementWorkRow(id = id, text = "text of $id", state = state, tasks = tasks)

/** A run of [phase] that passed or not, created at [created]. */
private fun runOf(phase: String, passed: Boolean, created: Long = 1L, state: String = "ended") = EvidenceRunRow(
    id = "run-$phase-$created",
    phase = phase,
    source = "captured",
    state = state,
    exit = 0,
    timedOut = false,
    notCaptured = "",
    verdict = "",
    judgeReason = "",
    passed = passed,
    revision = "",
    created = created,
    ended = if (state == "ended") created else 0L,
    logBytes = 0L,
    stderrBytes = 0L,
    artifacts = emptyList(),
)

private fun requirement(id: String, state: String, runs: List<EvidenceRunRow> = emptyList(), kind: String = "check") =
    EpicRequirementRow(id = id, text = "text of $id", evidence = "go test", kind = kind, runs = runs, state = state)

private fun epicRow(): EpicRow = EpicRow(
    id = "tidepool/$CW_EPIC",
    repository = "tidepool",
    slug = CW_EPIC,
    outcome = "",
    changed = 0L,
    live = true,
    runningSteps = emptyList(),
    endedSteps = 0,
)

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class ContractWorkTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private var opened = 0

    private fun setWork(work: List<ContractRequirementWorkRow>, detail: EpicDetail? = null, door: Boolean = true) {
        composeRule.setContent {
            MaterialTheme {
                ContractWork(
                    work = work,
                    epic = if (door) WorkEpic(CW_EPIC, Pill("building · 16m", WordTone.LIVE), onOpen = { opened++ }) else null,
                    detail = detail,
                    now = CW_NOW,
                )
            }
        }
    }

    private fun assertOne(matcher: SemanticsMatcher) {
        composeRule.onAllNodes(matcher, useUnmergedTree = true).assertCountEquals(1)
    }

    @Test
    fun theHeadCountsTheProvenRowsAndTheDoorSaysHowTheyStand() {
        setWork(listOf(work("R1", "proven"), work("R2", "being worked"), work("R3", "being worked"), work("R4", "not started")))

        assertOne(hasText("THE WORK"))
        assertOne(hasText("1 of 4 requirements proven"))
        composeRule.onNodeWithTag(WORK_DOOR_TAG).assertTextEquals(
            CW_EPIC,
            "building · 16m",
            "One requirement is proven, two are being worked on, and one has not started.",
            "open the epic",
        )
    }

    @Test
    fun theDoorAndEveryRowOpenTheEpic() {
        setWork(listOf(work("R1", "proven"), work("R2", "failed")))

        composeRule.onNodeWithTag(WORK_DOOR_TAG).performClick()
        composeRule.onNodeWithTag(WORK_ROW_TAG_PREFIX + "R2").performClick()

        assertEquals(2, opened)
    }

    @Test
    fun aContractWithNoEpicDrawsNoDoor() {
        setWork(listOf(work("R1", "not started")), door = false)

        composeRule.onAllNodes(hasTestTag(WORK_DOOR_TAG), useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun eachStateHasItsWordToneAndIcon() {
        setWork(listOf(work("R1", "proven"), work("R2", "being worked"), work("R3", "failed"), work("R4", "not started")))

        val expected = mapOf(
            "R1" to ("proven" to ChipTone.Ok),
            "R2" to ("being worked" to ChipTone.Live),
            "R3" to ("failed" to ChipTone.Bad),
            "R4" to ("not reached" to ChipTone.Neutral),
        )
        // A row opens the epic, so it merges what it holds; a chip with an icon is its own node, one without is its text.
        expected.forEach { (id, look) ->
            val tag = "work-state:$id"
            composeRule.onAllNodes(
                (hasTestTag(tag) and hasText(look.first)) or (hasText(look.first) and hasAnyAncestor(hasTestTag(tag))),
                useUnmergedTree = true,
            ).assertCountEquals(1)
            composeRule.onNodeWithTag(tag, useUnmergedTree = true).assert(SemanticsMatcher.expectValue(ChipToneKey, look.second))
        }
    }

    @Test
    fun aRequirementTheEpicHoldsOnYouSaysWhatItWaitsOn() {
        // The work's own state never names "held": it is read from the epic's detail.
        val question = EpicQuestionRow(id = "q1", text = "Which endpoint?", turn = 1, asked = CW_NOW - 180)
        val detail = EpicDetail(
            epic = epicRow(),
            steps = emptyList(),
            requirements = listOf(requirement("R1", "held"), requirement("R2", "proven")),
            questions = listOf(question),
        )
        setWork(listOf(work("R1", "being worked"), work("R2", "proven")), detail = detail)

        composeRule.onNodeWithTag("work-state:R1").assertTextEquals("held on you")
        composeRule.onNodeWithTag("work-state:R1").assert(SemanticsMatcher.expectValue(ReachedKey, WorkReached.HELD))
        assertOne(hasText("waits on your answer · 3 min") and hasAnyAncestor(hasTestTag(WORK_ROW_TAG_PREFIX + "R1")))
        composeRule.onNodeWithTag(WORK_ROW_TAG_PREFIX + "R1", useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(RowRailKey, RowRail.ATTENTION))
    }

    @Test
    fun aTaskWithNoEpicDetailShowsItsTitleAndPlaceAndARequirementWithNoTaskSaysSo() {
        val tasks = listOf(ContractRequirementTaskRow(id = "t1", title = "Retry sends", status = "running", place = "implement"))
        setWork(listOf(work("R1", "being worked", tasks), work("R2", "not started")))

        assertOne(hasText("Retry sends") and hasAnyAncestor(hasTestTag("work-task:R1:t1")))
        assertOne(hasText("implement") and hasAnyAncestor(hasTestTag("work-task:R1:t1")))
        assertOne(hasText("no task yet") and hasAnyAncestor(hasTestTag(WORK_ROW_TAG_PREFIX + "R2")))
    }

    @Test
    fun theProofReadsTheNewestRunOfEachPhase() {
        val detail = EpicDetail(
            epic = epicRow(),
            steps = emptyList(),
            requirements = listOf(
                requirement("R1", "proven", listOf(runOf("red", passed = false, created = 1), runOf("red", passed = true, created = 2), runOf("green", passed = true))),
                requirement("R2", "failed", listOf(runOf("red", passed = false), runOf("green", passed = false))),
                requirement("R3", "in_flight", listOf(runOf("green", passed = false, state = "running"))),
                requirement("R4", "", kind = "review"),
            ),
        )
        setWork(listOf(work("R1", "proven"), work("R2", "failed"), work("R3", "being worked"), work("R4", "not started")), detail = detail)

        composeRule.onNodeWithTag("work-red:R1").assertTextEquals("fails at base")
        composeRule.onNodeWithTag("work-red:R1").assert(SemanticsMatcher.expectValue(ChipToneKey, ChipTone.Ok))
        composeRule.onNodeWithTag("work-green:R1").assertTextEquals("passes")
        composeRule.onNodeWithTag("work-red:R2").assertTextEquals("passes at base")
        composeRule.onNodeWithTag("work-green:R2").assertTextEquals("fails")
        composeRule.onNodeWithTag("work-red:R3").assertTextEquals("no test yet")
        composeRule.onNodeWithTag("work-green:R3").assertTextEquals("running")
        composeRule.onNodeWithTag("work-red:R4").assertTextEquals("by review")
    }

    @Test
    fun withNoDetailTheGreenCellReadsTheWorksOwnProof() {
        val proven = work("R1", "proven").copy(proof = runOf("green", passed = true))
        setWork(listOf(proven, work("R2", "not started")))

        composeRule.onNodeWithTag("work-green:R1").assertTextEquals("passes")
        composeRule.onNodeWithTag("work-green:R2").assertTextEquals("not yet")
        composeRule.onNodeWithTag("work-red:R1").assertTextEquals("no test yet")
    }

    @Test
    fun theSentenceLeavesOutTheStatesWithNone() {
        assertEquals("No requirement yet.", workSentence(emptyList()))
        assertEquals("Two requirements are proven.", workSentence(listOf(WorkReached.PROVEN, WorkReached.PROVEN)))
        assertEquals(
            "One requirement waits on you, and one failed.",
            workSentence(listOf(WorkReached.HELD, WorkReached.FAILED)),
        )
    }
}
