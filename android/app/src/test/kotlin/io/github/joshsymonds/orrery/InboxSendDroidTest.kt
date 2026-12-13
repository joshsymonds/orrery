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
import androidx.compose.foundation.layout.height
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsNode
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isEnabled
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.SessionRequest
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.Contract
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractDecision
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractVersion
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignLogLine
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignQuestion
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStage
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsSayRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicContract
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicQuestion
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsHistoryResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.RecordMaker
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.push.KeptReplies
import io.github.joshsymonds.orrery.push.PushEvent
import io.github.joshsymonds.orrery.push.PushNotifier
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_DIR
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_NOTIFICATION_ID
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.REMOTE_INPUT_KEY
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.notificationId
import io.github.joshsymonds.orrery.ui.AskHost
import io.github.joshsymonds.orrery.ui.AskModel
import io.github.joshsymonds.orrery.ui.CONTRACT_PAGE_TAG
import io.github.joshsymonds.orrery.ui.ContractRecord
import io.github.joshsymonds.orrery.ui.DECISION_ACCEPT_TAG_PREFIX
import io.github.joshsymonds.orrery.ui.DESIGN_LOG_TAG_PREFIX
import io.github.joshsymonds.orrery.ui.DESIGN_SECTION_TAG_PREFIX
import io.github.joshsymonds.orrery.ui.DesignScreen
import io.github.joshsymonds.orrery.ui.DockLines
import io.github.joshsymonds.orrery.ui.EpicScreen
import io.github.joshsymonds.orrery.ui.PaneScreen
import io.github.joshsymonds.orrery.ui.QUESTION_ACCEPT_TAG
import io.github.joshsymonds.orrery.ui.QUESTION_BOX_TAG
import io.github.joshsymonds.orrery.ui.QUESTION_MESSAGE_TAG_PREFIX
import io.github.joshsymonds.orrery.ui.QUESTION_SENDING_TAG
import io.github.joshsymonds.orrery.ui.QUESTION_SEND_TAG
import io.github.joshsymonds.orrery.ui.QUESTION_STATE_TAG
import io.github.joshsymonds.orrery.ui.RecordWays
import io.github.joshsymonds.orrery.ui.SessionScreen
import io.github.joshsymonds.orrery.ui.sessionAsk
import java.util.concurrent.CountDownLatch
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference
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
 * What the sends the phone makes look like on the way: every send goes through Inbox.Send under an id minted once, and the
 * screen draws it as the app draws it today. A pane or session message is drawn at once, while its send is unanswered. A
 * failed receipt or no answer takes it away, shows the error the dock shows and keeps the draft; a queued receipt shows the
 * queued line. Keys, each kind of answer and words said in a design question's thread go through Inbox.Send too: each is
 * one send of its kind, and an answer waits for its receipt, so none is drawn before it. A repeat after no answer goes as
 * the first id, and so does a kept notification reply sent again from the dock. No old send call is made, and no word
 * beyond the app's own is drawn.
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
        const val OLD_KEYS_PATH = "/orrery.v1.Panes/SendKeys"
        const val OLD_ASK_PATH = "/orrery.v1.Control/Answer"
        const val OLD_EPIC_ANSWER_PATH = "/orrery.v1.Epics/Answer"
        const val OLD_CONTRACT_ANSWER_PATH = "/orrery.v1.Contracts/Answer"
        const val OLD_DESIGN_ANSWER_PATH = "/orrery.v1.Designs/Answer"
        const val OLD_DESIGN_SAY_PATH = "/orrery.v1.Designs/Say"
        const val EPICS_GET_PATH = "/orrery.v1.Epics/Get"
        const val EPICS_HISTORY_PATH = "/orrery.v1.Epics/History"
        const val CONTRACTS_GET_PATH = "/orrery.v1.Contracts/Get"
        const val DESIGNS_GET_PATH = "/orrery.v1.Designs/Get"
        const val NOW_SECONDS = 1_800_000_000L
        const val ASK_OPTION_TAG = "ask-option:1"
        const val ASK_ANSWERED_TAG = "ask-answered"
        const val MACHINE_TAG = "machine-label"
        const val DESIGN_LOG_SECTION = "log"
        const val ASK_REQUEST_ID = "req-1"
        const val ANSWER_TEXT = "synthetic answer"
        const val EPIC_ID = "example-repo/example-epic"
        const val EPIC_QUESTION_ID = "example-question-1"
        const val CONTRACT_ID = "tidepool/office-alerts"
        const val DECISION_ID = "D1"
        const val DESIGN_ID = "example-owner/example-design"
        const val QUESTION_NUMBER = 3L
        const val SAY_SEQ = 9L
        const val WORDS = "synthetic words said"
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
                composeRule.awaitUntil("the head has drawn its machine") { drawn(MACHINE_TAG) }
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
            composeRule.awaitUntil("the head has drawn its machine") { drawn(MACHINE_TAG) }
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
            composeRule.awaitUntil("the head has drawn its machine") { drawn(MACHINE_TAG) }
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
            composeRule.awaitUntil("the head has drawn its machine") { drawn(MACHINE_TAG) }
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

    @Test
    fun aKeyIsSentAsOneInboxSendOfItsKeyUnderAMintedIdAndMakesNoSendKeysCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { deliveredReceipt(it) }
            servePane(server)
            setPane(clientOn(server))
            composeRule.awaitExactlyOne(hasText(REPLY))
            val before = drawnWords()
            composeRule.mainClock.autoAdvance = false

            composeRule.onNodeWithText("Esc").performClick()
            awaitAnswered(inbox, 1)

            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.SEND_KEYS, sent.bodyCase)
            assertTrue(sent.id.isNotEmpty())
            assertEquals(listOf("Escape"), sent.sendKeys.keysList)
            assertEquals(0, requestCount(server, OLD_KEYS_PATH))
            assertDrawnNothingBeyond(before, emptySet())
        }
    }

    @Test
    fun aKeyRepeatedAfterNoAnswerGoesAsTheFirstId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.dropFirstThenDeliver()
            servePane(server)
            setPane(clientOn(server))
            composeRule.awaitExactlyOne(hasText(REPLY))
            composeRule.mainClock.autoAdvance = false

            composeRule.onNodeWithText("Esc").performClick()
            awaitAnswered(inbox, 1)
            composeRule.onNodeWithText("Esc").performClick()
            awaitAnswered(inbox, 2)

            val (first, repeated) = inbox.sent
            assertEquals(ClientMessage.BodyCase.SEND_KEYS, repeated.bodyCase)
            assertEquals(first.id, repeated.id)
        }
    }

    @Test
    fun aSessionAskAnswerIsOneInboxSendOfAnAnswerUnderAMintedIdAndMakesNoControlAnswerCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { deliveredReceipt(it) }
            val model = mutableStateOf<AskModel?>(sessionAskModel())
            setAsk(clientOn(server), model)
            composeRule.awaitExactlyOne(hasTestTag(ASK_OPTION_TAG))
            val before = drawnWords()

            composeRule.onNodeWithTag(ASK_OPTION_TAG).performClick()
            composeRule.awaitUntil("the answer is drawn as answered") { drawn(ASK_ANSWERED_TAG) }
            composeRule.waitForIdle()

            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.ANSWER, sent.bodyCase)
            assertTrue(sent.id.isNotEmpty())
            assertEquals(SESSION_ID, sent.answer.id)
            assertEquals(ASK_REQUEST_ID, sent.answer.requestId)
            assertEquals("Alpha", sent.answer.answer)
            assertEquals(0, requestCount(server, OLD_ASK_PATH))
            assertDrawnNothingBeyond(before, wordsWithin(ASK_ANSWERED_TAG))
        }
    }

    @Test
    fun aSessionAskAnswerRepeatedAfterNoAnswerGoesAsTheFirstId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.dropFirstThenDeliver()
            setAsk(clientOn(server), mutableStateOf<AskModel?>(sessionAskModel()))
            composeRule.awaitExactlyOne(hasTestTag(ASK_OPTION_TAG))

            composeRule.onNodeWithTag(ASK_OPTION_TAG).performClick()
            awaitAnswered(inbox, 1)
            composeRule.onNodeWithTag(ASK_OPTION_TAG).performClick()
            composeRule.awaitUntil("the repeat is drawn as answered") { drawn(ASK_ANSWERED_TAG) }

            val (first, repeated) = inbox.sent
            assertEquals(ClientMessage.BodyCase.ANSWER, repeated.bodyCase)
            assertEquals(first.id, repeated.id)
        }
    }

    @Test
    fun anEpicAnswerIsOneInboxSendOfAnEpicAnswerUnderAMintedIdAndMakesNoEpicsAnswerCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { deliveredReceipt(it) }
            serveEpic(server)
            setEpic(clientOn(server))
            composeRule.awaitUntil("the epic's Other") { drawn("ask-other") }
            composeRule.onNodeWithTag("ask-other", useUnmergedTree = true).performClick()
            composeRule.awaitUntil("the Other box is open") { drawn("ask-other-text") }
            val before = drawnWords()

            composeRule.onNodeWithTag("ask-other-text", useUnmergedTree = true).performTextInput(ANSWER_TEXT)
            val reads = requestCount(server, EPICS_GET_PATH)
            composeRule.onNodeWithTag("ask-confirm", useUnmergedTree = true).performClick()
            composeRule.awaitUntil("the answer landed and the epic was read again") {
                inbox.sent.size == 1 && requestCount(server, EPICS_GET_PATH) > reads && Quiescence.inFlight() == null
            }
            composeRule.waitForIdle()

            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.EPIC_ANSWER, sent.bodyCase)
            assertTrue(sent.id.isNotEmpty())
            assertEquals(EPIC_ID, sent.epicAnswer.epicId)
            assertEquals(EPIC_QUESTION_ID, sent.epicAnswer.question)
            assertEquals(ANSWER_TEXT, sent.epicAnswer.text)
            assertEquals(0, requestCount(server, OLD_EPIC_ANSWER_PATH))
            assertDrawnNothingBeyond(before, setOf(ANSWER_TEXT))
        }
    }

    @Test
    fun anEpicAnswerRepeatedAfterNoAnswerGoesAsTheFirstIdAndDecisionAndMakesNoEpicsAnswerCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.dropFirstThenDeliver()
            serveEpic(server)
            setEpic(clientOn(server))
            composeRule.awaitUntil("the epic's Other") { drawn("ask-other") }
            composeRule.onNodeWithTag("ask-other", useUnmergedTree = true).performClick()
            composeRule.awaitUntil("the Other box is open") { drawn("ask-other-text") }
            val before = drawnWords()

            // The first send gets no answer; the screen then reads the epic again and clears the box it sent from.
            composeRule.onNodeWithTag("ask-other-text", useUnmergedTree = true).performTextInput(ANSWER_TEXT)
            val reads = requestCount(server, EPICS_GET_PATH)
            composeRule.onNodeWithTag("ask-confirm", useUnmergedTree = true).performClick()
            awaitAnswered(inbox, 1)
            composeRule.awaitUntil("the epic was read again after no answer") {
                requestCount(server, EPICS_GET_PATH) > reads
            }

            composeRule.onNodeWithTag("ask-other-text", useUnmergedTree = true).performTextInput(ANSWER_TEXT)
            composeRule.awaitUntil("the answer can be sent again") {
                composeRule.onAllNodes(hasTestTag("ask-confirm") and isEnabled(), useUnmergedTree = true)
                    .fetchSemanticsNodes().isNotEmpty()
            }
            val readsAgain = requestCount(server, EPICS_GET_PATH)
            composeRule.onNodeWithTag("ask-confirm", useUnmergedTree = true).performClick()
            composeRule.awaitUntil("the repeat landed and the epic was read again") {
                inbox.sent.size == 2 &&
                    requestCount(server, EPICS_GET_PATH) > readsAgain &&
                    Quiescence.inFlight() == null
            }
            composeRule.waitForIdle()

            val (first, repeated) = inbox.sent
            assertEquals(ClientMessage.BodyCase.EPIC_ANSWER, repeated.bodyCase)
            assertEquals(first.id, repeated.id)
            assertTrue(first.epicAnswer.id.isNotEmpty())
            assertEquals(first.epicAnswer.id, repeated.epicAnswer.id)
            assertEquals(EPIC_ID, repeated.epicAnswer.epicId)
            assertEquals(EPIC_QUESTION_ID, repeated.epicAnswer.question)
            assertEquals(ANSWER_TEXT, repeated.epicAnswer.text)
            assertEquals(0, requestCount(server, OLD_EPIC_ANSWER_PATH))
            assertDrawnNothingBeyond(before, setOf(ANSWER_TEXT))
        }
    }

    @Test
    fun aContractDecisionAnswerIsOneInboxSendOfAContractAnswerUnderAMintedIdAndMakesNoContractsAnswerCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { deliveredReceipt(it) }
            server.respond(CONTRACTS_GET_PATH, contractWithDecision(answer = ""))
            setContract(clientOn(server))
            val accept = hasTestTag(DECISION_ACCEPT_TAG_PREFIX + DECISION_ID)
            fun awaitDecisionReload(previousReads: Int) {
                composeRule.awaitUntilAfterIdle("the contract was read and Accept is enabled") {
                    requestCount(server, CONTRACTS_GET_PATH) > previousReads && Quiescence.inFlight() == null &&
                        composeRule.onAllNodes(accept and isEnabled()).fetchSemanticsNodes().isNotEmpty()
                }
            }
            awaitDecisionReload(0)
            composeRule.onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(accept)
            composeRule.waitForIdle()
            val before = drawnWords()
            val reads = requestCount(server, CONTRACTS_GET_PATH)

            composeRule.onNode(accept).performClick()
            awaitAnswered(inbox, 1)
            awaitDecisionReload(reads)

            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.CONTRACT_ANSWER, sent.bodyCase)
            assertTrue(sent.id.isNotEmpty())
            assertEquals(CONTRACT_ID, sent.contractAnswer.id)
            assertEquals(DECISION_ID, sent.contractAnswer.decision)
            assertTrue(sent.contractAnswer.accept)
            assertEquals(0, requestCount(server, OLD_CONTRACT_ANSWER_PATH))
            assertDrawnNothingBeyond(before, emptySet())
        }
    }

    @Test
    fun aContractDecisionAnswerRepeatedAfterNoAnswerGoesAsTheFirstId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.dropFirstThenDeliver()
            server.respond(CONTRACTS_GET_PATH, contractWithDecision(answer = ""))
            setContract(clientOn(server))
            composeRule.awaitUntil("the decision's accept") { drawn(DECISION_ACCEPT_TAG_PREFIX + DECISION_ID) }
            composeRule.onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(hasTestTag(DECISION_ACCEPT_TAG_PREFIX + DECISION_ID))

            composeRule.onNodeWithTag(DECISION_ACCEPT_TAG_PREFIX + DECISION_ID).performClick()
            awaitAnswered(inbox, 1)
            composeRule.onNodeWithTag(DECISION_ACCEPT_TAG_PREFIX + DECISION_ID).performClick()
            awaitAnswered(inbox, 2)

            val (first, repeated) = inbox.sent
            assertEquals(ClientMessage.BodyCase.CONTRACT_ANSWER, repeated.bodyCase)
            assertEquals(first.id, repeated.id)
        }
    }

    @Test
    fun aDesignAnswerIsOneInboxSendOfAnAnswerUnderAMintedIdAndMakesNoDesignsAnswerCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { deliveredReceipt(it) }
            serveDesign(server, AtomicReference(emptyList()))
            setDesign(clientOn(server))
            composeRule.awaitUntil("the question's Accept") { drawn(QUESTION_ACCEPT_TAG) }
            val before = drawnWords()

            val reads = requestCount(server, DESIGNS_GET_PATH)
            composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG, useUnmergedTree = true).performClick()
            composeRule.awaitUntil("the answer landed and the design was read again") {
                inbox.sent.size == 1 && requestCount(server, DESIGNS_GET_PATH) > reads && Quiescence.inFlight() == null
            }
            awaitNoSendOut()

            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.DESIGN_ANSWER, sent.bodyCase)
            assertTrue(sent.id.isNotEmpty())
            assertEquals(DESIGN_ID, sent.designAnswer.design)
            assertEquals(QUESTION_NUMBER, sent.designAnswer.question)
            assertTrue(sent.designAnswer.accept)
            assertEquals(0, requestCount(server, OLD_DESIGN_ANSWER_PATH))
            assertDrawnNothingBeyond(before, emptySet())
        }
    }

    @Test
    fun aDesignAnswerRepeatedAfterNoAnswerGoesAsTheFirstId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.dropFirstThenDeliver()
            serveDesign(server, AtomicReference(emptyList()))
            setDesign(clientOn(server))
            composeRule.awaitUntil("the question's Accept") { drawn(QUESTION_ACCEPT_TAG) }

            composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG, useUnmergedTree = true).performClick()
            awaitAnswered(inbox, 1)
            composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG, useUnmergedTree = true).performClick()
            awaitAnswered(inbox, 2)

            val (first, repeated) = inbox.sent
            assertEquals(ClientMessage.BodyCase.DESIGN_ANSWER, repeated.bodyCase)
            assertEquals(first.id, repeated.id)
        }
    }

    @Test
    fun wordsSaidInADesignQuestionsThreadAreOneInboxSendOfASayUnderAMintedIdAndMakeNoDesignsSayCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val log = AtomicReference<List<DesignLogLine>>(emptyList())
            inbox.answerSends { message ->
                storeSaid(log, message)
                deliveredReceipt(message)
            }
            serveDesign(server, log)
            setDesign(clientOn(server))
            composeRule.awaitUntil("the question's box") { drawn(QUESTION_BOX_TAG) }
            val before = drawnWords()

            composeRule.onNodeWithTag(QUESTION_BOX_TAG, useUnmergedTree = true).performTextInput(WORDS)
            val reads = requestCount(server, DESIGNS_GET_PATH)
            composeRule.onNodeWithTag(QUESTION_SEND_TAG, useUnmergedTree = true).performClick()
            composeRule.awaitUntil("the words landed and the design was read again") {
                inbox.sent.size == 1 && requestCount(server, DESIGNS_GET_PATH) > reads && Quiescence.inFlight() == null
            }
            awaitNoSendOut()
            composeRule.awaitUntil("the said line is in the thread") { drawn(QUESTION_MESSAGE_TAG_PREFIX + SAY_SEQ) }

            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.DESIGN_SAY, sent.bodyCase)
            assertTrue(sent.id.isNotEmpty())
            assertEquals(DESIGN_ID, sent.designSay.design)
            assertEquals(QUESTION_NUMBER, sent.designSay.question)
            assertEquals(WORDS, sent.designSay.words)
            assertEquals(0, requestCount(server, OLD_DESIGN_SAY_PATH))
            assertEquals(0, requestCount(server, OLD_DESIGN_ANSWER_PATH))
            assertDrawnNothingBeyond(
                before,
                wordsWithin(QUESTION_MESSAGE_TAG_PREFIX + SAY_SEQ) +
                    wordsWithin(DESIGN_LOG_TAG_PREFIX + SAY_SEQ) +
                    wordsWithin(DESIGN_SECTION_TAG_PREFIX + DESIGN_LOG_SECTION) +
                    wordsWithin(QUESTION_STATE_TAG),
            )
        }
    }

    @Test
    fun wordsSaidInADesignQuestionsThreadRepeatedAfterNoAnswerGoAsTheFirstId() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val log = AtomicReference<List<DesignLogLine>>(emptyList())
            inbox.dropFirstThenDeliver { message -> storeSaid(log, message) }
            serveDesign(server, log)
            setDesign(clientOn(server))
            composeRule.awaitUntil("the question's box") { drawn(QUESTION_BOX_TAG) }

            composeRule.onNodeWithTag(QUESTION_BOX_TAG, useUnmergedTree = true).performTextInput(WORDS)
            composeRule.onNodeWithTag(QUESTION_SEND_TAG, useUnmergedTree = true).performClick()
            awaitAnswered(inbox, 1)
            composeRule.onNodeWithTag(QUESTION_SEND_TAG, useUnmergedTree = true).performClick()
            awaitAnswered(inbox, 2)

            val (first, repeated) = inbox.sent
            assertEquals(ClientMessage.BodyCase.DESIGN_SAY, repeated.bodyCase)
            assertEquals(first.id, repeated.id)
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

    private fun deliveredReceipt(message: ClientMessage): MessageReceiptProto =
        MessageReceiptProto.newBuilder().setId(message.id).setState(ReceiptStateProto.RECEIPT_STATE_DELIVERED).build()

    /** Answers the first send with no answer and each later one as delivered, after [stored] has heard the later ones. */
    private fun FakeInbox.dropFirstThenDeliver(stored: (ClientMessage) -> Unit = {}) {
        replySends { message ->
            if (sent.size == 1) {
                Reply.Drop
            } else {
                stored(message)
                Reply.Message(InboxSendResponse.newBuilder().setReceipt(deliveredReceipt(message)).build(), 0L)
            }
        }
    }

    private fun requestCount(server: FakeOrreryServer, path: String): Int = server.requests.count { it.rawPath == path }

    private fun drawn(tag: String): Boolean =
        composeRule.onAllNodes(hasTestTag(tag), useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()

    /** Waits until a design's thread has no send out, so what it draws is what the send left on it. */
    private fun awaitNoSendOut() {
        composeRule.awaitUntil("no send is out of the design's thread") { !drawn(QUESTION_SENDING_TAG) }
    }

    /** Waits until [count] sends have reached the server and every call has ended, so each answer is on the screen. */
    private fun awaitAnswered(inbox: FakeInbox, count: Int) {
        composeRule.awaitUntilAfterIdle("send $count answered") { inbox.sent.size >= count && Quiescence.inFlight() == null }
    }

    /** Draws the ask [model] holds; a refresh after an answer is taken leaves no open ask, as the owner's refresh does. */
    private fun setAsk(client: OrreryClient, model: MutableState<AskModel?>) {
        composeRule.setContent {
            MaterialTheme {
                AskHost(model = model.value, client = client, now = NOW_SECONDS, onRefresh = { model.value = null })
            }
        }
    }

    /** A headless session waiting on a question with two options, as the ask draws it. */
    private fun sessionAskModel(): AskModel {
        val session = Pane(
            id = SESSION_ID,
            host = "",
            session = SESSION_ID,
            window = 0,
            pane = 0,
            cwd = "/home/user/project",
            command = "claude",
            state = "waiting",
            summary = "",
            label = "example-label",
            changed = NOW_SECONDS - 60,
            seen = 0L,
            question = "",
            questionHash = "",
            headless = true,
        )
        val request = SessionRequest(
            id = ASK_REQUEST_ID,
            kind = "question",
            question = "Pick a stack?",
            options = listOf("Alpha", "Beta"),
        )
        return sessionAsk(session, request)
    }

    /** The epic with one open question that takes an Other answer. */
    private fun serveEpic(server: FakeOrreryServer) {
        val epic = Epic.newBuilder()
            .setId(EPIC_ID)
            .setRepository("example-repo")
            .setSlug("example-epic")
            .setChanged(NOW_SECONDS)
            .setLive(true)
            .setSource("orreryd")
        val question = EpicQuestion.newBuilder()
            .setId(EPIC_QUESTION_ID)
            .setText("Example question?")
            .setTurn(1L)
            .setAsked(NOW_SECONDS - 120)
            .setOffersOther(true)
        server.respond(EPICS_GET_PATH, EpicsGetResponse.newBuilder().setEpic(epic).addQuestions(question).build())
        server.respond(EPICS_HISTORY_PATH, EpicsHistoryResponse.getDefaultInstance())
    }

    private fun setEpic(client: OrreryClient) {
        composeRule.setContent {
            MaterialTheme {
                EpicScreen(
                    client = client,
                    epicId = EPIC_ID,
                    onBack = {},
                    onOpenStep = {},
                    onOpenContract = {},
                    onTalk = {},
                    listedSteerer = { null },
                    now = { NOW_SECONDS },
                )
            }
        }
    }

    /** The contract with one decision, answered as [answer] ("" while it is open). */
    private fun contractWithDecision(answer: String): ContractsGetResponse {
        val body = EpicContract.newBuilder()
            .setTitle("Office alerts")
            .setIntent("Alert the office.")
            .setCare("severe")
            .setApproach("Poll the endpoint.")
            .setChecks("Done: alerts arrive.")
        val decision = ContractDecision.newBuilder()
            .setId(DECISION_ID)
            .setQuestion("Every change, or the next two days?")
            .addAllOptions(listOf("Every change", "The next two days"))
            .setRecommendation("The next two days")
            .setAnswer(answer)
        val version = ContractVersion.newBuilder()
            .setVersion(1L)
            .setContract(body)
            .setWriter("session")
            .setTime(NOW_SECONDS)
            .addDecisions(decision)
        val contract = Contract.newBuilder()
            .setId(CONTRACT_ID)
            .setTitle("Office alerts")
            .setCare("severe")
            .setState("proposed")
            .setVersion(1L)
            .setConversation(SESSION_ID)
        return ContractsGetResponse.newBuilder().setContract(contract).addVersions(version).build()
    }

    private fun setContract(client: OrreryClient) {
        composeRule.setContent {
            MaterialTheme {
                ContractRecord(
                    client = client,
                    id = CONTRACT_ID,
                    design = null,
                    listed = null,
                    live = true,
                    writerOf = { "alerts chat" },
                    ways = RecordWays(onTalk = {}),
                    thread = {},
                    modifier = Modifier.height(800.dp),
                    now = { NOW_SECONDS },
                )
            }
        }
    }

    private fun openDesignQuestion(): DesignQuestion = DesignQuestion.newBuilder()
        .setId(QUESTION_NUMBER)
        .setText("Every change, or the next two days?")
        .addOptions("Every change")
        .addOptions("The next two days")
        .setRecommendation("The next two days")
        .setAsked(NOW_SECONDS - 120)
        .build()

    /** The design with its one open question, read with the design's [log] as it stands. */
    private fun serveDesign(server: FakeOrreryServer, log: AtomicReference<List<DesignLogLine>>) {
        val design = Design.newBuilder().setId(DESIGN_ID).setConversation(SESSION_ID).build()
        val stage = DesignStage.newBuilder().addQuestions(openDesignQuestion())
        server.route(DESIGNS_GET_PATH) {
            Reply.Message(DesignsGetResponse.newBuilder().setDesign(design).setStage(stage).addAllLog(log.get()).build(), 0L)
        }
    }

    private fun setDesign(client: OrreryClient) {
        composeRule.setContent {
            MaterialTheme {
                DesignScreen(
                    client = client,
                    designId = DESIGN_ID,
                    onBack = {},
                    onOpenContract = {},
                    onOpenRow = { _, _ -> },
                    now = { NOW_SECONDS },
                )
            }
        }
    }

    /** Stores the line the design's log gets for a said message, as the server stores it once the say lands. */
    private fun storeSaid(log: AtomicReference<List<DesignLogLine>>, message: ClientMessage) {
        if (!message.hasDesignSay()) return
        val said: DesignsSayRequest = message.designSay
        val line = DesignLogLine.newBuilder()
            .setSeq(SAY_SEQ)
            .setTime(NOW_SECONDS - 30)
            .setMaker(RecordMaker.newBuilder().setKind("owner"))
            .setWhat("said")
            .addIds("Q$QUESTION_NUMBER")
            .setWords(said.words)
            .setPlace(said.place)
            .build()
        log.set(log.get() + line)
    }

    /** Every word drawn at the node tagged [tag] and under it, in the merged and the unmerged tree alike. */
    private fun wordsWithin(tag: String): Set<String> {
        val words = mutableSetOf<String>()
        fun visit(node: SemanticsNode) {
            node.config.getOrNull(SemanticsProperties.Text)?.forEach { words += it.text }
            node.children.forEach(::visit)
        }
        composeRule.onAllNodes(hasTestTag(tag), useUnmergedTree = true).fetchSemanticsNodes().forEach(::visit)
        composeRule.onAllNodes(hasTestTag(tag)).fetchSemanticsNodes().forEach { node ->
            node.config.getOrNull(SemanticsProperties.Text)?.forEach { words += it.text }
        }
        return words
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
