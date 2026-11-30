package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.api.Pane
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class InboxTreeDesignsTest {
    private val serving = "laptop"

    private fun Pane.setClaudeSession(session: String): Pane = copy(claudeSession = session)

    private fun tmux(
        paneId: String,
        orreryId: String,
        cwd: String,
        state: String = "working",
        ended: Boolean = false,
    ) = Pane(
        id = paneId,
        host = serving,
        session = "work",
        window = 0,
        pane = 0,
        cwd = cwd,
        command = "",
        state = state,
        summary = "",
        label = "",
        changed = 100L,
        seen = 0L,
        question = "",
        questionHash = "",
        orreryId = orreryId,
        ended = ended,
    ).setClaudeSession("synthetic-claude")

    private fun epic(id: String, steering: String = "", live: Boolean = true) = EpicRow(
        id = id,
        repository = "/home/user/repo",
        slug = id,
        outcome = "",
        changed = 100L,
        live = live,
        runningSteps = emptyList(),
        endedSteps = 0,
        steering = steering,
        path = "/home/user/repo",
    )

    private fun contract(id: String, conversation: String = "", repository: String = "/home/user/repo") = ContractRow(
        id = id,
        repository = repository,
        title = id,
        care = "",
        state = "proposed",
        version = 1L,
        openDecisions = 0L,
        conversation = conversation,
        created = 0L,
        changed = 100L,
    )

    /** A contract of a design: its [position], the epic it made, if any, that epic's phase, and its repository. */
    private fun kid(
        id: String,
        position: Long,
        epic: String = "",
        repository: String = "/home/user/repo",
        epicPhase: String = "",
    ) = DesignContractRow(
        id = id,
        title = id,
        repository = repository,
        // A contract has an epic only once it is accepted; until then it is proposed.
        state = if (epic.isEmpty()) "proposed" else "accepted",
        position = position,
        after = emptyList(),
        epic = epic,
        epicPhase = epicPhase,
    )

    /** A design's record holding [open] questions with no answer yet. */
    private fun asking(design: DesignRow, open: Int) = DesignRecordRow(
        design,
        stage = DesignStageRow(questions = (1..open).map { DesignQuestionRow(design = design.id, id = it.toLong(), text = "Q?") }),
    )

    private fun design(
        id: String,
        conversation: String,
        contracts: List<DesignContractRow>,
        title: String = id,
        ofOne: Boolean = false,
    ) = DesignRow(
        id = id,
        title = title,
        conversation = conversation,
        created = 0L,
        ofOne = ofOne,
        state = "",
        contracts = contracts,
    )

    private fun tree(
        panes: List<Pane> = emptyList(),
        archivedIds: Set<String> = emptySet(),
        epics: List<EpicRow> = emptyList(),
        contracts: List<ContractRow> = emptyList(),
        designs: List<DesignRow> = emptyList(),
        view: TreeView = TreeView.INBOX,
        records: Map<String, DesignRecordRow> = emptyMap(),
    ): List<Project> =
        inboxTree(panes, archivedIds, epics, emptyMap(), contracts, serving, view, designs, records = records)

    private fun Project.convo(key: String): Convo = convos.single { it.key == key }

    @Test
    fun aDesignsKidsSitInOneBlockOnItsConversationInPositionOrderAndNotLoose() {
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo"), tmux("%2", "o2", "/home/user/repo")),
            epics = listOf(epic("e1", steering = "o2")),
            contracts = listOf(contract("c2", conversation = "o1"), contract("c3", conversation = "o1")),
            designs = listOf(design("d1", "o1", listOf(kid("c3", 3), kid("c1", 1, epic = "e1"), kid("c2", 2)))),
        ).single()
        assertEquals(emptyList<Hung>(), project.convo("pane:laptop:%1").hung)
        assertEquals(emptyList<Hung>(), project.convo("pane:laptop:%2").hung)
        val block = project.convo("pane:laptop:%1").designs.single()
        assertEquals("d1", block.design.id)
        assertEquals(listOf("epic:e1", "contract:c2", "contract:c3"), block.kids.map { it.key })
    }

    @Test
    fun anEpicThatNoDesignNamesStillHangsLooseUnderItsConversation() {
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo"), tmux("%2", "o2", "/home/user/repo")),
            epics = listOf(epic("e9", steering = "o1")),
            contracts = listOf(contract("c7", conversation = "o2")),
            designs = listOf(design("d1", "o2", listOf(kid("c7", 1)))),
        ).single()
        assertEquals(listOf("epic:e9"), project.convo("pane:laptop:%1").hung.map { it.key })
        assertEquals(emptyList<DesignBlock>(), project.convo("pane:laptop:%1").designs)
        assertEquals(listOf("contract:c7"), project.convo("pane:laptop:%2").designs.single().kids.map { it.key })
    }

    // Re-specified for round 8 (A3): only the stand-in the server makes for a contract proposed with no design, a design of
    // one whose id is its one contract's own, hangs as that contract's row. The old reading dropped every design of one.
    @Test
    fun theStandInOfAContractProposedWithNoDesignHangsAsItsContractRowAndIsNoBlock() {
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo")),
            contracts = listOf(contract("c1", conversation = "o1")),
            designs = listOf(design("c1", "o1", listOf(kid("c1", 1)), ofOne = true)),
        ).single()
        assertEquals(listOf("contract:c1"), project.convo("pane:laptop:%1").hung.map { it.key })
        assertEquals(emptyList<DesignBlock>(), project.convo("pane:laptop:%1").designs)
    }

    @Test
    fun aRealDesignWithOneContractIsABlockLikeAnyOther() {
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo")),
            contracts = listOf(contract("c1", conversation = "o1")),
            designs = listOf(design("d1", "o1", listOf(kid("c1", 1)), ofOne = true)),
        ).single()
        assertEquals(emptyList<Hung>(), project.convo("pane:laptop:%1").hung)
        assertEquals(listOf("contract:c1"), project.convo("pane:laptop:%1").designs.single().kids.map { it.key })
    }

    @Test
    fun aReleasedEpicIsQuietAtItsDesignsFootInPositionOrder() {
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo")),
            epics = listOf(epic("e1", steering = "o1"), epic("e2", steering = "o1"), epic("e3", steering = "o1")),
            designs = listOf(
                design(
                    "d1",
                    "o1",
                    listOf(
                        kid("c1", 1, epic = "e1", epicPhase = "released"),
                        kid("c2", 2, epic = "e2", epicPhase = "building"),
                        kid("c3", 3, epic = "e3", epicPhase = "done"),
                    ),
                ),
            ),
        ).single()
        assertEquals(listOf("epic:e2", "epic:e1", "epic:e3"), project.convo("pane:laptop:%1").designs.single().kids.map { it.key })
    }

    @Test
    fun aDesignWhoseRecordAsksIsKeptWithNothingUnderItInItsConversationsProject() {
        val waiting = design("d1", "o1", emptyList())
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo")),
            archivedIds = setOf("o1"),
            designs = listOf(waiting),
            records = mapOf("d1" to asking(waiting, 1)),
        ).single()
        assertEquals("laptop|/home/user/repo", project.key)
        val row = project.convos.single()
        assertEquals("design:d1", row.key)
        assertNull(row.pane)
        assertEquals(1, countsOf(listOf(project)).waiting)
    }

    @Test
    fun aDesignThatAsksWithNoConversationListedIsInNoDirectory() {
        val waiting = design("d1", "ghost", emptyList())
        val project = tree(designs = listOf(waiting), records = mapOf("d1" to asking(waiting, 2))).single()
        assertEquals("No directory", project.name)
        assertEquals("design:d1", project.convos.single().key)
    }

    @Test
    fun aDesignThatAsksNothingWithNothingDrawnIsLeftOut() {
        val quiet = design("d1", "ghost", emptyList())
        assertEquals(emptyList<Project>(), tree(designs = listOf(quiet), records = mapOf("d1" to asking(quiet, 0))))
    }

    @Test
    fun aRowAtRestTurnsToWaitingWhileItsDesignHasQuestionsOpenAndCountsOnce() {
        val designRow = design("d1", "o1", listOf(kid("c1", 1)))
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo").copy(state = "idle")),
            contracts = listOf(contract("c1", conversation = "o1")),
            designs = listOf(designRow),
            records = mapOf("d1" to asking(designRow, 2)),
        ).single()
        val convo = project.convo("pane:laptop:%1")
        assertTrue(asksThroughDesign(convo))
        assertTrue(rowWaits(convo))
        // The row counts once, and the proposed contract its waiting conversation covers does not count again.
        assertEquals(1, countsOf(listOf(project)).waiting)
    }

    @Test
    fun aWorkingRowDoesNotTurnToWaitingThroughItsDesign() {
        val designRow = design("d1", "o1", listOf(kid("c1", 1)))
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo").copy(state = "working")),
            contracts = listOf(contract("c1", conversation = "o1")),
            designs = listOf(designRow),
            records = mapOf("d1" to asking(designRow, 1)),
        ).single()
        assertFalse(asksThroughDesign(project.convo("pane:laptop:%1")))
    }

    @Test
    fun waitingKeepsADesignWhoseOnlyAskIsItsQuestionsAndItsConversation() {
        val designRow = design("d1", "o1", listOf(kid("c1", 1, epic = "e1")))
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo").copy(state = "idle")),
            epics = listOf(epic("e1", steering = "o1")),
            designs = listOf(designRow),
            records = mapOf("d1" to asking(designRow, 1)),
        ).single()

        val narrowed = narrow(listOf(project), Narrow.WAITING).single().convos.single()

        assertEquals("pane:laptop:%1", narrowed.key)
        assertEquals(listOf("d1"), narrowed.designs.map { it.design.id })
        assertEquals(emptyList<Hung>(), narrowed.designs.single().kids)
    }

    @Test
    fun aDesignOfAnUnlistedConversationIsItsOwnRowInItsFirstKidsProject() {
        val project = tree(
            contracts = listOf(contract("c1", conversation = "ghost", repository = "/home/user/other")),
            designs = listOf(design("d1", "ghost", listOf(kid("c1", 1, repository = "/home/user/other")))),
        ).single()
        assertEquals("laptop|/home/user/other", project.key)
        val row = project.convos.single()
        assertEquals("design:d1", row.key)
        assertNull(row.pane)
        assertEquals(listOf("d1"), row.designs.map { it.design.id })
        assertEquals(listOf("contract:c1"), row.designs.single().kids.map { it.key })
        assertEquals(emptyList<Hung>(), row.hung)
    }

    @Test
    fun theArchivedViewDrawsADesignOnItsArchivedConversationsRowWithItsKidsInside() {
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo"), tmux("%2", "o2", "/home/user/repo")),
            archivedIds = setOf("o1"),
            epics = listOf(epic("e1", steering = "o1"), epic("e2", steering = "o2")),
            contracts = listOf(contract("c2", conversation = "o1"), contract("c3", conversation = "o2")),
            designs = listOf(
                design("d1", "o1", listOf(kid("c1", 1, epic = "e1"), kid("c2", 2, epic = "e2"))),
                design("d2", "o2", listOf(kid("c3", 1))),
            ),
            view = TreeView.ARCHIVED,
        ).single()
        assertEquals(listOf("pane:laptop:%1"), project.convos.map { it.key })
        assertEquals(emptyList<Hung>(), project.convo("pane:laptop:%1").hung)
        assertEquals(listOf("epic:e1", "contract:c2"), project.convo("pane:laptop:%1").designs.single().kids.map { it.key })
    }

    @Test
    fun aDesignOfAnArchivedConversationIsItsOwnRowInTheInbox() {
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo"), tmux("%2", "o2", "/home/user/repo")),
            archivedIds = setOf("o1"),
            epics = listOf(epic("e1", steering = "o1"), epic("e2", steering = "o2")),
            designs = listOf(design("d1", "o1", listOf(kid("c1", 1, epic = "e1"), kid("c2", 2, epic = "e2")))),
        ).single()
        val row = project.convo("design:d1")
        assertNull(row.pane)
        assertEquals(listOf("d1"), row.designs.map { it.design.id })
        assertEquals(listOf("epic:e1", "epic:e2"), row.designs.single().kids.map { it.key })
        assertEquals(emptyList<Hung>(), project.convo("pane:laptop:%2").hung)
    }

    @Test
    fun theWaitingChipCountsADesignsProposedContract() {
        val projects = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo")),
            contracts = listOf(contract("c1", conversation = "o1")),
            designs = listOf(design("d1", "o1", listOf(kid("c1", 1)))),
        )
        assertEquals(1, countsOf(projects).waiting)
        val narrowed = narrow(projects, Narrow.WAITING).single().convos.single()
        assertEquals(listOf("contract:c1"), narrowed.designs.single().kids.map { it.key })
    }

    @Test
    fun searchMatchesADesignsTitle() {
        val projects = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo")),
            contracts = listOf(contract("c1", conversation = "o1")),
            designs = listOf(design("d1", "o1", listOf(kid("c1", 1)), title = "Lighthouse rewrite")),
        )
        val found = search(projects, "lighthouse").single().convos.single()
        assertEquals(listOf("d1"), found.designs.map { it.design.id })
        assertEquals(emptyList<Project>(), search(projects, "zebra"))
    }

    @Test
    fun aDesignOnAnEndedConversationSitsOnThatRowBehindTheEndedLine() {
        val project = tree(
            panes = listOf(tmux("%1", "o1", "/home/user/repo", ended = true)),
            epics = listOf(epic("e1", live = false)),
            designs = listOf(design("d1", "o1", listOf(kid("c1", 1, epic = "e1")))),
        ).single()
        assertEquals(emptyList<Convo>(), project.convos)
        val ended = project.ended.single()
        assertEquals("pane:laptop:%1", ended.key)
        assertEquals(listOf("d1"), ended.designs.map { it.design.id })
        assertEquals(listOf("epic:e1"), ended.designs.single().kids.map { it.key })
    }

    @Test
    fun anOwnRowDesignWithALiveKidIsNotBehindTheEndedLine() {
        val project = tree(
            epics = listOf(epic("e1")),
            designs = listOf(design("d1", "ghost", listOf(kid("c1", 1, epic = "e1")))),
        ).single()
        assertEquals(listOf("design:d1"), project.convos.map { it.key })
        assertEquals(listOf("epic:e1"), project.convos.single().designs.single().kids.map { it.key })
        assertEquals(emptyList<Convo>(), project.ended)
    }

    @Test
    fun anOwnRowDesignWhoseKidsAllEndedIsBehindTheEndedLine() {
        val project = tree(
            epics = listOf(epic("e1", live = false)),
            designs = listOf(design("d1", "ghost", listOf(kid("c1", 1, epic = "e1")))),
        ).single()
        assertEquals(emptyList<Convo>(), project.convos)
        assertEquals(listOf("design:d1"), project.ended.map { it.key })
        assertEquals(listOf("epic:e1"), project.ended.single().designs.single().kids.map { it.key })
    }
}
