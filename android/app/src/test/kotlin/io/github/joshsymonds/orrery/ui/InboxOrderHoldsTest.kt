package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.api.Pane
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The inbox holds still: a conversation keeps its row through its state, a stand-in keeps its place through what is under
 * it, and only starting, ending, archiving or unarchiving moves a row. Every time here is an invented unix second.
 */
class InboxOrderHoldsTest {
    private val serving = "laptop"
    private val repo = "/home/user/repo"
    private val alpha = "laptop|/home/user/alpha"
    private val alphaDir = "/home/user/alpha"
    private val beta = "laptop|/home/user/beta"
    private val betaDir = "/home/user/beta"

    private fun tmux(
        paneId: String,
        orreryId: String,
        cwd: String,
        started: Long = 0L,
        state: String = "idle",
        host: String = serving,
        changed: Long = 100L,
        newestReply: Long = 0L,
        seen: Long = 0L,
        ended: Boolean = false,
        endedAt: Long = 0L,
    ) = Pane(
        id = paneId,
        host = host,
        session = "work",
        window = 0,
        pane = 0,
        cwd = cwd,
        command = "",
        state = state,
        summary = "",
        label = "",
        changed = changed,
        seen = seen,
        question = "",
        questionHash = "",
        newestReply = newestReply,
        orreryId = orreryId,
        ended = ended,
        endedAt = endedAt,
        started = started,
        claudeSession = "synthetic-claude",
    )

    private fun headless(
        id: String,
        dir: String,
        started: Long = 0L,
        state: String = "idle",
        changed: Long = 100L,
        archived: Boolean = false,
        ended: Boolean = false,
        endedAt: Long = 0L,
    ) = Pane(
        id = id,
        host = "",
        session = "",
        window = 0,
        pane = 0,
        cwd = dir,
        command = "",
        state = state,
        summary = "",
        label = "",
        changed = changed,
        seen = 0L,
        question = "",
        questionHash = "",
        newestReply = 0L,
        headless = true,
        archived = archived,
        ended = ended,
        endedAt = endedAt,
        started = started,
    )

    private fun epic(
        id: String,
        steering: String = "",
        live: Boolean = true,
        archived: Boolean = false,
        changed: Long = 100L,
        created: Long = 0L,
        phaseAt: Long = 0L,
    ) = EpicRow(
        id = id,
        repository = repo,
        slug = id,
        outcome = "",
        changed = changed,
        live = live,
        runningSteps = emptyList(),
        endedSteps = 0,
        phaseAt = phaseAt,
        archived = archived,
        steering = steering,
        path = repo,
        created = created,
    )

    private fun contract(
        id: String,
        state: String = "proposed",
        changed: Long = 100L,
        created: Long = 0L,
    ) = ContractRow(
        id = id,
        repository = repo,
        title = id,
        care = "",
        state = state,
        version = 1L,
        openDecisions = 0L,
        conversation = "",
        created = created,
        changed = changed,
    )

    private fun design(id: String, created: Long, contracts: List<String>) = DesignRow(
        id = id,
        title = id,
        conversation = "",
        created = created,
        ofOne = false,
        state = "",
        contracts = contracts.mapIndexed { index, contractId ->
            DesignContractRow(
                id = contractId,
                title = contractId,
                repository = repo,
                state = "proposed",
                position = index + 1L,
                after = emptyList(),
                epic = "",
                epicPhase = "",
            )
        },
    )

    private fun tree(
        panes: List<Pane> = emptyList(),
        archivedIds: Set<String> = emptySet(),
        epics: List<EpicRow> = emptyList(),
        contracts: List<ContractRow> = emptyList(),
        designs: List<DesignRow> = emptyList(),
        view: TreeView = TreeView.INBOX,
    ): List<Project> = inboxTree(
        panes = panes,
        archivedIds = archivedIds,
        epics = epics,
        details = emptyMap(),
        contracts = contracts,
        host = serving,
        view = view,
        designs = designs,
    )

    private fun List<Project>.cardKeys(): List<String> = map { it.key }

    private fun List<Project>.named(key: String): Project = single { it.key == key }

    private fun Project.rowKeys(): List<String> = convos.map { it.key }

    private fun Project.endedKeys(): List<String> = ended.map { it.key }

