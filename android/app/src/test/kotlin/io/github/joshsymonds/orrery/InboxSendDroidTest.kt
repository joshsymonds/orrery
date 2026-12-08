package io.github.joshsymonds.orrery

import android.Manifest
import android.app.NotificationManager
import android.app.RemoteInput
import android.content.Context
import android.os.Bundle
import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsNode
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.push.KeptReplies
import io.github.joshsymonds.orrery.push.PushEvent
import io.github.joshsymonds.orrery.push.PushNotifier
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_DIR
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_NOTIFICATION_ID
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.REMOTE_INPUT_KEY
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.notificationId
import io.github.joshsymonds.orrery.ui.DockLines
import io.github.joshsymonds.orrery.ui.PaneScreen
import io.github.joshsymonds.orrery.ui.SessionScreen
import java.util.concurrent.CountDownLatch
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

/**
 * What a pane or session message the phone sends looks like on the way: every send goes through Inbox.Send under the id it
 * is sent as, and the screen draws the message as the app draws a sent message today. The sent message is drawn at once,
 * while its send is unanswered. A failed receipt or no answer takes it away, shows the error the dock shows and keeps the
 * draft. A queued receipt shows the queued line. A repeat after no answer goes as the first id, and so does a kept
 * notification reply sent again from the dock. No old send call is made, and no word beyond the app's own is drawn.
 */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1000dp")
class InboxSendDroidTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private companion object {
        const val PANE_ID = "%3"
        const val PANE_HOST = "example-host"
        const val PANE_KIND = "pane"
        const val SESSION_ID = "0123456789abcdef0123456789abcdef"
        const val DRAFT = "synthetic draft"
        const val REPLY = "synthetic reply"
        const val NOTIFIED_TEXT = "synthetic notified reply"
        const val SENDING = "SENDING"
        const val QUEUED_TAG = "send-queued"
        const val DIR = "orrery-demo"
        const val FAILED_REASON = "the pane is gone"
        const val CLOCK_STEP_MILLIS = 1_000L
        const val FIXTURE_CHANGED = 4102444800L
        const val FIXTURE_SEEN = 4102444900L
        const val SYNTHETIC_ORIGIN = "synthetic origin"
        const val PANES_PATH = "/orrery.v1.Panes/List"
        const val CONVERSATION_PATH = "/orrery.v1.Panes/Conversation"
        const val SEEN_PATH = "/orrery.v1.Panes/MarkSeen"
        const val PANE_STREAM_PATH = "/orrery.v1.Panes/WatchConversation"
        const val SESSION_STREAM_PATH = "/orrery.v1.Sessions/WatchConversation"
        const val INBOX_SEND_PATH = "/orrery.v1.Inbox/Send"
        const val OLD_PANE_SEND_PATH = "/orrery.v1.Panes/SendText"
        const val OLD_SESSION_SEND_PATH = "/orrery.v1.Control/Say"
    }

    @Test
    fun aPaneMessageIsDrawnWithItsTextAsSendingBeforeItsSendIsAnswered() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val released = CountDownLatch(1)
            inbox.answerSends { message ->
                released.await()
                sentReceipt(message.id)
            }
            try {
                servePane(server)
                setPane(clientOn(server))
                composeRule.awaitExactlyOne(hasText(REPLY))
                val before = drawnWords()

                send(DRAFT)
                composeRule.awaitUntil("the send reached the server") { inbox.sent.size == 1 }
                composeRule.mainClock.advanceTimeBy(CLOCK_STEP_MILLIS)

                composeRule.awaitExactlyOne(hasText(DRAFT))
                composeRule.awaitExactlyOne(hasText(SENDING))
                assertEquals(DRAFT, inbox.sent.single().sendText.text)
                assertDrawnNothingBeyond(before, setOf(DRAFT, SENDING))
            } finally {
                released.countDown()
            }
        }
    }

    @Test
    fun aFailedPaneReceiptRemovesTheMessageShowsTheRefusalAndKeepsTheDraft() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> failedReceipt(message.id) }
            servePane(server)
            setPane(clientOn(server))
            composeRule.awaitExactlyOne(hasText(REPLY))
            val before = drawnWords()

            send(DRAFT)

            composeRule.awaitExactlyOne(hasText(DockLines.sendRefused))
            composeRule.awaitNone(hasText(SENDING))
            composeRule.awaitNone(hasText(DRAFT))
            assertEquals(DRAFT, editField().text.toString())
            assertDrawnNothingBeyond(before, setOf(DockLines.sendRefused))
        }
    }

    @Test
    fun aPaneSendWithNoAnswerRemovesTheMessageShowsTheUnknownLineAndKeepsTheDraft() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND_PATH)
            servePane(server)
            setPane(clientOn(server))
            composeRule.awaitExactlyOne(hasText(REPLY))
            val before = drawnWords()

            send(DRAFT)

            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            composeRule.awaitNone(hasText(SENDING))
            composeRule.awaitNone(hasText(DRAFT))
            assertEquals(DRAFT, editField().text.toString())
            assertEquals(1, server.requests.count { it.rawPath == INBOX_SEND_PATH })
            assertDrawnNothingBeyond(before, setOf(DockLines.sendUnknown))
        }
    }

    @Test
    fun aQueuedPaneReceiptShowsTheQueuedLineAndTakesTheDraft() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> queuedReceipt(message.id) }
            servePane(server)
            setPane(clientOn(server))
            composeRule.awaitExactlyOne(hasText(REPLY))
            val before = drawnWords()

            send(DRAFT)

            composeRule.awaitExactlyOne(hasTestTag(QUEUED_TAG))
            composeRule.onNodeWithTag(QUEUED_TAG).assertTextEquals(DockLines.queued)
            composeRule.awaitUntil("the draft is taken") { editField().text.isEmpty() }
            assertDrawnNothingBeyond(before, setOf(DRAFT, SENDING, DockLines.queued))
        }
    }

    @Test
    fun aRepeatAfterNoAnswerGoesAsTheFirstPaneId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            // The first send is read and dropped, with no answer; each later one is answered as sent.
            inbox.replySends { message -> if (inbox.sent.size == 1) Reply.Drop else sentReply(message) }
            servePane(server)
            setPane(clientOn(server))
            composeRule.awaitExactlyOne(hasText(REPLY))

            send(DRAFT)
            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            composeRule.awaitNone(hasText(SENDING))
            composeRule.onNodeWithText("Send").performClick()

            composeRule.awaitUntil("the repeat reached the server") { inbox.sent.size == 2 }
            composeRule.awaitUntil("the repeat landed") { editField().text.isEmpty() }
            val (dropped, repeated) = inbox.sent
            assertEquals(dropped.id, repeated.id)
            assertEquals(DRAFT, repeated.sendText.text)
        }
    }

    @Test
    fun aNotificationReplyKeptAfterNoAnswerIsSentAgainFromTheDockUnderItsFirstId() {
        FakeOrreryServer().use { server ->
            ServerSettings(context).saveServerUrl(server.baseUrl)
            shadowOf(RuntimeEnvironment.getApplication()).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
            val inbox = FakeInbox(server)
            inbox.replySends { message -> if (inbox.sent.size == 1) Reply.Drop else sentReply(message) }
            servePane(server)
            PushNotifier(context).show(paneNotice())

            // The notification's reply is read and dropped, so the receiver keeps it under the id it was sent as.
            deliverNotificationReply(NOTIFIED_TEXT)
            composeRule.awaitUntil("the reply is kept") {
                KeptReplies(context).kept(PANE_HOST, PANE_KIND, PANE_ID).isNotEmpty()
            }
            val first = inbox.sent.single()
            assertEquals(listOf(first.id), KeptReplies(context).kept(PANE_HOST, PANE_KIND, PANE_ID).map { it.id })

            setPane(clientOn(server))
            composeRule.awaitUntil("the kept reply is in the draft") { editField().text.toString() == NOTIFIED_TEXT }
            composeRule.onNodeWithText("Send").performClick()

            composeRule.awaitUntil("the dock's send reached the server") { inbox.sent.size == 2 }
            composeRule.awaitUntil("the dock's send landed") { editField().text.isEmpty() }
            val again = inbox.sent[1]
            assertEquals(first.id, again.id)
            assertEquals(NOTIFIED_TEXT, again.sendText.text)
            assertEquals(emptyList<String>(), KeptReplies(context).kept(PANE_HOST, PANE_KIND, PANE_ID).map { it.id })
        }
    }

    @Test
    fun aSessionMessageIsDrawnWithItsTextAsSendingBeforeItsSendIsAnswered() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val released = CountDownLatch(1)
            inbox.answerSends { message ->
                released.await()
                sentReceipt(message.id)
            }
            serveSession(server)
            try {
                setSession(clientOn(server))
                composeRule.awaitExactlyOne(hasTestTag("head"))
                val before = drawnWords()

                send(DRAFT)
                composeRule.awaitUntil("the send reached the server") { inbox.sent.isNotEmpty() }
                composeRule.mainClock.advanceTimeBy(CLOCK_STEP_MILLIS)

                composeRule.awaitExactlyOne(hasText(DRAFT))
                composeRule.awaitExactlyOne(hasText(SENDING))
                assertDrawnNothingBeyond(before, setOf(DRAFT, SENDING))
            } finally {
                released.countDown()
            }
        }
    }

    @Test
    fun aFailedSessionReceiptRemovesTheMessageShowsTheRefusalAndKeepsTheDraft() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> failedReceipt(message.id) }
            serveSession(server)
            setSession(clientOn(server))
            composeRule.awaitExactlyOne(hasTestTag("head"))
            val before = drawnWords()

            send(DRAFT)

            composeRule.awaitExactlyOne(hasText(DockLines.sendRefused))
            composeRule.awaitNone(hasText(SENDING))
            assertEquals(DRAFT, editField().text.toString())
            assertDrawnNothingBeyond(before, setOf(DockLines.sendRefused))
        }
    }

    @Test
    fun aSessionSendWithNoAnswerRemovesTheMessageShowsTheUnknownLineAndKeepsTheDraft() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.replySends { Reply.Drop }
            serveSession(server)
            setSession(clientOn(server))
            composeRule.awaitExactlyOne(hasTestTag("head"))
            val before = drawnWords()

            send(DRAFT)

            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            composeRule.awaitNone(hasText(SENDING))
            assertEquals(DRAFT, editField().text.toString())
            assertEquals(1, inbox.sent.size)
            assertDrawnNothingBeyond(before, setOf(DockLines.sendUnknown))
        }
    }

    @Test
    fun aQueuedSessionReceiptShowsTheQueuedLineAndTakesTheDraft() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> queuedReceipt(message.id) }
            serveSession(server)
            setSession(clientOn(server))
            composeRule.awaitExactlyOne(hasTestTag("head"))
            val before = drawnWords()

            send(DRAFT)

            composeRule.awaitExactlyOne(hasTestTag(QUEUED_TAG))
            composeRule.onNodeWithTag(QUEUED_TAG).assertTextEquals(DockLines.queued)
            composeRule.awaitUntil("the draft is taken") { editField().text.isEmpty() }
            assertDrawnNothingBeyond(before, setOf(DRAFT, SENDING, DockLines.queued))
        }
    }

    @Test
    fun aPaneSendMakesNoOldSendCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            servePane(server)
            setPane(clientOn(server))
            composeRule.awaitExactlyOne(hasText(REPLY))

            send(DRAFT)
            composeRule.awaitUntil("the send landed") { inbox.sent.size == 1 && editField().text.isEmpty() }

            assertEquals(1, server.requests.count { it.rawPath == INBOX_SEND_PATH })
            assertTrue(server.requests.none { it.rawPath == OLD_PANE_SEND_PATH })
        }
    }

    @Test
    fun aSessionSendMakesNoOldSendCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            serveSession(server)
            setSession(clientOn(server))
            composeRule.awaitExactlyOne(hasTestTag("head"))

            send(DRAFT)
            composeRule.awaitUntil("the send landed") { inbox.sent.size == 1 && editField().text.isEmpty() }

            assertEquals(ClientMessage.BodyCase.SAY, inbox.sent.single().bodyCase)
            assertTrue(server.requests.none { it.rawPath == OLD_SESSION_SEND_PATH })
        }
    }

    private val context: Context = ApplicationProvider.getApplicationContext<Context>()
    private val manager = context.getSystemService(NotificationManager::class.java)

    /** A device that counts its device_seq up from 1 and keeps no Take cursor. */
    private class PhoneDevice : ClientDevice {
        private var seq = 0L
        override val id = "example-device"
        override val name = "example phone"

        override fun nextDeviceSeq(): Long {
            seq += 1
            return seq
        }
    }

    private fun clientOn(server: FakeOrreryServer) = OrreryClient(server.baseUrl, device = PhoneDevice())

    private fun servePane(server: FakeOrreryServer) {
        // The stream is answered as orreryd answers a pane it does not stream, so the screen polls the conversation.
        server.route(PANE_STREAM_PATH) {
            Reply.Stream(emptyList(), StreamEnd.Error(Code.NOT_FOUND, "synthetic pane has no stream"))
        }
        server.respond(PANES_PATH, paneList())
        server.respond(SEEN_PATH, MarkSeenResponse.getDefaultInstance())
        server.respond(CONVERSATION_PATH, conversation(item("reply", REPLY)))
    }

    private fun paneList(): PanesListResponse = PanesListResponse.newBuilder()
        .addPanes(
            PaneProto.newBuilder()
                .setId(PANE_ID)
                .setHost(PANE_HOST)
                .setSession("example-session")
                .setWindow(1)
                .setPane(2)
                .setCwd("/home/user/project")
                .setCommand("claude")
                .setState("done")
                .setSummary("Example summary.")
                .setLabel("example-label")
                .setChanged(FIXTURE_CHANGED),
        )
        .build()

    private fun conversation(vararg items: ConversationItemProto): ConversationResponse =
        ConversationResponse.newBuilder().setOrigin(SYNTHETIC_ORIGIN).addAllItems(items.toList()).build()

    private fun item(kind: String, text: String): ConversationItemProto =
        ConversationItemProto.newBuilder().setKind(kind).setTime(0).setText(text).build()

    private fun setPane(client: OrreryClient) {
        composeRule.setContent {
            MaterialTheme { PaneScreen(PANE_ID, host = "", client = client) }
        }
    }

    /**
     * Scripts the watch stream: the first request gets the stream the session's state comes in, and each later one a
     * stream that stays open and quiet.
     */
    private fun serveSession(server: FakeOrreryServer) {
        val requests = AtomicInteger()
        val state = stateOf("done")
        server.route(SESSION_STREAM_PATH) {
            if (requests.getAndIncrement() == 0) {
                Reply.Stream(listOf(delta(seq = 1L, state = state)), StreamEnd.Open)
            } else {
                Reply.Stream(emptyList(), StreamEnd.Open)
            }
        }
    }

    private fun setSession(client: OrreryClient) {
        composeRule.setContent {
            MaterialTheme { SessionScreen(SESSION_ID, client) }
        }
    }

    private fun stateOf(state: String): ConversationState =
        ConversationState.newBuilder()
            .setOrigin(SYNTHETIC_ORIGIN)
            .setSession(
                HeadlessSession.newBuilder()
                    .setId(SESSION_ID)
                    .setDir("/home/user/project")
                    .setLabel("example-label")
                    .setState(state)
                    .setChanged(FIXTURE_CHANGED)
                    .setSeen(FIXTURE_SEEN),
            )
            .build()

    private fun delta(seq: Long, state: ConversationState? = null): SessionsWatchConversationResponse {
        val builder = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(seq)
        state?.let { builder.setState(it) }
        return builder.build()
    }

    private fun sentReceipt(id: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder().setId(id).setState(ReceiptStateProto.RECEIPT_STATE_SENT).build()

    private fun queuedReceipt(id: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder()
            .setId(id)
            .setState(ReceiptStateProto.RECEIPT_STATE_SENT)
            .setQueued(true)
            .build()

    private fun failedReceipt(id: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder()
            .setId(id)
            .setState(ReceiptStateProto.RECEIPT_STATE_FAILED)
            .setCode(Code.FAILED_PRECONDITION.codeName)
            .setReason(FAILED_REASON)
            .build()

    private fun sentReply(message: ClientMessage): Reply =
        Reply.Message(InboxSendResponse.newBuilder().setReceipt(sentReceipt(message.id)).build(), 0L)

    /** Puts [text] in the dock's field, as a keyboard does, and taps Send. */
    private fun send(text: String) {
        composeRule.runOnUiThread { editField().setText(text) }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Send").performClick()
    }

    /** The notice the pane posts, whose Reply action names the pane. */
    private fun paneNotice() = PushEvent(
        pane = PANE_ID,
        host = PANE_HOST,
        project = DIR,
        state = "waiting",
        summary = "Build finished",
        label = "build",
        question = "Run tests?",
        questionHash = "h",
    )

    /** Delivers a typed reply through the Reply action of the pane's notice, as the shade does. */
    private fun deliverNotificationReply(text: String) {
        val notice = notificationId(PANE_HOST, PANE_ID)
        val shown = checkNotNull(manager.activeNotifications.firstOrNull { it.id == notice }).notification
        val reply = shown.actions.orEmpty().single { it.remoteInputs.orEmpty().isNotEmpty() }
        val intent = shadowOf(reply.actionIntent).savedIntent
        val results = Bundle().apply { putCharSequence(REMOTE_INPUT_KEY, text) }
        RemoteInput.addResultsToIntent(arrayOf(RemoteInput.Builder(REMOTE_INPUT_KEY).build()), intent, results)
        context.sendBroadcast(
            intent.setPackage(context.packageName)
                .putExtra(EXTRA_NOTIFICATION_ID, notice)
                .putExtra(EXTRA_DIR, DIR),
        )
    }

    /** Every word the tree draws, in the nodes merged and unmerged alike. */
    private fun drawnWords(): Set<String> {
        val words = mutableSetOf<String>()
        fun visit(node: SemanticsNode) {
            node.config.getOrNull(SemanticsProperties.Text)?.forEach { words += it.text }
            node.children.forEach(::visit)
        }
        visit(composeRule.onRoot(useUnmergedTree = true).fetchSemanticsNode())
        return words
    }

    /** The tree draws no word beyond the ones it drew before, and the [allowed] words the step draws. */
    private fun assertDrawnNothingBeyond(before: Set<String>, allowed: Set<String>) {
        val beyond = drawnWords() - before - allowed
        assertTrue("the tree draws words the app does not draw today: $beyond", beyond.isEmpty())
    }

    private fun editField(): EditText =
        checkNotNull(findEditText(composeRule.activity.window.decorView)) { "the dock must host an EditText" }

    private fun findEditText(view: View): EditText? {
        if (view is EditText) return view
        if (view is ViewGroup) {
            for (index in 0 until view.childCount) {
                findEditText(view.getChildAt(index))?.let { return it }
            }
        }
        return null
    }
}
