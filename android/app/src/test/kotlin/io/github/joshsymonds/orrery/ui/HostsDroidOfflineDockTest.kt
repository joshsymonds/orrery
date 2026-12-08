package io.github.joshsymonds.orrery.ui

import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PendingEvent
import io.github.joshsymonds.orrery.gen.orrery.v1.QueuedMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** The device the client names, so its keys go as an inbox message. */
private val device = object : ClientDevice {
    override val id = "example-device"
    override val name = "example phone"
    override fun nextDeviceSeq(): Long = 1L
}

/** The receipt the server answers a send with when the host queued it: the send is not yet delivered. */
private fun queuedReceipt(message: ClientMessage): MessageReceiptProto = MessageReceiptProto.newBuilder()
    .setId(message.id)
    .setState(ReceiptStateProto.RECEIPT_STATE_SENT)
    .setQueued(true)
    .build()

// A host that does not answer and was last heard 180 s before the screen's clock is offline. Its pane and its headless
// session keep their whole dock: the composer, the quick keys, the queue and Interrupt, and never say it does not
// answer. A composed send or a quick key the host queued says 'queued'. A headless send the server refuses as
// unavailable keeps its draft and says 'Not sent:' with the server's words. Checks read semantics only, and every
// screen runs on the fixed clock NOW.
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class HostsDroidOfflineDockTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HEARD_SECONDS_AGO = 180L
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val PANE_STREAM = "/orrery.v1.Panes/WatchConversation"
        const val PANE_CONVERSATION = "/orrery.v1.Panes/Conversation"
        const val PANE_SEEN = "/orrery.v1.Panes/MarkSeen"
        const val SESSION_STREAM = "/orrery.v1.Sessions/WatchConversation"
        const val PANE_ID = "%9"
        const val SESSION_ID = "0123456789abcdef0123456789abcdef"
        const val GOAL = "synthetic goal text"
        const val DRAFT = "synthetic draft"
        const val QUEUED = "queued"
        const val DOES_NOT_ANSWER = "does not answer"
        const val HOST_OFFLINE = "host-offline"

        // Invented hosts. The serving host answers, and the other is offline by silence.
        const val SERVING = "example-serving"
        const val OFFLINE_HOST = "example-offline"

        // The refusal the server answers an unavailable send with, and the note the composer shows for it.
        const val UNAVAILABLE_MESSAGE = "host b is unavailable: it was last heard at 2026-12-01T10:00:00Z"
        const val REFUSED_NOTE = "Not sent: host b is unavailable: it was last heard at 2026-12-01T10:00:00Z"
    }

    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    /** The device the pane's sends name. Each of these tests sends at most one message, so every send takes device_seq 1. */
    private val device = object : ClientDevice {
        override val id = "example-device"
        override val name = "example phone"

        override fun nextDeviceSeq(): Long = 1L
    }

    /** The labels of a pane's quick keys, which post keys to the pane. */
    private val quickKeyLabels = listOf("Esc", "Ctrl-C", "Enter", "←", "↑", "↓", "→")

    /** Asserts the dock offers its composer and each of [tags], once, and never says the host does not answer. */
    private fun assertDockOffers(vararg tags: String) {
        (listOf("composer") + tags).forEach { tag -> assertEquals("the $tag on the dock", 1, countTag(tag)) }
        assertEquals("no 'does not answer' on the dock", 0, countTextContaining(DOES_NOT_ANSWER))
    }

    private fun countTag(tag: String): Int =
        composeRule.onAllNodes(hasTestTag(tag), useUnmergedTree = true).fetchSemanticsNodes().size

    private fun countTextContaining(text: String): Int =
        composeRule.onAllNodes(hasText(text, substring = true), useUnmergedTree = true).fetchSemanticsNodes().size

    /**
     * The Host.Status the server answers: the serving host, and [OFFLINE_HOST], which does not answer and was last
     * heard.
     */
    private fun hostStatus(): HostStatusResponse =
        HostStatusResponse.newBuilder()
            .setHost(SERVING)
            .addHosts(
                HostEntryProto.newBuilder()
                    .setName(OFFLINE_HOST)
                    .setReachable(false)
                    .setHeard(NOW - HEARD_SECONDS_AGO),
            )
            .build()

    /**
     * One working pane on [OFFLINE_HOST], flagged unreachable as the server flags it, whose stream gives up so the
     * screen polls it.
     */
    private fun servePane(server: FakeOrreryServer) {
        server.route(PANE_STREAM) {
            Reply.Stream(emptyList(), StreamEnd.Error(Code.NOT_FOUND, "synthetic pane has no stream"))
        }
        server.respond(
            PANES_LIST,
            PanesListResponse.newBuilder()
                .addPanes(
                    PaneProto.newBuilder()
                        .setId(PANE_ID)
                        .setHost(OFFLINE_HOST)
                        .setSession("example-session")
                        .setWindow(1)
                        .setPane(2)
                        .setCwd("/home/user/lighthouse")
                        .setCommand("claude")
                        .setState("working")
                        .setLabel("Lamp dimmer")
                        .setChanged(NOW - 120)
                        .setSeen(NOW - 60)
                        .setUnreachable(true),
                )
                .build(),
        )
        server.respond(
            PANE_CONVERSATION,
            ConversationResponse.newBuilder()
                .setOrigin("synthetic origin")
                .setGoal(GOAL)
                .addItems(ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply").build())
                .build(),
        )
        server.respond(PANE_SEEN, MarkSeenResponse.getDefaultInstance())
        server.respond(HOST_STATUS, hostStatus())
    }

    private fun setPane(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl, device = device)
        composeRule.setContent {
            MaterialTheme {
                PaneScreen(PANE_ID, host = OFFLINE_HOST, client = client, clock = { NOW })
            }
        }
    }

    /**
     * One working headless session on [OFFLINE_HOST], whose first delta holds its state, a queued message and an event
     * that waits until the owner speaks, and whose stream stays open.
     */
    private fun serveSession(server: FakeOrreryServer) {
        val state = ConversationState.newBuilder()
            .setOrigin("synthetic origin")
            .setGoal(GOAL)
            .setSession(
                HeadlessSession.newBuilder()
                    .setId(SESSION_ID)
                    .setDir("/home/user/lighthouse")
                    .setLabel("Lamp dimmer")
                    .setState("working")
                    .setChanged(NOW - 120)
                    .setSeen(NOW - 60)
                    .setHost(OFFLINE_HOST),
            )
            .addPending(PendingEvent.newBuilder().setId("synthetic-event").setKind("question").setWaits("speak"))
            .build()
        val delta = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(1L)
            .addItems(ConversationItemProto.newBuilder().setKind("reply").setText("synthetic reply").build())
            .setState(state)
            .addQueued(
                QueuedMessage.newBuilder()
                    .setPromptId("synthetic-prompt")
                    .setText("synthetic queued message")
                    .setState("queued")
                    .setWaits("turn"),
            )
            .build()
        val requests = AtomicInteger()
        server.route(SESSION_STREAM) {
            if (requests.getAndIncrement() == 0) {
                Reply.Stream(listOf(delta), StreamEnd.Open)
            } else {
                Reply.Stream(emptyList(), StreamEnd.Open)
            }
        }
        server.respond(HOST_STATUS, hostStatus())
    }

    private fun setSession(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl, device = device)
        composeRule.setContent {
            MaterialTheme {
                SessionScreen(SESSION_ID, client, clock = { NOW })
            }
        }
    }

    /** Puts [text] in the dock's field, as a keyboard does, and waits for the screen to settle. */
    private fun setDraft(text: String) {
        composeRule.runOnUiThread { editField().setText(text) }
        composeRule.waitForIdle()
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

    @Test
    fun aPaneOnAHostHeardThreeMinutesAgoOffersItsComposerQuickKeysAndInterrupt() {
        FakeOrreryServer().use { server ->
            servePane(server)
            setPane(server)

            composeRule.awaitExactlyOne(hasTestTag(HOST_OFFLINE))
            composeRule.awaitExactlyOne(hasTestTag("dock-interrupt"))
            assertDockOffers("dock-interrupt")
            composeRule.awaitExactlyOne(hasText("Esc"))
            quickKeyLabels.forEach { label -> assertEquals("the $label quick key on the dock", 1, countText(label)) }
        }
    }

    @Test
    fun aHeadlessSessionOnAHostHeardThreeMinutesAgoOffersItsQueueAndInterrupt() {
        FakeOrreryServer().use { server ->
            serveSession(server)
            setSession(server)

            composeRule.awaitExactlyOne(hasTestTag(HOST_OFFLINE))
            composeRule.awaitExactlyOne(hasTestTag("dock-tray"))
            assertDockOffers("dock-tray", "dock-interrupt")
        }
    }

    @Test
    fun aComposedSendTheHostQueuedShowsQueuedAndLandsTheDraft() {
        FakeOrreryServer().use { server ->
            servePane(server)
            val inbox = FakeInbox(server)
            inbox.answerSends { message ->
                MessageReceiptProto.newBuilder()
                    .setId(message.id)
                    .setState(ReceiptStateProto.RECEIPT_STATE_SENT)
                    .setQueued(true)
                    .build()
            }
            setPane(server)

            composeRule.awaitExactlyOne(hasTestTag("composer"))
            setDraft(DRAFT)
            composeRule.onNodeWithText("Send").performClick()

            composeRule.awaitExactlyOne(hasTestTag("send-queued"))
            composeRule.onNodeWithTag("send-queued").assertTextEquals(QUEUED)
            composeRule.awaitUntil { editField().text.isEmpty() }
            assertEquals(DRAFT, inbox.sent.single().sendText.text)
        }
    }

    @Test
    fun aQuickKeyTheHostQueuedShowsQueued() {
        FakeOrreryServer().use { server ->
            servePane(server)
            FakeInbox(server).answerSends(::queuedReceipt)
            setPane(server)

            composeRule.awaitExactlyOne(hasText("Esc"))
            composeRule.onNodeWithText("Esc").performClick()

            composeRule.awaitExactlyOne(hasText(QUEUED))
        }
    }

    @Test
    fun aHeadlessSendRefusedUnavailableShowsItsRefusalAndKeepsTheDraft() {
        FakeOrreryServer().use { server ->
            serveSession(server)
            FakeInbox(server).replySends { Reply.Failure(Code.UNAVAILABLE, UNAVAILABLE_MESSAGE, 0L) }
            setSession(server)

            composeRule.awaitExactlyOne(hasTestTag("composer"))
            setDraft(DRAFT)
            composeRule.onNodeWithText("Send").performClick()

            composeRule.awaitExactlyOne(hasText(REFUSED_NOTE))
            assertEquals(0, countText(DockLines.sendRefused))
            assertEquals(DRAFT, editField().text.toString())
        }
    }

    private fun countText(text: String): Int =
        composeRule.onAllNodes(hasText(text), useUnmergedTree = true).fetchSemanticsNodes().size
}
