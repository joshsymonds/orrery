package io.github.joshsymonds.vada.push

import android.app.Notification
import android.app.NotificationManager
import android.app.RemoteInput
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.os.Looper
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.vada.VadaActivity
import io.github.joshsymonds.vada.ServerSettings
import io.github.joshsymonds.vada.api.FakeInbox
import io.github.joshsymonds.vada.api.FakeVadaServer
import io.github.joshsymonds.vada.api.Quiescence
import io.github.joshsymonds.vada.api.Reply
import io.github.joshsymonds.vada.gen.vada.v1.AlertAckState as AlertAckStateProto
import io.github.joshsymonds.vada.gen.vada.v1.AnswerRequest
import io.github.joshsymonds.vada.gen.vada.v1.ClientMessage
import io.github.joshsymonds.vada.gen.vada.v1.InboxAckRequest
import io.github.joshsymonds.vada.gen.vada.v1.InboxSendRequest
import io.github.joshsymonds.vada.gen.vada.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.vada.gen.vada.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.vada.gen.vada.v1.SayRequest
import io.github.joshsymonds.vada.gen.vada.v1.SendKeysRequest
import io.github.joshsymonds.vada.gen.vada.v1.SendTextRequest
import io.github.joshsymonds.vada.push.PushNotifier.Companion.ACTION_KEY
import io.github.joshsymonds.vada.push.PushNotifier.Companion.ACTION_REPLY
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_ALERT_ID
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_ANSWER
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_DIR
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_HOST
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_KEY
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_NOTIFICATION_ID
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_PANE
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_QUESTION_HASH
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_REQUEST
import io.github.joshsymonds.vada.push.PushNotifier.Companion.EXTRA_SESSION
import io.github.joshsymonds.vada.push.PushNotifier.Companion.REMOTE_INPUT_KEY
import io.github.joshsymonds.vada.push.PushNotifier.Companion.notificationId
import java.net.ServerSocket
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class VadaReplyReceiverTest {
    private companion object {
        const val PANE = "pane"
        const val SESSION = "session"
    }

    private val context = ApplicationProvider.getApplicationContext<Context>()
    private val manager = context.getSystemService(NotificationManager::class.java)
    private val server = FakeVadaServer()

    private val dir = "vada-demo"
    private val host = "devbox"
    private val pane = "%3"
    private val session = "sess-1"
    private val requestId = "req-1"
    private val id = notificationId(host, pane)
    private val questionHash = "h"
    private val alertId = "alert-synthetic-1"
    private val paneEvent = PushEvent(
        pane = pane,
        host = host,
        project = dir,
        state = "waiting",
        summary = "Build finished",
        label = "build",
        question = "Run tests?",
        questionHash = questionHash,
        id = alertId,
    )
    private val inboxSendPath = "/vada.v1.Inbox/Send"
    private val inboxAckPath = "/vada.v1.Inbox/Ack"

    private val promptChangedText = "The question changed before your answer arrived. Open it to see what it asks now."
    private val refusedAnswerText = "The server refused it. Open it to see why."
    private val refusedReplyText = "The server refused your reply. It is kept in the app."
    private val noAnswerText = "The server did not answer in time; it may have landed. Open it to see."
    private val replyNoAnswerText = "The server did not answer in time; it may have landed. Open it to see. It is kept in the app."
    private val answerNotReachedText = "Your answer did not reach the server."
    private val replyNotReachedText = "Your reply did not reach the server. It is kept in the app."
    private val unkeptReplyNotReachedText = "Your reply did not reach the server."
    private val unkeptRefusedReplyText = "The server refused your reply."

    @Before
    fun setUp() {
        ServerSettings(context).saveServerUrl(server.baseUrl)
        // A reply goes as an inbox message, which the fake answers as sent unless a test says otherwise.
        FakeInbox(server)
        shadowOf(RuntimeEnvironment.getApplication()).grantPermissions(android.Manifest.permission.POST_NOTIFICATIONS)
        PushNotifier(context).show(paneEvent)
    }

    @After
    fun tearDown() {
        server.close()
    }

    @Test
    fun keyActionPostsOneKeysRequestThenMarksPaneSeenAndCancels() {
        FakeInbox(server).answerSends(::deliveredReceipt)

        deliverKey("2")
        awaitDelivered { paths().contains(inboxAckPath) && !isShowing() }

        assertEquals(listOf(inboxSendPath, inboxAckPath), paths())
        val request = requestTo(inboxSendPath)
        assertEquals("POST", request.method)
        assertEquals(
            SendKeysRequest.newBuilder().setPane(pane).setHost(host).addKeys("2").setExpectQuestion(questionHash).build(),
            InboxSendRequest.parseFrom(request.body).message.sendKeys,
        )
        assertEquals(listOf(alertId to AlertAckStateProto.ALERT_ACK_STATE_SEEN), ackedAlerts())
        assertFalse(isShowing())
    }

    @Test
    fun keyActionOnPromptChangedShowsNotAnsweredAndKeepsNotification() {
        server.failSends(Code.ABORTED, "question refused")

        deliverKey("2")
        awaitDelivered { shownTitle() == "$dir: not answered" }

        assertEquals(listOf(inboxSendPath), paths())
        assertEquals("$dir: not answered", shownTitle())
        assertEquals(promptChangedText, shownText())
        assertOpensThisNotice()
    }

    @Test
    fun keyActionWithNoAnswerShowsNotConfirmedAndKeepsNotification() {
        server.drop(inboxSendPath)

        deliverKey("2")
        awaitDelivered { shownTitle() == "$dir: not confirmed" }

        assertEquals(listOf(inboxSendPath), paths())
        assertEquals(noAnswerText, shownText())
        assertOpensThisNotice()
    }

    @Test
    fun keyActionThatNeverReachedTheServerShowsNotSent() {
        pointAtClosedPort()

        deliverKey("2")
        awaitDelivered { shownTitle() == "$dir: not sent" }

        assertEquals(answerNotReachedText, shownText())
        assertOpensThisNotice()
    }

    @Test
    fun keyActionWithoutItsQuestionHashSendsNothingAndShowsNotSent() {
        deliverKey("2", hash = "")
        awaitDelivered { shownTitle() == "$dir: not sent" }

        assertTrue(server.requests.isEmpty())
        assertEquals(answerNotReachedText, shownText())
    }

    @Test
    fun failedSeenAfterLandedAnswerShowsNothing() {
        FakeInbox(server).answerSends(::deliveredReceipt)
        server.fail(inboxAckPath, Code.INTERNAL_ERROR, "boom")

        deliverKey("2")
        awaitDelivered { paths().contains(inboxAckPath) && !isShowing() }

        assertEquals(listOf(inboxSendPath, inboxAckPath), paths())
        assertNull(shown())
    }

    @Test
    fun replyPostsTypedTextOnceThenMarksPaneSeenAndCancels() {
        deliverPaneReply("synthetic reply")
        awaitDelivered { paths().contains(inboxAckPath) && !isShowing() }

        assertEquals(listOf(inboxSendPath, inboxAckPath), paths())
        val request = requestTo(inboxSendPath)
        assertEquals("POST", request.method)
        assertEquals(
            SendTextRequest.newBuilder().setPane(pane).setHost(host).setText("synthetic reply").build(),
            InboxSendRequest.parseFrom(request.body).message.sendText,
        )
        assertEquals(listOf(alertId to AlertAckStateProto.ALERT_ACK_STATE_SEEN), ackedAlerts())
        assertFalse(isShowing())
        assertEquals(emptyList<String>(), keptTexts(PANE, pane))
    }

    @Test
    fun replyRefusedShowsNotSentAndKeepsNotification() {
        server.fail(inboxSendPath, Code.INTERNAL_ERROR, "boom")

        deliverPaneReply("synthetic reply")
        awaitDelivered { shownTitle() == "$dir: not sent" }

        assertEquals(listOf(inboxSendPath), paths())
        assertEquals(refusedReplyText, shownText())
        assertEquals(listOf("synthetic reply"), keptTexts(PANE, pane))
        assertEquals(listOf(sentId()), keptIds(PANE, pane))
        assertOpensThisNotice()
    }

    @Test
    fun replyWithNoAnswerShowsNotConfirmedAndKeepsReply() {
        server.drop(inboxSendPath)

        deliverPaneReply("synthetic reply")
        awaitDelivered { shownTitle() == "$dir: not confirmed" }

        assertEquals(listOf(inboxSendPath), paths())
        assertEquals(replyNoAnswerText, shownText())
        assertEquals(listOf("synthetic reply"), keptTexts(PANE, pane))
        assertEquals(listOf(sentId()), keptIds(PANE, pane))
        assertOpensThisNotice()
    }

    @Test
    fun replyThatNeverReachedTheServerShowsNotSentAndKeepsReply() {
        pointAtClosedPort()

        deliverPaneReply("synthetic reply")
        awaitDelivered { shownTitle() == "$dir: not sent" }

        assertEquals(replyNotReachedText, shownText())
        assertEquals(listOf("synthetic reply"), keptTexts(PANE, pane))
        assertOpensThisNotice()
    }

    @Test
    fun blankReplySendsNothingKeepsNothingAndShowsNotSent() {
        deliverPaneReply("   ")
        awaitDelivered { shownTitle() == "$dir: not sent" }

        assertTrue(server.requests.isEmpty())
        assertEquals(unkeptReplyNotReachedText, shownText())
        assertEquals(emptyList<String>(), keptTexts(PANE, pane))
    }

    @Test
    fun replyNamingNoConversationSendsNothingKeepsNothingAndShowsNotSent() {
        deliverReply("synthetic reply", Intent(ACTION_REPLY))
        awaitDelivered { shownTitle() == "$dir: not sent" }

        assertTrue(server.requests.isEmpty())
        assertEquals(unkeptReplyNotReachedText, shownText())
        assertEquals(emptyList<String>(), keptTexts(PANE, pane))
        assertEquals(emptyList<String>(), keptTexts(SESSION, session))
    }

    @Test
    fun failedReplyWithoutHostSendsKeepsNothingAndShowsNotSentWithoutKeptSuffix() {
        server.fail(inboxSendPath, Code.INTERNAL_ERROR, "boom")

        deliverReply("synthetic reply", Intent(ACTION_REPLY).putExtra(EXTRA_PANE, pane))
        awaitDelivered { shownTitle() == "$dir: not sent" }

        assertEquals(listOf(inboxSendPath), paths())
        assertEquals(unkeptRefusedReplyText, shownText())
        assertEquals(emptyList<String>(), KeptReplies(context).kept("", PANE, pane).map { it.text })
        assertEquals(emptyList<String>(), keptTexts(PANE, pane))
    }

    @Test
    fun sessionOptionAnswersItsRequestWithItsLabelThenMarksSessionSeen() {
        FakeInbox(server).answerSends(::deliveredReceipt)

        deliverSessionOption(label = "Yes")
        awaitDelivered { paths().contains(inboxAckPath) && !isShowing() }

        assertEquals(listOf(inboxSendPath, inboxAckPath), paths())
        assertEquals(
            AnswerRequest.newBuilder().setId(session).setRequestId(requestId).setAnswer("Yes").build(),
            InboxSendRequest.parseFrom(requestTo(inboxSendPath).body).message.answer,
        )
        assertEquals(listOf(alertId to AlertAckStateProto.ALERT_ACK_STATE_SEEN), ackedAlerts())
        assertFalse(isShowing())
    }

    @Test
    fun sessionOptionForAGoneRequestShowsNotAnsweredAndKeepsNotification() {
        server.failSends(Code.NOT_FOUND, "")

        deliverSessionOption(label = "Yes")
        awaitDelivered { shownTitle() == "$dir: not answered" }

        assertEquals(listOf(inboxSendPath), paths())
        assertEquals(promptChangedText, shownText())
        assertOpensThisNotice()
    }

    @Test
    fun sessionOptionRefusedShowsNotAnsweredAndKeepsNotification() {
        server.failSends(Code.FAILED_PRECONDITION, "not waiting")

        deliverSessionOption(label = "Yes")
        awaitDelivered { shownTitle() == "$dir: not answered" }

        assertEquals(listOf(inboxSendPath), paths())
        assertEquals(refusedAnswerText, shownText())
        assertOpensThisNotice()
    }

    @Test
    fun sessionOptionWithNoAnswerShowsNotConfirmed() {
        server.drop(inboxSendPath)

        deliverSessionOption(label = "Yes")
        awaitDelivered { shownTitle() == "$dir: not confirmed" }

        assertEquals(noAnswerText, shownText())
        assertOpensThisNotice()
    }

    @Test
    fun sessionOptionNotReachedShowsNotSent() {
        pointAtClosedPort()

        deliverSessionOption(label = "Yes")
        awaitDelivered { shownTitle() == "$dir: not sent" }

        assertEquals(answerNotReachedText, shownText())
        assertOpensThisNotice()
    }

    @Test
    fun replyToSessionSaysWithFreshPromptIdThenMarksSessionSeen() {
        val inbox = FakeInbox(server)

        val notice = postSessionNotice()

        deliverSessionReply("synthetic reply", notice)
        awaitDelivered { paths().contains(inboxAckPath) && !isShowing(notice) }

        assertEquals(listOf(inboxSendPath, inboxAckPath), paths())
        val say = inbox.sent.single().say
        assertTrue(say.promptId.isNotEmpty())
        assertEquals(
            SayRequest.newBuilder().setId(session).setText("synthetic reply").setPromptId(say.promptId).build(),
            say,
        )
        assertEquals(listOf(alertId to AlertAckStateProto.ALERT_ACK_STATE_SEEN), ackedAlerts())
        assertFalse(isShowing(notice))
        assertEquals(emptyList<String>(), keptTexts(SESSION, session))
    }

    @Test
    fun sessionReplyRefusedShowsNotSentAndKeepsReply() {
        val inbox = FakeInbox(server)
        inbox.replySends { Reply.Failure(Code.INTERNAL_ERROR, "boom", 0L) }
        val notice = postSessionNotice()

        deliverSessionReply("synthetic reply", notice)
        awaitDelivered { shownTitle(notice) == "$dir: not sent" }

        assertEquals(listOf(inboxSendPath), paths())
        assertEquals(refusedReplyText, shownText(notice))
        assertEquals(listOf("synthetic reply"), keptTexts(SESSION, session))
        assertEquals(listOf(inbox.sent.single().say.promptId), keptIds(SESSION, session))
        assertEquals(emptyList<String>(), keptTexts(PANE, pane))
        assertOpensThisNotice(notice)
    }

    @Test
    fun manifestResolvesBothActionsToNonExportedVadaReplyReceiver() {
        assertEquals("${context.packageName}.action.KEY", ACTION_KEY)
        assertEquals("${context.packageName}.action.REPLY", ACTION_REPLY)
        listOf(ACTION_KEY, ACTION_REPLY).forEach { action ->
            val resolved = context.packageManager
                .queryBroadcastReceivers(Intent(action).setPackage(context.packageName), 0)
            assertEquals("action $action", 1, resolved.size)
            assertEquals(VadaReplyReceiver::class.java.name, resolved.single().activityInfo.name)
            assertFalse("action $action", resolved.single().activityInfo.exported)
        }
    }

    @Test
    fun swipingAlertNoticeAcksItsAlertSeen() {
        val delete = checkNotNull(shown()?.deleteIntent)

        context.sendBroadcast(shadowOf(delete).savedIntent)
        awaitDelivered { paths().contains(inboxAckPath) }

        assertEquals(listOf(inboxAckPath), paths())
        assertEquals(listOf(alertId to AlertAckStateProto.ALERT_ACK_STATE_SEEN), ackedAlerts())
    }

    @Test
    fun alertReceiverIsRegisteredNotExported() {
        val receiver = context.packageManager.getReceiverInfo(ComponentName(context, VadaAlertSeenReceiver::class.java), 0)

        assertFalse(receiver.exported)
    }

    private fun deliverKey(key: String, hash: String = questionHash) = send(
        Intent(ACTION_KEY)
            .putExtra(EXTRA_PANE, pane)
            .putExtra(EXTRA_HOST, host)
            .putExtra(EXTRA_KEY, key)
            .putExtra(EXTRA_QUESTION_HASH, hash)
            .putExtra(EXTRA_ALERT_ID, alertId),
    )

    private fun deliverSessionOption(label: String) = send(
        Intent(ACTION_KEY)
            .putExtra(EXTRA_SESSION, session)
            .putExtra(EXTRA_REQUEST, requestId)
            .putExtra(EXTRA_ANSWER, label)
            .putExtra(EXTRA_ALERT_ID, alertId),
    )

    /** The alerts the one Inbox.Ack the receiver sent acks, as each alert's id and state, in order. */
    private fun ackedAlerts(): List<Pair<String, AlertAckStateProto>> =
        InboxAckRequest.parseFrom(requestTo(inboxAckPath).body).alertsList.map { it.alertId to it.state }

    private fun deliverPaneReply(text: String) = deliverReply(text, postedReplyIntent(id))

    private fun deliverSessionReply(text: String, notice: Int) = deliverReply(text, postedReplyIntent(notice), notice)

    /** Delivers a typed reply through the Reply action of a posted notice, so the reply's host is PushNotifier's. */
    private fun deliverReply(text: String, intent: Intent, notice: Int = id) {
        val results = Bundle().apply { putCharSequence(REMOTE_INPUT_KEY, text) }
        RemoteInput.addResultsToIntent(arrayOf(RemoteInput.Builder(REMOTE_INPUT_KEY).build()), intent, results)
        send(intent, notice)
    }

    /** The intent of the Reply action the notice with [notice] id shows. */
    private fun postedReplyIntent(notice: Int): Intent {
        val reply = checkNotNull(shown(notice)).actions.orEmpty().single { it.remoteInputs.orEmpty().isNotEmpty() }
        return shadowOf(reply.actionIntent).savedIntent
    }

    /** Posts the session's notice, whose Reply action names the session, and returns its id. */
    private fun postSessionNotice(): Int {
        PushNotifier(context).show(paneEvent.copy(session = session))
        return notificationId(host, session)
    }

    private fun send(intent: Intent, notice: Int = id) {
        context.sendBroadcast(
            intent.setPackage(context.packageName)
                .putExtra(EXTRA_NOTIFICATION_ID, notice)
                .putExtra(EXTRA_DIR, dir),
        )
    }

    /** Points the app at an address nothing listens on, so a request never reaches a server. */
    private fun pointAtClosedPort() {
        val port = ServerSocket(0).use { it.localPort }
        ServerSettings(context).saveServerUrl("http://127.0.0.1:$port")
    }

    private fun keptTexts(kind: String, conversation: String): List<String> =
        KeptReplies(context).kept(host, kind, conversation).map { it.text }

    /** The ids the kept replies of the conversation are kept under: the ids of the messages they were sent as. */
    private fun keptIds(kind: String, conversation: String): List<String> =
        KeptReplies(context).kept(host, kind, conversation).map { it.id }

    /** The id of the one message the receiver sent through Inbox.Send. */
    private fun sentId(): String = InboxSendRequest.parseFrom(requestTo(inboxSendPath).body).message.id

    private fun paths(): List<String> = server.requests.map { it.rawPath }

    private fun requestTo(path: String) = server.requests.single { it.rawPath == path }

    private fun isShowing(notice: Int = id): Boolean = manager.activeNotifications.any { it.id == notice }

    private fun shown(notice: Int = id): Notification? =
        manager.activeNotifications.firstOrNull { it.id == notice }?.notification

    private fun shownTitle(notice: Int = id): String? =
        shown(notice)?.extras?.getCharSequence(Notification.EXTRA_TITLE)?.toString()

    private fun shownText(notice: Int = id): String? =
        shown(notice)?.extras?.getCharSequence(Notification.EXTRA_TEXT)?.toString()

    /** The shown result keeps the notice's Open action, which opens the notice's own activity. */
    private fun assertOpensThisNotice(notice: Int = id) {
        val actions = checkNotNull(shown(notice)).actions.orEmpty()
        assertEquals(listOf("Open"), actions.map { it.title.toString() })
        val opened = shadowOf(actions.single().actionIntent).savedIntent
        assertEquals(VadaActivity::class.java.name, opened.component?.className)
        assertEquals(notice, opened.getIntExtra(EXTRA_NOTIFICATION_ID, -1))
    }

    /**
     * Idles the main looper until [delivered] holds and the receiver's work has finished. The receiver's call runs on
     * other threads; the wait ends on that work, not on a clock.
     */
    private fun awaitDelivered(delivered: () -> Boolean) {
        Quiescence.awaitUntil(
            "the action delivered",
            step = { shadowOf(Looper.getMainLooper()).idle() },
            condition = { delivered() && Quiescence.inFlight() == null },
        )
    }
}

/** The receipt the server answers [message] with, as delivered. */
private fun deliveredReceipt(message: ClientMessage): MessageReceiptProto =
    receipt(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED)

/** The receipt the server answers [message] with, failed with [code] and [reason]. */
private fun failedReceipt(message: ClientMessage, code: String, reason: String): MessageReceiptProto =
    receipt(message, ReceiptStateProto.RECEIPT_STATE_FAILED, code, reason)

private fun receipt(
    message: ClientMessage,
    state: ReceiptStateProto,
    code: String = "",
    reason: String = "",
): MessageReceiptProto = MessageReceiptProto.newBuilder()
    .setId(message.id)
    .setState(state)
    .setCode(code)
    .setReason(reason)
    .build()

/** Answers each Inbox.Send with a failed receipt of [code] and [reason], as a send the server refuses is answered. */
private fun FakeVadaServer.failSends(code: Code, reason: String) {
    FakeInbox(this).answerSends { message -> failedReceipt(message, code.codeName, reason) }
}
