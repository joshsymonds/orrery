package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.Pane
import org.junit.Assert.assertEquals
import org.junit.Test

class InboxTreeFilterTest {
    private val serving = "laptop"

    private fun pane(
        id: String,
        orreryId: String,
        cwd: String = "/home/user/repo",
        state: String = "working",
        label: String = "",
        summary: String = "",
        newestReply: Long = 0L,
        seen: Long = 0L,
        claudeSession: String = "synthetic-claude",
    ) = Pane(
        id = id,
        host = serving,
        session = "work",
        window = 0,
        pane = 0,
        cwd = cwd,
        command = "",
        state = state,
        summary = summary,
        label = label,
        changed = 100L,
        seen = seen,
        question = "",
        questionHash = "",
        newestReply = newestReply,
        orreryId = orreryId,
        claudeSession = claudeSession,
    )

    private fun headless(
        id: String,
        state: String = "working",
        label: String = "",
        newestReply: Long = 0L,
        seen: Long = 0L,
        archived: Boolean = false,
        ended: Boolean = false,
    ) = Pane(
        id = id,
        host = "",
        session = "",
        window = 0,
        pane = 0,
        cwd = "/home/user/repo",
        command = "",
        state = state,
        summary = "",
        label = label,
        changed = 100L,
        seen = seen,
        question = "",
        questionHash = "",
        newestReply = newestReply,
        headless = true,
        archived = archived,
        ended = ended,
    )

    private fun tree(
        panes: List<Pane> = emptyList(),
        archivedIds: Set<String> = emptySet(),
        view: TreeView = TreeView.INBOX,
    ): List<Project> = inboxTree(panes, archivedIds, serving, view)

    private fun List<Project>.named(key: String): Project = single { it.key == key }

    private fun keysOf(convos: List<Convo>): Set<String> = convos.map { it.key }.toSet()

    // R4: the waiting chip counts one per waiting conversation.

    @Test
    fun countsWaitingCountsAWaitingConversationOnce() {
        val projects = tree(panes = listOf(pane("%1", "o1", state = "waiting")))
        assertEquals(1, countsOf(projects).waiting)
    }

    @Test
    fun countsOfTheArchivedViewCountNothingArchived() {
        val projects = tree(
            panes = listOf(
                pane("%1", "o1", state = "waiting"),
                headless("h1", state = "waiting", archived = true),
            ),
            archivedIds = setOf("o1"),
            view = TreeView.ARCHIVED,
        )
        assertEquals(Counts(0, 0), countsOf(projects))
    }

    @Test
    fun countsWaitingNeverCountsArchivedThings() {
        val projects = tree(
            panes = listOf(
                pane("%1", "o1", state = "waiting"),
                pane("%2", "o2"),
                headless("h1", state = "waiting", archived = true),
            ),
            archivedIds = setOf("o1"),
        )
        assertEquals(0, countsOf(projects).waiting)
    }

    // R4: the new chip counts unseen rows, each once, including rows behind the ended line.

    @Test
    fun countsFreshCountsEachUnseenRowOnceIncludingOneBehindTheEndedLine() {
        val projects = tree(
            panes = listOf(
                pane("%1", "o1", newestReply = 5L),
                pane("%2", "o2", newestReply = 5L, seen = 5L),
                headless("h1", state = "stopped", newestReply = 5L, ended = true),
            ),
        )
        assertEquals(2, countsOf(projects).fresh)
    }

    // R4: a folded project's waiting number is the chip's count over that project.

    @Test
    fun aFoldedProjectsWaitingNumberIsCountsOfOverIt() {
        val projects = tree(
            panes = listOf(
                pane("%1", "o1", cwd = "/home/user/a", state = "waiting"),
                pane("%2", "o2", cwd = "/home/user/b", state = "waiting"),
                pane("%3", "o3", cwd = "/home/user/b", state = "waiting"),
            ),
        )
        val a = projects.named("laptop|/home/user/a")
        val b = projects.named("laptop|/home/user/b")
        assertEquals(1, projectWaiting(a))
        assertEquals(2, projectWaiting(b))
        assertEquals(countsOf(listOf(b)).waiting, projectWaiting(b))
    }

    @Test
    fun narrowWaitingDropsTheEndedLine() {
        val projects = tree(
            panes = listOf(
                pane("%1", "o1", state = "waiting"),
                headless("h1", state = "stopped", ended = true),
            ),
        )
        assertEquals(setOf("session:h1"), keysOf(projects.single().ended))
        val kept = narrow(projects, Narrow.WAITING).single()
        assertEquals(emptyList<Convo>(), kept.ended)
        assertEquals(setOf("pane:laptop:%1"), keysOf(kept.convos))
    }

    // R4: the new chip narrows to unseen rows.

    @Test
    fun narrowNewKeepsUnseenRowsIncludingThoseBehindTheEndedLine() {
        val projects = tree(
            panes = listOf(
                pane("%1", "o1", newestReply = 5L),
                pane("%2", "o2", newestReply = 5L, seen = 5L),
                headless("h1", state = "stopped", newestReply = 5L, ended = true),
            ),
        )
        val kept = narrow(projects, Narrow.NEW).single()
        assertEquals(setOf("pane:laptop:%1", "session:h1"), keysOf(kept.convos))
        assertEquals(emptyList<Convo>(), kept.ended)
    }

    // R5: search matches every word, ignoring case, against a row's label, state and host and a project's name and
    // path, and keeps a match's conversation and project.

    @Test
    fun searchIgnoresCase() {
        val projects = tree(
            panes = listOf(pane("%1", "o1", label = "Fix Login"), pane("%2", "o2", label = "Billing")),
        )
        assertEquals(setOf("pane:laptop:%1"), keysOf(search(projects, "LOGIN").single().convos))
    }

    @Test
    fun searchNeedsEveryWordToMatch() {
        val projects = tree(
            panes = listOf(pane("%1", "o1", label = "fix login"), pane("%2", "o2", label = "fix billing")),
        )
        assertEquals(setOf("pane:laptop:%1"), keysOf(search(projects, "fix login").single().convos))
    }

    @Test
    fun searchMatchesARowsStateAndNeverItsSummaryEvenWithNoLabel() {
        val projects = tree(
            panes = listOf(
                pane("%1", "o1", state = "waiting", label = "notes"),
                pane("%2", "o2", summary = "refactor parser"),
                pane("%3", "o3", label = "notes"),
            ),
        )
        assertEquals(setOf("pane:laptop:%1"), keysOf(search(projects, "waiting").single().convos))
        assertEquals(emptyList<Project>(), search(projects, "parser"))
    }

    @Test
    fun searchMatchesARowsHostAndDropsTheOtherHosts() {
        val projects = tree(
            panes = listOf(
                pane("%1", "o1", label = "notes").copy(host = "devbox"),
                pane("%2", "o2", label = "notes"),
            ),
        )
        assertEquals(setOf("pane:devbox:%1"), keysOf(search(projects, "devbox").single().convos))
    }

    @Test
    fun searchKeepsAMatchingConversationBehindTheEndedLine() {
        val projects = tree(
            panes = listOf(
                headless("h1", state = "stopped", label = "tide cleanup", ended = true),
                headless("h2", state = "stopped", label = "billing", ended = true),
            ),
        )
        assertEquals(setOf("session:h1"), keysOf(search(projects, "tide").single().ended))
    }

    @Test
    fun searchFindsNothingWhenNothingMatches() {
        val projects = tree(panes = listOf(pane("%1", "o1", label = "notes")))
        assertEquals(emptyList<Project>(), search(projects, "zzz"))
    }
}
