package io.github.joshsymonds.orrery.ui

import android.content.Context
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.repeatOnLifecycle
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.AlertShade
import io.github.joshsymonds.orrery.api.DeviceIdentity
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.InboxAlert
import io.github.joshsymonds.orrery.api.LiveStreams
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class PaneListNoticesTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HOST = "example-host"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val NOTICES_LIST = "/orrery.v1.Notices/List"
        const val INBOX_LIST = "/orrery.v1.Inbox/List"
        const val ALERT_PREFERENCES = "orrery-alerts"
        const val SIXTY_SECONDS = 60_000L
        const val ALERT_EVERY = 10_000L
        const val BELL = "open-notices"
        const val UNREAD = "notices-unread"
    }

    /**
     * The shade of a phone that shows no alert, as when its notifications are denied: an alert it is asked to show is not
     * posted, so it stays unread.
     */
    private object UnpostedShade : AlertShade {
        override fun show(alert: InboxAlert): Boolean = false

        override fun cancel(id: String) = Unit
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private var opened = 0

    /** An alert of the client inbox, which the bell counts as unread unless it is [read], that is, seen by the owner. */
    private fun alert(index: Int, read: Boolean): Alert = Alert.newBuilder()
        .setId("disk-full-$index")
        .setKey("alert:disk-full-$index")
        .setState("firing")
        .setTitle("Disk nearly full")
        .setBody("")
        .setBlock("")
        .setMessage(0L)
        .setTime(NOW - index)
        .setQuiet(false)
        .setSeen(if (read) NOW else 0L)
        .build()

    /**
     * Serves what the home reads, and shows it with its live streams run while the lifecycle is started, as the activity runs
     * them. The bell counts what the streams read: Inbox.List answers [listed], and Inbox.Take takes [taken] once it is open.
     * Returns the inbox fake, to push more into the streams.
     */
    private fun setScreen(server: FakeOrreryServer, listed: List<Alert> = emptyList(), taken: List<Alert> = emptyList()): FakeInbox {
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
            val lifecycleOwner = LocalLifecycleOwner.current
            CompositionLocalProvider(LocalLifecycleOwner provides lifecycleOwner, LocalLiveStreams provides streams) {
                LaunchedEffect(streams, lifecycleOwner) {
                    lifecycleOwner.lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) { streams.run() }
                }
                PaneListScreen(
                    client = client,
                    onOpenPane = {},
                    onStartedSession = {},
                    onOpenSettings = {},
                    onOpenNotices = { opened++ },
                    now = { NOW },
                )
            }
        }
        return inbox
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun requestsTo(server: FakeOrreryServer, path: String) = server.requests.filter { it.rawPath == path }

    private fun boundsOfTag(tag: String) = composeRule.onNodeWithTag(tag, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot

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
    @Config(qualifiers = "w412dp-h1200dp")
    fun theBellSitsBetweenSearchAndPoolsAndCarriesTheUnreadCount() {
        FakeOrreryServer().use { server ->
            setScreen(server, listed = listOf(alert(0, read = false), alert(1, read = true)), taken = listOf(alert(2, read = false)))
            awaitUnread("2")

            composeRule.onNodeWithTag(UNREAD, useUnmergedTree = true).assertTextEquals("2")
            // The head's New, not the New an empty list draws too: the tree may land before the bell counts.
            composeRule.onNode(hasText("New") and hasAnyAncestor(hasTestTag("inbox-head"))).assertExists()
            val bell = boundsOfTag(BELL)
            assertTrue("the bell sits after Search", boundsOfTag("open-search").right <= bell.left)
            assertTrue("the bell sits before Pools", bell.right <= boundsOfTag("open-pools").left)
            assertEquals(boundsOfTag("open-pools").center.y, bell.center.y, 1f)
        }
    }

    @Test
    fun theBellShowsNoNumberWhenEveryNoticeIsRead() {
        FakeOrreryServer().use { server ->
            setScreen(server, listed = listOf(alert(0, read = true), alert(1, read = true)))
            composeRule.awaitUntil("the alerts are listed") { requestsTo(server, INBOX_LIST).size == 1 }
            settle()

            composeRule.onNodeWithTag(BELL).assertExists()
            assertEquals(0, countNodes(hasTestTag(UNREAD)))
        }
    }

    @Test
    fun theHomeDrawsNoNoticeRows() {
        FakeOrreryServer().use { server ->
            setScreen(server, listed = listOf(alert(0, read = false)))
            awaitUnread("1")

            assertEquals(0, countNodes(hasText("Disk nearly full")))
        }
    }

    @Test
    fun tappingTheBellOpensNotices() {
        FakeOrreryServer().use { server ->
            setScreen(server, listed = listOf(alert(0, read = false)))
            awaitUnread("1")

            composeRule.onNodeWithTag(BELL).performClick()

            assertEquals(1, opened)
        }
    }

    @Test
    fun theBellReadsNoNoticesListAndNoFurtherInboxListAsTheClockPassesAMinute() {
        FakeOrreryServer().use { server ->
            composeRule.mainClock.autoAdvance = false
            val inbox = setScreen(server, listed = listOf(alert(0, read = false)))
            // The clock stands still, so no frame draws the bell: the read is awaited on the server, then settled.
            composeRule.awaitUntil("the alerts are listed") { requestsTo(server, INBOX_LIST).size == 1 }
            settle()

            // Frames would step past the minute, so the clock moves by the exact spans. Inbox.Take stays open while it is quiet
            // only if an item comes within fifteen seconds, so an alert comes every ten seconds of the minute. Each is awaited
            // with the clock running, so it is taken before the clock moves on, and the bell counts it.
            repeat((SIXTY_SECONDS / ALERT_EVERY).toInt()) { index ->
                composeRule.mainClock.advanceTimeBy(ALERT_EVERY, ignoreFrameDuration = true)
                composeRule.mainClock.autoAdvance = true
                inbox.pushAlert(index + 2L, alert(index + 1, read = false))
                awaitUnread("${index + 2}")
                composeRule.mainClock.autoAdvance = false
            }

            assertEquals(0, requestsTo(server, NOTICES_LIST).size)
            assertEquals(1, requestsTo(server, INBOX_LIST).size)
        }
    }
}
