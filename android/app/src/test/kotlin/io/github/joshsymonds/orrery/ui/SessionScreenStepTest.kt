package io.github.joshsymonds.orrery.ui

import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import com.connectrpc.Code
import com.google.protobuf.MessageLite
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.RecordedRequest
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.OpenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsHoldRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsHoldResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicBuildTask
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicStep
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsNudgeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsNudgeResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsStopRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsStopResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val STEP_SESSION_ID = "fedcba9876543210fedcba9876543210"
private const val EPIC_ID = "example-repo/example-epic"
private const val TASK_ID = "synthetic-task"
private const val STEP_TITLE = "synthetic step"
private const val NOW = 1_700_000_000L
private const val EPICS_GET_PATH = "/orrery.v1.Epics/Get"
private const val WATCH_PATH = "/orrery.v1.Sessions/WatchConversation"
private const val INTERRUPT_PATH = "/orrery.v1.Control/Interrupt"
private const val SAY_PATH = "/orrery.v1.Control/Say"
private const val INBOX_SEND_PATH = "/orrery.v1.Inbox/Send"
private const val CONTROL_STOP_PATH = "/orrery.v1.Control/Stop"
private val SESSION_CONTROL_PATHS = listOf(INTERRUPT_PATH, SAY_PATH, CONTROL_STOP_PATH)
private const val HOLD_PATH = "/orrery.v1.Steps/Hold"
private const val NUDGE_PATH = "/orrery.v1.Steps/Nudge"
private const val STEPS_STOP_PATH = "/orrery.v1.Steps/Stop"
private const val ASK_TAG = "ask"
private const val HOLD_TAG = "dock-interrupt"
private const val STOP_TAG = "dock-more"
private const val CONFIRM_TAG = "dock-stop-confirm"
private const val NUDGE_RUNNING_HINT = "Nudge synthetic step. It interrupts the turn, then gives it your words"
private const val NUDGE_HELD_HINT = "Nudge synthetic step. It resumes with your words"
private const val NUDGE_NOTE = "A message to a step is a nudge."
private const val NUDGE_LANDED = "nudge landed"
private const val REFUSAL_REASON = "synthetic refusal"
private const val SYNTHETIC_DRAFT = "synthetic nudge draft"
private const val STEP_REPLY = "synthetic step reply"
private const val REQUEST_ID = "synthetic-request"
private const val QUESTION = "Pick a synthetic option?"
private const val OPTION_ONE = "Synthetic one"
private const val OPTION_TWO = "Synthetic two"

