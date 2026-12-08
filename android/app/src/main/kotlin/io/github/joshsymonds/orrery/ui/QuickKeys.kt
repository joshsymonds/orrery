package io.github.joshsymonds.orrery.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.KeysResult
import io.github.joshsymonds.orrery.api.MessageReceipt
import io.github.joshsymonds.orrery.api.OrreryCallException
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.ReceiptState
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.spec
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException

private const val WINDOW_MILLIS = 5_000L
private const val NOTHING_CHANGED = "Nothing changed."

/** The server answers that mean no answer came back, so the key may or may not have landed. */
private val NO_ANSWER_CODES = setOf(Code.UNAVAILABLE, Code.DEADLINE_EXCEEDED, Code.UNKNOWN)

/** Keys whose Sent answer opens a window in which a change of the pane shows. */
private val WINDOW_KEYS = setOf("Escape", "C-c")

/** The pane's state and changed time at the send that opened a window, and the label of the key sent. */
private data class ReadWindow(val label: String, val state: String, val changed: Long)

/** Why a key was not sent: the server refused it, or no answer came back. */
private enum class NotSent(val reason: String) {
    Refused("the server refused it."),
    NoAnswer("the server did not answer."),
}

/**
 * What a key came to: sent, queued in the host's inbox for when the host answers, with [later] the receipts its message
 * gets after the send, or not sent for [reason], with [detail] the failed receipt's reason, or null when none came.
 */
private sealed interface KeyAnswer {
    data object Sent : KeyAnswer

    data class Queued(val later: Flow<MessageReceipt>) : KeyAnswer

    data class Failed(val reason: NotSent, val detail: String? = null) : KeyAnswer
}

/** The words a key not sent shows: its label, why, then the failed receipt's reason when it has one. */
private fun notSentWords(label: String, why: NotSent, detail: String?): String =
    withReason("$label was not sent: ${why.reason}", detail)

/** Label shown on the button, paired with the tmux key name it posts. */
private val QUICK_KEYS = listOf(
    "Esc" to "Escape",
    "Ctrl-C" to "C-c",
    "Enter" to "Enter",
    "←" to "Left",
    "↑" to "Up",
    "↓" to "Down",
    "→" to "Right",
)

/**
 * Unguarded quick-key row for a pane. Each button sends its key with no
 * expect_question, so it is not tied to the prompt currently shown. After Esc or
 * Ctrl-C is sent, a change of the pane's state or changed time within the window
 * shows what the pane is now. When the window ends with no change seen, one read
 * of the pane shows nothing changed, or what the pane is now. A key not sent says
 * why, in the error tone, until a later key is sent. A key the host queued says 'queued' until a later failed receipt
 * for its message says it was not sent, as a refused key does. The row folds away while the draft has text.
 * [paneHost] is the host the pane runs on, which every pane call names.
 */
@Composable
fun QuickKeys(
    paneId: String,
    paneHost: String,
    client: OrreryClient,
    state: String,
    changed: Long,
    draftPresent: Boolean,
    modifier: Modifier = Modifier,
) {
    AnimatedVisibility(
        visible = !draftPresent,
        enter = expandVertically(Move.LAYOUT.spec(animated = true)) + fadeIn(Move.LAYOUT.spec(animated = true)),
        exit = shrinkVertically(Move.LAYOUT.spec(animated = true)) + fadeOut(Move.LAYOUT.spec(animated = true)),
        label = "quick-keys",
    ) {
        QuickKeysRow(paneId, paneHost, client, state, changed, modifier)
    }
}

