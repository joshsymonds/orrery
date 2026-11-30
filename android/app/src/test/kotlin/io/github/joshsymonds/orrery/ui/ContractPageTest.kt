package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.height
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.MainThreadComposeRule
import io.github.joshsymonds.orrery.api.ContractDecisionRow
import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractLengthRow
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRefusalRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractRowWriteRow
import io.github.joshsymonds.orrery.api.ContractShownRow
import io.github.joshsymonds.orrery.api.ContractStageRow
import io.github.joshsymonds.orrery.api.ContractVersionRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStartAfterRow
import io.github.joshsymonds.orrery.api.EpicAdditionRow
import io.github.joshsymonds.orrery.api.EpicAlternativeRow
import io.github.joshsymonds.orrery.api.EpicContractRow
import io.github.joshsymonds.orrery.api.EpicFailureRow
import io.github.joshsymonds.orrery.api.EpicPremiseRow
import io.github.joshsymonds.orrery.api.EpicReleaseStepRow
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.time.ZoneOffset

// Unix seconds: 15:03 UTC on a fixed day. Nothing in these tests reads the clock; every time is a fixture read in UTC.
private const val CP_TIME = 1_700_060_580L
private const val CP_CONTRACT_ID = "tidepool/tide-alerts"
private const val CP_TITLE = "Synthetic contract title"

private val cpSectionKeys = listOf(
    "intent", "failures", "additions", "requirements", "premises",
    "exclusions", "approach", "steps", "decisions", "checks",
)

private val cpAddition = EpicAdditionRow(
    location = "Synthetic location",
    what = "Synthetic addition what",
    why = "Synthetic addition why",
    cost = "Synthetic addition cost",
)

private val cpSteps = listOf(
    EpicReleaseStepRow(step = "Synthetic step one", target = "Synthetic target one", undo = "git revert"),
    EpicReleaseStepRow(step = "Synthetic step two", target = "Synthetic target two", undo = "none"),
)

private val cpOpenDecision = ContractDecisionRow(
    id = "D1",
    question = "Synthetic decision question",
    options = listOf("Synthetic option one", "Synthetic option two"),
    recommendation = "Synthetic option one",
    reason = "Synthetic decision reason",
    row = "F1",
    answer = "",
)

private val cpSettledDecision = cpOpenDecision.copy(id = "D2", question = "Synthetic settled question", answer = "Synthetic answer")

private fun cpContract(
    care: String = "limited",
    additions: List<EpicAdditionRow> = listOf(cpAddition),
    checks: String = "Done: the alerts arrive.\nEvidence: go test ./alerts\nQuality Bar: the verbatim line.",
) = EpicContractRow(
    title = CP_TITLE,
    approved = "",
    intent = "Synthetic intent text.",
    failures = listOf(
        EpicFailureRow(id = "F1", text = "Synthetic failure text", rating = care, response = "Synthetic failure response"),
    ),
    care = care,
    additions = additions,
    premises = listOf(EpicPremiseRow(id = "P1", text = "Synthetic premise text", ifWrong = "Synthetic premise if wrong")),
    exclusions = listOf("Synthetic exclusion text"),
    approach = "Synthetic approach text.",
    alternatives = listOf(
        EpicAlternativeRow(alternative = "Synthetic alternative", whyNot = "Synthetic why not", reconsider = "Synthetic reconsider"),
    ),
    releaseSteps = cpSteps,
    releaseThen = "",
    checks = checks,
    base = "",
    accepted = 0L,
)

private val cpRequirements = listOf(
    EpicRequirementRow(id = "R1", text = "Synthetic requirement text", evidence = "go test ./alerts", kind = "check", conclusion = "the test passes"),
    EpicRequirementRow(id = "R2", text = "Synthetic review text", evidence = "the owner reads it", kind = "review"),
    EpicRequirementRow(id = "R3", text = "Synthetic unproven text", evidence = "", kind = "check"),
)

private fun cpVersion(number: Long, contract: EpicContractRow = cpContract(), decisions: List<ContractDecisionRow> = emptyList()) =
    ContractVersionRow(number, contract, cpRequirements, decisions, "", "session", CP_TIME, emptyList(), emptyList())

private fun cpRecord(
    vararg versions: ContractVersionRow,
    state: String = "proposed",
    stage: ContractStageRow = ContractStageRow(),
): ContractRecordRow = ContractRecordRow(
    contract = ContractRow(CP_CONTRACT_ID, "tidepool", CP_TITLE, "limited", state, versions.last().version, 0, "convo", CP_TIME, CP_TIME),
    versions = versions.toList(),
    states = emptyList(),
    stage = stage,
)

