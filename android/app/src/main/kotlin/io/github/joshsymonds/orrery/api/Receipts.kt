package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage as ClientMessageProto
import java.io.IOException
import java.net.SocketTimeoutException
import java.util.UUID
import kotlinx.coroutines.TimeoutCancellationException
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeout
import kotlin.time.Duration

private const val MILLIS_PER_SECOND = 1_000L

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

/** The id and device_seq a send went as when it got no answer, which the next send of the same body reuses. */
private class KeptSend(val id: String, val deviceSeq: Long)

/**
 * The receipts so far, by message id, oldest first, and whether a live Take is open: what the Take that last handed a
 * receipt said of itself.
 */
private data class Held(val receipts: Map<String, List<MessageReceipt>> = emptyMap(), val liveTakeOpen: Boolean = false)

/**
 * The client-message receipts of one [OrreryClient], which holds it as [OrreryClient.receipts]: sends, the wait for a
 * message's final receipt, and the receipts a message gets after it is sent.
 */
class Receipts internal constructor(private val client: OrreryClient) {
    /** Every receipt so far and whether a live Take is open. The waits and the later flows watch it. */
    private val held = MutableStateFlow(Held())

    /** The body of each send that got no answer, with the id and device_seq it went as. Any answer forgets it. */
    private val keptByBody = HashMap<ClientMessageProto, KeptSend>()

    /**
     * Sends [message] as an inbox message and returns its receipt. The message's id is [id] when one is given, else the id
     * of the last send of the same body that got no answer, else a minted id. Its device_seq is the device's next, or the
     * one a kept id already took; its composed time is now. Needs the client to name a device.
     * Throws [NoAnswerException] when no answer came, and keeps the id for the next send of the body.
     */
    fun send(message: ClientMessageProto, id: String? = null): MessageReceipt {
        val body = message.toBuilder().clearId().clearDeviceSeq().clearComposed().build()
        val kept = synchronized(keptByBody) { keptByBody[body] }
        val messageId = id ?: kept?.id ?: UUID.randomUUID().toString()
        val sent = prepare(body, messageId, kept?.takeIf { it.id == messageId }?.deviceSeq)
        val receipt = try {
            sendPrepared(sent)
        } catch (e: NoAnswerException) {
            synchronized(keptByBody) { keptByBody[body] = KeptSend(messageId, sent.deviceSeq) }
            throw e
        } catch (e: OrreryCallException) {
            forget(body)
            throw e
        }
        forget(body)
        return receipt
    }

    // A session draft saves the complete message before its first network call and owns its retries.
    internal fun prepare(body: ClientMessageProto, id: String, seq: Long? = null): ClientMessageProto {
        val device = checkNotNull(client.device) { "this client names no device" }
        return body.toBuilder()
            .setId(id)
            .setDeviceSeq(seq ?: device.nextDeviceSeq())
            .setComposed(System.currentTimeMillis() / MILLIS_PER_SECOND)
            .build()
    }

    internal fun sendPrepared(sent: ClientMessageProto): MessageReceipt {
        val receipt = client.sendInboxMessage(sent)
        if (sent.hasSay() && (receipt.id != sent.id || receipt.state == ReceiptState.UNSPECIFIED)) {
            throw NoAnswerException(IOException("no matching receipt for message ${sent.id}"))
        }
        record(receipt)
        return receipt
    }

    /**
     * The id a send of [message] goes as when none is given: the id of the last send of the same body that got no answer,
     * which the next send of the body reuses, else a minted id. Asking keeps nothing, so a caller can hold a send by the id
     * before it is made, and the send then reuses the id [send] keeps for the body.
     */
    fun idFor(message: ClientMessageProto): String {
        val body = message.toBuilder().clearId().clearDeviceSeq().clearComposed().build()
        return synchronized(keptByBody) { keptByBody[body]?.id } ?: UUID.randomUUID().toString()
    }

