package io.github.joshsymonds.orrery.ui

import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.NoAnswerException
import io.github.joshsymonds.orrery.api.OrreryCallException
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState
import io.github.joshsymonds.orrery.gen.orrery.v1.SayRequest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

private const val SESSION_ID = "session-1"
private const val TEXT = "echo hi"
private const val OTHER_TEXT = "echo bye"

class SessionSenderTest {
    @Test
    fun retryAfterResourceExhaustedRefusalReusesPromptId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.replySends { Reply.Failure(Code.RESOURCE_EXHAUSTED, "request body over 1 MiB", 0L) }
            val sender = sender(server)

            val error = assertThrows(OrreryCallException::class.java) { sender.send(TEXT) }
            assertEquals(Code.RESOURCE_EXHAUSTED, error.code)

            inbox.replySends { sentReply(it) }
            sender.send(TEXT)

            assertEquals(
                listOf(say("prompt-1", TEXT), say("prompt-1", TEXT)),
                said(inbox),
            )
        }
    }

    @Test
    fun retryAfterNoAnswerReusesPromptId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            // The first send is dropped with no answer; each later one is answered as sent.
            inbox.replySends { message -> if (inbox.sent.size == 1) Reply.Drop else sentReply(message) }
            val sender = sender(server)

            assertThrows(NoAnswerException::class.java) { sender.send(TEXT) }

            sender.send(TEXT)

            assertEquals(
                listOf(say("prompt-1", TEXT), say("prompt-1", TEXT)),
                said(inbox),
            )
        }
    }

    @Test
    fun sendAfterSuccessTakesFreshPromptId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val sender = sender(server)

            sender.send(TEXT)
            sender.send(TEXT)

            assertEquals(
                listOf(say("prompt-1", TEXT), say("prompt-2", TEXT)),
                said(inbox),
            )
        }
    }

    @Test
    fun changedTextAfterFailureTakesFreshPromptId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.replySends { Reply.Failure(Code.RESOURCE_EXHAUSTED, "request body over 1 MiB", 0L) }
            val sender = sender(server)

            assertThrows(OrreryCallException::class.java) { sender.send(TEXT) }

            inbox.replySends { sentReply(it) }
            sender.send(OTHER_TEXT)

            assertEquals(
                listOf(say("prompt-1", TEXT), say("prompt-2", OTHER_TEXT)),
                said(inbox),
            )
        }
    }

    private fun sender(server: FakeOrreryServer): SessionSender {
        var next = 0
        return SessionSender(OrreryClient(server.baseUrl, device = device), SESSION_ID) { "prompt-${++next}" }
    }

    private val device = object : ClientDevice {
        override val id = "example-device"
        override val name = "example phone"
        override fun nextDeviceSeq(): Long = 1L
    }

    /** The answer of a send that landed: its receipt names the message, as sent. */
    private fun sentReply(message: ClientMessage): Reply {
        val receipt = MessageReceiptProto.newBuilder().setId(message.id).setState(ReceiptState.RECEIPT_STATE_SENT).build()
        return Reply.Message(InboxSendResponse.newBuilder().setReceipt(receipt).build(), 0L)
    }

    private fun say(promptId: String, text: String): SayRequest =
        SayRequest.newBuilder().setId(SESSION_ID).setText(text).setPromptId(promptId).build()

    private fun said(inbox: FakeInbox): List<SayRequest> = inbox.sent.map { it.say }
}
