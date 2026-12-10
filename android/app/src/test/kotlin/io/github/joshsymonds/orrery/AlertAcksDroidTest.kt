package io.github.joshsymonds.orrery

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertAckState as AlertAckStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxAckResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.push.OrreryPushService
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_ALERT_ID
import java.util.concurrent.atomic.AtomicBoolean
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.android.controller.ActivityController
import org.robolectric.annotation.Config
import org.unifiedpush.android.connector.data.PushMessage

private const val INSTANCE = "default"
private const val HOST = "example-host"
private const val TAKEN = "alert-taken"
private const val ALERT = "alert-synthetic"
private const val OTHER = "alert-other"
private const val FIRST = "disk-full"
private const val SECOND = "backup-late"
private const val TAKE_PATH = "/orrery.v1.Inbox/Take"
private const val HOST_STATUS = "/orrery.v1.Host/Status"
private const val PANES_LIST = "/orrery.v1.Panes/List"
private const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
private const val EPICS_LIST = "/orrery.v1.Epics/List"
private const val BELL = "open-notices"
private const val NOTICES_BACK = "notices-back"
private const val NOTICE_ROW = "notice-row"
private const val MARK_ALL_READ = "notices-read-all"

// The phone's alert book keeps the alerts timed within fourteen days of the device clock, which these tests do not set, so
// the alerts the activity keeps are timed far past any clock a device reads.
private const val ALERT_TIME = 4_000_000_000L

