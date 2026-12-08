package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxTakeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.SendTextRequest
import java.util.UUID
import kotlin.time.Duration
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.yield
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

private const val INBOX_SEND = "/orrery.v1.Inbox/Send"
private const val INBOX_TAKE = "/orrery.v1.Inbox/Take"
private const val ENVELOPE_HEADER_BYTES = 5

/** The standard tier's read timeout, the limit a wait of a standard call has: the default of [OrreryClient]. */
private val STANDARD_WAIT_LIMIT: Duration = 10.seconds

/** A device that counts its device_seq up from 1 and keeps the Take cursor the test gives it. */
private class CountingDevice(override val takeCursor: Long = 0L) : ClientDevice {
    private var seq = 0L
    override val id = "example-device"
    override val name = "example phone"

    override fun nextDeviceSeq(): Long {
        seq += 1
        return seq
    }
}

private fun sendText(text: String): ClientMessage =
    ClientMessage.newBuilder()
        .setSendText(SendTextRequest.newBuilder().setPane("%3").setHost("example-host").setText(text))
        .build()

/** [message] without the fields the receipts set: its id, its device_seq and its composed time. */
private fun ClientMessage.bodyOnly(): ClientMessage = toBuilder().clearId().clearDeviceSeq().clearComposed().build()

private fun receiptProto(id: String, state: ReceiptStateProto): MessageReceiptProto =
    MessageReceiptProto.newBuilder().setId(id).setState(state).build()

/** Answers each Inbox.Send with its message's id as sent, so each send's receipt names the message it answers. */
private fun FakeOrreryServer.answerEachSendAsSent() {
    route(INBOX_SEND) { request ->
        val message = InboxSendRequest.parseFrom(request.body).message
        val answer = InboxSendResponse.newBuilder()
            .setReceipt(receiptProto(message.id, ReceiptStateProto.RECEIPT_STATE_SENT))
            .build()
        Reply.Message(answer, 0L)
    }
}

/** The Inbox.Send messages the server received, in order. */
private fun FakeOrreryServer.sendsReceived(): List<ClientMessage> =
    requests.filter { it.rawPath == INBOX_SEND }.map { InboxSendRequest.parseFrom(it.body).message }

class ReceiptsTest {
    @Test
    fun aSendIsOneInboxSendWithAMintedIdTheNextDeviceSeqAndItsBody() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val receipts = OrreryClient(server.baseUrl, device = CountingDevice()).receipts

            receipts.send(sendText("first"))
            receipts.send(sendText("second"))

