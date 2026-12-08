package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.hapticfeedback.HapticFeedback
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.MessageReceipt
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val PANE_ID = "%3"
private const val PANE_HOST = "example-host"
private const val PANE_NAME = "synthetic pane"
private const val NOW = 1_700_000_000L
private const val CHANGED = 1_000L
private const val BASH_QUESTION = """{"tool":"Bash","input":{"command":"echo synthetic"}}"""
private const val ESC_REFUSED = "Esc was not sent: the server refused it. boom."
private const val INTERRUPT_FAILED = "could not interrupt"
private const val ASK_REFUSED =
    "Not answered: the question changed before your answer arrived. This is what it asks now."
private const val ASK_REFUSED_BOOM = "$ASK_REFUSED boom."
private const val INTERRUPT_TAG = "dock-interrupt"
private const val ASK_NOTE_TAG = "ask-note"
private const val ASK_SENDING_TAG = "ask-sending"

/** The device the client names, so its keys and answers go as inbox messages. */
private val device = object : ClientDevice {
    override val id = "example-device"
    override val name = "example phone"
    override fun nextDeviceSeq(): Long = 1L
}

/**
 * The keys, the interrupt and the Ask answer that the host queued: each shows 'queued' after its send's queued receipt.
 * A later failed receipt for that message then shows the refusal each place shows for a refused send, and a later
 * delivered receipt changes nothing. Checked through FakeInbox's sends and the node tree.
 */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class KeysQueuedThenFailedTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val haptic = object : HapticFeedback {
        override fun performHapticFeedback(hapticFeedbackType: HapticFeedbackType) = Unit
    }

    @Test
    fun aQueuedKeyThenAFailedReceiptShowsItsRefusalAndClearsTheQueuedLine() {
        FakeOrreryServer().use { server ->
            val inbox = queuedSends(server)
            val client = clientFor(server)
            setQuickKeys(client)

            composeRule.onNodeWithText("Esc").performClick()
            awaitNote(NoteTone.Ok, DockLines.queued)

            handOver(client, inbox.sent.single().id, ReceiptState.FAILED, reason = "boom")

            awaitNote(NoteTone.Error, ESC_REFUSED)
            assertTrue("the queued line goes", shownNotes(NoteTone.Ok).isEmpty())
        }
    }

    @Test
    fun aQueuedKeyThenADeliveredReceiptKeepsTheQueuedLine() {
        FakeOrreryServer().use { server ->
            val inbox = queuedSends(server)
            val client = clientFor(server)
            setQuickKeys(client)

            composeRule.onNodeWithText("Esc").performClick()
            awaitNote(NoteTone.Ok, DockLines.queued)

            handOver(client, inbox.sent.single().id, ReceiptState.DELIVERED)

            composeRule.waitForIdle()
            assertEquals(listOf(DockLines.queued), shownNotes(NoteTone.Ok))
            assertTrue("no refusal shows", shownNotes(NoteTone.Error).isEmpty())
        }
    }

    @Test
    fun aQueuedInterruptThenAFailedReceiptShowsCouldNotInterruptAndClearsTheQueuedNote() {
        FakeOrreryServer().use { server ->
            val inbox = queuedSends(server)
            val client = clientFor(server)
            setDock(client)

            composeRule.onNodeWithTag(INTERRUPT_TAG).performClick()
            composeRule.awaitUntil("the queued note shows") { shown(DockLines.queued) }
            assertEquals(listOf("Escape"), inbox.sent.single().sendKeys.keysList.toList())

            handOver(client, inbox.sent.single().id, ReceiptState.FAILED)

            composeRule.awaitUntil("the interrupt failure shows") { shown(INTERRUPT_FAILED) }
            assertFalse("the queued note goes", shown(DockLines.queued))
        }
    }

    @Test
    fun aQueuedInterruptThenADeliveredReceiptKeepsTheQueuedNote() {
        FakeOrreryServer().use { server ->
            val inbox = queuedSends(server)
            val client = clientFor(server)
            setDock(client)

            composeRule.onNodeWithTag(INTERRUPT_TAG).performClick()
            composeRule.awaitUntil("the queued note shows") { shown(DockLines.queued) }

            handOver(client, inbox.sent.single().id, ReceiptState.DELIVERED)

            composeRule.waitForIdle()
            assertTrue("the queued note stays", shown(DockLines.queued))
            assertFalse("no refusal shows", shown(INTERRUPT_FAILED))
        }
    }

    @Test
    fun aQueuedPaneAnswerThenAFailedReceiptShowsItsRefusal() {
        FakeOrreryServer().use { server ->
            val inbox = queuedSends(server)
            val client = clientFor(server)
            var refreshes = 0
            setAsk(client, paneAsk(askPane())) { refreshes++ }

            composeRule.onNodeWithTag("ask-option:2").performClick()
            composeRule.awaitUntil("the answer is taken") { refreshes == 1 }
            composeRule.onNodeWithTag(ASK_SENDING_TAG).assertIsDisplayed()

            handOver(client, inbox.sent.single().id, ReceiptState.FAILED, reason = "boom")

            composeRule.awaitUntil("the refusal shows") { shownByTag(ASK_NOTE_TAG) }
            composeRule.onNodeWithTag(ASK_NOTE_TAG).assertTextEquals(ASK_REFUSED_BOOM)
            assertEquals(1, refreshes)
        }
    }

    @Test
    fun aQueuedPaneAnswerThenADeliveredReceiptKeepsItSending() {
        FakeOrreryServer().use { server ->
            val inbox = queuedSends(server)
            val client = clientFor(server)
            var refreshes = 0
            setAsk(client, paneAsk(askPane())) { refreshes++ }

            composeRule.onNodeWithTag("ask-option:2").performClick()
            composeRule.awaitUntil("the answer is taken") { refreshes == 1 }

            handOver(client, inbox.sent.single().id, ReceiptState.DELIVERED)

            composeRule.waitForIdle()
            composeRule.onNodeWithTag(ASK_SENDING_TAG).assertIsDisplayed()
            assertFalse("no refusal shows", shownByTag(ASK_NOTE_TAG))
        }
    }

    /** Answers each Inbox.Send as sent and queued, so each send answers a queued message id. */
    private fun queuedSends(server: FakeOrreryServer): FakeInbox {
        val inbox = FakeInbox(server)
        inbox.answerSends { message ->
            MessageReceiptProto.newBuilder()
                .setId(message.id)
                .setState(ReceiptStateProto.RECEIPT_STATE_SENT)
                .setQueued(true)
                .build()
        }
        return inbox
    }

    private fun clientFor(server: FakeOrreryServer): OrreryClient = OrreryClient(server.baseUrl, device = device)

    /** Hands a receipt of [state] for message [id], with [reason] when it failed, to [client]'s receipts, as a live Take does. */
    private fun handOver(client: OrreryClient, id: String, state: ReceiptState, reason: String = "") {
        composeRule.runOnIdle {
            client.receipts.receivedFromTake(
                MessageReceipt(id, state, code = "", reason = reason, queued = false),
                takeOpen = true,
            )
        }
    }

    private fun setQuickKeys(client: OrreryClient) {
        composeRule.setContent {
            CompositionLocalProvider(LocalHapticFeedback provides haptic) {
                QuickKeys(
                    paneId = PANE_ID,
                    paneHost = PANE_HOST,
                    client = client,
                    state = "working",
                    changed = CHANGED,
                    draftPresent = false,
                )
            }
        }
    }

    private fun setDock(client: OrreryClient) {
        composeRule.setContent {
            MaterialTheme {
                Dock(
                    facts = DockFacts(kind = DockKind.PANE, name = PANE_NAME, state = "working"),
                    nowSeconds = NOW,
                    client = client,
                    draft = DockDraft(),
                    send = { SentMessage(id = "", queued = false) },
                    paneId = PANE_ID,
                    paneHost = PANE_HOST,
                )
            }
        }
        composeRule.waitForIdle()
    }

    private fun setAsk(client: OrreryClient, model: AskModel?, onRefresh: () -> Unit) {
        composeRule.setContent {
            MaterialTheme {
                AskHost(model = model, client = client, now = NOW, onRefresh = onRefresh)
            }
        }
    }

    private fun askPane(): Pane = Pane(
        id = PANE_ID,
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
        question = BASH_QUESTION,
        questionHash = "abc123",
    )

    /** The text of each shown note of [tone], in order. Each note is an InlineNote, so its tone is on its text node. */
    private fun shownNotes(tone: NoteTone): List<String> =
        composeRule.onAllNodes(SemanticsMatcher.expectValue(NoteToneKey, tone)).fetchSemanticsNodes().map { node ->
            node.config[SemanticsProperties.Text].joinToString("") { it.text }
        }

    /** Waits until exactly one note of [tone] shows, reading [text]. */
    private fun awaitNote(tone: NoteTone, text: String) {
        composeRule.awaitUntil("the $tone note \"$text\"") { shownNotes(tone) == listOf(text) }
    }

    private fun shown(text: String): Boolean = composeRule.onAllNodesWithText(text).fetchSemanticsNodes().isNotEmpty()

    private fun shownByTag(tag: String): Boolean = composeRule.onAllNodesWithTag(tag).fetchSemanticsNodes().isNotEmpty()
}
