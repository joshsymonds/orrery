package io.github.joshsymonds.orrery

import android.content.Context
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.repeatOnLifecycle
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.AlertShade
import io.github.joshsymonds.orrery.api.DeviceIdentity
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.LiveStreams
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.ui.NoticesScreen
import io.github.joshsymonds.orrery.ui.PaneListScreen
import java.time.ZoneOffset
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * The client inbox's alerts as the phone draws them: the Notices screen and the bell's count, both drawn from the alert book
 * the live streams keep, which Inbox.List and Inbox.Take fill. No Notices procedure is called, and no list is read again as
 * the clock passes a minute.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class AlertInboxDroidTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HOST = "example-host"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val INBOX_LIST = "/orrery.v1.Inbox/List"
        const val INBOX_TAKE = "/orrery.v1.Inbox/Take"
        const val NOTICES_PREFIX = "/orrery.v1.Notices/"
        const val ALERT_PREFERENCES = "orrery-alerts"
        const val SIXTY_SECONDS = 60_000L
        const val ALERT_EVERY = 10_000L
        const val BELL = "open-notices"
        const val UNREAD = "notices-unread"
    }

    /** The shade the streams are given here: the streams post no notification, so an alert stays unread until it is seen or cleared. */
    private object UnpostedShade : AlertShade {
        override fun cancel(id: String) = Unit
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    /** An alert of the client inbox, titled [title] and timed [time], read by the owner when [read] says. */
    private fun alert(id: String, title: String, time: Long, read: Boolean): Alert = Alert.newBuilder()
        .setId(id)
        .setKey("alert:$id")
        .setState("firing")
        .setTitle(title)
        .setBody("")
        .setBlock("")
        .setMessage(0L)
        .setTime(time)
        .setQuiet(false)
        .setSeen(if (read) NOW else 0L)
        .build()

    /**
     * Serves what the home reads, and shows the home with its live streams run while the lifecycle is started, as the activity
     * runs them. Inbox.List answers [listed], and Inbox.Take takes [taken] once it is open. The home opens the Notices screen
     * when [onNotices] is set. Returns the inbox fake and the book the screen reads.
     */
    private fun setScreen(
        server: FakeOrreryServer,
        listed: List<Alert>,
        taken: List<Alert> = emptyList(),
        onNotices: Boolean = false,
    ): Pair<FakeInbox, AlertBook> {
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
        server.respond(LIST_HEADLESS, ListHeadlessResponse.getDefaultInstance())
        server.respond(EPICS_LIST, EpicsListResponse.getDefaultInstance())
        val inbox = FakeInbox(server)
        inbox.listAlerts(*listed.toTypedArray())
        taken.forEachIndexed { index, alert -> inbox.pushAlert(index + 1L, alert) }
        val context: Context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences(ALERT_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        // Made once, outside the composition, so a recomposition does not hand the screen a client it has not read with.
        val identity = DeviceIdentity(context)
        val client = OrreryClient(server.baseUrl, device = identity)
        val streams = LiveStreams(client, identity, AlertBook(context) { NOW }, UnpostedShade)
        composeRule.setContent {
            var showingNotices by remember { mutableStateOf(onNotices) }
            val lifecycleOwner = LocalLifecycleOwner.current
            CompositionLocalProvider(LocalLifecycleOwner provides lifecycleOwner, LocalLiveStreams provides streams) {
                LaunchedEffect(streams, lifecycleOwner) {
                    lifecycleOwner.lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) { streams.run() }
                }
                if (showingNotices) {
                    NoticesScreen(
                        client = client,
                        onBack = { showingNotices = false },
                        onOpen = {},
                        now = { NOW },
                        zone = ZoneOffset.UTC,
                    )
                } else {
                    PaneListScreen(
                        client = client,
                        onOpenPane = {},
                        onStartedSession = {},
                        onOpenSettings = {},
                        onOpenNotices = { showingNotices = true },
                        now = { NOW },
                    )
                }
            }
        }
        return inbox to streams.book
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun requestsTo(server: FakeOrreryServer, path: String) = server.requests.filter { it.rawPath == path }

    /** Waits until the bell's count reads [text] and nothing else. */
    private fun awaitUnread(text: String) {
        composeRule.awaitUntil("the bell reads $text") { countNodes(hasTestTag(UNREAD) and hasText(text)) == 1 }
    }

    /** Lets the main thread and every request it started finish, so the list the screen read has answered. */
    private fun settle() {
        Quiescence.awaitUntil("the screen's work settles", step = { composeRule.waitForIdle() }) {
            Quiescence.inFlight() == null
        }
    }

    @Test
    fun theNoticesScreenAndTheBellDrawTheAlertsInboxTakeAndInboxListGive() {
        FakeOrreryServer().use { server ->
            setScreen(
                server,
                listed = listOf(
                    alert("disk-full", "Disk nearly full", NOW - 60, read = false),
                    alert("cert-renewed", "Certificate renewed", NOW - 120, read = true),
                ),
                taken = listOf(alert("backup-late", "Backup late", NOW - 30, read = false)),
            )
            awaitUnread("2")

            composeRule.onNodeWithTag(BELL).performClick()
            composeRule.awaitUntil("the Notices screen draws its three rows") { countNodes(hasTestTag("notice-row")) == 3 }

            assertEquals(1, countNodes(hasText("Disk nearly full")))
            assertEquals(1, countNodes(hasText("Backup late")))
            assertEquals(1, countNodes(hasText("Certificate renewed")))
            assertEquals("the two unread rows carry the unread dot", 2, countNodes(hasContentDescription("unread")))
            assertEquals(1, countNodes(hasText("Mark all read")))
        }
    }

    private fun awaitAlertTaken(book: AlertBook, id: String) {
        val heldAt = composeRule.mainClock.currentTime
        // A live handler stops counting as busy before it dequeues the envelope. Until the book
        // receives this id, yield to the socket threads and drain only continuations due now.
        while (book.rows.value.none { it.id == id }) {
            Thread.yield()
            composeRule.waitForIdle()
        }
        assertEquals("clock moved while taking $id", heldAt, composeRule.mainClock.currentTime)
    }

    private fun drawFrame() {
        Snapshot.sendApplyNotifications()
        composeRule.mainClock.advanceTimeByFrame()
        composeRule.waitForIdle()
    }

    @Test
    fun noNoticesCallAndNoInboxListAsTheClockPassesSixtySeconds() {
        FakeOrreryServer().use { server ->
            val clock = composeRule.mainClock
            clock.autoAdvance = false
            val (inbox, book) = setScreen(
                server,
                listed = listOf(alert("disk-full", "Disk nearly full", NOW - 60, read = false)),
                onNotices = true,
            )
            composeRule.awaitUntil("the alerts are listed and Inbox.Take is open") {
                requestsTo(server, INBOX_LIST).size == 1 && book.rows.value.any { it.id == "disk-full" } &&
                    requestsTo(server, INBOX_TAKE).size == 1
            }
            settle()

            // Measure the initial draw so each ten-second interval includes its final frame.
            val beforeDraw = clock.currentTime
            drawFrame()
            val start = clock.currentTime
            val frame = start - beforeDraw
            repeat((SIXTY_SECONDS / ALERT_EVERY).toInt()) { index ->
                clock.advanceTimeBy(ALERT_EVERY - frame, ignoreFrameDuration = true)
                val id = "check-${index + 1}"
                val title = "Check ${index + 1}"
                inbox.pushAlert(index + 2L, alert(id, title, NOW - index - 1L, read = false))
                awaitAlertTaken(book, id)
                drawFrame()
                assertEquals(title, 1, countNodes(hasText(title)))
            }
            settle()

            assertEquals(SIXTY_SECONDS, clock.currentTime - start)
            assertEquals(0, server.requests.count { it.rawPath.startsWith(NOTICES_PREFIX) })
            assertEquals(1, requestsTo(server, INBOX_LIST).size)
            assertEquals(1, requestsTo(server, INBOX_TAKE).size)
        }
    }
}
