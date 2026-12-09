package io.github.joshsymonds.orrery.api

import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertCleared
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.Device
import io.github.joshsymonds.orrery.gen.orrery.v1.DevicesRegisterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DevicesRegisterResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxAckRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxAckResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxTakeResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PresenceReportRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PresenceReportResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import java.util.concurrent.CopyOnWriteArrayList

private const val DEVICES_REGISTER = "/orrery.v1.Devices/Register"
private const val INBOX_TAKE = "/orrery.v1.Inbox/Take"
private const val INBOX_ACK = "/orrery.v1.Inbox/Ack"
private const val INBOX_SEND = "/orrery.v1.Inbox/Send"
private const val INBOX_LIST = "/orrery.v1.Inbox/List"
private const val EVENTS_WATCH = "/orrery.v1.Events/Watch"
private const val PRESENCE_REPORT = "/orrery.v1.Presence/Report"

/**
 * The inbox procedures of a [FakeOrreryServer], scripted. Devices.Register, Inbox.Send, Inbox.Ack and Presence.Report
 * record each request, and each answers as the server would; Inbox.List answers the alerts set with [listAlerts]; and
 * Inbox.Take and Events.Watch are live streams the test pushes into, with [take] and [watch].
 */
class FakeInbox(server: FakeOrreryServer) {
    private val registrations = CopyOnWriteArrayList<DevicesRegisterRequest>()
    private val sends = CopyOnWriteArrayList<ClientMessage>()
    private val acks = CopyOnWriteArrayList<InboxAckRequest>()
    private val reports = CopyOnWriteArrayList<PresenceReportRequest>()

    @Volatile private var listed: List<Alert> = emptyList()

    @Volatile private var ackReply: (InboxAckRequest) -> Reply = {
        Reply.Message(InboxAckResponse.getDefaultInstance(), 0L)
    }

    @Volatile private var reply: (ClientMessage) -> Reply = { message ->
        val receipt = MessageReceiptProto.newBuilder()
            .setId(message.id)
            .setState(ReceiptStateProto.RECEIPT_STATE_SENT)
            .build()
        Reply.Message(InboxSendResponse.newBuilder().setReceipt(receipt).build(), 0L)
    }

    /** The Devices.Register requests the server has received, in order. */
    val registered: List<DevicesRegisterRequest> get() = registrations.toList()

    /** The client messages the server has received through Inbox.Send, in order. */
    val sent: List<ClientMessage> get() = sends.toList()

    /** The Inbox.Ack requests the server has received, in order. */
    val acked: List<InboxAckRequest> get() = acks.toList()

    /** The Presence.Report requests the server has received, in order. */
    val reported: List<PresenceReportRequest> get() = reports.toList()

    /** The Inbox.Take stream: the items and keepalives the test pushes, and the end it ends. */
    val take = server.live(INBOX_TAKE)

    /** The Events.Watch stream: the events the test pushes, and the end it ends. */
    val watch = server.live(EVENTS_WATCH)

    init {
        server.route(DEVICES_REGISTER) { request ->
            val message = DevicesRegisterRequest.parseFrom(request.body)
            registrations.add(message)
            val device = Device.newBuilder()
                .setId(message.id)
                .setKind(message.kind)
                .setName(message.name)
                .setPush(message.push)
                .build()
            Reply.Message(DevicesRegisterResponse.newBuilder().setDevice(device).build(), 0L)
        }
        server.route(INBOX_SEND) { request ->
            val message = InboxSendRequest.parseFrom(request.body).message
            sends.add(message)
            reply(message)
        }
        server.route(INBOX_ACK) { request ->
            val message = InboxAckRequest.parseFrom(request.body)
            acks.add(message)
            ackReply(message)
        }
        server.route(INBOX_LIST) {
            Reply.Message(InboxListResponse.newBuilder().addAllAlerts(listed).build(), 0L)
        }
        server.route(PRESENCE_REPORT) { request ->
            reports.add(PresenceReportRequest.parseFrom(request.body))
            Reply.Message(PresenceReportResponse.getDefaultInstance(), 0L)
        }
    }

    /** Answers each Inbox.Send with the receipt [answer] chooses for its message. Unset, a message is answered as sent. */
    fun answerSends(answer: (ClientMessage) -> MessageReceiptProto) {
        reply = { message -> Reply.Message(InboxSendResponse.newBuilder().setReceipt(answer(message)).build(), 0L) }
    }

    /**
     * Answers each Inbox.Send with the [Reply] [answer] chooses for its message: a receipt, a Connect error, or
     * [Reply.Drop], whose connection closes with no answer. Each send is still among [sent], whatever it gets.
     */
    fun replySends(answer: (ClientMessage) -> Reply) {
        reply = answer
    }

    /** Answers each Inbox.List with the alerts [alerts], in order. Until it is set, Inbox.List answers none. */
    fun listAlerts(vararg alerts: Alert) {
        listed = alerts.toList()
    }

    /**
     * Answers each Inbox.Ack with the [Reply] [answer] chooses for its request: a success, a Connect error, or
     * [Reply.Drop]. Each ack is still among [acked], whatever it gets. Unset, an ack is answered as received.
     */
    fun replyAcks(answer: (InboxAckRequest) -> Reply) {
        ackReply = answer
    }

    /** Pushes an alert raised or changed, at [seq], into the Inbox.Take stream. */
    fun pushAlert(seq: Long, alert: Alert) {
        take.push(InboxTakeResponse.newBuilder().setSeq(seq).setAlert(alert).build())
    }

    /** Pushes an alert cleared, at [seq], into the Inbox.Take stream. */
    fun pushCleared(seq: Long, cleared: AlertCleared) {
        take.push(InboxTakeResponse.newBuilder().setSeq(seq).setCleared(cleared).build())
    }

    /** Pushes the receipt of a message the device sent, at [seq], into the Inbox.Take stream. */
    fun pushReceipt(seq: Long, receipt: MessageReceiptProto) {
        take.push(InboxTakeResponse.newBuilder().setSeq(seq).setReceipt(receipt).build())
    }

    /** Pushes a keepalive, at [seq], into the Inbox.Take stream: no item is waiting. */
    fun pushKeepalive(seq: Long) {
        take.push(InboxTakeResponse.newBuilder().setSeq(seq).setNone(true).build())
    }
}
