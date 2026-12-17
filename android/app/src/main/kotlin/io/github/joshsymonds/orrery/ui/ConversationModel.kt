package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ConversationItem
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.QueuedItem
import io.github.joshsymonds.orrery.api.StepFacts
import io.github.joshsymonds.orrery.api.UnfinishedText
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId

data class ToolCall(
    val id: String,
    val name: String,
    val input: String,
    val result: String?,
    val error: Boolean,
    val time: Long = 0L,
    val contract: String = "",
    val added: Long = 0L,
    val removed: Long = 0L,
    val command: String = "",
    val ended: Long = 0L,
)

/**
 * What the transcript draws, in order. Each entry is one shape: a block someone speaks in, a line of machinery, or a rule
 * between. [promptId] is the client-chosen id of the prompt an entry came from, and [time] is unix seconds (0 for none).
 */
sealed interface ConvoEntry {
    /** The owner's message, drawn as YOU; with the phone mark when [phone] is set, as a prompt sent from the phone app. */
    data class Prompt(val text: String, val time: Long = 0L, val promptId: String = "", val phone: Boolean = false) : ConvoEntry

    /** A session event the engine sent, drawn as EVENT from the engine. */
    data class Event(val text: String, val time: Long = 0L, val promptId: String = "") : ConvoEntry

    /** A cron prompt, drawn as CRON. */
    data class Cron(val text: String, val time: Long = 0L, val promptId: String = "") : ConvoEntry

    /**
     * A step's end: its [who], the task the step ran or else its step id, its [agent], how it [end]ed, its [summary] and its
     * [facts] when it carries them. [step] is the step's id, which a design's record names its steps by.
     */
    data class StepEnd(
        val who: String,
        val agent: String,
        val end: String,
        val summary: String,
        val facts: StepFacts?,
        val time: Long = 0L,
        val promptId: String = "",
        val step: String = "",
    ) : ConvoEntry

    /**
     * An epic's [kind] of event (question, park, release or end) about [epic], answering [tail] (the question's id, or the
     * phase the epic reached), with its first [sentence].
     */
    data class EpicEvent(
        val kind: String,
        val epic: String,
        val tail: String,
        val sentence: String,
        val time: Long = 0L,
        val promptId: String = "",
    ) : ConvoEntry

    /** The [epic] a create call made, from an accepted contract. */
    data class Created(val epic: String, val time: Long = 0L) : ConvoEntry

    /**
     * A question the Director asked about [design], [question] its key (Q and its number). It is drawn as the question's
     * thread, which answers through the design, as round 8 draws it in the conversation (O.qthread in design.js).
     */
    data class DesignQuestion(val design: String, val question: String, val time: Long = 0L) : ConvoEntry

    /**
     * A record a design's stage stored that is not a question's asking: [what] was done to [design], the [ids] it touched
     * and the [words] it was stored with. It draws as one line, its DesignBlock (see [designRecordLook]).
     */
    data class DesignRecord(
        val design: String,
        val what: String,
        val ids: List<String>,
        val words: String,
        val time: Long = 0L,
    ) : ConvoEntry

    /** The line after the call [callId], which the stage refused because another conversation works [design]. */
    data class DesignRefused(val design: String, val callId: String, val time: Long = 0L) : ConvoEntry

    /** A move of an epic, drawn as its move line. */
    data class Move(val event: MoveLineEvent, val time: Long = 0L, val promptId: String = "") : ConvoEntry

    /** A step's brief, folded to a line that opens to its [text]. */
    data class Brief(val text: String, val time: Long = 0L, val promptId: String = "") : ConvoEntry

    /** A round-zero engine prompt, folded to a line named by its first line. */
    data class Engine(val text: String, val time: Long = 0L, val promptId: String = "") : ConvoEntry

    /** A send-back from the engine in [round] 1 or later, drawn as CHECKS. */
    data class Check(val round: Int, val text: String, val time: Long = 0L, val promptId: String = "") : ConvoEntry

    /** The session's answer as Markdown. */
    data class Reply(val text: String, val time: Long = 0L) : ConvoEntry

    /** A tool call on its own line. */
    data class Tool(val call: ToolCall) : ConvoEntry

    /** Three or more tool calls in a row, drawn as one run line. */
    data class Group(val calls: List<ToolCall>, val title: String = "", val live: Boolean = false) : ConvoEntry

    /** A call that writes a contract and has a result that did not fail: its [call] draws as the contract's one line. */
    data class ContractLine(val call: ToolCall) : ConvoEntry

    /** A compaction: its [trigger] ("auto", "manual", or ""), the context [tokens] before it, and its summary [text]. */
    data class Compaction(val trigger: String, val tokens: Long, val text: String, val time: Long = 0L) : ConvoEntry

    /** A session notice: its [sort] names its label, and [error] marks a failed task. */
    data class Notice(val sort: String, val text: String, val error: Boolean, val time: Long = 0L) : ConvoEntry

    /** A finished subagent as one line: its [type], subagent type, description and [status]. */
    data class Task(
        val type: String,
        val subagentType: String,
        val description: String,
        val status: String,
        val time: Long = 0L,
    ) : ConvoEntry

    /** An unfinished thinking block of a headless session, drawn as a line of thinking that opens to its [text]. */
    data class Thinking(val id: String, val text: String) : ConvoEntry