    /**
     * The final receipt of message [id], delivered or failed. A send's own receipt that is final counts, else the wait
     * takes the receipt a live Take hands over, or while no live Take is open, one a Take of its own takes from the stored
     * cursor. A failed message throws [OrreryCallException] with the Connect code it names and its reason as the message.
     * [timeout] is the read timeout of the tier the send went on. Throws [NoAnswerException] when no final receipt comes
     * within it.
     */
    suspend fun awaitFinal(id: String, timeout: Duration): MessageReceipt {
        val final = held.value.finalOf(id) ?: try {
            withTimeout(timeout) { awaitOnLive(id) }
        } catch (_: TimeoutCancellationException) {
            throw NoAnswerException(SocketTimeoutException("no final receipt for message $id"))
        } catch (e: SocketTimeoutException) {
            throw NoAnswerException(e)
        }
        if (final.state == ReceiptState.FAILED) throw failure(final)
        return final
    }

    /**
     * The receipts message [id] gets after this call, in the order they come, until the collector stops. A receipt the
     * message already had at the call is not among them.
     */
    fun laterReceipts(id: String): Flow<MessageReceipt> {
        val seen = held.value.receipts[id].orEmpty().size
        return flow {
            var next = seen
            held.collect { state ->
                val receipts = state.receipts[id].orEmpty()
                while (next < receipts.size) emit(receipts[next++])
            }
        }
    }

    /** Hands a receipt a live Take took to the receipts; [takeOpen] says whether that Take is open. */
    fun receivedFromTake(receipt: MessageReceipt, takeOpen: Boolean) {
        held.update { it.copy(receipts = it.receipts.appended(receipt), liveTakeOpen = takeOpen) }
    }

    /**
     * Waits for the final receipt of [id] as the receipts hold it. While no live Take is open, a Take of its own runs
     * alongside the wait, from the stored cursor. It sends no Ack, so the cursor stays where the holder left it, and it
     * is closed once the wait has its receipt or ends.
     */
    private suspend fun awaitOnLive(id: String): MessageReceipt = coroutineScope {
        val ownTake = launch {
            held.map { it.liveTakeOpen }.distinctUntilChanged().collectLatest { open ->
                if (!open) {
                    client.takeInbox(after = client.device?.takeCursor ?: 0L).collect { item ->
                        val entry = item.entry
                        if (entry is InboxEntry.Receipt) record(entry.receipt)
                    }
                }
            }
        }
        try {
            held.map { it.finalOf(id) }.filterNotNull().first()
        } finally {
            ownTake.cancel()
        }
    }

    private fun record(receipt: MessageReceipt) {
        held.update { it.copy(receipts = it.receipts.appended(receipt)) }
    }

    private fun forget(body: ClientMessageProto) {
        synchronized(keptByBody) { keptByBody.remove(body) }
    }
}

/** The first final receipt of message [id] held so far, delivered or failed, or null while it has none. */
private fun Held.finalOf(id: String): MessageReceipt? =
    receipts[id].orEmpty().firstOrNull { it.state == ReceiptState.DELIVERED || it.state == ReceiptState.FAILED }

/**
 * These receipts with [receipt] added to its message's. A receipt that repeats its message's last one is not added
 * again: the same receipt came from two Takes, or from a send and a Take.
 */
private fun Map<String, List<MessageReceipt>>.appended(receipt: MessageReceipt): Map<String, List<MessageReceipt>> {
    val receipts = this[receipt.id].orEmpty()
    return if (receipts.lastOrNull() == receipt) this else this + (receipt.id to receipts + receipt)
}

/** The error a failed message's final receipt surfaces as: the Connect code it names, with its reason as the message. */
internal fun failure(receipt: MessageReceipt): OrreryCallException {
    val code = Code.entries.firstOrNull { it.codeName == receipt.code } ?: Code.UNKNOWN
    return OrreryCallException(code, receipt.reason.ifEmpty { code.codeName })
}
