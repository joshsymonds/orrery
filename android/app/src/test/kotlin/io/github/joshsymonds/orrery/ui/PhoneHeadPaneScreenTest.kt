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
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToIndex
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicQuestion as EpicQuestionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStat as HostStatProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val PANE_ID = "%3"
private const val PANE_HOST = "example-host"
private const val ORRERY_ID = "synthetic-orrery-id"
private const val PANES_PATH = "/orrery.v1.Panes/List"
private const val CONVERSATION_PATH = "/orrery.v1.Panes/Conversation"
private const val STREAM_PATH = "/orrery.v1.Panes/WatchConversation"
private const val SEEN_PATH = "/orrery.v1.Panes/MarkSeen"
private const val HOST_PATH = "/orrery.v1.Host/Status"
private const val EPICS_LIST_PATH = "/orrery.v1.Epics/List"
private const val EPICS_GET_PATH = "/orrery.v1.Epics/Get"
private const val FIXED_NOW_SECONDS = 1_800_000_000L
private const val FIXTURE_SEEN = 4102444900L
private const val REPLY_COUNT = 40
private const val CONVERSATION_LIST_TAG = "conversation-list"
private const val HEAD_TAG = "head"
private const val HEAD_MORE_TAG = "head-more"
private const val MENU_HIDE_TAG = "head-menu-hide"
private const val MENU_SHOW_TAG = "head-menu-show"
private const val MENU_MACHINE_TAG = "head-menu-machine"
private const val MACHINE_TAG = "machine-band"
private const val ROTA_EPIC = "example-repo/rota-export"
private const val TITLE_TAG = "head-title"
private const val HOST_LABEL_TAG = "host-label"
private const val SYNTHETIC_GOAL = "synthetic goal text"
private const val OTHER_HOST = "other-host"

private val HOST_BODY: HostStatusResponse = HostStatusResponse.newBuilder()
    .setHost(PANE_HOST)
    .addHosts(
        HostEntryProto.newBuilder()
            .setName(PANE_HOST)
            .setReachable(true)
            .addStats(HostStatProto.newBuilder().setLabel("cpu").setValue("12%").setPercent(12.0).setLevel("ok")),
    )
    .build()