    /** An unfinished text block of a headless session, drawn as a reply with its caret. */
    data class LiveReply(val id: String, val text: String) : ConvoEntry

    /** A message the page sent that the stored conversation does not hold yet, drawn as a YouBlock while sending. */
    data class Sending(val text: String) : ConvoEntry

    /** The owner's interruption, drawn as a rule with its time. */
    data class Interrupted(val time: Long) : ConvoEntry

    /**
     * A turn that blocked the conversation, drawn as one line: the [blockedSeconds] the turn was blocked, then its longest
     * call's [tool], its [label] and its [seconds]. [time] is unix seconds.
     */
    data class Blocked(
        val tool: String,
        val label: String,
        val seconds: Long,
        val blockedSeconds: Long,
        val time: Long = 0L,
    ) : ConvoEntry

    /** The local day [seconds] falls on, drawn as a rule where the day changes. */
    data class Day(val seconds: Long) : ConvoEntry
}

private const val EPIC_PREFIX = "epic:"
private const val STEP_PREFIX = "step:"
private const val STEP_KIND = "step_end"
private const val MORE_PREFIX = "More: "
private val EPIC_KINDS = setOf("question", "park", "release", "end")
private const val THINKING_BLOCK = "thinking"
private const val TEXT_BLOCK = "text"
private const val PHONE_CLIENT = "orrery-android"

// The item kinds that draw an entry, and so can open a local day.
private val DAY_KINDS = setOf(
    "prompt",
    "reply",
    "tool",
    "question",
    "notice",
    "compaction",
    "interrupted",
    "agent_finished",
    "blocked",
)

