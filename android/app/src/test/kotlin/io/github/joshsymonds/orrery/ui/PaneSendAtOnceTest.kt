package io.github.joshsymonds.orrery.ui

import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.MessageReceipt
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.util.concurrent.CountDownLatch
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * A message the pane's dock sends is drawn at once, as the sent entry 'SENDING' draws, while its Inbox.Send is still
 * unanswered. It goes as a send_text message through Inbox.Send, never through Panes.SendText. The entry is held once the
 * conversation's prompt item carries the message's id, and a refused, dropped or later-failed send takes the entry back out
 * and keeps the draft, with the error the dock shows.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1000dp")
class PaneSendAtOnceTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private companion object {
        const val PANE_ID = "%3"
        const val PANE_HOST = "example-host"
        const val DRAFT = "synthetic draft"
        const val REPLY = "synthetic reply"
        const val SENDING = "SENDING"
        const val YOU = "YOU"
        const val FAILED_REASON = "the pane is gone"
        const val PANES_PATH = "/orrery.v1.Panes/List"
        const val CONVERSATION_PATH = "/orrery.v1.Panes/Conversation"
        const val SEEN_PATH = "/orrery.v1.Panes/MarkSeen"
        const val STREAM_PATH = "/orrery.v1.Panes/WatchConversation"
        const val SEND_TEXT_PATH = "/orrery.v1.Panes/SendText"
        const val INBOX_SEND_PATH = "/orrery.v1.Inbox/Send"
    }

    @Test
    fun aPaneMessageDrawsAsASendingEntryAtOnceWhileItsSendIsUnanswered() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val released = CountDownLatch(1)
            inbox.answerSends { message ->
                released.await()
                sentReceipt(message.id)
            }
            try {
                servePane(server)
                setScreen(OrreryClient(server.baseUrl, device = PhoneDevice()))
                composeRule.awaitExactlyOne(hasText(REPLY))

                send(DRAFT)

                composeRule.awaitUntil { inbox.sent.size == 1 }
                composeRule.awaitExactlyOne(hasText(SENDING))
                assertEquals(DRAFT, inbox.sent.single().sendText.text)
                assertEquals(0, server.requests.count { it.rawPath == SEND_TEXT_PATH })
            } finally {
                released.countDown()
            }
        }
    }

    @Test
    fun theEntryIsHeldOnceThePromptItemCarriesItsMessageId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val released = CountDownLatch(1)
            inbox.answerSends { message ->
                released.await()
                sentReceipt(message.id)
            }
            try {
                servePane(server)
                setScreen(OrreryClient(server.baseUrl, device = PhoneDevice()))
                composeRule.awaitExactlyOne(hasText(REPLY))
                send(DRAFT)
                composeRule.awaitExactlyOne(hasText(SENDING))
                composeRule.awaitUntil { inbox.sent.size == 1 }

                val id = inbox.sent.single().id
                server.respond(CONVERSATION_PATH, conversation(item("reply", REPLY), item("prompt", DRAFT, message = id)))
                composeRule.mainClock.advanceTimeBy(1_000)

                composeRule.awaitExactlyOne(hasText(YOU))
                assertEquals(0, countText(SENDING))
            } finally {
                released.countDown()
            }
        }
    }

    @Test
    fun aPromptWithTheSameTextButAnotherIdDoesNotHoldTheEntry() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val released = CountDownLatch(1)
            inbox.answerSends { message ->
                released.await()
                sentReceipt(message.id)
            }
            try {
                servePane(server)
                setScreen(OrreryClient(server.baseUrl, device = PhoneDevice()))
                composeRule.awaitExactlyOne(hasText(REPLY))
                send(DRAFT)
                composeRule.awaitExactlyOne(hasText(SENDING))

                server.respond(
                    CONVERSATION_PATH,
                    conversation(item("reply", REPLY), item("prompt", DRAFT, message = "another-message")),
                )
                composeRule.mainClock.advanceTimeBy(1_000)

                composeRule.awaitExactlyOne(hasText(YOU))
                assertEquals(1, countText(SENDING))
            } finally {
                released.countDown()
            }
        }
    }

    @Test
    fun aRefusedSendTakesTheEntryBackOutAndKeepsTheDraft() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> failedReceipt(message.id) }
            servePane(server)
            setScreen(OrreryClient(server.baseUrl, device = PhoneDevice()))
            composeRule.awaitExactlyOne(hasText(REPLY))

            send(DRAFT)

            composeRule.awaitExactlyOne(hasText(DockLines.sendRefused))
            assertEquals(0, countText(SENDING))
            assertEquals(DRAFT, editField().text.toString())
        }
    }

    @Test
    fun aDroppedSendTakesTheEntryBackOutAndKeepsTheDraft() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND_PATH)
            servePane(server)
            setScreen(OrreryClient(server.baseUrl, device = PhoneDevice()))
            composeRule.awaitExactlyOne(hasText(REPLY))

            send(DRAFT)

            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            assertEquals(0, countText(SENDING))
            assertEquals(DRAFT, editField().text.toString())
        }
    }

    @Test
    fun aLaterFailedReceiptTakesTheEntryBackOutAndPutsTheDraftBack() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val client = OrreryClient(server.baseUrl, device = PhoneDevice())
            servePane(server)
            setScreen(client)
            composeRule.awaitExactlyOne(hasText(REPLY))
            send(DRAFT)
            composeRule.awaitUntil { editField().text.isEmpty() }
            composeRule.awaitExactlyOne(hasText(SENDING))

            val id = inbox.sent.single().id
            val later = MessageReceipt(id, ReceiptState.FAILED, Code.FAILED_PRECONDITION.codeName, FAILED_REASON, queued = false)
            composeRule.runOnIdle { client.receipts.receivedFromTake(later, takeOpen = true) }

            composeRule.awaitExactlyOne(hasText(DockLines.sendRefused))
            assertEquals(0, countText(SENDING))
            assertEquals(DRAFT, editField().text.toString())
        }
    }

    private fun sentReceipt(id: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder().setId(id).setState(ReceiptStateProto.RECEIPT_STATE_SENT).build()

    private fun failedReceipt(id: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder()
            .setId(id)
            .setState(ReceiptStateProto.RECEIPT_STATE_FAILED)
            .setCode(Code.FAILED_PRECONDITION.codeName)
            .setReason(FAILED_REASON)
            .build()

    private fun servePane(server: FakeOrreryServer) {
        // The stream is answered as orreryd answers a pane it does not stream, so the screen polls the conversation.
        server.route(STREAM_PATH) {
            Reply.Stream(emptyList(), StreamEnd.Error(Code.NOT_FOUND, "synthetic pane has no stream"))
        }
        server.respond(PANES_PATH, paneList())
        server.respond(SEEN_PATH, MarkSeenResponse.getDefaultInstance())
        server.respond(CONVERSATION_PATH, conversation(item("reply", REPLY)))
    }

    private fun paneList(): PanesListResponse = PanesListResponse.newBuilder()
        .addPanes(
            PaneProto.newBuilder()
                .setId(PANE_ID)
                .setHost(PANE_HOST)
                .setSession("example-session")
                .setWindow(1)
                .setPane(2)
                .setCwd("/home/user/project")
                .setCommand("claude")
                .setState("done")
                .setSummary("Example summary.")
                .setLabel("example-label")
                .setChanged(4102444800L),
        )
        .build()

    private fun conversation(vararg items: ConversationItemProto): ConversationResponse =
        ConversationResponse.newBuilder().setOrigin("synthetic origin").addAllItems(items.toList()).build()

    private fun item(kind: String, text: String, message: String = ""): ConversationItemProto =
        ConversationItemProto.newBuilder().setKind(kind).setTime(0).setText(text).setMessage(message).build()

    private fun setScreen(client: OrreryClient) {
        composeRule.setContent {
            MaterialTheme { PaneScreen(PANE_ID, host = "", client = client) }
        }
    }

    /** Puts [text] in the dock's field, as a keyboard does, and taps Send. */
    private fun send(text: String) {
        composeRule.runOnUiThread { editField().setText(text) }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Send").performClick()
    }

    private fun countText(text: String): Int =
        composeRule.onAllNodesWithText(text).fetchSemanticsNodes().size

    private fun editField(): EditText =
        checkNotNull(findEditText(composeRule.activity.window.decorView)) { "the dock must host an EditText" }

    private fun findEditText(view: View): EditText? {
        if (view is EditText) return view
        if (view is ViewGroup) {
            for (index in 0 until view.childCount) {
                findEditText(view.getChildAt(index))?.let { return it }
            }
        }
        return null
    }
}

/** A device that counts its device_seq up from 1 and keeps no Take cursor. */
private class PhoneDevice : ClientDevice {
    private var seq = 0L
    override val id = "example-device"
    override val name = "example phone"

    override fun nextDeviceSeq(): Long {
        seq += 1
        return seq
    }
}
