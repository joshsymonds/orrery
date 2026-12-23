package io.github.joshsymonds.orrery

import android.os.Looper
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshots.ObserverHandle
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.MessageReceipt
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.api.SessionRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.ui.AskModel
import io.github.joshsymonds.orrery.ui.DockLines
import io.github.joshsymonds.orrery.ui.NoteTone
import io.github.joshsymonds.orrery.ui.NoteToneKey
import io.github.joshsymonds.orrery.ui.QuickKeys
import io.github.joshsymonds.orrery.ui.AskHost
import io.github.joshsymonds.orrery.ui.paneAsk
import io.github.joshsymonds.orrery.ui.sessionAsk
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val NOW = 1_800_000_000L
private const val CHANGED_AT = 1_000L
private const val TAKE_SEQ = 1L
private const val PANE_ID = "%3"
private const val PANE_HOST = "example-host"
private const val PANE_QUESTION_HASH = "abc123"
private const val SESSION_ID = "00000000000000000000000000000005"
private const val SESSION_REQUEST_ID = "req-1"
private const val BASH_QUESTION = """{"tool":"Bash","input":{"command":"echo synthetic"}}"""
private const val ASK_REFUSED = "Not answered: the question changed before your answer arrived. This is what it asks now."
private const val ASK_REFUSED_BOOM = "$ASK_REFUSED boom."
private const val ESC_SENT_NOTE = "Esc sent. The pane is now done."
private const val INBOX_TAKE_PATH = "/orrery.v1.Inbox/Take"
private val SENT_STATE = ReceiptStateProto.RECEIPT_STATE_SENT
private val DELIVERED_STATE = ReceiptStateProto.RECEIPT_STATE_DELIVERED
private val FAILED_STATE = ReceiptStateProto.RECEIPT_STATE_FAILED

/** The device the client names, so its keys and answers go as inbox messages. */
private val device = object : ClientDevice {
    private var seq = 0L
    override val id = "example-device"
    override val name = "example phone"
    override fun nextDeviceSeq(): Long = ++seq
}

private val haptic = object : HapticFeedback {
    override fun performHapticFeedback(hapticFeedbackType: HapticFeedbackType) = Unit
}

/**
 * Counts the read windows the quick keys open, each a ReadWindow written to the screen's state on the main thread, into
 * [counter] until the returned handle is disposed. Only plain mutable states are read: reading a derived state inside a
 * write observer can write again.
 */
private fun countReadWindows(counter: AtomicInteger): ObserverHandle {
    val main = Looper.getMainLooper()
    return Snapshot.registerGlobalWriteObserver { state ->
        val written = state as? MutableState<*>
        if (Looper.myLooper() == main && written?.value?.javaClass?.simpleName == "ReadWindow") {
            counter.incrementAndGet()
        }
    }
}

/** The receipt the server answers [message] with, in [state]; a failed one carries [code] and [reason]. */
private fun receiptOf(
    message: ClientMessage,
    state: ReceiptStateProto,
    code: String = "",
    reason: String = "",
    queued: Boolean = false,
): MessageReceiptProto = MessageReceiptProto.newBuilder()
    .setId(message.id)
    .setState(state)
    .setCode(code)
    .setReason(reason)
    .setQueued(queued)
    .build()

/** Pushes the receipt of message [id] into the Inbox.Take stream, as the server does once the message has its final state. */
private fun FakeInbox.pushFinal(id: String, state: ReceiptStateProto, code: String = "", reason: String = "") {
    pushReceipt(TAKE_SEQ, MessageReceiptProto.newBuilder().setId(id).setState(state).setCode(code).setReason(reason).build())
}

private fun FakeOrreryServer.takeOpened(): Boolean = requests.any { it.rawPath == INBOX_TAKE_PATH }

private fun pane(question: String, headless: Boolean = false): Pane = Pane(
    id = if (headless) SESSION_ID else PANE_ID,
    host = PANE_HOST,
    session = "example-session",
    window = 1,
    pane = 2,
    cwd = "/home/user/alpha",
    command = "claude",
    state = "waiting",
    summary = "",
    label = "label-alpha",
    changed = NOW - 60,
    seen = 0L,
    question = question,
    questionHash = PANE_QUESTION_HASH,
    headless = headless,
)

