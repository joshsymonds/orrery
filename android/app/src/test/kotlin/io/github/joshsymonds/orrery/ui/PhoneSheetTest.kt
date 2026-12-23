package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsNotSelected
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performSemanticsAction
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.BackgroundTask as BackgroundTaskProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchConversationResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

// The phone sheet an activity line opens over a conversation: a running task opens from its line under the head, its lit
// line closes it, and another task's line switches the sheet to it. Read through the semantics tree alone, with the
// conversation invented here at a fixed clock.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class PhoneSheetTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val SESSION_ID = "synthetic-session"
        const val PANE_ID = "%7"
        const val TASK_ID = "synthetic-task"
        const val TASK_DESCRIPTION = "Map the synthetic rail"
        const val LINE_TAG = "activity:$TASK_ID"
        const val OTHER_TASK_ID = "synthetic-other-task"
        const val REPOSITORY = "/home/user/lighthouse"
        const val WATCH_PATH = "/orrery.v1.Sessions/WatchConversation"
        const val PANE_WATCH_PATH = "/orrery.v1.Panes/WatchConversation"
        const val PANES_PATH = "/orrery.v1.Panes/List"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun setSession(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme { SessionScreen(SESSION_ID, client, clock = { NOW }) }
        }
    }

    private fun setPane(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme { PaneScreen(PANE_ID, host = "", client = client, clock = { NOW }) }
        }
    }

    /** Streams the headless session [SESSION_ID], with [tasks] running. */
    private fun serveSession(server: FakeOrreryServer, vararg tasks: BackgroundTaskProto = arrayOf(runningTask())) {
        val session = HeadlessSession.newBuilder()
            .setId(SESSION_ID)
            .setDir(REPOSITORY)
            .setLabel("synthetic session")
            .setState("working")
            .setChanged(NOW - 30)
            .setSeen(NOW - 10)
            .build()
        val state = ConversationState.newBuilder()
            .setOrigin("synthetic origin")
            .setSession(session)
            .addAllBackground(tasks.toList())
            .build()
        val delta = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(1L)
            .setState(state)
            .build()
        server.route(WATCH_PATH) { Reply.Stream(listOf(delta), StreamEnd.Open) }
    }

    /** Serves the pane [PANE_ID], streaming a conversation with [runningTask] running. */
    private fun servePane(server: FakeOrreryServer) {
        val pane = PaneProto.newBuilder()
            .setId(PANE_ID)
            .setHost("example-host")
            .setCwd(REPOSITORY)
            .setCommand("claude")
            .setState("waiting")
            .setLabel("synthetic pane")
            .setChanged(NOW - 30)
            .setSeen(NOW - 10)
            .build()
        server.respond(PANES_PATH, PanesListResponse.newBuilder().addPanes(pane).build())
        val delta = WatchConversationResponse.newBuilder()
            .setTranscript("synthetic-transcript")
            .setSeq(1L)
            .setState(ConversationState.newBuilder().setOrigin("synthetic origin").setPane(pane).addBackground(runningTask()))
            .build()
        server.route(PANE_WATCH_PATH) { Reply.Stream(listOf(delta), StreamEnd.Open) }
    }

    /** A sub-agent the conversation has running, which its activity line opens the phone sheet of. */
    private fun runningTask(id: String = TASK_ID): BackgroundTaskProto = BackgroundTaskProto.newBuilder()
        .setId(id)
        .setType("agent")
        .setSubagentType("Explore")
        .setDescription(TASK_DESCRIPTION)
        .setStatus("running")
        .setStarted(NOW - 60)
        .build()

    private fun awaitTag(tag: String) {
        composeRule.awaitUntil("the node tagged $tag") {
            composeRule.onAllNodesWithTag(tag, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
    }

    /** The phone sheet is drawn under the head's title row: its top is at or below the title row's bottom. */
    private fun assertSheetUnderHeadTitle() {
        composeRule.onNodeWithTag("head-title", useUnmergedTree = true).assertExists()
        val head = composeRule.onNodeWithTag("head-title", useUnmergedTree = true).fetchSemanticsNode()
        val sheet = composeRule.onNodeWithTag(PHONE_SHEET_TAG, useUnmergedTree = true).fetchSemanticsNode()
        assertTrue(
            "the sheet begins under the head's title row",
            sheet.boundsInRoot.top >= head.boundsInRoot.bottom,
        )
    }

    /** The node tagged [body] holds a node tagged [tag] somewhere under it. */
    private fun assertBodyHolds(body: String, tag: String) {
        composeRule.onNode(hasTestTag(body) and hasAnyDescendant(hasTestTag(tag)), useUnmergedTree = true).assertExists()
    }

    // The head names the running task, with its kind word in the label face and its live pill on the second line.
    private fun assertTaskSheetUnderHead() {
        awaitTag(PHONE_SHEET_TAG)
        assertSheetUnderHeadTitle()
        composeRule.onNodeWithTag(SHEET_NAME_TAG, useUnmergedTree = true).assertTextEquals("Explore · $TASK_DESCRIPTION")
        composeRule.onNodeWithTag(SHEET_KIND_TAG, useUnmergedTree = true).assertTextEquals("RUNNING")
        composeRule.onNode(hasText("running · 1:00") and hasAnyAncestor(hasTestTag(SHEET_STATE_TAG)), useUnmergedTree = true)
            .assert(SemanticsMatcher.expectValue(ChipToneKey, ChipTone.Live))
        assertBodyHolds("sheet-body:$TASK_ID", RUNNING_BRIEF_TAG)
    }

    @Test
    fun phoneSheetOpensARunningTaskUnderTheHeadFromItsLineInASession() {
        FakeOrreryServer().use { server ->
            serveSession(server)
            setSession(server)
            awaitTag(LINE_TAG)

            composeRule.onNodeWithTag(LINE_TAG).performClick()

            assertTaskSheetUnderHead()
        }
    }

    @Test
    fun phoneSheetOpensARunningTaskUnderTheHeadFromItsLineInAPane() {
        FakeOrreryServer().use { server ->
            servePane(server)
            setPane(server)
            awaitTag(LINE_TAG)

            composeRule.onNodeWithTag(LINE_TAG).performClick()

            assertTaskSheetUnderHead()
        }
    }

    @Test
    fun phoneSheetClosesWhenItsLitLineIsPressedAgain() {
        FakeOrreryServer().use { server ->
            serveSession(server)
            setSession(server)
            awaitTag(LINE_TAG)
            composeRule.onNodeWithTag(LINE_TAG).performClick()
            awaitTag(PHONE_SHEET_TAG)
            composeRule.onNodeWithTag(LINE_TAG).assertIsSelected()

            // The open sheet covers the lines, so the line is pressed through its click action.
            composeRule.onNodeWithTag(LINE_TAG).performSemanticsAction(SemanticsActions.OnClick)

            composeRule.onAllNodesWithTag(PHONE_SHEET_TAG, useUnmergedTree = true).assertCountEquals(0)
            composeRule.onNodeWithTag(LINE_TAG).assertIsNotSelected()
        }
    }

    @Test
    fun phoneSheetSwitchesToAnotherRunningTaskFromItsLine() {
        FakeOrreryServer().use { server ->
            serveSession(server, runningTask(), runningTask(OTHER_TASK_ID))
            setSession(server)
            awaitTag(LINE_TAG)
            composeRule.onNodeWithTag(LINE_TAG).performClick()
            awaitTag("sheet-body:$TASK_ID")

            composeRule.onNodeWithTag("activity:$OTHER_TASK_ID").performSemanticsAction(SemanticsActions.OnClick)

            awaitTag("sheet-body:$OTHER_TASK_ID")
            composeRule.onAllNodesWithTag("sheet-body:$TASK_ID", useUnmergedTree = true).assertCountEquals(0)
            composeRule.onAllNodesWithTag(PHONE_SHEET_TAG, useUnmergedTree = true).assertCountEquals(1)
        }
    }
}
