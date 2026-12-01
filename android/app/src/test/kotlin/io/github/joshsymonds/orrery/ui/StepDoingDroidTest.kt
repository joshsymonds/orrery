package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.After
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.time.ZoneOffset
import java.util.TimeZone

private const val SD_START = 1_700_000_000L

// SD_NOW is 42 seconds after SD_START, so a step started then has run for 0:42.
private const val SD_NOW = SD_START + 42L
private const val SD_DESIGN = "tidepool/tide-alerts"

private fun sdStep(id: String, status: String = "running", doing: String = "", kind: String = "research", report: String = "") = DesignStepRow(
    step = id,
    kind = kind,
    subject = "How do pilots' phones get pushes?",
    created = SD_START,
    status = status,
    report = report,
    ended = if (status == "running") 0L else SD_NOW,
    doing = doing,
)

private fun sdRecord(vararg steps: DesignStepRow) = DesignRecordRow(
    design = DesignRow(SD_DESIGN, "Tide alerts", "convo", SD_START, false, "", emptyList()),
    stage = DesignStageRow(steps = steps.toList()),
)

// A running design step's doing (round 8, "Read push/send.go" at 0:42; R3 of round8-rows-and-steps): its current tool call
// on the design page's research line beside its clock, on its row in the inbox tree, and on its running sheet; a step with
// no call yet reads as reading, and an ended step shows none. Read through the semantics tree at a fixed clock.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
class StepDoingDroidTest {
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

    private fun drawDesign(record: DesignRecordRow) {
        composeRule.setContent {
            MaterialTheme { DesignPage(record = record, now = SD_NOW, thread = {}, onOpenContract = {}) }
        }
    }

    @Test
    fun aRunningScoutsLineReadsItsCurrentToolCallBesideItsClock() {
        drawDesign(sdRecord(sdStep("push", doing = "Read push/send.go")))

        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "push")
            .assertTextEquals("How do pilots' phones get pushes?", "Read push/send.go", "0:42")
    }

    @Test
    fun aRunningScoutWithNoToolCallYetIsReading() {
        drawDesign(sdRecord(sdStep("push")))

        composeRule.onNodeWithTag(DESIGN_DOING_TAG_PREFIX + "push", useUnmergedTree = true).assertTextEquals("reading")
    }

    @Test
    fun anEndedStepShowsNoDoing() {
        val report = """{"status":"done","answer":"Through `push/send.go`.","evidence":[],"not_inspected":""}"""
        drawDesign(sdRecord(sdStep("push", status = "done", doing = "Read push/send.go", report = report)))

        composeRule.onAllNodesWithTag(DESIGN_DOING_TAG_PREFIX + "push", useUnmergedTree = true).assertCountEquals(0)
        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "push")
            .assertTextEquals("How do pilots' phones get pushes?", "Through push/send.go.", "22:14")
    }

    @Test
    fun aRunningStepsRowInTheTreeCarriesWhatItIsDoing() {
        val steps = runningStepsOf(
            SD_DESIGN,
            sdRecord(sdStep("push", doing = "Read push/send.go"), sdStep("ended", status = "done", doing = "Grep rota")),
        )

        assertEquals(listOf("Read push/send.go"), steps.map { it.doing })
        composeRule.setContent { MaterialTheme { RunRow(steps.single(), onOpen = {}) } }
        composeRule.onNodeWithTag(RUN_ROW_DOING_TAG_PREFIX + "push", useUnmergedTree = true).assertTextEquals("Read push/send.go")
    }

    @Test
    fun aRunningStepsRowWithNoToolCallYetSaysNothingOfIt() {
        val step = runningStepsOf(SD_DESIGN, sdRecord(sdStep("push"))).single()

        composeRule.setContent { MaterialTheme { RunRow(step, onOpen = {}) } }

        composeRule.onAllNodesWithTag(RUN_ROW_DOING_TAG_PREFIX + "push", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun aRunningStepsSheetReadsWhatItsRecordSaysItIsDoing() {
        val thing = runningThingOf(line = null, step = SD_DESIGN to sdStep("push", doing = "Read push/send.go"), items = emptyList())

        assertEquals("Read push/send.go", thing?.doing)
        composeRule.setContent { MaterialTheme { RunningThingBody(thing!!, SD_NOW, ZoneOffset.UTC) } }
        listOf("Read", "push/send.go", "0:42").forEach { text ->
            composeRule.onNode(hasText(text) and hasAnyAncestor(hasTestTag(RUNNING_DOING_TAG)), useUnmergedTree = true).assertExists()
        }
    }

    @Test
    fun anEndedStepHasNoSheet() {
        assertEquals(null, runningThingOf(line = null, step = SD_DESIGN to sdStep("push", status = "done", doing = "Read push/send.go"), items = emptyList()))
    }
}