@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class SessionScreenStepTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private val device = object : ClientDevice {
        override val id = "example-device"
        override val name = "example phone"
        override fun nextDeviceSeq(): Long = 1L
    }

    private fun setStepScreen(server: FakeOrreryServer, held: Boolean = false) {
        val client = OrreryClient(server.baseUrl, device = device)
        server.respond(EPICS_GET_PATH, stepDetail(held))
        composeRule.setContent {
            MaterialTheme {
                SessionScreen(
                    STEP_SESSION_ID,
                    client,
                    step = StepMode(held = held, label = TASK_ID, epic = EPIC_ID, task = TASK_ID),
                )
            }
        }
    }

    /** The epic of the step: its one task, titled [STEP_TITLE], whose step runs, or is held. */
    private fun stepDetail(held: Boolean): EpicsGetResponse = EpicsGetResponse.newBuilder()
        .setEpic(
            Epic.newBuilder()
                .setId(EPIC_ID)
                .setRepository("example-repo")
                .setSlug("example-epic")
                .setOutcome("")
                .setChanged(NOW)
                .setLive(true)
                .setSource("orreryd")
                .setEndedSteps(0),
        )
        .addSteps(
            EpicStep.newBuilder()
                .setId(STEP_SESSION_ID)
                .setTask(TASK_ID)
                .setAgent("synthetic-agent")
                .setStatus(if (held) "held" else "working")
                .setHeld(held)
                .setStarted(NOW - 60)
                .setReason(""),
        )
        .addBuildTasks(
            EpicBuildTask.newBuilder()
                .setId(TASK_ID)
                .setTitle(STEP_TITLE)
                .setStatus("open")
                .setStage("implement")
                .addRequirements("R1")
                .setPlace("implement")
                .setTone(if (held) "mine" else "run"),
        )
        .build()

    /** Scripts the watch stream with one reply: the first request gets [stream], later ones a quiet open stream. */
    private fun serveStream(server: FakeOrreryServer, stream: Reply) {
        val requests = AtomicInteger()
        server.route(WATCH_PATH) { _ ->
            if (requests.getAndIncrement() == 0) stream else Reply.Stream(emptyList(), StreamEnd.Open)
        }
    }

    private fun streamOf(vararg messages: MessageLite): Reply.Stream =
        Reply.Stream(messages.toList(), StreamEnd.Open)

    private fun stateOf(state: String, request: OpenRequest? = null): ConversationState {
        val builder = ConversationState.newBuilder()
            .setOrigin("synthetic origin")
            .setSession(
                HeadlessSession.newBuilder()
                    .setId(STEP_SESSION_ID)
                    .setDir("/home/user/project")
                    .setLabel("example-label")
                    .setState(state)
                    .setChanged(4102444800L)
                    .setSeen(4102444900L),
            )
        request?.let { builder.setRequest(it) }
        return builder.build()
    }

    private fun delta(
        seq: Long,
        items: List<ConversationItemProto> = emptyList(),
        state: ConversationState? = null,
    ): SessionsWatchConversationResponse {
        val builder = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(STEP_SESSION_ID)
            .setSeq(seq)
            .addAllItems(items)
        state?.let { builder.setState(it) }
        return builder.build()
    }

    private fun item(kind: String, text: String): ConversationItemProto =
        ConversationItemProto.newBuilder().setKind(kind).setTime(0L).setText(text).build()

    private fun countPosts(server: FakeOrreryServer, path: String): Int =
        server.requests.count { it.method == "POST" && it.rawPath == path }

    /**
     * Session control calls the step screen must never make: Say, as Control.Say or as a say inbox message, and Answer,
     * Interrupt and Stop on the session. An Answer goes as an Inbox.Send that carries one, so such a send counts too.
     */
    private fun sessionControlPosts(server: FakeOrreryServer): List<String> =
        server.requests
            .filter {
                it.method == "POST" && (it.rawPath in SESSION_CONTROL_PATHS || sendsAnswer(it) || isSayInboxSend(it))
            }
            .map { it.rawPath }

    private fun sendsAnswer(request: RecordedRequest): Boolean =
        request.rawPath == INBOX_SEND_PATH && InboxSendRequest.parseFrom(request.body).message.hasAnswer()

    private fun isSayInboxSend(request: RecordedRequest): Boolean =
        request.rawPath == INBOX_SEND_PATH &&
            InboxSendRequest.parseFrom(request.body).message.bodyCase == ClientMessage.BodyCase.SAY

    private fun setDraft(text: String) {
        composeRule.runOnUiThread { editField().setText(text) }
        composeRule.waitForIdle()
    }

    private fun editField(): EditText =
        checkNotNull(findEditText(composeRule.activity.window.decorView)) {
            "SessionScreen must host the draft's EditText"
        }

    private fun findEditText(view: View): EditText? {
        if (view is EditText) {
            return view
        }
        if (view is ViewGroup) {
            for (index in 0 until view.childCount) {
                findEditText(view.getChildAt(index))?.let { return it }
            }
        }
        return null
    }

    @Test
    fun interruptHoldsThroughStepsAndStopIsBehindMoreHoldPostsToSteps() {
        FakeOrreryServer().use { server ->
            serveStream(server, streamOf(delta(seq = 1L, state = stateOf("working"))))
            server.respond(HOLD_PATH, StepsHoldResponse.getDefaultInstance())
            setStepScreen(server)

            composeRule.awaitExactlyOne(hasTestTag(HOLD_TAG))
            composeRule.onNodeWithTag(STOP_TAG).assertIsDisplayed()

            composeRule.onNodeWithTag(HOLD_TAG).performClick()
            composeRule.awaitUntil { countPosts(server, HOLD_PATH) == 1 }

            val hold = server.requests.single { it.rawPath == HOLD_PATH }
            assertEquals(STEP_SESSION_ID, StepsHoldRequest.parseFrom(hold.body).id)
            assertTrue(sessionControlPosts(server).isEmpty())
        }
    }

    @Test
    fun stepMoreAsksFirstThenPostsToStepsNotControl() {
        FakeOrreryServer().use { server ->
            serveStream(server, streamOf(delta(seq = 1L, state = stateOf("working"))))
            server.respond(STEPS_STOP_PATH, StepsStopResponse.getDefaultInstance())
            setStepScreen(server)

            composeRule.awaitExactlyOne(hasTestTag(STOP_TAG))
            composeRule.onNodeWithTag(STOP_TAG).performClick()
            composeRule.waitForIdle()
            composeRule.onNodeWithTag(CONFIRM_TAG).assertIsDisplayed()
            assertEquals(0, countPosts(server, STEPS_STOP_PATH))

            composeRule.onNodeWithTag(CONFIRM_TAG).performClick()
            composeRule.awaitUntil { countPosts(server, STEPS_STOP_PATH) == 1 }

            val stop = server.requests.single { it.rawPath == STEPS_STOP_PATH }
            assertEquals(STEP_SESSION_ID, StepsStopRequest.parseFrom(stop.body).id)
            assertTrue(sessionControlPosts(server).isEmpty())
        }
    }

    @Test
    fun heldStepShowsNoHoldButtonButKeepsStopAndItsResumeHint() {
        FakeOrreryServer().use { server ->
            serveStream(server, streamOf(delta(seq = 1L, state = stateOf("working"))))
            setStepScreen(server, held = true)

            composeRule.awaitExactlyOne(hasTestTag(STOP_TAG))
            assertTrue(composeRule.onAllNodesWithTag(HOLD_TAG).fetchSemanticsNodes().isEmpty())
            composeRule.awaitExactlyOne(hasTestTag("composer-edge:held"))
            assertEquals(NUDGE_HELD_HINT, editField().hint.toString())
            assertTrue(composeRule.onAllNodesWithText(NUDGE_NOTE).fetchSemanticsNodes().isEmpty())
        }
    }

    @Test
    fun runningStepComposeBoxSaysItInterruptsAndDrawsNoNudgeNote() {
        FakeOrreryServer().use { server ->
            serveStream(server, streamOf(delta(seq = 1L, state = stateOf("working"))))
            setStepScreen(server)

            composeRule.awaitExactlyOne(hasTestTag("composer-edge:working"))
            assertEquals(NUDGE_RUNNING_HINT, editField().hint.toString())
            assertTrue(composeRule.onAllNodesWithText(NUDGE_NOTE).fetchSemanticsNodes().isEmpty())
        }
    }

    @Test
    fun sendPostsANudgeWithTheTextAndShowsNudgeLanded() {
        FakeOrreryServer().use { server ->
            serveStream(server, streamOf(delta(seq = 1L, state = stateOf("done"))))
            server.respond(NUDGE_PATH, StepsNudgeResponse.getDefaultInstance())
            setStepScreen(server)
            composeRule.awaitExactlyOne(hasTestTag("composer"))

            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(NUDGE_LANDED))

            val nudge = server.requests.single { it.rawPath == NUDGE_PATH }
            val sent = StepsNudgeRequest.parseFrom(nudge.body)
            assertEquals(STEP_SESSION_ID, sent.id)
            assertEquals(SYNTHETIC_DRAFT, sent.text)
            assertTrue(sessionControlPosts(server).isEmpty())
        }
    }

    @Test
    fun refusedNudgeShowsTheRefusalAndKeepsTheDraft() {
        FakeOrreryServer().use { server ->
            serveStream(server, streamOf(delta(seq = 1L, state = stateOf("done"))))
            server.fail(NUDGE_PATH, Code.FAILED_PRECONDITION, REFUSAL_REASON)
            setStepScreen(server)
            composeRule.awaitExactlyOne(hasTestTag("composer"))

            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText("refused: $REFUSAL_REASON"))

            assertEquals(SYNTHETIC_DRAFT, editField().text.toString())
        }
    }

    @Test
    fun noAskIsDrawnInStepMode() {
        FakeOrreryServer().use { server ->
            val request = OpenRequest.newBuilder()
                .setId(REQUEST_ID)
                .setKind("question")
                .setQuestion(QUESTION)
                .addAllOptions(listOf(OPTION_ONE, OPTION_TWO))
                .build()
            serveStream(
                server,
                streamOf(
                    delta(
                        seq = 1L,
                        items = listOf(item("reply", STEP_REPLY)),
                        state = stateOf("waiting", request),
                    ),
                ),
            )
            setStepScreen(server)

            composeRule.awaitExactlyOne(hasText(STEP_REPLY))
            assertTrue(composeRule.onAllNodesWithTag(ASK_TAG).fetchSemanticsNodes().isEmpty())
        }
    }
}
