package io.github.joshsymonds.orrery

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.provider.Settings
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.InboxAlert
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertCleared
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.push.OrreryPushService
import io.github.joshsymonds.orrery.push.PushNotifier
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.android.controller.ActivityController
import org.unifiedpush.android.connector.data.PushMessage

/**
 * An alert another device has seen leaves this phone: its notification is cancelled, its row reads as read, and the bell
 * counts only the alerts still unread. By the Inbox.Take stream while the app is started, and by the clear push while it is
 * not. Each case starts with two alerts' notifications posted and both rows unread. The bell and the Notices rows are read
 * off the node tree, as AlertInboxDroidTest reads them, and the notifications off the shadow NotificationManager.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class AlertClearedDroidTest {
    private companion object {
        // Timed far ahead, so the book keeps them on the device clock; see MainActivityNoticesTest.
        const val ALERT_TIME = 4_000_000_000L
        const val CLEARED_SEEN = ALERT_TIME + 60L
        const val HOST = "example-host"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val ALERT_PREFERENCES = "orrery-alerts"
        const val SETTINGS_PREFERENCES = "orrery-settings"
        const val INSTANCE = "default"
        const val BELL = "open-notices"
        const val UNREAD = "notices-unread"
        const val NOTICES_BACK = "notices-back"
        const val NOTICE_ROW = "notice-row"
        const val UNREAD_DOT = "unread"
    }

    /** An alert of the client inbox: its id, its alert name in its key, and the title its row and notification show. */
    private class AlertFixture(val id: String, val name: String, val title: String)

    private val cleared = AlertFixture(id = "disk-full", name = "DiskFilling", title = "Disk nearly full")
    private val kept = AlertFixture(id = "backup-late", name = "BackupLate", title = "Backup late")

    @get:Rule
    val composeRule = mainThreadEmptyComposeRule()

    private val application: Context = ApplicationProvider.getApplicationContext<Context>()
    private val manager = application.getSystemService(NotificationManager::class.java)
    private lateinit var server: FakeOrreryServer
    private lateinit var inbox: FakeInbox

    /** Every activity a test launched, destroyed after it so no screen keeps composing into the next test. */
    private val launched = mutableListOf<ActivityController<MainActivity>>()

    @Before
    fun setUp() {
        application.getSharedPreferences(SETTINGS_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        application.getSharedPreferences(ALERT_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        server = FakeOrreryServer()
        ServerSettings(application).saveServerUrl(server.baseUrl)
        inbox = FakeInbox(server)
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
        server.respond(LIST_HEADLESS, ListHeadlessResponse.getDefaultInstance())
        server.respond(EPICS_LIST, EpicsListResponse.getDefaultInstance())
        // Both alerts stay open on the server, unseen, from setup to the end of each case: only a clear can mark a row read.
        inbox.listAlerts(proto(cleared), proto(kept))
        shadowOf(RuntimeEnvironment.getApplication()).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        Settings.Global.putFloat(application.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f)
    }

    @After
    fun tearDown() {
        launched.forEach { it.pause().stop().destroy() }
        server.close()
    }

    /** The alert as Inbox.Take and Inbox.List give it. */
    private fun proto(alert: AlertFixture): Alert = Alert.newBuilder()
        .setId(alert.id)
        .setKey("alert:${alert.name}")
        .setState("firing")
        .setTitle(alert.title)
        .setBody("")
        .setBlock("")
        .setMessage(0L)
        .setTime(ALERT_TIME)
        .setQuiet(false)
        .setSeen(0L)
        .build()

    /** The same alert as the phone's alert book holds it. */
    private fun inboxAlert(alert: AlertFixture): InboxAlert = InboxAlert(
        id = alert.id,
        key = "alert:${alert.name}",
        state = "firing",
        title = alert.title,
        body = "",
        block = "",
        message = 0L,
        time = ALERT_TIME,
        quiet = false,
        seen = 0L,
    )

    /** The push the server sends when [alert] is raised: its alert name, and the id its notification carries. */
    private fun alertPush(alert: AlertFixture): ByteArray = JSONObject()
        .put("pane", "")
        .put("host", HOST)
        .put("project", alert.title)
        .put("state", "firing")
        .put("summary", "Synthetic alert summary.")
        .put("label", "")
        .put("question", "")
        .put("question_hash", "qh-synthetic-alert")
        .put("time", ALERT_TIME.toString())
        .put("alert", alert.name)
        .put("id", alert.id)
        .toString()
        .toByteArray(Charsets.UTF_8)

    /** The clear push for [alert]: the id it was raised under, and the seen time the other device saw it at. */
    private fun clearPush(alert: AlertFixture): ByteArray = JSONObject()
        .put("kind", "clear")
        .put("host", HOST)
        .put("alert", alert.name)
        .put("id", alert.id)
        .put("seen", CLEARED_SEEN.toString())
        .toString()
        .toByteArray(Charsets.UTF_8)

    /**
     * The phone before either case: the app listed both alerts, unread, and the pushes of both posted their notifications
     * while the app was not running. The stream is not the setup, since an alert it takes is recorded and acked delivered,
     * and posts nothing.
     */
    private fun postedUnreadAlerts(): OrreryPushService {
        AlertBook(application) { ALERT_TIME }.listed(listOf(inboxAlert(cleared), inboxAlert(kept)))
        val service = Robolectric.buildService(OrreryPushService::class.java).create().get()
        service.onMessage(PushMessage(alertPush(cleared), decrypted = true), INSTANCE)
        service.onMessage(PushMessage(alertPush(kept), decrypted = true), INSTANCE)
        // Each push acks its alert delivered on the background; the wait ends once both acks have reached the server.
        Quiescence.awaitUntil("both alerts' delivered acks are sent") {
            ackedIds() == setOf(cleared.id, kept.id) && Quiescence.backgroundWorkRunning() == 0
        }
        assertNotNull("the cleared alert is posted", postedFor(cleared.id))
        assertNotNull("the kept alert is posted", postedFor(kept.id))
        return service
    }

    /** Starts MainActivity, as the launcher does, and keeps it for the tear down. */
    private fun launch(): ActivityController<MainActivity> =
        Robolectric.buildActivity(MainActivity::class.java, Intent(application, MainActivity::class.java))
            .setup()
            .also { launched += it }

    /** The notification posted for the alert [id], or null when none is shown. */
    private fun postedFor(id: String): Notification? =
        shadowOf(manager).allNotifications.firstOrNull { it.extras.getString(PushNotifier.EXTRA_ALERT_ID) == id }

    /** The ids of the alerts the server has been acked, in any state. */
    private fun ackedIds(): Set<String> = inbox.acked.flatMap { request -> request.alertsList.map { it.alertId } }.toSet()

    private fun countUnmerged(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun countMerged(matcher: SemanticsMatcher): Int = composeRule.onAllNodes(matcher).fetchSemanticsNodes().size

    /** Waits until the bell's badge reads [text], which is the one count the bell shows. */
    private fun awaitBell(text: String) {
        composeRule.awaitUntil("the bell reads $text") { countUnmerged(hasTestTag(UNREAD) and hasText(text)) == 1 }
    }

    /** The notice row of [alert]: a row is one merged node, so its unread dot is among the node's content descriptions. */
    private fun row(alert: AlertFixture): SemanticsMatcher = hasTestTag(NOTICE_ROW) and hasText(alert.title, substring = true)

    private fun unreadDotOf(alert: AlertFixture): SemanticsMatcher = row(alert) and hasContentDescription(UNREAD_DOT)

    /** Opens Notices from the bell, and waits until it draws the rows of both alerts. */
    private fun openNotices() {
        composeRule.onNodeWithTag(BELL).performClick()
        composeRule.awaitUntil("the Notices screen is open") { countUnmerged(hasTestTag(NOTICES_BACK)) == 1 }
        composeRule.awaitExactlyOne(row(cleared))
        composeRule.awaitExactlyOne(row(kept))
    }

    @Test
    fun aClearFromTheStreamCancelsItsNotificationAndRemovesItsUnreadRowAndItsPlaceInTheBellCount() {
        // The server keeps listing both alerts, so the clear alone marks the row read.
        postedUnreadAlerts()
        launch()
        awaitBell("2")

        // The other device clears one alert, and the clear arrives on the stream.
        inbox.pushCleared(1L, AlertCleared.newBuilder().setId(cleared.id).setReason("answered").setSeen(CLEARED_SEEN).build())
        awaitBell("1")
        assertNull("the cleared alert's notification is cancelled", postedFor(cleared.id))
        assertNotNull("the kept alert's notification stays", postedFor(kept.id))

        openNotices()
        assertEquals("the cleared row has no unread dot", 0, countMerged(unreadDotOf(cleared)))
        assertEquals("the kept row keeps its unread dot", 1, countMerged(unreadDotOf(kept)))
    }

    @Test
    fun aClearPushWithTheAppStoppedCancelsItsNotificationAndTheNoticesShowNoUnreadMarkForIt() {
        // The server keeps listing both alerts, so the clear alone marks the row read.
        val service = postedUnreadAlerts()

        service.onMessage(PushMessage(clearPush(cleared), decrypted = true), INSTANCE)
        assertNull("the cleared alert's notification is cancelled", postedFor(cleared.id))
        assertNotNull("the kept alert's notification stays", postedFor(kept.id))
        assertEquals(
            "the clear leaves only the kept alert unseen",
            listOf(kept.id),
            AlertBook(application) { ALERT_TIME }.unseen(),
        )

        launch()
        awaitBell("1")
        openNotices()
        assertEquals("the cleared row has no unread dot", 0, countMerged(unreadDotOf(cleared)))
        assertEquals("the kept row keeps its unread dot", 1, countMerged(unreadDotOf(kept)))
    }
}
