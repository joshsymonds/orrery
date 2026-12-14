package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.Contract
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractLeft
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignContract
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignQuestion
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStage
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStep
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * The inbox reads each design's record from Designs.Get and each proposed contract's left from Contracts.Get (round 8,
 * A1, D7), and a press on a thing whose conversation it draws opens that conversation with the thing as its sheet (F1).
 * One invented headless conversation at rest in one directory works one design, which holds one proposed contract; the
 * design's record runs a research step and asks one question about the contract. Read through the semantics tree alone.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class InboxDroidDesignRecordsTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val DIR = "/home/user/alpha"
        const val HOST = "example-host"
        const val SESSION = "synthetic-session"
        const val DESIGN_ID = "synthetic-owner/tide-alerts"
        const val CONTRACT_ID = "synthetic-owner/tide-push"
        const val STEP_ID = "synthetic-step"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val CONTRACTS_LIST = "/orrery.v1.Contracts/List"
        const val CONTRACTS_GET = "/orrery.v1.Contracts/Get"
        const val DESIGNS_LIST = "/orrery.v1.Designs/List"
        const val DESIGNS_GET = "/orrery.v1.Designs/Get"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private var openedSheet: Pair<Pane, SheetSubject>? = null

    private fun contract(): Contract = Contract.newBuilder()
        .setId(CONTRACT_ID)
        .setRepository(DIR)
        .setTitle("Push the tide")
        .setCare("serious")
        .setState("proposed")
        .setVersion(1L)
        .setConversation(SESSION)
        .setCreated(NOW - 600)
        .setChanged(NOW - 600)
        .build()

    private fun design(): Design = Design.newBuilder()
        .setId(DESIGN_ID)
        .setTitle("Alerts for the harbour's tides")
        .setConversation(SESSION)
        .setCreated(NOW - 900)
        .setState("working")
        .addContracts(DesignContract.newBuilder().setId(CONTRACT_ID).setState("proposed").setPosition(1L))
        .build()

    private fun serve(server: FakeOrreryServer) {
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
        server.respond(
            LIST_HEADLESS,
            ListHeadlessResponse.newBuilder().addSessions(
                HeadlessSession.newBuilder()
                    .setId(SESSION)
                    .setDir(DIR)
                    .setLabel("Tides")
                    .setState("idle")
                    .setChanged(NOW - 60)
                    .setSeen(NOW - 60)
                    .setNewestReply(NOW - 60),
            ).build(),
        )
        server.respond(EPICS_LIST, EpicsListResponse.getDefaultInstance())
        server.respond(CONTRACTS_LIST, ContractsListResponse.newBuilder().addContracts(contract()).build())
        server.respond(
            CONTRACTS_GET,
            ContractsGetResponse.newBuilder()
                .setContract(contract())
                .addLeft(ContractLeft.newBuilder().setKind("question").setRef("Q1"))
                .addLeft(ContractLeft.newBuilder().setKind("addition").setRef("A1"))
                .build(),
        )
        server.respond(DESIGNS_LIST, DesignsListResponse.newBuilder().addDesigns(design()).build())
        server.respond(
            DESIGNS_GET,
            DesignsGetResponse.newBuilder()
                .setDesign(design())
                .setStage(
                    DesignStage.newBuilder()
                        .addSteps(
                            DesignStep.newBuilder()
                                .setStep(STEP_ID)
                                .setKind("research")
                                .setSubject("How often do the tides change?")
                                .setStatus("running")
                                .setCreated(NOW - 30),
                        )
                        .addQuestions(DesignQuestion.newBuilder().setId(1L).setContract(CONTRACT_ID).setText("Which harbour?")),
                )
                .build(),
        )
    }

    private fun setScreen(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        // Exercise the full project rows separately from the conversation-only inbox.
        val data = kotlinx.coroutines.runBlocking { checkNotNull(readTree(client, null)) }
        val projects = with(data) {
            inboxTree(panes, archived, epics, details, contracts, host, TreeView.INBOX, designs, hosts, records, lefts, NOW)
        }
        val opener = TreeOpener({}, { pane, subject -> openedSheet = pane to subject }, {}, {}, {})
        composeRule.setContent {
            ConvoRowItem(
                convo = projects.single().convos.single(),
                now = NOW,
                foldOpen = false,
                onFold = {},
                onOpen = { key -> treeOpeningOf(key, projects, epicOfStepOf(data))?.let(opener::open) },
                onLongPress = {},
            )
        }
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun awaitNode(matcher: SemanticsMatcher) {
        composeRule.awaitUntil { countNodes(matcher) > 0 }
    }

    @Test
    fun theTreeDrawsTheRecordsRunningStepAndWhatTheDesignAsks() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitNode(hasTestTag("running:$STEP_ID"))

            assertEquals(
                1,
                countNodes(hasTestTag("running:$STEP_ID") and hasAnyAncestor(hasTestTag("design-well:$DESIGN_ID"))),
            )
            assertEquals(1, countNodes(hasText("scout") and hasAnyAncestor(hasTestTag("running:$STEP_ID"))))
            assertEquals(
                1,
                countNodes(
                    hasText("1 question open · its contract has something for you") and
                        hasAnyAncestor(hasTestTag("design-asks:$DESIGN_ID")),
                ),
            )
        }
    }

    @Test
    fun theConversationAtRestWaitsWhileItsDesignHasAQuestionOpen() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitNode(hasTestTag("running:$STEP_ID"))

            assertEquals(
                1,
                countNodes(hasTestTag("convo:session:$SESSION") and hasAnyDescendantGlyph("waiting on you")),
            )
        }
    }

    @Test
    fun aContractsBlockerNamesItsDesignsQuestionAndWhatContractsGetLeaves() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitNode(hasText("? 1 question · 1 added row"))

            assertEquals(
                1,
                countNodes(hasText("? 1 question · 1 added row") and hasAnyAncestor(hasTestTag("hung:contract:$CONTRACT_ID"))),
            )
        }
    }

    @Test
    fun aPressOnTheDesignsHeadOpensItsConversationWithTheDesignAsItsSheet() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitNode(hasTestTag("design-head:$DESIGN_ID"))

            composeRule.onNodeWithTag("design-head:$DESIGN_ID").performClick()

            assertEquals(SESSION, openedSheet?.first?.id)
            assertEquals("design:$DESIGN_ID", openedSheet?.second?.key)
        }
    }

    @Test
    fun aPressOnTheContractOpensItsConversationWithTheContractAsItsSheet() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitNode(hasTestTag("hung:contract:$CONTRACT_ID"))

            composeRule.onNodeWithTag("hung:contract:$CONTRACT_ID", useUnmergedTree = true).performClick()

            assertEquals(SESSION, openedSheet?.first?.id)
            assertEquals("contract:$CONTRACT_ID", openedSheet?.second?.key)
        }
    }

    @Test
    fun aPressOnTheDesignsRunningStepOpensItsConversationWithTheStepAsItsSheet() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitNode(hasTestTag("running:$STEP_ID"))

            composeRule.onNodeWithTag("running:$STEP_ID", useUnmergedTree = true).performClick()

            assertEquals(SESSION, openedSheet?.first?.id)
            assertEquals(SheetSubject.Running(STEP_ID, DESIGN_ID), openedSheet?.second)
        }
    }

    @Test
    fun aDesignsRecordIsReadAgainOnceItsConversationsRowChanges() {
        val row = DesignRow(DESIGN_ID, "", SESSION, 0L, false, "working", emptyList())
        val pane = Pane(
            id = SESSION,
            host = HOST,
            session = "",
            window = 0,
            pane = 0,
            cwd = DIR,
            command = "",
            state = "idle",
            summary = "",
            label = "",
            changed = NOW - 60,
            seen = 0L,
            question = "",
            questionHash = "",
            headless = true,
        )

        val before = designReadKey(row, listOf(pane))

        assertEquals(before, designReadKey(row, listOf(pane)))
        assertNotEquals(before, designReadKey(row, listOf(pane.copy(changed = NOW))))
        assertNotEquals(before, designReadKey(row.copy(state = "released"), listOf(pane)))
    }

    // A node with a descendant glyph whose words are [words].
    private fun hasAnyDescendantGlyph(words: String): SemanticsMatcher = hasAnyDescendant(hasContentDescription(words))
}