/**
 * The phone's alert acks as each way into the app sends them, against the fake server: an alert taken while the app is
 * started, a push posted, a tap, a swipe, a row tap on the Notices screen, a repeated push, a failed Ack, and Mark all
 * read. Each case reads the alert ids and AlertAck states of the Ack calls the server received, in order. Each wait ends
 * on the work it waits for, on the Compose test clock the activity's streams run on, so no case waits on a wall clock.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class AlertAcksDroidTest {
    @get:Rule
    val composeRule = mainThreadEmptyComposeRule()

    private val context: Context = ApplicationProvider.getApplicationContext()
    private val manager = context.getSystemService(NotificationManager::class.java)
    private val service: OrreryPushService = Robolectric.buildService(OrreryPushService::class.java).create().get()
    private val deliveredAck = AlertAckStateProto.ALERT_ACK_STATE_DELIVERED
    private val seenAck = AlertAckStateProto.ALERT_ACK_STATE_SEEN
    private lateinit var server: FakeOrreryServer
    private lateinit var inbox: FakeInbox

    /** Every activity a test launched, destroyed after it so no screen keeps running into the next test. */
    private val launched = mutableListOf<ActivityController<MainActivity>>()

    @Before
    fun setUp() {
        server = FakeOrreryServer()
        ServerSettings(context).saveServerUrl(server.baseUrl)
        inbox = FakeInbox(server)
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
        server.respond(LIST_HEADLESS, ListHeadlessResponse.getDefaultInstance())
        server.respond(EPICS_LIST, EpicsListResponse.getDefaultInstance())
        shadowOf(RuntimeEnvironment.getApplication()).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
    }

    @After
    fun tearDown() {
        launched.forEach { it.pause().stop().destroy() }
        server.close()
    }

    /** An unread alert of the client inbox, keyed as the server keys it. */
    private fun alert(id: String): Alert = Alert.newBuilder()
        .setId(id)
        .setKey("alert:$id")
        .setState("firing")
        .setTitle("Synthetic $id")
        .setBody("Synthetic body.")
        .setBlock("")
        .setMessage(0L)
        .setTime(ALERT_TIME)
        .setQuiet(false)
        .setSeen(0L)
        .build()

    /** A push that carries the alert [id], as the server sends one for an alert with an id. */
    private fun pushPayload(id: String): ByteArray = JSONObject()
        .put("pane", "")
        .put("host", HOST)
        .put("project", "Synthetic $id")
        .put("state", "firing")
        .put("summary", "Synthetic summary.")
        .put("label", "")
        .put("question", "")
        .put("question_hash", "qh-synthetic")
        .put("time", ALERT_TIME.toString())
        .put("alert", id)
        .put("id", id)
        .toString()
        .toByteArray(Charsets.UTF_8)

    private fun push(id: String) {
        service.onMessage(PushMessage(pushPayload(id), decrypted = true), INSTANCE)
    }

    /** Starts the app's activity on [intent]: its streams run while it is started, and it keeps the alert book. */
    private fun launch(intent: Intent = Intent(context, MainActivity::class.java)): ActivityController<MainActivity> =
        Robolectric.buildActivity(MainActivity::class.java, intent).setup().also { launched += it }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    /** Opens the Notices screen from the bell on the home screen. */
    private fun openNotices() {
        composeRule.awaitUntil("the bell is drawn") { countNodes(hasTestTag(BELL)) == 1 }
        composeRule.onNodeWithTag(BELL).performClick()
        composeRule.awaitUntil("the Notices screen is drawn") { countNodes(hasTestTag(NOTICES_BACK)) == 1 }
    }

    /** The notification posted for the alert [id], or null when none is shown. */
    private fun postedFor(id: String): Notification? =
        shadowOf(manager).allNotifications.firstOrNull { it.extras.getString(EXTRA_ALERT_ID) == id }

    /** The alert acks each Ack call carried, one list per call, in the order the calls came. */
    private fun ackCalls(): List<List<Pair<String, AlertAckStateProto>>> =
        inbox.acked.map { call -> call.alertsList.map { it.alertId to it.state } }

    /** The ids of the alerts acked seen, in the order the acks came. */
    private fun seenIds(): List<String> = ackCalls().flatten().filter { it.second == seenAck }.map { it.first }

    /** Waits until the fake server has answered [count] Ack calls, and the work that sends them has finished. */
    private fun awaitCalls(count: Int) {
        composeRule.awaitUntil("$count Ack call(s) at the fake server") { inbox.acked.size >= count }
        composeRule.awaitUntil("the work that sends the acks finishes") { Quiescence.backgroundWorkRunning() == 0 }
    }

    @Test
    fun aTakenAlertPostsNothingAndIsAckedDeliveredOnly() {
        launch()
        composeRule.awaitUntil("Inbox.Take is open") { server.requests.any { it.rawPath == TAKE_PATH } }

        inbox.pushAlert(1L, alert(TAKEN))
        awaitCalls(1)

        assertNull(postedFor(TAKEN))
        assertEquals(listOf(listOf(TAKEN to deliveredAck)), ackCalls())
    }

    @Test
    fun aPushPostedWhileTheActivityIsStartedIsAckedDeliveredAndSeen() {
        launch()
        composeRule.awaitUntil("Inbox.Take is open") { server.requests.any { it.rawPath == TAKE_PATH } }

        push(ALERT)
        awaitCalls(1)

        assertNotNull(postedFor(ALERT))
        assertEquals(listOf(listOf(ALERT to deliveredAck, ALERT to seenAck)), ackCalls())
    }

    @Test
    fun aPushWithAnIdPostsItsNotificationAndIsAckedDeliveredWithNoSeenAck() {
        push(ALERT)
        awaitCalls(1)

        assertNotNull(postedFor(ALERT))
        assertEquals(listOf(listOf(ALERT to deliveredAck)), ackCalls())
    }

    @Test
    fun aTapOnTheNotificationOpensTheActivityAndAcksTheAlertSeen() {
        push(ALERT)
        awaitCalls(1)
        val tap = checkNotNull(postedFor(ALERT)).contentIntent

        launch(shadowOf(tap).savedIntent)
        awaitCalls(2)

        assertEquals(listOf(listOf(ALERT to deliveredAck), listOf(ALERT to seenAck)), ackCalls())
        assertNull("the tap cancels the notification", postedFor(ALERT))
    }

    @Test
    fun aSwipeOfTheNotificationAcksTheAlertSeen() {
        push(ALERT)
        awaitCalls(1)
        val swipe = checkNotNull(postedFor(ALERT)).deleteIntent

        context.sendBroadcast(shadowOf(swipe).savedIntent)
        awaitCalls(2)

        assertEquals(listOf(listOf(ALERT to deliveredAck), listOf(ALERT to seenAck)), ackCalls())
    }

    @Test
    fun aRowTapOnTheNoticesScreenAcksTheAlertSeen() {
        inbox.listAlerts(alert(ALERT))
        launch()
        openNotices()
        composeRule.awaitUntil("the row is drawn") { countNodes(hasTestTag(NOTICE_ROW)) == 1 }

        composeRule.onNodeWithTag(NOTICE_ROW).performClick()
        awaitCalls(1)

        assertEquals(listOf(listOf(ALERT to seenAck)), ackCalls())
    }

    @Test
    fun aSecondPushOfAnIdPostsNothingAndShowsOneNotification() {
        push(ALERT)
        awaitCalls(1)
        val posted = checkNotNull(postedFor(ALERT))

        push(ALERT)

        assertEquals("the repeat starts no work", 0, Quiescence.backgroundWorkRunning())
        assertEquals(1, shadowOf(manager).allNotifications.size)
        assertSame("the first notification is still the one shown", posted, postedFor(ALERT))
        assertEquals(1, inbox.acked.size)
    }

    @Test
    fun aFailedAckIsSentWithTheNextAckCall() {
        val failing = AtomicBoolean(false)
        inbox.replyAcks {
            if (failing.get()) {
                Reply.Failure(Code.UNAVAILABLE, "synthetic failure", 0L)
            } else {
                Reply.Message(InboxAckResponse.getDefaultInstance(), 0L)
            }
        }
        push(ALERT)
        awaitCalls(1)
        val swipe = checkNotNull(postedFor(ALERT)).deleteIntent

        // The swipe's seen ack is sent in an Ack that fails, so it stays queued until the next Ack call.
        failing.set(true)
        context.sendBroadcast(shadowOf(swipe).savedIntent)
        awaitCalls(2)
        failing.set(false)

        push(OTHER)
        awaitCalls(3)

        assertEquals(
            listOf(
                listOf(ALERT to deliveredAck),
                listOf(ALERT to seenAck),
                listOf(ALERT to seenAck, OTHER to deliveredAck),
            ),
            ackCalls(),
        )
    }

    @Test
    fun markAllReadAcksEachUnseenAlertSeen() {
        inbox.listAlerts(alert(FIRST), alert(SECOND))
        launch()
        openNotices()
        composeRule.awaitUntil("Mark all read is drawn") { countNodes(hasTestTag(MARK_ALL_READ)) == 1 }

        composeRule.onNodeWithTag(MARK_ALL_READ).performClick()
        composeRule.awaitUntil("both unseen alerts are acked seen") { seenIds().size == 2 }
        awaitCalls(1)

        assertEquals(setOf(FIRST, SECOND), seenIds().toSet())
        assertEquals("each unseen alert is acked once, and nothing else is", 2, ackCalls().flatten().size)
    }
}
