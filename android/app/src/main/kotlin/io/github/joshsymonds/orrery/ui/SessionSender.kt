package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.OrreryClient
import java.io.IOException
import java.util.UUID

/**
 * Sends composed text to one headless session. A send goes as [id] when the caller names one, as a kept reply does. Else
 * a retry of the text whose send failed reuses that send's prompt id, so the session records the prompt once; any other
 * send takes a fresh id. A failed send is rethrown unchanged, so the composer keeps its draft. A send answers the message
 * it went as, whose id is the prompt id it was sent under.
 */
class SessionSender(
    private val client: OrreryClient,
    private val sessionId: String,
    private val newPromptId: () -> String = { UUID.randomUUID().toString() },
) {
    private var failed: FailedSend? = null

    /** Sends [text] as [id] when one is given, and [announce] hears its prompt id before the send goes out. */
    fun send(text: String, id: String? = null, announce: (String) -> Unit = {}): SentMessage {
        val pending = failed
        val promptId = id ?: if (pending != null && pending.text == text) pending.promptId else newPromptId()
        announce(promptId)
        val queued = try {
            client.say(sessionId, text, promptId)
        } catch (error: IOException) {
            failed = FailedSend(text, promptId)
            throw error
        }
        failed = null
        return SentMessage(id = promptId, queued = queued)
    }

    private class FailedSend(val text: String, val promptId: String)
}
