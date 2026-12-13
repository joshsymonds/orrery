package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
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
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToIndex
import com.google.protobuf.MessageLite
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicQuestion as EpicQuestionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStat as HostStatProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private const val SESSION_ID = "0123456789abcdef0123456789abcdef"
private const val WATCH_PATH = "/orrery.v1.Sessions/WatchConversation"
private const val EPICS_LIST_PATH = "/orrery.v1.Epics/List"
private const val EPICS_GET_PATH = "/orrery.v1.Epics/Get"
private const val FIXTURE_CHANGED = 4102444800L
private const val FIXTURE_SEEN = 4102444900L
private const val REPLY_COUNT = 40
private const val SYNTHETIC_GOAL = "synthetic goal text"
private const val CONVERSATION_LIST_TAG = "conversation-list"
private const val HEAD_TAG = "head"
private const val HEAD_MORE_TAG = "head-more"
private const val MENU_HIDE_TAG = "head-menu-hide"
private const val MENU_SHOW_TAG = "head-menu-show"
private const val MACHINE_TAG = "machine-band"
private const val ROTA_EPIC = "example-repo/rota-export"
private const val COMPOSER_TAG = "composer"
private const val HOST_PATH = "/orrery.v1.Host/Status"
private const val SERVING_HOST = "example-host"
private const val TITLE_TAG = "head-title"
private const val HOST_LABEL_TAG = "host-label"