// blockPattern matches an event block as enginehost.CallerEventBlock writes it: the opening tag with its kind and id
// first and any further attributes after them, the body on lines of its own, and the closing tag.
private val blockPattern = Regex(
    """<orrery-event kind="([^"]*)" id="([^"]*)"((?: [a-z_]+="[^"]*")*)>\n([\s\S]*)\n</orrery-event>""",
)
private val attributePattern = Regex(""" ([a-z_]+)="([^"]*)"""")
private val entityPattern = Regex("""&(amp|lt|gt|quot);""")
private val entities = mapOf("amp" to "&", "lt" to "<", "gt" to ">", "quot" to "\"")

// firstSentencePattern matches a body's first sentence, up to a full stop that ends a word, or else its first line.
private val firstSentencePattern = Regex("""^[^\n]*?\.(?=\s|$)|^[^\n]*""")

// questionIdPattern matches the id of a design's question, Q and its number.
private val questionIdPattern = Regex("""Q\d+""")

/** An event block as its text holds it: its kind and id, its attributes, and its body, with every value unescaped. */
private class ParsedBlock(val kind: String, val id: String, val attributes: Map<String, String>, val body: String)

/** Reads [text] as an event block, or returns null for any other text. */
private fun blockOf(text: String): ParsedBlock? {
    val match = blockPattern.matchEntire(text.trim()) ?: return null
    val (kind, id, further, body) = match.destructured
    val attributes = attributePattern.findAll(further)
        .associate { it.groupValues[1] to unescape(it.groupValues[2]) }
    return ParsedBlock(unescape(kind), unescape(id), attributes, unescape(body))
}

private fun unescape(text: String): String = entityPattern.replace(text) { entities.getValue(it.groupValues[1]) }

/** A step's end as its block gives it: who it is named by, the agent that ran it, how it ended, its brief, and its id. */
private class ParsedStep(val who: String, val agent: String, val end: String, val summary: String, val step: String)

// stepEndOf reads a block as a step's end: a step_end block whose id is step:<id>, with end and status attributes. It is
// named by its task when the block names one, else by its step id.
private fun stepEndOf(block: ParsedBlock): ParsedStep? {
    if (block.kind != STEP_KIND || !block.id.startsWith(STEP_PREFIX)) return null
    val end = block.attributes["end"] ?: return null
    if (!block.attributes.containsKey("status")) return null
    val step = block.id.removePrefix(STEP_PREFIX)
    val who = block.attributes["task"].orEmpty().ifEmpty { step }
    return ParsedStep(who, block.attributes["agent"].orEmpty(), end, briefOf(block.body), step)
}

// briefOf is a step's brief from its body: the body's lines, without a last line that starts with More:, which points to
// the full return.
private fun briefOf(body: String): String {
    if (body.isEmpty()) return ""
    val lines = body.split("\n")
    return (if (lines.last().startsWith(MORE_PREFIX)) lines.dropLast(1) else lines).joinToString("\n")
}

// firstSentence is a body's first sentence, trimmed.
private fun firstSentence(body: String): String =
    firstSentencePattern.find(body.trimStart())?.value?.trim().orEmpty()

/**
 * Folds the server's conversation items, oldest first, into the entries the transcript draws, by the kind-to-shape table:
 * a prompt by its sender, an event by its block, a call as a line, a run of three or more calls as one run line, and
 * the rules a change of local day, an interruption and a compaction draw, and a blocked turn draws its one line. A
 * sub-agent's own tool lines, the items with a parent, draw nothing here: they belong to the running sub-agent, whose
 * running sheet lists them (round 8, D11, section
 * 4). A `result` fills in the earlier call with the same id and is otherwise dropped. Labelled and live runs group from the first call. Other runs of three or more calls, with
 * only results and notices between them, become one group, and the notices that fell inside the run follow the group. A
 * shorter run keeps its calls and notices in their own order. A call that writes a contract and has a result that did
 * not fail is its own contract line, and so is a change_create call with a result that did not fail, its created line;
 * each ends the run before it, so it never joins a group. A design item that records a question the Director asked is
 * its design question, drawn as its thread; any other design item is its design record, drawn as one line. A call whose
 * failed result says another conversation works the design it would change ends the run before it, and is followed by
 * the line that says so. A day rule is drawn before an item whose local day, in [zone], differs from the item before it,
 * and before the first item when its day is not the day of [now] (unix seconds, the caller's clock). Any kind not named
 * draws nothing, and so does a prompt from a sender not named.
 */
fun foldConversation(
    held: List<ConversationItem>,
    now: Long,
    zone: ZoneId = ZoneId.systemDefault(),
    watching: Boolean = false,
): List<ConvoEntry> {
    val items = held.filter { it.parent.isEmpty() }
    val outcomes = outcomesByCallIndex(items)
    val entries = mutableListOf<ConvoEntry>()
    // The open run: its calls as Tool entries, with the notices that arrived inside it, in order.
    val run = mutableListOf<ConvoEntry>()
    var note: Array<String>? = null

    fun finish(live: Boolean = false) {
        if (run.isEmpty()) return
        val calls = run.filterIsInstance<ConvoEntry.Tool>().map { it.call }
        val label = note
        if (groupActivity(calls.size, label != null, live)) {
            if (label != null) {
                val reply = entries.removeAt(entries.lastIndex) as ConvoEntry.Reply
                if (label[1].isNotEmpty()) entries.add(reply.copy(text = label[1]))
            }
            entries.add(ConvoEntry.Group(calls, label?.first().orEmpty(), live))
            entries.addAll(run.filterIsInstance<ConvoEntry.Notice>())
        } else {
            entries.addAll(run)
        }
        note = null
        run.clear()
    }

    items.forEachIndexed { index, item ->
        val drawsDesign = item.kind == "design" && designEntryOf(item) != null
        if ((item.kind in DAY_KINDS || drawsDesign) && dayOpens(items, index, now, zone)) {
            finish()
            entries.add(ConvoEntry.Day(item.time))
        }
        when (item.kind) {
            "tool", "question" -> {
                val outcome = outcomes[index]
                val call = toolCall(item, outcome)
                val answered = outcome != null && !outcome.error
                val refused = refusedDesignOf(outcome?.text.orEmpty(), outcome?.error == true)
                when {
                    refused.isNotEmpty() -> {
                        finish()
                        entries.add(ConvoEntry.Tool(call))
                        entries.add(ConvoEntry.DesignRefused(refused, call.id, item.time))
                    }
                    item.epic != "" && answered -> {
                        finish()
                        entries.add(ConvoEntry.Created(item.epic, item.time))
                    }
                    call.contract != "" && answered -> {
                        finish()
                        entries.add(ConvoEntry.ContractLine(call))
                    }
                    else -> {
                        if (run.isEmpty() && entries.lastOrNull() is ConvoEntry.Reply && item.kind == "tool") {
                            note = items.getOrNull(index - 1)?.let { activityParts(it.kind, it.text) }
                        }
                        run.add(ConvoEntry.Tool(call))
                    }
                }
            }
            "result" -> Unit
            "notice" -> {
                val notice = ConvoEntry.Notice(item.notice, item.text, item.error, item.time)
                if (run.isEmpty()) entries.add(notice) else run.add(notice)
            }
            else -> {
                finish()
                entryOf(item)?.let(entries::add)
            }
        }
    }
    finish(watching && items.lastOrNull()?.kind in setOf("tool", "result"))
    return entries
}

// entryOf is the entry an item of a kind other than a call or a notice draws, or null for a kind that draws nothing.
private fun entryOf(item: ConversationItem): ConvoEntry? = when (item.kind) {
    "prompt" -> promptEntry(item)
    "reply" -> ConvoEntry.Reply(item.text, item.time)
    "compaction" -> ConvoEntry.Compaction(item.trigger, item.tokens, item.text, item.time)
    "interrupted" -> ConvoEntry.Interrupted(item.time)
    "agent_finished" -> ConvoEntry.Task("agent", item.tool, item.text, item.notice.ifEmpty { "done" }, item.time)
    "blocked" -> ConvoEntry.Blocked(item.tool, item.input, item.seconds, item.blockedSeconds, item.time)
    "design" -> designEntryOf(item)
    else -> null
}

// designEntryOf is a design item's entry: the question it records the Director asked, drawn as its thread; nothing for an
// asking that names no question; and any other record as its line. An item that carries no record draws nothing.
private fun designEntryOf(item: ConversationItem): ConvoEntry? {
    if (item.design.isEmpty() && item.designWhat.isEmpty()) return null
    if (item.designWhat == "asked") return askedQuestionOf(item)?.let { ConvoEntry.DesignQuestion(item.design, it, item.time) }
    return ConvoEntry.DesignRecord(item.design, item.designWhat, item.designIds, wordsOf(item.text), item.time)
}

// wordsOf is the words a design item's record was stored with: serve writes the item's text as its what, then its words
// after a line break.
private fun wordsOf(text: String): String = text.substringAfter('\n', missingDelimiterValue = "")

// refusedPattern matches the stage's refusal of a write to a design from a conversation that does not work it, as a tool's
// result carries it: "…, not the working conversation <session> of design <id>".
private val refusedPattern = Regex("""not the working conversation \S+ of design (\S+?)[.,;:]?(?:\s|$)""")

/**
 * The id of the design a tool's failed result says another conversation works, or "" when the result did not fail or
 * says no such thing.
 */
internal fun refusedDesignOf(result: String, error: Boolean): String =
    if (!error) "" else refusedPattern.find(result)?.groupValues?.get(1).orEmpty()

// askedQuestionOf is the question a design item records the Director asked: the first of its ids that names a question, Q
// and its number, on an item whose record says asked. Null for any other design item.
private fun askedQuestionOf(item: ConversationItem): String? =
    if (item.kind == "design" && item.designWhat == "asked") {
        item.designIds.firstOrNull { questionIdPattern.matches(it) }
    } else {
        null
    }

// promptEntry is a prompt's entry by its sender: the owner's or one with no sender, the engine's, the brief, a check or
// round-zero fold, a cron, or an event, which is read by its block. A prompt of any other sender is no entry.
private fun promptEntry(item: ConversationItem): ConvoEntry? = when (item.sender) {
    "owner", "" -> ConvoEntry.Prompt(item.text, item.time, item.promptId, phone = item.client == PHONE_CLIENT)
    "brief" -> ConvoEntry.Brief(item.text, item.time, item.promptId)
    "engine" ->
        if (item.round >= 1) {
            ConvoEntry.Check(item.round, item.text, item.time, item.promptId)
        } else {
            ConvoEntry.Engine(item.text, item.time, item.promptId)
        }
    "cron" -> ConvoEntry.Cron(item.text, item.time, item.promptId)
    "event" -> eventEntry(item)
    else -> null
}

// eventEntry is an event prompt's entry: a step's end, a move, an epic's question, park, release or end, or else the
// engine's event as it is written.
private fun eventEntry(item: ConversationItem): ConvoEntry {
    val block = blockOf(item.text)
    if (block != null) {
        stepEndOf(block)?.let {
            return ConvoEntry.StepEnd(it.who, it.agent, it.end, it.summary, item.stepFacts, item.time, item.promptId, it.step)
        }
    }
    moveLineOf(item.text)?.let { return ConvoEntry.Move(it, item.time, item.promptId) }
    if (block != null && block.kind in EPIC_KINDS && block.id.startsWith(EPIC_PREFIX)) {
        splitEpicId(block.id)?.let { (epic, tail) ->
            return ConvoEntry.EpicEvent(block.kind, epic, tail, firstSentence(block.body), item.time, item.promptId)
        }
    }
    return ConvoEntry.Event(item.text, item.time, item.promptId)
}

// splitEpicId reads an event id, epic:<epic>:<tail>, as its epic and its tail, which follows the last colon. Null when the
// id has no epic or no tail.
private fun splitEpicId(id: String): Pair<String, String>? {
    val rest = id.removePrefix(EPIC_PREFIX)
    val cut = rest.lastIndexOf(':')
    return if (cut <= 0 || cut == rest.length - 1) null else rest.substring(0, cut) to rest.substring(cut + 1)
}

/**
 * The entries of a headless session's unfinished blocks, in order: a thinking block as thinking, a text block as a live
 * reply. A subagent's block, a block of another kind and an empty block draw nothing.
 */
fun unfinishedEntries(unfinished: List<UnfinishedText>): List<ConvoEntry> =
    unfinished.filter { it.parentToolUseId.isEmpty() && it.text.isNotEmpty() }.mapNotNull { block ->
        val id = "${block.messageId}/${block.index}"
        when (block.kind) {
            THINKING_BLOCK -> ConvoEntry.Thinking(id, block.text)
            TEXT_BLOCK -> ConvoEntry.LiveReply(id, block.text)
            else -> null
        }
    }

/**
 * A message a screen sent: its [text], the [promptId] a session's send was named by ("" when the send named none, as a
 * pane's or a step's does), the [messageId] of the ClientMessage the send went as ("" when it went as none), and the
 * newest item the conversation held when the send began, null when none.
 */
data class SentText(val text: String, val after: ConversationItem?, val promptId: String = "", val messageId: String = "")

/**
 * The sent messages the conversation does not hold yet, in order. A message with a prompt id is held once a prompt item
 * or a queued message carries that id. A message with a message id is held once a prompt item carries that id. A message
 * with neither is held once a prompt with its text, compared trimmed, follows the item its send began after (or any
 * prompt, when that item is no longer held), or once a queued message has its text. A message with an id is text-matched
 * only against the prompts that carry no id. A pane has no queue, so its [queued] is empty.
 */
fun unsentTexts(sent: List<SentText>, items: List<ConversationItem>, queued: List<QueuedItem>): List<SentText> =
    sent.filterNot { entry ->
        if (entry.promptId.isNotEmpty()) {
            items.any { it.kind == "prompt" && it.promptId == entry.promptId } || queued.any { it.promptId == entry.promptId }
        } else {
            (entry.messageId.isNotEmpty() && items.any { it.kind == "prompt" && it.message == entry.messageId }) ||
                heldAfter(entry, items) || queued.any { sameText(it.text, entry.text) }
        }
    }

private fun heldAfter(entry: SentText, items: List<ConversationItem>): Boolean {
    val from = entry.after?.let { items.indexOf(it) } ?: -1
    return items.withIndex().any { (index, item) ->
        index > from && item.kind == "prompt" &&
            (entry.messageId.isEmpty() || item.message.isEmpty()) && sameText(item.text, entry.text)
    }
}

private fun sameText(a: String, b: String): Boolean = a.trim() == b.trim()

// dayOpens is whether the item at index opens a local day: the first item when its day is not the day of now, and any
// other item whose day differs from the item before it. An item with no time, or whose predecessor has none, opens no day.
private fun dayOpens(items: List<ConversationItem>, index: Int, now: Long, zone: ZoneId): Boolean {
    val day = dayOfTime(items[index].time, zone) ?: return false
    if (index == 0) return day != dayAt(now, zone)
    val before = dayOfTime(items[index - 1].time, zone) ?: return false
    return before != day
}

private fun dayAt(seconds: Long, zone: ZoneId): LocalDate = Instant.ofEpochSecond(seconds).atZone(zone).toLocalDate()

// dayOfTime is the local day a time falls on, or null for a time of 0, which is no time.
private fun dayOfTime(seconds: Long, zone: ZoneId): LocalDate? = if (seconds <= 0) null else dayAt(seconds, zone)

/**
 * One key per entry, in order. A key comes from the entry's own content (its time, a hash of its
 * text, its call ids), never its list position, so it holds while the server's window slides. A
 * key that repeats gets an occurrence suffix counted from the oldest entry.
 */
fun entryKeys(entries: List<ConvoEntry>): List<String> {
    val seen = HashMap<String, Int>()
    return entries.map { entry ->
        val base = baseKey(entry)
        val occurrence = seen.getOrDefault(base, 0)
        seen[base] = occurrence + 1
        if (occurrence == 0) base else "$base#$occurrence"
    }
}

private fun baseKey(entry: ConvoEntry): String = when (entry) {
    is ConvoEntry.Prompt -> "prompt:${entry.time}:${entry.text.hashCode()}"
    is ConvoEntry.Event -> "event:${entry.time}:${entry.text.hashCode()}"
    is ConvoEntry.Cron -> "cron:${entry.time}:${entry.text.hashCode()}"
    is ConvoEntry.StepEnd -> "stepend:${entry.time}:${entry.end}:${entry.summary.hashCode()}"
    is ConvoEntry.EpicEvent -> "epicevent:${entry.time}:${entry.kind}:${entry.epic}"
    is ConvoEntry.Created -> "created:${entry.time}:${entry.epic}"
    is ConvoEntry.DesignQuestion -> "design-question:${entry.design}:${entry.question}"
    is ConvoEntry.DesignRecord -> "design-record:${entry.time}:${entry.design}:${entry.what}:${entry.ids.joinToString(",")}"
    is ConvoEntry.DesignRefused -> "design-refused:${entry.callId}"
    is ConvoEntry.Move -> "move:${entry.time}:${entry.event.epic}"
    is ConvoEntry.Brief -> "brief:${entry.time}:${entry.text.hashCode()}"
    is ConvoEntry.Engine -> "engine:${entry.time}:${entry.text.hashCode()}"
    is ConvoEntry.Check -> "check:${entry.time}:${entry.round}:${entry.text.hashCode()}"
    is ConvoEntry.Reply -> "reply:${entry.time}:${entry.text.hashCode()}"
    is ConvoEntry.Tool -> "tool:${entry.call.id}"
    is ConvoEntry.Group -> "group:${entry.calls.first().id}"
    is ConvoEntry.ContractLine -> "contract:${entry.call.id}"
    is ConvoEntry.Compaction -> "compaction:${entry.time}:${entry.trigger}:${entry.tokens}:${entry.text.hashCode()}"
    is ConvoEntry.Notice -> "notice:${entry.time}:${entry.sort}:${entry.text.hashCode()}"
    is ConvoEntry.Task -> "task:${entry.time}:${entry.type}:${entry.subagentType}:${entry.description.hashCode()}:${entry.status}"
    is ConvoEntry.Interrupted -> "interrupted:${entry.time}"
    is ConvoEntry.Blocked -> "blocked:${entry.time}:${entry.tool}:${entry.label.hashCode()}"
    is ConvoEntry.Day -> "day:${entry.seconds}"
    is ConvoEntry.Thinking -> "thinking:${entry.id}"
    is ConvoEntry.LiveReply -> "live:${entry.id}"
    is ConvoEntry.Sending -> "sending:${entry.text.hashCode()}"
}

/**
 * The index of the first entry newer than [seen] (unix seconds), or -1 when none is or [seen] is
 * null. An entry is newer when its time is above zero and above [seen].
 */
fun firstNewerIndex(entries: List<ConvoEntry>, seen: Long?): Int {
    if (seen == null) return -1
    return entries.indexOfFirst { entry ->
        val time = entryTime(entry)
        time > 0 && time > seen
    }
}

/** The time an entry is read by: a call by its own time, a run by its newest call. A day rule has no time of its own. */
internal fun entryTime(entry: ConvoEntry): Long = when (entry) {
    is ConvoEntry.Prompt -> entry.time
    is ConvoEntry.Event -> entry.time
    is ConvoEntry.Cron -> entry.time
    is ConvoEntry.StepEnd -> entry.time
    is ConvoEntry.EpicEvent -> entry.time
    is ConvoEntry.Created -> entry.time
    is ConvoEntry.DesignQuestion -> entry.time
    is ConvoEntry.DesignRecord -> entry.time
    is ConvoEntry.DesignRefused -> entry.time
    is ConvoEntry.Move -> entry.time
    is ConvoEntry.Brief -> entry.time
    is ConvoEntry.Engine -> entry.time
    is ConvoEntry.Check -> entry.time
    is ConvoEntry.Reply -> entry.time
    is ConvoEntry.Tool -> entry.call.time
    is ConvoEntry.Group -> entry.calls.maxOfOrNull { it.time } ?: 0L
    is ConvoEntry.ContractLine -> entry.call.time
    is ConvoEntry.Compaction -> entry.time
    is ConvoEntry.Notice -> entry.time
    is ConvoEntry.Task -> entry.time
    is ConvoEntry.Interrupted -> entry.time
    is ConvoEntry.Blocked -> entry.time
    is ConvoEntry.Day -> 0L
    is ConvoEntry.Thinking -> 0L
    is ConvoEntry.LiveReply -> 0L
    is ConvoEntry.Sending -> 0L
}

/** The tone a contract's transcript line is drawn in. */
enum class ContractLineTone { Attention, Ok, Quiet }

/** A contract's transcript line: its [tone], its [title], and the [rest] of its words after the title. */
data class ContractLineWords(val tone: ContractLineTone, val title: String, val rest: String)

/**
 * The words of the transcript line for contract [id], as the web's ContractBlock says them: waiting, accepted with its
 * clock time in [zone], or set aside. A [contract] the list does not hold, null here, draws its id alone.
 */
fun contractLineWords(id: String, contract: ContractRow?, zone: ZoneId = ZoneId.systemDefault()): ContractLineWords = when {
    contract == null -> ContractLineWords(ContractLineTone.Quiet, id, "")
    contract.state == "proposed" ->
        ContractLineWords(ContractLineTone.Attention, contract.title, " · ${contract.care} care · waits for you")
    contract.state == "accepted" ->
        ContractLineWords(
            ContractLineTone.Ok,
            contract.title,
            " · accepted ${clockOf(contract.changed, zone)} · ${contract.care} care",
        )
    else -> ContractLineWords(ContractLineTone.Quiet, contract.title, " · set aside")
}

// clockOf is a change's time as the clock reads it in the zone given; no time reads as nothing.
private fun clockOf(time: Long, zone: ZoneId): String =
    if (time <= 0) "" else Instant.ofEpochSecond(time).atZone(zone).format(CLOCK_TIME)

private fun outcomesByCallIndex(items: List<ConversationItem>): Map<Int, Outcome> {
    val callIndexById = HashMap<String, Int>()
    val outcomes = HashMap<Int, Outcome>()
    items.forEachIndexed { index, item ->
        when (item.kind) {
            "tool", "question" -> callIndexById[item.id] = index
            "result" -> callIndexById[item.id]?.let { outcomes[it] = Outcome(item.text, item.error, item.added, item.removed, item.time) }
        }
    }
    return outcomes
}

private class Outcome(val text: String, val error: Boolean, val added: Long, val removed: Long, val time: Long)

private fun toolCall(item: ConversationItem, outcome: Outcome?): ToolCall {
    val input = if (item.kind == "question") item.text else item.input
    return ToolCall(
        id = item.id,
        name = item.tool,
        input = input,
        result = outcome?.text,
        error = outcome?.error ?: false,
        time = item.time,
        contract = item.contract,
        added = outcome?.added ?: 0L,
        removed = outcome?.removed ?: 0L,
        command = item.command,
        ended = outcome?.time ?: 0L,
    )
}

/** What a design record's link opens: the design, at the question [anchor] names when it names one, or a contract. */
internal sealed interface RecordLink {
    data class Design(val design: String, val anchor: String = "") : RecordLink

    data class Contract(val id: String) : RecordLink
}

/**
 * How a design record's line reads, as round 8 draws its DesignBlock: its rail's [tone], its [mark], its [label], what was
 * done in a sentence ([text]), what follows it after a middot ([more], "" for nothing), and its link's words ([ref]) and
 * what it opens ([link]).
 */
internal data class RecordLook(
    val tone: BlockTone,
    val mark: Glyph,
    val label: String,
    val text: String,
    val more: String,
    val ref: String,
    val link: RecordLink,
)

private val questionNumberPattern = Regex("""^Q(\d+)$""")
private val sentenceEnd = Regex("""[.!?…]$""")
private val revisedPattern = Regex("""^revised to version (\d+)$""")

// quoted is the owner's words in quotes, or "" for none.
private fun quoted(words: String): String = if (words.isEmpty()) "" else "“$words”"

// sentence ends free words with a full stop, unless they already end a sentence.
private fun sentence(words: String): String = if (sentenceEnd.containsMatchIn(words)) words else "$words."

// answeredHow says how a question was settled, from its design's record, and whether the answer is the owner's: the
// Director deciding for him, the recommendation accepted, his words in the conversation or in the design. A record not
// held, or read before the answer reached it, says nothing, and the answer reads as the owner's.
private fun answeredHow(record: DesignRecordRow?, id: String): Pair<String, Boolean> {
    val number = questionNumberPattern.find(id)?.groupValues?.get(1)?.toLongOrNull()
    val question = number?.let { n -> record?.stage?.questions?.firstOrNull { it.id == n } }
    if (question == null || question.answered == 0L) return "" to true
    val maker = question.maker
    return when {
        maker != null && maker.kind == "conversation" ->
            (if (maker.reason.isEmpty()) "the Director settled it for you" else "the Director settled it: ${maker.reason}") to false
        question.accepted -> "you accepted the recommendation" to true
        maker != null && maker.kind == "owner_conversation" ->
            "from your answer: ${quoted(maker.quote.ifEmpty { question.answer })}" to true
        else -> "from your answer in the design" to true
    }
}

// verdictToneOf is the tone a steelman pass's return draws in, by its verdict: attention when it needs the owner's decision,
// bad when it is blocked, and the engine's otherwise.
private fun verdictToneOf(verdict: String): BlockTone = when (verdict) {
    "NEEDS_DECISION" -> BlockTone.Attention
    BLOCKED_VERDICT -> BlockTone.Bad
    else -> BlockTone.Engine
}

// isSplit says whether an ordering record is its design's split into contracts: the first ordered line of the held
// record's log, logged at the record's time with its ids.
private fun isSplit(entry: ConvoEntry.DesignRecord, record: DesignRecordRow?): Boolean {
    val first = record?.log?.firstOrNull { it.what == "ordered" } ?: return false
    return first.time == entry.time && first.ids == entry.ids
}

/**
 * How a design record's line reads, from what was done, the ids it touched, its words, and its design's [record] where
 * that says more: how a question was settled, an approach's name, a pass's kind and verdict, a finding's disposition, the
 * contracts an ordering split the design into. A record of a what it does not know reads its what and ids, with its words
 * after them. As the web's recordLook reads it.
 */
internal fun designRecordLook(entry: ConvoEntry.DesignRecord, record: DesignRecordRow?): RecordLook {
    val design = entry.design
    val ids = entry.ids
    val id = ids.firstOrNull().orEmpty()
    val words = entry.words
    val toDesign = RecordLink.Design(design)
    val contract = RecordLink.Contract(id)
    val slug = contractSlug(id)
    fun look(tone: BlockTone, mark: Glyph, label: String, text: String, more: String = "", link: RecordLink = toDesign) =
        RecordLook(tone, mark, label, text, more, refOf(link), link)
    return when (entry.what) {
        "answered" -> {
            val (how, yours) = answeredHow(record, id)
            val text = sentence("$id settled: $words")
            val link = RecordLink.Design(design, id)
            if (yours) {
                look(BlockTone.You, Glyph.PERSON, "Answered", text, how, link)
            } else {
                look(BlockTone.Engine, Glyph.AGENT, "Answered", text, how, link)
            }
        }
        "approach recorded" -> look(BlockTone.Engine, Glyph.DESIGN, "Design", sentence("Weighed an approach: $words"))
        "approach chosen" -> {
            val name = id.toLongOrNull()?.let { seq -> record?.approaches?.firstOrNull { it.seq == seq }?.name }.orEmpty()
            val text = if (name.isEmpty()) "The approach is chosen." else sentence("The approach is yours: $name")
            look(BlockTone.You, Glyph.PERSON, "Recorded", text, quoted(words))
        }
        "research started" -> look(BlockTone.Engine, Glyph.DESIGN, "Design", "A scout is out.", words)
        "reproduce started" -> look(BlockTone.Engine, Glyph.DESIGN, "Design", "A reproduction is running.", words)
        "steelman started" -> {
            val pass = when (record?.stage?.steps?.firstOrNull { it.step == id }?.kind) {
                "closure" -> "Closure"
                "discovery" -> "Discovery"
                else -> "A pass"
            }
            look(BlockTone.Engine, Glyph.STEEL, "Steelman", "$pass started.", words)
        }
        "closure skipped" -> look(BlockTone.Engine, Glyph.STEEL, "Steelman", "Closure skipped.", words)
        "disposed" -> {
            val disposition = record?.stage?.ledger?.firstOrNull { it.id == id }?.disposition.orEmpty()
            val text = if (disposition.isEmpty()) "$id disposed." else "$id $disposition."
            look(BlockTone.Engine, Glyph.STEEL, "Steelman", text, words)
        }
        "delegated" ->
            look(BlockTone.Engine, Glyph.AGENT, "Delegated", "You handed this design’s decisions to the Director.", quoted(words))
        "kept" -> look(BlockTone.You, Glyph.PERSON, "Recorded", "Kept $id.", quoted(words))
        "struck" -> look(BlockTone.You, Glyph.PERSON, "Recorded", "Struck ${ids.joinToString(", ")}.", quoted(words))
        "drafted" -> look(BlockTone.Engine, Glyph.DOC, "Design", "Drafted $slug.", words, contract)
        "proposed" -> look(BlockTone.Attention, Glyph.DOC, "Design", "Proposed $slug.", words, contract)
        "refused" -> look(BlockTone.Bad, Glyph.CROSS, "Design", "$slug was refused by the checks.", words, contract)
        "accepted" -> look(BlockTone.Ok, Glyph.CHECK, "Design", "Accepted $slug.", quoted(words), contract)
        "set aside" -> look(BlockTone.Quiet, Glyph.ARCHIVE, "Design", "Set $slug aside.", quoted(words), contract)
        "reopened" -> look(BlockTone.Engine, Glyph.DOC, "Design", "Reopened $slug.", quoted(words), contract)
        "row written" -> look(BlockTone.Engine, Glyph.DOC, "Recorded", "Wrote $id.", words)
        "row removed" -> look(BlockTone.Engine, Glyph.DOC, "Recorded", "Removed $id.", words)
        "continued" -> look(BlockTone.Engine, Glyph.DESIGN, "Design", "This conversation works the design now.")
        "created" -> look(BlockTone.Engine, Glyph.DESIGN, "Design", "Started a design from this conversation.")
        "idea written" -> look(BlockTone.Quiet, Glyph.DESIGN, "Design", "The Director rewrote what you asked for.", words)
        "ordered" -> if (isSplit(entry, record)) {
            val names = record?.design?.contracts.orEmpty().map { contractSlug(it.id) }
            look(BlockTone.Engine, Glyph.DESIGN, "Design", "Split into ${names.size} contracts.", names.joinToString(" · "))
        } else {
            val afters = ids.drop(1).map(::contractSlug)
            val text = if (afters.isEmpty()) "Ordered $slug." else "Ordered $slug after ${afters.joinToString(" and ")}."
            look(BlockTone.Engine, Glyph.DESIGN, "Design", text, link = contract)
        }
        "unordered" -> {
            val afters = ids.drop(1).map(::contractSlug)
            look(BlockTone.Engine, Glyph.DESIGN, "Design", "$slug no longer starts after ${afters.joinToString(" and ")}.", link = contract)
        }
        "research returned" -> look(BlockTone.Quiet, Glyph.DESIGN, "Design", "The scout came back.", words)
        "reproduce returned" -> look(BlockTone.Quiet, Glyph.DESIGN, "Design", "The reproduction came back.", words)
        "discovery returned", "closure returned" -> {
            val pass = if (entry.what == "closure returned") "Closure" else "Discovery"
            val verdict = record?.stage?.steps?.firstOrNull { it.step == id }?.verdict.orEmpty()
            val text = if (verdict.isEmpty()) "$pass returned." else "$pass returned: ${verdictWord(verdict)}."
            look(verdictToneOf(verdict), Glyph.STEEL, "Steelman", text, words)
        }
        "research ended" -> look(BlockTone.Bad, Glyph.CROSS, "Design", "The scout ended without a return.", words)
        "reproduce ended" -> look(BlockTone.Bad, Glyph.CROSS, "Design", "The reproduction ended without a return.", words)
        "discovery ended" -> look(BlockTone.Bad, Glyph.CROSS, "Steelman", "Discovery ended without a return.", words)
        "closure ended" -> look(BlockTone.Bad, Glyph.CROSS, "Steelman", "Closure ended without a return.", words)
        else -> {
            val revised = revisedPattern.find(entry.what)?.groupValues?.get(1)
            if (revised != null) {
                look(BlockTone.Engine, Glyph.DOC, "Recorded", "$slug is now v$revised.", words, contract)
            } else {
                val text = (listOf(entry.what) + ids).filter { it.isNotEmpty() }.joinToString(" · ")
                look(BlockTone.Engine, Glyph.DESIGN, "Design", text, words)
            }
        }
    }
}

/**
 * The line a refused write to [design] draws after its call: the bad tone and its cross, and the sentence that this
 * conversation cannot change the design, with the design's short name as its link.
 */
internal fun refusedLook(design: String): RecordLook = RecordLook(
    tone = BlockTone.Bad,
    mark = Glyph.CROSS,
    label = "Design",
    text = "This conversation cannot change ${contractSlug(design)}: another conversation works it.",
    more = "",
    ref = contractSlug(design),
    link = RecordLink.Design(design),
)

// refOf is a link's words: a contract's slug, a question's id, or the design's short name.
private fun refOf(link: RecordLink): String = when (link) {
    is RecordLink.Contract -> contractSlug(link.id)
    is RecordLink.Design -> link.anchor.ifEmpty { contractSlug(link.design) }
}

/**
 * The name of the step [step] when a design's record among [records] holds it: its kind, then the first line of what it
 * looked into after a middot, as round 8 names a research step's end ("research · How many tables change?"). A pass of
 * the steelman, whose subject is its design, is named by its kind. Null when no record holds the step.
 */
internal fun designStepNameOf(step: String, records: Collection<DesignRecordRow>): String? {
    if (step.isEmpty()) return null
    for (record in records) {
        val held = record.stage?.steps?.firstOrNull { it.step == step } ?: continue
        val subject = if (held.subject == record.design.id) "" else held.subject
        return listOf(held.kind, subject.lineSequence().first()).filter { it.isNotEmpty() }.joinToString(" · ")
    }
    return null
}

// startedStepPattern matches the step a stage call's result names first: serve answers design_research, design_reproduce
// and design_steelman with the step it started as JSON, {"step":{"step":"‹id›",…},…}.
private val startedStepPattern = Regex(""""step"\s*:\s*\{\s*"step"\s*:\s*"([^"\\]+)"""")

/** The id of the step a design's tool call started, read from its [result], or "" for a result that names none. */
internal fun startedStepOf(result: String): String = startedStepPattern.find(result)?.groupValues?.get(1).orEmpty()