            val sent = inbox.sent
            assertEquals(2, sent.size)
            assertEquals(sent[0].id, UUID.fromString(sent[0].id).toString())
            assertNotEquals(sent[0].id, sent[1].id)
            assertEquals(listOf(1L, 2L), sent.map { it.deviceSeq })
            assertEquals(sendText("first"), sent[0].bodyOnly())
            assertEquals(sendText("second"), sent[1].bodyOnly())
            assertTrue(sent[0].composed > 0L)
        }
    }

    @Test
    fun aRepeatOfABodyAfterADroppedSendCarriesTheSameIdAndDeviceSeq() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND)
            val receipts = OrreryClient(server.baseUrl, device = CountingDevice()).receipts

            assertThrows(NoAnswerException::class.java) { receipts.send(sendText("dropped")) }
            server.answerEachSendAsSent()
            receipts.send(sendText("dropped"))

            val (dropped, repeated) = server.sendsReceived()
            assertEquals(dropped.id, repeated.id)
            assertEquals(1L, dropped.deviceSeq)
            assertEquals(1L, repeated.deviceSeq)
            assertEquals(sendText("dropped"), repeated.bodyOnly())
        }
    }

    @Test
    fun aSendAfterAnAnsweredOneCarriesANewId() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND)
            val receipts = OrreryClient(server.baseUrl, device = CountingDevice()).receipts
            assertThrows(NoAnswerException::class.java) { receipts.send(sendText("answered")) }

            server.answerEachSendAsSent()
            receipts.send(sendText("answered"))
            receipts.send(sendText("answered"))

            val (dropped, answered, after) = server.sendsReceived()
            assertEquals(dropped.id, answered.id)
            assertNotEquals(answered.id, after.id)
            assertEquals(2L, after.deviceSeq)
        }
    }

    @Test
    fun aRefusedSendForgetsTheIdItKept() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND)
            val receipts = OrreryClient(server.baseUrl, device = CountingDevice()).receipts
            assertThrows(NoAnswerException::class.java) { receipts.send(sendText("refused")) }

            server.fail(INBOX_SEND, Code.FAILED_PRECONDITION, "not now")
            assertThrows(OrreryCallException::class.java) { receipts.send(sendText("refused")) }

            server.answerEachSendAsSent()
            receipts.send(sendText("refused"))

            val (dropped, refused, retried) = server.sendsReceived()
            assertEquals(dropped.id, refused.id)
            assertNotEquals(dropped.id, retried.id)
            assertEquals(2L, retried.deviceSeq)
        }
    }

    @Test
    fun aSendAnsweredDeliveredIsItsOwnFinalReceiptWithNoTake() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptProto(message.id, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }
            val receipts = OrreryClient(server.baseUrl, device = CountingDevice()).receipts
            val sent = receipts.send(sendText("delivered"))

            val final = runBlocking { receipts.awaitFinal(sent.id, STANDARD_WAIT_LIMIT) }

            assertEquals(MessageReceipt(sent.id, ReceiptState.DELIVERED, "", "", queued = false), final)
            assertEquals(0, server.requests.count { it.rawPath == INBOX_TAKE })
        }
    }

    @Test
    fun aDeliveredReceiptFromALiveTakeEndsTheWaitWithoutATakeOfItsOwn() {
        FakeOrreryServer().use { server ->
            FakeInbox(server)
            val receipts = OrreryClient(server.baseUrl, device = CountingDevice()).receipts
            val sent = receipts.send(sendText("live"))
            receipts.receivedFromTake(sent, takeOpen = true)
            val delivered = MessageReceipt(sent.id, ReceiptState.DELIVERED, "", "", queued = false)

            val final = runBlocking {
                val waiting = async { receipts.awaitFinal(sent.id, STANDARD_WAIT_LIMIT) }
                yield()
                receipts.receivedFromTake(delivered, takeOpen = true)
                waiting.await()
            }

            assertEquals(delivered, final)
            assertEquals(0, server.requests.count { it.rawPath == INBOX_TAKE })
        }
    }

    @Test
    fun aFailedReceiptFromALiveTakeThrowsItsCodeAndReason() {
        FakeOrreryServer().use { server ->
            FakeInbox(server)
            val receipts = OrreryClient(server.baseUrl, device = CountingDevice()).receipts
            val sent = receipts.send(sendText("refused later"))
            receipts.receivedFromTake(sent, takeOpen = true)
            val failed = MessageReceipt(sent.id, ReceiptState.FAILED, "failed_precondition", "the pane is gone", queued = false)

            val outcome = runBlocking {
                val waiting = async { runCatching { receipts.awaitFinal(sent.id, STANDARD_WAIT_LIMIT) } }
                yield()
                receipts.receivedFromTake(failed, takeOpen = true)
                waiting.await()
            }

            val error = checkNotNull(outcome.exceptionOrNull()) as OrreryCallException
            assertEquals(Code.FAILED_PRECONDITION, error.code)
            assertEquals("the pane is gone", error.message)
        }
    }

    @Test
    fun aDeliveredReceiptFromATakeOfItsOwnEndsTheWaitAndSendsNoAck() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val receipts = OrreryClient(server.baseUrl, device = CountingDevice(takeCursor = 7L)).receipts
            val sent = receipts.send(sendText("taken"))
            val delivered = receiptProto(sent.id, ReceiptStateProto.RECEIPT_STATE_DELIVERED)

            val final = runBlocking {
                val waiting = async { receipts.awaitFinal(sent.id, STANDARD_WAIT_LIMIT) }
                inbox.pushReceipt(8L, delivered)
                waiting.await()
            }

            assertEquals(MessageReceipt(sent.id, ReceiptState.DELIVERED, "", "", queued = false), final)
            val take = server.requests.single { it.rawPath == INBOX_TAKE }
            val request = InboxTakeRequest.parseFrom(take.body.copyOfRange(ENVELOPE_HEADER_BYTES, take.body.size))
            assertEquals(7L, request.after)
            assertTrue(inbox.acked.isEmpty())
        }
    }

    @Test
    fun aWaitWithNoFinalReceiptThrowsNoAnswerWhenTheStandardLimitPasses() = runTest {
        FakeOrreryServer().use { server ->
            FakeInbox(server)
            val client = OrreryClient(server.baseUrl, device = CountingDevice())
            val sent = client.receipts.send(sendText("unanswered"))

            val outcome = runCatching {
                client.receipts.awaitFinal(sent.id, client.standardReadTimeoutMillis.milliseconds)
            }

            assertTrue(checkNotNull(outcome.exceptionOrNull()) is NoAnswerException)
        }
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test
    fun aFinalReceiptAfterTheStandardLimitStillEndsAComposeWait() = runTest {
        FakeOrreryServer().use { server ->
            FakeInbox(server)
            val client = OrreryClient(server.baseUrl, device = CountingDevice())
            val receipts = client.receipts
            val sent = receipts.send(sendText("composed"))
            receipts.receivedFromTake(sent, takeOpen = true)
            val delivered = MessageReceipt(sent.id, ReceiptState.DELIVERED, "", "", queued = false)

            val waiting = async { receipts.awaitFinal(sent.id, client.composeReadTimeoutMillis.milliseconds) }
            advanceTimeBy(client.standardReadTimeoutMillis.milliseconds + 1.seconds)
            assertFalse(waiting.isCompleted)
            receipts.receivedFromTake(delivered, takeOpen = true)

            assertEquals(delivered, waiting.await())
        }
    }

    @Test
    fun laterReceiptsAreTheReceiptsAfterTheCallAndNotTheSendsOwn() {
        FakeOrreryServer().use { server ->
            FakeInbox(server)
            val receipts = OrreryClient(server.baseUrl, device = CountingDevice()).receipts
            val sent = receipts.send(sendText("queued"))
            val later = receipts.laterReceipts(sent.id)
            val delivered = MessageReceipt(sent.id, ReceiptState.DELIVERED, "", "", queued = false)

            val received = runBlocking {
                val first = async { later.first() }
                yield()
                receipts.receivedFromTake(delivered, takeOpen = true)
                first.await()
            }

            assertEquals(delivered, received)
        }
    }
}
