package io.github.joshsymonds.orrery.api

import androidx.compose.runtime.ProvidableCompositionLocal
import androidx.compose.runtime.compositionLocalOf
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchResponse
import java.io.IOException
import java.util.Collections
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.selects.select
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull

/** How long Inbox.Take may go with no item, a keepalive included, before both streams open again: three keepalives. */
private const val TAKE_SILENCE_MILLIS = 15_000L

/** How long a stream that ended on its own waits before it is opened again. */
private const val REOPEN_DELAY_MILLIS = 1_000L

/** How long the acks gather what was taken and handed before one Ack is sent. */
private const val ACK_BATCH_MILLIS = 1_000L

/** How often the phone reports that it is in the foreground while it runs. */
private const val PRESENCE_INTERVAL_MILLIS = 30_000L

/** A change the sessions list has to show: it is read again, for [Refresh], or an event changes its rows. */
sealed interface ListChange {
    /** The list is read again: the streams started, or one was opened again. */
    data object Refresh : ListChange

    /** An event that changes the rows of the list. */
    data class Event(val event: OrreryEvent) : ListChange
}

/**
 * The phone's live streams: the Events stream that changes the sessions list, the Inbox.Take stream that takes its
 * alerts and receipts, and the seq and conversation positions the screens hand it to ack. [run] runs while the app is
 * started, in a composition-scoped coroutine, so its waits are coroutine delays the Compose test clock drives.
 *
 * Inbox.Take resumes from the cursor [identity] keeps; Events.Watch resumes from the newest seq handed over by
 * [sessionsListed] or delivered. Each stream is opened again from its cursor when it ends. Take is also opened again,
 * with Events.Watch, when it has gone 15 seconds with no item, a keepalive included. Before each Take is opened, the open
 * alerts are read into [book]. Each alert Take gives is recorded in [book] and acked delivered; its notification is posted
 * by its push, not by the streams, and [shade] cancels it when the alert is seen or cleared.
 */