private fun cpQuestion(id: Long, answer: String = "") = DesignQuestionRow(
    design = "tidepool/alerts",
    id = id,
    contract = CP_CONTRACT_ID,
    text = "Synthetic question $id",
    answer = answer,
    answered = if (answer.isEmpty()) 0L else CP_TIME,
)

private fun cpDesign(questions: List<DesignQuestionRow> = emptyList(), contracts: List<DesignContractRow> = emptyList()) = DesignRecordRow(
    design = DesignRow("tidepool/alerts", "Alerts", "convo", CP_TIME, false, "", contracts),
    stage = DesignStageRow(questions = questions),
)

private fun cpView(
    record: ContractRecordRow,
    design: DesignRecordRow? = null,
    live: Boolean = true,
    hasEpic: Boolean = false,
): ContractView = contractViewOf(ContractInput(record, design = design, live = live, hasEpic = hasEpic, writer = "alerts chat", zone = ZoneOffset.UTC))

// cpThread draws a question's thread as a node tagged with its key, which is all these tests need of it.
@Composable
private fun cpThread(question: DesignQuestionRow) {
    Text("thread ${question.key}", modifier = Modifier.testTag("thread:${question.key}"))
}

// setContractPage draws the page of [view] with [parts], on a page of [height] when given so its body scrolls.
private fun MainThreadComposeRule.setContractPage(view: ContractView, parts: PageParts = PageParts(thread = { cpThread(it) }), height: Int = 0) {
    setContent {
        MaterialTheme {
            ContractPage(view, parts, if (height > 0) Modifier.height(height.dp) else Modifier)
        }
    }
}

// cpReach scrolls the page until the node tagged tag is in view, so a click reaches it.
private fun MainThreadComposeRule.cpReach(tag: String) {
    onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(hasTestTag(tag))
}

// cpTextIn asserts a text is drawn inside the node tagged tag.
private fun MainThreadComposeRule.cpTextIn(tag: String, text: String) {
    onAllNodes(hasText(text) and hasAnyAncestor(hasTestTag(tag)), useUnmergedTree = true).assertCountEquals(1)
}

// cpCount is how many nodes carry the tag.
private fun MainThreadComposeRule.cpCount(tag: String): Int =
    onAllNodesWithTag(tag, useUnmergedTree = true).fetchSemanticsNodes().size

