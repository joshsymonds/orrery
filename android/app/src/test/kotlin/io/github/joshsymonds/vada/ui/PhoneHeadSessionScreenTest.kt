package io.github.joshsymonds.vada.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToIndex
import androidx.compose.ui.test.performSemanticsAction
import com.google.protobuf.MessageLite
import io.github.joshsymonds.vada.api.FakeVadaServer
import io.github.joshsymonds.vada.api.VadaClient
import io.github.joshsymonds.vada.api.Reply
import io.github.joshsymonds.vada.api.StreamEnd
import io.github.joshsymonds.vada.awaitExactlyOne
import io.github.joshsymonds.vada.gen.vada.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.vada.gen.vada.v1.ConversationState
import io.github.joshsymonds.vada.gen.vada.v1.HeadlessSession
import io.github.joshsymonds.vada.gen.vada.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.vada.gen.vada.v1.HostStat as HostStatProto
import io.github.joshsymonds.vada.gen.vada.v1.HostStatusResponse
import io.github.joshsymonds.vada.gen.vada.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.vada.mainThreadAndroidComposeRule
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val SESSION_ID = "0123456789abcdef0123456789abcdef"
private const val WATCH_PATH = "/vada.v1.Sessions/WatchConversation"
private const val FIXTURE_CHANGED = 4102444800L
private const val FIXTURE_SEEN = 4102444900L
private const val REPLY_COUNT = 40
private const val CONVERSATION_LIST_TAG = "conversation-list"
private const val HEAD_TAG = "head"
private const val HEAD_MORE_TAG = "head-more"
private const val MENU_HIDE_TAG = "head-menu-hide"
private const val MENU_SHOW_TAG = "head-menu-show"
private const val MACHINE_TAG = "machine-band"
private const val HOST_PATH = "/vada.v1.Host/Status"
private const val SERVING_HOST = "example-host"
private const val TITLE_TAG = "head-title"
private const val HOST_LABEL_TAG = "host-label"