class LiveStreams(
    private val client: OrreryClient,
    private val identity: DeviceIdentity,
    val book: AlertBook,
    private val shade: AlertShade,
) {
    companion object {
        /** The [LiveStreams.run] calls in this process that have not returned, each as a job of its own. */
        private val runs: MutableSet<Job> = Collections.newSetFromMap(ConcurrentHashMap())

        /**
         * Whether the app is started: a [LiveStreams.run] is running in this process, so a push posted now is seen. A run
         * counts from its start until its finally returns it, and stops counting as soon as its coroutine is cancelled, so a
         * cancelled run never keeps the app started.
         */
        val started: Boolean get() = runs.any { it.isActive }
    }

    private val listSignals = Channel<ListChange>(Channel.UNLIMITED)

    /** Each change the sessions list has to show, in order: a refresh, or an event that changes its rows. */
    val listChanges: Flow<ListChange> = listSignals.receiveAsFlow()

    fun refreshList() {
        listSignals.trySend(ListChange.Refresh)
    }

    /** The seq Events.Watch resumes after, or null before a Sessions.List read or an event has given one. */
    private val watchSeq = MutableStateFlow<Long?>(null)

    /** Asks Events.Watch to open again now, from its cursor: Take has gone silent. */
    private val watchRestart = Channel<Unit>(Channel.CONFLATED)

    /** What Inbox.Take has taken and the conversation places handed over, until an Ack sends them. */
    private val acks = Acks(identity.takeCursor)

    /** Wakes the acks: an item was taken, or a place was handed over. */
    private val ackWake = Channel<Unit>(Channel.CONFLATED)

    /** Hands the streams the seq that Sessions.List answered, the newest event the sessions reflect. */
    fun sessionsListed(seq: Long) {
        watchSeq.update { maxOf(it ?: seq, seq) }
    }

    /** Hands the streams the place the device has read a conversation to, to ack through Inbox.Ack. */
    fun conversationRead(ack: ConversationAck) {
        acks.read(ack)
        ackWake.trySend(Unit)
    }

    /** Marks the alerts [ids] seen: each is acked seen and its notification cancelled, and the acks go in the next Ack. */
    fun alertSeen(ids: List<String>) {
        book.ackAll(ids, AlertAckState.SEEN)
        for (id in ids) shade.cancel(id)
        ackWake.trySend(Unit)
    }

    /**
     * Runs the streams until the coroutine running them is cancelled. Every stream is closed, and the phone's last
     * foreground report is sent, before this returns. While it runs, [started] is true.
     */
    suspend fun run() {
        // A job of its own under the caller's, so cancelling the caller cancels it at once, before the finally runs.
        val running = Job(currentCoroutineContext()[Job])
        runs.add(running)
        try {
            coroutineScope {
                refreshList()
                launch { reportForeground() }
                launch { takeLoop() }
                launch { watchLoop() }
                launch { ackLoop() }
            }
        } finally {
            runs.remove(running)
            running.complete()
        }
    }

    /** Reports the phone in the foreground when it starts and every 30 seconds, and out of it when it stops. */
    private suspend fun reportForeground() {
        try {
            reportPresence(foreground = true)
            while (true) {
                delay(PRESENCE_INTERVAL_MILLIS)
                reportPresence(foreground = true)
            }
        } finally {
            withContext(NonCancellable) { reportPresence(foreground = false) }
        }
    }

    /**
     * One Presence.Report. It names no viewing key and an input age of Long.MAX_VALUE, so serve forwards no input and
     * the phone is never the desk. A report that fails is not retried: the next interval reports again.
     */
    private suspend fun reportPresence(foreground: Boolean) {
        withContext(Dispatchers.IO) {
            try {
                client.reportPresence(inputAgeMillis = Long.MAX_VALUE, foreground = foreground)
            } catch (e: IOException) {
                // A failed report is not sent again: the next interval reports the foreground, and a stop ends it.
            }
        }
    }

    /**
     * Opens Inbox.Take from the cursor each time it has ended, and at once when it has been silent for 15 seconds. The open
     * alerts are read before each open.
     */
    private suspend fun takeLoop() {
        var retryMillis = REOPEN_DELAY_MILLIS
        var reopened = false
        while (true) {
            if (reopened) refreshList()
            reopened = true
            listAlerts()
            when (openTake()) {
                TakeEnd.EMPTY -> {
                    delay(retryMillis)
                    retryMillis = minOf(60_000L, retryMillis * 2)
                }
                TakeEnd.ENDED -> {
                    retryMillis = REOPEN_DELAY_MILLIS
                    delay(retryMillis)
                }
                TakeEnd.SILENT -> {
                    retryMillis = REOPEN_DELAY_MILLIS
                    watchRestart.trySend(Unit)
                }
            }
        }
    }

    /** Reads the open alerts into the book, as Inbox.List answers them. A read that fails leaves the book as it is. */
    private suspend fun listAlerts() {
        val alerts = try {
            withContext(Dispatchers.IO) { client.listInbox() }
        } catch (e: IOException) {
            return
        }
        withContext(Dispatchers.IO) { book.listed(alerts) }
    }

    /** Opens Inbox.Take from the cursor, and handles its items until it ends or goes silent. */
    private suspend fun openTake(): TakeEnd = coroutineScope {
        val items = Channel<InboxItem>(Channel.BUFFERED)
        val reader = readInto(items) { client.takeInbox(acks.through()) }
        try {
            awaitTakeEnd(items)
        } finally {
            reader.cancel()
        }
    }

    private suspend fun awaitTakeEnd(items: ReceiveChannel<InboxItem>): TakeEnd {
        var end = TakeEnd.EMPTY
        while (true) {
            // Each item restarts the wait, so the silence is the time since the last one, keepalives included.
            val received = withTimeoutOrNull(TAKE_SILENCE_MILLIS) { items.receiveCatching() } ?: return TakeEnd.SILENT
            if (received.isClosed) return end
            end = TakeEnd.ENDED
            handleTake(received.getOrThrow())
        }
    }

    private suspend fun handleTake(item: InboxItem) {
        when (val entry = item.entry) {
            is InboxEntry.Alert -> {
                withContext(Dispatchers.IO) { takeAlert(entry.alert, item.seq) }
                taken(item.seq)
            }
            is InboxEntry.Cleared -> {
                withContext(Dispatchers.IO) { book.cleared(entry.id, entry.seen) }
                shade.cancel(entry.id)
                taken(item.seq)
            }
            is InboxEntry.Receipt -> {
                client.receipts.receivedFromTake(entry.receipt, takeOpen = true)
                taken(item.seq)
            }
            InboxEntry.Keepalive -> Unit
        }
    }

    /**
     * Records [alert], taken at [seq], and queues its delivered ack. It posts nothing: the alert's push posts its
     * notification, and acks it seen when that posts while the app is started.
     */
    private fun takeAlert(alert: InboxAlert, seq: Long) {
        book.taken(alert, seq, delivered = true)
    }

    private fun taken(seq: Long) {
        acks.took(seq)
        ackWake.trySend(Unit)
    }

    /** Opens Events.Watch from its seq each time it has ended, with a pause after an end, and at once when told to. */
    private suspend fun watchLoop() {
        var reopened = false
        while (true) {
            if (reopened) refreshList()
            reopened = true
            if (openWatch() == WatchEnd.ENDED) delay(REOPEN_DELAY_MILLIS)
        }
    }

    /** Opens Events.Watch from the newest seq once one is known, and handles its events until it ends or restarts. */
    private suspend fun openWatch(): WatchEnd {
        val after = watchSeq.filterNotNull().first()
        // A restart asked for before this open is met by this open.
        watchRestart.tryReceive()
        return coroutineScope {
            val events = Channel<WatchResponse>(Channel.UNLIMITED)
            val reader = readInto(events) { client.watchMessages(after) }
            try {
                awaitWatchEnd(events)
            } finally {
                reader.cancel()
            }
        }
    }

    private suspend fun awaitWatchEnd(events: ReceiveChannel<WatchResponse>): WatchEnd {
        while (true) {
            val end: WatchEnd? = select {
                events.onReceiveCatching { result ->
                    if (result.isClosed) {
                        WatchEnd.ENDED
                    } else {
                        handleEvent(result.getOrThrow())
                        null
                    }
                }
                watchRestart.onReceive { WatchEnd.RESTARTED }
            }
            if (end != null) return end
        }
    }

    private fun handleEvent(event: WatchResponse) {
        watchSeq.update { maxOf(it ?: event.seq, event.seq) }
        if (event.changesRows()) {
            listSignals.trySend(ListChange.Event(OrreryEvent(event.seq, event.sessionId, event.eventCase)))
        }
    }

    /**
     * Sends one Ack for each batch: the newest seq taken and the newest place per conversation handed over since the
     * last Ack, with the alert acks the book holds. The batch waits [ACK_BATCH_MILLIS] after the first thing in it, so
     * items taken together share one Ack. An alert ack leaves the book when an Ack carrying it succeeds, and stays when
     * it fails, so the next Ack carries it. An Ack with no batch sends through 0, which asks for no item.
     */
    private suspend fun ackLoop() {
        while (true) {
            ackWake.receive()
            delay(ACK_BATCH_MILLIS)
            val batch = acks.takeBatch()
            val alerts = book.pendingAcks()
            if (batch == null && alerts.isEmpty()) continue
            if (batch != null) identity.takeCursor = batch.through
            if (sendAck(batch?.through ?: 0L, batch?.places.orEmpty(), alerts)) {
                if (alerts.isNotEmpty()) withContext(Dispatchers.IO) { book.acksSent(alerts) }
            } else {
                // The batch goes again after a pause, with whatever is handed meanwhile.
                batch?.let { acks.restore(it) }
                delay(REOPEN_DELAY_MILLIS)
                ackWake.trySend(Unit)
            }
        }
    }

    private suspend fun sendAck(through: Long, places: List<ConversationAck>, alerts: List<AlertAck>): Boolean =
        withContext(Dispatchers.IO) {
            try {
                client.ackInbox(through, places, alerts)
                true
            } catch (e: IOException) {
                false
            }
        }

    private enum class TakeEnd { EMPTY, ENDED, SILENT }

    private enum class WatchEnd { ENDED, RESTARTED }

    /** The newest seq taken, whether anything is pending since the last Ack, and the newest place per conversation. */
    private class Acks(cursor: Long) {
        private val lock = Any()
        private var through = cursor
        private var pending = false
        private val places = LinkedHashMap<ConversationAck, ConversationAck>()

        fun through(): Long = synchronized(lock) { through }

        fun took(seq: Long) = synchronized(lock) {
            through = maxOf(through, seq)
            pending = true
        }

        fun read(ack: ConversationAck) = synchronized(lock) {
            place(ack)
            pending = true
        }

        /** The batch of the next Ack, which clears what it carries, or null when nothing is pending. */
        fun takeBatch(): AckBatch? = synchronized(lock) {
            if (!pending) {
                null
            } else {
                pending = false
                AckBatch(through, places.values.toList()).also { places.clear() }
            }
        }

        /** Puts back a batch whose Ack failed, so the next Ack carries it. */
        fun restore(batch: AckBatch) = synchronized(lock) {
            pending = true
            batch.places.forEach { place(it) }
        }

        /** Keeps [ack] as its conversation's place when it is the newest seen for that conversation and transcript. */
        private fun place(ack: ConversationAck) {
            val conversation = ack.copy(seq = 0L)
            val newest = places[conversation]
            if (newest == null || ack.seq > newest.seq) places[conversation] = ack
        }
    }

    private class AckBatch(val through: Long, val places: List<ConversationAck>)
}

