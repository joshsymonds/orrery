package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.DesignAnswerResult
import io.github.joshsymonds.orrery.api.DesignDisposeResult
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignSayResult
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.SteerResult
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException

/** A refused answer's words when its call fails without a message: the box keeps its words, so it can be sent again. */
private const val ANSWER_NOT_LANDED = "Not answered. Your answer is kept."

/** A refused decision's words when its call fails without a message (decideFailedLine in web/src/designsteelman.tsx). */
private const val DECIDE_NOT_LANDED = "Not decided. Nothing changed."

/** A refused continue's words when its call fails without a message (round 8, design-convo-ended). */
private const val CONTINUE_NOT_LANDED = "The design was not continued. Nothing changed."

/** What a design's page has read: nothing yet, the record, no design of the id, or a read that failed. */
internal sealed interface DesignLoad {
    /** The first read has not answered. */
    data object Loading : DesignLoad

    /** The design as Designs.Get serves it. */
    data class Loaded(val record: DesignRecordRow) : DesignLoad

    /** Designs.Get has no design of the id. */
    data object Missing : DesignLoad

    /** The read did not answer. */
    data object Failed : DesignLoad
}

/** A thread of a design the screen was asked to bring into view in the other place it is drawn: the design and Q‹n›. */
internal data class ThreadReveal(val design: String, val question: String)

/**
 * The design reads, question answers and continues of one conversation's phone sheet, held per conversation screen with
 * the [client] that serves them and the [scope] their calls run in. [start] reads a design off the main thread, then each
 * of its contracts' Contracts.Get; [loadOf] is what the design's read has found and [getsOf] the contracts read so far.
 * [say] says the owner's words in a question's thread and [accept] answers it with its recommendation, and [sendOf] is what
 * the last of those sends is doing; [dispose] gives the owner's disposition of a finding and [disposeOf] is what that call
 * is doing; [continueDesign] continues a
 * design whose conversation ended and [continueOf] is what that call is doing. [revealInDesign] and [revealed] carry a
 * question the conversation asked to show on the design's page. All of it is Compose-observable, so a page drawn from
 * them follows each read and send as it lands.
 */
internal class DesignStages(private val client: OrreryClient, private val scope: CoroutineScope) {
    private val loads = mutableStateMapOf<String, DesignLoad>()
    private val sends = mutableStateMapOf<String, ThreadSend>()
    private val gets = mutableStateMapOf<String, Map<String, ContractRecordRow>>()
    private val continues = mutableStateMapOf<String, ThreadSend>()
    private val disposals = mutableStateMapOf<String, ThreadSend>()

    /** The designs whose read is on its way, so a design read again while it is read is not read twice at once. */
    private val reading = HashSet<String>()

    /** What the read of [design] has found: [DesignLoad.Loading] until its first read answers. */
    fun loadOf(design: String): DesignLoad = loads[design] ?: DesignLoad.Loading

    /** Each contract of [design] read through Contracts.Get, by its id: empty until they are read. */
    fun getsOf(design: String): Map<String, ContractRecordRow> = gets[design].orEmpty()

    /** What the last send of [question] of [design] is doing: [ThreadSend.Idle] while none has been made. */
    fun sendOf(design: String, question: DesignQuestionRow): ThreadSend = sends[keyOf(design, question)] ?: ThreadSend.Idle

    /** What the last disposition of the finding [item] of [design] is doing: [ThreadSend.Idle] while none is out or once one landed. */
    fun disposeOf(design: String, item: String): ThreadSend = disposals["$design/$item"] ?: ThreadSend.Idle

    /** What the last continue of [design] is doing: [ThreadSend.Idle] while none has been made or once one landed. */
    fun continueOf(design: String): ThreadSend = continues[design] ?: ThreadSend.Idle

    /** The question the conversation last asked the design's page to bring into view, until the page has done it. */
    var revealed by mutableStateOf<ThreadReveal?>(null)
        private set

    /** Asks the page of [design] to bring the thread of [question] (Q‹n›) into view once it is drawn. */
    fun revealInDesign(design: String, question: String) {
        revealed = ThreadReveal(design, question)
    }

    /** The page has brought [reveal] into view, so it is not brought there again. */
    fun revealDone(reveal: ThreadReveal) {
        if (revealed == reveal) revealed = null
    }

    /** Reads [design] again, off the main thread, unless a read of it is already on its way. */
    fun start(design: String) {
        if (!reading.add(design)) return
        scope.launch {
            try {
                readInto(design)
            } finally {
                reading.remove(design)
            }
        }
    }

    /**
     * Says the owner's [words] in the thread of [question] of [design], given at [place], through Designs.Say: they are not
     * an answer, so the question stays open and the Director, told of them, replies in the thread or settles it from them.
     * Nothing is sent while a send of the question is on its way or the question is settled. A refused say or one that
     * fails to reach the server is the send's [ThreadSend.Failed] with its reason; a landed one reads the design again, so
     * the thread draws the words, and returns the send to [ThreadSend.Idle].
     */
    fun say(design: String, question: DesignQuestionRow, words: String, place: AnswerPlace) {
        send(design, question) {
            when (val result = client.sayInDesignQuestion(design, question.id, words, place.word)) {
                is DesignSayResult.Refused -> result.reason
                is DesignSayResult.Done -> null
            }
        }
    }

