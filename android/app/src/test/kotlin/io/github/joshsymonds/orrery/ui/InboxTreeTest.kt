package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.Pane
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class InboxTreeTest {
    private val serving = "laptop"

    private fun tmux(
        paneId: String,
        orreryId: String,
        cwd: String,
        state: String = "working",
        host: String = serving,
        changed: Long = 100L,
        newestReply: Long = 0L,
        seen: Long = 0L,
        session: String = "work",
        ended: Boolean = false,
        claudeSession: String = "synthetic-claude",
        started: Long = 0L,
    ) = Pane(
        id = paneId,
        host = host,
        session = session,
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
        claudeSession = claudeSession,
        started = started,
    )

    private fun headless(
        id: String,
        dir: String,
        state: String = "working",
        changed: Long = 100L,
        newestReply: Long = 0L,
        seen: Long = 0L,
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
        seen = seen,
        question = "",
        questionHash = "",
        newestReply = newestReply,
        headless = true,
        archived = archived,
        ended = ended,
        endedAt = endedAt,
    )

    private fun tree(
        panes: List<Pane> = emptyList(),
        archivedIds: Set<String> = emptySet(),
        view: TreeView = TreeView.INBOX,
    ): List<Project> = inboxTree(panes, archivedIds, serving, view)

    private fun List<Project>.named(key: String): Project = single { it.key == key }

    private fun Project.convo(key: String): Convo = convos.single { it.key == key }

    // R1: projects are cards by directory, worktrees folded in, the host named only when not the serving one, No
    // directory last.

    @Test
    fun panesInOneDirectoryShareOneProjectNamedByItsLastElement() {
        val project = tree(
            panes = listOf(
                tmux("%1", "o1", "/home/user/code/lighthouse"),
                tmux("%2", "o2", "/home/user/code/lighthouse"),
            ),
        ).single()
        assertEquals("laptop|/home/user/code/lighthouse", project.key)
        assertEquals("lighthouse", project.name)
        assertEquals("~/code/lighthouse", project.path)
        assertEquals(2, project.convos.size)
    }

    @Test
    fun worktreesOfBothFormsFoldIntoTheirRepository() {
        val projects = tree(
            panes = listOf(
                tmux("%1", "o1", "/home/user/repo"),
                tmux("%2", "o2", "/home/user/repo.worktrees/feat"),
                tmux("%3", "o3", "/home/user/repo-worktrees/fix"),
            ),
        )
        val project = projects.single()
        assertEquals("laptop|/home/user/repo", project.key)
        assertEquals("repo", project.name)
        assertEquals("~/repo", project.path)
        assertEquals(3, project.convos.size)
    }

    @Test
    fun subdirectoryOfAWorktreeIsItsOwnProjectUnderTheRepository() {
        val project = tree(panes = listOf(tmux("%1", "o1", "/home/user/repo.worktrees/feat/sub"))).single()
        assertEquals("laptop|/home/user/repo/sub", project.key)
        assertEquals("sub", project.name)
        assertEquals("~/repo/sub", project.path)
    }

    @Test
    fun hostIsNamedOnEveryCardIncludingTheServingOne() {
        val projects = tree(
            panes = listOf(
                tmux("%1", "o1", "/home/user/app", host = "box"),
                tmux("%2", "o2", "/home/user/app"),
            ),
        )
        assertEquals(setOf("box|/home/user/app", "laptop|/home/user/app"), projects.map { it.key }.toSet())
        assertEquals("box", projects.named("box|/home/user/app").host)
        assertEquals("laptop", projects.named("laptop|/home/user/app").host)
    }

    @Test
    fun headlessSessionSharesItsDirectoryProjectAndCarriesNoHost() {
        val project = tree(
            panes = listOf(headless("h1", "/home/user/repo"), tmux("%1", "o1", "/home/user/repo")),
        ).single()
        assertEquals("laptop|/home/user/repo", project.key)
        assertEquals("laptop", project.host)
        assertEquals(2, project.convos.size)
    }

    @Test
    fun homeItselfIsTildeAndADirectoryOutsideHomeKeepsItsAbsolutePath() {
        val projects = tree(
            panes = listOf(tmux("%1", "o1", "/home/user"), tmux("%2", "o2", "/srv/app")),
        )
        assertEquals("~", projects.named("laptop|/home/user").name)
        assertEquals("~", projects.named("laptop|/home/user").path)
        assertEquals("/srv/app", projects.named("laptop|/srv/app").path)
        assertEquals("app", projects.named("laptop|/srv/app").name)
    }

    @Test
    fun rowWithNoDirectoryIsTheNoDirectoryCardAtTheFootEvenWhenNewest() {
        val projects = tree(
            panes = listOf(
                tmux("%1", "o1", "", changed = 999L),
                tmux("%2", "o2", "/home/user/repo", changed = 1L),
            ),
        )
        assertEquals(listOf("laptop|/home/user/repo", "laptop|nodir"), projects.map { it.key })
        assertEquals("No directory", projects.last().name)
    }

    @Test
    fun archivedConversationsAreOutOfTheInbox() {
        val projects = tree(
            panes = listOf(
                tmux("%1", "o1", "/home/user/repo"),
                tmux("%2", "o2", "/home/user/other"),
                headless("h1", "/home/user/other", archived = true),
            ),
            archivedIds = setOf("o2"),
        )
        assertEquals(listOf("laptop|/home/user/repo"), projects.map { it.key })
        assertEquals(listOf("pane:laptop:%1"), projects.single().convos.map { it.key })
    }

    @Test
    fun anArchivedEndedConversationDrawsOnlyInTheArchivedView() {
        val panes = listOf(headless("h1", "/home/user/repo", state = "stopped", archived = true, ended = true))
        assertTrue(tree(panes = panes).isEmpty())
        val archived = tree(panes = panes, view = TreeView.ARCHIVED).single()
        assertEquals(listOf("session:h1"), archived.convos.map { it.key })
        assertTrue(archived.ended.isEmpty())
    }

    @Test
    fun shellSessionPanesAreNeverConversations() {
        val projects = tree(panes = listOf(tmux("%1", "o1", "/home/user/repo", session = "_orrery-shell-1")))
        assertTrue(projects.isEmpty())
    }

    @Test
    fun terminalPaneIsARow() {
        val panes = listOf(tmux("%1", "o1", "/home/user/repo", state = "", claudeSession = "claude-1"))
        val convo = tree(panes = panes).single().convos.single()
        assertEquals("pane:laptop:%1", convo.key)
    }

    @Test
    fun aTmuxPaneWithNoClaudeSessionDrawsNoRow() {
        assertEquals(
            emptyList<Project>(),
            tree(panes = listOf(tmux("%1", "o1", "/home/user/repo", state = "", claudeSession = ""))),
        )
    }

    // R3: the order within a project, the ended line, and the archived view.

    @Test
    fun conversationsKeepTheirStartedOrderWhateverTheirState() {
        val project = tree(
            panes = listOf(
                tmux("%1", "o1", "/home/user/repo", state = "idle", started = 100L, changed = 400L),
                tmux("%2", "o2", "/home/user/repo", state = "working", started = 200L, changed = 300L),
                tmux(
                    "%3", "o3", "/home/user/repo", state = "working", started = 300L, changed = 200L,
                    newestReply = 200L, seen = 100L,
                ),
                tmux("%4", "o4", "/home/user/repo", state = "waiting", started = 400L, changed = 100L),
                tmux("%5", "o5", "/home/user/repo", state = "working", started = 500L, changed = 500L),
            ),
        ).single()
        assertEquals(
            listOf("pane:laptop:%5", "pane:laptop:%4", "pane:laptop:%3", "pane:laptop:%2", "pane:laptop:%1"),
            project.convos.map { it.key },
        )
    }

    @Test
    fun projectsSortByTheirNameAndNoDirectoryIsLast() {
        val projects = tree(
            panes = listOf(
                tmux("%1", "o1", "/home/user/alpha", state = "idle", changed = 900L),
                tmux("%2", "o2", "/home/user/beta", state = "waiting", changed = 100L),
                tmux("%3", "o3", "/home/user/gamma", state = "idle", changed = 1000L),
                tmux("%4", "o4", "", state = "waiting", changed = 9999L),
            ),
        )
        assertEquals(
            listOf("laptop|/home/user/alpha", "laptop|/home/user/beta", "laptop|/home/user/gamma", "laptop|nodir"),
            projects.map { it.key },
        )
    }

    @Test
    fun aStoppedSessionServeDoesNotMarkEndedStaysInTheTree() {
        val project = tree(
            panes = listOf(headless("h1", "/home/user/repo", state = "stopped")),
        ).single()
        assertEquals(listOf("session:h1"), project.convos.map { it.key })
        assertTrue(project.ended.isEmpty())
    }

    @Test
    fun endedHeadlessSessionsGoBehindTheEndedLineNewestFirst() {
        val project = tree(
            panes = listOf(
                headless("h1", "/home/user/repo", state = "stopped", changed = 20L, ended = true, endedAt = 10L),
                headless("h4", "/home/user/repo", state = "stopped", changed = 10L, ended = true, endedAt = 20L),
            ),
        ).single()
        assertTrue(project.convos.isEmpty())
        assertEquals(listOf("session:h4", "session:h1"), project.ended.map { it.key })
    }

    @Test
    fun failedHeadlessSessionsGoBehindTheLineOnlyWhenServeMarksThemEnded() {
        val project = tree(
            panes = listOf(
                headless("h2", "/home/user/repo", state = "failed", newestReply = 0L, seen = 0L, ended = true),
                headless("h3", "/home/user/repo", state = "failed", newestReply = 50L, seen = 10L),
            ),
        ).single()
        assertEquals(listOf("session:h3"), project.convos.map { it.key })
        assertEquals(listOf("session:h2"), project.ended.map { it.key })
    }

    @Test
    fun doneConversationStaysInTheTree() {
        val project = tree(panes = listOf(tmux("%5", "o5", "/home/user/repo", state = "done"))).single()
        assertEquals(listOf("pane:laptop:%5"), project.convos.map { it.key })
        assertTrue(project.ended.isEmpty())
    }
}