// cpTagsInOrder lists the test tags of the nodes whose tag starts with prefix, in the order the page draws them.
private fun MainThreadComposeRule.cpTagsInOrder(prefix: String): List<String> =
    onAllNodes(
        SemanticsMatcher("a tag starting with $prefix") { node ->
            node.config.getOrNull(SemanticsProperties.TestTag)?.startsWith(prefix) == true
        },
        useUnmergedTree = true,
    ).fetchSemanticsNodes().map { node -> node.config[SemanticsProperties.TestTag] }

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
class ContractPageTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    @Test
    fun theTenSectionsAreDrawnInTheDocumentsOrder() {
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1))))

        assertEquals(cpSectionKeys.map { CONTRACT_SECTION_TAG_PREFIX + it }, composeRule.cpTagsInOrder(CONTRACT_SECTION_TAG_PREFIX))
    }

    @Test
    fun theDecisionLineShowsTitleCareTheFailuresThatSetItDecisionsAndVersions() {
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1), cpVersion(2, decisions = listOf(cpOpenDecision)))))

        composeRule.cpTextIn(CONTRACT_DLINE_TAG, CP_TITLE)
        composeRule.cpTextIn(CONTRACT_DLINE_TAG, "limited")
        composeRule.cpTextIn(CONTRACT_DLINE_TAG, "set by")
        composeRule.onNode(hasTestTag("idc:F1") and hasAnyAncestor(hasTestTag(CONTRACT_DLINE_TAG)), useUnmergedTree = true).assertExists()
        composeRule.cpTextIn(CONTRACT_DLINE_TAG, "Decisions needed: 1")
        composeRule.cpTextIn(CONTRACT_DLINE_TAG, "2 versions")
        composeRule.onNodeWithTag(CONTRACT_RECORD_TAG, useUnmergedTree = true)
            .assertTextEquals("v2 · proposed 15:03 · no steelman pass read v2")
        composeRule.onNodeWithTag(CONTRACT_WRITER_TAG).assertTextEquals("written by the Director in alerts chat")
    }

    @Test
    fun releaseStepsAreNamedAsTheServerNamesThemWithTheUndoNoneChip() {
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1))))

        composeRule.onAllNodesWithText("2 steps · 1 cannot be undone", useUnmergedTree = true).assertCountEquals(1)
        assertEquals(1, composeRule.cpCount(CONTRACT_ROW_TAG_PREFIX + "S1"))
        assertEquals(1, composeRule.cpCount(CONTRACT_ROW_TAG_PREFIX + "S2"))
        assertEquals(1, composeRule.cpCount(STEP_UNDO_NONE_TAG_PREFIX + "2"))
        assertEquals(0, composeRule.cpCount(STEP_UNDO_NONE_TAG_PREFIX + "1"))
        composeRule.onNodeWithTag(STEP_UNDO_NONE_TAG_PREFIX + "2").assertTextEquals("none: cannot be undone")
        composeRule.cpTextIn(CONTRACT_ROW_TAG_PREFIX + "S1", "Synthetic target one")
        composeRule.cpTextIn(CONTRACT_ROW_TAG_PREFIX + "S1", "git revert")
    }

    @Test
    fun theStepsAreReportedShownOnlyOnceTheSectionIsOnScreenWithTheServersRefs() {
        val reported = mutableListOf<Pair<Long, List<String>>>()
        val left = listOf(ContractLeftRow("not_shown", "S1", "phrase"), ContractLeftRow("not_shown", "S2", "phrase"))
        val view = cpView(cpRecord(cpVersion(1, cpContract(care = "severe")), stage = ContractStageRow(left = left)))
        composeRule.setContractPage(
            view,
            PageParts(thread = { cpThread(it) }, onShown = { version, rows -> reported += version to rows }),
            height = 240,
        )

        composeRule.waitForIdle()
        assertEquals(emptyList<Pair<Long, List<String>>>(), reported)
        composeRule.cpTextIn(CONTRACT_SECTION_TAG_PREFIX + "steps", "read this before Accept")
        composeRule.onNodeWithTag(STEPS_READ_TAG, useUnmergedTree = true).assertTextEquals("read this before Accept")

        composeRule.cpReach(CONTRACT_ROW_TAG_PREFIX + "S2")
        composeRule.waitForIdle()

        assertTrue(reported.isNotEmpty())
        assertEquals(setOf(1L to listOf("S1", "S2")), reported.toSet())
    }

    @Test
    fun aSectionThatWasReadSaysYouReadThisAndReportsNothing() {
        val reported = mutableListOf<Pair<Long, List<String>>>()
        val shown = listOf(ContractShownRow(1, "S1", CP_TIME), ContractShownRow(1, "S2", CP_TIME))
        val view = cpView(cpRecord(cpVersion(1, cpContract(care = "severe")), stage = ContractStageRow(shown = shown)))
        composeRule.setContractPage(view, PageParts(onShown = { version, rows -> reported += version to rows }))

        composeRule.cpReach(CONTRACT_SECTION_TAG_PREFIX + "steps")
        composeRule.waitForIdle()

        composeRule.onNodeWithTag(STEPS_READ_TAG, useUnmergedTree = true).assertTextEquals("you read this")
        assertEquals(emptyList<Pair<Long, List<String>>>(), reported)
    }

    @Test
    fun aRowWriteIsNeverDrawnAsARating() {
        val write = ContractRowWriteRow(seq = 1, version = 1, row = "F1", action = "write", time = CP_TIME)
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1), stage = ContractStageRow(writes = listOf(write)))))

        composeRule.cpTextIn(CONTRACT_ROW_TAG_PREFIX + "F1", "limited")
        composeRule.onAllNodesWithText("rated by", substring = true, ignoreCase = true, useUnmergedTree = true).assertCountEquals(0)
        composeRule.onAllNodesWithText("orreryd", substring = true, useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun theCareNoteNamesTheLevelAndTheFailuresThatSetIt() {
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1, cpContract(care = "severe")))))

        composeRule.onNodeWithTag(CONTRACT_CARE_TAG).assertTextEquals("Level of care: severe, set by", "F1")
    }

    @Test
    fun eachUndecidedAdditionOffersKeepAndStrikeByItsPositionAndSaysWhenItWasAsked() {
        val kept = mutableListOf<Int>()
        val struck = mutableListOf<Int>()
        val other = cpAddition.copy(what = "Synthetic other addition what")
        composeRule.setContractPage(
            cpView(cpRecord(cpVersion(1, cpContract(additions = listOf(cpAddition, other))))),
            PageParts(onKeep = { kept += it }, onStrike = { struck += it }),
        )

        composeRule.cpReach(ADDITION_KEEP_TAG_PREFIX + "A1")
        composeRule.onNodeWithTag(ADDITION_KEEP_TAG_PREFIX + "A1").performClick()
        composeRule.cpReach(ADDITION_STRIKE_TAG_PREFIX + "A2")
        composeRule.onNodeWithTag(ADDITION_STRIKE_TAG_PREFIX + "A2").performClick()

        assertEquals(listOf(0), kept)
        assertEquals(listOf(1), struck)
        composeRule.onNodeWithTag(ADDITION_ASKED_TAG_PREFIX + "A1", useUnmergedTree = true)
            .assertTextEquals("Asked in the conversation 15:03. Say “keep it” or “strike it” there, or press here.")
        composeRule.onNodeWithTag(ADDITION_ROW_TAG_PREFIX + "A1", useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(RailKey, Rail.ATTENTION))
        composeRule.onNodeWithTag(CONTRACT_SECTION_TAG_PREFIX + "additions", useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(AttentionKey, true))
    }

    @Test
    fun aKeptAdditionSaysWhoKeptItWhenAndInWhatWords() {
        val writes = listOf(
            ContractRowWriteRow(seq = 1, version = 1, row = "A1", action = "keep", words = "keep it", maker = RecordMakerRow("owner_serve"), time = CP_TIME + 360),
        )
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1), stage = ContractStageRow(writes = writes))))

        composeRule.onNodeWithTag(ADDITION_DECIDED_TAG_PREFIX + "A1").assertTextEquals("kept")
        composeRule.onNodeWithTag(ADDITION_BY_TAG_PREFIX + "A1").assertTextEquals("Kept by you · 15:09", "“keep it”")
        composeRule.onNodeWithTag(ADDITION_BY_TAG_PREFIX + "A1").assert(SemanticsMatcher.expectValue(MakerKey, "you"))
        assertEquals(0, composeRule.cpCount(ADDITION_KEEP_TAG_PREFIX + "A1"))
    }

    @Test
    fun aStrikeWithNoMakerIsTheDirectorsAndTheRowStaysInPlaceStruck() {
        val writes = listOf(ContractRowWriteRow(seq = 1, version = 1, row = "A1", action = "strike", words = "", time = CP_TIME + 360))
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1), stage = ContractStageRow(writes = writes))))

        composeRule.onNodeWithTag(ADDITION_DECIDED_TAG_PREFIX + "A1").assertTextEquals("struck")
        composeRule.onNodeWithTag(ADDITION_BY_TAG_PREFIX + "A1").assertTextEquals("Struck by the Director · 15:09")
        composeRule.onNodeWithTag(ADDITION_BY_TAG_PREFIX + "A1").assert(SemanticsMatcher.expectValue(MakerKey, "director"))
        composeRule.cpTextIn(ADDITION_ROW_TAG_PREFIX + "A1", "No row goes with it. The next version is coming without it.")
    }

    @Test
    fun aFrozenContractOffersNoKeepOrStrikeAndSaysNotDecided() {
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1, decisions = listOf(cpOpenDecision)), state = "accepted")))

        assertEquals(0, composeRule.cpCount(ADDITION_KEEP_TAG_PREFIX + "A1"))
        composeRule.cpTextIn(ADDITION_ROW_TAG_PREFIX + "A1", "not decided")
        composeRule.cpTextIn(CONTRACT_DLINE_TAG, "Decisions needed: none")
    }

    // Re-specified for round 8 K22: an open decision is answered on the page when the page is given the way to answer it
    // (Contracts.Answer, round8-contract-fields R4), so a page given none draws the question to read and no foot, where
    // it said "Say your answer to D1 in the conversation." while no call answered a decision.
    @Test
    fun anOpenDecisionIsAQuestionBlockAndASettledOneALine() {
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1, decisions = listOf(cpOpenDecision, cpSettledDecision)))))

        composeRule.cpTextIn(CONTRACT_DECISION_TAG_PREFIX + "D1", "Synthetic decision question")
        composeRule.cpTextIn(CONTRACT_DECISION_TAG_PREFIX + "D1", "the Director")
        composeRule.cpTextIn(CONTRACT_DECISION_TAG_PREFIX + "D1", "concerns")
        composeRule.cpTextIn(CONTRACT_OPTION_TAG_PREFIX + "D1:0", "recommended")
        assertEquals(0, composeRule.onAllNodes(hasText("recommended") and hasAnyAncestor(hasTestTag(CONTRACT_OPTION_TAG_PREFIX + "D1:1")), useUnmergedTree = true).fetchSemanticsNodes().size)
        assertEquals(0, composeRule.cpCount(DECISION_BOX_TAG_PREFIX + "D1"))
        composeRule.cpTextIn(CONTRACT_DECISION_TAG_PREFIX + "D2", "Synthetic answer")
        composeRule.onNodeWithTag(CONTRACT_ROW_TAG_PREFIX + "F1", useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(RailKey, Rail.ATTENTION))
        composeRule.onNodeWithTag(CONTRACT_SECTION_TAG_PREFIX + "decisions", useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(AttentionKey, true))
    }

    @Test
    fun openQuestionsComeFirstThenSettledOnesUnderSettled() {
        val design = cpDesign(questions = listOf(cpQuestion(2, answer = "Synthetic choice"), cpQuestion(1)))
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1)), design = design))

        val drawn = composeRule.onAllNodes(
            hasTestTag("thread:Q1") or hasText("Settled:") or hasTestTag("thread:Q2"),
            useUnmergedTree = true,
        ).fetchSemanticsNodes().map { node ->
            node.config.getOrNull(SemanticsProperties.TestTag) ?: node.config[SemanticsProperties.Text].single().text
        }
        assertEquals(listOf("thread:Q1", "Settled:", "thread:Q2"), drawn)
    }

    @Test
    fun noOpenDecisionReadsNoneInTheOkTone() {
        val design = cpDesign(questions = listOf(cpQuestion(1, answer = "Synthetic choice")))
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1)), design = design))

        composeRule.onNodeWithTag(CONTRACT_DECISIONS_NONE_TAG).assertTextEquals("None. Settled:")
        composeRule.onNodeWithTag(CONTRACT_DECISIONS_NONE_TAG).assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Ok))
        assertEquals(1, composeRule.cpCount("thread:Q1"))
    }

    @Test
    fun eachRowsTalkControlNamesTheRowAcrossItsDesignAndIsLitWhileTheAboutNamesIt() {
        val asked = mutableListOf<RowAbout>()
        composeRule.setContractPage(
            cpView(cpRecord(cpVersion(1))),
            PageParts(ways = RecordWays(onAbout = { asked += it }, aboutId = "tide-alerts P1")),
        )

        composeRule.cpReach(CONTRACT_TALK_TAG_PREFIX + "F1")
        composeRule.onNodeWithTag(CONTRACT_TALK_TAG_PREFIX + "F1").performClick()
        composeRule.cpReach(CONTRACT_TALK_TAG_PREFIX + "P1")
        composeRule.onNodeWithTag(CONTRACT_TALK_TAG_PREFIX + "P1").assertIsSelected()

        assertEquals(listOf(RowAbout("tide-alerts F1", "Synthetic failure text")), asked)
    }

    @Test
    fun anEndedConversationOrAnAcceptedContractDrawsNoTalkControl() {
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1)), live = false), PageParts(ways = RecordWays(onAbout = {})))

        assertEquals(0, composeRule.cpCount(CONTRACT_TALK_TAG_PREFIX + "F1"))
    }

    @Test
    fun aRefusalIsShownUnderTheRowItRefusedOnTheBadRail() {
        val refusal = ContractRefusalRow(seq = 1, version = 2, field = "F1", text = "F1: the text is not a failure", time = CP_TIME)
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1), stage = ContractStageRow(refusals = listOf(refusal)))))

        composeRule.onNodeWithTag(CONTRACT_REFUSAL_TAG_PREFIX + "F1").assertTextEquals("Refused by the checks: the text is not a failure")
        composeRule.onNodeWithTag(CONTRACT_ROW_TAG_PREFIX + "F1", useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(RailKey, Rail.BAD))
    }

    @Test
    fun theLengthMeterSaysItsLinesLevelAndTitle() {
        val stage = ContractStageRow(length = ContractLengthRow(lines = 41, warn = 41, strong = 61))
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1), stage = stage)))

        composeRule.onNodeWithTag(CONTRACT_LENGTH_TAG, useUnmergedTree = true).assertTextEquals("41 lines · long")
        composeRule.onNodeWithTag(CONTRACT_LENGTH_TAG, useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(LengthLevelKey, LengthLevel.WARN))
    }

    @Test
    fun aRequirementsEvidenceIsCodeForACheckWordsForAReviewAndSaysSoWhenThereIsNone() {
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1))))

        composeRule.cpTextIn(CONTRACT_ROW_TAG_PREFIX + "R1", "go test ./alerts")
        composeRule.cpTextIn(CONTRACT_ROW_TAG_PREFIX + "R1", "the test passes")
        composeRule.cpTextIn(CONTRACT_ROW_TAG_PREFIX + "R2", "the owner reads it")
        composeRule.cpTextIn(CONTRACT_ROW_TAG_PREFIX + "R3", "no evidence named")
    }

    @Test
    fun theChecksAreTheirKeyedLinesWithTheFixedQualityBar() {
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1))))

        composeRule.cpTextIn(CONTRACT_CHECK_TAG_PREFIX + "Done", "the alerts arrive.")
        composeRule.cpTextIn(CONTRACT_CHECK_TAG_PREFIX + "Evidence", "go test ./alerts")
        composeRule.cpTextIn(CONTRACT_CHECK_TAG_PREFIX + "Quality bar", QUALITY_BAR)
        composeRule.onAllNodesWithText("the verbatim line.", substring = true, useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun theBandsChipsOpenTheDesignsOtherContracts() {
        val opened = mutableListOf<String>()
        val contracts = listOf(
            DesignContractRow(CP_CONTRACT_ID, "Tide alerts", "tidepool", "proposed", 1, emptyList(), "", ""),
            DesignContractRow("tidepool/history", "History", "tidepool", "set_aside", 2, emptyList(), "", ""),
        )
        composeRule.setContractPage(
            cpView(cpRecord(cpVersion(1)), design = cpDesign(contracts = contracts)),
            PageParts(ways = RecordWays(onOpenContract = { opened += it })),
        )

        composeRule.onNodeWithTag(CONTRACT_BAND_CHIP_TAG_PREFIX + CP_CONTRACT_ID).assertIsSelected()
        composeRule.onNodeWithTag(CONTRACT_BAND_CHIP_TAG_PREFIX + "tidepool/history").assertTextEquals("history", "set aside")
        composeRule.onNodeWithTag(CONTRACT_BAND_CHIP_TAG_PREFIX + CP_CONTRACT_ID).performClick()
        composeRule.onNodeWithTag(CONTRACT_BAND_CHIP_TAG_PREFIX + "tidepool/history").performClick()

        assertEquals(listOf("tidepool/history"), opened)
        composeRule.cpTextIn(CONTRACT_AFTER_TAG, "starts first")
    }

    @Test
    fun theVersionsToggleOpensTheTableAndARowDrawsThatVersion() {
        val picked = mutableListOf<Long>()
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1), cpVersion(2))), PageParts(onPick = { picked += it }))

        assertEquals(0, composeRule.cpCount(CONTRACT_VERSION_TAG_PREFIX + "1"))
        composeRule.onNodeWithTag(CONTRACT_VERSIONS_TAG).performClick()
        composeRule.cpReach(CONTRACT_VERSION_TAG_PREFIX + "1")
        composeRule.onNodeWithTag(CONTRACT_VERSION_TAG_PREFIX + "2").assertIsSelected()
        composeRule.cpTextIn(CONTRACT_VERSION_TAG_PREFIX + "1", "no pass read it")
        composeRule.cpTextIn(CONTRACT_VERSION_TAG_PREFIX + "1", "the Director")
        composeRule.onNodeWithTag(CONTRACT_VERSION_TAG_PREFIX + "1").performClick()

        assertEquals(listOf(1L), picked)
    }

    @Test
    fun theWriterLinkOpensTheConversationThatWroteIt() {
        val opened = mutableListOf<String>()
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1))), PageParts(ways = RecordWays(onOpenWriter = { opened += it })))

        composeRule.onNodeWithTag(CONTRACT_WRITER_TAG).performClick()

        assertEquals(listOf("convo"), opened)
    }

    @Test
    fun theWorkIsDrawnAboveTheSections() {
        composeRule.setContractPage(
            cpView(cpRecord(cpVersion(1))),
            PageParts(work = { Text("Synthetic work", modifier = Modifier.testTag("synthetic-work")) }),
        )

        val order = composeRule.cpTagsInOrder("")
            .filter { it == CONTRACT_DLINE_TAG || it == "synthetic-work" || it == CONTRACT_SECTION_TAG_PREFIX + "intent" }
        assertEquals(listOf(CONTRACT_DLINE_TAG, "synthetic-work", CONTRACT_SECTION_TAG_PREFIX + "intent"), order)
    }

    private fun cpAnswering(
        words: MutableList<Pair<String, String>> = mutableListOf(),
        accepts: MutableList<String> = mutableListOf(),
        sending: Boolean = false,
        refusal: Pair<String, String>? = null,
    ) = PageParts(
        thread = { cpThread(it) },
        answering = DecisionAnswering(sending, refusal, onWords = { decision, said -> words += decision to said }, onAccept = { accepts += it }),
    )

    @Test
    fun anOpenDecisionIsAnsweredOnThePageByAnOptionsPress() {
        val words = mutableListOf<Pair<String, String>>()
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1, decisions = listOf(cpOpenDecision)))), cpAnswering(words), height = 800)
        composeRule.cpReach(CONTRACT_OPTION_TAG_PREFIX + "D1:1")

        composeRule.onNodeWithTag(CONTRACT_OPTION_TAG_PREFIX + "D1:1").performClick()

        assertEquals(listOf("D1" to "Synthetic option two"), words)
    }

    @Test
    fun aDecisionsBoxSendsTheOwnersWordsTrimmedAndAcceptTakesTheRecommendation() {
        val words = mutableListOf<Pair<String, String>>()
        val accepts = mutableListOf<String>()
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1, decisions = listOf(cpOpenDecision)))), cpAnswering(words, accepts), height = 800)
        composeRule.cpReach(DECISION_ACCEPT_TAG_PREFIX + "D1")

        composeRule.onNodeWithText("Answer D1", useUnmergedTree = true).assertExists()
        composeRule.onNodeWithTag(DECISION_SEND_TAG_PREFIX + "D1").assertIsNotEnabled()
        composeRule.onNodeWithTag(DECISION_ACCEPT_TAG_PREFIX + "D1")
            .assertTextEquals("Accept: Synthetic option one")
            .assert(SemanticsMatcher.expectValue(QuestionPrimaryKey, true))
            .performClick()
        composeRule.onNodeWithTag(DECISION_BOX_TAG_PREFIX + "D1").performTextReplacement("  two days then  ")
        composeRule.onNodeWithTag(DECISION_ACCEPT_TAG_PREFIX + "D1").assert(SemanticsMatcher.expectValue(QuestionPrimaryKey, false))
        composeRule.onNodeWithTag(DECISION_SEND_TAG_PREFIX + "D1").assert(SemanticsMatcher.expectValue(QuestionPrimaryKey, true)).performClick()

        assertEquals(listOf("D1"), accepts)
        assertEquals(listOf("D1" to "two days then"), words)
    }

    @Test
    fun whileAnAnswerIsSendingTheDecisionsControlsAreHeldAndARefusalIsDrawnInItsBlock() {
        composeRule.setContractPage(
            cpView(cpRecord(cpVersion(1, decisions = listOf(cpOpenDecision)))),
            cpAnswering(sending = true, refusal = "D1" to "Not answered: D1 is answered. Nothing changed."),
            height = 800,
        )
        composeRule.cpReach(DECISION_REFUSAL_TAG_PREFIX + "D1")

        composeRule.onNodeWithTag(DECISION_BOX_TAG_PREFIX + "D1").assertIsNotEnabled()
        composeRule.onNodeWithTag(DECISION_ACCEPT_TAG_PREFIX + "D1").assertIsNotEnabled()
        composeRule.onNodeWithTag(CONTRACT_OPTION_TAG_PREFIX + "D1:0").assertIsNotEnabled()
        composeRule.onNodeWithTag(DECISION_REFUSAL_TAG_PREFIX + "D1").assertTextEquals("Not answered: D1 is answered. Nothing changed.")
    }

    @Test
    fun aFailuresResponseIsLedByItsVerbInBold() {
        val failures = listOf(
            EpicFailureRow(id = "F1", text = "Synthetic failure", rating = "severe", response = "R4", verb = "prevent"),
            EpicFailureRow(id = "F2", text = "Synthetic other failure", rating = "limited", response = "it is rare"),
        )
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1, contract = cpContract().copy(failures = failures)))))

        val led = composeRule.onNodeWithTag(FAILURE_RESPONSE_TAG_PREFIX + "F1", useUnmergedTree = true).assertTextEquals("prevent: R4")
            .fetchSemanticsNode().config[SemanticsProperties.Text].single()
        val bold = led.spanStyles.single { it.item.fontWeight != null }
        assertEquals("prevent:", led.text.substring(bold.start, bold.end))
        composeRule.onNodeWithTag(FAILURE_RESPONSE_TAG_PREFIX + "F2", useUnmergedTree = true).assertTextEquals("it is rare")
    }

    @Test
    fun aPremiseSaysWhetherWhatYouAskedForSurvivesIt() {
        val premises = listOf(
            EpicPremiseRow(id = "P1", text = "Synthetic premise", ifWrong = "R3 reads it", survives = true),
            EpicPremiseRow(id = "P2", text = "Synthetic other premise", ifWrong = "pushes go to nobody", survives = false),
            EpicPremiseRow(id = "P3", text = "Synthetic unsaid premise", ifWrong = "unknown"),
        )
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1, contract = cpContract().copy(premises = premises)))))

        composeRule.onNodeWithTag(PREMISE_SURVIVES_TAG_PREFIX + "P1", useUnmergedTree = true)
            .assertTextEquals("what you asked for survives")
            .assert(SemanticsMatcher.expectValue(ChipToneKey, ChipTone.Ok))
        composeRule.onNodeWithTag(PREMISE_SURVIVES_TAG_PREFIX + "P2", useUnmergedTree = true)
            .assertTextEquals("cannot survive")
            .assert(SemanticsMatcher.expectValue(ChipToneKey, ChipTone.Bad))
            .assert(SemanticsMatcher.expectValue(ChipGlyphKey, Glyph.WARN))
        assertEquals(0, composeRule.cpCount(PREMISE_SURVIVES_TAG_PREFIX + "P3"))
    }

    @Test
    fun aRequirementsTestsAndCommandAreDrawnInCodeApartFromItsConclusion() {
        val requirements = listOf(
            EpicRequirementRow(
                id = "R4",
                text = "Synthetic retried send",
                evidence = "",
                kind = "check",
                conclusion = "Synthetic conclusion",
                capture = listOf("go", "test", "-run", "TestRetryThrice", "./push/..."),
                tests = listOf("push/retry_test.go"),
            ),
        )
        composeRule.setContractPage(
            cpView(cpRecord(ContractVersionRow(1, cpContract(), requirements, emptyList(), "", "session", CP_TIME, emptyList(), emptyList()))),
        )

        val pieces = composeRule.onAllNodesWithTag(REQUIREMENT_ITEM_TAG_PREFIX + "R4", useUnmergedTree = true).fetchSemanticsNodes()
            .map { it.config[SemanticsProperties.Text].single().text }
        assertEquals(listOf("push/retry_test.go", "go test -run TestRetryThrice ./push/..."), pieces)
        composeRule.cpTextIn(CONTRACT_ROW_TAG_PREFIX + "R4", "Synthetic conclusion")
        assertEquals(0, composeRule.onAllNodes(hasText("no evidence named") and hasAnyAncestor(hasTestTag(CONTRACT_ROW_TAG_PREFIX + "R4")), useUnmergedTree = true).fetchSemanticsNodes().size)
    }

    @Test
    fun anAfterChipShowsWhyItStartsAfterOnALongPress() {
        val first = "tidepool/change-feed"
        val contracts = listOf(
            DesignContractRow(first, "Change feed", "tidepool", "proposed", 1L, emptyList(), "", ""),
            DesignContractRow(
                CP_CONTRACT_ID,
                CP_TITLE,
                "tidepool",
                "proposed",
                2L,
                listOf(first),
                "",
                "",
                startsAfter = listOf(DesignStartAfterRow(first, "it reads the feed's changes")),
            ),
        )
        composeRule.setContractPage(cpView(cpRecord(cpVersion(1)), design = cpDesign(contracts = contracts)))

        composeRule.onNodeWithText("it reads the feed's changes", useUnmergedTree = true).assertDoesNotExist()
        composeRule.onNodeWithTag(CONTRACT_AFTER_CHIP_TAG_PREFIX + first, useUnmergedTree = true)
            .assertTextEquals("change-feed")
            .performTouchInput { longClick() }

        composeRule.onNodeWithText("it reads the feed's changes", useUnmergedTree = true).assertExists()
    }
}
