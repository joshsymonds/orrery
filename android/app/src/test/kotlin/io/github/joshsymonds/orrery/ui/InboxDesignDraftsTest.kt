package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.semantics.SemanticsNode
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDraftRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// A design's drafts in the inbox's tree (round 8, D.rowOf's "contract · being drafted"; round8-design-records R3): each is
// a row of the design's well, after its contracts and epics, that opens the contract being drafted. Synthetic values at
// a fixed clock, read through the semantics tree alone.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class InboxDesignDraftsTest {
    private companion object {
        const val NOW = 100_000L
        const val CONVO = "session:s1"
        const val DESIGN_ID = "lighthouse-0668c87/design-tide"
        const val CONTRACT_ID = "lighthouse/tide-alerts"
        const val DRAFT_ONE = "lighthouse/pilot-push"
        const val DRAFT_TWO = "lighthouse/alert-history"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun pane() = Pane(
        id = "s1",
        host = "laptop",
        session = "",
        window = 0,
        pane = 0,
        cwd = "/home/user/lighthouse",
        command = "",
        state = "idle",
        summary = "",
        label = "Lamp",
        changed = NOW - 120,
        seen = 0L,
        question = "",
        questionHash = "",
        headless = true,
        orreryId = "conv-1",
    )

    private fun draft(id: String) =
        DesignDraftRow(id = id, title = "Draft $id", repository = "/home/user/lighthouse", care = "", created = NOW - 60, updated = NOW - 30)

    private fun design(contracts: List<DesignContractRow> = emptyList(), drafts: List<DesignDraftRow>) = DesignRow(
        id = DESIGN_ID,
        title = "Tide alerts for the harbour",
        conversation = "conv-1",
        created = NOW - 900,
        ofOne = false,
        state = "drafting",
        contracts = contracts,
        drafts = drafts,
    )

    private val proposed = DesignContractRow(CONTRACT_ID, "tide alerts", "/home/user/lighthouse", "proposed", 1L, emptyList(), "", "")

    private fun contractNode() = ContractNode(
        ContractRow(CONTRACT_ID, "/home/user/lighthouse", "tide alerts", "", "proposed", 1L, 0L, "conv-1", NOW - 300, NOW - 300),
    )

    private fun project(block: DesignBlock, withPane: Boolean = true) = Project(
        key = "lighthouse-card",
        dir = "/home/user/lighthouse",
        name = "lighthouse",
        path = "~/lighthouse",
        host = "",
        convos = listOf(Convo(key = CONVO, pane = if (withPane) pane() else null, hung = emptyList(), folded = emptyList(), designs = listOf(block))),
        ended = emptyList(),
    )

    private fun setCard(project: Project, opened: MutableList<String> = mutableListOf()) {
        composeRule.setContent {
            ProjectCard(
                project = project,
                folded = false,
                waiting = 0,
                endedOpen = false,
                onFold = {},
                onEnded = {},
                foldOpen = emptySet(),
                onConvoFold = {},
                convo = { c, open, onFold ->
                    ConvoRowItem(convo = c, now = NOW, foldOpen = open, onFold = onFold, onOpen = { opened.add(it) }, onLongPress = {})
                },
            )
        }
    }

    private fun tagsDeep(node: SemanticsNode): List<String> =
        node.children.flatMap { child -> listOfNotNull(child.config.getOrNull(SemanticsProperties.TestTag)) + tagsDeep(child) }

    @Test
    fun eachDraftIsARowOfTheWellAfterTheContractsInTheOrderTheDesignHoldsThem() {
        val block = DesignBlock(design(listOf(proposed), listOf(draft(DRAFT_ONE), draft(DRAFT_TWO))), listOf(contractNode()))

        setCard(project(block))

        val rows = tagsDeep(composeRule.onNodeWithTag("design-well:$DESIGN_ID", useUnmergedTree = true).fetchSemanticsNode())
            .filter { it.startsWith("hung:") }
        assertEquals(listOf("hung:contract:$CONTRACT_ID", "hung:draft:$DRAFT_ONE", "hung:draft:$DRAFT_TWO"), rows)
    }

    @Test
    fun aDraftsRowNamesItsContractAndSaysItIsBeingDrafted() {
        setCard(project(DesignBlock(design(drafts = listOf(draft(DRAFT_ONE))), emptyList())))

        composeRule.onNodeWithTag("hung:draft:$DRAFT_ONE").assertTextEquals("pilot-push", "contract · being drafted")
    }

    @Test
    fun aDraftsMarkIsTheContractsDocInTheFourthInk() {
        setCard(project(DesignBlock(design(drafts = listOf(draft(DRAFT_ONE))), emptyList())))

        composeRule.onNode(hasTestTag("mark:draft:$DRAFT_ONE"), useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(GlyphColourKey, OrreryTokens.Ink.four))
    }

    @Test
    fun aDesignWhoseOnlyWorkIsDraftsOwnsThemAndDrawsNoStartedLine() {
        setCard(project(DesignBlock(design(drafts = listOf(draft(DRAFT_ONE))), emptyList())))

        composeRule.onAllNodes(hasText("started", substring = true) and hasAnyAncestor(hasTestTag("design-well:$DESIGN_ID")), useUnmergedTree = true)
            .assertCountEquals(0)
    }

    @Test
    fun pressingADraftsRowOpensItByItsKey() {
        val opened = mutableListOf<String>()
        setCard(project(DesignBlock(design(drafts = listOf(draft(DRAFT_ONE))), emptyList())), opened)

        composeRule.onNodeWithTag("hung:draft:$DRAFT_ONE").performClick()

        assertEquals(listOf("draft:$DRAFT_ONE"), opened)
    }

    @Test
    fun aDraftOpensAsItsContractsSheetOverItsConversationOrItsOwnPageWithNone() {
        val block = DesignBlock(design(drafts = listOf(draft(DRAFT_ONE))), emptyList())

        val sheet = treeOpeningOf("draft:$DRAFT_ONE", listOf(project(block)), emptyMap())
        val subject = ((sheet as TreeOpening.Sheet).subject as SheetSubject.Thing).link
        assertEquals(WorkKind.CONTRACT, subject.kind)
        assertEquals(DRAFT_ONE, subject.id)
        assertEquals("pilot-push", subject.name)

        assertEquals(TreeOpening.Contract(DRAFT_ONE), treeOpeningOf("draft:$DRAFT_ONE", listOf(project(block, withPane = false)), emptyMap()))
    }
}
