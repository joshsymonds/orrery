package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PendingEvent
import io.github.joshsymonds.orrery.gen.orrery.v1.QueuedMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.WaitingMessage
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

// R4 end to end, on invented hosts with one that does not answer: a pane flagged unreachable and a headless session on
// that host. Each head draws the offline mark, the grey dashed ring and the words, and never a stopped glyph. A pane's or
// session's dock on such a host offers its composer, its queue, Interrupt and More stop, as a host that answers does, and
// never says the host does not answer. A pane on a host that answers draws no mark. The inbox, served the same answers,
// draws the pane and session rows with the grey ring and the word. Checks read semantics only, and every screen runs on
// the fixed clock NOW.
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class HostsDroidUnreachableTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val PANE_STREAM = "/orrery.v1.Panes/WatchConversation"
        const val PANE_CONVERSATION = "/orrery.v1.Panes/Conversation"
        const val PANE_SEEN = "/orrery.v1.Panes/MarkSeen"
        const val SESSION_STREAM = "/orrery.v1.Sessions/WatchConversation"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
        const val CONVO_ID = "synthetic-convo"
        const val PANE_ID = "%7"
        const val SESSION_ID = "fedcba9876543210fedcba9876543210"
        const val MACHINE_BAND = "machine-band"
        const val DOCK_WORD = "dock-word"
        const val OFFLINE = "offline"
        const val OFFLINE_WORDS = "offline · never heard"
        const val HOST_OFFLINE = "host-offline"
        const val DOES_NOT_ANSWER = "does not answer"

        // Invented hosts. The serving host answers, and the second does not.
        const val SERVING = "example-serving"
        const val SILENT = "example-silent"

        // The inbox's rows, as the inbox keys them, on the pane and session above.
        const val INBOX_PANE_ROW = "convo:pane:$SILENT:$PANE_ID"
        const val INBOX_SESSION_ROW = "convo:session:$SESSION_ID"
    }

    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    /**
     * Asserts the dock on a host that does not answer offers its composer and each of [tags], once, and never says the
     * host does not answer.
     */
    private fun assertDockOffers(vararg tags: String) {
        (listOf("composer") + tags).forEach { tag -> assertEquals("the $tag on the dock", 1, countTag(tag)) }
        assertEquals("no 'does not answer' on the dock", 0, countTextContaining(DOES_NOT_ANSWER))
    }

    /** The labels of a pane's quick keys, which post keys to the pane; a host that does not answer offers them too. */
    private val quickKeyLabels = listOf("Esc", "Ctrl-C", "Enter", "←", "↑", "↓", "→")

    /** The nodes under the node tagged [tag] that match [matcher], read from the unmerged tree. */
    private fun under(tag: String, matcher: SemanticsMatcher) =
        composeRule.onAllNodes(matcher and hasAnyAncestor(hasTestTag(tag)), useUnmergedTree = true)

    /** The colour of each unreachable mark's ring under the nodes that match [scope], on its colour key. */
    private fun ringColours(scope: SemanticsMatcher): List<Color> =
        composeRule.onAllNodes(hasAnyAncestor(scope), useUnmergedTree = true)
            .fetchSemanticsNodes()
            .mapNotNull { it.config.getOrNull(HostRingColourKey) }

    private fun countTag(tag: String): Int =
        composeRule.onAllNodes(hasTestTag(tag), useUnmergedTree = true).fetchSemanticsNodes().size

    private fun countText(text: String): Int =
        composeRule.onAllNodes(hasText(text), useUnmergedTree = true).fetchSemanticsNodes().size

    private fun countTextContaining(text: String): Int =
        composeRule.onAllNodes(hasText(text, substring = true), useUnmergedTree = true).fetchSemanticsNodes().size

    private fun hostEntry(name: String, reachable: Boolean): HostEntryProto =
        HostEntryProto.newBuilder()
            .setName(name)
            .setLoadPercent(12.0)
            .setMemoryPercent(40.0)
            .setReachable(reachable)
            .build()

    /** The Host.Status the server answers: the serving host, and the two hosts, one of which does not answer. */
    private fun hostStatus(): HostStatusResponse =
        HostStatusResponse.newBuilder()
            .setHost(SERVING)
            .addHosts(hostEntry(SERVING, reachable = true))
            .addHosts(hostEntry(SILENT, reachable = false))
            .build()

    /**
     * One working pane on [host], flagged unreachable or not, with a message waiting to be sent, whose stream gives up so
     * the screen polls it. A pane with an empty [host] reads as the serving host, which its label shows once the
     * Host.Status read has named it.
     */
    private fun servePane(server: FakeOrreryServer, host: String, unreachable: Boolean) {
        server.route(PANE_STREAM) {
            Reply.Stream(emptyList(), StreamEnd.Error(Code.NOT_FOUND, "synthetic pane has no stream"))
        }
        server.respond(
            PANES_LIST,
            PanesListResponse.newBuilder()
                .addPanes(
                    PaneProto.newBuilder()
                        .setId(PANE_ID)
                        .setHost(host)
                        .setSession("example-session")
                        .setWindow(1)
                        .setPane(2)
                        .setCwd("/home/user/lighthouse")
                        .setCommand("claude")
                        .setState("working")
                        .setLabel("Lamp dimmer")
                        .setChanged(NOW - 120)
                        .setSeen(NOW - 60)
                        .setUnreachable(unreachable)
                        .build(),
                )
                .build(),
        )
        server.respond(
            PANE_CONVERSATION,
            ConversationResponse.newBuilder()
                .setOrigin("synthetic origin")
                .addItems(ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply").build())
                .addWaiting(WaitingMessage.newBuilder().setText("synthetic waiting message").setTime(NOW - 10).build())
                .build(),
        )
        server.respond(PANE_SEEN, MarkSeenResponse.getDefaultInstance())
        server.respond(HOST_STATUS, hostStatus())
    }

    private fun setPane(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                PaneScreen(PANE_ID, host = "", client = client, clock = { NOW })
            }
        }
    }

    /**
     * One working headless session on [host], whose first delta holds its state, a queued message and an event that waits
     * until the owner speaks, and whose stream stays open.
     */
    private fun serveSession(server: FakeOrreryServer, host: String) {
        val state = ConversationState.newBuilder()
            .setOrigin("synthetic origin")
            .setSession(
                HeadlessSession.newBuilder()
                    .setId(SESSION_ID)
                    .setDir("/home/user/lighthouse")
                    .setLabel("Lamp dimmer")
                    .setState("working")
                    .setChanged(NOW - 120)
                    .setSeen(NOW - 60)
                    .setHost(host),
            )
            .addPending(PendingEvent.newBuilder().setId("synthetic-event").setKind("step_end").setWaits("speak"))
            .build()
        val delta = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(1L)
            .addItems(ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply").build())
            .setState(state)
            .addQueued(
                QueuedMessage.newBuilder()
                    .setPromptId("synthetic-prompt")
                    .setText("synthetic queued message")
                    .setState("queued")
                    .setWaits("turn"),
            )
            .build()
        val requests = AtomicInteger()
        server.route(SESSION_STREAM) {
            if (requests.getAndIncrement() == 0) {
                Reply.Stream(listOf(delta), StreamEnd.Open)
            } else {
                Reply.Stream(emptyList(), StreamEnd.Open)
            }
        }
        server.respond(HOST_STATUS, hostStatus())
    }

    private fun setSession(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                SessionScreen(SESSION_ID, client, clock = { NOW })
            }
        }
    }

    // The open head names a down host in the machine's band, with its mark; the band is drawn for a down
    // host even with the machine hidden.
    @Test
    fun aPaneFlaggedUnreachableDrawsTheMarkInItsMachineBandAndItsDockOffersItsWholeDock() {
        FakeOrreryServer().use { server ->
            servePane(server, host = SILENT, unreachable = true)
            setPane(server)

            composeRule.awaitExactlyOne(hasTestTag(HOST_OFFLINE) and hasAnyAncestor(hasTestTag(MACHINE_BAND)))
            assertEquals(listOf(OrreryTokens.Ink.three), ringColours(hasTestTag(MACHINE_BAND)))
            under(MACHINE_BAND, hasText(OFFLINE_WORDS)).assertCountEquals(1)
            under(MACHINE_BAND, hasContentDescription("stopped")).assertCountEquals(0)

            composeRule.awaitExactlyOne(hasTestTag("dock-tray"))
            assertDockOffers("dock-interrupt")
            quickKeyLabels.forEach { label -> assertEquals("the $label quick key on the dock", 1, countText(label)) }
        }
    }

    @Test
    fun aSessionOnAHostThatDoesNotAnswerDrawsTheMarkInItsMachineBandAndItsDockOffersItsWholeDock() {
        FakeOrreryServer().use { server ->
            serveSession(server, host = SILENT)
            setSession(server)

            composeRule.awaitExactlyOne(hasTestTag(HOST_OFFLINE) and hasAnyAncestor(hasTestTag(MACHINE_BAND)))
            assertEquals(listOf(OrreryTokens.Ink.three), ringColours(hasTestTag(MACHINE_BAND)))
            under(MACHINE_BAND, hasText(OFFLINE_WORDS)).assertCountEquals(1)
            under(MACHINE_BAND, hasContentDescription("stopped")).assertCountEquals(0)

            composeRule.awaitExactlyOne(hasTestTag("dock-tray"))
            assertDockOffers("dock-waits", "dock-interrupt", "dock-more")
        }
    }

    @Test
    fun aSessionOnAHostThatAnswersOffersItsQueueInterruptAndMoreStop() {
        FakeOrreryServer().use { server ->
            serveSession(server, host = SERVING)
            setSession(server)

            composeRule.awaitExactlyOne(hasTestTag("dock-tray"))
            assertEquals(0, countTag(HOST_OFFLINE))
            listOf("composer", "dock-waits", "dock-interrupt", "dock-more").forEach { tag ->
                assertEquals("the $tag on a host that answers", 1, countTag(tag))
            }
        }
    }

    @Test
    fun aPaneOnAHostThatAnswersDrawsNoMarkAndOffersItsBoxQueueAndInterrupt() {
        FakeOrreryServer().use { server ->
            // The pane names no host, so its label, and with it the host's reach, waits for the Host.Status read.
            servePane(server, host = "", unreachable = false)
            setPane(server)

            composeRule.awaitExactlyOne(hasTestTag(MACHINE_BAND) and hasAnyAncestor(hasTestTag("head")))
            composeRule.awaitExactlyOne(hasTestTag("dock-tray"))
            assertEquals(0, countTag(HOST_OFFLINE))
            composeRule.onNodeWithTag(DOCK_WORD).assertTextEquals("working")
            listOf("composer", "dock-interrupt").forEach { tag ->
                assertEquals("the $tag on a host that answers", 1, countTag(tag))
            }
            assertEquals("the Esc quick key on a host that answers", 1, countText("Esc"))
        }
    }

    /** The grey or state colour of each glyph named [word] under the node tagged [tag], on its colour key. */
    private fun glyphColours(tag: String, word: String): List<Color> =
        under(tag, hasContentDescription(word)).fetchSemanticsNodes().mapNotNull { it.config.getOrNull(GlyphColourKey) }

    /** A pane on [host] that the inbox lists, flagged unreachable or not. */
    private fun inboxPane(host: String, unreachable: Boolean): PaneProto =
        PaneProto.newBuilder()
            .setId(PANE_ID)
            .setHost(host)
            .setSession("example-session")
            .setWindow(1)
            .setPane(2)
            .setCwd("/home/user/lighthouse")
            .setCommand("claude")
            .setClaudeSession("synthetic-claude")
            .setOrreryId(CONVO_ID)
            .setState("working")
            .setLabel("Lamp dimmer")
            .setChanged(NOW - 120)
            .setSeen(0L)
            .setUnreachable(unreachable)
            .build()

    /** A headless session on [host] the inbox lists, still working so the inbox keeps it in view. */
    private fun inboxSession(host: String): HeadlessSession =
        HeadlessSession.newBuilder()
            .setId(SESSION_ID)
            .setDir("/home/user/lighthouse")
            .setLabel("Lamp dimmer")
            .setState("working")
            .setChanged(NOW - 120)
            .setSeen(0L)
            .setHost(host)
            .build()

    /**
     * The inbox's reads, served from the fake server: an unreachable pane and a headless session on [SILENT], and the
     * host status that says [SILENT] does not answer. The lists the inbox reads with no rows answer empty.
     */
    private fun serveInbox(server: FakeOrreryServer) {
        server.respond(HOST_STATUS, hostStatus())
        server.respond(PANES_LIST, PanesListResponse.newBuilder().addPanes(inboxPane(SILENT, unreachable = true)).build())
        server.respond(LIST_HEADLESS, ListHeadlessResponse.newBuilder().addSessions(inboxSession(SILENT)).build())
        server.respond(SESSIONS_LIST, ListResponse.getDefaultInstance())
    }

    /** Mounts the inbox, as the home page draws it, on a client of [server]. */
    private fun setInbox(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                PaneListScreen(
                    client = client,
                    onOpenPane = {},
                    onStartedSession = {},
                    onOpenSettings = {},
                    now = { NOW },
                )
            }
        }
    }

    @Test
    fun theInboxRowsOnAHostThatDoesNotAnswerDrawTheGreyRingAndTheWordNeverStopped() {
        FakeOrreryServer().use { server ->
            serveInbox(server)
            setInbox(server)

            // The session's reach comes from Host/Status, independently of the pane list.
            // A pane and a session each carry the offline state glyph in the grey ink, and never a stopped one.
            listOf(INBOX_PANE_ROW, INBOX_SESSION_ROW).forEach { row ->
                composeRule.awaitExactlyOne(hasTestTag(row))
                composeRule.awaitUntil("the offline glyph appears under $row") {
                    under(row, hasContentDescription(OFFLINE)).fetchSemanticsNodes().isNotEmpty()
                }
                assertEquals("$row glyph colour", listOf(OrreryTokens.Ink.three), glyphColours(row, OFFLINE))
                under(row, hasContentDescription("stopped")).assertCountEquals(0)
                under(row, hasText(OFFLINE_WORDS)).assertCountEquals(1)
            }
        }
    }
}
