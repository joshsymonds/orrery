package io.github.joshsymonds.orrery.api

import androidx.compose.runtime.ProvidableCompositionLocal
import androidx.compose.runtime.compositionLocalOf
import kotlinx.coroutines.flow.Flow

/**
 * The phone's live streams: the Events stream that changes the sessions list, the Inbox.Take stream that takes its
 * alerts, and the seq and conversation positions the screens hand it to ack. [run] runs while the app is started, in a
 * composition-scoped coroutine, so its waits are coroutine delays the Compose test clock drives.
 */
class LiveStreams(private val client: OrreryClient) {
    /** Each event that changes the sessions list, in seq order. */
    val listChanges: Flow<OrreryEvent>
        get() = TODO("the live streams' list changes")

    /** Each alert the inbox takes, in sequence order. */
    val alerts: Flow<InboxAlert>
        get() = TODO("the live streams' alerts")

    /** Hands the streams the seq that Sessions.List answered, the newest event the sessions reflect. */
    fun sessionsListed(seq: Long) {
        TODO("the live streams' Sessions.List seq")
    }

    /** Hands the streams the place the device has read a conversation to, to ack through Inbox.Ack. */
    fun conversationRead(ack: ConversationAck) {
        TODO("the live streams' conversation position")
    }

    /** Runs the streams until the coroutine running them is cancelled. */
    suspend fun run() {
        TODO("the live streams' run")
    }
}

/** The [LiveStreams] a screen reaches through composition, or null when no screen provides one. */
val LocalLiveStreams: ProvidableCompositionLocal<LiveStreams?> = compositionLocalOf { null }
