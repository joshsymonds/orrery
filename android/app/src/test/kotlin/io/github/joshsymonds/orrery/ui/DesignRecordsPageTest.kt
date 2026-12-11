package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsNode
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDraftRow
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStartAfterRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepReadRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.TimeZone

// 1_700_000_000 is 22:13:20 in UTC, the zone these tests run in, so a time at DR_BASE reads 22:13.
private const val DR_BASE = 1_700_000_000L
private const val DR_NOW = DR_BASE + 3_600L
private const val DR_DESIGN = "example-owner/example-design"

private fun drDesign(
    contracts: List<DesignContractRow> = emptyList(),
    drafts: List<DesignDraftRow> = emptyList(),
    idea: String = "",
    ideaMessages: List<Long> = emptyList(),
    ideaTime: Long = 0L,
) = DesignRow(
    id = DR_DESIGN,
    title = "Example design",
    conversation = "example-conversation",
    created = DR_BASE,
    ofOne = false,
    state = "",
    contracts = contracts,
    idea = idea,
    ideaMessages = ideaMessages,
    ideaWriter = if (idea.isEmpty()) "" else "example-conversation",
    ideaTime = ideaTime,
    drafts = drafts,
)

private fun drContract(id: String, position: Long, state: String = "proposed", epic: String = "", epicPhase: String = "") =
    DesignContractRow(id, "Example $id", "example-repo", state, position, emptyList(), epic, epicPhase)

private fun drDraft(id: String, created: Long, care: String = "") =
    DesignDraftRow(id = id, title = "Draft $id", repository = "example-repo", care = care, created = created, updated = created)

private fun drStep(
    id: String,
    kind: String,
    status: String = "done",
    report: String = "",
    verdict: String = "",
    counted: Boolean = false,
    ended: Long = 0L,
    reason: String = "",
    reads: List<DesignStepReadRow> = emptyList(),
) = DesignStepRow(
    step = id,
    kind = kind,
    subject = if (kind == "research" || kind == "reproduce") "Example subject $id" else DR_DESIGN,
    created = DR_BASE,
    status = status,
    report = report,
    verdict = verdict,
    counted = counted,
    ended = ended,
    reason = reason,
    reads = reads,
)

private fun drRecord(design: DesignRow = drDesign(), steps: List<DesignStepRow> = emptyList(), log: List<DesignLogRow> = emptyList()) =
    DesignRecordRow(design = design, log = log, stage = DesignStageRow(steps = steps))

