package io.github.joshsymonds.orrery.ui

import android.content.Context
import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToIndex
import com.connectrpc.Code
import com.google.protobuf.MessageLite
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.DeviceIdentity
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.MessageReceipt
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitNone
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val SESSION_ID = "0123456789abcdef0123456789abcdef"
private const val WATCH_PATH = "/orrery.v1.Sessions/WatchConversation"
private const val FIXTURE_CHANGED = 4102444800L
private const val FIXTURE_SEEN = 4102444900L
private const val SYNTHETIC_ORIGIN = "synthetic origin"
private const val SYNTHETIC_DRAFT = "synthetic draft"
private const val NOT_NOW = "synthetic: not now"

/**
 * A message the composer sends to a session goes through Inbox.Send as a Say whose id is the prompt id, and a repeat
 * after no answer carries that first id. A later failed receipt takes the sending entry back out and puts the draft back.
 */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class SessionSendAtOnceTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    @Test
    fun restartKeepsTheExactSayUntilExplicitRetryAndAllowsAnIntentionalRepeat() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val context = composeRule.activity
            val snapshot = AtomicReference<WorkspaceBook>()
            inbox.replySends { message ->
                // A process can disappear before even the failure handler runs.
                val book = WorkspaceBook(context, server.baseUrl)
                book.draft(Destination(message.say.id))
                snapshot.set(book)
                Reply.Drop
            }
            val restart = openWorkspace(server, snapshot = snapshot)
            val text = "  first line\nsecond line  "
            setDraft(text)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))

            restart()
            assertEquals(text, editField().text.toString())
            assertEquals(1, inbox.sent.size)
            inbox.answerSends { receipt(it, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("the retry landed") { editField().text.isEmpty() }
            val (first, retry) = inbox.sent
            assertEquals(SESSION_ID, first.say.id)
            assertEquals(text, first.say.text)
            assertEquals(first, retry)

            restart()
            assertEquals("", editField().text.toString())
            setDraft(text)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("the repeat landed") { editField().text.isEmpty() }
            assertNotEquals(first.id, inbox.sent.last().id)
            assertEquals(first.deviceSeq + 1, inbox.sent.last().deviceSeq)
        }
    }

    @Test
    fun retryShowsTheWholeMessageAndOnlyItsOwnReceiptCanSettleIt() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends {
                when (inbox.sent.size) {
                    1 -> receipt(it, ReceiptStateProto.RECEIPT_STATE_DELIVERED).toBuilder().setId("another").build()
                    2 -> receipt(it, ReceiptStateProto.RECEIPT_STATE_FAILED)
                    else -> receipt(it, ReceiptStateProto.RECEIPT_STATE_SENT)
                }
            }
            val restart = openWorkspace(server)
            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            restart()
            val original = inbox.sent.single()
            assertEquals(SYNTHETIC_DRAFT, original.say.text)
            assertEquals(original.say.text, editField().text.toString())
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendRefused))
            assertEquals(original, inbox.sent.last())
            restart()
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("the new send landed") { editField().text.isEmpty() }
            assertNotEquals(original.id, inbox.sent.last().id)
        }
    }

    @Test
    fun clearingAnUnconfirmedDraftAndRetypingItStartsANewSend() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.replySends { if (inbox.sent.size == 1) Reply.Drop else sentReply(it) }
            openWorkspace(server)
            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            setDraft("")
            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("the new send landed") { editField().text.isEmpty() }
            val (first, fresh) = inbox.sent
            assertNotEquals(first.id, fresh.id)
            assertNotEquals(first.deviceSeq, fresh.deviceSeq)
        }
    }

    @Test
    fun lateSuccessClearsTheOriginalShipperDraftInTheSameWorkspace() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val context = composeRule.activity
            val client = OrreryClient(server.baseUrl, device = DeviceIdentity(context))
            val book = WorkspaceBook(context, client.controllerKey)
            val a = Destination(SESSION_ID)
            val b = Destination("fedcba9876543210fedcba9876543210")
            val selected = mutableStateOf(a)
            val release = CountDownLatch(1)
            inbox.answerSends {
                check(release.await(10, TimeUnit.SECONDS))
                receipt(it, ReceiptStateProto.RECEIPT_STATE_DELIVERED)
            }
            composeRule.setContent {
                val target = selected.value
                key(target) {
                    val draft = book.draft(target)
                    val sender = remember { SessionSender(client, target.id, draft) }
                    MaterialTheme {
                        DockBox(draft, client, target.id, "", send = { sender.send(it) })
                    }
                }
            }
            setDraft(SYNTHETIC_DRAFT)
            try {
                composeRule.onNodeWithText("Send").performClick()
                composeRule.awaitUntil("A reached the inbox") { inbox.sent.size == 1 }
                composeRule.runOnIdle { selected.value = b }
                composeRule.waitForIdle()
                setDraft("B stays here")
            } finally {
                release.countDown()
            }
            composeRule.awaitUntil("A settled") { book.draft(a).pendingSay == null }
            assertEquals("B stays here", editField().text.toString())
            composeRule.runOnIdle { selected.value = a }
            composeRule.waitForIdle()
            assertEquals("", editField().text.toString())
            assertEquals("", WorkspaceBook(context, client.controllerKey).draft(a).text)
            assertEquals(a.id, inbox.sent.single().say.id)
        }
    }

    @Test
    fun droppedShipperReplyThenSameWordsElsewhereAndRetryAfterRestart() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val context = composeRule.activity
            val a = Destination(SESSION_ID)
            val b = Destination("fedcba9876543210fedcba9876543210")
            val first = WorkspaceBook(context, server.baseUrl)
            fun sender(book: WorkspaceBook, target: Destination, observed: String): SessionSender {
                val client = OrreryClient(server.baseUrl, device = DeviceIdentity(context))
                return SessionSender(client, target.id, book.draft(target), observed)
            }
            val text = "lift that one"
            inbox.replySends { if (inbox.sent.size == 1) Reply.Drop else sentReply(it) }
            org.junit.Assert.assertThrows(io.github.joshsymonds.orrery.api.NoAnswerException::class.java) {
                sender(first, a, "answer-a").send(text)
            }
            assertEquals("", first.draft(b).text)
            sender(first, b, "answer-b").send(text)
            val restored = WorkspaceBook(context, server.baseUrl)
            assertEquals(text, restored.draft(a).text)
            assertEquals("", restored.draft(b).text)
            sender(restored, a, "newer-answer-a").send(text)
            val messages = inbox.sent
            assertEquals(listOf(a.id, b.id, a.id), messages.map { it.say.id })
            assertEquals(listOf("answer-a", "answer-b", "answer-a"), messages.map { it.say.observedPromptId })
            assertNotEquals(messages[0].id, messages[1].id)
            messages.forEach { assertEquals(it.id, it.say.promptId) }
            assertEquals(messages[0], messages[2])
        }
    }

    @Test
    fun anUnconfirmedDraftBelongsToOneControllerDeviceAndSession() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.replySends { Reply.Drop }
            val restart = openWorkspace(server)
            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            val context = composeRule.activity
            assertEquals("", WorkspaceBook(context, "elsewhere").draft(Destination(SESSION_ID)).text)
            assertEquals("", WorkspaceBook(context, server.baseUrl).draft(Destination("another")).text)
            context.getSharedPreferences("orrery-device", Context.MODE_PRIVATE).edit().clear().commit()
            restart()
            assertEquals("", editField().text.toString())
            assertEquals(1, inbox.sent.size)
        }
    }

    // Recreate every holder of the send, sharing only the phone's persistent stores.
    private fun openWorkspace(
        server: FakeOrreryServer,
        snapshot: AtomicReference<WorkspaceBook> = AtomicReference(),
    ): () -> Unit {
        val context = composeRule.activity
        val state = streamOf(delta(seq = 1L, state = stateOf("done")))
        server.route(WATCH_PATH) { state }
        val generation = mutableStateOf(0)
        composeRule.setContent {
            key(generation.value) {
                val client = remember { OrreryClient(server.baseUrl, device = DeviceIdentity(context)) }
                val book = remember { snapshot.getAndSet(null) ?: WorkspaceBook(context, client.controllerKey) }
                val tab = OpenTab(Destination(SESSION_ID), 0)
                CompositionLocalProvider(LocalWorkspace provides book, LocalOpenTab provides tab) {
                    MaterialTheme { SessionScreen(SESSION_ID, client) }
                }
            }
        }
        composeRule.awaitExactlyOne(hasTestTag("head"))
        return {
            composeRule.runOnIdle { generation.value++ }
            composeRule.waitForIdle()
            composeRule.awaitExactlyOne(hasTestTag("head"))
        }
    }

    private fun shipper(status: String): ConversationState {
        val base = stateOf("idle")
        return base.toBuilder().setSession(base.session.toBuilder().setServiceRole("shipper").setRoleStatus(status)).build()
    }

    private fun prompt(id: String) = ConversationItem.newBuilder().setKind("prompt").setPromptId(id).setText("Why $id?")
    private fun reply(id: String) = ConversationItem.newBuilder().setKind("reply").setText("Held for $id")

    @Test
    fun backscrollCannotReferToAnOffscreenShipperAnswer() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.replySends { if (inbox.sent.size == 1) Reply.Drop else sentReply(it) }
            val watch = server.live(WATCH_PATH)
            setScreen(clientOn(server))
            val first = delta(1, shipper("One hold")).toBuilder().addItems(prompt("A")).addItems(reply("A"))
            repeat(24) { first.addItems(prompt("older-$it")).addItems(reply("older-$it")) }
            watch.push(first.build())
            composeRule.awaitExactlyOne(hasText("Held for older-23", substring = true))
            composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
            composeRule.awaitExactlyOne(hasText("↓ Jump to latest"))
            watch.push(delta(2, shipper("Two holds")).toBuilder().addItems(prompt("B")).addItems(reply("B")).build())
            composeRule.awaitExactlyOne(hasText("Two holds"))
            composeRule.onNodeWithText("Held for A", substring = true).assertIsDisplayed()
            composeRule.awaitNone(hasText("Held for B", substring = true))
            setDraft("lift that one")
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            assertEquals("", inbox.sent.single().say.observedPromptId)

            composeRule.onNodeWithText("↓ Jump to latest").performClick()
            composeRule.awaitExactlyOne(hasText("Held for B", substring = true))
            composeRule.onNodeWithText("Held for B", substring = true).assertIsDisplayed()
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("retry settled") { editField().text.isEmpty() }
            assertEquals(2, inbox.sent.size)
            assertEquals(inbox.sent.first(), inbox.sent.last())

            setDraft("lift that one")
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("fresh send settled") { editField().text.isEmpty() }
            assertEquals(3, inbox.sent.size)
            assertEquals("B", inbox.sent.last().say.observedPromptId)
        }
    }

    @Test
    fun joinedReplyStillNamesAWhileBIsPending() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.replySends { sentReply(it) }
            val watch = server.live(WATCH_PATH)
            setScreen(clientOn(server))
            watch.push(delta(1, shipper("One hold")).toBuilder()
                .addItems(prompt("A")).addItems(prompt("B")).addItems(reply("A").setPromptId("A")).build())
            composeRule.awaitExactlyOne(hasText("Held for A", substring = true))
            setDraft("lift that one")
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("send settled") { editField().text.isEmpty() }
            assertEquals("A", inbox.sent.single().say.observedPromptId)
        }
    }

    @Test
    fun aNewReplyCannotRetargetAnAlreadyStartedDraft() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.replySends { sentReply(it) }
            val watch = server.live(WATCH_PATH)
            setScreen(clientOn(server))
            watch.push(delta(1, shipper("One hold")).toBuilder().addItems(prompt("A")).addItems(reply("A")).build())
            composeRule.awaitExactlyOne(hasText("Held for A", substring = true))
            setDraft("lift")
            watch.push(delta(2, shipper("Two holds")).toBuilder().addItems(prompt("B")).addItems(reply("B")).build())
            composeRule.awaitExactlyOne(hasText("Held for B", substring = true))
            setDraft("lift that one")
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("send settled") { editField().text.isEmpty() }
            assertEquals("A", inbox.sent.single().say.observedPromptId)
        }
    }

    @Test
    fun aRepeatAfterADroppedSendCarriesTheFirstId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            // The first send is read and dropped, with no answer; each later one is answered as sent.
            inbox.replySends { message -> if (inbox.sent.size == 1) Reply.Drop else sentReply(message) }
            val watch = server.live(WATCH_PATH)
            setScreen(clientOn(server))
            watch.push(delta(1, shipper("One hold")).toBuilder().addItems(prompt("before")).addItems(reply("before"))
                .addItems(prompt("later")).build())
            composeRule.awaitExactlyOne(hasText("Shipper"))

            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitExactlyOne(hasText(DockLines.sendUnknown))
            composeRule.awaitNone(hasText("SENDING"))
            assertEquals(SYNTHETIC_DRAFT, editField().text.toString())
            watch.push(delta(2).toBuilder().addItems(reply("later")).build())
            composeRule.awaitExactlyOne(hasText("Held for later", substring = true))

            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("the repeat reached the server") { inbox.sent.size == 2 }

            val (dropped, repeated) = inbox.sent
            assertEquals("before", dropped.say.observedPromptId)
            assertEquals(dropped, repeated)
            assertEquals(dropped.id, repeated.id)
            assertEquals(dropped.id, repeated.say.promptId)
            assertEquals(dropped.deviceSeq, repeated.deviceSeq)
            assertEquals(ClientMessage.BodyCase.SAY, repeated.bodyCase)
            assertEquals(SYNTHETIC_DRAFT, repeated.say.text)
        }
    }

    @Test
    fun aLaterFailedReceiptRemovesTheSendingEntryAndPutsTheDraftBack() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            serveStreams(server, streamOf(delta(seq = 1L, state = stateOf("done"))))
            val client = clientOn(server)
            setScreen(client)
            composeRule.awaitExactlyOne(hasTestTag("head"))

            setDraft(SYNTHETIC_DRAFT)
            composeRule.onNodeWithText("Send").performClick()
            // The send landed, so the draft is cleared, and the message waits for the prompt to come back in the conversation.
            composeRule.awaitUntil("the send landed") { editField().text.isEmpty() }
            composeRule.awaitExactlyOne(hasText("SENDING"))

            val promptId = inbox.sent.single().id
            client.receipts.receivedFromTake(
                MessageReceipt(promptId, ReceiptState.FAILED, Code.FAILED_PRECONDITION.codeName, NOT_NOW, queued = false),
                takeOpen = false,
            )

            composeRule.awaitExactlyOne(hasText(DockLines.sendRefused))
            composeRule.awaitNone(hasText("SENDING"))
            assertEquals(SYNTHETIC_DRAFT, editField().text.toString())
        }
    }

    private fun setScreen(client: OrreryClient) {
        composeRule.setContent {
            MaterialTheme { SessionScreen(SESSION_ID, client) }
        }
    }

    private fun clientOn(server: FakeOrreryServer) = OrreryClient(server.baseUrl, device = CountingDevice())

    /**
     * Scripts the watch stream: the first request gets streams[0], the second streams[1], and so on. A request past the
     * script gets a stream that stays open and quiet.
     */
    private fun serveStreams(server: FakeOrreryServer, vararg streams: Reply) {
        val requests = AtomicInteger()
        server.route(WATCH_PATH) { _ ->
            val index = requests.getAndIncrement()
            if (index < streams.size) streams[index] else Reply.Stream(emptyList(), StreamEnd.Open)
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

    private fun streamOf(vararg messages: MessageLite, end: StreamEnd = StreamEnd.Open): Reply.Stream =
        Reply.Stream(messages.toList(), end)

    private fun receipt(message: ClientMessage, state: ReceiptStateProto): MessageReceiptProto =
        MessageReceiptProto.newBuilder().setId(message.id).setState(state).build()

    private fun sentReply(message: ClientMessage): Reply {
        val answer = InboxSendResponse.newBuilder().setReceipt(receipt(message, ReceiptStateProto.RECEIPT_STATE_SENT))
        return Reply.Message(answer.build(), 0L)
    }

    private fun setDraft(text: String) {
        composeRule.runOnUiThread { editField().setText(text) }
        composeRule.waitForIdle()
    }

    private fun editField(): EditText =
        checkNotNull(findEditText(composeRule.activity.window.decorView)) {
            "SessionScreen must host the draft's EditText"
        }

    private fun findEditText(view: View): EditText? {
        if (view is EditText) {
            return view
        }
        if (view is ViewGroup) {
            for (index in 0 until view.childCount) {
                findEditText(view.getChildAt(index))?.let { return it }
            }
        }
        return null
    }

    /** A device that counts its device_seq up from 1, as a phone does. */
    private class CountingDevice : ClientDevice {
        private var seq = 0L
        override val id = "example-device"
        override val name = "example phone"

        override fun nextDeviceSeq(): Long {
            seq += 1
            return seq
        }
    }
}