@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1000dp")
class PhoneHeadPaneScreenTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private fun paneList(state: String = "done", host: String = PANE_HOST, putOff: Boolean = false): PanesListResponse =
        PanesListResponse.newBuilder()
            .addPanes(
                PaneProto.newBuilder()
                    .setId(PANE_ID)
                    .setHost(host)
                    .setSession("example-session")
                    .setWindow(1)
                    .setPane(2)
                    .setCwd("/home/user/tidepool")
                    .setCommand("claude")
                    .setState(state)
                    .setSummary("Example summary.")
                    .setLabel("Tide table cache warm-up")
                    .setChanged(4102444800L)
                    .setSeen(FIXTURE_SEEN)
                    .setQuestion("")
                    .setQuestionHash("abc123")
                    .setOrreryId(ORRERY_ID)
                    .setPutOff(putOff),
            )
            .build()

    private fun conversationOf(goal: String = "", replies: Int = REPLY_COUNT): ConversationResponse =
        ConversationResponse.newBuilder()
            .setOrigin("synthetic origin")
            .setGoal(goal)
            .addAllItems((1..replies).map { ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply $it").build() })
            .build()

    /** Scripts a pane in [state] with [conversation]. The stream is refused, so the screen polls, as a pane without a stream does. */
    private fun servePane(
        server: FakeOrreryServer,
        state: String = "done",
        host: String = PANE_HOST,
        putOff: Boolean = false,
        conversation: ConversationResponse = conversationOf(),
    ) {
        server.route(STREAM_PATH) {
            Reply.Stream(emptyList(), StreamEnd.Error(Code.NOT_FOUND, "synthetic pane has no stream"))
        }
        server.respond(PANES_PATH, paneList(state, host, putOff))
        server.respond(CONVERSATION_PATH, conversation)
        server.respond(SEEN_PATH, MarkSeenResponse.getDefaultInstance())
    }


    /** The screen's instance, which a restart replaces; the device's hidden choice outlives it. */
    private val screenInstance = mutableIntStateOf(0)

    /** The epics the screen opened full-screen, which a work link never does: it opens the phone sheet. */
    private val opened = mutableListOf<String>()

    private fun setScreen(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                key(screenInstance.intValue) {
                    PaneScreen(PANE_ID, host = "", client = client, clock = { FIXED_NOW_SECONDS }, onOpenEpic = { opened += it })
                }
            }
        }
    }

    /** Starts a fresh screen instance, as a restart does, over the same device store. */
    private fun restartScreen() {
        composeRule.runOnUiThread { screenInstance.intValue++ }
        composeRule.waitForIdle()
    }

    /** One steered epic, rota-export, whose one open question asks; its id is what the pane's orreryId steers. */
    private fun serveAskingEpic(server: FakeOrreryServer) {
        val epic = Epic.newBuilder()
            .setId(ROTA_EPIC)
            .setRepository("example-repo")
            .setSlug("rota-export")
            .setLive(true)
            .setSteering(ORRERY_ID)
        server.respond(EPICS_LIST_PATH, EpicsListResponse.newBuilder().addEpics(epic).build())
        server.respond(
            EPICS_GET_PATH,
            EpicsGetResponse.newBuilder()
                .setEpic(epic)
                .addQuestions(EpicQuestionProto.newBuilder().setId("Q1").setText("Bump the embedded tz database?"))
                .build(),
        )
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

    @Test
    fun headIsOpenAtTheNewestLine() {
        FakeOrreryServer().use { server ->
            servePane(server)
            setScreen(server)
            awaitNewestReply()

            composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("open"))
            assertNothingAsksInTheHead()
        }
    }

    // Round 8 (audit 1 H2): reading older lines folds the head to its title row alone, where round 6 drew a compact line.
    @Test
    fun readingOlderLinesFoldsTheHeadToItsTitleRowAlone() {
        FakeOrreryServer().use { server ->
            servePane(server, conversation = conversationOf(goal = SYNTHETIC_GOAL))
            server.respond(HOST_PATH, HOST_BODY)
            setScreen(server)
            awaitNewestReply()
            composeRule.awaitExactlyOne(hasTestTag(MACHINE_TAG))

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
            servePane(server)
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
        FakeOrreryServer().use { server ->
            servePane(server)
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
            servePane(server)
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

    // Round 8 (D9, audit 1 H1 and H2): a steered epic that asks, and the pane's own waiting question, reach him in the chat
    // and on the inbox's row; the head names neither, open or folded. The epic stays the conversation's work link.
    @Test
    fun anAskingSteeredEpicAndAWaitingPaneAreNotNamedInTheHead() {
        FakeOrreryServer().use { server ->
            servePane(server, state = "waiting")
            serveAskingEpic(server)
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
            servePane(server)
            serveAskingEpic(server)
            setScreen(server)
            awaitNewestReply()
            composeRule.awaitExactlyOne(hasTestTag("work-link:epic:$ROTA_EPIC"))

            composeRule.onNodeWithTag("work-link:epic:$ROTA_EPIC").performClick()
            composeRule.waitForIdle()

            composeRule.onNodeWithTag(SHEET_BODY_TAG_PREFIX + "epic:$ROTA_EPIC").assertExists()
            assertEquals(emptyList<String>(), opened)
        }
    }

    /** Waits until the screen has read its host twice, so the first read has landed. The reads run in order each poll. */
    private fun awaitHostReadLanded(server: FakeOrreryServer) {
        composeRule.awaitUntil("the host is read twice") { server.requests.count { it.rawPath == HOST_PATH } >= 2 }
    }

    // Round 8 (D7, audit 1 H6 and H7): the serving host's machine is the band under the title row, with its meters, and the
    // title row names no host while the band names the machine.
    @Test
    fun theLocalHostIsTheMachinesBandAndTheTitleRowNamesNoHost() {
        FakeOrreryServer().use { server ->
            servePane(server)
            server.respond(HOST_PATH, HOST_BODY)
            setScreen(server)
            awaitNewestReply()
            awaitHostReadLanded(server)

            composeRule.awaitExactlyOne(hasTestTag(MACHINE_TAG))
            composeRule.onNode(hasTestTag("meter:cpu") and hasAnyAncestor(hasTestTag(MACHINE_TAG)), useUnmergedTree = true)
                .assertIsDisplayed()
            composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool")
            composeRule.onAllNodesWithTag(HOST_LABEL_TAG, useUnmergedTree = true).assertCountEquals(0)
        }
    }

    // Another host the status does not list has no meters to draw: its band is the word machine alone, as the web draws it.
    @Test
    fun anotherHostTheStatusDoesNotListHasABandWithNoMeters() {
        FakeOrreryServer().use { server ->
            servePane(server, host = OTHER_HOST)
            server.respond(HOST_PATH, HOST_BODY)
            setScreen(server)
            awaitNewestReply()
            awaitHostReadLanded(server)

            composeRule.awaitExactlyOne(hasTestTag(MACHINE_TAG))
            composeRule.onAllNodesWithTag("meter:cpu", useUnmergedTree = true).assertCountEquals(0)
            composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool")
        }
    }

    // Round 8 (audit 1 H5): Hide the machine is More's, kept on the device as the header's hide is; the host is then named
    // after the project.
    @Test
    fun hideTheMachineFromMoreDropsTheBandAndAFreshScreenKeepsItHidden() {
        FakeOrreryServer().use { server ->
            servePane(server)
            server.respond(HOST_PATH, HOST_BODY)
            setScreen(server)
            awaitNewestReply()
            composeRule.awaitExactlyOne(hasTestTag(MACHINE_TAG))

            chooseFromMore(MENU_MACHINE_TAG)

            composeRule.onAllNodesWithTag(MACHINE_TAG).assertCountEquals(0)
            composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool · on $PANE_HOST")

            restartScreen()
            awaitNewestReply()
            awaitHostReadLanded(server)

            composeRule.onAllNodesWithTag(MACHINE_TAG).assertCountEquals(0)
            composeRule.onNodeWithTag(HEAD_MORE_TAG).performClick()
            composeRule.onNodeWithTag(MENU_MACHINE_TAG).assertTextEquals("Show the machine")
        }
    }
}