    @Test
    fun conversationsSortNewestStartedFirstWithNoStartLastAndTiesByKey() {
        val project = tree(
            panes = listOf(
                tmux("%1", "o1", repo, started = 100L, changed = 900L),
                tmux("%2", "o2", repo, started = 300L, changed = 100L),
                tmux("%3", "o3", repo, started = 0L, changed = 999L),
                tmux("%4", "o4", repo, started = 200L, changed = 50L),
                tmux("%5", "o5", repo, started = 200L, changed = 40L),
            ),
        ).single()
        assertEquals(
            listOf("pane:laptop:%2", "pane:laptop:%4", "pane:laptop:%5", "pane:laptop:%1", "pane:laptop:%3"),
            project.rowKeys(),
        )
    }

    @Test
    fun aRowKeepsItsPlaceThroughWorkingWaitingAReplyAndTurningUnseen() {
        val before = tree(
            panes = listOf(
                tmux("%1", "o1", alphaDir, started = 100L),
                tmux("%4", "o4", alphaDir, started = 150L),
                tmux("%2", "o2", alphaDir, started = 200L),
                tmux("%3", "o3", betaDir, started = 300L),
            ),
        )
        val after = tree(
            panes = listOf(
                tmux("%1", "o1", alphaDir, started = 100L, state = "working", changed = 500L),
                tmux("%4", "o4", alphaDir, started = 150L, newestReply = 50L),
                tmux("%2", "o2", alphaDir, started = 200L, state = "waiting", changed = 600L),
                tmux("%3", "o3", betaDir, started = 300L, newestReply = 650L),
            ),
        )
        assertEquals(listOf(alpha, beta), before.cardKeys())
        assertEquals(listOf("pane:laptop:%2", "pane:laptop:%4", "pane:laptop:%1"), before.named(alpha).rowKeys())
        assertEquals(before.cardKeys(), after.cardKeys())
        assertEquals(before.named(alpha).rowKeys(), after.named(alpha).rowKeys())
        assertEquals(before.named(beta).rowKeys(), after.named(beta).rowKeys())
    }

    @Test
    fun aNewConversationEntersAtTheTop() {
        val before = tree(
            panes = listOf(
                tmux("%1", "o1", repo, started = 100L, changed = 900L),
                tmux("%2", "o2", repo, started = 200L, changed = 800L),
            ),
        ).single()
        val after = tree(
            panes = listOf(
                tmux("%1", "o1", repo, started = 100L, changed = 900L),
                tmux("%2", "o2", repo, started = 200L, changed = 800L),
                tmux("%3", "o3", repo, started = 300L, changed = 50L),
            ),
        ).single()
        assertEquals(listOf("pane:laptop:%2", "pane:laptop:%1"), before.rowKeys())
        assertEquals(listOf("pane:laptop:%3", "pane:laptop:%2", "pane:laptop:%1"), after.rowKeys())
    }

    @Test
    fun cardsSortByNameLowercasedThenPathAndHostWithNoDirectoryLast() {
        val projects = tree(
            panes = listOf(
                tmux("%1", "o1", "/home/user/Beta", changed = 10L),
                tmux("%2", "o2", "/home/user/alpha"),
                tmux("%3", "o3", "/srv/app"),
                tmux("%4", "o4", "/home/user/zeta"),
                tmux("%5", "o5", "", started = 9999L, changed = 9999L),
                tmux("%6", "o6", "/home/user/app", host = "box"),
                tmux("%7", "o7", "/home/user/app"),
            ),
        )
        assertEquals(
            listOf(
                "laptop|/home/user/alpha",
                "laptop|/srv/app",
                "box|/home/user/app",
                "laptop|/home/user/app",
                "laptop|/home/user/Beta",
                "laptop|/home/user/zeta",
                "laptop|nodir",
            ),
            projects.cardKeys(),
        )
    }

    @Test
    fun standInsSortByFirstMadeTimeAfterTheConversationsAndHoldWhenAThingUnderThemChanges() {
        val before = tree(
            panes = listOf(tmux("%1", "o1", repo, started = 100L, changed = 10L)),
            epics = listOf(
                epic("e_new", created = 500L, changed = 900L),
                epic("e_old", created = 200L, changed = 100L),
            ),
            contracts = listOf(contract("c_mid", created = 300L, changed = 50L)),
        ).single()
        val after = tree(
            panes = listOf(tmux("%1", "o1", repo, started = 100L, changed = 10L)),
            epics = listOf(
                epic("e_new", created = 500L, changed = 5L),
                epic("e_old", created = 200L, changed = 800L),
            ),
            contracts = listOf(contract("c_mid", state = "accepted", created = 300L, changed = 700L)),
        ).single()
        val expected = listOf("pane:laptop:%1", "epic:e_old", "contract:c_mid", "epic:e_new")
        assertEquals(expected, before.rowKeys())
        assertEquals(expected, after.rowKeys())
    }

