package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ConversationItem
import io.github.joshsymonds.orrery.api.QueuedItem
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

    /** The end of a [step] this conversation started: the [agent] that ran it, how it [end]ed and its [summary]. */
    data class StepEnd(
        val step: String,
        val agent: String,
        val end: String,
        val summary: String,
        val time: Long = 0L,
        val promptId: String = "",
    ) : ConvoEntry

    /** A prompt the engine sent, folded to a line named by its first line. */
    data class Engine(val text: String, val time: Long = 0L, val promptId: String = "") : ConvoEntry

    /** The session's answer as Markdown. */
    data class Reply(val text: String, val time: Long = 0L, val promptId: String = "") : ConvoEntry

    /** A tool call on its own line. */
    data class Tool(val call: ToolCall) : ConvoEntry

    /** Three or more tool calls in a row, drawn as one run line. */
    data class Group(val calls: List<ToolCall>, val title: String = "", val live: Boolean = false) : ConvoEntry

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

private const val STEP_PREFIX = "step:"
private const val STEP_KIND = "step_end"
private const val MORE_PREFIX = "More: "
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

// blockPattern matches an event block as store.CallerEventBlock writes it: the opening tag with its kind and id first and
// any further attributes after them, the body on lines of its own, and the closing tag.
private val blockPattern = Regex(
    """<orrery-event kind="([^"]*)" id="([^"]*)"((?: [a-z_]+="[^"]*")*)>\n([\s\S]*)\n</orrery-event>""",
)
private val attributePattern = Regex(""" ([a-z_]+)="([^"]*)"""")
private val entityPattern = Regex("""&(amp|lt|gt|quot);""")
private val entities = mapOf("amp" to "&", "lt" to "<", "gt" to ">", "quot" to "\"")

private fun unescape(text: String): String = entityPattern.replace(text) { entities.getValue(it.groupValues[1]) }

// stepEndOf reads an event prompt as a step's end: a step_end block whose id is step:<id>, with end and status attributes.
// Null for any other event.
private fun stepEndOf(item: ConversationItem): ConvoEntry.StepEnd? {
    val match = blockPattern.matchEntire(item.text.trim()) ?: return null
    val (kind, id, further, body) = match.destructured
    if (kind != STEP_KIND || !id.startsWith(STEP_PREFIX)) return null
    val attributes = attributePattern.findAll(further).associate { it.groupValues[1] to unescape(it.groupValues[2]) }
    val end = attributes["end"] ?: return null
    if ("status" !in attributes) return null
    val step = unescape(id).removePrefix(STEP_PREFIX)
    return ConvoEntry.StepEnd(step, attributes["agent"].orEmpty(), end, briefOf(unescape(body)), item.time, item.promptId)
}

// briefOf is a step's brief from its body: the body's lines, without a last line that starts with More:, which points the
// caller to the full return.
private fun briefOf(body: String): String {
    val lines = body.split("\n")
    return (if (lines.last().startsWith(MORE_PREFIX)) lines.dropLast(1) else lines).joinToString("\n")
}

/**
 * Folds the server's conversation items, oldest first, into the entries the transcript draws, by the kind-to-shape table:
 * a prompt by its sender, a step's end by its event block, a call as a line, a run of three or more calls as one run line, and
 * the rules a change of local day, an interruption and a compaction draw, and a blocked turn draws its one line. A
 * sub-agent's own tool lines, the items with a parent, draw nothing here: they belong to the running sub-agent, whose
 * running sheet lists them. A `result` fills in the earlier call with the same id and is otherwise dropped. Labelled and
 * live runs group from the first call. Other runs of three or more calls, with
 * only results and notices between them, become one group, and the notices that fell inside the run follow the group. A
 * shorter run keeps its calls and notices in their own order. A day rule is drawn before an item whose local day, in
 * [zone], differs from the item before it, and before the first item when its day is not the day of [now] (unix seconds,
 * the caller's clock). Any kind not named draws nothing, and so does a prompt from a sender not named.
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
        if (item.kind in DAY_KINDS && dayOpens(items, index, now, zone)) {
            finish()
            entries.add(ConvoEntry.Day(item.time))
        }
        when (item.kind) {
            "tool", "question" -> {
                if (run.isEmpty() && entries.lastOrNull() is ConvoEntry.Reply && item.kind == "tool") {
                    note = items.getOrNull(index - 1)?.let { activityParts(it.kind, it.text) }
                }
                run.add(ConvoEntry.Tool(toolCall(item, outcomes[index])))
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
    "reply" -> ConvoEntry.Reply(item.text, item.time, item.promptId)
    "compaction" -> ConvoEntry.Compaction(item.trigger, item.tokens, item.text, item.time)
    "interrupted" -> ConvoEntry.Interrupted(item.time)
    "agent_finished" -> ConvoEntry.Task("agent", item.tool, item.text, item.notice.ifEmpty { "done" }, item.time)
    "blocked" -> ConvoEntry.Blocked(item.tool, item.input, item.seconds, item.blockedSeconds, item.time)
    else -> null
}

// promptEntry is a prompt's entry by its sender: the owner's or one with no sender, the engine's, a cron, or an event,
// which is a step's end when its block says so. A prompt of any other sender is no entry.
private fun promptEntry(item: ConversationItem): ConvoEntry? = when (item.sender) {
    "owner", "" -> ConvoEntry.Prompt(item.text, item.time, item.promptId, phone = item.client == PHONE_CLIENT)
    "engine" -> ConvoEntry.Engine(item.text, item.time, item.promptId)
    "cron" -> ConvoEntry.Cron(item.text, item.time, item.promptId)
    "event" -> stepEndOf(item) ?: ConvoEntry.Event(item.text, item.time, item.promptId)
    else -> null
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
 * pane's does), the [messageId] of the ClientMessage the send went as ("" when it went as none), and the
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
    is ConvoEntry.StepEnd -> "stepend:${entry.time}:${entry.step}:${entry.end}"
    is ConvoEntry.Engine -> "engine:${entry.time}:${entry.text.hashCode()}"
    is ConvoEntry.Reply -> "reply:${entry.time}:${entry.text.hashCode()}"
    is ConvoEntry.Tool -> "tool:${entry.call.id}"
    is ConvoEntry.Group -> "group:${entry.calls.first().id}"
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
    is ConvoEntry.Engine -> entry.time
    is ConvoEntry.Reply -> entry.time
    is ConvoEntry.Tool -> entry.call.time
    is ConvoEntry.Group -> entry.calls.maxOfOrNull { it.time } ?: 0L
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
        added = outcome?.added ?: 0L,
        removed = outcome?.removed ?: 0L,
        command = item.command,
        ended = outcome?.time ?: 0L,
    )
}
