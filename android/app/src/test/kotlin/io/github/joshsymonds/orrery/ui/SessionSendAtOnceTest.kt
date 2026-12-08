package io.github.joshsymonds.orrery.ui

import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import com.connectrpc.Code
import com.google.protobuf.MessageLite
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.MessageReceipt
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitNone
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.util.concurrent.CountDownLatch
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
private const val SAY_PATH = "/orrery.v1.Control/Say"
private const val FIXTURE_CHANGED = 4102444800L
private const val FIXTURE_SEEN = 4102444900L
private const val SYNTHETIC_ORIGIN = "synthetic origin"
private const val SYNTHETIC_DRAFT = "synthetic draft"
private const val NOT_NOW = "synthetic: not now"

/**
 * A message the composer sends to a session shows at once as a sending entry, before the server answers its Send. The
 * Send goes through Inbox.Send as a Say whose id is the prompt id; a failed receipt, now or later, or no answer takes the
 * entry back out and keeps the draft.
 */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class SessionSendAtOnceTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    @Test
    fun aSessionMessageDrawsAsSendingWhileItsInboxSendIsStillHeld() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val release = CountDownLatch(1)
            inbox.answerSends { message ->
                release.await()
                receipt(message, ReceiptStateProto.RECEIPT_STATE_SENT)
            }
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("done"))))
            setScreen(clientOn(server))
            try {
                composeRule.awaitExactlyOne(hasTestTag("head"))
                setDraft(SYNTHETIC_DRAFT)
                composeRule.onNodeWithText("Send").performClick()
                composeRule.awaitUntil("the Send reached the server") { inbox.sent.isNotEmpty() }
                composeRule.waitForIdle()

                composeRule.onAllNodesWithText("SENDING").assertCountEquals(1)
                val message = inbox.sent.single()
                assertEquals(ClientMessage.BodyCase.SAY, message.bodyCase)
                assertEquals(SYNTHETIC_DRAFT, message.say.text)
                assertEquals(message.id, message.say.promptId)
                assertTrue(server.requests.none { it.rawPath == SAY_PATH })
            } finally {
                release.countDown()
            }
        }
    }

    @Test
    fun aRepeatAfterADroppedSendCarriesTheFirstId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            // The first send is read and dropped, with no answer; each later one is answered as sent.
            inbox.replySends { message -> if (inbox.sent.size == 1) Reply.Drop else sentReply(message) }
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("done"))))
            setScreen(clientOn(server))
            composeRule.awaitExactlyOne(hasTestTag("head"))

            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            composeRule.awaitNone(hasText("SENDING"))
            assertEquals(SYNTHETIC_DRAFT, editField().text.toString())

            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("the repeat reached the server") { inbox.sent.size == 2 }

            val (dropped, repeated) = inbox.sent
            assertEquals(dropped.id, repeated.id)
            assertEquals(dropped.id, repeated.say.promptId)
            assertEquals(dropped.deviceSeq, repeated.deviceSeq)
        }
    }

    @Test
    fun aFailedReceiptRemovesTheSendingEntryKeepsTheDraftAndShowsTheError() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> failed(message, Code.FAILED_PRECONDITION, NOT_NOW) }
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("done"))))
            setScreen(clientOn(server))
            composeRule.awaitExactlyOne(hasTestTag("head"))

            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendRefused))

            composeRule.awaitNone(hasText("SENDING"))
            assertEquals(SYNTHETIC_DRAFT, editField().text.toString())
        }
    }

    @Test
    fun aLaterFailedReceiptRemovesTheSendingEntryAndPutsTheDraftBack() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("done"))))
            val client = clientOn(server)
            setScreen(client)
            composeRule.awaitExactlyOne(hasTestTag("head"))

            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            // The send landed, so the draft is cleared, and the message waits for the prompt to come back in the conversation.
            composeRule.awaitUntil("the send landed") { editField().text.isEmpty() }
            composeRule.awaitExactlyOne(hasText("SENDING"))

            val promptId = inbox.sent.single().id
            client.receipts.receivedFromTake(
                MessageReceipt(promptId, ReceiptState.FAILED, Code.FAILED_PRECONDITION.codeName, NOT_NOW, queued = false),
                takeOpen = false,
            )

            composeRule.awaitExactlyOne(hasText(DockLines.sendRefused))
            composeRule.awaitNone(hasText("SENDING"))
            assertEquals(SYNTHETIC_DRAFT, editField().text.toString())
        }
    }

    private fun setScreen(client: OrreryClient) {
        composeRule.setContent {
            MaterialTheme { SessionScreen(SESSION_ID, client) }
        }
    }

    private fun clientOn(server: FakeOrreryServer) = OrreryClient(server.baseUrl, device = CountingDevice())

    /**
     * Scripts the watch stream: the first request gets streams[0], the second streams[1], and so on. A request past the
     * script gets a stream that stays open and quiet.
     */
    private fun serveStreams(server: FakeOrreryServer, vararg streams: Reply) {
        val requests = AtomicInteger()
        server.route(WATCH_PATH) { _ ->
            val index = requests.getAndIncrement()
            if (index < streams.size) streams[index] else Reply.Stream(emptyList(), StreamEnd.Open)
        }
    }

    private fun stateOf(state: String): ConversationState =
        ConversationState.newBuilder()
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
            .build()

    private fun delta(seq: Long, state: ConversationState? = null): SessionsWatchConversationResponse {
        val builder = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(seq)
        state?.let { builder.setState(it) }
        return builder.build()
    }

    private fun streamOf(vararg messages: MessageLite, end: StreamEnd = StreamEnd.Open): Reply.Stream =
        Reply.Stream(messages.toList(), end)

    private fun receipt(message: ClientMessage, state: ReceiptStateProto): MessageReceiptProto =
        MessageReceiptProto.newBuilder().setId(message.id).setState(state).build()

    private fun sentReply(message: ClientMessage): Reply {
        val answer = InboxSendResponse.newBuilder().setReceipt(receipt(message, ReceiptStateProto.RECEIPT_STATE_SENT))
        return Reply.Message(answer.build(), 0L)
    }

    private fun failed(message: ClientMessage, code: Code, reason: String): MessageReceiptProto =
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

    /** A device that counts its device_seq up from 1, as a phone does. */
    private class CountingDevice : ClientDevice {
        private var seq = 0L
        override val id = "example-device"
        override val name = "example phone"

        override fun nextDeviceSeq(): Long {
            seq += 1
            return seq
        }
    }
}
