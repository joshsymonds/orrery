package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Session as SessionProto
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * Invented panes in one directory, read through serve: a conversation in the tree, one behind the ended line and an
 * archived one, which draws only in the Archived view. No conversation key draws twice in either view.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class InboxDroidOnceTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val ALPHA = "/home/user/alpha"
        const val HOST = "example-host"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val ENDED_TAG = "ended:$HOST|$ALPHA"
        const val TREE_PANE = "%1"
        const val BEHIND_PANE = "%2"
        const val ARCHIVED_PANE = "%3"
        const val TREE_ID = "10000000000000000000000000000001"
        const val BEHIND_ID = "10000000000000000000000000000002"
        const val ARCHIVED_ID = "10000000000000000000000000000003"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun keyOf(paneId: String): String = "pane:$HOST:$paneId"

    private fun convoTag(key: String): String = "convo:$key"

    private fun tmuxPane(id: String, orreryId: String, state: String): PaneProto = PaneProto.newBuilder()
        .setId(id)
        .setHost(HOST)
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd(ALPHA)
        .setCommand("claude")
        .setState(state)
        .setSummary("Synthetic summary.")
        .setLabel("label-$id")
        .setChanged(NOW - 60)
        .setSeen(NOW - 60)
        .setQuestion("")
        .setQuestionHash("")
        .setNewestReply(NOW - 60)
        .setOrreryId(orreryId)
        .setClaudeSession("synthetic-claude-$id")
        .build()

    /** A tmux pane's Session row: its marks, which serve sends with the id of the pane's @orrery_id. */
    private fun tmuxSession(id: String, archived: Boolean = false, ended: Boolean = false): SessionProto =
        SessionProto.newBuilder().setId(id).setArchived(archived).setEnded(ended).build()

    /** Serves the host, the three panes with their marks and no headless session. */
    private fun serveRows(server: FakeOrreryServer) {
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.respond(
            PANES_LIST,
            PanesListResponse.newBuilder()
                .addPanes(tmuxPane(TREE_PANE, TREE_ID, "working"))
                .addPanes(tmuxPane(BEHIND_PANE, BEHIND_ID, "done"))
                .addPanes(tmuxPane(ARCHIVED_PANE, ARCHIVED_ID, "idle"))
                .build(),
        )
        server.respond(
            SESSIONS_LIST,
            ListResponse.newBuilder()
                .addSessions(tmuxSession(TREE_ID))
                .addSessions(tmuxSession(BEHIND_ID, ended = true))
                .addSessions(tmuxSession(ARCHIVED_ID, archived = true))
                .build(),
        )
        server.respond(LIST_HEADLESS, ListHeadlessResponse.getDefaultInstance())
    }

    /** Serves the host as the rows' host, so the panes of one directory share a card. */
    private fun setScreen(server: FakeOrreryServer) {
        // Made once, outside the composition, so a recomposition does not hand the screen a client it has not read with.
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            PaneListScreen(
                client = client,
                onOpenPane = {},
                onStartedSession = {},
                onOpenSettings = {},
                now = { NOW },
            )
        }
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun awaitNode(matcher: SemanticsMatcher) {
        composeRule.awaitUntil { countNodes(matcher) > 0 }
    }

    /** The conversation rows the screen draws, by their tags. */
    private fun drawnConvoTags(): List<String> = composeRule.onAllNodes(
        SemanticsMatcher("a conversation row") { node ->
            node.config.getOrNull(SemanticsProperties.TestTag)?.startsWith("convo:") == true
        },
        useUnmergedTree = true,
    ).fetchSemanticsNodes().map { it.config[SemanticsProperties.TestTag] }

    /** Exactly the [expected] conversation rows are drawn, each once: a key drawn twice shows up twice here. */
    private fun assertDrawnOnce(expected: List<String>) {
        assertEquals("each conversation draws once", expected.sorted(), drawnConvoTags().sorted())
    }

    @Test
    fun theInboxDrawsEachConversationOnce() {
        FakeOrreryServer().use { server ->
            serveRows(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag(keyOf(TREE_PANE))))
            awaitNode(hasTestTag(ENDED_TAG))

            // The tree's conversation draws once, and the one behind the ended line does not until the line opens.
            assertDrawnOnce(listOf(convoTag(keyOf(TREE_PANE))))

            composeRule.onNodeWithTag(ENDED_TAG).performClick()
            awaitNode(hasTestTag(convoTag(keyOf(BEHIND_PANE))))
            assertDrawnOnce(listOf(convoTag(keyOf(TREE_PANE)), convoTag(keyOf(BEHIND_PANE))))
        }
    }

    @Test
    fun theArchivedViewDrawsEachConversationOnce() {
        FakeOrreryServer().use { server ->
            serveRows(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag(keyOf(TREE_PANE))))

            composeRule.onNodeWithTag("open-archived").performClick()
            awaitNode(hasTestTag(convoTag(keyOf(ARCHIVED_PANE))))

            assertDrawnOnce(listOf(convoTag(keyOf(ARCHIVED_PANE))))

            composeRule.onNodeWithTag("back-to-inbox").performClick()
            awaitNode(hasTestTag(convoTag(keyOf(TREE_PANE))))

            assertDrawnOnce(listOf(convoTag(keyOf(TREE_PANE))))
        }
    }
}
