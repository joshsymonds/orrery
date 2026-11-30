package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.text.TextLayoutResult
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicQuestionRow
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// A design in the inbox tree on Android: its tab, its well and the kids under it, inside its conversation's block and
// its project's card. Built from synthetic values at a fixed clock, and read through the semantics tree alone.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class InboxTreeDesignBlocksTest {
    private companion object {
        const val NOW = 100_000L
        const val CARD = "lighthouse-card"
        const val CONVO = "session:s1"
        const val DESIGN_ID = "lighthouse-0668c87/design-tide"
        const val SHORT_NAME = "design-tide"
        const val DESIGN_TITLE = "Tide alerts for the harbour"
        const val EPIC_ID = "lighthouse/rota-export"
        const val CONTRACT_ID = "lighthouse/tide-alerts"
        const val LOOSE_ID = "lighthouse/loose-export"
        const val STATE_LINE = "design · working"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun paneOf() = Pane(
        id = "s1",
        host = "laptop",
        session = "",
        window = 0,
        pane = 0,
        cwd = "/home/user/lighthouse",
        command = "",
        state = "working",
        summary = "",
        label = "Lamp",
        changed = NOW - 120,
        seen = 0L,
        question = "",
        questionHash = "",
        headless = true,
        orreryId = "conv-1",
    )

    private fun epic(id: String) = EpicRow(
        id = id,
        repository = "/home/user/lighthouse",
        slug = id.substringAfter('/'),
        outcome = "accepted",
        changed = 0L,
        live = true,
        runningSteps = emptyList(),
        endedSteps = 0,
        phaseAt = NOW - 49 * 60,
    )

    private fun epicNode(id: String) = EpicNode(epic(id), EpicDetail(epic(id), emptyList(), emptyList(), emptyList()), null)

    private fun contractNode(state: String = "proposed") = ContractNode(
        ContractRow(
            id = CONTRACT_ID,
            repository = "/home/user/lighthouse",
            title = "tide alerts",
            care = "",
            state = state,
            version = 3L,
            openDecisions = 0L,
            conversation = "conv-1",
            created = 0L,
            changed = NOW - 180,
        ),
    )

    private fun designRow(title: String = DESIGN_TITLE) = DesignRow(
        id = DESIGN_ID,
        title = title,
        conversation = "conv-1",
        created = 0L,
        ofOne = false,
        state = "working",
        contracts = listOf(
            DesignContractRow(
                id = CONTRACT_ID,
                title = "tide alerts",
                repository = "/home/user/lighthouse",
                state = "proposed",
                position = 1L,
                after = emptyList(),
                epic = EPIC_ID,
                epicPhase = "planning",
            ),
        ),
    )

    private fun designBlock(title: String = DESIGN_TITLE, record: DesignRecordRow? = null) =
        DesignBlock(designRow(title), kids = listOf(epicNode(EPIC_ID), contractNode()), record)

    private fun recordOf(steps: List<DesignStepRow> = emptyList(), questions: List<DesignQuestionRow> = emptyList()) =
        DesignRecordRow(designRow(), stage = DesignStageRow(steps = steps, questions = questions))

    private fun openQuestion(id: Long) = DesignQuestionRow(design = DESIGN_ID, id = id, text = "Which tide?", asked = NOW - 60)

    private fun runningStep(id: String, kind: String, subject: String) =
        DesignStepRow(step = id, kind = kind, subject = subject, created = NOW - 30, status = "running")

    // The style a text node under [ancestor] was laid out with.
    private fun styleOf(text: String, ancestor: String) = layoutOf(
        composeRule.onNode(hasText(text) and hasAnyAncestor(hasTestTag(ancestor)), useUnmergedTree = true),
    ).layoutInput

    private fun layoutOf(node: SemanticsNodeInteraction): TextLayoutResult {
        val found = node.fetchSemanticsNode()
        return composeRule.runOnIdle {
            val layouts = mutableListOf<TextLayoutResult>()
            requireNotNull(found.config[SemanticsActions.GetTextLayoutResult].action).invoke(layouts)
            layouts.single()
        }
    }

    private fun convo(designs: List<DesignBlock>, hung: List<Hung> = emptyList()) = Convo(
        key = CONVO,
        pane = paneOf(),
        hung = hung,
        folded = emptyList(),
        designs = designs,
    )

    private fun setCard(convo: Convo, opened: MutableList<String> = mutableListOf()) {
        composeRule.setContent {
            ProjectCard(
                project = Project(
                    key = CARD,
                    dir = "/home/user/lighthouse",
                    name = "lighthouse",
                    path = "~/lighthouse",
                    host = "",
                    convos = listOf(convo),
                    ended = emptyList(),
                ),
                folded = false,
                waiting = 0,
                endedOpen = false,
                onFold = {},
                onEnded = {},
                foldOpen = emptySet(),
                onConvoFold = {},
                convo = { c, open, onFold ->
                    ConvoRowItem(
                        convo = c,
                        now = NOW,
                        foldOpen = open,
                        onFold = onFold,
                        onOpen = { opened.add(it) },
                        onLongPress = {},
                    )
                },
            )
        }
    }

    // Any node whose test tag starts with [prefix]: the tag of a kind, whatever its key.
    private fun tagStartingWith(prefix: String) = SemanticsMatcher("test tag starts with $prefix") { node ->
        node.config.getOrNull(SemanticsProperties.TestTag)?.startsWith(prefix) == true
    }

    // Re-specified for D22: the tab holds the design's short name, its id past the last slash, in bold in the link colour,
    // and ends in a chevron. The old reading drew its title in the first ink with no chevron.
    @Test
    fun aDesignsTabHoldsItsShortNameInTheLinkColourAndEndsInAChevron() {
        setCard(convo(listOf(designBlock())))

        val name = styleOf(SHORT_NAME, "design-tab:$DESIGN_ID").style
        assertEquals(OrreryTokens.Role.ref, name.color)
        assertEquals(OrreryTokens.Font.Weight.bold, name.fontWeight)
        composeRule.onNode(
            hasTestTag("design-chevron:$DESIGN_ID") and hasAnyAncestor(hasTestTag("design-tab:$DESIGN_ID")),
            useUnmergedTree = true,
        ).assertExists()
        composeRule.onAllNodes(
            hasText(DESIGN_TITLE) and hasAnyAncestor(hasTestTag("design-tab:$DESIGN_ID")),
            useUnmergedTree = true,
        ).assertCountEquals(0)
    }

    // Re-specified for D22: the tab is named by the short name whatever the title, so a blank title changes nothing in it.
    @Test
    fun aDesignWithABlankTitleStillNamesItsTabByItsShortName() {
        setCard(convo(listOf(designBlock(title = " "))))

        composeRule.onNode(
            hasText(SHORT_NAME) and hasAnyAncestor(hasTestTag("design-tab:$DESIGN_ID")),
            useUnmergedTree = true,
        ).assertExists()
    }

    // Re-specified for D22: no count of contracts stands beside the tab; the old reading drew "1 contract" there.
    @Test
    fun noCountOfContractsStandsBesideTheTab() {
        setCard(convo(listOf(designBlock())))

        composeRule.onAllNodes(hasText("1 contract", substring = true), useUnmergedTree = true).assertCountEquals(0)
    }

    // Re-specified for D22: the page's first line is the summary, the design's title, on up to two lines, and a design
    // that owns contracts or epics has no state line. The old reading drew "design · ‹state›" first.
    @Test
    fun theHeadHoldsTheSummaryAndTheWellEveryKidRowWithNoStateLine() {
        setCard(convo(listOf(designBlock())))

        val summary = layoutOf(
            composeRule.onNode(hasText(DESIGN_TITLE) and hasTestTag("design-summary:$DESIGN_ID"), useUnmergedTree = true),
        ).layoutInput
        assertEquals(2, summary.maxLines)
        assertEquals(OrreryTokens.Ink.two, summary.style.color)
        composeRule.onNode(
            hasTestTag("design-summary:$DESIGN_ID") and hasAnyAncestor(hasTestTag("design-head:$DESIGN_ID")),
            useUnmergedTree = true,
        ).assertExists()
        composeRule.onAllNodes(hasText(STATE_LINE), useUnmergedTree = true).assertCountEquals(0)
        for (key in listOf("epic:$EPIC_ID", "contract:$CONTRACT_ID")) {
            composeRule.onNode(
                hasTestTag("hung:$key") and hasAnyAncestor(hasTestTag("design-well:$DESIGN_ID")),
                useUnmergedTree = true,
            ).assertExists()
        }
    }

    @Test
    fun theDesignBlockIsInsideItsConversationsBlockInsideTheProjectCard() {
        setCard(convo(listOf(designBlock())))

        composeRule.onNode(
            hasTestTag("design:$DESIGN_ID") and hasAnyAncestor(hasTestTag("convo-block:$CONVO")),
            useUnmergedTree = true,
        ).assertExists()
        composeRule.onNode(
            hasTestTag("convo-block:$CONVO") and hasAnyAncestor(hasTestTag("project:$CARD")),
            useUnmergedTree = true,
        ).assertExists()
    }

    @Test
    fun anEpicWithNoDesignIsARowOfItsConversationsBlockAndInNoWell() {
        val loose = EpicNode(epic(LOOSE_ID), EpicDetail(epic(LOOSE_ID), emptyList(), emptyList(), emptyList()), null)
        setCard(convo(listOf(designBlock()), hung = listOf(loose)))

        composeRule.onNode(
            hasTestTag("hung:epic:$LOOSE_ID") and hasAnyAncestor(hasTestTag("convo-block:$CONVO")),
            useUnmergedTree = true,
        ).assertExists()
        composeRule.onAllNodes(
            hasTestTag("hung:epic:$LOOSE_ID") and hasAnyAncestor(tagStartingWith("design-well:")),
            useUnmergedTree = true,
        ).assertCountEquals(0)
    }

    @Test
    fun aPressOnTheDesignsHeadOpensTheDesign() {
        val opened = mutableListOf<String>()
        setCard(convo(listOf(designBlock())), opened = opened)

        composeRule.onNodeWithTag("design-head:$DESIGN_ID").performClick()

        assertEquals(listOf("design:$DESIGN_ID"), opened)
        composeRule.onNode(
            hasTestTag("design-tab:$DESIGN_ID") and hasAnyAncestor(hasTestTag("design-head:$DESIGN_ID")),
            useUnmergedTree = true,
        ).assertExists()
    }

    @Test
    fun whatTheDesignAsksIsUnderItsSummaryInAttention() {
        setCard(convo(listOf(designBlock(record = recordOf(questions = listOf(openQuestion(1), openQuestion(2)))))))

        val asks = "2 questions open · its contract has something for you"
        assertEquals(OrreryTokens.Role.attention, styleOf(asks, "design-asks:$DESIGN_ID").style.color)
    }

    @Test
    fun aDesignThatOwnsNothingSaysWhereItStandsItsQuestionsInAttention() {
        val record = recordOf(
            steps = listOf(runningStep("p1", "research", "How many tables?")),
            questions = listOf(openQuestion(1)),
        )
        setCard(convo(listOf(DesignBlock(designRow(), kids = emptyList(), record = record))))

        composeRule.onNodeWithTag("design-state:$DESIGN_ID", useUnmergedTree = true)
            .fetchSemanticsNode()
            .config[SemanticsProperties.Text]
            .single()
            .let { line ->
                assertEquals("researching · 1 question for you", line.text)
                val asks = line.spanStyles.single()
                assertEquals(OrreryTokens.Role.attention, asks.item.color)
                assertEquals("1 question for you", line.text.substring(asks.start, asks.end))
            }
    }

    @Test
    fun aDesignThatOwnsAndRunsNothingSaysWhenItStarted() {
        setCard(convo(listOf(DesignBlock(designRow().copy(created = NOW - 300), kids = emptyList()))))

        composeRule.onNode(
            hasText("started 5m ago") and hasTestTag("design-state:$DESIGN_ID"),
            useUnmergedTree = true,
        ).assertExists()
    }

    @Test
    fun aDesignsRunningStepsAreRowsAtTheHeadOfItsWellAndOpenAsRunningThings() {
        val opened = mutableListOf<String>()
        val record = recordOf(steps = listOf(runningStep("p1", "discovery", DESIGN_ID)))
        setCard(convo(listOf(designBlock(record = record))), opened = opened)

        composeRule.onNode(
            hasTestTag("running:p1") and hasAnyAncestor(hasTestTag("design-well:$DESIGN_ID")),
            useUnmergedTree = true,
        ).assertExists()
        composeRule.onNode(hasText("steelman") and hasAnyAncestor(hasTestTag("running:p1")), useUnmergedTree = true)
            .assertExists()
        composeRule.onNode(hasText("discovery") and hasAnyAncestor(hasTestTag("running:p1")), useUnmergedTree = true)
            .assertExists()
        composeRule.onNodeWithTag("running:p1", useUnmergedTree = true).performClick()

        assertEquals(listOf("running:p1"), opened)
    }

    @Test
    fun anEpicItsStartOrderHoldsSaysWhatItWaitsForWithAGreyRim() {
        val first = DesignContractRow("lighthouse/office-alerts", "", "", "accepted", 1L, emptyList(), "lighthouse/office-epic", "building")
        val held = DesignContractRow(CONTRACT_ID, "", "", "accepted", 2L, listOf(first.id), EPIC_ID, "held")
        val requirement = EpicRequirementRow(id = "R1", text = "", evidence = "", kind = "check", state = "proven")
        val detail = EpicDetail(epic(EPIC_ID), emptyList(), listOf(requirement), emptyList())
        val design = designRow().copy(contracts = listOf(first, held))
        setCard(convo(listOf(DesignBlock(design, kids = listOf(EpicNode(epic(EPIC_ID), detail, null))))))

        composeRule.onNode(
            hasText("waits for office-alerts") and hasAnyAncestor(hasTestTag("hung:epic:$EPIC_ID")),
            useUnmergedTree = true,
        ).assertExists()
        val mark = composeRule.onNodeWithTag("epicmark:$EPIC_ID", useUnmergedTree = true)
            .fetchSemanticsNode().config[EpicMarkKey]
        assertEquals(listOf(RimTone.FIRM), mark.rim.map { it.tone })
    }

    @Test
    fun aContractsMarkIsInAttentionOnlyWhileItIsProposed() {
        val acceptedId = "lighthouse/accepted-alerts"
        val accepted = contractNode(state = "accepted").let { it.copy(contract = it.contract.copy(id = acceptedId)) }
        setCard(convo(emptyList(), hung = listOf(contractNode(), accepted)))

        val colourOf = { key: String ->
            composeRule.onNodeWithTag("mark:$key", useUnmergedTree = true).fetchSemanticsNode().config[GlyphColourKey]
        }
        assertEquals(OrreryTokens.Role.attention, colourOf("contract:$CONTRACT_ID"))
        assertEquals(OrreryTokens.Ink.two, colourOf("contract:$acceptedId"))
    }

    @Test
    fun anEpicsBlockerWrapsToTwoLinesBeforeItIsCut() {
        val question = EpicQuestionRow(id = "Q1", text = "Which branch?", turn = 1L, asked = NOW - 120)
        val detail = EpicDetail(epic(LOOSE_ID), emptyList(), questions = listOf(question))
        setCard(convo(emptyList(), hung = listOf(EpicNode(epic(LOOSE_ID), detail, null))))

        val blocker = layoutOf(
            composeRule.onNode(
                hasText("? ", substring = true) and hasAnyAncestor(hasTestTag("hung:epic:$LOOSE_ID")),
                useUnmergedTree = true,
            ),
        )
        assertEquals(2, blocker.layoutInput.maxLines)
    }

    @Test
    fun aFoldOfEndedEpicsLeadsWithAChevronThatSaysOpenOrShut() {
        val ended = EpicNode(epic(LOOSE_ID).copy(live = false, outcome = "released"), null, null)
        val folded = Convo(CONVO, paneOf(), emptyList(), listOf(ended))
        composeRule.setContent { ConvoRowItem(folded, NOW, false, {}, {}, {}) }

        composeRule.onNode(
            hasTestTag("fold-chevron:$CONVO") and hasAnyAncestor(hasTestTag("fold:$CONVO")),
            useUnmergedTree = true,
        ).assertExists()
        assertTrue(
            composeRule.onNodeWithTag("fold:$CONVO").fetchSemanticsNode().config[SemanticsProperties.StateDescription] == "shut",
        )
    }

    @Test
    fun aTapOnAKidInTheWellCallsOnOpenWithItsKey() {
        val opened = mutableListOf<String>()
        setCard(convo(listOf(designBlock())), opened = opened)

        composeRule.onNodeWithTag("hung:epic:$EPIC_ID", useUnmergedTree = true).performClick()

        assertEquals(listOf("epic:$EPIC_ID"), opened)
    }
}