    /**
     * Answers [question] of [design] with its recommendation, given at [place], through Designs.Answer: Accept, the one
     * press that settles a question. Sends as [say] does, and fails and lands as it does.
     */
    fun accept(design: String, question: DesignQuestionRow, place: AnswerPlace) {
        send(design, question) {
            when (val result = client.answerDesignQuestion(design, question.id, answer = "", accept = true, place = place.word)) {
                is DesignAnswerResult.Refused -> result.reason
                is DesignAnswerResult.Done -> null
            }
        }
    }

    // send runs one send of [question] of [design] off the main thread unless one is on its way or the question is
    // settled: [call] answers the server's refusal, or null once the send landed, when the design is read again.
    private fun send(design: String, question: DesignQuestionRow, call: () -> String?) {
        val key = keyOf(design, question)
        if (sends[key] == ThreadSend.Sending || question.answer.isNotEmpty()) return
        sends[key] = ThreadSend.Sending
        scope.launch {
            val refusal = try {
                withContext(Dispatchers.IO) { call() }
            } catch (error: IOException) {
                sends[key] = ThreadSend.Failed(reasonOf(error.message, ANSWER_NOT_LANDED))
                return@launch
            }
            if (refusal != null) {
                sends[key] = ThreadSend.Failed(reasonOf(refusal, ANSWER_NOT_LANDED))
                return@launch
            }
            readInto(design)
            sends.remove(key)
        }
    }

    /**
     * Gives the owner's [disposition] of the finding [item] of [design] from the page, with its [reason] or, deferred, its
     * [boundary], through Designs.Dispose; the engine applies the freeze rules and tells the working conversation. Nothing
     * is sent while a disposition of the finding is on its way. A refusal or a failure is [disposeOf]'s [ThreadSend.Failed]
     * with its reason; a landed one reads the design again, so the finding draws its disposition, and returns to
     * [ThreadSend.Idle].
     */
    fun dispose(design: String, item: String, disposition: String, reason: String, boundary: String) {
        val key = "$design/$item"
        if (disposals[key] == ThreadSend.Sending) return
        disposals[key] = ThreadSend.Sending
        scope.launch {
            val result = try {
                withContext(Dispatchers.IO) { client.disposeDesignFinding(design, item, disposition, reason, boundary) }
            } catch (error: IOException) {
                disposals[key] = ThreadSend.Failed(reasonOf(error.message, DECIDE_NOT_LANDED))
                return@launch
            }
            when (result) {
                is DesignDisposeResult.Refused -> disposals[key] = ThreadSend.Failed(reasonOf(result.reason, DECIDE_NOT_LANDED))
                is DesignDisposeResult.Done -> {
                    readInto(design)
                    disposals.remove(key)
                }
            }
        }
    }

    /**
     * Continues [design] in a new conversation, as Designs.Continue does, once its conversation has ended. Nothing is sent
     * while a continue of it is on its way. A refusal or a failure is [continueOf]'s [ThreadSend.Failed] with its reason;
     * a landed one reads the design again and hands [onContinued] the session that continues it.
     */
    fun continueDesign(design: String, onContinued: (String) -> Unit) {
        if (continues[design] == ThreadSend.Sending) return
        continues[design] = ThreadSend.Sending
        scope.launch {
            val result = try {
                withContext(Dispatchers.IO) { client.continueDesign(design) }
            } catch (error: IOException) {
                continues[design] = ThreadSend.Failed(reasonOf(error.message, CONTINUE_NOT_LANDED))
                return@launch
            }
            when (result) {
                is SteerResult.Refused -> continues[design] = ThreadSend.Failed(reasonOf(result.message, CONTINUE_NOT_LANDED))
                is SteerResult.Steered -> {
                    continues.remove(design)
                    readInto(design)
                    onContinued(result.session)
                }
            }
        }
    }

    // readInto reads [design] off the main thread and holds what it found, a read that fails holding Failed; then each of
    // its contracts, a contract that does not read being left out.
    private suspend fun readInto(design: String) {
        val load = try {
            withContext(Dispatchers.IO) { client.design(design) }?.let { DesignLoad.Loaded(it) } ?: DesignLoad.Missing
        } catch (_: IOException) {
            DesignLoad.Failed
        }
        loads[design] = load
        val record = (load as? DesignLoad.Loaded)?.record ?: return
        gets[design] = withContext(Dispatchers.IO) {
            record.design.contracts.mapNotNull { contract ->
                try {
                    client.contract(contract.id)?.let { contract.id to it }
                } catch (_: IOException) {
                    null
                }
            }.toMap()
        }
    }
}

// keyOf names a question of a design, the key its send is held under.
private fun keyOf(design: String, question: DesignQuestionRow): String = "$design/${question.id}"

// reasonOf is the words a send shows: the server's reason or the failure's own message, else [fallback].
private fun reasonOf(reason: String?, fallback: String): String = if (reason.isNullOrEmpty()) fallback else reason
