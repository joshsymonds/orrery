package io.github.joshsymonds.orrery.api

import android.content.Context
import androidx.activity.ComponentActivity
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.mutableStateOf
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertAckState as AlertAckStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertCleared
import io.github.joshsymonds.orrery.gen.orrery.v1.EngineText
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxAckRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxAckResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxTakeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PresenceReportRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionChanged
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.nio.ByteBuffer
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val TAKE_PATH = "/orrery.v1.Inbox/Take"
private const val LIST_PATH = "/orrery.v1.Inbox/List"
private const val WATCH_PATH = "/orrery.v1.Events/Watch"
private const val DEVICE_PREFERENCES = "orrery-device"
private const val ALERT_PREFERENCES = "orrery-alerts"
private const val SESSION_ID = "fedcba9876543210fedcba9876543210"
private const val PANE_KEY = "%3"
private const val NOW = 1_700_000_000L

/** The holder's shared state in one test: what it has listed, and whether its composition still runs. */
private class HostedStreams(
    val running: MutableState<Boolean>,
    val listChanges: CopyOnWriteArrayList<ListChange>,
)

/** An alert shade that records the notifications it is asked to cancel, in order. */
private class RecordingShade : AlertShade {
    val cancelled = CopyOnWriteArrayList<String>()

    override fun cancel(id: String) {
        cancelled.add(id)
    }
}

