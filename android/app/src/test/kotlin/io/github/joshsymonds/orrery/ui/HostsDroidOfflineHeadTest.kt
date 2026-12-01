package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsHistoryResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

// The conversation head, the epic's title row and a step's title row say a host's presence in words: an offline host with
// when it was last heard, and a quiet host 'last heard <age>'. Invented hosts, a fake clock NOW, and checks read semantics
// only, never pixels.
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class HostsDroidOfflineHeadTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val PANE_STREAM = "/orrery.v1.Panes/WatchConversation"
        const val PANE_CONVERSATION = "/orrery.v1.Panes/Conversation"
        const val PANE_SEEN = "/orrery.v1.Panes/MarkSeen"
        const val SESSION_STREAM = "/orrery.v1.Sessions/WatchConversation"
        const val EPICS_GET = "/orrery.v1.Epics/Get"
        const val EPICS_HISTORY = "/orrery.v1.Epics/History"
        const val PANE_ID = "%9"
        const val SESSION_ID = "0123456789abcdef0123456789abcdef"
        const val EPIC_ID = "lighthouse/quiet-epic"
        const val STEP_LABEL = "synthetic step"
        const val GOAL = "synthetic goal text"
        const val HEAD = "head"
        const val OFFLINE = "host-offline"
        const val QUIET = "host-heard"

        // Invented hosts. The serving host answers now; the second is the host each screen runs on.
        const val SERVING = "example-serving"
        const val REMOTE = "example-remote"

        const val OFFLINE_AGO_THREE_MINUTES = "offline · last heard 3 min ago"
        const val QUIET_AGO_THIRTY_SECONDS = "last heard 30 s ago"
    }

    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    /** The Host.Status the server answers: the serving host, which answers, and [REMOTE], last heard at [remoteHeard]. */
    private fun hostStatus(remoteHeard: Long): HostStatusResponse =
        HostStatusResponse.newBuilder()
            .setHost(SERVING)
            .addHosts(hostEntry(SERVING, heard = NOW))
            .addHosts(hostEntry(REMOTE, heard = remoteHeard))
            .build()

    private fun hostEntry(name: String, heard: Long): HostEntryProto =
        HostEntryProto.newBuilder()
            .setName(name)
            .setLoadPercent(12.0)
            .setMemoryPercent(40.0)
            .setReachable(true)
            .setHeard(heard)
            .build()

    /** One working pane on [REMOTE], whose stream gives up so the screen polls it, and whose conversation is read. */
    private fun servePane(server: FakeOrreryServer, remoteHeard: Long) {
        server.route(PANE_STREAM) {
            Reply.Stream(emptyList(), StreamEnd.Error(Code.NOT_FOUND, "synthetic pane has no stream"))
        }
        server.respond(
            PANES_LIST,
            PanesListResponse.newBuilder()
                .addPanes(
                    PaneProto.newBuilder()
                        .setId(PANE_ID)
                        .setHost(REMOTE)
                        .setSession("example-session")
                        .setWindow(1)
                        .setPane(2)
                        .setCwd("/home/user/lighthouse")
                        .setCommand("claude")
                        .setState("working")
                        .setLabel("Lamp dimmer")
                        .setChanged(NOW - 120)
                        .setSeen(NOW - 60)
                        .build(),
                )
                .build(),
        )
        server.respond(
            PANE_CONVERSATION,
            ConversationResponse.newBuilder()
                .setOrigin("synthetic origin")
                .setGoal(GOAL)
                .addItems(ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply").build())
                .build(),
        )
        server.respond(PANE_SEEN, MarkSeenResponse.getDefaultInstance())
        server.respond(HOST_STATUS, hostStatus(remoteHeard))
    }

    /** Mounts the pane screen of [PANE_ID] on the fixed clock, its host named by the list it reads. */
    private fun setPane(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                PaneScreen(PANE_ID, host = "", client = client, clock = { NOW })
            }
        }
    }

    /** One working headless session on [REMOTE], whose first delta holds its state, then a stream that stays open. */
    private fun serveSession(server: FakeOrreryServer, remoteHeard: Long) {
        val state = ConversationState.newBuilder()
            .setOrigin("synthetic origin")
            .setGoal(GOAL)
            .setSession(
                HeadlessSession.newBuilder()
                    .setId(SESSION_ID)
                    .setDir("/home/user/lighthouse")
                    .setLabel("Lamp dimmer")
                    .setState("working")
                    .setChanged(NOW - 120)
                    .setSeen(NOW - 60)
                    .setHost(REMOTE),
            )
            .build()
        val delta = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(1L)
            .addItems(ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply").build())
            .setState(state)
            .build()
        val requests = AtomicInteger()
        server.route(SESSION_STREAM) {
            if (requests.getAndIncrement() == 0) {
                Reply.Stream(listOf(delta), StreamEnd.Open)
            } else {
                Reply.Stream(emptyList(), StreamEnd.Open)
            }
        }
        server.respond(HOST_STATUS, hostStatus(remoteHeard))
    }

    /** Mounts the headless session screen of [SESSION_ID] on the fixed clock. */
    private fun setSession(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                SessionScreen(SESSION_ID, client, clock = { NOW })
            }
        }
    }

    /** A step's session on [REMOTE] whose stream opens with no delta, and the Host.Status read its title row waits for. */
    private fun serveStep(server: FakeOrreryServer, remoteHeard: Long) {
        server.route(SESSION_STREAM) { Reply.Stream(emptyList(), StreamEnd.Open) }
        server.respond(HOST_STATUS, hostStatus(remoteHeard))
    }

    /** The running step screen of a step on [REMOTE], which names its host itself, so its title row draws that host. */
    private fun setStep(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                SessionScreen(
                    SESSION_ID,
                    client,
                    step = StepMode(held = false, label = STEP_LABEL, host = REMOTE),
                    clock = { NOW },
                )
            }
        }
    }

    /** A live epic on [REMOTE] with no steps, so its title row is the host's only label on the screen. */
    private fun serveEpic(server: FakeOrreryServer, remoteHeard: Long) {
        val epic = EpicsGetResponse.newBuilder()
            .setEpic(
                Epic.newBuilder()
                    .setId(EPIC_ID)
                    .setRepository("lighthouse")
                    .setSlug("quiet-epic")
                    .setChanged(NOW - 30)
                    .setLive(true)
                    .setSource("orreryd")
                    .setHost(REMOTE),
            )
            .build()
        server.respond(EPICS_GET, epic)
        server.respond(EPICS_HISTORY, EpicsHistoryResponse.getDefaultInstance())
        server.respond(HOST_STATUS, hostStatus(remoteHeard))
    }

    /** Mounts the epic screen of [EPIC_ID] on the fixed clock. */
    private fun setEpic(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                EpicScreen(
                    client = client,
                    epicId = EPIC_ID,
                    onBack = {},
                    onOpenStep = {},
                    onOpenContract = {},
                    onTalk = {},
                    listedSteerer = { null },
                    now = { NOW },
                )
            }
        }
    }

    @Test
    fun aPaneHeadOnAHostHeardThreeMinutesAgoDrawsOfflineWithWhenItWasLastHeard() {
        FakeOrreryServer().use { server ->
            servePane(server, remoteHeard = NOW - 180)
            setPane(server)

            composeRule.awaitExactlyOne(hasTestTag(OFFLINE) and hasAnyAncestor(hasTestTag(HEAD)))
            composeRule.onNode(hasTestTag(OFFLINE) and hasAnyAncestor(hasTestTag(HEAD)))
                .assertTextEquals(OFFLINE_AGO_THREE_MINUTES)
            composeRule.onAllNodesWithTag(QUIET).assertCountEquals(0)
        }
    }

    @Test
    fun aHeadlessSessionHeadOnAHostHeardThreeMinutesAgoDrawsOfflineWithWhenItWasLastHeard() {
        FakeOrreryServer().use { server ->
            serveSession(server, remoteHeard = NOW - 180)
            setSession(server)

            composeRule.awaitExactlyOne(hasTestTag(OFFLINE) and hasAnyAncestor(hasTestTag(HEAD)))
            composeRule.onNode(hasTestTag(OFFLINE) and hasAnyAncestor(hasTestTag(HEAD)))
                .assertTextEquals(OFFLINE_AGO_THREE_MINUTES)
        }
    }

    @Test
    fun anEpicTitleRowOnAHostHeardThreeMinutesAgoDrawsOfflineWithWhenItWasLastHeard() {
        FakeOrreryServer().use { server ->
            serveEpic(server, remoteHeard = NOW - 180)
            setEpic(server)

            composeRule.awaitExactlyOne(hasTestTag(OFFLINE))
            composeRule.onNodeWithTag(OFFLINE).assertTextEquals(OFFLINE_AGO_THREE_MINUTES)
        }
    }

    @Test
    fun aStepTitleRowOnAHostHeardThreeMinutesAgoDrawsOfflineWithWhenItWasLastHeard() {
        FakeOrreryServer().use { server ->
            serveStep(server, remoteHeard = NOW - 180)
            setStep(server)

            composeRule.awaitExactlyOne(hasTestTag(OFFLINE))
            composeRule.onNodeWithTag(OFFLINE).assertTextEquals(OFFLINE_AGO_THREE_MINUTES)
        }
    }

    @Test
    fun aPaneHeadOnAHostHeardThirtySecondsAgoDrawsLastHeardAndNoOfflineMark() {
        FakeOrreryServer().use { server ->
            servePane(server, remoteHeard = NOW - 30)
            setPane(server)

            composeRule.awaitExactlyOne(hasTestTag(QUIET) and hasAnyAncestor(hasTestTag(HEAD)))
            composeRule.onNode(hasTestTag(QUIET) and hasAnyAncestor(hasTestTag(HEAD)))
                .assertTextEquals(QUIET_AGO_THIRTY_SECONDS)
            composeRule.onAllNodesWithTag(OFFLINE).assertCountEquals(0)
        }
    }
}
