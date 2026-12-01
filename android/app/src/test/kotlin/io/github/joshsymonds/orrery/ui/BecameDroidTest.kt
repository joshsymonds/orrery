package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.height
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractStageRow
import io.github.joshsymonds.orrery.api.ContractVersionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepBecameRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.EpicContractRow
import io.github.joshsymonds.orrery.api.EpicFailureRow
import io.github.joshsymonds.orrery.api.EpicPremiseRow
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.time.ZoneOffset

private const val BC_TIME = 1_700_000_000L
private const val BC_DESIGN = "tidepool/tide-alerts"
private const val BC_OFFICE = "tidepool/office-alerts"
private const val BC_PILOT = "tidepool/pilot-push"

private val bcReport = """{"status":"done","answer":"Pushes go out through `push/send.go`.","evidence":[],"not_inspected":""}"""

private fun bcStep(id: String, became: List<DesignStepBecameRow>, kind: String = "research", report: String = bcReport) = DesignStepRow(
    step = id,
    kind = kind,
    subject = "How do pilots' phones get pushes?",
    created = BC_TIME,
    status = "done",
    report = report,
    ended = BC_TIME + 60L,
    became = became,
)

private fun bcRecord(vararg steps: DesignStepRow) = DesignRecordRow(
    design = DesignRow(BC_DESIGN, "Tide alerts", "convo", BC_TIME, false, "", emptyList()),
    stage = DesignStageRow(steps = steps.toList()),
)

// A research report's Became (round 8, the Became field of O.report; R1 of round8-rows-and-steps): under the report, each
// contract row the step became, by its contract's short name, its id and its current text, as a link that opens the row on
// its contract, where the contract page brings that row into view. Read through the semantics tree at a fixed clock.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
class BecameDroidTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun drawDesign(record: DesignRecordRow, onOpenRow: ((String, String) -> Unit)?) {
        composeRule.setContent {
            MaterialTheme {
                DesignPage(record = record, now = BC_TIME + 120L, thread = {}, onOpenContract = {}, onOpenRow = onOpenRow)
            }
        }
    }

    private fun openReport(step: String) {
        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + step).performScrollTo().performClick()
    }

    private fun becameTag(contract: String, row: String) = "$DESIGN_BECAME_TAG_PREFIX$contract:$row"

    @Test
    fun aReportListsEachRowItBecameWithItsContractIdAndText() {
        val became = listOf(
            DesignStepBecameRow(BC_PILOT, "P2", "Pilots' phones already receive pushes from the harbour app."),
            DesignStepBecameRow(BC_OFFICE, "A1", "Retry a failed send three times."),
        )
        drawDesign(bcRecord(bcStep("push", became)), onOpenRow = { _, _ -> })

        openReport("push")

        composeRule.onAllNodesWithText("BECAME").assertCountEquals(1)
        composeRule.onNodeWithTag(becameTag(BC_PILOT, "P2"))
            .assertTextEquals("pilot-push", "P2", "Pilots' phones already receive pushes from the harbour app.")
        composeRule.onNodeWithTag(becameTag(BC_OFFICE, "A1"))
            .assertTextEquals("office-alerts", "A1", "Retry a failed send three times.")
    }

    @Test
    fun aReproductionsReportListsItsRowsToo() {
        val became = listOf(DesignStepBecameRow(BC_OFFICE, "F1", "An alert is sent twice."))
        drawDesign(bcRecord(bcStep("repro", became, kind = "reproduce", report = "exit 1: one alert sent twice")), onOpenRow = { _, _ -> })

        openReport("repro")

        composeRule.onNodeWithTag(becameTag(BC_OFFICE, "F1"))
            .assertTextEquals("office-alerts", "F1", "An alert is sent twice.")
    }

    @Test
    fun aPressOnABecameRowOpensThatRowOnItsContract() {
        val opened = mutableListOf<Pair<String, String>>()
        drawDesign(
            bcRecord(bcStep("push", listOf(DesignStepBecameRow(BC_PILOT, "P2", "Pilots' phones already receive pushes.")))),
            onOpenRow = { contract, row -> opened += contract to row },
        )
        openReport("push")

        composeRule.onNodeWithTag(becameTag(BC_PILOT, "P2")).performScrollTo().performClick()

        assertEquals(listOf(BC_PILOT to "P2"), opened)
    }

    @Test
    fun aStepThatBecameNoRowDrawsNoBecame() {
        drawDesign(bcRecord(bcStep("push", emptyList())), onOpenRow = { _, _ -> })

        openReport("push")

        composeRule.onAllNodesWithText("BECAME").assertCountEquals(0)
    }

    @Test
    fun withNoWayToOpenARowItsBecameRowsAreNotPresses() {
        drawDesign(bcRecord(bcStep("push", listOf(DesignStepBecameRow(BC_PILOT, "P2", "Pilots' phones already receive pushes.")))), onOpenRow = null)

        openReport("push")

        composeRule.onAllNodesWithTag(becameTag(BC_PILOT, "P2"))
            .assertCountEquals(1)
        composeRule.onNodeWithTag(becameTag(BC_PILOT, "P2")).assert(SemanticsMatcher.keyNotDefined(SemanticsActions.OnClick))
    }

    // The contract page a Became link opens brings the row into view; opened at its top, a row far down stays below it.
    private fun contractView(): ContractView {
        val body = EpicContractRow(
            title = "Pilot push",
            approved = "",
            intent = (1..30).joinToString(" ") { "Synthetic intent sentence $it." },
            failures = listOf(EpicFailureRow(id = "F1", text = "A pilot misses a change", rating = "serious", response = "R1")),
            care = "serious",
            additions = emptyList(),
            premises = listOf(EpicPremiseRow(id = "P2", text = "Pilots' phones already receive pushes.", ifWrong = "A sender is needed first.")),
            exclusions = (1..12).map { "Synthetic exclusion $it" },
            approach = "Synthetic approach.",
            alternatives = emptyList(),
            releaseSteps = emptyList(),
            releaseThen = "",
            checks = "",
            base = "",
            accepted = 0L,
        )
        val requirements = (1..8).map { EpicRequirementRow(id = "R$it", text = "Synthetic requirement $it", evidence = "go test ./push", kind = "check") }
        val record = ContractRecordRow(
            contract = ContractRow(BC_PILOT, "tidepool", "Pilot push", "serious", "proposed", 1L, 0L, "convo", BC_TIME, BC_TIME),
            versions = listOf(ContractVersionRow(1L, body, requirements, emptyList(), "", "session", BC_TIME, emptyList(), emptyList())),
            states = emptyList(),
            stage = ContractStageRow(),
        )
        return contractViewOf(ContractInput(record, zone = ZoneOffset.UTC))
    }

    private fun drawContract(reveal: String?) {
        composeRule.setContent {
            MaterialTheme {
                ContractPage(contractView(), PageParts(reveal = reveal), Modifier.height(300.dp))
            }
        }
    }

    @Test
    fun theContractOpensWithTheRowItWasOpenedAtInView() {
        drawContract(reveal = "P2")

        composeRule.onNodeWithTag(CONTRACT_ROW_TAG_PREFIX + "P2").assertIsDisplayed()
    }

    @Test
    fun theContractOpenedAtItsTopLeavesThatRowBelow() {
        drawContract(reveal = null)

        composeRule.onNodeWithTag(CONTRACT_ROW_TAG_PREFIX + "P2").assertIsNotDisplayed()
    }
}