// The live streams hosted in a composition: the Compose test clock drives them, a fake server serves Take and Watch.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class LiveStreamsHolderTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    @Test
    fun repeatedEmptyTakeFailuresBackOffUntilTheStreamMakesProgress() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            // A finite error stream is tracked as work until the client observes its end.
            server.route(TAKE_PATH) { Reply.Stream(emptyList(), StreamEnd.Error(Code.INTERNAL_ERROR, "bad item")) }
            composeRule.mainClock.autoAdvance = false
            val holder = start(streamsOf(server, identity(), RecordingShade()))
            composeRule.awaitUntil("first take") { server.takeAfters().size == 1 }
            settle()
            composeRule.mainClock.advanceTimeBy(1_100L)
            composeRule.awaitUntil("first retry") { server.takeAfters().size == 2 }
            settle()
            composeRule.mainClock.advanceTimeBy(1_100L)
            settle()
            assertEquals(2, server.takeAfters().size)
            composeRule.mainClock.advanceTimeBy(1_000L)
            composeRule.awaitUntil("later retry") { server.takeAfters().size == 3 }
            stop(holder, inbox)
        }
    }

    @Test
    fun takeOpensFromTheStoredCursorAndWatchOpensOnceASeqIsHanded() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            identity.takeCursor = 5L
            composeRule.mainClock.autoAdvance = false
            val streams = streamsOf(server, identity, RecordingShade())
            val holder = start(streams)

            composeRule.awaitUntil("Inbox.Take is opened from the stored cursor") { server.takeAfters() == listOf(5L) }
            settle()
            assertEquals(emptyList<Long>(), server.watchAfters())

            streams.sessionsListed(42L)
            composeRule.awaitUntil("Events.Watch is opened from the seq Sessions.List handed") {
                server.watchAfters() == listOf(42L)
            }
            stop(holder, inbox)
        }
    }

    @Test
    fun aStreamTheServerEndsIsOpenedAgainFromItsCursor() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            val streams = streamsOf(server, identity, RecordingShade())
            val holder = start(streams)
            streams.sessionsListed(40L)
            composeRule.awaitUntil("both streams are open") {
                server.takeAfters() == listOf(0L) && server.watchAfters() == listOf(40L)
            }

            inbox.pushAlert(7L, alert(ALERT_ID))
            composeRule.awaitUntil("the alert is in the book") { streams.book.rows.value.map { it.id } == listOf(ALERT_ID) }
            inbox.watch.push(sessionChanged(41L))
            composeRule.awaitUntil("the event is listed") { holder.listChanges.size == 2 }

            inbox.take.end()
            inbox.watch.end()
            composeRule.awaitUntil("both are opened again from their cursors") {
                server.takeAfters() == listOf(0L, 7L) && server.watchAfters() == listOf(40L, 41L)
            }
            stop(holder, inbox)
        }
    }

    @Test
    fun bothStreamsAreOpenedAgainWhenNoTakeItemComesForFifteenSeconds() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            composeRule.mainClock.autoAdvance = false
            val streams = streamsOf(server, identity, RecordingShade())
            val holder = start(streams)
            streams.sessionsListed(9L)
            composeRule.awaitUntil("both streams are open") {
                server.takeAfters().size == 1 && server.watchAfters().size == 1
            }
            settle()

            // Nothing is pushed, so nothing is in flight while the clock moves: fifteen seconds of silence reopen both.
            composeRule.mainClock.advanceTimeBy(14_999L, ignoreFrameDuration = true)
            settle()
            assertEquals(listOf(0L), server.takeAfters())
            assertEquals(listOf(9L), server.watchAfters())

            composeRule.mainClock.advanceTimeBy(1L, ignoreFrameDuration = true)
            composeRule.awaitUntil("both are opened again after fifteen seconds with no item") {
                server.takeAfters().size == 2 && server.watchAfters().size == 2
            }
            assertEquals(listOf(0L, 0L), server.takeAfters())
            assertEquals(listOf(9L, 9L), server.watchAfters())
            stop(holder, inbox)
        }
    }

    @Test
    fun theListChangesOnStartAndOnAReopenAndForARowChangeButNotForAnEngineText() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            val streams = streamsOf(server, identity, RecordingShade())
            val holder = start(streams)
            streams.sessionsListed(50L)
            composeRule.awaitUntil("both streams are open") {
                server.takeAfters().size == 1 && server.watchAfters() == listOf(50L)
            }
            assertEquals(listOf<ListChange>(ListChange.Refresh), holder.listChanges.toList())

            inbox.watch.push(engineText(51L))
            inbox.watch.push(sessionChanged(52L))
            composeRule.awaitUntil("the row change is listed") { holder.listChanges.size == 2 }
            assertEquals(
                listOf(
                    ListChange.Refresh,
                    ListChange.Event(OrreryEvent(52L, SESSION_ID, WatchResponse.EventCase.SESSION_CHANGED)),
                ),
                holder.listChanges.toList(),
            )

            inbox.take.end()
            composeRule.awaitUntil("the list is read again when Take is opened again") { holder.listChanges.size == 3 }
            assertEquals(ListChange.Refresh, holder.listChanges.last())
            stop(holder, inbox)
        }
    }

    @Test
    fun oneAckCarriesTheNewestSeqTakenAndTheNewestPlacePerConversation() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            composeRule.mainClock.autoAdvance = false
            val streams = streamsOf(server, identity, RecordingShade())
            val holder = start(streams)
            composeRule.awaitUntil("Inbox.Take is open") { server.takeAfters() == listOf(0L) }

            composeRule.mainClock.autoAdvance = true
            inbox.pushAlert(3L, alert("alert-a"))
            inbox.pushAlert(4L, alert("alert-b"))
            inbox.pushAlert(5L, alert("alert-c"))
            composeRule.awaitUntil("the three alerts are in the book") { streams.book.rows.value.size == 3 }
            composeRule.mainClock.autoAdvance = false
            streams.conversationRead(conversation(pane = "%3", transcript = "first", seq = 2L))
            streams.conversationRead(conversation(pane = "%3", transcript = "first", seq = 9L))
            streams.conversationRead(conversation(pane = "%4", transcript = "second", seq = 3L))

            composeRule.mainClock.advanceTimeBy(1_000L, ignoreFrameDuration = true)
            composeRule.awaitUntil("the Ack is sent") { inbox.acked.isNotEmpty() }
            settle()

            val ack: InboxAckRequest = inbox.acked.single()
            assertEquals(5L, ack.through)
            // Each of the three alerts is taken, so its delivered ack rides the same Ack.
            assertEquals(3, ack.alertsCount)
            assertEquals(
                listOf(Triple("%3", "first", 9L), Triple("%4", "second", 3L)),
                ack.conversationsList.map { Triple(it.pane, it.transcript, it.seq) },
            )
            assertEquals(5L, identity.takeCursor)
            stop(holder, inbox)
        }
    }

    @Test
    fun thePhoneIsInTheForegroundWhenItStartsEveryThirtySecondsAndOutOfItWhenItStops() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            composeRule.mainClock.autoAdvance = false
            val streams = streamsOf(server, identity, RecordingShade())
            val holder = start(streams)

            composeRule.awaitUntil("the start is reported") { inbox.reported.size == 1 }
            settle()
            assertReport(inbox.reported[0], foreground = true)

            composeRule.mainClock.advanceTimeBy(29_999L, ignoreFrameDuration = true)
            settle()
            assertEquals(1, inbox.reported.size)
            composeRule.mainClock.advanceTimeBy(1L, ignoreFrameDuration = true)
            composeRule.awaitUntil("the foreground is reported at thirty seconds") { inbox.reported.size == 2 }
            assertReport(inbox.reported[1], foreground = true)

            stop(holder, inbox)
            assertReport(inbox.reported[2], foreground = false)

            // A stopped holder reads no stream, sends no Ack and reports nothing more.
            val takes = server.takeAfters().size
            val watches = server.watchAfters().size
            composeRule.mainClock.advanceTimeBy(60_000L, ignoreFrameDuration = true)
            settle()
            assertEquals(3, inbox.reported.size)
            assertEquals(takes, server.takeAfters().size)
            assertEquals(watches, server.watchAfters().size)
        }
    }

    @Test
    fun theOpenAlertsAreListedBeforeEachTakeOpensAndAreInTheBook() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.listAlerts(alert(ALERT_ID))
            val identity = identity()
            val streams = streamsOf(server, identity, RecordingShade())
            val holder = start(streams)

            composeRule.awaitUntil("Inbox.Take is opened from the stored cursor") { server.takeAfters() == listOf(0L) }
            assertEquals(listOf(LIST_PATH, TAKE_PATH), server.pathsOf(LIST_PATH, TAKE_PATH))
            assertEquals(listOf(ALERT_ID), streams.book.rows.value.map { it.id })

            inbox.take.end()
            composeRule.awaitUntil("Inbox.Take is opened again") { server.takeAfters().size == 2 }
            assertEquals(listOf(LIST_PATH, TAKE_PATH, LIST_PATH, TAKE_PATH), server.pathsOf(LIST_PATH, TAKE_PATH))
            stop(holder, inbox)
        }
    }

    @Test
    fun aTakenAlertIsRecordedAndItsAckCarriesOnlyTheDeliveredAckThroughItsSeq() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            val streams = streamsOf(server, identity, RecordingShade())
            val holder = start(streams)
            composeRule.awaitUntil("Inbox.Take is open") { server.takeAfters() == listOf(0L) }

            inbox.pushAlert(7L, alert(ALERT_ID))
            composeRule.awaitUntil("the alert is in the book") { streams.book.rows.value.map { it.id } == listOf(ALERT_ID) }
            composeRule.awaitUntil("the Ack is sent") { inbox.acked.isNotEmpty() }
            settle()

            val ack = inbox.acked.single()
            assertEquals(7L, ack.through)
            assertEquals(
                listOf(ALERT_ID to AlertAckStateProto.ALERT_ACK_STATE_DELIVERED),
                ack.alertsList.map { it.alertId to it.state },
            )
            stop(holder, inbox)
        }
    }

    @Test
    fun aSecondTakeOfAnIdQueuesNoSecondDeliveredAck() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            val holder = start(streamsOf(server, identity, RecordingShade()))
            composeRule.awaitUntil("Inbox.Take is open") { server.takeAfters() == listOf(0L) }

            inbox.pushAlert(7L, alert(ALERT_ID))
            inbox.pushAlert(8L, alert(ALERT_ID))
            inbox.pushAlert(9L, alert(OTHER_ID))
            composeRule.awaitUntil("the other alert's ack is sent") {
                inbox.acked.any { call -> call.alertsList.any { it.alertId == OTHER_ID } }
            }
            settle()

            assertEquals(
                listOf(
                    ALERT_ID to AlertAckStateProto.ALERT_ACK_STATE_DELIVERED,
                    OTHER_ID to AlertAckStateProto.ALERT_ACK_STATE_DELIVERED,
                ),
                inbox.acked.flatMap { it.alertsList }.map { it.alertId to it.state },
            )
            stop(holder, inbox)
        }
    }

    @Test
    fun anAlertAckedBeforeItIsTakenIsReadWhenItIsTakenAndItsAcksAreSentOnce() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            val streams = streamsOf(server, identity, RecordingShade())
            // A push can be acked before its alert is taken, so the book keeps the acks until the alert's record is written.
            streams.book.ack(ALERT_ID, AlertAckState.DELIVERED)
            streams.book.ack(ALERT_ID, AlertAckState.SEEN)
            val holder = start(streams)
            composeRule.awaitUntil("Inbox.Take is open") { server.takeAfters() == listOf(0L) }

            inbox.pushAlert(7L, alert(ALERT_ID))
            composeRule.awaitUntil("the alert is in the book") { streams.book.rows.value.any { it.id == ALERT_ID } }
            composeRule.awaitUntil("the Ack is sent") { inbox.acked.isNotEmpty() }
            settle()

            assertTrue("the alert reads as read, as its seen ack made it", streams.book.rows.value.single().read)
            assertEquals(
                listOf(
                    ALERT_ID to AlertAckStateProto.ALERT_ACK_STATE_DELIVERED,
                    ALERT_ID to AlertAckStateProto.ALERT_ACK_STATE_SEEN,
                ),
                inbox.acked.flatMap { it.alertsList }.map { it.alertId to it.state },
            )
            stop(holder, inbox)
        }
    }

    @Test
    fun theStreamsAreStartedWhileTheyRunAndNotAfterTheyStop() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val holder = start(streamsOf(server, identity(), RecordingShade()))

            composeRule.awaitUntil("the streams are started") { LiveStreams.started }
            stop(holder, inbox)
            composeRule.awaitUntil("the streams are no longer started") { !LiveStreams.started }
        }
    }

    @Test
    fun aClearedItemMarksItsRowReadAndCancelsItsNotification() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            val shade = RecordingShade()
            val streams = streamsOf(server, identity, shade)
            val holder = start(streams)
            composeRule.awaitUntil("Inbox.Take is open") { server.takeAfters() == listOf(0L) }

            inbox.pushAlert(7L, alert(ALERT_ID))
            composeRule.awaitUntil("the alert is in the book") { streams.book.rows.value.any { it.id == ALERT_ID } }
            assertFalse("the alert is unread before it is cleared", streams.book.rows.value.single().read)

            inbox.pushCleared(8L, AlertCleared.newBuilder().setId(ALERT_ID).setReason("resolved").build())
            composeRule.awaitUntil("the alert's notification is cancelled") { shade.cancelled == listOf(ALERT_ID) }
            assertTrue("the cleared alert's row is read", streams.book.rows.value.single().read)
            stop(holder, inbox)
        }
    }

    @Test
    fun aFailedAcksAlertAcksAreCarriedByTheNextAck() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val identity = identity()
            val ackCalls = AtomicInteger()
            // The first Ack fails, and each Ack after it succeeds.
            inbox.replyAcks {
                if (ackCalls.getAndIncrement() == 0) {
                    Reply.Failure(Code.UNAVAILABLE, "synthetic failure", 0L)
                } else {
                    Reply.Message(InboxAckResponse.getDefaultInstance(), 0L)
                }
            }
            val streams = streamsOf(server, identity, RecordingShade())
            val holder = start(streams)
            composeRule.awaitUntil("Inbox.Take is open") { server.takeAfters() == listOf(0L) }

            inbox.pushAlert(7L, alert(ALERT_ID))
            composeRule.awaitUntil("the alert is taken") { streams.book.rows.value.any { it.id == ALERT_ID } }
            // The failed batch waits a pause and goes again after the next batch's pause, so the second Ack carries the alert acks.
            composeRule.awaitUntil("the second Ack is sent") { inbox.acked.size == 2 }
            settle()

            assertEquals(inbox.acked[0].alertsList, inbox.acked[1].alertsList)
            assertEquals(1, inbox.acked[1].alertsCount)
            assertEquals(emptyList<AlertAck>(), streams.book.pendingAcks())
            stop(holder, inbox)
        }
    }

    /** The streams of [server] on [identity], posting through [shade], with an alert book that starts with no alerts. */
    private fun streamsOf(server: FakeOrreryServer, identity: DeviceIdentity, shade: AlertShade): LiveStreams {
        val context: Context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences(ALERT_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        return LiveStreams(OrreryClient(server.baseUrl, device = identity), identity, AlertBook(context) { NOW }, shade)
    }

    /** The paths of the calls the server has received, in order, that are among [paths]. */
    private fun FakeOrreryServer.pathsOf(vararg paths: String): List<String> =
        requests.map { it.rawPath }.filter { it in paths }

    private fun identity(): DeviceIdentity {
        val context: Context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences(DEVICE_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        return DeviceIdentity(context)
    }

    /** Composes the holder's run and its collectors, until [HostedStreams.running] is cleared. */
    private fun start(streams: LiveStreams): HostedStreams {
        val running = mutableStateOf(true)
        val listChanges = CopyOnWriteArrayList<ListChange>()
        composeRule.setContent {
            if (running.value) {
                LaunchedEffect(Unit) { streams.run() }
                LaunchedEffect(Unit) { streams.listChanges.collect { listChanges.add(it) } }
            }
        }
        return HostedStreams(running, listChanges)
    }

    /** Stops the holder, and waits until its last foreground report, false, has reached the server. */
    private fun stop(holder: HostedStreams, inbox: FakeInbox) {
        composeRule.runOnUiThread { holder.running.value = false }
        // The composition lets the holder go at a frame, and only an auto-advancing clock gives the frames to it.
        composeRule.mainClock.autoAdvance = true
        composeRule.awaitUntil("the foreground is reported out when the holder stops") {
            inbox.reported.any { !it.foreground }
        }
        settle()
    }

    /** Waits until no real work is in flight, running what the main thread has queued meanwhile. */
    private fun settle() {
        Quiescence.awaitUntil("the holder settles", step = { composeRule.waitForIdle() }) {
            Quiescence.inFlight() == null
        }
    }

    private fun assertReport(report: PresenceReportRequest, foreground: Boolean) {
        assertEquals(foreground, report.foreground)
        assertEquals(Long.MAX_VALUE, report.inputAgeMs)
        assertEquals(PresenceReportRequest.ViewingCase.VIEWING_NOT_SET, report.viewingCase)
    }

    private fun alert(id: String): Alert = Alert.newBuilder()
        .setId(id)
        .setKey(PANE_KEY)
        .setState("waiting")
        .setTitle("synthetic title")
        .setBody("synthetic body")
        .setBlock("")
        .setMessage(0L)
        .setTime(NOW)
        .setQuiet(false)
        .setSeen(0L)
        .build()

    private fun sessionChanged(seq: Long): WatchResponse = WatchResponse.newBuilder()
        .setSeq(seq)
        .setSessionId(SESSION_ID)
        .setSessionChanged(SessionChanged.getDefaultInstance())
        .build()

    private fun engineText(seq: Long): WatchResponse = WatchResponse.newBuilder()
        .setSeq(seq)
        .setSessionId(SESSION_ID)
        .setEngineText(EngineText.getDefaultInstance())
        .build()

    private fun conversation(pane: String, transcript: String, seq: Long): ConversationAck = ConversationAck(
        pane = pane,
        host = "example-host",
        session = "",
        transcript = transcript,
        seq = seq,
    )

    /** The `after` of each Inbox.Take the server has received, in order. */
    private fun FakeOrreryServer.takeAfters(): List<Long> = requests
        .filter { it.rawPath == TAKE_PATH }
        .map { InboxTakeRequest.parseFrom(streamMessage(it.body)).after }

    /** The `after` of each Events.Watch the server has received, in order. */
    private fun FakeOrreryServer.watchAfters(): List<Long> = requests
        .filter { it.rawPath == WATCH_PATH }
        .map { WatchRequest.parseFrom(streamMessage(it.body)).after }

    /** The message of a stream request's one envelope: a zero flag byte, the big-endian length, then the message. */
    private fun streamMessage(body: ByteArray): ByteArray {
        assertEquals(0, body[0].toInt())
        assertEquals(5 + ByteBuffer.wrap(body, 1, 4).int, body.size)
        return body.copyOfRange(5, body.size)
    }

    private companion object {
        const val ALERT_ID = "alert-synthetic"
        const val OTHER_ID = "alert-other"
    }
}
