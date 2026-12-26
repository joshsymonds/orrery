package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * R1 of the hosts revision, end to end: every pane and headless session is drawn under the host it runs on. A card names
 * its host once on its heading, the serving host's included, and the session rows under it name none. A headless session
 * keeps its host on its card, an empty one reading as the serving host. The panes and sessions are invented and sit on
 * two hosts, or on one, the clock is fixed, and every check reads semantics only.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class HostsDroidHostLabelTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val SERVING = "example-host"
        const val REMOTE = "example-remote"
        const val ALPHA = "/home/user/alpha"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val SERVING_SESSION = "10000000000000000000000000000001"
        const val REMOTE_SESSION = "10000000000000000000000000000002"
        const val REMOTE_HEADLESS = "20000000000000000000000000000001"
        const val EMPTY_HEADLESS = "20000000000000000000000000000002"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun pane(id: String, host: String, cwd: String, orreryId: String): PaneProto = PaneProto.newBuilder()
        .setId(id)
        .setHost(host)
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd(cwd)
        .setCommand("claude")
        .setState("working")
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

    private fun headless(id: String, host: String, dir: String): HeadlessSession = HeadlessSession.newBuilder()
        .setId(id)
        .setHost(host)
        .setDir(dir)
        .setLabel("synthetic-$id")
        .setState("working")
        .setChanged(NOW - 120)
        .setSeen(NOW - 120)
        .setSummary("Synthetic working session.")
        .setNewestReply(NOW - 120)
        .build()

    /** Serves the panes and headless sessions given, and [SERVING] as the host the server names. */
    private fun serve(
        server: FakeOrreryServer,
        panes: List<PaneProto>,
        sessions: List<HeadlessSession>,
    ) {
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(SERVING).build())
        server.respond(PANES_LIST, PanesListResponse.newBuilder().addAllPanes(panes).build())
        server.respond(SESSIONS_LIST, ListResponse.getDefaultInstance())
        server.respond(LIST_HEADLESS, ListHeadlessResponse.newBuilder().addAllSessions(sessions).build())
    }

    /** The inbox on a fixed clock, made once outside the composition as the other screen tests make it. */
    private fun setScreen(server: FakeOrreryServer) {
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
        // The pane can draw the heading before Host/Status assigns the hostless session.
        val card = cardTag(SERVING, ALPHA)
        composeRule.awaitUntil("the serving host's pane and headless session share a card") {
            placedUnder(convoTag("pane:$SERVING:%1"), card) > 0 &&
                placedUnder(convoTag("session:$EMPTY_HEADLESS"), card) > 0
        }
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    /** How many times [host]'s name is drawn under the node tagged [tag]. */
    private fun namedUnder(tag: String, host: String): Int =
        countNodes(hasText(host) and hasAnyAncestor(hasTestTag(tag)))

    /** A card's heading: the host and folder its key carries. */
    private fun headTag(host: String, dir: String): String = "card-host:$host|$dir"

    /** A card's body: the project it draws, which holds the conversations placed under it. */
    private fun cardTag(host: String, dir: String): String = "project:$host|$dir"

    /** How many nodes tagged [tag] sit under the card tagged [card]: one when the row is drawn in that card. */
    private fun placedUnder(tag: String, card: String): Int =
        countNodes(hasTestTag(tag) and hasAnyAncestor(hasTestTag(card)))

    private fun convoTag(key: String): String = "convo:$key"

    @Test
    fun twoHostsInboxNamesEachCardsHostOnce() {
        FakeOrreryServer().use { server ->
            serve(
                server,
                panes = listOf(pane("%1", SERVING, ALPHA, SERVING_SESSION), pane("%2", REMOTE, ALPHA, REMOTE_SESSION)),
                sessions = listOf(headless(REMOTE_HEADLESS, REMOTE, ALPHA), headless(EMPTY_HEADLESS, "", ALPHA)),
            )
            setScreen(server)

            // Each card names its host once on its heading: the serving host's cards and a headless session's card.
            assertEquals(1, namedUnder(headTag(SERVING, ALPHA), SERVING))
            assertEquals(1, namedUnder(headTag(REMOTE, ALPHA), REMOTE))

            // Each session row sits under the card of its own host: a pane's, and a headless session's, which keeps its host
            // and is not on the serving host's card for the same folder. An empty host reads as the serving one.
            assertEquals(1, placedUnder(convoTag("pane:$SERVING:%1"), cardTag(SERVING, ALPHA)))
            assertEquals(1, placedUnder(convoTag("pane:$REMOTE:%2"), cardTag(REMOTE, ALPHA)))
            assertEquals(1, placedUnder(convoTag("session:$REMOTE_HEADLESS"), cardTag(REMOTE, ALPHA)))
            assertEquals(0, placedUnder(convoTag("session:$REMOTE_HEADLESS"), cardTag(SERVING, ALPHA)))
            assertEquals(1, placedUnder(convoTag("session:$EMPTY_HEADLESS"), cardTag(SERVING, ALPHA)))

            // A session row under a card names no host of its own: a pane's, and a headless session's on either host.
            assertEquals(0, namedUnder(convoTag("pane:$SERVING:%1"), SERVING))
            assertEquals(0, namedUnder(convoTag("pane:$REMOTE:%2"), REMOTE))
            assertEquals(0, namedUnder(convoTag("session:$REMOTE_HEADLESS"), REMOTE))
            assertEquals(0, namedUnder(convoTag("session:$EMPTY_HEADLESS"), SERVING))
        }
    }

    @Test
    fun oneHostInboxNamesTheServingHostOnEachCardHead() {
        FakeOrreryServer().use { server ->
            serve(
                server,
                panes = listOf(pane("%1", SERVING, ALPHA, SERVING_SESSION)),
                sessions = listOf(headless(EMPTY_HEADLESS, "", ALPHA)),
            )
            setScreen(server)

            assertEquals(1, namedUnder(headTag(SERVING, ALPHA), SERVING))
            assertEquals(0, namedUnder(convoTag("pane:$SERVING:%1"), SERVING))
            assertEquals(0, namedUnder(convoTag("session:$EMPTY_HEADLESS"), SERVING))
        }
    }
}
