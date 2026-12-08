package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.HostEntry
import io.github.joshsymonds.orrery.api.KeysResult
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** The receipt the server answers a send with when the host queued it: the send is not yet delivered. */
private fun queuedReceipt(message: ClientMessage): MessageReceiptProto = MessageReceiptProto.newBuilder()
    .setId(message.id)
    .setState(ReceiptStateProto.RECEIPT_STATE_SENT)
    .setQueued(true)
    .build()

class HostsDroidOfflinePresenceTest {
    /** The device the client names, so its keys go as an inbox message. */
    private val device = object : ClientDevice {
        override val id = "example-device"
        override val name = "example phone"
        override fun nextDeviceSeq(): Long = 1L
    }

    @Test
    fun `host() maps heard, inboxQueued, inboxOldestAge and waiting as served`() {
        FakeOrreryServer().use { server ->
            server.respond(
                HOST_STATUS,
                HostStatusResponse.newBuilder()
                    .setHost("example-controller")
                    .addHosts(
                        HostEntryProto.newBuilder()
                            .setName(HOST)
                            .setReachable(true)
                            .setHeard(NOW - 5)
                            .setInboxQueued(4)
                            .setInboxOldestAge(130)
                            .setWaiting(true),
                    )
                    .build(),
            )

            val entry = OrreryClient(server.baseUrl).host()?.hosts?.single()

            assertEquals(
                HostEntry(HOST, 0.0, 0.0, true, heard = NOW - 5, inboxQueued = 4, inboxOldestAge = 130, waiting = true),
                entry,
            )
        }
    }

    @Test
    fun `sendText answered queued returns true`() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { message -> sentReceipt(message.id, queued = true) }

            assertTrue(OrreryClient(server.baseUrl, device = device).sendText("%3", HOST, "echo hi").queued)
        }
    }

    @Test
    fun `sendText answered not queued returns false`() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { message -> sentReceipt(message.id, queued = false) }

            assertFalse(OrreryClient(server.baseUrl, device = device).sendText("%3", HOST, "echo hi").queued)
        }
    }

    @Test
    fun `sendComposed answered queued returns true`() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { message -> sentReceipt(message.id, queued = true) }

            assertTrue(OrreryClient(server.baseUrl, device = device).sendComposed("%3", HOST, "echo hi").queued)
        }
    }

    @Test
    fun `sendComposed answered not queued returns false`() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { message -> sentReceipt(message.id, queued = false) }

            assertFalse(OrreryClient(server.baseUrl, device = device).sendComposed("%3", HOST, "echo hi").queued)
        }
    }

    @Test
    fun `sendKeys answered queued returns Queued`() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends(::queuedReceipt)

            val result = OrreryClient(server.baseUrl, device = device).sendKeys("%3", HOST, listOf("1"), null)

            assertEquals(KeysResult.Queued(inbox.sent.single().id), result)
        }
    }

    @Test
    fun `live host heard 5 s ago reads no words`() {
        val presence = presenceOf(listOf(entry(heard = NOW - 5)), HOST, NOW)

        assertFalse(presence.offline)
        assertNull(presenceWords(presence, NOW))
    }

    @Test
    fun `live host heard 59 s ago reads no words`() {
        val presence = presenceOf(listOf(entry(heard = NOW - 59)), HOST, NOW)

        assertFalse(presence.offline)
        assertNull(presenceWords(presence, NOW))
    }

    @Test
    fun `offline host heard 3 min ago reads 'offline · last heard 3 min ago'`() {
        val presence = presenceOf(listOf(entry(heard = NOW - 180)), HOST, NOW)

        assertTrue(presence.offline)
        assertEquals("offline · last heard 3 min ago", presenceWords(presence, NOW))
    }

    @Test
    fun `unreachable entry heard 10 s ago is offline`() {
        val presence = presenceOf(listOf(entry(heard = NOW - 10, reachable = false)), HOST, NOW)

        assertTrue(presence.offline)
        assertEquals("offline · last heard 10 s ago", presenceWords(presence, NOW))
    }

    @Test
    fun `unreachable entry never heard reads 'offline · never heard'`() {
        val presence = presenceOf(listOf(entry(heard = 0L, reachable = false)), HOST, NOW)

        assertTrue(presence.offline)
        assertEquals("offline · never heard", presenceWords(presence, NOW))
    }

    @Test
    fun `reachable entry never heard is live`() {
        val presence = presenceOf(listOf(entry(heard = 0L)), HOST, NOW)

        assertFalse(presence.offline)
        assertNull(presenceWords(presence, NOW))
    }

    @Test
    fun `flagged pane is offline even when its host was heard recently`() {
        val presence = presenceOf(listOf(entry(heard = NOW - 5)), HOST, NOW, flagged = true)

        assertTrue(presence.offline)
        assertEquals("offline · last heard 5 s ago", presenceWords(presence, NOW))
    }

    @Test
    fun `waiting host reads 'inbox 4 · oldest 2 min'`() {
        val presence = presenceOf(
            listOf(entry(heard = NOW - 5, inboxQueued = 4, inboxOldestAge = 130, waiting = true)),
            HOST,
            NOW,
        )

        assertTrue(presence.waiting)
        assertEquals("inbox 4 · oldest 2 min", inboxWords(presence))
    }

    @Test
    fun `host not waiting reads no inbox words`() {
        val presence = presenceOf(
            listOf(entry(heard = NOW - 5, inboxQueued = 4, inboxOldestAge = 130, waiting = false)),
            HOST,
            NOW,
        )

        assertFalse(presence.waiting)
        assertNull(inboxWords(presence))
    }

    @Test
    fun `offline host is never waiting even when its entry is`() {
        val presence = presenceOf(
            listOf(entry(heard = NOW - 180, inboxQueued = 4, inboxOldestAge = 130, waiting = true)),
            HOST,
            NOW,
        )

        assertTrue(presence.offline)
        assertFalse(presence.waiting)
        assertNull(inboxWords(presence))
    }

    private fun entry(
        heard: Long,
        reachable: Boolean = true,
        inboxQueued: Int = 0,
        inboxOldestAge: Long = 0L,
        waiting: Boolean = false,
    ): HostEntry = HostEntry(
        name = HOST,
        loadPercent = 0.0,
        memoryPercent = 0.0,
        reachable = reachable,
        heard = heard,
        inboxQueued = inboxQueued,
        inboxOldestAge = inboxOldestAge,
        waiting = waiting,
    )

    /** The receipt the server answers a send of message [id] with: sent, and queued when [queued]. */
    private fun sentReceipt(id: String, queued: Boolean): MessageReceiptProto =
        MessageReceiptProto.newBuilder()
            .setId(id)
            .setState(ReceiptStateProto.RECEIPT_STATE_SENT)
            .setQueued(queued)
            .build()

    private companion object {
        const val NOW = 1_000L
        const val HOST = "example-remote"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
    }
}
