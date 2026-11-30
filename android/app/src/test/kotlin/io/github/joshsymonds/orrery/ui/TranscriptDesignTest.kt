package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// The transcript as round 8 draws a design's records, its calls, its steps' ends and an epic's events (section 4), read
// through the semantics tree alone, with the designs, epics and words invented here and a fixed clock.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class TranscriptDesignTest {
    private companion object {
        const val T = 1_700_000_000L
        const val DESIGN = "example-repo/tide-alerts"
        const val CONTRACT = "example-repo/office-alerts"
        const val EPIC = "example-repo/rota-export"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun designRecord(steps: List<DesignStepRow>) = DesignRecordRow(
        design = DesignRow(DESIGN, "Tide alerts", "synthetic-session", T, false, "researching", emptyList()),
        stage = DesignStageRow(steps = steps),
    )

    private fun epicDetail() = EpicDetail(
        epic = EpicRow(EPIC, "example-repo", "rota-export", "accepted", T, true, emptyList(), 0),
        steps = emptyList(),
        requirements = listOf(
            EpicRequirementRow("R1", "synthetic requirement", "", "check", state = "proven"),
            EpicRequirementRow("R2", "synthetic requirement", "", "check", state = "not_reached"),
        ),
        centre = "running",
    )

    private fun setEntries(vararg entries: ConvoEntry, work: TranscriptWork = TranscriptWork()) {
        composeRule.setContent { MaterialTheme { ConversationView(entries = entries.toList(), work = work) } }
    }

    private fun railTone(tone: String) = hasAnyDescendant(hasTestTag("rail") and SemanticsMatcher.expectValue(ShapeToneKey, tone))

    @Test
    fun aDesignRecordIsOneLineWithItsMarkLabelTextMoreAndLink() {
        setEntries(ConvoEntry.DesignRecord(DESIGN, "proposed", listOf(CONTRACT), "Office first.", T), work = TranscriptWork(onOpen = {}))

        composeRule.onNodeWithTag("block:design-record").assert(railTone("attention"))
        composeRule.onNodeWithTag("icon:doc", useUnmergedTree = true).assertExists()
        composeRule.onNode(hasText("Proposed office-alerts. · Office first."), useUnmergedTree = true).assertExists()
        composeRule.onNodeWithTag("design-ref").assertTextContains("office-alerts")
    }

    @Test
    fun aRecordsLinkOpensItsContractAsTheSheet() {
        val opened = mutableListOf<SheetSubject>()
        setEntries(
            ConvoEntry.DesignRecord(DESIGN, "accepted", listOf(CONTRACT), "", T),
            work = TranscriptWork(onOpen = { opened += it }),
        )

        composeRule.onNodeWithTag("design-ref").performClick()

        assertEquals(
            listOf(SheetSubject.Thing(WorkLink("contract:$CONTRACT", WorkKind.CONTRACT, CONTRACT, "office-alerts", WorkFace.Contract(ContractTone.ATTENTION)))),
            opened,
        )
    }

    @Test
    fun aRefusedWriteDrawsABadLineWhoseLinkOpensTheDesign() {
        val opened = mutableListOf<SheetSubject>()
        setEntries(ConvoEntry.DesignRefused(DESIGN, "call-1", T), work = TranscriptWork(onOpen = { opened += it }))

        composeRule.onNodeWithTag("block:design-record").assert(railTone("bad"))
        composeRule.onNode(
            hasText("This conversation cannot change tide-alerts: another conversation works it."),
            useUnmergedTree = true,
        ).assertExists()
        composeRule.onNodeWithTag("design-ref").performClick()

        assertEquals(
            listOf(SheetSubject.Thing(WorkLink("design:$DESIGN", WorkKind.DESIGN, DESIGN, "tide-alerts", WorkFace.Design(emptyList())))),
            opened,
        )
    }

    @Test
    fun aRecordWithNowhereToOpenDrawsItsLinkAsWordsWithNoControl() {
        setEntries(ConvoEntry.DesignRecord(DESIGN, "continued", emptyList(), "", T))

        composeRule.onNodeWithTag("design-ref").assertTextEquals("tide-alerts")
        composeRule.onNodeWithTag("design-ref").assert(SemanticsMatcher.keyNotDefined(SemanticsActions.OnClick))
    }

    @Test
    fun aDesignsCallDrawsItsShortNameAndItsWordsInPlaceOfItsJson() {
        val input = """{"design":"$DESIGN","question":3,"answer":"Two days then."}"""
        setEntries(ConvoEntry.Tool(ToolCall("call-1", "mcp__orrery__design_answer", input, "{}", false)))

        composeRule.onNodeWithTag("line:tool").assertTextContains("design_answer").assertTextContains("Q3 · Two days then.")
        composeRule.onAllNodes(hasText(input, substring = true), useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun aDesignsCallEndsInTheClockOfTheStepItStartedWhileThatStepRuns() {
        val result = """{"step":{"step":"step-1","kind":"research"}}"""
        val records = mapOf(DESIGN to designRecord(listOf(DesignStepRow("step-1", "research", "How?", T - 192, "running"))))
        setEntries(
            ConvoEntry.Tool(ToolCall("call-1", "mcp__orrery__design_research", """{"design":"$DESIGN"}""", result, false)),
            work = TranscriptWork(records = records, now = { T }),
        )

        composeRule.onNodeWithTag("step-clock", useUnmergedTree = true).assertTextEquals("3:12")
    }

    @Test
    fun aDesignsCallWhoseStepHasEndedDrawsNoClock() {
        val result = """{"step":{"step":"step-1","kind":"research"}}"""
        val records = mapOf(DESIGN to designRecord(listOf(DesignStepRow("step-1", "research", "How?", T - 192, "returned"))))
        setEntries(
            ConvoEntry.Tool(ToolCall("call-1", "mcp__orrery__design_research", """{"design":"$DESIGN"}""", result, false)),
            work = TranscriptWork(records = records, now = { T }),
        )

        composeRule.onAllNodesWithTag("step-clock", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun aResearchStepsEndIsNamedByItsKindAndSubjectWhenARecordHoldsIt() {
        val records = mapOf(
            DESIGN to designRecord(listOf(DesignStepRow("step-1", "research", "How many tables change on a normal day?"))),
        )
        setEntries(
            ConvoEntry.StepEnd("synthetic task", "", "returned", "Found it.", null, T, step = "step-1"),
            work = TranscriptWork(records = records),
        )

        composeRule.onNode(hasText("research · How many tables change on a normal day?"), useUnmergedTree = true).assertExists()
        composeRule.onAllNodes(hasText("synthetic task"), useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun aStepsEndNoRecordHoldsKeepsItsTaskName() {
        setEntries(ConvoEntry.StepEnd("synthetic task", "", "returned", "Found it.", null, T, step = "step-1"))

        composeRule.onNode(hasText("synthetic task"), useUnmergedTree = true).assertExists()
    }

    @Test
    fun anEpicsEventIsLedByItsRimWhenItsDetailIsHeld() {
        setEntries(
            ConvoEntry.EpicEvent("question", EPIC, "Q1", "Which rota?", T),
            work = TranscriptWork(epicDetails = mapOf(EPIC to epicDetail())),
        )

        composeRule.onNodeWithTag("block:epicevent", useUnmergedTree = true).assert(hasAnyDescendant(hasTestTag("epicmark:$EPIC")))
        composeRule.onAllNodesWithTag("icon:question", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun anEpicsEventWithNoDetailHeldIsLedByItsKindsIcon() {
        setEntries(ConvoEntry.EpicEvent("question", EPIC, "Q1", "Which rota?", T))

        composeRule.onNodeWithTag("icon:question", useUnmergedTree = true).assertExists()
        composeRule.onAllNodesWithTag("epicmark:$EPIC", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun theEpicACreateMadeIsLedByItsRimWhenItsDetailIsHeld() {
        setEntries(ConvoEntry.Created(EPIC, T), work = TranscriptWork(epicDetails = mapOf(EPIC to epicDetail())))

        composeRule.onNodeWithTag("block:epicevent", useUnmergedTree = true).assert(hasAnyDescendant(hasTestTag("epicmark:$EPIC")))
    }
}
