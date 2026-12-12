package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsNotSelected
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.text.TextLayoutResult
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

// A conversation's work links on the phone (round 8, D9; audit 1 H9 to H12, audit 3 G1 to G4 and H1 to H3): the links
// workLinksOf names from synthetic rows, the title row's one link and "+N", their faces, the taps, the lit link, and the
// list "+N" opens, read through the semantics tree alone at a fixed clock.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class WorkLinkTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val CONVO = "session:conv-1"
        const val OTHER_CONVO = "session:conv-2"
        const val TIDE_DESIGN = "lighthouse/tide-alerts"
        const val BLANK_DESIGN = "lighthouse/blank"
        const val LAMP_DESIGN = "lighthouse/lamp"
        const val STAND_IN = "lighthouse/stand-alone"
        const val TIDE_EPIC = "lighthouse/tide-epic"
        const val LOOSE_EPIC = "lighthouse/loose-export"
        const val ENDED_EPIC = "lighthouse/ended-export"
        const val LAMP_CONTRACT = "lighthouse/lamp-wiring"
        const val LOOSE_CONTRACT = "lighthouse/loose-contract"
        const val REPOSITORY = "/home/user/lighthouse"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val opened = mutableListOf<WorkLink>()
    private val openedKeys = mutableListOf<String>()
    private val openedDesigns = mutableListOf<String>()
    private var allCalls = 0

    private fun epic(id: String, live: Boolean = true) = EpicRow(
        id = id,
        repository = REPOSITORY,
        slug = id.substringAfter('/'),
        outcome = "accepted",
        changed = 0L,
        live = live,
        runningSteps = emptyList(),
        endedSteps = 0,
        phaseAt = NOW - 49 * 60,
        steering = CONVO,
    )

    private fun detailOf(epic: EpicRow) = EpicDetail(epic, emptyList(), emptyList(), emptyList())

    private fun epicNode(id: String) = EpicNode(epic(id), detailOf(epic(id)), null)

    private fun contract(id: String, epic: String = "", state: String = "proposed", position: Long = 1L) = DesignContractRow(
        id = id,
        title = "",
        repository = REPOSITORY,
        state = state,
        position = position,
        after = emptyList(),
        epic = epic,
        epicPhase = "",
    )

    private fun listed(id: String, state: String = "proposed", conversation: String = CONVO) = ContractRow(
        id = id,
        repository = REPOSITORY,
        title = "",
        care = "",
        state = state,
        version = 1L,
        openDecisions = 0L,
        conversation = conversation,
        created = 0L,
        changed = NOW - 6 * 60,
    )

    private fun design(
        id: String,
        conversation: String,
        created: Long,
        ofOne: Boolean = false,
        contracts: List<DesignContractRow> = emptyList(),
        title: String = "A design's title",
    ) = DesignRow(
        id = id,
        title = title,
        conversation = conversation,
        created = created,
        ofOne = ofOne,
        state = "working",
        contracts = contracts,
    )

    // The conversation's designs in an order that is not the links' order: a real design of one contract made last, the
    // tide design, a design of another conversation, the stand-in a contract with no design is given, and a blank design.
    private val lamp = design(LAMP_DESIGN, CONVO, created = 30L, ofOne = true, contracts = listOf(contract(LAMP_CONTRACT)))
    private val tide = design(TIDE_DESIGN, CONVO, created = 10L, contracts = listOf(contract("lighthouse/tide-alerts-1", epic = TIDE_EPIC)))
    private val otherDesign = design("lighthouse/elsewhere", OTHER_CONVO, created = 1L)
    private val standIn = design(STAND_IN, CONVO, created = 5L, ofOne = true, contracts = listOf(contract(STAND_IN, state = "accepted")))
    private val blank = design(BLANK_DESIGN, CONVO, created = 20L, title = " ")
    private val allDesigns = listOf(lamp, tide, otherDesign, standIn, blank)

    // The tide epic is carried by the tide design's contract, so it is no link of its own; the stand-in's epic, the loose
    // epic and the ended one are.
    private val held = HeadEpics(
        steered = listOf(epic(TIDE_EPIC), epic(STAND_IN), epic(LOOSE_EPIC), epic(ENDED_EPIC, live = false)),
        details = listOf(TIDE_EPIC, STAND_IN, LOOSE_EPIC).associateWith { detailOf(epic(it)) },
    )
    private val contracts = listOf(listed(LAMP_CONTRACT), listed(LOOSE_CONTRACT), listed("lighthouse/theirs", conversation = OTHER_CONVO))

    private val planned = epicMarkOf(emptyList(), "")
    private val tideLink = WorkLink("design:$TIDE_DESIGN", WorkKind.DESIGN, TIDE_DESIGN, "tide-alerts", WorkFace.Design(listOf(DotTone.ATTENTION)))
    private val blankLink = WorkLink("design:$BLANK_DESIGN", WorkKind.DESIGN, BLANK_DESIGN, "blank", WorkFace.Design(emptyList()))
    private val lampLink = WorkLink("design:$LAMP_DESIGN", WorkKind.DESIGN, LAMP_DESIGN, "lamp", WorkFace.Design(listOf(DotTone.ATTENTION)))
    private val standInLink = WorkLink("epic:$STAND_IN", WorkKind.EPIC, STAND_IN, "stand-alone", WorkFace.Epic(planned))
    private val looseLink = WorkLink("epic:$LOOSE_EPIC", WorkKind.EPIC, LOOSE_EPIC, "loose-export", WorkFace.Epic(planned))
    private val endedLink = WorkLink(
        "epic:$ENDED_EPIC",
        WorkKind.EPIC,
        ENDED_EPIC,
        "ended-export",
        WorkFace.Epic(epicMarkOf(emptyList(), "ended_short")),
    )
    private val looseContractLink = WorkLink(
        "contract:$LOOSE_CONTRACT",
        WorkKind.CONTRACT,
        LOOSE_CONTRACT,
        "loose-contract",
        WorkFace.Contract(ContractTone.ATTENTION),
    )

    // Round 8 (H12, G3): a real design with one contract is a design link and only the stand-in gives way to its contract's
    // epic; designs go by when they were made; an ended epic it steered and a proposed contract it wrote that no design
    // holds are linked too. (H10, G1): a design is named by its short name, not its title.
    @Test
    fun theLinksAreTheDesignsByCreatedThenTheEpicsThenTheContractsNoDesignHolds() {
        assertEquals(
            listOf(tideLink, blankLink, lampLink, standInLink, looseLink, endedLink, looseContractLink),
            workLinksOf(CONVO, allDesigns, held, contracts),
        )
    }

    @Test
    fun aRealDesignWithOneContractIsADesignLinkNotItsContracts() {
        val real = design("lighthouse/design-lamp", CONVO, created = 1L, ofOne = true, contracts = listOf(contract(LAMP_CONTRACT)))

        assertEquals(
            listOf(WorkLink("design:lighthouse/design-lamp", WorkKind.DESIGN, "lighthouse/design-lamp", "design-lamp", WorkFace.Design(listOf(DotTone.ATTENTION)))),
            workLinksOf(CONVO, listOf(real), HeadEpics(emptyList(), emptyMap()), emptyList()),
        )
    }

    @Test
    fun anEmptyConversationIdNamesNoLinks() {
        val withBlankConversation = allDesigns + design("lighthouse/orphan", conversation = "", created = 0L)

        assertEquals(emptyList<WorkLink>(), workLinksOf("", withBlankConversation, held, contracts))
    }

    @Test
    fun aContractsDocIsTonedByItsState() {
        assertEquals(ContractTone.ATTENTION, contractFaceTone(listed(LOOSE_CONTRACT, state = "proposed")))
        assertEquals(ContractTone.OK, contractFaceTone(listed(LOOSE_CONTRACT, state = "accepted")))
        assertEquals(ContractTone.ASIDE, contractFaceTone(listed(LOOSE_CONTRACT, state = "set_aside")))
    }

    private fun setRow(work: List<WorkLink>, lit: String? = null) {
        composeRule.setContent {
            MaterialTheme {
                HeadTitleRow(
                    dir = "lighthouse",
                    title = "Tide table cache warm-up",
                    context = null,
                    note = "",
                    onBack = {},
                    onMore = {},
                    moreOpen = false,
                    onDismissMore = {},
                    items = emptyList(),
                    work = work,
                    workLit = lit,
                    onOpenWork = { opened.add(it) },
                    onAllWork = { allCalls++ },
                )
            }
        }
    }

    @Test
    fun noLinkDrawsNoWorkLinksNodeAndTheRowStillDrawsItsProject() {
        setRow(emptyList())

        composeRule.onNodeWithTag("head-dir").assertTextEquals("lighthouse")
        composeRule.onAllNodesWithTag("work-links").assertCountEquals(0)
    }

    @Test
    fun oneLinkDrawsInsideTheTitleRowAsItsFaceAndItsNameInBold() {
        setRow(listOf(tideLink))

        composeRule.onNodeWithTag("work-link:${tideLink.key}").assertTextEquals("tide-alerts")
        composeRule.onNode(
            hasTestTag("work-link:${tideLink.key}") and hasAnyAncestor(hasTestTag("head-title")),
            useUnmergedTree = true,
        ).assertExists()
        composeRule.onAllNodesWithTag("work-link-all").assertCountEquals(0)
        val name = composeRule.onNode(hasText("tide-alerts") and hasAnyAncestor(hasTestTag("work-link:${tideLink.key}")), useUnmergedTree = true)
        assertEquals(OrreryTokens.Font.Weight.bold, layoutOf(name.fetchSemanticsNode().config).layoutInput.style.fontWeight)
    }

    // Round 8 (H9, G2): a design's link leads with its dots, one per contract in its tone, and its icon while it has none.
    @Test
    fun aDesignsLinkIsFacedByItsDots() {
        setRow(listOf(tideLink))

        val face = composeRule.onNode(hasTestTag("design-face") and hasAnyAncestor(hasTestTag("work-link:${tideLink.key}")), useUnmergedTree = true)
        assertEquals(listOf(DotTone.ATTENTION), face.fetchSemanticsNode().config[DesignDotsKey])
    }

    // Round 8 (H11, G2): an epic's link leads with its rim, where it led with a contract's doc.
    @Test
    fun anEpicsLinkIsFacedByItsRim() {
        setRow(listOf(looseLink))

        composeRule.onNode(hasTestTag("epicmark:$LOOSE_EPIC") and hasAnyAncestor(hasTestTag("work-link:${looseLink.key}")), useUnmergedTree = true)
            .assertExists()
    }

    // Round 8 (H11, G2): a contract's link leads with its doc in its state's tone, where its doc was always attention.
    @Test
    fun aContractsLinkIsFacedByItsTonedDoc() {
        setRow(listOf(looseContractLink))
        val doc = composeRule.onNodeWithTag("doc:${looseContractLink.key}", useUnmergedTree = true)
        assertEquals(ContractTone.ATTENTION, doc.fetchSemanticsNode().config[ContractToneKey])
    }

    @Test
    fun threeLinksDrawTheFirstAndPlus2InRegularWeight() {
        setRow(listOf(tideLink, lampLink, looseLink))

        composeRule.onNodeWithTag("work-link:${tideLink.key}").assertTextEquals("tide-alerts")
        composeRule.onAllNodesWithTag("work-link:${lampLink.key}").assertCountEquals(0)
        composeRule.onAllNodesWithTag("work-link:${looseLink.key}").assertCountEquals(0)
        composeRule.onNodeWithTag("work-link-all").assertTextEquals("+2")
        val more = layoutOf(composeRule.onNodeWithTag("work-link-all").fetchSemanticsNode().config).layoutInput.style
        assertEquals(OrreryTokens.Font.Weight.regular, more.fontWeight)
        assertEquals(OrreryTokens.Ink.two, more.color)
    }

    @Test
    fun tappingTheFirstLinkCallsOnOpenWorkAndTheMoreCallsOnAllWork() {
        setRow(listOf(tideLink, lampLink, looseLink))

        composeRule.onNodeWithTag("work-link:${tideLink.key}").performClick()
        composeRule.onNodeWithTag("work-link-all").performClick()

        assertEquals(listOf(tideLink), opened)
        assertEquals(1, allCalls)
    }

    @Test
    fun theLitLinkIsSelectedAndTheOthersAreNot() {
        setRow(listOf(tideLink, lampLink, looseLink), lit = tideLink.key)

        composeRule.onNodeWithTag("work-link:${tideLink.key}").assertIsSelected()
        composeRule.onNodeWithTag("work-link-all").assertIsNotSelected()
    }

    @Test
    fun thePlusNLinkIsSelectedWhenTheListOfAllIsLit() {
        setRow(listOf(tideLink, lampLink, looseLink), lit = "all")

        composeRule.onNodeWithTag("work-link-all").assertIsSelected()
        composeRule.onNodeWithTag("work-link:${tideLink.key}").assertIsNotSelected()
    }

    // Round 8 (H12, audit 3 H3): the list's blocks are the designs bar the stand-in, by when they were made, and what has
    // no design is the epics it steers and the proposed contracts it wrote, the stand-in's included.
    @Test
    fun theBlocksLeaveOutTheStandInAndTheLooseHoldEpicsThenContractsWithNoDesign() {
        val blocks = designBlocksOf(CONVO, allDesigns, held, contracts)
        assertEquals(listOf(TIDE_DESIGN, BLANK_DESIGN, LAMP_DESIGN), blocks.map { it.design.id })
        assertEquals(listOf("epic:$TIDE_EPIC"), blocks.first().kids.map { it.key })
        assertEquals(listOf("contract:$LAMP_CONTRACT"), blocks.last().kids.map { it.key })

        val loose = looseEpicsOf(CONVO, allDesigns, held, contracts)
        assertEquals(listOf("epic:$STAND_IN", "epic:$LOOSE_EPIC", "epic:$ENDED_EPIC", "contract:$LOOSE_CONTRACT"), loose.map { it.key })
    }

    // Round 8 (audit 3 H2, designslist.tsx designLineOf): a design's head says its contracts and where they stand, and what
    // it asks apart, in attention; a design with no contracts whose record is unread says its server state.
    @Test
    fun aDesignsLineCountsItsContractsAndSaysWhatItAsksApart() {
        val proposed = designLineOf(tide, record = null, now = NOW)
        assertEquals(DesignLine("1 contract", "1 contract proposed", WordTone.ATTENTION), proposed)

        val unread = designLineOf(blank, record = null, now = NOW)
        assertEquals(DesignLine("working", "", null), unread)

        val building = design(
            TIDE_DESIGN, CONVO, created = 10L,
            contracts = listOf(
                contract("lighthouse/a", state = "accepted").copy(epicPhase = "built"),
                contract("lighthouse/b", state = "accepted", position = 2L).copy(epicPhase = "released"),
            ),
        )
        assertEquals(DesignLine("2 contracts · 1 of 2 released · a is building", "", WordTone.LIVE), designLineOf(building, null, NOW))
    }

    private fun setSheet(blocks: List<DesignBlock>, loose: List<Hung>) {
        composeRule.setContent {
            MaterialTheme {
                WorkSheetBody(
                    designs = blocks,
                    loose = loose,
                    now = NOW,
                    recordOf = { null },
                    onOpenDesign = { openedDesigns.add(it.design.id) },
                    onOpen = { openedKeys.add(it) },
                )
            }
        }
    }

    // Round 8 (D18's list form, audit 1 S9, audit 3 H2): the list's own head, the tab of the face and short name with the
    // word design beside it, then its line; not the inbox's block.
    @Test
    fun theListDrawsEachDesignsOwnHeadWithItsFaceShortNameAndTheWordDesign() {
        setSheet(blocks = listOf(DesignBlock(tide, kids = listOf(epicNode(TIDE_EPIC)))), loose = emptyList())

        composeRule.onNode(hasText("tide-alerts") and hasAnyAncestor(hasTestTag("list-design-tab:$TIDE_DESIGN")), useUnmergedTree = true)
            .assertExists()
        composeRule.onNode(hasText("DESIGN") and hasAnyAncestor(hasTestTag("list-design-head:$TIDE_DESIGN")), useUnmergedTree = true)
            .assertExists()
        composeRule.onNodeWithTag("list-design-words", useUnmergedTree = true).assertTextEquals("1 contract")
        composeRule.onNode(hasText("1 contract proposed") and hasAnyAncestor(hasTestTag("list-design-asks")), useUnmergedTree = true)
            .assertExists()
        val face = composeRule.onNode(hasTestTag("design-face") and hasAnyAncestor(hasTestTag("list-design-tab:$TIDE_DESIGN")), useUnmergedTree = true)
        assertEquals(listOf(DotTone.ATTENTION), face.fetchSemanticsNode().config[DesignDotsKey])
        composeRule.onAllNodesWithTag("design-tab:$TIDE_DESIGN", useUnmergedTree = true).assertCountEquals(0)
    }

    // Round 8 (audit 1 S9, audit 3 H1): every row of the list opens what it names, the design's head included.
    @Test
    fun aPressOnADesignsHeadOpensTheDesignAndOnAKidOpensTheKid() {
        setSheet(blocks = listOf(DesignBlock(tide, kids = listOf(epicNode(TIDE_EPIC)))), loose = emptyList())

        composeRule.onNodeWithTag("list-design-head:$TIDE_DESIGN").performClick()
        composeRule.onNodeWithTag("list-thing:epic:$TIDE_EPIC").performClick()

        assertEquals(listOf(TIDE_DESIGN), openedDesigns)
        assertEquals(listOf("epic:$TIDE_EPIC"), openedKeys)
    }

    @Test
    fun aLooseEpicIsUnderTheLabelForAnEpicWithNoDesign() {
        setSheet(blocks = emptyList(), loose = listOf(epicNode(LOOSE_EPIC)))

        composeRule.onNodeWithTag("work-sheet-loose").assertTextEquals("A CHANGE WITH NO DESIGN")
        composeRule.onNodeWithTag("list-thing:epic:$LOOSE_EPIC", useUnmergedTree = true).assertExists()
    }

    @Test
    fun aLooseContractIsUnderTheLabelForAContractWithNoDesign() {
        setSheet(blocks = emptyList(), loose = listOf(ContractNode(listed(LOOSE_CONTRACT))))

        composeRule.onNodeWithTag("work-sheet-loose").assertTextEquals("A CONTRACT WITH NO DESIGN")
        composeRule.onNodeWithTag("list-thing:contract:$LOOSE_CONTRACT").performClick()
        assertEquals(listOf("contract:$LOOSE_CONTRACT"), openedKeys)
    }

    @Test
    fun epicsAndContractsWithNoDesignShareTheLabelWithNoDesign() {
        assertEquals("with no design", looseLabelOf(listOf(epicNode(LOOSE_EPIC), ContractNode(listed(LOOSE_CONTRACT)))))
        assertEquals("Changes with no design", looseLabelOf(listOf(epicNode(LOOSE_EPIC), epicNode(ENDED_EPIC))))
        assertEquals("contracts with no design", looseLabelOf(listOf(ContractNode(listed(LOOSE_CONTRACT)), ContractNode(listed(LAMP_CONTRACT)))))
    }

    // The laid-out text of a node, read through the semantics tree.
    private fun layoutOf(config: androidx.compose.ui.semantics.SemanticsConfiguration): TextLayoutResult {
        val layouts = mutableListOf<TextLayoutResult>()
        checkNotNull(config.getOrNull(SemanticsActions.GetTextLayoutResult)?.action).invoke(layouts)
        return layouts.single()
    }
}
