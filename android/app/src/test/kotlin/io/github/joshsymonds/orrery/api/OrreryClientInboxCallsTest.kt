package io.github.joshsymonds.orrery.api

import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertCleared
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.DeviceKind
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionAdded
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchResponse
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

private const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
private const val ENVELOPE_HEADER_BYTES = 5

class OrreryClientInboxCallsTest {
    private val device = object : ClientDevice {
        override val id = "example-device"
        override val name = "example phone"
        override fun nextDeviceSeq(): Long = 1L
    }

    @Test
    fun registerSendsTheNamedDeviceWithItsPushEndpoint() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)

            OrreryClient(server.baseUrl, device = device).registerDevice(push = "https://example.test/push")

            val registered = inbox.registered.single()
            assertEquals("example-device", registered.id)
            assertEquals("example phone", registered.name)
            assertEquals(DeviceKind.DEVICE_KIND_ANDROID, registered.kind)
            assertEquals("https://example.test/push", registered.push)
        }
    }

    @Test
    fun aNamedDeviceIsInTheHeaderOfEveryCallAndAClientWithoutOneSendsNone() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).take.end()

            val named = OrreryClient(server.baseUrl, device = device)
            named.registerDevice(push = "")
            named.ackInbox(through = 3L, conversations = emptyList())
            named.reportPresence(inputAgeMillis = 250L, foreground = true)
            runBlocking { named.takeInbox(after = 0L).toList() }
            OrreryClient(server.baseUrl).reportPresence(inputAgeMillis = 0L, foreground = false)

            val headers = server.requests.map { it.rawPath to it.headers["x-orrery-device"] }
            assertEquals(
                listOf(
                    "/orrery.v1.Devices/Register" to "example-device",
                    "/orrery.v1.Inbox/Ack" to "example-device",
                    "/orrery.v1.Presence/Report" to "example-device",
                    "/orrery.v1.Inbox/Take" to "example-device",
                    "/orrery.v1.Presence/Report" to null,
                ),
                headers,
            )
        }
    }

    @Test
    fun sendRecordsTheMessageAndReturnsTheReceiptTheServerAnswers() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message ->
                MessageReceiptProto.newBuilder()
                    .setId(message.id)
                    .setState(ReceiptStateProto.RECEIPT_STATE_DELIVERED)
                    .setQueued(true)
                    .build()
            }
            val message = ClientMessage.newBuilder().setId("example-message").setDeviceSeq(1L).build()

            val receipt = OrreryClient(server.baseUrl, device = device).sendInboxMessage(message)

            assertEquals(MessageReceipt("example-message", ReceiptState.DELIVERED, "", "", queued = true), receipt)
            assertEquals(listOf("example-message"), inbox.sent.map { it.id })
        }
    }

    @Test
    fun takeStreamsItsItemsInSequenceOrderAsTheTestPushedThem() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.pushAlert(1L, Alert.newBuilder().setId("example-alert").setTitle("example").build())
            inbox.pushKeepalive(1L)
            inbox.pushCleared(2L, AlertCleared.newBuilder().setId("example-alert").setReason("answered").build())
            inbox.take.end()

            val items = runBlocking { OrreryClient(server.baseUrl, device = device).takeInbox(after = 0L).toList() }

            assertEquals(
                listOf(
                    InboxItem(
                        1L,
                        InboxEntry.Alert(
                            InboxAlert(
                                id = "example-alert",
                                key = "",
                                state = "",
                                title = "example",
                                body = "",
                                block = "",
                                message = 0L,
                                time = 0L,
                                quiet = false,
                                seen = 0L,
                            ),
                        ),
                    ),
                    InboxItem(1L, InboxEntry.Keepalive),
                    InboxItem(2L, InboxEntry.Cleared(id = "example-alert", reason = "answered", seen = 0L)),
                ),
                items,
            )
        }
    }

    @Test
    fun ackCarriesItsThroughSeqAndTheConversationPositions() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)

            OrreryClient(server.baseUrl, device = device).ackInbox(
                through = 7L,
                conversations = listOf(
                    ConversationAck(pane = "%3", host = "example-host", session = "", transcript = "example", seq = 42L),
                ),
            )

            val ack = inbox.acked.single()
            assertEquals(7L, ack.through)
            val conversation = ack.conversationsList.single()
            assertEquals("%3", conversation.pane)
            assertEquals("example-host", conversation.host)
            assertEquals(42L, conversation.seq)
        }
    }

    @Test
    fun watchStreamsEventsFromTheAfterSeqWithTheirSessionAndPayloadCase() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.watch.push(
                WatchResponse.newBuilder()
                    .setSeq(5L)
                    .setSessionId("example-session")
                    .setSessionAdded(SessionAdded.getDefaultInstance())
                    .build(),
            )
            inbox.watch.end()

            val events = runBlocking { OrreryClient(server.baseUrl).watchEvents(after = 4L).toList() }

            assertEquals(listOf(OrreryEvent(5L, "example-session", WatchResponse.EventCase.SESSION_ADDED)), events)
            // A stream's request is one envelope: a flag byte and a big-endian length, then the message.
            val body = server.requests.single().body
            assertEquals(4L, WatchRequest.parseFrom(body.copyOfRange(ENVELOPE_HEADER_BYTES, body.size)).after)
        }
    }

    @Test
    fun sessionsSeqIsTheSeqThatSessionsListAnswers() {
        FakeOrreryServer().use { server ->
            server.respond(SESSIONS_LIST, ListResponse.newBuilder().setSeq(42L).build())

            assertEquals(42L, OrreryClient(server.baseUrl).sessionsSeq())
        }
    }

    @Test
    fun aClientWithoutADeviceSendsNoDeviceHeader() {
        FakeOrreryServer().use { server ->
            server.respond(SESSIONS_LIST, ListResponse.newBuilder().setSeq(1L).build())

            OrreryClient(server.baseUrl).sessionsSeq()

            assertNull(server.requests.single().headers["x-orrery-device"])
        }
    }
}
