package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.api.failure
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import java.util.UUID

/** The device and controller are request context, outside the serialized message. */
internal class PendingSay(val controller: String, val device: String, val message: ClientMessage)

/** Only an explicit send of the unchanged draft retries the message saved before the first attempt. */
class SessionSender(
    private val client: OrreryClient,
    private val sessionId: String,
    private val draft: DockDraft = DockDraft(),
    private val observedPromptId: String = "",
    private val newPromptId: () -> String = { UUID.randomUUID().toString() },
) {
    /** A kept notification reply names its own [id]. [announce] hears the id before the send goes out. */
    fun send(text: String, id: String? = null, announce: (String) -> Unit = {}): SentMessage {
        val device = checkNotNull(client.device).id
        val retry = draft.pendingSay?.takeIf {
            it.controller == client.controllerKey && it.device == device &&
                it.message.say.id == sessionId && it.message.say.text == text && (id == null || it.message.id == id)
        }
        val promptId = retry?.message?.id ?: id ?: newPromptId()
        announce(promptId)
        val message = retry?.message ?: client.receipts.prepare(
            client.sayMessage(sessionId, text, promptId, observedPromptId), promptId,
        )
        draft.keepSay(PendingSay(client.controllerKey, device, message))
        val receipt = client.receipts.sendPrepared(message)
        val failed = receipt.state == ReceiptState.FAILED
        val draftSettled = draft.settleSay(promptId, failed)
        if (failed) throw failure(receipt)
        return SentMessage(id = promptId, queued = receipt.queued, draftSettled = draftSettled)
    }
}