/**
 * A key and an answer, each sent through the fake server and read through the node tree. Each waits for its message's
 * final receipt as the call does: a sent receipt resolves nothing, a delivered one does what the call's success does, a
 * failed one shows the refusal with the receipt's reason. A key to a host that is away shows the queued line, then a later failed receipt shows its refusal. The
 * receipts come through the Inbox.Take stream the fake server holds open, and every wait is on a condition, never a
 * clock: the read window of Esc is observed as it opens, then the pane is changed.
 */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class ReceiptResolvesAnswerDroidTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun clientFor(server: FakeOrreryServer): OrreryClient = OrreryClient(server.baseUrl, device = device)

    private fun awaitTakeOpened(server: FakeOrreryServer) {
        composeRule.awaitUntil("the Take the receipt comes on is open") { server.takeOpened() }
    }

    private fun shownNotes(tone: NoteTone): List<String> =
        composeRule.onAllNodes(SemanticsMatcher.expectValue(NoteToneKey, tone)).fetchSemanticsNodes().map { node ->
            node.config[SemanticsProperties.Text].joinToString("") { it.text }
        }

    private fun awaitNote(tone: NoteTone, text: String) {
        composeRule.awaitUntil("the $tone note \"$text\"") { shownNotes(tone) == listOf(text) }
    }

    private fun assertNoNotes(context: String) {
        assertTrue("$context shows no note", shownNotes(NoteTone.Ok).isEmpty() && shownNotes(NoteTone.Error).isEmpty())
    }

    // Keys

    /** The pane's state and changed time, and whether the draft has text; a test moves them. */
    private class ShownPane {
        var state by mutableStateOf("working")
        var changed by mutableLongStateOf(CHANGED_AT)
    }

    private fun setQuickKeys(client: OrreryClient, shown: ShownPane) {
        composeRule.setContent {
            CompositionLocalProvider(LocalHapticFeedback provides haptic) {
                QuickKeys(
                    paneId = PANE_ID,
                    paneHost = PANE_HOST,
                    client = client,
                    state = shown.state,
                    changed = shown.changed,
                    draftPresent = false,
                )
            }
        }
    }

    /** Hands a receipt of [state] for message [id] to [client]'s receipts, as a live Take does, on the main thread. */
    private fun handOver(client: OrreryClient, id: String, state: ReceiptState, reason: String = "") {
        composeRule.runOnIdle {
            client.receipts.receivedFromTake(
                MessageReceipt(id, state, code = "", reason = reason, queued = false),
                takeOpen = true,
            )
        }
    }

    @Test
    fun anEscWaitsForItsDeliveredReceiptAndThenReadsThePane() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptOf(message, SENT_STATE) }
            val shown = ShownPane()
            setQuickKeys(clientFor(server), shown)
            val windowsOpened = AtomicInteger()
            val counting = countReadWindows(windowsOpened)
            try {
                composeRule.onNodeWithText("Esc").performClick()
                awaitTakeOpened(server)
                composeRule.waitForIdle()
                assertNoNotes("an Esc whose only receipt is sent")
                assertEquals("no read window opens before the delivery", 0, windowsOpened.get())

                inbox.pushFinal(inbox.sent.single().id, DELIVERED_STATE)
                composeRule.awaitUntil("the Esc's read window opens once it is delivered") { windowsOpened.get() >= 1 }
                composeRule.runOnIdle { shown.state = "done" }
                awaitNote(NoteTone.Ok, ESC_SENT_NOTE)
            } finally {
                counting.dispose()
            }
        }
    }

    @Test
    fun aKeyWithAFailedReceiptShowsItsRefusalWithItsReason() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptOf(message, SENT_STATE) }
            setQuickKeys(clientFor(server), ShownPane())

            composeRule.onNodeWithText("Enter").performScrollTo().performClick()
            awaitTakeOpened(server)
            composeRule.waitForIdle()
            assertNoNotes("an Enter whose only receipt is sent")

            inbox.pushFinal(inbox.sent.single().id, FAILED_STATE, Code.INTERNAL_ERROR.codeName, "boom")
            awaitNote(NoteTone.Error, "Enter was not sent: the server refused it. boom.")
            assertTrue("no ok note shows", shownNotes(NoteTone.Ok).isEmpty())
        }
    }

    @Test
    fun aQueuedKeyShowsItsQueuedLineThenALaterFailedReceiptShowsItsReason() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptOf(message, SENT_STATE, queued = true) }
            val client = clientFor(server)
            setQuickKeys(client, ShownPane())

            composeRule.onNodeWithText("Esc").performClick()
            awaitNote(NoteTone.Ok, DockLines.queued)

            handOver(client, inbox.sent.single().id, ReceiptState.FAILED, reason = "boom")
            awaitNote(NoteTone.Error, "Esc was not sent: the server refused it. boom.")
            assertTrue("the queued line goes", shownNotes(NoteTone.Ok).isEmpty())
        }
    }

    // Session and pane answers

    private fun setAskHost(client: OrreryClient, model: AskModel?, onRefresh: () -> Unit) {
        composeRule.setContent {
            MaterialTheme {
                AskHost(model = model, client = client, now = NOW, onRefresh = onRefresh)
            }
        }
    }

    private fun askNoteShown(): Boolean = composeRule.onAllNodes(hasTestTag("ask-note"), useUnmergedTree = true)
        .fetchSemanticsNodes().isNotEmpty()

    @Test
    fun aSessionAnswerWaitsForItsDeliveredReceiptAndThenRefreshes() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptOf(message, SENT_STATE) }
            val refreshes = AtomicInteger()
            val request = SessionRequest(id = SESSION_REQUEST_ID, kind = "question", question = "Pick a stack?", options = listOf("Alpha", "Beta"))
            setAskHost(clientFor(server), sessionAsk(pane(BASH_QUESTION, headless = true), request)) { refreshes.incrementAndGet() }

            composeRule.onNodeWithTag("ask-option:2").performClick()
            awaitTakeOpened(server)
            composeRule.onNodeWithTag("ask-sending").assertIsDisplayed()
            assertEquals("nothing is refreshed while the answer is sent", 0, refreshes.get())
            assertTrue("no refusal shows while the answer is sent", !askNoteShown())

            inbox.pushFinal(inbox.sent.single().id, DELIVERED_STATE)
            composeRule.awaitUntil("the delivered answer refreshes the screen") { refreshes.get() == 1 }
            composeRule.onNodeWithTag("ask-sending").assertIsDisplayed()
            assertTrue("no refusal shows once it is delivered", !askNoteShown())
        }
    }

    @Test
    fun aFailedSessionAnswerShowsItsRefusalWithItsReason() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptOf(message, SENT_STATE) }
            val refreshes = AtomicInteger()
            val request = SessionRequest(id = SESSION_REQUEST_ID, kind = "question", question = "Pick a stack?", options = listOf("Alpha", "Beta"))
            setAskHost(clientFor(server), sessionAsk(pane(BASH_QUESTION, headless = true), request)) { refreshes.incrementAndGet() }

            composeRule.onNodeWithTag("ask-option:1").performClick()
            awaitTakeOpened(server)
            assertTrue("no refusal shows while the answer is sent", !askNoteShown())

            inbox.pushFinal(inbox.sent.single().id, FAILED_STATE, Code.INTERNAL_ERROR.codeName, "boom")
            composeRule.awaitUntil("the refusal shows") { askNoteShown() }
            composeRule.onNodeWithTag("ask-note").assertTextEquals(ASK_REFUSED_BOOM)
            assertEquals("a refused answer does not refresh", 0, refreshes.get())
        }
    }

    @Test
    fun aPaneAnswerWaitsForItsDeliveredReceiptAndThenRefreshes() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptOf(message, SENT_STATE) }
            val refreshes = AtomicInteger()
            setAskHost(clientFor(server), paneAsk(pane(BASH_QUESTION)), onRefresh = { refreshes.incrementAndGet() })

            composeRule.onNodeWithTag("ask-option:2").performClick()
            awaitTakeOpened(server)
            composeRule.onNodeWithTag("ask-sending").assertIsDisplayed()
            assertEquals("nothing is refreshed while the answer is sent", 0, refreshes.get())
            assertTrue("no refusal shows while the answer is sent", !askNoteShown())

            inbox.pushFinal(inbox.sent.single().id, DELIVERED_STATE)
            composeRule.awaitUntil("the delivered answer refreshes the screen") { refreshes.get() == 1 }
            assertTrue("no refusal shows once it is delivered", !askNoteShown())
        }
    }

    @Test
    fun aFailedPaneAnswerShowsItsRefusalWithItsReason() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptOf(message, SENT_STATE) }
            val refreshes = AtomicInteger()
            setAskHost(clientFor(server), paneAsk(pane(BASH_QUESTION)), onRefresh = { refreshes.incrementAndGet() })

            composeRule.onNodeWithTag("ask-option:1").performClick()
            awaitTakeOpened(server)
            assertTrue("no refusal shows while the answer is sent", !askNoteShown())

            inbox.pushFinal(inbox.sent.single().id, FAILED_STATE, Code.INTERNAL_ERROR.codeName, "boom")
            composeRule.awaitUntil("the refusal shows") { askNoteShown() }
            composeRule.onNodeWithTag("ask-note").assertTextEquals(ASK_REFUSED_BOOM)
            assertEquals("a refused answer does not refresh", 0, refreshes.get())
        }
    }
}
