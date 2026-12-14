package io.github.joshsymonds.orrery.ui

import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToIndex
import com.connectrpc.Code
import com.google.protobuf.MessageLite
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.RecordedRequest
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.EngineText
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.OpenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.SeenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsOlderRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsOlderResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.nio.ByteBuffer
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val SESSION_ID = "0123456789abcdef0123456789abcdef"
private const val WATCH_PATH = "/orrery.v1.Sessions/WatchConversation"
private const val SEEN_PATH = "/orrery.v1.Control/Seen"
private const val FIXTURE_CHANGED = 4102444800L
private const val FIXTURE_SEEN = 4102444900L
private const val REPLY_TIME = 1_700_000_000L
private const val SYNTHETIC_ORIGIN = "synthetic origin"
private const val SYNTHETIC_DRAFT = "synthetic draft"
private const val PART_ONE = "synthetic part one"
private const val PART_TWO = "synthetic part one, then more"
private const val REQUEST_ID = "synthetic-request"
private const val QUESTION = "Pick a synthetic option?"
private const val OPTION_ONE = "Synthetic one"
private const val OPTION_TWO = "Synthetic two"
private const val REFRESH_FAILED = "could not refresh"
private const val ASK_TAG = "ask"
private const val QUEUE_HINT = "Queue for project"
private const val ANSWER_HINT = "Answer project"
private const val MESSAGE_HINT = "Message project"