@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1000dp")
class PhoneHeadSessionScreenTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private fun stateOf(state: String, goal: String = "", putOff: Boolean = false): ConversationState =
        ConversationState.newBuilder()
            .setOrigin("synthetic origin")
            .setGoal(goal)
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

    /** The session's first delta: [REPLY_COUNT] replies in [state] with [goal]. */
    private fun fullDelta(state: String = "done", goal: String = "", putOff: Boolean = false): SessionsWatchConversationResponse =
        SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(1L)
            .addAllItems((1..REPLY_COUNT).map { ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply $it").build() })
            .setState(stateOf(state, goal, putOff))
            .build()

    private fun streamOf(vararg messages: MessageLite): Reply.Stream = Reply.Stream(messages.toList(), StreamEnd.Open)

    /**
     * Scripts the watch stream as a session's streams come: the first request gets the first stream, each later request
     * the next, and a request past the script gets an empty stream that stays open. A fresh screen starts a new stream.
     */
    private fun serveStreams(server: FakeOrreryServer, vararg streams: Reply) {
        val requests = AtomicInteger()
        server.route(WATCH_PATH) {
            val index = requests.getAndIncrement()
            if (index < streams.size) streams[index] else Reply.Stream(emptyList(), StreamEnd.Open)
        }
    }

    /** One steered epic, rota-export, whose one open question [question] asks; the session id steers it. */
    private fun serveAskingEpic(server: FakeOrreryServer, question: String = "Bump the embedded tz database?") {
        val epic = Epic.newBuilder()
            .setId(ROTA_EPIC)
            .setRepository("example-repo")
            .setSlug("rota-export")
            .setLive(true)
            .setSteering(SESSION_ID)
        server.respond(EPICS_LIST_PATH, EpicsListResponse.newBuilder().addEpics(epic).build())
        server.respond(
            EPICS_GET_PATH,
            EpicsGetResponse.newBuilder()
                .setEpic(epic)
                .addQuestions(EpicQuestionProto.newBuilder().setId("Q1").setText(question))
                .build(),
        )
    }

    /** The screen's instance, which a restart replaces; the device's hidden choice outlives it. */
    private val screenInstance = mutableIntStateOf(0)

    /** The epics the screen opened full-screen, which a work link never does: it opens the phone sheet. */
    private val opened = mutableListOf<String>()

    private fun setScreen(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                key(screenInstance.intValue) { SessionScreen(SESSION_ID, client, onOpenEpic = { opened += it }) }
            }
        }
    }

    /** Starts a fresh screen instance, as a restart does, over the same device store. */
    private fun restartScreen() {
        composeRule.runOnUiThread { screenInstance.intValue++ }
        composeRule.waitForIdle()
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

    // Nothing under the title row names what waits on the owner (D9), open or folded: no goal, no ask lines, no badges.
    private fun assertNothingAsksInTheHead() {
        listOf("band", "band-goal", "band-hide", "compact-head", "compact-asking").forEach { gone ->
            composeRule.onAllNodesWithTag(gone, useUnmergedTree = true).assertCountEquals(0)
        }
    }

    // Round 8 (D7, audit 1 H6 and H7): the serving host is the machine's band under the title row, with its meters, where
    // it was the title row's label; the title row names no host while the band is drawn.
    @Test
    fun theServingHostIsTheMachinesBand() {
        FakeOrreryServer().use { server ->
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
        FakeOrreryServer().use { server ->
            val delta = fullDelta()
            val director = delta.state.session.toBuilder().setHarness("codex").setModel("example-director")
            serveStreams(server, streamOf(delta.toBuilder().setState(delta.state.toBuilder().setSession(director)).build()))
            setScreen(server)
            awaitNewestReply()

            composeRule.onNode(hasText("Codex · example-director") and hasAnyAncestor(hasTestTag(HEAD_TAG))).assertIsDisplayed()
            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("open"))
            assertNothingAsksInTheHead()
        }
    }

    // Round 8 (audit 1 H2): reading older lines folds the head to its title row alone, where round 6 drew a compact line.
    @Test
    fun readingOlderLinesFoldsTheHeadToItsTitleRowAlone() {
        FakeOrreryServer().use { server ->
            serveStreams(server, streamOf(fullDelta(goal = SYNTHETIC_GOAL)))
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
        FakeOrreryServer().use { server ->
            serveStreams(server, streamOf(fullDelta()))
            setScreen(server)
            awaitNewestReply()
            scrollToOldest()
            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("reading"))

            scrollToNewest()

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("open"))
        }
    }

    // A steered epic's long question once grew the band; it is now in the chat, and the head draws its work link alone, so
    // the composer stays on screen.
    @Test
    @Config(sdk = [35], qualifiers = "w411dp-h891dp")
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun aSteeredEpicsLongQuestionLeavesTheComposerOnScreen() {
        FakeOrreryServer().use { server ->
            serveAskingEpic(server, question = "Which of these should the export keep? ".repeat(200))
            serveStreams(server, streamOf(fullDelta(state = "waiting", goal = SYNTHETIC_GOAL)))
            setScreen(server)
            composeRule.awaitExactlyOne(hasTestTag("work-link:epic:$ROTA_EPIC"))

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("open"))
            composeRule.onNodeWithTag(COMPOSER_TAG).assertIsDisplayed()
            assertNothingAsksInTheHead()
        }
    }

    // Round 8 (audit 1 H2, H5): with the folded line gone, Show the header is More's, as the web's More holds it.
    @Test
    fun showTheHeaderFromMoreOpensTheHeadWhileOlderLinesAreStillRead() {
        FakeOrreryServer().use { server ->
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
        FakeOrreryServer().use { server ->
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

    // Round 8 (D9, audit 1 H1 and H2): a steered epic that asks, and the session's own waiting question, reach him in the
    // chat and on the inbox's row; the head names neither, open or folded. The epic stays the conversation's work link.
    @Test
    fun anAskingSteeredEpicAndAWaitingSessionAreNotNamedInTheHead() {
        FakeOrreryServer().use { server ->
            serveAskingEpic(server)
            serveStreams(server, streamOf(fullDelta(state = "waiting")))
            setScreen(server)
            awaitNewestReply()
            composeRule.awaitExactlyOne(hasTestTag("work-link:epic:$ROTA_EPIC"))
            assertNothingAsksInTheHead()

            scrollToOldest()

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("reading"))
            composeRule.onNodeWithTag("work-link:epic:$ROTA_EPIC").assertIsDisplayed()
            assertNothingAsksInTheHead()
        }
    }

    // A steered epic's way in from the head is its work link, which opens it as the phone sheet over the chat (D9); the
    // band line that opened its page full-screen is gone.
    @Test
    fun tappingASteeredEpicsWorkLinkOpensItAsTheSheet() {
        FakeOrreryServer().use { server ->
            serveAskingEpic(server)
            serveStreams(server, streamOf(fullDelta()))
            setScreen(server)
            awaitNewestReply()
            composeRule.awaitExactlyOne(hasTestTag("work-link:epic:$ROTA_EPIC"))

            composeRule.onNodeWithTag("work-link:epic:$ROTA_EPIC").performClick()
            composeRule.waitForIdle()

            composeRule.onNodeWithTag(SHEET_BODY_TAG_PREFIX + "epic:$ROTA_EPIC").assertExists()
            assertEquals(emptyList<String>(), opened)
        }
    }

    // Round 8 (D9, 2026-11-26): the goal went with the subject band, so the head draws it nowhere, and the dock does not.
    @Test
    fun theGoalIsDrawnNowhereInTheHeadOrTheDock() {
        FakeOrreryServer().use { server ->
            serveStreams(server, streamOf(fullDelta(goal = SYNTHETIC_GOAL)))
            setScreen(server)
            awaitNewestReply()

            composeRule.onAllNodesWithText(SYNTHETIC_GOAL, useUnmergedTree = true).assertCountEquals(0)
            composeRule.onNodeWithTag(COMPOSER_TAG).assertIsDisplayed()
        }
    }
}