@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1000dp")
class PhoneHeadSessionScreenTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private fun stateOf(state: String, putOff: Boolean = false): ConversationState =
        ConversationState.newBuilder()
            .setOrigin("synthetic origin")
            .setSession(
                HeadlessSession.newBuilder()
                    .setId(SESSION_ID)
                    .setDir("/home/user/tidepool")
                    .setLabel("Tide table cache warm-up")
                    .setState(state)
                    .setChanged(FIXTURE_CHANGED)
                    .setSeen(FIXTURE_SEEN)
                    .setPutOff(putOff),
            )
            .build()

    /** The session's first delta: [REPLY_COUNT] replies in [state]. */
    private fun fullDelta(state: String = "done", putOff: Boolean = false): SessionsWatchConversationResponse =
        SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(1L)
            .addAllItems((1..REPLY_COUNT).map { ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply $it").build() })
            .setState(stateOf(state, putOff))
            .build()

    private fun streamOf(vararg messages: MessageLite): Reply.Stream = Reply.Stream(messages.toList(), StreamEnd.Open)

    /**
     * Scripts the watch stream as a session's streams come: the first request gets the first stream, each later request
     * the next, and a request past the script gets an empty stream that stays open. A fresh screen starts a new stream.
     */
    private fun serveStreams(server: FakeVadaServer, vararg streams: Reply) {
        val requests = AtomicInteger()
        server.route(WATCH_PATH) {
            val index = requests.getAndIncrement()
            if (index < streams.size) streams[index] else Reply.Stream(emptyList(), StreamEnd.Open)
        }
    }

    /** The screen's instance, which a restart replaces; the device's hidden choice outlives it. */
    private val screenInstance = mutableIntStateOf(0)

    private fun setScreen(server: FakeVadaServer) {
        val client = VadaClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                key(screenInstance.intValue) { SessionScreen(SESSION_ID, client) }
            }
        }
    }

    /** Starts a fresh screen instance, as a restart does, over the same device store. */
    private fun restartScreen() {
        composeRule.runOnUiThread { screenInstance.intValue++ }
        composeRule.waitForIdle()
    }

    @Test
    fun goalUsesOnlyATitleButtonUntilOpenedAndLeavesWhenCleared() {
        FakeVadaServer().use { server ->
            val delta = fullDelta().toBuilder()
            val session = delta.state.session.toBuilder()
                .setGoalSummary("Goal · active\nCheck the parser")
                .addGoalHistory("Started").addGoalActions("pause").addGoalActions("cancel")
            delta.setState(delta.state.toBuilder().setSession(session))
            serveStreams(server, streamOf(delta.build()), streamOf(fullDelta()))
            setScreen(server)
            awaitNewestReply()
            composeRule.onNodeWithText("Check the parser").assertDoesNotExist()
            composeRule.onNodeWithTag("head-goal").assert(hasAnyAncestor(hasTestTag(TITLE_TAG))).performClick()
            composeRule.onNodeWithText("Check the parser").assertIsDisplayed()
            composeRule.onNodeWithText("Cancel goal").assertIsDisplayed()
            composeRule.onNodeWithText("Started").assertDoesNotExist()
            composeRule.onNodeWithText("Recent history").performSemanticsAction(SemanticsActions.OnClick)
            composeRule.onNodeWithText("Started").performScrollTo().assertIsDisplayed()
            restartScreen()
            awaitNewestReply()
            composeRule.onNodeWithTag("head-goal").assertDoesNotExist()
            composeRule.onNodeWithTag("goal-title").assertDoesNotExist()
        }
    }

    private fun stateIs(state: String) = SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, state)

    private fun awaitNewestReply() {
        composeRule.awaitExactlyOne(hasText("synthetic reply $REPLY_COUNT"))
    }

    private fun scrollToOldest() {
        composeRule.onNodeWithTag(CONVERSATION_LIST_TAG).performScrollToIndex(0)
        composeRule.waitForIdle()
    }

    private fun scrollToNewest() {
        composeRule.onNodeWithTag(CONVERSATION_LIST_TAG).performScrollToIndex(REPLY_COUNT - 1)
        composeRule.waitForIdle()
    }

    private fun chooseFromMore(tag: String) {
        composeRule.onNodeWithTag(HEAD_MORE_TAG).performClick()
        composeRule.onNodeWithTag(tag).performClick()
        composeRule.waitForIdle()
    }

    // Nothing under the title row names what waits on the owner (D9), open or folded: no ask lines, no badges.
    private fun assertNothingAsksInTheHead() {
        listOf("band", "band-hide", "compact-head", "compact-asking").forEach { gone ->
            composeRule.onAllNodesWithTag(gone, useUnmergedTree = true).assertCountEquals(0)
        }
    }

    // Round 8 (D7, audit 1 H6 and H7): the serving host is the machine's band under the title row, with its meters, where
    // it was the title row's label; the title row names no host while the band is drawn.
    @Test
    fun theServingHostIsTheMachinesBand() {
        FakeVadaServer().use { server ->
            serveStreams(server, streamOf(fullDelta()))
            server.respond(
                HOST_PATH,
                HostStatusResponse.newBuilder()
                    .setHost(SERVING_HOST)
                    .addHosts(
                        HostEntryProto.newBuilder()
                            .setName(SERVING_HOST)
                            .setReachable(true)
                            .addStats(HostStatProto.newBuilder().setLabel("cpu").setValue("12%").setPercent(12.0).setLevel("ok")),
                    )
                    .build(),
            )
            setScreen(server)
            awaitNewestReply()

            composeRule.awaitExactlyOne(hasTestTag(MACHINE_TAG))
            composeRule.onNode(hasTestTag("meter:cpu") and hasAnyAncestor(hasTestTag(MACHINE_TAG)), useUnmergedTree = true)
                .assertIsDisplayed()
            composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool")
            composeRule.onAllNodesWithTag(HOST_LABEL_TAG, useUnmergedTree = true).assertCountEquals(0)
        }
    }

    @Test
    fun headIsOpenAtTheNewestLine() {
        FakeVadaServer().use { server ->
            val delta = fullDelta()
            val modelled = delta.state.session.toBuilder().setHarness("codex").setModel("example-model")
            serveStreams(server, streamOf(delta.toBuilder().setState(delta.state.toBuilder().setSession(modelled)).build()))
            setScreen(server)
            awaitNewestReply()

            composeRule.onNode(hasText("Codex · example-model") and hasAnyAncestor(hasTestTag(HEAD_TAG))).assertIsDisplayed()
            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("open"))
            assertNothingAsksInTheHead()
        }
    }

    // Round 8 (audit 1 H2): reading older lines folds the head to its title row alone, where round 6 drew a compact line.
    @Test
    fun readingOlderLinesFoldsTheHeadToItsTitleRowAlone() {
        FakeVadaServer().use { server ->
            serveStreams(server, streamOf(fullDelta()))
            setScreen(server)
            awaitNewestReply()

            scrollToOldest()

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("reading"))
            composeRule.onNodeWithTag(TITLE_TAG).assertIsDisplayed()
            composeRule.onAllNodesWithTag(MACHINE_TAG).assertCountEquals(0)
            assertNothingAsksInTheHead()
        }
    }

    @Test
    fun scrollingBackToTheNewestLineOpensTheFoldedHead() {
        FakeVadaServer().use { server ->
            serveStreams(server, streamOf(fullDelta()))
            setScreen(server)
            awaitNewestReply()
            scrollToOldest()
            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("reading"))

            scrollToNewest()

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("open"))
        }
    }

    // Round 8 (audit 1 H2, H5): with the folded line gone, Show the header is More's, as the web's More holds it.
    @Test
    fun showTheHeaderFromMoreOpensTheHeadWhileOlderLinesAreStillRead() {
        FakeVadaServer().use { server ->
            serveStreams(server, streamOf(fullDelta()))
            setScreen(server)
            awaitNewestReply()
            scrollToOldest()
            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("reading"))

            chooseFromMore(MENU_SHOW_TAG)

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("open"))
        }
    }

    @Test
    fun hideFromMoreFoldsTheHeadAndAFreshScreenStaysFoldedUntilMoreShowsIt() {
        FakeVadaServer().use { server ->
            serveStreams(server, streamOf(fullDelta()), streamOf(fullDelta()))
            setScreen(server)
            awaitNewestReply()
            chooseFromMore(MENU_HIDE_TAG)
            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("hidden"))

            restartScreen()
            awaitNewestReply()

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("hidden"))
            assertNothingAsksInTheHead()

            chooseFromMore(MENU_SHOW_TAG)

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("open"))
        }
    }

    // Round 8 (D9, audit 1 H1 and H2): the session's own waiting question reaches the owner in the chat and on the
    // inbox's row; the head does not name it, open or folded.
    @Test
    fun aWaitingSessionIsNotNamedInTheHead() {
        FakeVadaServer().use { server ->
            serveStreams(server, streamOf(fullDelta(state = "waiting")))
            setScreen(server)
            awaitNewestReply()
            assertNothingAsksInTheHead()

            scrollToOldest()

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("reading"))
            assertNothingAsksInTheHead()
        }
    }
}
