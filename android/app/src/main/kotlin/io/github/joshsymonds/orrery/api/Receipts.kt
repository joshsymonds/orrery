package io.github.joshsymonds.orrery.api

import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage as ClientMessageProto
import kotlinx.coroutines.flow.Flow
import kotlin.time.Duration

/** How far a client message has got, as the server's ReceiptState names it. */
enum class ReceiptState { SENT, DELIVERED, FAILED, UNSPECIFIED }

/**
 * How far a client message has got, reported to the device that sent it. [code] and [reason] are set for a failed
 * message. [queued] is true when the host was not connected, or did not answer in time, so the message waits in the
 * host's inbox to land.
 */
data class MessageReceipt(
    val id: String,
    val state: ReceiptState,
    val code: String,
    val reason: String,
    val queued: Boolean,
)

/**
 * The client-message receipts of one [OrreryClient], which holds it as [OrreryClient.receipts]: sends, the wait for a
 * message's final receipt, and the receipts a message gets after it is sent.
 */
class Receipts internal constructor(private val client: OrreryClient) {
    /**
     * Sends [message] as an inbox message and returns its receipt. The message's id is [id] when one is given, else a
     * minted id; its device_seq is the device's next, and its composed time is now. Needs the client to name a device.
     */
    fun send(message: ClientMessageProto, id: String? = null): MessageReceipt = TODO("the receipts send")

    /** The final receipt of message [id], delivered or failed, or null when none came within [timeout]. */
    suspend fun awaitFinal(id: String, timeout: Duration): MessageReceipt? = TODO("the receipts final wait")

    /** The receipts message [id] gets after this call, in the order they come. */
    fun laterReceipts(id: String): Flow<MessageReceipt> = TODO("the receipts later flow")

    /** Hands a receipt a live Take took to the receipts; [takeOpen] says whether that Take is open. */
    fun receivedFromTake(receipt: MessageReceipt, takeOpen: Boolean) {
        TODO("the receipts hand-off from a Take")
    }
}
