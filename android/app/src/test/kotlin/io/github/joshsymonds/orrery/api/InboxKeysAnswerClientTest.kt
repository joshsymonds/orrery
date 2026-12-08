package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.AnswerRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.SendKeysRequest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

private const val INBOX_SEND = "/orrery.v1.Inbox/Send"
private const val PANES_SEND_KEYS = "/orrery.v1.Panes/SendKeys"
private const val CONTROL_ANSWER = "/orrery.v1.Control/Answer"

/** The device the client names, so its keys and answers go as inbox messages. */
private val device = object : ClientDevice {
    override val id = "example-device"
    override val name = "example phone"
    override fun nextDeviceSeq(): Long = 1L
}

/** The receipt the server answers [message] with: [state], with [code], [reason] and [queued] as given. */
private fun receipt(
    message: ClientMessage,
    state: ReceiptStateProto,
    code: String = "",
    reason: String = "",
    queued: Boolean = false,
): MessageReceiptProto = MessageReceiptProto.newBuilder()
    .setId(message.id)
    .setState(state)
    .setCode(code)
    .setReason(reason)
    .setQueued(queued)
    .build()

/** Keys and answers go through Inbox.Send: each is one send, and the answer it resolves on is the send's receipt. */
class InboxKeysAnswerClientTest {
    @Test
    fun sendKeysIsOneInboxSendCarryingSendKeysAndNoPanesCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receipt(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }

            OrreryClient(server.baseUrl, device = device).sendKeys("%3", "example-host", listOf("1", "Enter"), "abc123")

            assertEquals(listOf(INBOX_SEND), server.requests.map { it.rawPath })
            assertEquals(
                SendKeysRequest.newBuilder()
                    .setPane("%3")
                    .setHost("example-host")
                    .addKeys("1")
                    .addKeys("Enter")
                    .setExpectQuestion("abc123")
                    .build(),
                inbox.sent.single().sendKeys,
            )
        }
    }

    @Test
    fun answerIsOneInboxSendCarryingAnswerAndNoControlCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receipt(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }

            OrreryClient(server.baseUrl, device = device).answer("session-1", "request-1", "allow")

            assertEquals(listOf(INBOX_SEND), server.requests.map { it.rawPath })
            assertEquals(
                AnswerRequest.newBuilder().setId("session-1").setRequestId("request-1").setAnswer("allow").build(),
                inbox.sent.single().answer,
            )
        }
    }

    @Test
    fun sendKeysAnswersSentOnADeliveredReceipt() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receipt(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }

            val result = OrreryClient(server.baseUrl, device = device).sendKeys("%3", "example-host", listOf("1"), null)

            assertEquals(KeysResult.Sent, result)
        }
    }

    @Test
    fun sendKeysAnswersQueuedWithTheMessageIdWhenTheSendSaysQueued() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receipt(message, ReceiptStateProto.RECEIPT_STATE_SENT, queued = true) }

            val result = OrreryClient(server.baseUrl, device = device).sendKeys("%3", "example-host", listOf("1"), null)

            assertEquals(KeysResult.Queued(messageId = inbox.sent.single().id), result)
        }
    }

    @Test
    fun sendKeysAnswersPromptChangedOnAFailedReceiptWithCodeAborted() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message ->
                receipt(message, ReceiptStateProto.RECEIPT_STATE_FAILED, Code.ABORTED.codeName, "question refused")
            }

            val result = OrreryClient(server.baseUrl, device = device).sendKeys("%3", "example-host", listOf("1"), "stale")

            assertEquals(KeysResult.PromptChanged, result)
        }
    }

    @Test
    fun sendKeysThrowsTheFailedReceiptsCallExceptionForAnyOtherCode() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message ->
                receipt(message, ReceiptStateProto.RECEIPT_STATE_FAILED, Code.NOT_FOUND.codeName, "no such pane")
            }
            val client = OrreryClient(server.baseUrl, device = device)

            val error = assertThrows(OrreryCallException::class.java) {
                client.sendKeys("%3", "example-host", listOf("1"), null)
            }

            assertEquals(Code.NOT_FOUND, error.code)
            assertEquals("no such pane", error.message)
        }
    }

    @Test
    fun sendKeysWaitsForTheFinalReceiptThatComesAfterTheSend() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message ->
                // The final receipt is on the Take stream before the Take opens, so the wait finds it there.
                inbox.pushReceipt(1L, receipt(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED))
                receipt(message, ReceiptStateProto.RECEIPT_STATE_SENT)
            }

            val result = OrreryClient(server.baseUrl, device = device).sendKeys("%3", "example-host", listOf("1"), null)

            assertEquals(KeysResult.Sent, result)
        }
    }

    @Test
    fun answerReturnsWhenTheReceiptIsDelivered() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receipt(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }

            // The call returns without a throw; a delivered receipt has nothing more to say.
            OrreryClient(server.baseUrl, device = device).answer("session-1", "request-1", "allow")

            assertEquals(1, inbox.sent.size)
        }
    }

    @Test
    fun answerThrowsTheFailedReceiptsCallExceptionWithItsCodeAndReason() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message ->
                receipt(message, ReceiptStateProto.RECEIPT_STATE_FAILED, Code.NOT_FOUND.codeName, "no such request")
            }
            val client = OrreryClient(server.baseUrl, device = device)

            val error = assertThrows(OrreryCallException::class.java) {
                client.answer("session-1", "request-1", "allow")
            }

            assertEquals(Code.NOT_FOUND, error.code)
            assertEquals("no such request", error.message)
        }
    }

    @Test
    fun aDroppedSendIsNoAnswerForKeysAndForAnAnswerAndNeitherCallsThePanesOrTheControlProcedure() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND)
            val client = OrreryClient(server.baseUrl, device = device)

            assertThrows(NoAnswerException::class.java) { client.sendKeys("%3", "example-host", listOf("1"), null) }
            assertThrows(NoAnswerException::class.java) { client.answer("session-1", "request-1", "allow") }

            assertEquals(listOf(INBOX_SEND, INBOX_SEND), server.requests.map { it.rawPath })
            assertEquals(0, server.requests.count { it.rawPath == PANES_SEND_KEYS || it.rawPath == CONTROL_ANSWER })
        }
    }
}
