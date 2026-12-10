package io.github.joshsymonds.orrery.push

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.content.Context
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.MainActivity
import io.github.joshsymonds.orrery.ServerSettings
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.InboxAlert
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.api.RecordedRequest
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertAckState as AlertAckStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxAckRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxAckResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RegisterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.RegisterResponse
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_ANSWER
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_KEY
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_PANE
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_QUESTION_HASH
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_REQUEST
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_SESSION
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_TIME
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.notificationId
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.json.JSONArray
import org.json.JSONObject
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.unifiedpush.android.connector.data.PublicKeySet
import org.unifiedpush.android.connector.data.PushEndpoint
import org.unifiedpush.android.connector.data.PushMessage

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class OrreryPushServiceTest {
    private val application = ApplicationProvider.getApplicationContext<Context>()
    private val manager = application.getSystemService(NotificationManager::class.java)
    private val server = FakeOrreryServer()
    private val inbox = FakeInbox(server)
    private val service: OrreryPushService =
        Robolectric.buildService(OrreryPushService::class.java).create().get()

    private val instance = "default"
    private val endpointUrl = "https://push.example.com/up/synthetic"
    private val publicKey = "synthetic-public-key"
    private val authSecret = "synthetic-auth-secret"
    private val pane = "%7"
    private val session = "synthetic-session"
    private val noticeTime = "1700000200"
    private val olderSeen = "1700000100"
    private val registerPath = "/orrery.v1.Push/Register"
    private val syntheticAlert = "synthetic-alert"
    private val otherAlert = "other-alert"
    private val alertId = "alert-7"
    private val otherAlertId = "alert-8"

    // The book stamps its writes with the phone's own clock, which these tests do not set. An alert timed far ahead
    // stays in the book's history whenever the service writes it, so the seeded rows survive.
    private val farFuture = 4_102_444_800L

    @Before
    fun setUp() {
        ServerSettings(application).saveServerUrl(server.baseUrl)
        server.respond(registerPath, RegisterResponse.getDefaultInstance())
        shadowOf(RuntimeEnvironment.getApplication()).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
    }

    @After
    fun tearDown() {
        server.close()
    }

    private fun payload(
        pane: String = this.pane,
        question: String = "Run synthetic tests?",
        questionHash: String = "qh-synthetic-1",
        session: String? = null,
        time: String? = null,
        silent: Any? = null,
        options: List<String>? = null,
        request: String? = null,
    ): ByteArray = JSONObject()
        .put("pane", pane)
        .put("host", "synthetic-host")
        .put("project", "synthetic-project")
        .put("state", "waiting")
        .put("summary", "Synthetic summary.")
        .put("label", "synthetic-label")
        .put("question", question)
        .put("question_hash", questionHash)
        .apply {
            session?.let { put("session", it) }
            time?.let { put("time", it) }
            silent?.let { put("silent", it) }
            options?.let { put("options", JSONArray(it)) }
            request?.let { put("request", it) }
        }
        .toString()
        .toByteArray(Charsets.UTF_8)

    private fun alertPayload(
        alert: String = syntheticAlert,
        summary: String = "Synthetic alert summary.",
        time: String = noticeTime,
        id: String? = null,
    ): ByteArray = JSONObject()
        .put("pane", "")
        .put("host", "synthetic-host")
        .put("project", alert)
        .put("state", "firing")
        .put("summary", summary)
        .put("label", "")
        .put("question", "")
        .put("question_hash", "qh-synthetic-alert")
        .put("time", time)
        .put("alert", alert)
        .apply { id?.let { put("id", it) } }
        .toString()
        .toByteArray(Charsets.UTF_8)

    private fun clearPayload(
        host: String? = "synthetic-host",
        pane: String? = null,
        session: String? = null,
        seen: String? = null,
        alert: String? = null,
        id: String? = null,
    ): ByteArray = JSONObject()
        .put("kind", "clear")
        .apply {
            host?.let { put("host", it) }
            pane?.let { put("pane", it) }
            session?.let { put("session", it) }
            seen?.let { put("seen", it) }
            alert?.let { put("alert", it) }
            id?.let { put("id", it) }
        }
        .toString()
        .toByteArray(Charsets.UTF_8)

    private fun postedFor(tag: String): Notification? =
        shadowOf(manager).getNotification(null, notificationId("synthetic-host", tag))

    private fun postedAlert(alert: String = syntheticAlert): Notification? =
        postedFor("alert:$alert")

    /**
     * Waits until the fake server has [count] requests, failing once nothing is in flight and they have not all come.
     * They come from the service's call on other threads; the wait ends on that work, not on a clock.
     */
    private fun awaitRequests(count: Int): List<RecordedRequest> {
        Quiescence.awaitUntil("$count request(s) to the fake server") { server.requests.size >= count }
        return server.requests
    }

    private fun posted(): Notification {
        val notification = shadowOf(manager).getNotification(null, notificationId("synthetic-host", pane))
        assertNotNull("expected a notification for pane $pane", notification)
        return notification
    }

    private fun alertOf(id: String, alert: String): InboxAlert = InboxAlert(
        id = id,
        key = "alert:$alert",
        state = "firing",
        title = alert,
        body = "Synthetic alert summary.",
        block = "",
        message = 0L,
        time = farFuture,
        quiet = false,
        seen = 0L,
    )

    private fun book(): AlertBook = AlertBook(application) { farFuture }

    /** Waits until the fake server has [count] Inbox.Ack requests and the push service's ack work has finished. */
    private fun awaitAcks(count: Int) {
        Quiescence.awaitUntil("$count ack(s) to the fake server") { inbox.acked.size >= count }
        Quiescence.awaitUntil("the ack work to finish") { Quiescence.backgroundWorkRunning() == 0 }
    }

    private fun ackedAlerts(request: InboxAckRequest): List<Pair<String, AlertAckStateProto>> =
        request.alertsList.map { it.alertId to it.state }

    @Test
    fun newEndpointPostsOneRegisterWithEndpointAndKeys() {
        service.onNewEndpoint(PushEndpoint(endpointUrl, PublicKeySet(publicKey, authSecret)), instance)

        val requests = awaitRequests(1)
        assertEquals(1, requests.size)
        val request = requests.single()
        assertEquals("POST", request.method)
        assertEquals(registerPath, request.rawPath)
        assertEquals(
            RegisterRequest.newBuilder().setEndpoint(endpointUrl).setP256Dh(publicKey).setAuth(authSecret).build(),
            RegisterRequest.parseFrom(request.body),
        )
        // The registration retries until the server accepts, so it must take the answer before the server closes;
        // left running, it retries a closed server for the rest of the JVM.
        Quiescence.awaitUntil("the registration to take its answer") { Quiescence.backgroundWorkRunning() == 0 }
        assertEquals(1, server.requests.size)
    }

    @Test
    fun endpointWithoutKeysPostsNothing() {
        service.onNewEndpoint(PushEndpoint(endpointUrl, null), instance)

        assertEquals("no registration work starts", 0, Quiescence.backgroundWorkRunning())
        assertTrue(server.requests.isEmpty())
    }

    @Test
    fun decryptedQuestionPostsNotificationWithKeyActionsCarryingQuestionHash() {
        service.onMessage(PushMessage(payload(question = """{"tool":"Bash","input":{"command":"ls"}}"""), decrypted = true), instance)

        val notification = posted()
        assertEquals(
            "synthetic-project asks to run Bash",
            notification.extras.getCharSequence(Notification.EXTRA_TITLE).toString(),
        )
        assertEquals(
            "ls",
            notification.extras.getCharSequence(Notification.EXTRA_TEXT).toString(),
        )
        val actions = notification.actions.orEmpty()
        assertEquals(3, actions.size)
        listOf("1", "2", "3").forEachIndexed { index, key ->
            val intent = shadowOf(actions[index].actionIntent).savedIntent
            assertEquals(key, intent.getStringExtra(EXTRA_KEY))
            assertEquals("qh-synthetic-1", intent.getStringExtra(EXTRA_QUESTION_HASH))
        }
    }

    @Test
    fun sessionOptionsAndRequestReachTheActions() {
        val message = payload(pane = "", session = session, options = listOf("Allow", "Deny"), request = "req-synthetic")
        service.onMessage(PushMessage(message, decrypted = true), instance)

        val actions = checkNotNull(postedFor(session)) { "expected a notification for session $session" }.actions.orEmpty()
        assertEquals(listOf("Allow", "Deny", "Reply"), actions.map { it.title.toString() })
        val allow = shadowOf(actions[0].actionIntent).savedIntent
        assertEquals(session, allow.getStringExtra(EXTRA_SESSION))
        assertEquals("req-synthetic", allow.getStringExtra(EXTRA_REQUEST))
        assertEquals("Allow", allow.getStringExtra(EXTRA_ANSWER))
        assertEquals(session, shadowOf(actions[1].actionIntent).savedIntent.getStringExtra(EXTRA_SESSION))
    }

    @Test
    fun undecryptedMessagePostsNoNotification() {
        service.onMessage(PushMessage(payload(), decrypted = false), instance)

        assertTrue(shadowOf(manager).allNotifications.isEmpty())
    }

    @Test
    fun malformedJsonPostsNoNotification() {
        service.onMessage(PushMessage("{not json".toByteArray(Charsets.UTF_8), decrypted = true), instance)

        assertTrue(shadowOf(manager).allNotifications.isEmpty())
    }

    @Test
    fun emptyPanePostsNoNotification() {
        service.onMessage(PushMessage(payload(pane = ""), decrypted = true), instance)

        assertTrue(shadowOf(manager).allNotifications.isEmpty())
    }

    @Test
    fun sessionNoticeWithEmptyPanePostsUnderHostAndSession() {
        service.onMessage(PushMessage(payload(pane = "", session = session), decrypted = true), instance)

        assertNotNull("expected a notification for session $session", postedFor(session))
    }

    @Test
    fun noticeTimeReachesNotification() {
        service.onMessage(PushMessage(payload(time = noticeTime), decrypted = true), instance)

        assertEquals(noticeTime.toLong(), posted().extras.getLong(EXTRA_TIME))
    }

    @Test
    fun silentNoticePostsOnSilentChannel() {
        service.onMessage(PushMessage(payload(silent = "true"), decrypted = true), instance)

        assertEquals(PushNotifier.SILENT_CHANNEL_ID, posted().channelId)
    }

    @Test
    fun noticeWithoutSilentKeyPostsOnDefaultChannel() {
        service.onMessage(PushMessage(payload(), decrypted = true), instance)

        assertEquals(PushNotifier.CHANNEL_ID, posted().channelId)
    }

    @Test
    fun noticeWithSilentValueOtherThanStringTrueStaysShownOnDefaultChannel() {
        listOf("false", "TRUE", "yes", "1", "", true, false).forEach { value ->
            manager.cancelAll()
            service.onMessage(PushMessage(payload(silent = value), decrypted = true), instance)

            assertEquals("silent value $value", PushNotifier.CHANNEL_ID, posted().channelId)
        }
    }

    @Test
    fun noticeWithNonDecimalTimeIsDropped() {
        service.onMessage(PushMessage(payload(time = "soon"), decrypted = true), instance)

        assertTrue(shadowOf(manager).allNotifications.isEmpty())
    }

    @Test
    fun paneClearWithOlderSeenLeavesNotice() {
        service.onMessage(PushMessage(payload(time = noticeTime), decrypted = true), instance)
        service.onMessage(PushMessage(clearPayload(pane = pane, seen = olderSeen), decrypted = true), instance)

        assertNotNull(postedFor(pane))
    }

    @Test
    fun paneClearAtNoticeTimeRemovesNotice() {
        service.onMessage(PushMessage(payload(time = noticeTime), decrypted = true), instance)
        assertNotNull(postedFor(pane))
        service.onMessage(PushMessage(clearPayload(pane = pane, seen = noticeTime), decrypted = true), instance)

        assertNull(postedFor(pane))
    }

    @Test
    fun sessionClearWithOlderSeenLeavesSessionNotice() {
        service.onMessage(PushMessage(payload(pane = "", session = session, time = noticeTime), decrypted = true), instance)
        service.onMessage(PushMessage(clearPayload(session = session, seen = olderSeen), decrypted = true), instance)

        assertNotNull(postedFor(session))
    }

    @Test
    fun sessionClearAtNoticeTimeRemovesSessionNotice() {
        service.onMessage(PushMessage(payload(pane = "", session = session, time = noticeTime), decrypted = true), instance)
        assertNotNull(postedFor(session))
        service.onMessage(PushMessage(clearPayload(session = session, seen = noticeTime), decrypted = true), instance)

        assertNull(postedFor(session))
    }

    @Test
    fun clearWithoutSeenPostsNothing() {
        service.onMessage(PushMessage(payload(), decrypted = true), instance)
        service.onMessage(PushMessage(clearPayload(pane = pane), decrypted = true), instance)

        assertNotNull(postedFor(pane))
    }

    @Test
    fun clearWithNonDecimalSeenPostsNothing() {
        service.onMessage(PushMessage(payload(), decrypted = true), instance)
        service.onMessage(PushMessage(clearPayload(pane = pane, seen = "soon"), decrypted = true), instance)

        assertNotNull(postedFor(pane))
    }

    @Test
    fun clearWithoutPaneAndSessionPostsNothing() {
        PushNotifier(application).show(
            PushEvent(
                pane = "",
                host = "synthetic-host",
                project = "synthetic-project",
                state = "waiting",
                summary = "Synthetic summary.",
                label = "synthetic-label",
                question = "",
                questionHash = "",
            ),
        )
        service.onMessage(PushMessage(clearPayload(seen = noticeTime), decrypted = true), instance)

        assertNotNull(postedFor(""))
    }

    @Test
    fun alertPushWithEmptyPanePostsUnderHostAndAlertWithFiringTitleSummaryAndNoActions() {
        service.onMessage(PushMessage(alertPayload(), decrypted = true), instance)

        val notification = checkNotNull(postedAlert()) { "expected a notification for alert $syntheticAlert" }
        assertEquals(1, shadowOf(manager).allNotifications.size)
        assertEquals(
            "synthetic-alert",
            notification.extras.getCharSequence(Notification.EXTRA_TITLE).toString(),
        )
        assertEquals(
            "Synthetic alert summary.",
            notification.extras.getCharSequence(Notification.EXTRA_TEXT).toString(),
        )
        assertTrue(notification.actions.orEmpty().isEmpty())
    }

    @Test
    fun alertNoticeTapOpensMainScreenWithoutPaneOrSession() {
        service.onMessage(PushMessage(alertPayload(), decrypted = true), instance)

        val intent = shadowOf(checkNotNull(postedAlert()).contentIntent).savedIntent
        assertEquals(MainActivity::class.java.name, intent.component?.className)
        assertNull(intent.getStringExtra(EXTRA_PANE))
        assertNull(intent.getStringExtra(EXTRA_SESSION))
    }

    @Test
    fun alertNamedLikeSessionDoesNotReplaceSessionNotice() {
        service.onMessage(PushMessage(payload(pane = "", session = session, time = noticeTime), decrypted = true), instance)
        service.onMessage(PushMessage(alertPayload(alert = session), decrypted = true), instance)

        assertEquals(2, shadowOf(manager).allNotifications.size)
        assertEquals(
            "Synthetic summary.",
            checkNotNull(postedFor(session)).extras.getCharSequence(Notification.EXTRA_TEXT).toString(),
        )
    }

    @Test
    fun laterAlertPushReplacesEarlierNoticeForSameAlert() {
        service.onMessage(PushMessage(alertPayload(summary = "First.", time = olderSeen), decrypted = true), instance)
        service.onMessage(PushMessage(alertPayload(summary = "Second.", time = noticeTime), decrypted = true), instance)

        val notification = checkNotNull(postedAlert())
        assertEquals(1, shadowOf(manager).allNotifications.size)
        assertEquals("Second.", notification.extras.getCharSequence(Notification.EXTRA_TEXT).toString())
        assertEquals(noticeTime.toLong(), notification.extras.getLong(EXTRA_TIME))
    }

    @Test
    fun alertClearWithOlderSeenLeavesAlertNotice() {
        service.onMessage(PushMessage(alertPayload(time = noticeTime), decrypted = true), instance)
        service.onMessage(PushMessage(clearPayload(alert = syntheticAlert, seen = olderSeen), decrypted = true), instance)

        assertNotNull(postedAlert())
    }

    @Test
    fun alertClearAtNoticeTimeRemovesAlertNotice() {
        service.onMessage(PushMessage(alertPayload(time = noticeTime), decrypted = true), instance)
        assertNotNull(postedAlert())
        service.onMessage(PushMessage(clearPayload(alert = syntheticAlert, seen = noticeTime), decrypted = true), instance)

        assertNull(postedAlert())
    }

    @Test
    fun alertClearForAnotherAlertLeavesAlertNotice() {
        service.onMessage(PushMessage(alertPayload(time = noticeTime), decrypted = true), instance)
        service.onMessage(PushMessage(clearPayload(alert = otherAlert, seen = noticeTime), decrypted = true), instance)

        assertNotNull(postedAlert())
    }

    @Test
    fun pushWithIdPostsItsNotificationAndSendsOneDeliveredAckForThatId() {
        service.onMessage(PushMessage(alertPayload(id = alertId), decrypted = true), instance)

        assertNotNull(postedAlert())
        awaitAcks(1)
        assertEquals(1, inbox.acked.size)
        assertEquals(
            listOf(alertId to AlertAckStateProto.ALERT_ACK_STATE_DELIVERED),
            ackedAlerts(inbox.acked.single()),
        )
    }

    @Test
    fun aSecondPushOfTheSameIdPostsNothingAndSendsNoAck() {
        service.onMessage(PushMessage(alertPayload(id = alertId), decrypted = true), instance)
        awaitAcks(1)

        service.onMessage(PushMessage(alertPayload(id = alertId, summary = "Second."), decrypted = true), instance)
        Quiescence.awaitUntil("the second push's work to finish") { Quiescence.backgroundWorkRunning() == 0 }

        assertEquals(
            "Synthetic alert summary.",
            checkNotNull(postedAlert()).extras.getCharSequence(Notification.EXTRA_TEXT).toString(),
        )
        assertEquals(1, inbox.acked.size)
    }

    @Test
    fun pushOfAnIdTheAppAlreadyPostedPostsNothingAndSendsNoAck() {
        book().showOnce(alertId) { true }

        service.onMessage(PushMessage(alertPayload(id = alertId), decrypted = true), instance)
        Quiescence.awaitUntil("the push's work to finish") { Quiescence.backgroundWorkRunning() == 0 }

        assertNull(postedAlert())
        assertTrue(inbox.acked.isEmpty())
    }

    @Test
    fun aFailedAckIsSentWithTheNextPushsCall() {
        inbox.replyAcks { Reply.Failure(Code.UNAVAILABLE, "synthetic failure", 0L) }
        service.onMessage(PushMessage(alertPayload(id = alertId), decrypted = true), instance)
        awaitAcks(1)
        assertEquals(listOf(alertId), book().pendingAcks().map { it.alertId })

        inbox.replyAcks { Reply.Message(InboxAckResponse.getDefaultInstance(), 0L) }
        service.onMessage(
            PushMessage(alertPayload(alert = otherAlert, id = otherAlertId), decrypted = true),
            instance,
        )
        awaitAcks(2)

        val delivered = AlertAckStateProto.ALERT_ACK_STATE_DELIVERED
        assertEquals(listOf(alertId to delivered, otherAlertId to delivered), ackedAlerts(inbox.acked.last()))
        assertTrue(book().pendingAcks().isEmpty())
    }

    @Test
    fun clearWithIdCancelsOnlyThatAlertsNotificationAndMarksItsRowRead() {
        book().taken(alertOf(alertId, syntheticAlert), seq = 1L)
        book().taken(alertOf(otherAlertId, otherAlert), seq = 2L)
        service.onMessage(PushMessage(alertPayload(id = alertId), decrypted = true), instance)
        awaitAcks(1)
        service.onMessage(PushMessage(alertPayload(alert = otherAlert, id = otherAlertId), decrypted = true), instance)
        awaitAcks(2)
        assertNotNull(postedAlert())
        assertNotNull(postedAlert(otherAlert))

        service.onMessage(
            PushMessage(clearPayload(alert = syntheticAlert, id = alertId, seen = noticeTime), decrypted = true),
            instance,
        )

        assertNull(postedAlert())
        assertNotNull(postedAlert(otherAlert))
        assertEquals(mapOf(alertId to true, otherAlertId to false), book().rows.value.associate { it.id to it.read })
    }
}