@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class SessionScreenTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private val device = object : ClientDevice {
        override val id = "example-device"
        override val name = "example phone"
        override fun nextDeviceSeq(): Long = 1L
    }

    private fun setScreen(server: FakeOrreryServer, step: StepMode? = null) {
        val client = OrreryClient(server.baseUrl, device = device)
        composeRule.setContent {
            MaterialTheme { SessionScreen(SESSION_ID, client, step = step) }
        }
    }

    /**
     * Scripts the watch stream: the first request gets streams[0], the second streams[1], and so on. A
     * request past the script gets a stream that stays open and quiet.
     */
    private fun serveStreams(server: FakeOrreryServer, vararg streams: Reply) {
        val requests = AtomicInteger()
        server.route(WATCH_PATH) { _ ->
            val index = requests.getAndIncrement()
            if (index < streams.size) streams[index] else Reply.Stream(emptyList(), StreamEnd.Open)
        }
    }

    private fun stateOf(state: String, request: OpenRequest? = null): ConversationState {
        val builder = ConversationState.newBuilder()
            .setOrigin(SYNTHETIC_ORIGIN)
            .setSession(
                HeadlessSession.newBuilder()
                    .setId(SESSION_ID)
                    .setDir("/home/user/project")
                    .setLabel("example-label")
                    .setState(state)
                    .setChanged(FIXTURE_CHANGED)
                    .setSeen(FIXTURE_SEEN),
            )
        request?.let { builder.setRequest(it) }
        return builder.build()
    }

    private fun delta(
        seq: Long,
        items: List<ConversationItemProto> = emptyList(),
        state: ConversationState? = null,
        unfinished: List<EngineText> = emptyList(),
    ): SessionsWatchConversationResponse {
        val builder = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(seq)
            .addAllItems(items)
            .addAllUnfinished(unfinished)
        state?.let { builder.setState(it) }
        return builder.build()
    }

    private fun item(kind: String, text: String, time: Long = 0L): ConversationItemProto =
        ConversationItemProto.newBuilder().setKind(kind).setTime(time).setText(text).build()

    private fun unfinishedText(text: String, kind: String = "text"): EngineText =
        EngineText.newBuilder()
            .setMessageId("synthetic-message")
            .setIndex(0)
            .setParentToolUseId("")
            .setKind(kind)
            .setText(text)
            .build()

    private fun streamOf(vararg messages: MessageLite, end: StreamEnd = StreamEnd.Open): Reply.Stream =
        Reply.Stream(messages.toList(), end)

    private fun countPosts(server: FakeOrreryServer, path: String): Int =
        server.requests.count { it.method == "POST" && it.rawPath == path }

    private fun watchRequests(server: FakeOrreryServer): List<SessionsWatchConversationRequest> =
        server.requests
            .filter { it.method == "POST" && it.rawPath == WATCH_PATH }
            .map { request -> watchRequest(request) }

    /** The stream request's message: its enveloped body, one flag byte, a big-endian length, then the payload. */
    private fun watchRequest(request: RecordedRequest): SessionsWatchConversationRequest {
        val body = request.body
        assertEquals(0, body[0].toInt())
        val length = ByteBuffer.wrap(body, 1, 4).int
        return SessionsWatchConversationRequest.parseFrom(body.copyOfRange(5, 5 + length))
    }

    private fun failedReceipt(message: ClientMessage, code: Code, reason: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder()
            .setId(message.id)
            .setState(ReceiptStateProto.RECEIPT_STATE_FAILED)
            .setCode(code.codeName)
            .setReason(reason)
            .build()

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
    fun reopeningShowsSavedMessagesAndResumesWhileTheNewWatchIsQuiet() {
        FakeOrreryServer().use { server ->
            serveStreams(server, streamOf(delta(42, listOf(item("reply", "Saved reply", REPLY_TIME)), stateOf("done"))))
            val client = OrreryClient(server.baseUrl, device = device)
            val recent = RecentConversations()
            val open = mutableStateOf(true)
            composeRule.setContent {
                CompositionLocalProvider(LocalRecentConversations provides recent) {
                    if (open.value) MaterialTheme { SessionScreen(SESSION_ID, client) }
                }
            }
            composeRule.awaitExactlyOne(hasText("Saved reply"))
            composeRule.runOnIdle { open.value = false }
            composeRule.waitForIdle()
            val seen = countPosts(server, SEEN_PATH)
            composeRule.runOnIdle { open.value = true }
            composeRule.awaitExactlyOne(hasText("Saved messages · refreshing…"))
            composeRule.awaitExactlyOne(hasText("Saved reply"))
            composeRule.awaitUntil { watchRequests(server).size == 2 }
            assertEquals(42L, watchRequests(server).last().after)
            composeRule.mainClock.advanceTimeBy(2000)
            assertEquals(seen, countPosts(server, SEEN_PATH))
        }
    }

    @Test
    fun reachingTheTopFetchesThePreviousPageAndKeepsTheCurrentReplyInView() {
        FakeOrreryServer().use { server ->
            val path = "/orrery.v1.Sessions/Older"
            fun replies(range: IntRange) = range.map { item("reply", "Reply number $it") }
            val recent = delta(150, replies(101..150), stateOf("done")).toBuilder()
                .setReset(true).setOldest(101).build()
            serveStreams(server, streamOf(recent))
            server.respond(path, SessionsOlderResponse.newBuilder().addAllItems(replies(1..100)).setOldest(1).build())
            setScreen(server)
            composeRule.awaitExactlyOne(hasText("Reply number 150"))
            assertEquals(0, countPosts(server, path))
            composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
            composeRule.awaitUntil { countPosts(server, path) == 1 }
            val request = SessionsOlderRequest.parseFrom(server.requests.single { it.rawPath == path }.body)
            assertEquals(SESSION_ID, request.id)
            assertEquals(101L, request.before)
            assertEquals(100, request.limit)
            composeRule.awaitExactlyOne(hasTestTag("entry-row:100"))
            composeRule.onNodeWithText("Reply number 101").assertIsDisplayed()
            composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
            composeRule.awaitExactlyOne(hasText("Reply number 1"))
            assertEquals(1, countPosts(server, path))
        }
    }

    @Test
    fun streamedItemsShowInTheConversation() {
        FakeOrreryServer().use { server ->
            serveStreams(
                server,
                streamOf(
                    delta(
                        seq = 1L,
                        items = listOf(item("prompt", "synthetic prompt"), item("reply", "synthetic reply")),
                        state = stateOf("done"),
                    ),
                ),
            )
            setScreen(server)

            composeRule.awaitExactlyOne(hasText("synthetic reply"))
            composeRule.onNodeWithText("synthetic prompt").assertIsDisplayed()
        }
    }

    @Test
    fun unfinishedMainTextShowsAsAReplyThenTheFinishedBlockShowsOnce() {
        FakeOrreryServer().use { server ->
            serveStreams(
                server,
                streamOf(
                    delta(
                        seq = 1L,
                        state = stateOf("working"),
                        unfinished = listOf(
                            unfinishedText(PART_ONE),
                            unfinishedText("synthetic thinking", kind = "thinking"),
                        ),
                    ),
                    end = StreamEnd.Error(Code.UNAVAILABLE, "synthetic outage"),
                ),
                streamOf(
                    delta(seq = 2L, unfinished = listOf(unfinishedText(PART_TWO))),
                    delta(seq = 3L, items = listOf(item("reply", PART_TWO))),
                ),
            )
            setScreen(server)

            composeRule.awaitExactlyOne(hasText(PART_ONE))
            composeRule.onAllNodesWithText("synthetic thinking").assertCountEquals(0)

            composeRule.awaitUntil {
                composeRule.onAllNodesWithText(PART_TWO).fetchSemanticsNodes().size == 1 &&
                    composeRule.onAllNodesWithText(PART_ONE).fetchSemanticsNodes().isEmpty()
            }
            composeRule.onAllNodesWithText(PART_TWO).assertCountEquals(1)
        }
    }

    @Test
    fun doneSessionHintsMessageAndSendPostsTheDraftAsAPrompt() {
        FakeOrreryServer().use { server ->
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("done"))))
            val inbox = FakeInbox(server)
            setScreen(server)
            composeRule.awaitExactlyOne(hasTestTag("head"))
            assertEquals(MESSAGE_HINT, editField().hint.toString())

            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil { inbox.sent.size == 1 }

            val say = inbox.sent.single().say
            assertEquals(SESSION_ID, say.id)
            assertEquals(SYNTHETIC_DRAFT, say.text)
            assertTrue(say.promptId.isNotEmpty())
        }
    }

    @Test
    fun resourceExhaustedRefusalKeepsTheDraft() {
        FakeOrreryServer().use { server ->
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("done"))))
            FakeInbox(server).answerSends { failedReceipt(it, Code.RESOURCE_EXHAUSTED, "synthetic request body over 1 MiB") }
            setScreen(server)
            composeRule.awaitExactlyOne(hasTestTag("composer"))

            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendRefused))

            assertEquals(SYNTHETIC_DRAFT, editField().text.toString())
        }
    }

    @Config(sdk = [35], qualifiers = "w400dp-h1000dp")
    @Test
    fun waitingSessionHintsAnswerAndDrawsItsAsk() {
        FakeOrreryServer().use { server ->
            val request = OpenRequest.newBuilder()
                .setId(REQUEST_ID)
                .setKind("question")
                .setQuestion(QUESTION)
                .addAllOptions(listOf(OPTION_ONE, OPTION_TWO))
                .build()
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("waiting", request))))
            setScreen(server)

            composeRule.awaitExactlyOne(hasTestTag(ASK_TAG))
            assertEquals(ANSWER_HINT, editField().hint.toString())
        }
    }

    @Test
    fun workingSessionHintsQueueDrawsNoWorkingMarkAndCarriesTheWorkingEdge() {
        FakeOrreryServer().use { server ->
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("working"))))
            setScreen(server)

            composeRule.awaitExactlyOne(hasTestTag("dock-interrupt"))
            assertEquals(QUEUE_HINT, editField().hint.toString())
            composeRule.onAllNodesWithText("Claude is still working").assertCountEquals(0)
            composeRule.onAllNodesWithTag("composer-edge:working").assertCountEquals(1)
        }
    }

    @Test
    fun heldStepCarriesTheHeldComposerEdgeWhileItsSessionWorks() {
        FakeOrreryServer().use { server ->
            serveStreams(
                server,
                streamOf(delta(seq = 1L, items = listOf(item("reply", "synthetic held reply")), state = stateOf("working"))),
            )
            setScreen(server, step = StepMode(held = true, label = "synthetic step"))

            // The reply draws only once the working delta has landed, so the edge is read after the state arrives.
            composeRule.awaitExactlyOne(hasText("synthetic held reply"))
            composeRule.onAllNodesWithTag("composer-edge:held").assertCountEquals(1)
            composeRule.onAllNodesWithTag("composer-edge:working").assertCountEquals(0)
        }
    }

    @Test
    fun unheldStepCarriesTheEdgeOfItsSessionState() {
        FakeOrreryServer().use { server ->
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("waiting"))))
            setScreen(server, step = StepMode(held = false, label = "synthetic step"))

            composeRule.awaitExactlyOne(hasTestTag("composer-edge:waiting"))
            composeRule.onAllNodesWithTag("composer-edge:held").assertCountEquals(0)
        }
    }

    @Test
    fun readingMarksTheSessionSeen() {
        FakeOrreryServer().use { server ->
            serveStreams(
                server,
                streamOf(
                    delta(
                        seq = 1L,
                        items = listOf(item("reply", "synthetic read reply", time = REPLY_TIME)),
                        state = stateOf("done"),
                    ),
                ),
            )
            server.respond(SEEN_PATH, SeenResponse.getDefaultInstance())
            setScreen(server)

            composeRule.awaitUntil { countPosts(server, SEEN_PATH) >= 1 }

            val seen = SeenRequest.parseFrom(server.requests.first { it.rawPath == SEEN_PATH }.body)
            assertEquals(SESSION_ID, seen.id)
        }
    }

    @Test
    fun failedStreamReconnectsWithTheHeldSeqAsAfter() {
        FakeOrreryServer().use { server ->
            serveStreams(
                server,
                streamOf(
                    delta(
                        seq = 7L,
                        items = listOf(item("prompt", "synthetic prompt")),
                        state = stateOf("working"),
                    ),
                    end = StreamEnd.Error(Code.INTERNAL_ERROR, "synthetic failure"),
                ),
            )
            setScreen(server)

            composeRule.awaitExactlyOne(hasText("$REFRESH_FAILED: synthetic failure"))
            composeRule.awaitUntil { watchRequests(server).size >= 2 }

            val reconnect = watchRequests(server)[1]
            assertEquals(SESSION_ID, reconnect.id)
            assertEquals(7L, reconnect.after)
        }
    }

    @Test
    fun failedStreamEndedUnavailableReconnectsWithTheHeldSeqAsAfter() {
        FakeOrreryServer().use { server ->
            serveStreams(
                server,
                streamOf(
                    delta(
                        seq = 7L,
                        items = listOf(item("prompt", "synthetic prompt")),
                        state = stateOf("working"),
                    ),
                    end = StreamEnd.Error(Code.UNAVAILABLE, "synthetic outage"),
                ),
            )
            setScreen(server)

            composeRule.awaitExactlyOne(hasText("$REFRESH_FAILED: synthetic outage"))
            composeRule.awaitUntil { watchRequests(server).size >= 2 }

            val reconnect = watchRequests(server)[1]
            assertEquals(SESSION_ID, reconnect.id)
            assertEquals(7L, reconnect.after)
        }
    }

}