// What a design records of its life, drawn on its page as round 8 draws it (round8-design-records R1, R3, R4 and R2; the web's
// DesignIdeaWeb, DraftRowWeb and StepEndWeb tests): what was asked, the drafts being drafted, each step's end, and the log
// lines for creating, ordering and a pass returning. Synthetic designs at a fixed clock, read through the semantics tree.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class DesignRecordsPageTest {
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

    private fun draw(record: DesignRecordRow, onOpenContract: (String) -> Unit = {}, card: DesignCardFacts = DesignCardFacts()) {
        composeRule.setContent {
            MaterialTheme {
                DesignPage(record = record, now = DR_NOW, thread = {}, onOpenContract = onOpenContract, card = card)
            }
        }
    }

    // ---------- what you asked for ----------

    @Test
    fun theLedeSaysWhatWasAskedAndThatTheDirectorWroteItAtTheNewestMessageItCameFrom() {
        draw(drRecord(drDesign(idea = "Alert the office when a `tide` table changes.", ideaMessages = listOf(DR_BASE + 120, DR_BASE + 360, DR_BASE + 240), ideaTime = DR_BASE + 600)))

        composeRule.onNodeWithTag(DESIGN_IDEA_TAG).assertTextEquals(
            "WHAT YOU ASKED FOR",
            "Alert the office when a tide table changes.",
            "written by the Director from this conversation, 22:19",
        )
    }

    @Test
    fun anIdeaFromNoMessageIsTimedWhenItWasWritten() {
        draw(drRecord(drDesign(idea = "Alert the office.", ideaTime = DR_BASE + 600)))

        composeRule.onNodeWithTag(DESIGN_IDEA_TAG).assertTextEquals(
            "WHAT YOU ASKED FOR",
            "Alert the office.",
            "written by the Director from this conversation, 22:23",
        )
    }

    @Test
    fun aDesignWithNoIdeaOpensWithNoEmptyLede() {
        draw(drRecord())

        composeRule.onAllNodesWithTag(DESIGN_IDEA_TAG).assertCountEquals(0)
    }

    @Test
    fun theIdeaLeadsThePageAboveTheStageStrip() {
        draw(drRecord(drDesign(idea = "Alert the office.", ideaTime = DR_BASE)))

        val tags = tagsDeep(composeRule.onNodeWithTag(DESIGN_PAGE_TAG, useUnmergedTree = true).fetchSemanticsNode())
        assert(tags.indexOf(DESIGN_IDEA_TAG) in 0 until tags.indexOfFirst { it.startsWith(DESIGN_STAGE_TAG_PREFIX) }) { tags.toString() }
    }

    // ---------- drafts ----------

    @Test
    fun aDraftIsABeingDraftedRowAfterTheContractsInTheOrderTheDesignHoldsThem() {
        val design = drDesign(
            contracts = listOf(drContract("example-owner/example-a", 1L)),
            drafts = listOf(drDraft("example-owner/example-c", DR_BASE + 60), drDraft("example-owner/example-b", DR_BASE + 120)),
        )

        draw(drRecord(design))

        val rows = tagsDeep(composeRule.onNodeWithTag(DESIGN_SECTION_TAG_PREFIX + "contracts", useUnmergedTree = true).fetchSemanticsNode())
            .filter { it.startsWith(DESIGN_CONTRACT_TAG_PREFIX) || it.startsWith(DESIGN_DRAFT_TAG_PREFIX) }
        assertEquals(
            listOf(
                DESIGN_CONTRACT_TAG_PREFIX + "example-owner/example-a",
                DESIGN_DRAFT_TAG_PREFIX + "example-owner/example-c",
                DESIGN_DRAFT_TAG_PREFIX + "example-owner/example-b",
            ),
            rows,
        )
    }

    @Test
    fun aDraftsRowNamesItsShortIdTitleCareFootAndIsBeingDrafted() {
        draw(drRecord(drDesign(drafts = listOf(drDraft("example-owner/example-c", DR_BASE + 60, care = "serious")))))

        composeRule.onNodeWithTag(DESIGN_DRAFT_TAG_PREFIX + "example-owner/example-c").assertTextEquals(
            "example-c",
            "Draft example-owner/example-c",
            "being drafted since 22:14 · not proposed yet",
            "serious",
            "being drafted",
        )
    }

    @Test
    fun aDraftOrderedAfterAContractAndADraftDrawsAChipForEach() {
        val first = "example-owner/example-a"
        val other = "example-owner/example-b"
        val ordered = drDraft("example-owner/example-c", DR_BASE + 60, care = "serious").copy(
            after = listOf(first, other),
            startsAfter = listOf(DesignStartAfterRow(first, "it reads the first one's rows"), DesignStartAfterRow(other)),
        )

        draw(drRecord(drDesign(contracts = listOf(drContract(first, 1L)), drafts = listOf(ordered, drDraft(other, DR_BASE + 120)))))

        // A chip with a reason is pressed for its tip, so it is a node of its own and not part of the row's merged text.
        composeRule.onNodeWithTag(DESIGN_DRAFT_TAG_PREFIX + "example-owner/example-c").assertTextEquals(
            "example-c",
            "Draft example-owner/example-c",
            "being drafted since 22:14 · not proposed yet",
            "serious",
            "after",
            "example-b",
            "being drafted",
        )
        composeRule.onNodeWithTag(CONTRACT_AFTER_CHIP_TAG_PREFIX + first, useUnmergedTree = true).assertTextEquals("example-a")
        composeRule.onNodeWithTag(CONTRACT_AFTER_CHIP_TAG_PREFIX + other, useUnmergedTree = true).assertTextEquals("example-b")
        composeRule.onNodeWithTag(DESIGN_DRAFT_TAG_PREFIX + other).assertTextEquals(
            "example-b",
            "Draft example-owner/example-b",
            "being drafted since 22:15 · not proposed yet",
            "not yet rated",
            "being drafted",
        )
    }

    @Test
    fun anUnratedDraftSaysNotYetRated() {
        draw(drRecord(drDesign(drafts = listOf(drDraft("example-owner/example-c", DR_BASE)))))

        composeRule.onNodeWithTag(DESIGN_DRAFT_TAG_PREFIX + "example-owner/example-c").assertTextEquals(
            "example-c",
            "Draft example-owner/example-c",
            "being drafted since 22:13 · not proposed yet",
            "not yet rated",
            "being drafted",
        )
    }

    @Test
    fun theContractsSectionIsDrawnForDraftsAloneAndItsNoteCountsThem() {
        draw(drRecord(drDesign(drafts = listOf(drDraft("example-owner/example-c", DR_BASE)))))

        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "contracts").assertTextEquals("CONTRACTS", "1 being drafted")
    }

    @Test
    fun theContractsNoteCountsTheContractsThenTheDraftsBeingDrafted() {
        val design = drDesign(
            contracts = listOf(drContract("example-owner/example-a", 1L)),
            drafts = listOf(drDraft("example-owner/example-c", DR_BASE), drDraft("example-owner/example-d", DR_BASE)),
        )

        draw(drRecord(design))

        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "contracts").assertTextEquals(
            "CONTRACTS",
            "1 proposed · 0 accepted · 2 being drafted",
        )
    }

    @Test
    fun pressingADraftsRowOpensItsContract() {
        val opened = mutableListOf<String>()
        draw(drRecord(drDesign(drafts = listOf(drDraft("example-owner/example-c", DR_BASE)))), onOpenContract = { opened += it })

        composeRule.onNodeWithTag(DESIGN_DRAFT_TAG_PREFIX + "example-owner/example-c").performClick()

        assertEquals(listOf("example-owner/example-c"), opened)
    }

    // ---------- a step's end ----------

    @Test
    fun aScoutThatReturnedDrawsTheTimeItEndedNotTheTimeItStarted() {
        draw(drRecord(steps = listOf(drStep("r1", "research", report = "An answer.", ended = DR_BASE + 300))))

        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "r1").performScrollTo()
            .assertTextEquals("Example subject r1", "An answer.", "22:18")
    }

    @Test
    fun aScoutTheRecordHoldsNoEndForDrawsWhenItStarted() {
        draw(drRecord(steps = listOf(drStep("r1", "research", report = "An answer."))))

        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "r1").performScrollTo()
            .assertTextEquals("Example subject r1", "An answer.", "22:13")
    }

    @Test
    fun aScoutThatFailedSaysTheStepFailedWithItsReasonAndWhenItEnded() {
        draw(drRecord(steps = listOf(drStep("r1", "research", status = "", ended = DR_BASE + 300, reason = "the agent stopped answering"))))

        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "r1").performScrollTo()
            .assertTextEquals("Example subject r1", "The step failed: the agent stopped answering", "22:18")
    }

    @Test
    fun aScoutThatFailedWithNoReasonSaysNoReport() {
        draw(drRecord(steps = listOf(drStep("r1", "research", status = "", ended = DR_BASE + 300))))

        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "r1").performScrollTo()
            .assertTextEquals("Example subject r1", "The step failed: no report", "22:18")
    }

    @Test
    fun aDiscoveryPassThatReturnedDrawsWhenItEndedInItsBudgetCell() {
        draw(drRecord(steps = listOf(drStep("s1", "discovery", verdict = "READY", counted = true, ended = DR_BASE + 300))))

        composeRule.onNodeWithTag(DESIGN_BUDGET_TAG_PREFIX + "discovery").assertTextEquals("Discovery · 1", "used 22:18 · ready")
    }

    @Test
    fun aDiscoveryPassThatFailedDrawsWhenItEndedAndItsReasonInTheBadNote() {
        draw(drRecord(steps = listOf(drStep("s1", "discovery", status = "", ended = DR_BASE + 300, reason = "the agent stopped answering"))))

        composeRule.onNodeWithTag(DESIGN_BUDGET_TAG_PREFIX + "discovery")
            .assertTextEquals("Discovery · 1", "the step failed 22:18 · still 1 left")
        composeRule.onNodeWithText("The discovery step failed 22:18: the agent stopped answering").assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Error))
    }

    @Test
    fun aPassThatFailedWithNoReasonSaysItEndedWithNoReturnAtTheTimeItEnded() {
        draw(drRecord(steps = listOf(drStep("s1", "discovery", status = "", ended = DR_BASE + 300))))

        composeRule.onNodeWithText("The discovery step failed 22:18: it ended with no return.").assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Error))
    }

    @Test
    fun aReturnedPassSaysWhenItEndedAndTheDraftsItRead() {
        val reads = listOf(DesignStepReadRow("example-owner/example-a", 0L), DesignStepReadRow("example-owner/example-b", 0L))
        draw(drRecord(steps = listOf(drStep("s1", "discovery", verdict = "READY", counted = true, ended = DR_BASE + 300, reads = reads))))

        composeRule.onNodeWithTag(DESIGN_PASS_TAG_PREFIX + "discovery").performScrollTo()
            .assertTextEquals("Discovery", "returned", "ready", "22:18 · read the two drafts: example-a and example-b")
    }

    @Test
    fun aReturnedPassNamesTheVersionOfEachContractItRead() {
        val reads = listOf(DesignStepReadRow("example-owner/example-a", 2L), DesignStepReadRow("example-owner/example-b", 0L))
        draw(drRecord(steps = listOf(drStep("s1", "closure", verdict = "READY", counted = true, ended = DR_BASE + 300, reads = reads))))

        composeRule.onNodeWithTag(DESIGN_PASS_TAG_PREFIX + "closure").performScrollTo()
            .assertTextEquals("Closure", "returned", "ready", "22:18 · read example-a v2 and example-b")
    }

    @Test
    fun aPassThatCameBackBlockedSaysWhatItWasGiven() {
        val reads = listOf(DesignStepReadRow("example-owner/example-a", 0L))
        draw(drRecord(steps = listOf(drStep("s1", "discovery", verdict = "BLOCKED", ended = DR_BASE + 300, reads = reads))))

        composeRule.onNodeWithTag(DESIGN_PASS_TAG_PREFIX + "discovery").performScrollTo()
            .assertTextEquals("Discovery", "returned", "blocked", "22:18 · was given the draft example-a")
    }

    @Test
    fun aReturnedPassWithNoReadsSaysNothingMore() {
        draw(drRecord(steps = listOf(drStep("s1", "discovery", verdict = "READY", counted = true, ended = DR_BASE + 300))))

        composeRule.onNodeWithTag(DESIGN_PASS_TAG_PREFIX + "discovery").performScrollTo().assertTextEquals("Discovery", "returned", "ready")
    }

    // ---------- the log ----------

    @Test
    fun theLogSaysADesignWasCreatedOrderedAndAPassReturnedAsTheWebWordsThem() {
        val log = listOf(
            DesignLogRow(seq = 1L, time = DR_BASE, what = "created", ids = listOf(DR_DESIGN), words = "Alert the office."),
            DesignLogRow(seq = 2L, time = DR_BASE + 60, what = "ordered", ids = listOf("example-owner/example-b", "example-owner/example-a")),
            DesignLogRow(seq = 3L, time = DR_BASE + 120, what = "discovery returned", ids = listOf("s1")),
            DesignLogRow(seq = 4L, time = DR_BASE + 180, what = "research ended", ids = listOf("r1"), words = "the agent stopped answering"),
        )

        draw(drRecord(log = log))

        composeRule.onNodeWithTag(DESIGN_LOG_TAG_PREFIX + "1").performScrollTo()
            .assertTextContains("Created $DR_DESIGN.").assertTextContains("Alert the office.")
        composeRule.onNodeWithTag(DESIGN_LOG_TAG_PREFIX + "2").performScrollTo()
            .assertTextContains("Ordered example-owner/example-b and example-owner/example-a.")
        composeRule.onNodeWithTag(DESIGN_LOG_TAG_PREFIX + "3").performScrollTo().assertTextContains("Discovery returned s1.")
        composeRule.onNodeWithTag(DESIGN_LOG_TAG_PREFIX + "4").performScrollTo()
            .assertTextContains("Research ended r1.").assertTextContains("the agent stopped answering")
    }

    // ---------- the released version ----------

    @Test
    fun aContractWhoseEpicReleasedSaysTheVersionItsEpicReleased() {
        val epic = EpicRow(
            id = "example-owner/example-a",
            repository = "example-repo",
            slug = "example-a",
            outcome = "released",
            changed = DR_BASE,
            live = false,
            runningSteps = emptyList(),
            endedSteps = 3,
            releaseTag = "v0.47.0",
        )
        val contract = drContract("example-owner/example-a", 1L, state = "accepted", epic = epic.id, epicPhase = "released")

        draw(
            drRecord(drDesign(contracts = listOf(contract))),
            card = DesignCardFacts(epicOf = { id -> if (id == epic.id) EpicNode(epic, null, null) else null }),
        )

        val texts = composeRule.onNodeWithTag(DESIGN_CONTRACT_TAG_PREFIX + contract.id).fetchSemanticsNode()
            .config.getOrNull(SemanticsProperties.Text).orEmpty().map { it.text }
        assert("released v0.47.0" in texts) { texts.toString() }
    }

    private fun tagsDeep(node: SemanticsNode): List<String> =
        node.children.flatMap { child -> listOfNotNull(child.config.getOrNull(SemanticsProperties.TestTag)) + tagsDeep(child) }
}
