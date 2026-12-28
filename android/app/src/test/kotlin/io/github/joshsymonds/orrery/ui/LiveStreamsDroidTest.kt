package io.github.joshsymonds.orrery.ui

import android.content.Context
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.repeatOnLifecycle
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.ConversationAck
import io.github.joshsymonds.orrery.api.DeviceIdentity
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.LiveStreams
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.awaitUntilAfterIdle
import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxTakeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.SchedulerHostStatus
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Session as SessionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EngineChanged
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionChanged
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.push.PushNotifier
import java.nio.ByteBuffer
import java.util.concurrent.CountDownLatch
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * The phone's live streams in the inbox, on a fake server and a fake clock that stands still: each wait moves the clock
 * only where a test says. The inbox's streams run while its lifecycle is started, as the activity runs them, and the
 * inbox draws what they cause. A row list is read only when an event changes the list, the app comes to the front, or a
 * stream is opened again, and Host.Status is read on each tick; a host's reach changing reads the row lists once more.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class LiveStreamsDroidTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HOST = "example-host"
        const val ALPHA = "/home/user/alpha"
        const val ALPHA_TAG = "project:$HOST|$ALPHA"
        const val PANE = "%1"
        const val PANE_TAG = "convo:pane:$HOST:$PANE"
        const val PANE_ID = "10000000000000000000000000000001"
        const val SESSION_ID = "fedcba9876543210fedcba9876543210"
        const val CURSOR_SEQ = 40L
        const val ALERT_KEY = "%3"
        const val ALERT_ID = "alert-synthetic"
        const val DEVICE_PREFERENCES = "orrery-device"
        const val ALERT_PREFERENCES = "orrery-alerts"
        const val QUIET_TICKS = 4
        const val ACK_BATCH_MILLIS = 1_000L
        const val SILENCE_MILLIS = 15_000L
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val NOTICES_PREFIX = "/orrery.v1.Notices/"
        const val TAKE_PATH = "/orrery.v1.Inbox/Take"
        const val WATCH_PATH = "/orrery.v1.Events/Watch"
        val ROW_LISTS = listOf(PANES_LIST, LIST_HEADLESS, SESSIONS_LIST)
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    /** One phone in one test: its server's inbox, its device and client, its streams, and the lifecycle its activity has. */
    private inner class Phone(val server: FakeOrreryServer) {
        val inbox = FakeInbox(server)
        val identity = freshIdentity()
        val client = OrreryClient(server.baseUrl, device = identity)
        val context: Context = ApplicationProvider.getApplicationContext()
        val streams = LiveStreams(client, identity, freshAlertBook(context), PushNotifier(context))
        val owner = HandLifecycleOwner().also { it.lifecycle.currentState = Lifecycle.State.STARTED }
    }

    /**
     * Shows the phone's inbox, its streams running while the phone's lifecycle is started, and waits until the first
     * answer has drawn the pane and both streams are open. The streams' start asks for a read of the lists, which the
     * first answer covers, so the lists are read once here.
     */
    private fun showInbox(
        phone: Phone,
        headless: () -> ListHeadlessResponse = { ListHeadlessResponse.getDefaultInstance() },
        beforePanes: () -> Unit = {},
    ) {
        composeRule.mainClock.autoAdvance = false
        val release = CountDownLatch(1)
        serve(phone.server, release, headless)
        composeRule.setContent {
            CompositionLocalProvider(LocalLifecycleOwner provides phone.owner, LocalLiveStreams provides phone.streams) {
                LaunchedEffect(phone.streams, phone.owner) {
                    phone.owner.lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) { phone.streams.run() }
                }
                PaneListScreen(
                    client = phone.client,
                    onOpenPane = {},
                    onStartedSession = {},
                    onOpenSettings = {},
                    now = { NOW },
                )
            }
        }
        // Drain the streams' startup refresh and the screen's collector before the first answer can land.
        try {
            composeRule.waitForIdle()
            beforePanes()
        } finally {
            release.countDown()
        }
        awaitDrawn("the first answer draws the pane") {
            countNodes(hasAnyAncestor(hasTestTag(ALPHA_TAG)) and hasTestTag(PANE_TAG)) == 1
        }
        composeRule.awaitUntilAfterIdle("both streams are open and the first answer has read the lists") {
            phone.server.callsTo(TAKE_PATH) == 1 &&
                phone.server.callsTo(WATCH_PATH) == 1 &&
                phone.server.callsTo(SESSIONS_LIST) == 1
        }
        settle()
        assertEquals(ROW_LISTS.associateWith { 1 }, phone.server.rowListCallsSince(emptyMap()))
    }

    /** Stops the phone's lifecycle, so its streams close and the foreground is reported out, and waits for that report. */
    private fun stop(phone: Phone) {
        composeRule.runOnIdle { phone.owner.lifecycle.currentState = Lifecycle.State.CREATED }
        composeRule.mainClock.autoAdvance = true
        composeRule.awaitUntil("the foreground is reported out") { phone.inbox.reported.any { !it.foreground } }
        settle()
    }

    /**
     * One tick: a keepalive first, so the quiet Inbox.Take is not silent for fifteen seconds, then the clock moves one tick
     * and waits until [awaiting] has been called once more.
     */
    private fun passTick(phone: Phone, awaiting: String) {
        val before = phone.server.callsTo(awaiting)
        phone.inbox.pushKeepalive(0L)
        composeRule.mainClock.advanceTimeBy(TICK_MILLIS, ignoreFrameDuration = true)
        composeRule.awaitUntil("the tick calls $awaiting") { phone.server.callsTo(awaiting) > before }
        settle()
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    /** Lets the main thread and every request it started finish, so the screen has applied what it read. */
    private fun settle() {
        Quiescence.awaitUntil("the streams settle", step = { composeRule.waitForIdle() }) {
            Quiescence.inFlight() == null
        }
    }

    /** Applies what the screen has written, then draws one frame, so the composition shows it. */
    private fun drawFrame() {
        Snapshot.sendApplyNotifications()
        composeRule.mainClock.advanceTimeByFrame()
        composeRule.waitForIdle()
    }

    /** Waits until [condition] holds on the drawn screen. The clock stands still, so each check draws a frame first. */
    private fun awaitDrawn(description: String, condition: () -> Boolean) {
        composeRule.awaitUntil(description) {
            drawFrame()
            condition()
        }
    }

    private fun FakeOrreryServer.callsTo(path: String): Int = requests.count { it.rawPath == path }

    /** Every call the server has received so far, by path. */
    private fun FakeOrreryServer.calls(): Map<String, Int> = requests.groupingBy { it.rawPath }.eachCount()

    /** The calls to [path] made since [before]. */
    private fun FakeOrreryServer.callsSince(before: Map<String, Int>, path: String): Int =
        callsTo(path) - before.getOrDefault(path, 0)

    /** The calls to each row list made since [before]: all three are read together, so each is counted alike. */
    private fun FakeOrreryServer.rowListCallsSince(before: Map<String, Int>): Map<String, Int> =
        ROW_LISTS.associateWith { callsSince(before, it) }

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

    /**
     * The screen's reads, answered: a reachable host, one pane in alpha, and a
     * session list at [CURSOR_SEQ], the seq the streams resume their events from.
     */
    private fun serve(server: FakeOrreryServer, release: CountDownLatch, headless: () -> ListHeadlessResponse) {
        server.respond(HOST_STATUS, hostStatus(reachable = true))
        server.route(LIST_HEADLESS) { Reply.Message(headless(), 0) }
        server.route(PANES_LIST) {
            release.await()
            Reply.Message(PanesListResponse.newBuilder().addPanes(pane()).build(), 0)
        }
        server.respond(
            SESSIONS_LIST,
            ListResponse.newBuilder()
                .addSessions(SessionProto.newBuilder().setId(PANE_ID))
                .setSeq(CURSOR_SEQ)
                .build(),
        )
    }

    private fun hostStatus(reachable: Boolean): HostStatusResponse = HostStatusResponse.newBuilder()
        .setHost(HOST)
        .addHosts(HostEntryProto.newBuilder().setName(HOST).setReachable(reachable).build())
        .build()

    private fun pane(): PaneProto = PaneProto.newBuilder()
        .setId(PANE)
        .setHost(HOST)
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd(ALPHA)
        .setCommand("claude")
        .setState("working")
        .setSummary("Synthetic summary.")
        .setLabel("label-$PANE")
        .setChanged(NOW - 60)
        .setSeen(NOW - 60)
        .setQuestion("")
        .setQuestionHash("")
        .setNewestReply(NOW - 60)
        .setOrreryId(PANE_ID)
        .setClaudeSession("synthetic-claude")
        .build()

    /** A device identity of its own, with its preferences cleared, so no test sees another's take cursor. */
    private fun freshIdentity(): DeviceIdentity {
        val context: Context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences(DEVICE_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        return DeviceIdentity(context)
    }

    /** An alert book of its own, with its preferences cleared, so no test sees another's alerts. */
    private fun freshAlertBook(context: Context): AlertBook {
        context.getSharedPreferences(ALERT_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        return AlertBook(context) { NOW }
    }

    private fun alert(id: String): Alert = Alert.newBuilder()
        .setId(id)
        .setKey(ALERT_KEY)
        .setState("waiting")
        .setTitle("synthetic title")
        .setBody("synthetic body")
        .setTime(NOW)
        .setQuiet(false)
        .setSeen(0L)
        .build()

    private fun sessionChanged(seq: Long): WatchResponse = WatchResponse.newBuilder()
        .setSeq(seq)
        .setSessionId(SESSION_ID)
        .setSessionChanged(SessionChanged.getDefaultInstance())
        .build()

    private fun conversation(pane: String, transcript: String, seq: Long): ConversationAck = ConversationAck(
        pane = pane,
        host = HOST,
        session = "",
        transcript = transcript,
        seq = seq,
    )

    @Test
    fun noRowListIsReadWhileTheStreamsAreOpenAndQuietAsTheClockPassesFiveSeconds() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            showInbox(phone)
            val before = server.calls()

            repeat(QUIET_TICKS) { passTick(phone, awaiting = HOST_STATUS) }

            assertEquals(
                "no row list is read while the streams are open and quiet",
                ROW_LISTS.associateWith { 0 },
                server.rowListCallsSince(before),
            )
            assertEquals("one Host.Status is read each tick", QUIET_TICKS, server.callsSince(before, HOST_STATUS))
            stop(phone)
        }
    }

    private fun roles(policy: String, queue: String): ListHeadlessResponse {
        val scheduler = HeadlessSession.newBuilder().setId(SESSION_ID).setServiceRole("scheduler")
            .setRoleStatus("Fleet").addSchedulerHosts(SchedulerHostStatus.newBuilder().setName(HOST).setStatus(policy))
        val shipper = HeadlessSession.newBuilder().setId("ship").setServiceRole("shipper")
            .setDir(ALPHA).setRepositoryId("project").setRoleStatus(queue)
        return ListHeadlessResponse.newBuilder().addSessions(scheduler).addSessions(shipper).build()
    }

    private fun hint(cursor: Long, id: String = SESSION_ID) = WatchResponse.newBuilder().setSeq(cursor).setSessionId(id)
        .setEngineChanged(EngineChanged.getDefaultInstance()).build()

    @Test
    fun watchOpeningClosesTheListGapAndPrivateReopenRecoversAMissedHold() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            val listed = CountDownLatch(1)
            showInbox(phone, headless = {
                roles("Gaming", "Idle").also { listed.countDown() }
            }) {
                composeRule.awaitUntil("old policy returned while Panes.List is pending") {
                    listed.count == 0L && server.callsTo(PANES_LIST) == 1
                }
                assertEquals(0, server.callsTo(WATCH_PATH))
                server.respond(LIST_HEADLESS, roles("Available", "Idle"))
            }
            // Control: neither completing the first read nor a stable host tick notices expiry.
            passTick(phone, HOST_STATUS)
            assertEquals(1, countNodes(hasText("Gaming")))
            assertEquals(1, server.callsTo(LIST_HEADLESS))

            fun opened(status: String) {
                val before = server.calls()
                phone.inbox.watch.push(hint(CURSOR_SEQ))
                awaitDrawn("the live feed refreshes both role rows") {
                    countNodes(hasText("Available")) == 1 && countNodes(hasText(status)) == 1
                }
                settle()
                assertEquals(ROW_LISTS.associateWith { 1 }, server.rowListCallsSince(before))
            }
            opened("Idle")
            assertEquals(0, countNodes(hasText("Gaming")))
            // The private feed drops and reopens while the phone's public stream stays up.
            server.respond(LIST_HEADLESS, roles("Available", "Held"))
            opened("Held")
            assertEquals(0, countNodes(hasText("Idle")))
            assertEquals(listOf(CURSOR_SEQ), server.watchAfters())
            phone.inbox.watch.end()
            composeRule.mainClock.autoAdvance = true
            composeRule.awaitUntil("the phone reconnects") { server.callsTo(WATCH_PATH) == 2 }
            assertEquals(listOf(CURSOR_SEQ, CURSOR_SEQ), server.watchAfters())
            settle()
            // A new change missed by the public reconnect's eager list read.
            composeRule.mainClock.autoAdvance = false
            server.respond(LIST_HEADLESS, roles("Available", "Idle"))
            opened("Idle")
            assertEquals(0, countNodes(hasText("Held")))
            stop(phone)
        }
    }

    @Test
    fun oneListReadPerEventIncludingQuietPolicyExpiryAndExternalHold() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            showInbox(phone)
            composeRule.mainClock.autoAdvance = true
            val cursor = CURSOR_SEQ + 1
            fun refresh(event: WatchResponse, policy: String, queue: String) {
                server.respond(LIST_HEADLESS, roles(policy, queue))
                val before = server.calls()
                phone.inbox.watch.push(event)
                composeRule.awaitUntil("the Inbox draws $policy and $queue") {
                    countNodes(hasText(policy)) == 1 && countNodes(hasText(queue)) == 1
                }
                settle()
                assertEquals(ROW_LISTS.associateWith { 1 }, server.rowListCallsSince(before))
            }
            refresh(sessionChanged(cursor), "Gaming", "Idle")
            // No new stored event, chat watch, reconnect or reachability change.
            refresh(hint(cursor), "Available", "Idle")
            assertEquals(0, countNodes(hasText("Gaming")))
            refresh(hint(cursor, "ship"), "Available", "Held")
            assertEquals(0, countNodes(hasText("Idle")))
            stop(phone)
        }
    }

    @Test
    fun theAppComingToTheFrontReadsTheRowListsOnce() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            showInbox(phone)
            composeRule.runOnIdle { phone.owner.lifecycle.currentState = Lifecycle.State.CREATED }
            settle()
            val before = server.calls()

            composeRule.runOnIdle { phone.owner.lifecycle.currentState = Lifecycle.State.STARTED }
            composeRule.awaitUntil("the row lists are read as the app comes to the front") {
                server.callsSince(before, SESSIONS_LIST) > 0
            }
            settle()

            assertEquals(ROW_LISTS.associateWith { 1 }, server.rowListCallsSince(before))
            stop(phone)
        }
    }

    private fun reopenAndAwaitLists(phone: Phone, before: Map<String, Int>, silenceAt: Long) {
        val clock = composeRule.mainClock
        phone.inbox.take.end()
        // The server consumes the end asynchronously. Drive the reconnect delay only until Take returns,
        // never accepting a restart caused by the original stream's silence timeout.
        clock.autoAdvance = true
        try {
            composeRule.awaitUntil("the server takes the end and Inbox.Take opens again") {
                check(clock.currentTime < silenceAt) { "Inbox.Take did not reopen before silence" }
                phone.inbox.take.outbound.isEmpty() && phone.server.callsSince(before, TAKE_PATH) > 0
            }
        } finally {
            clock.autoAdvance = false
        }
        composeRule.awaitUntil("every row list is requested after the drop") {
            ROW_LISTS.all { phone.server.callsSince(before, it) > 0 }
        }
        settle()
    }

    @Test
    fun aStreamOpenedAgainReadsTheRowListsOnce() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            val silenceAt = composeRule.mainClock.currentTime + SILENCE_MILLIS
            showInbox(phone)
            val before = server.calls()

            reopenAndAwaitLists(phone, before, silenceAt)

            assertEquals(1, server.callsSince(before, TAKE_PATH))
            assertEquals(ROW_LISTS.associateWith { 1 }, server.rowListCallsSince(before))
            stop(phone)
        }
    }

    @Test
    fun bothStreamsAreOpenedAgainFromTheirCursorsAfterADrop() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            showInbox(phone)
            composeRule.mainClock.autoAdvance = true
            phone.inbox.pushAlert(7L, alert(ALERT_ID))
            composeRule.awaitUntil("the alert is taken") { phone.streams.book.rows.value.any { it.id == ALERT_ID } }
            val sessions = server.callsTo(SESSIONS_LIST)
            phone.inbox.watch.push(sessionChanged(41L))
            composeRule.awaitUntil("the event is taken") { server.callsTo(SESSIONS_LIST) > sessions }
            settle()

            phone.inbox.take.fail(Code.UNAVAILABLE, "synthetic drop")
            phone.inbox.watch.fail(Code.UNAVAILABLE, "synthetic drop")
            composeRule.mainClock.autoAdvance = true
            composeRule.awaitUntil("both streams are opened again") {
                server.callsTo(TAKE_PATH) == 2 && server.callsTo(WATCH_PATH) == 2
            }
            settle()

            assertEquals("Inbox.Take resumes after the alert it took", listOf(0L, 7L), server.takeAfters())
            assertEquals("Events.Watch resumes after the event it took", listOf(CURSOR_SEQ, 41L), server.watchAfters())
            stop(phone)
        }
    }

    @Test
    fun bothStreamsAreOpenedAgainFromTheirCursorsAfterAMissingKeepalive() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            showInbox(phone)
            composeRule.mainClock.autoAdvance = true
            phone.inbox.pushAlert(7L, alert(ALERT_ID))
            composeRule.awaitUntil("the alert is taken") { phone.streams.book.rows.value.any { it.id == ALERT_ID } }
            val sessions = server.callsTo(SESSIONS_LIST)
            phone.inbox.watch.push(sessionChanged(41L))
            composeRule.awaitUntil("the event is taken") { server.callsTo(SESSIONS_LIST) > sessions }
            settle()

            // No keepalive comes, so after fifteen seconds of silence both streams are opened again from their cursors.
            composeRule.mainClock.autoAdvance = false
            composeRule.mainClock.advanceTimeBy(SILENCE_MILLIS)
            composeRule.awaitUntil("both streams are opened again after fifteen seconds of silence") {
                server.callsTo(TAKE_PATH) == 2 && server.callsTo(WATCH_PATH) == 2
            }
            settle()

            assertEquals("Inbox.Take resumes after the alert it took", listOf(0L, 7L), server.takeAfters())
            assertEquals("Events.Watch resumes after the event it took", listOf(CURSOR_SEQ, 41L), server.watchAfters())
            stop(phone)
        }
    }

    @Test
    fun aHostsReachChangeReadsThePaneListOnce() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            showInbox(phone)
            server.respond(HOST_STATUS, hostStatus(reachable = false))
            val before = server.calls()

            passTick(phone, awaiting = SESSIONS_LIST)

            assertEquals(
                "the tick reads Host.Status, and the change of reach reads the pane list once",
                mapOf(HOST_STATUS to 1, PANES_LIST to 1, LIST_HEADLESS to 1, SESSIONS_LIST to 1),
                (listOf(HOST_STATUS) + ROW_LISTS).associateWith { server.callsSince(before, it) },
            )
            stop(phone)
        }
    }

    @Test
    fun aTakenAlertIsInTheBookAndReadsNoNotices() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            showInbox(phone)
            composeRule.mainClock.autoAdvance = true

            phone.inbox.pushAlert(3L, alert(ALERT_ID))
            composeRule.awaitUntil("the alert is in the book") { phone.streams.book.rows.value.any { it.id == ALERT_ID } }
            settle()

            assertEquals(listOf(ALERT_ID to "synthetic title"), phone.streams.book.rows.value.map { it.id to it.title })
            assertEquals(
                "the bell counts the book, so no Notices procedure is called",
                0,
                server.requests.count { it.rawPath.startsWith(NOTICES_PREFIX) },
            )
            stop(phone)
        }
    }

    @Test
    fun oneAckCarriesTheItemsTakenAndTheConversationPlacesHanded() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            showInbox(phone)
            // The clock runs while the alerts are taken: a stopped clock would judge before the fake server has sent them.
            composeRule.mainClock.autoAdvance = true
            phone.inbox.pushAlert(3L, alert("alert-a"))
            phone.inbox.pushAlert(4L, alert("alert-b"))
            composeRule.awaitUntil("both alerts are taken") { phone.streams.book.rows.value.size == 2 }
            composeRule.mainClock.autoAdvance = false

            // A screen hands its conversation's place each time it moves: the Ack carries the newest place of each.
            phone.streams.conversationRead(conversation(pane = "%3", transcript = "first", seq = 2L))
            phone.streams.conversationRead(conversation(pane = "%3", transcript = "first", seq = 9L))
            phone.streams.conversationRead(conversation(pane = "%4", transcript = "second", seq = 3L))
            settle()

            composeRule.mainClock.advanceTimeBy(ACK_BATCH_MILLIS, ignoreFrameDuration = true)
            composeRule.awaitUntil("the Ack is sent") { phone.inbox.acked.isNotEmpty() }
            settle()

            assertEquals(1, phone.inbox.acked.size)
            val ack = phone.inbox.acked.single()
            assertEquals(4L, ack.through)
            assertEquals(
                listOf(Triple("%3", "first", 9L), Triple("%4", "second", 3L)),
                ack.conversationsList.map { Triple(it.pane, it.transcript, it.seq) },
            )
            stop(phone)
        }
    }

    @Test
    fun theForegroundIsReportedOnStartEveryThirtySecondsInFrontAndOnStop() {
        FakeOrreryServer().use { server ->
            val phone = Phone(server)
            showInbox(phone)
            composeRule.awaitUntil("the start is reported") { phone.inbox.reported.size == 1 }
            settle()
            assertEquals(true, phone.inbox.reported[0].foreground)

            // Five ticks are twenty-five seconds, with no report; the sixth tick is the thirtieth second, which reports.
            repeat(5) { passTick(phone, awaiting = HOST_STATUS) }
            assertEquals("nothing is reported before thirty seconds", 1, phone.inbox.reported.size)

            passTick(phone, awaiting = HOST_STATUS)
            assertEquals("the foreground is reported at thirty seconds", 2, phone.inbox.reported.size)
            assertEquals(true, phone.inbox.reported[1].foreground)

            stop(phone)
            assertEquals(listOf(true, true, false), phone.inbox.reported.map { it.foreground })
        }
    }
}