@Composable
private fun QuickKeysRow(
    paneId: String,
    paneHost: String,
    client: OrreryClient,
    state: String,
    changed: Long,
    modifier: Modifier,
) {
    val scope = rememberCoroutineScope()
    var failure by remember { mutableStateOf<String?>(null) }
    var result by remember { mutableStateOf<String?>(null) }
    var window by remember { mutableStateOf<ReadWindow?>(null) }
    var windowClose by remember { mutableStateOf<Job?>(null) }
    var receiptWatch by remember { mutableStateOf<Job?>(null) }

    LaunchedEffect(state, changed, window) {
        val open = window ?: return@LaunchedEffect
        if (state != open.state || changed > open.changed) {
            result = sentText(open.label, paneNow(state))
            window = null
            windowClose?.cancel()
        }
    }

    Column(modifier = modifier) {
        Row(
            modifier = Modifier.horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            QUICK_KEYS.forEach { (label, key) ->
                val feedback = rememberTapFeedback()
                Button(
                    onClick = {
                        feedback.tap()
                        result = null
                        window = null
                        windowClose?.cancel()
                        receiptWatch?.cancel()
                        val sentAt = ReadWindow(label, state, changed)
                        scope.launch {
                            val answer = sendKey(client, paneId, paneHost, key)
                            failure = (answer as? KeyAnswer.Failed)?.let { notSentWords(label, it.reason, it.detail) }
                            if (answer is KeyAnswer.Queued) {
                                result = DockLines.queued
                                receiptWatch = scope.launch {
                                    val final = answer.later.first {
                                        it.state == ReceiptState.DELIVERED || it.state == ReceiptState.FAILED
                                    }
                                    if (final.state == ReceiptState.FAILED) {
                                        result = null
                                        failure = notSentWords(
                                            label,
                                            NotSent.Refused,
                                            final.reason.ifEmpty { final.code },
                                        )
                                    }
                                }
                            }
                            if (answer == KeyAnswer.Sent && key in WINDOW_KEYS) {
                                windowClose?.cancel()
                                window = sentAt
                                windowClose = scope.launch {
                                    delay(WINDOW_MILLIS)
                                    window = null
                                    result = readEnd(client, paneId, paneHost, sentAt)
                                }
                            }
                        }
                    },
                    modifier = Modifier.tapFeedback(feedback),
                    colors = tapFeedbackColors(feedback),
                ) {
                    Text(label)
                }
            }
        }
        failure?.let { InlineNote(it, NoteTone.Error) }
        result?.let { InlineNote(it, NoteTone.Ok) }
    }
}

/** What the pane is now, in the words a sent key's note ends with. */
private fun paneNow(state: String): String = when (state) {
    "" -> "The pane is now ended."
    "waiting" -> "The pane is now waiting for you."
    else -> "The pane is now $state."
}

private fun sentText(label: String, words: String): String = "$label sent. $words"

/**
 * The note a window shows when it ends with no change seen: nothing changed when the pane's state and changed
 * time are the window's, else what the pane is now. Null when the read fails or the pane is gone.
 */
private suspend fun readEnd(client: OrreryClient, paneId: String, paneHost: String, sentAt: ReadWindow): String? {
    val pane = readPane(client, paneId, paneHost) ?: return null
    val words = if (pane.state == sentAt.state && pane.changed == sentAt.changed) {
        NOTHING_CHANGED
    } else {
        paneNow(pane.state)
    }
    return sentText(sentAt.label, words)
}

private suspend fun readPane(client: OrreryClient, paneId: String, paneHost: String): Pane? =
    withContext(Dispatchers.IO) {
        try {
            client.panes().firstOrNull { it.id == paneId && it.host == paneHost }
        } catch (e: IOException) {
            null
        }
    }

/**
 * Sends [key]: what the server made of it, or why it was not sent, with the failed receipt's reason. A queued key takes
 * the receipts its message gets after this send, here on the IO dispatcher so none is missed between the send and the
 * take.
 */
private suspend fun sendKey(client: OrreryClient, paneId: String, paneHost: String, key: String): KeyAnswer =
    withContext(Dispatchers.IO) {
        try {
            when (val result = client.sendKeys(paneId, paneHost, listOf(key), expectQuestion = null)) {
                KeysResult.Sent -> KeyAnswer.Sent
                is KeysResult.Queued -> KeyAnswer.Queued(client.receipts.laterReceipts(result.messageId))
                KeysResult.PromptChanged -> KeyAnswer.Failed(NotSent.Refused)
            }
        } catch (e: OrreryCallException) {
            KeyAnswer.Failed(if (e.code in NO_ANSWER_CODES) NotSent.NoAnswer else NotSent.Refused, e.message)
        } catch (e: IOException) {
            KeyAnswer.Failed(NotSent.NoAnswer)
        }
    }
