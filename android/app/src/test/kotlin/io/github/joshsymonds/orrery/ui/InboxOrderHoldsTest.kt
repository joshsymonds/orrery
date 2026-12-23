package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.Pane
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The inbox holds still: a conversation keeps its row through its state, and only starting, ending, archiving or
 * unarchiving moves a row. Every time here is an invented unix second.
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

    private fun tree(
        panes: List<Pane> = emptyList(),
        archivedIds: Set<String> = emptySet(),
        view: TreeView = TreeView.INBOX,
    ): List<Project> = inboxTree(
        panes = panes,
        archivedIds = archivedIds,
        host = serving,
        view = view,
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
    fun theEndedLineSortsNewestEndedFirstAndHoldsStillOnAStateChange() {
        val before = tree(
            panes = listOf(
                tmux("%5", "o5", repo, state = "done", ended = true, endedAt = 200L, changed = 40L),
                headless("h1", repo, state = "stopped", ended = true, endedAt = 100L, changed = 900L),
                headless("h2", repo, state = "stopped", ended = true, endedAt = 300L, changed = 10L),
                headless("h3", repo, state = "stopped", ended = true, endedAt = 100L, changed = 5L),
            ),
        ).single()
        val after = tree(
            panes = listOf(
                tmux("%5", "o5", repo, state = "done", ended = true, endedAt = 200L, changed = 40L),
                headless("h1", repo, state = "failed", ended = true, endedAt = 100L, changed = 1000L),
                headless("h2", repo, state = "failed", ended = true, endedAt = 300L, changed = 700L),
                headless("h3", repo, state = "stopped", ended = true, endedAt = 100L, changed = 5L),
            ),
        ).single()
        val expected = listOf("session:h2", "pane:laptop:%5", "session:h1", "session:h3")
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
            view = TreeView.ARCHIVED,
        ).single()
        assertEquals(listOf("session:h2", "pane:laptop:%1"), archived.rowKeys())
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
