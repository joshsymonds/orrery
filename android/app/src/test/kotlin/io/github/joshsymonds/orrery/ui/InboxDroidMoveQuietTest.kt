package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Session as SessionProto
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.Collections

/**
 * Invented tmux panes, each bound to a Claude session, served through the fake server. A read that moves rows, to another
 * project, behind an ended line or to the archived view, draws no toast at the foot at any width: the rows land in their
 * new places and nothing is drawn over the page. The screen is removed and shown again with the same state, which is the
 * second answer. The clock is held still on the fake clock, and the checks are Compose semantics.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class InboxDroidMoveQuietTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val ALPHA = "/home/user/alpha"
        const val BETA = "/home/user/beta"
        const val HOST = "example-host"
        const val ALPHA_TAG = "project:$HOST|$ALPHA"
        const val BETA_TAG = "project:$HOST|$BETA"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val ARCHIVE_TOAST = "archive-toast"
        const val STAYING_PANE = "%9"
    }

    /** An invented tmux pane served with its session: where the pane is, and whether the session has ended or is archived. */
    private data class Served(val pane: String, val cwd: String, val ended: Boolean, val archived: Boolean)

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val state = PaneListState()
    private var showing by mutableStateOf(true)

    /** The invented panes the server serves, by pane id. The fake server's handlers read it on their own threads. */
    private val served: MutableMap<String, Served> = Collections.synchronizedMap(LinkedHashMap())

    private fun sessionOf(pane: String): String = pane.removePrefix("%").padStart(32, '0')

    private fun convoTag(pane: String): String = "convo:pane:$HOST:$pane"

    /** Serves [pane] in [cwd], with its session ended or archived as given. */
    private fun put(pane: String, cwd: String, ended: Boolean = false, archived: Boolean = false) {
        served[pane] = Served(pane, cwd, ended, archived)
    }

    private fun snapshot(): List<Served> = synchronized(served) { served.values.toList() }

    private fun tmuxPane(row: Served): PaneProto = PaneProto.newBuilder()
        .setId(row.pane)
        .setHost(HOST)
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd(row.cwd)
        .setCommand("claude")
        .setState("working")
        .setSummary("Synthetic summary.")
        .setLabel("label-${row.pane}")
        .setChanged(NOW - 60)
        .setSeen(NOW - 60)
        .setQuestion("")
        .setQuestionHash("")
        .setNewestReply(NOW - 60)
        .setOrreryId(sessionOf(row.pane))
        .setClaudeSession("synthetic-claude-${row.pane}")
        .build()

    /** Answers the host, the empty lists and the panes from [served]. */
    private fun serveRoutes(server: FakeOrreryServer) {
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.respond(EPICS_LIST, EpicsListResponse.getDefaultInstance())
        server.respond(LIST_HEADLESS, ListHeadlessResponse.getDefaultInstance())
        server.route(PANES_LIST) {
            Reply.Message(PanesListResponse.newBuilder().addAllPanes(snapshot().map { tmuxPane(it) }).build(), 0L)
        }
        server.route(SESSIONS_LIST) {
            val sessions = snapshot().map {
                SessionProto.newBuilder()
                    .setId(sessionOf(it.pane))
                    .setEnded(it.ended)
                    .setArchived(it.archived)
                    .build()
            }
            Reply.Message(ListResponse.newBuilder().addAllSessions(sessions).build(), 0L)
        }
    }

    /** Shows the inbox with the test's state. */
    private fun setScreen(server: FakeOrreryServer) {
        // Made once, outside the composition, so a recomposition does not hand the screen a client it has not read with.
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            if (showing) {
                PaneListScreen(
                    client = client,
                    onOpenPane = {},
                    onStartedSession = {},
                    onOpenSettings = {},
                    now = { NOW },
                    state = state,
                )
            }
        }
    }

    /**
     * Removes the screen from the composition and shows it again with the same state. The read that the screen starts is
     * the second answer, and the wait returns once that answer is applied and drawn.
     */
    private fun answerAgain() {
        val firstRead = state.held
        composeRule.runOnUiThread { showing = false }
        composeRule.waitForIdle()
        composeRule.runOnUiThread { showing = true }
        composeRule.awaitUntil("the second answer is applied") { state.held !== firstRead }
        composeRule.waitForIdle()
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun awaitNode(matcher: SemanticsMatcher) {
        composeRule.awaitUntil { countNodes(matcher) > 0 }
    }

    /** Whether the foot draws any toast. */
    private fun anyToast(): Boolean = countNodes(hasTestTag(ARCHIVE_TOAST)) > 0

    /**
     * Shows the inbox with [pane] and a staying row in alpha, applies [change] to the server, and answers again: what the
     * second answer draws is what the test checks.
     */
    private fun answerAfter(server: FakeOrreryServer, pane: String, change: () -> Unit) {
        serveRoutes(server)
        put(pane, ALPHA)
        put(STAYING_PANE, ALPHA)
        setScreen(server)
        awaitNode(hasTestTag(convoTag(pane)))
        change()
        answerAgain()
    }

    @Test
    fun aRowMovedToAnotherProjectDrawsNoToast() {
        FakeOrreryServer().use { server ->
            answerAfter(server, "%1") { put("%1", BETA) }

            assertEquals(1, countNodes(hasTestTag(convoTag("%1")) and hasAnyAncestor(hasTestTag(BETA_TAG))))
            assertFalse("a move drew a toast", anyToast())
        }
    }

    @Test
    fun rowsMovedTogetherDrawNoToast() {
        FakeOrreryServer().use { server ->
            serveRoutes(server)
            put("%1", ALPHA)
            put("%2", ALPHA)
            put(STAYING_PANE, ALPHA)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%2")))

            put("%1", BETA)
            put("%2", BETA)
            answerAgain()

            for (pane in listOf("%1", "%2")) {
                assertEquals(1, countNodes(hasTestTag(convoTag(pane)) and hasAnyAncestor(hasTestTag(BETA_TAG))))
            }
            assertFalse("the moves drew a toast", anyToast())
        }
    }

    @Test
    fun aRowMovedBehindTheEndedLineDrawsNoToast() {
        FakeOrreryServer().use { server ->
            answerAfter(server, "%1") { put("%1", ALPHA, ended = true) }

            assertFalse("a move behind the ended line drew a toast", anyToast())
        }
    }

    @Test
    fun aRowMovedToTheArchivedViewDrawsNoToast() {
        FakeOrreryServer().use { server ->
            answerAfter(server, "%1") { put("%1", ALPHA, archived = true) }

            assertEquals(0, countNodes(hasTestTag(convoTag("%1"))))
            assertFalse("a move to the archived view drew a toast", anyToast())
        }
    }

    @Test
    @Config(sdk = [35], qualifiers = "w900dp-h1200dp")
    fun aRowMovedAtAWideWidthDrawsNoToast() {
        FakeOrreryServer().use { server ->
            answerAfter(server, "%1") { put("%1", BETA) }

            assertFalse("a move drew a toast at a wide width", anyToast())
        }
    }
}
