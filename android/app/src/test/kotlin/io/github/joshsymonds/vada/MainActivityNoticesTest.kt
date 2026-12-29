package io.github.joshsymonds.vada

import android.content.Context
import android.content.Intent
import android.provider.Settings
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isDisplayed
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.MainActivity
import io.github.joshsymonds.vada.api.FakeInbox
import io.github.joshsymonds.vada.api.FakeVadaServer
import io.github.joshsymonds.vada.api.Quiescence
import io.github.joshsymonds.vada.api.Reply
import io.github.joshsymonds.vada.api.StreamEnd
import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertAckState as AlertAckStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.android.controller.ActivityController

private const val NOW = 1_700_000_000L

// The app's alert book is built on the device clock, which a test does not set, and keeps an alert timed at or after the cutoff
// fourteen days before that clock. So these alerts are timed far past any clock a device reads, and stay in the book.
private const val ALERT_TIME = 4_000_000_000L
private const val PANES_PATH = "/orrery.v1.Panes/List"
private const val HEADLESS_PATH = "/orrery.v1.Sessions/ListHeadless"
private const val WATCH_PATH = "/orrery.v1.Sessions/WatchConversation"
private const val NOTICES_PREFIX = "/orrery.v1.Notices/"
private const val BELL = "open-notices"
private const val NOTICES_BACK = "notices-back"
private const val SESSION_ID = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
private const val PANE_ID = "%1"
private const val SIXTY_SECONDS = 60_000L

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class MainActivityNoticesTest {
    @get:Rule
    val composeRule = mainThreadEmptyComposeRule()

    private lateinit var context: Context
    private lateinit var server: FakeVadaServer
    private lateinit var inbox: FakeInbox

    /** Every activity a test launched, destroyed after it so no screen keeps composing into the next test. */
    private val launched = mutableListOf<ActivityController<MainActivity>>()

    @Before
    fun pointSettingsAtFakeServer() {
        context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences("orrery-settings", Context.MODE_PRIVATE).edit().clear().commit()
        server = FakeVadaServer()
        ServerSettings(context).saveServerUrl(server.baseUrl)
        inbox = FakeInbox(server)
        server.respond(PANES_PATH, panesOf(paneProto(PANE_ID, "alpha-build"), paneProto("%2", "alpha-review")))
        val session = HeadlessSession.newBuilder()
            .setId(SESSION_ID)
            .setDir("/home/user/beta")
            .setLabel("beta-agent")
            .setState("done")
            .setChanged(NOW - 900)
            .build()
        server.respond(HEADLESS_PATH, ListHeadlessResponse.newBuilder().addSessions(session).build())
        // The session screen shows its head once its conversation streams in, so the stream carries the session's state.
        val state = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(1L)
            .setState(ConversationState.newBuilder().setOrigin("synthetic origin").setSession(session))
            .build()
        server.route(WATCH_PATH) { Reply.Stream(listOf(state), StreamEnd.Open) }
        Settings.Global.putFloat(context.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f)
    }

    @After
    fun closeServer() {
        launched.forEach { it.pause().stop().destroy() }
        server.close()
    }

    private fun paneProto(id: String, label: String): PaneProto = PaneProto.newBuilder()
        .setId(id)
        .setHost("example-host")
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd("/home/user/alpha")
        .setCommand("claude")
        .setState("working")
        .setSummary("Synthetic summary.")
        .setLabel(label)
        .setChanged(NOW - 30)
        .setSeen(NOW - 10)
        .setQuestion("")
        .setQuestionHash("")
        .build()

    private fun panesOf(vararg panes: PaneProto): PanesListResponse =
        PanesListResponse.newBuilder().addAllPanes(panes.toList()).build()

    /** Serves the alerts the inbox lists, the rows the bell counts and the Notices screen shows. */
    private fun serveAlerts(vararg alerts: Alert) {
        inbox.listAlerts(*alerts)
    }

    /** An alert of the client inbox, keyed [key] as the server keys it, timed [time] in unix seconds. */
    private fun alert(id: String, key: String, state: String, title: String, time: Long): Alert =
        Alert.newBuilder()
            .setId(id)
            .setKey(key)
            .setState(state)
            .setTitle(title)
            .setBody("")
            .setTime(time)
            .setQuiet(false)
            .setSeen(0L)
            .build()

    private fun paneAlert(): Alert = alert("pane-alpha", "pane::$PANE_ID", "waiting", "Waiting", ALERT_TIME - 600)

    private fun sessionAlert(): Alert = alert("session-beta", "session:$SESSION_ID", "done", "Done", ALERT_TIME - 900)

    private fun alertAlert(): Alert = alert("disk-filling", "alert:DiskFilling", "firing", "Disk filling", ALERT_TIME - 100)

    private fun launch(intent: Intent = Intent(context, MainActivity::class.java)): ActivityController<MainActivity> =
        Robolectric.buildActivity(MainActivity::class.java, intent).setup().also { launched += it }

    /** Launches the app and opens its Notices from the bell on the home screen. */
    private fun openNoticesFromHome(): ActivityController<MainActivity> {
        val controller = launch()
        awaitNode(hasTestTag(BELL))
        composeRule.onNodeWithTag(BELL).performClick()
        awaitNode(hasTestTag(NOTICES_BACK))
        return controller
    }

    private fun awaitNode(matcher: SemanticsMatcher) {
        composeRule.awaitUntil {
            composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
    }

    private fun awaitNone(matcher: SemanticsMatcher) {
        composeRule.awaitUntil {
            composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().isEmpty()
        }
    }

    /** Whether the node with [tag] is composed and drawn on the screen, at least in part. */
    private fun isShown(tag: String): Boolean {
        val nodes = composeRule.onAllNodes(hasTestTag(tag), useUnmergedTree = true)
        return nodes.fetchSemanticsNodes().isNotEmpty() && nodes[0].isDisplayed()
    }

    /** The ids of the alerts the server has been acked seen, in the order the acks came. */
    private fun seenIds(): List<String> = inbox.acked
        .flatMap { it.alertsList }
        .filter { it.state == AlertAckStateProto.ALERT_ACK_STATE_SEEN }
        .map { it.alertId }

    /** Lets the main thread and every request it started finish, so an ack the row sent is on the server. */
    private fun settle() {
        Quiescence.awaitUntil("the screen's work settles", step = { composeRule.waitForIdle() }) {
            Quiescence.inFlight() == null
        }
    }

    @Test
    fun theBellOpensNoticesAndTheTitleBackReturnsHome() {
        serveAlerts(alertAlert())
        launch()
        awaitNode(hasTestTag(BELL))

        composeRule.onNodeWithTag(BELL).performClick()
        awaitNode(hasTestTag(NOTICES_BACK))
        composeRule.onNodeWithTag(NOTICES_BACK).performClick()

        awaitNode(hasTestTag(BELL))
        awaitNone(hasTestTag(NOTICES_BACK))
    }

    @Test
    fun theSystemBackOnNoticesReturnsHome() {
        serveAlerts(alertAlert())
        val controller = openNoticesFromHome()

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag(BELL))
        awaitNone(hasTestTag(NOTICES_BACK))
    }

    // Round 8 (audit 1 N1, N2): a notice row says its directory and its words as one line, so a row is found by the words
    // within it. The pane and the session are taken from Inbox.Take; the alerts are listed by Inbox.List.
    @Test
    fun aPaneRowOpensItsPaneAndBackReturnsToNotices() {
        inbox.pushAlert(1L, paneAlert())
        val controller = openNoticesFromHome()
        awaitNode(hasText("alpha", substring = true))

        composeRule.onNodeWithText("alpha", substring = true).performClick()
        awaitNode(hasTestTag("head-back"))
        awaitNone(hasTestTag(NOTICES_BACK))

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag(NOTICES_BACK))
        awaitNone(hasTestTag("head-back"))
    }

    @Test
    fun aSessionRowOpensItsSessionAndBackReturnsToNotices() {
        inbox.pushAlert(1L, sessionAlert())
        val controller = openNoticesFromHome()
        awaitNode(hasText("beta", substring = true))

        composeRule.onNodeWithText("beta", substring = true).performClick()
        awaitNode(hasTestTag("head-back"))
        awaitNone(hasTestTag(NOTICES_BACK))

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag(NOTICES_BACK))
        awaitNone(hasTestTag("head-back"))
    }

    @Test
    fun anAlertRowAcksSeenAndOpensNothing() {
        serveAlerts(alertAlert())
        openNoticesFromHome()
        awaitNode(hasText("Disk filling"))

        composeRule.onNodeWithText("Disk filling").performClick()
        composeRule.awaitUntil("the alert is acked seen") { seenIds().contains("disk-filling") }
        settle()

        assertEquals(listOf("disk-filling"), seenIds())
        assertTrue(isShown(NOTICES_BACK))
        assertFalse(isShown("head-back"))
        assertFalse(isShown("title-back"))
    }

    @Test
    fun theAppHoldsNoNoticesWatchStream() {
        serveAlerts(paneAlert(), sessionAlert())
        val controller = openNoticesFromHome()
        awaitNode(hasText("alpha", substring = true))

        composeRule.onNodeWithText("alpha", substring = true).performClick()
        awaitNode(hasTestTag("head-back"))
        controller.get().onBackPressedDispatcher.onBackPressed()
        awaitNode(hasTestTag(NOTICES_BACK))
        // The page comes back with its rows, and Mark all read waits for the one the pane's tap has not read.
        awaitNode(hasText("Mark all read"))

        composeRule.onNodeWithText("Mark all read").performClick()
        composeRule.awaitUntil("the unread row is acked seen") { seenIds().toSet() == setOf("pane-alpha", "session-beta") }
        settle()

        controller.get().onBackPressedDispatcher.onBackPressed()
        awaitNode(hasTestTag(BELL))
        awaitNone(hasTestTag(NOTICES_BACK))

        // The home reads no notices on a timer: its bell counts the alert book, so the clock moves past two minutes and no
        // Notices procedure is called, not the Notices.Watch stream either.
        settle()
        composeRule.mainClock.autoAdvance = false
        composeRule.mainClock.advanceTimeBy(2 * SIXTY_SECONDS, ignoreFrameDuration = true)
        settle()
        assertEquals(0, server.requests.count { it.rawPath.startsWith(NOTICES_PREFIX) })
    }
}