    @Test
    fun aDesignWithNoDrawnConversationStandsInDatedByItsOwnCreation() {
        val project = tree(
            panes = listOf(tmux("%1", "o1", repo, started = 100L)),
            epics = listOf(epic("e_a", created = 200L)),
            contracts = listOf(contract("c_mid", created = 300L)),
            designs = listOf(design("d1", created = 150L, contracts = listOf("c_mid"))),
        ).single()
        assertEquals(listOf("pane:laptop:%1", "design:d1", "epic:e_a"), project.rowKeys())
    }

    @Test
    fun theEndedLineSortsNewestEndedFirstAndHoldsStillOnAStateChange() {
        val before = tree(
            panes = listOf(
                tmux("%5", "o5", repo, state = "done", ended = true, endedAt = 200L, changed = 40L),
                headless("h1", repo, state = "stopped", ended = true, endedAt = 100L, changed = 900L),
                headless("h2", repo, state = "stopped", ended = true, endedAt = 300L, changed = 10L),
                headless("h3", repo, state = "stopped", ended = true, endedAt = 100L, changed = 5L),
            ),
            epics = listOf(
                epic("eA", live = false, phaseAt = 90L, changed = 5L),
                epic("eB", live = false, phaseAt = 120L, changed = 5L),
            ),
            designs = listOf(design("dE", created = 10L, contracts = listOf("eA", "eB"))),
        ).single()
        val after = tree(
            panes = listOf(
                tmux("%5", "o5", repo, state = "done", ended = true, endedAt = 200L, changed = 40L),
                headless("h1", repo, state = "failed", ended = true, endedAt = 100L, changed = 1000L),
                headless("h2", repo, state = "failed", ended = true, endedAt = 300L, changed = 700L),
                headless("h3", repo, state = "stopped", ended = true, endedAt = 100L, changed = 5L),
            ),
            epics = listOf(
                epic("eA", live = false, phaseAt = 90L, changed = 800L),
                epic("eB", live = false, phaseAt = 120L, changed = 5L),
            ),
            designs = listOf(design("dE", created = 10L, contracts = listOf("eA", "eB"))),
        ).single()
        val expected = listOf("session:h2", "pane:laptop:%5", "design:dE", "session:h1", "session:h3")
        assertTrue(before.rowKeys().isEmpty())
        assertEquals(expected, before.endedKeys())
        assertEquals(expected, after.endedKeys())
    }

    @Test
    fun archivedViewSortsInTheSameOrder() {
        val archived = tree(
            panes = listOf(
                tmux("%1", "o1", repo, started = 100L, changed = 900L),
                headless("h2", repo, started = 300L, changed = 10L, archived = true),
            ),
            archivedIds = setOf("o1"),
            epics = listOf(
                epic("eb", archived = true, created = 20L, changed = 10L),
                epic("ea", archived = true, created = 50L, changed = 20L),
            ),
            view = TreeView.ARCHIVED,
        ).single()
        assertEquals(listOf("session:h2", "pane:laptop:%1", "epic:eb", "epic:ea"), archived.rowKeys())
    }

    @Test
    fun aRowThatEndsOrIsArchivedMovesAndTheRestKeepTheirOrder() {
        val panes = listOf(
            tmux("%1", "o1", repo, started = 100L),
            tmux("%2", "o2", repo, started = 200L),
            tmux("%3", "o3", repo, started = 300L),
        )
        val untouched = tree(panes = panes).single()
        assertEquals(listOf("pane:laptop:%3", "pane:laptop:%2", "pane:laptop:%1"), untouched.rowKeys())

        val ending = panes.map { if (it.id == "%2") it.copy(ended = true, endedAt = 400L) else it }
        val ended = tree(panes = ending).single()
        assertEquals(listOf("pane:laptop:%3", "pane:laptop:%1"), ended.rowKeys())
        assertEquals(listOf("pane:laptop:%2"), ended.endedKeys())

        val archivedIds = setOf("o2")
        val archivedInbox = tree(panes = panes, archivedIds = archivedIds).single()
        assertEquals(listOf("pane:laptop:%3", "pane:laptop:%1"), archivedInbox.rowKeys())
        val archivedView = tree(panes = panes, archivedIds = archivedIds, view = TreeView.ARCHIVED).single()
        assertEquals(listOf("pane:laptop:%2"), archivedView.rowKeys())
    }
}