/** Reads [open] into [sink], then closes it. A failed read closes it with its error, which ends the stream. */
private fun <T> CoroutineScope.readInto(sink: Channel<T>, open: () -> Flow<T>): Job = launch {
    try {
        open().collect { sink.send(it) }
        sink.close()
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        sink.close(e)
    }
}

/**
 * Whether an event changes what the sessions list reads, by the rows rule of web/src/refresh.ts affectsOf. A step's
 * session is not told apart here, since the phone does not know which sessions are steps, so a step's event can refresh
 * the list when the page's would not.
 */
private fun WatchResponse.changesRows(): Boolean = when (eventCase) {
    WatchResponse.EventCase.ENGINE_TEXT,
    WatchResponse.EventCase.ENGINE_TASK,
    WatchResponse.EventCase.ENGINE_REQUEST_CANCELED,
    WatchResponse.EventCase.ENGINE_TURN_ENDED,
    WatchResponse.EventCase.ENGINE_INTERRUPT -> false
    WatchResponse.EventCase.ENGINE_REQUEST -> !engineRequest.refused
    WatchResponse.EventCase.ENGINE_BLOCK ->
        engineBlock.kind == "text" && engineBlock.role == "assistant" && engineBlock.parentToolUseId.isEmpty()
    else -> true
}

/** The [LiveStreams] a screen reaches through composition, or null when no screen provides one. */
val LocalLiveStreams: ProvidableCompositionLocal<LiveStreams?> = compositionLocalOf { null }
