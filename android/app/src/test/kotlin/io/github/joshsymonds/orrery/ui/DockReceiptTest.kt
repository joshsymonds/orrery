package io.github.joshsymonds.orrery.ui

import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import androidx.activity.ComponentActivity
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.MessageReceipt
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.SendTextRequest
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val PANE_ID = "%3"
private const val PANE_HOST = "example-host"
private const val TEXT = "the sent text"
private const val TYPED_SINCE = "typed after the send"
private const val QUEUED_TAG = "send-queued"
private const val UNAVAILABLE_REASON = "the host is away"
private const val FAILED_REASON = "the pane is gone"

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class DockReceiptTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private val server = FakeOrreryServer()
    private val inbox = FakeInbox(server)
    private val client = OrreryClient(server.baseUrl, device = ExampleDevice())

    @After
    fun tearDown() {
        server.close()
    }

    @Test
    fun aSendAnsweredSentWithAnIdClearsTheDraft() {
        setBox()

        sendDraft(TEXT)

        assertEquals(TEXT, inbox.sent.single().sendText.text)
        assertFalse(shownByTag(QUEUED_TAG))
        assertFalse(shown(DockLines.sendRefused))
    }

    @Test
    fun aLaterFailedReceiptPutsTheTextBackAndShowsNotSent() {
        setBox()
        sendDraft(TEXT)

        laterReceipt(ReceiptState.FAILED, Code.FAILED_PRECONDITION, FAILED_REASON)

        composeRule.awaitUntil("the later failure shows") { shown(DockLines.sendRefused) }
        assertEquals(TEXT, editField().text.toString())
    }

    @Test
    fun aLaterUnavailableReceiptShowsTheServersWords() {
        setBox()
        sendDraft(TEXT)

        laterReceipt(ReceiptState.FAILED, Code.UNAVAILABLE, UNAVAILABLE_REASON)

        val note = DockLines.sendUnavailable(UNAVAILABLE_REASON)
        composeRule.awaitUntil("the unavailable note shows") { shown(note) }
        assertEquals(TEXT, editField().text.toString())
    }

    @Test
    fun aLaterFailedReceiptPutsTheTextBackAfterTextTypedSince() {
        setBox()
        sendDraft(TEXT)
        setDraft(TYPED_SINCE)

        laterReceipt(ReceiptState.FAILED, Code.FAILED_PRECONDITION, FAILED_REASON)

        composeRule.awaitUntil("the later failure shows") { shown(DockLines.sendRefused) }
        assertEquals("$TYPED_SINCE\n\n$TEXT", editField().text.toString())
    }

    @Test
    fun aQueuedAnswerShowsTheQueuedLine() {
        answerQueued()
        setBox()

        sendDraft(TEXT)

        composeRule.onNodeWithTag(QUEUED_TAG).assertTextEquals(DockLines.queued)
    }

    @Test
    fun aLaterFailedReceiptClearsTheQueuedLineAndShowsNotSent() {
        answerQueued()
        setBox()
        sendDraft(TEXT)

        laterReceipt(ReceiptState.FAILED, Code.FAILED_PRECONDITION, FAILED_REASON)

        composeRule.awaitUntil("the later failure shows") { shown(DockLines.sendRefused) }
        assertFalse(shownByTag(QUEUED_TAG))
        assertEquals(TEXT, editField().text.toString())
    }

    @Test
    fun aDeliveredReceiptChangesNothing() {
        answerQueued()
        setBox()
        sendDraft(TEXT)

        laterReceipt(ReceiptState.DELIVERED)
        composeRule.waitForIdle()

        composeRule.onNodeWithTag(QUEUED_TAG).assertTextEquals(DockLines.queued)
        assertFalse(shown(DockLines.sendRefused))
        assertEquals("", editField().text.toString())
    }

    /** Answers each Inbox.Send as sent and queued, so the send answers a queued id. */
    private fun answerQueued() {
        inbox.answerSends { message ->
            MessageReceiptProto.newBuilder()
                .setId(message.id)
                .setState(ReceiptStateProto.RECEIPT_STATE_SENT)
                .setQueued(true)
                .build()
        }
    }

    /** The dock's box, whose send goes through the inbox: the message's id and queued flag are the receipt's. */
    private fun setBox() {
        composeRule.setContent {
            val box = rememberDockDraft(PANE_ID)
            DockBox(
                draft = box,
                client = client,
                paneId = PANE_ID,
                paneHost = PANE_HOST,
                send = { text -> sendThroughInbox(text) },
            )
        }
        composeRule.waitForIdle()
    }

    private fun sendThroughInbox(text: String): SentMessage {
        val receipt = client.receipts.send(sendText(text))
        return SentMessage(id = receipt.id, queued = receipt.queued)
    }

    private fun sendText(text: String): ClientMessage =
        ClientMessage.newBuilder()
            .setSendText(SendTextRequest.newBuilder().setPane(PANE_ID).setHost(PANE_HOST).setText(text))
            .build()

    /** Puts [text] in the draft, taps Send, and waits until the send has landed and cleared the draft. */
    private fun sendDraft(text: String) {
        setDraft(text)
        composeRule.onNodeWithText("Send").performClick()
        composeRule.awaitUntil("the send landed") { editField().text.isEmpty() }
    }

    /**
     * Hands the receipt of the message just sent to the receipts, as a live Take does. The dock watches from the moment
     * its send lands, so the receipt is one it hears.
     */
    private fun laterReceipt(state: ReceiptState, code: Code? = null, reason: String = "") {
        val id = inbox.sent.single().id
        val receipt = MessageReceipt(id, state, code?.codeName.orEmpty(), reason, queued = false)
        composeRule.runOnIdle { client.receipts.receivedFromTake(receipt, takeOpen = true) }
    }

    private fun shown(text: String): Boolean = composeRule.onAllNodesWithText(text).fetchSemanticsNodes().isNotEmpty()

    private fun shownByTag(tag: String): Boolean =
        composeRule.onAllNodesWithTag(tag).fetchSemanticsNodes().isNotEmpty()

    private fun setDraft(text: String) {
        composeRule.runOnUiThread { editField().setText(text) }
        composeRule.waitForIdle()
    }

    private fun editField(): EditText =
        checkNotNull(findEditText(composeRule.activity.window.decorView)) { "DockBox must host an EditText" }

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
private class ExampleDevice : ClientDevice {
    private var seq = 0L
    override val id = "example-device"
    override val name = "example phone"

    override fun nextDeviceSeq(): Long {
        seq += 1
        return seq
    }
}
