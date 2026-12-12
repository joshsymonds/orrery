package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performScrollToIndex
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicQuestion as EpicQuestionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicSession as EpicSessionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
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
private const val EPICS_LIST_PATH = "/orrery.v1.Epics/List"
private const val EPICS_GET_PATH = "/orrery.v1.Epics/Get"
private const val FIXED_NOW_SECONDS = 1_800_000_000L
private const val FIXTURE_SEEN = 4102444900L
private const val REPLY_COUNT = 40
private const val SYNTHETIC_GOAL = "synthetic goal text"
private const val DOCK_STATE_TAG = "dock-state"
private const val CONVERSATION_LIST_TAG = "conversation-list"
private const val EPIC_REPOSITORY = "example-repo"
private const val CREATED_EPIC = "example-repo/rota-export"
private const val STEERED_EPIC = "example-repo/tide-bake"
private const val OTHER_CONVERSATION = "synthetic-other-conversation"

/** The head of a pane's conversation against what the server serves: what it no longer draws, and what it links. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1000dp")
class HeadSteeredScreenTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private fun paneList(state: String): PanesListResponse =
        PanesListResponse.newBuilder()
            .addPanes(
                PaneProto.newBuilder()
                    .setId(PANE_ID)
                    .setHost(PANE_HOST)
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
                    .setOrreryId(ORRERY_ID),
            )
            .build()

    private fun conversationOf(goal: String): ConversationResponse =
        ConversationResponse.newBuilder()
            .setOrigin("synthetic origin")
            .setGoal(goal)
            .addAllItems((1..REPLY_COUNT).map { ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply $it").build() })
            .build()

    /** Scripts a pane in [state] with [conversation]. The stream is refused, so the screen polls, as a pane without a stream does. */
    private fun servePane(server: FakeOrreryServer, state: String, conversation: ConversationResponse) {
        server.route(STREAM_PATH) {
            Reply.Stream(emptyList(), StreamEnd.Error(Code.NOT_FOUND, "synthetic pane has no stream"))
        }
        server.respond(PANES_PATH, paneList(state))
        server.respond(CONVERSATION_PATH, conversation)
        server.respond(SEEN_PATH, MarkSeenResponse.getDefaultInstance())
    }

    private fun setScreen(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                PaneScreen(PANE_ID, host = "", client = client, clock = { FIXED_NOW_SECONDS })
            }
        }
    }

    private fun epic(id: String, steering: String): Epic =
        Epic.newBuilder()
            .setId(id)
            .setRepository(EPIC_REPOSITORY)
            .setSlug(id.substringAfter('/'))
            .setLive(true)
            .setSteering(steering)
            .build()

    /**
     * Lists two live epics: one another conversation steers, which this pane created, and one this pane steers. Each Get
     * answers its own detail, and the created epic's detail names this pane as the session that created it.
     */
    private fun serveEpics(server: FakeOrreryServer) {
        val created = epic(CREATED_EPIC, steering = OTHER_CONVERSATION)
        val steered = epic(STEERED_EPIC, steering = ORRERY_ID)
        val details = mapOf(
            CREATED_EPIC to EpicsGetResponse.newBuilder()
                .setEpic(created)
                .addQuestions(EpicQuestionProto.newBuilder().setId("Q1").setText("Bump the embedded tz database?"))
                .addSessions(EpicSessionProto.newBuilder().setId(ORRERY_ID).setCall("change_create").setCreator(true))
                .build(),
            STEERED_EPIC to EpicsGetResponse.newBuilder()
                .setEpic(steered)
                .addQuestions(EpicQuestionProto.newBuilder().setId("Q2").setText("Pin the tz release?"))
                .build(),
        )
        server.respond(EPICS_LIST_PATH, EpicsListResponse.newBuilder().addEpics(created).addEpics(steered).build())
        server.route(EPICS_GET_PATH) { request ->
            Reply.Message(details.getValue(EpicsGetRequest.parseFrom(request.body).id), 0L)
        }
    }

    private fun awaitNewestReply() {
        composeRule.awaitExactlyOne(hasText("synthetic reply $REPLY_COUNT"))
    }

    private fun scrollToOldest() {
        composeRule.onNodeWithTag(CONVERSATION_LIST_TAG).performScrollToIndex(0)
        composeRule.waitForIdle()
    }

    // Round 8 (D9, 2026-11-26): the goal and the ask lines under the title went with the subject band, so nothing under the
    // title row names the goal; it is not in the dock either.
    @Test
    fun theGoalIsDrawnNowhereInTheHeadOrTheDock() {
        FakeOrreryServer().use { server ->
            servePane(server, state = "working", conversation = conversationOf(goal = SYNTHETIC_GOAL))
            setScreen(server)
            awaitNewestReply()

            composeRule.onNodeWithTag(DOCK_STATE_TAG).assertIsDisplayed()
            composeRule.onAllNodesWithText(SYNTHETIC_GOAL, useUnmergedTree = true).assertCountEquals(0)
        }
    }

    // The steered epic was once a line under the title; it is now the conversation's work link (D9), and the rule that an
    // epic another conversation steers is not this one's still holds there, scrolled back as well as at the newest line.
    @Test
    fun anEpicThisPaneCreatedButAnotherConversationSteersIsNeverLinked() {
        FakeOrreryServer().use { server ->
            servePane(server, state = "working", conversation = conversationOf(goal = SYNTHETIC_GOAL))
            serveEpics(server)
            setScreen(server)
            awaitNewestReply()
            // The steered epic's link appears only once the refresh has read the listing, so the created epic's absence is
            // decided by then.
            composeRule.awaitExactlyOne(hasTestTag("work-link:epic:$STEERED_EPIC"))
            composeRule.onAllNodesWithTag("work-link:epic:$CREATED_EPIC").assertCountEquals(0)
            composeRule.onAllNodesWithTag("work-link-all").assertCountEquals(0)

            scrollToOldest()

            composeRule.onNodeWithTag("work-link:epic:$STEERED_EPIC").assertIsDisplayed()
            composeRule.onAllNodesWithTag("work-link:epic:$CREATED_EPIC").assertCountEquals(0)
        }
    }
}
