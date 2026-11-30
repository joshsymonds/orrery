package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractDecisionRow
import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractLengthRow
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRefusalRow
import io.github.joshsymonds.orrery.api.ContractRowWriteRow
import io.github.joshsymonds.orrery.api.ContractStateRow
import io.github.joshsymonds.orrery.api.ContractVersionRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDelegationRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import java.time.Instant
import java.time.ZoneId

// The rules and words a contract shares across its page, its band, its accept bar and the dock: what is left to settle,
// when Accept is offered, the record line and who made each change, the length meter, where each contract of a design
// stands, what a contract starts after, the rating tones and the About message. The web's contracts.ts says the same
// words, so both clients show one contract the same way.

/** The row an About concerns: its [id], the row's name across its design ("office-alerts R4"), and the [text] it shows. */
data class RowAbout(val id: String, val text: String)

/** A row's name across its design: its contract's short name, then its id, as "office-alerts R4". */
fun rowName(contractId: String, row: String): String = "${contractSlug(contractId)} $row"

/** A contract's id past its last slash: "tidepool/tide-alerts" is "tide-alerts". A design's short name is read the same way. */
fun contractSlug(id: String): String = id.substringAfterLast('/')

/** The last of a record's versions, which come oldest first. */
fun newestVersion(record: ContractRecordRow): ContractVersionRow? = record.versions.lastOrNull()

/** The row of every open decision that names one. */
fun concernedRows(decisions: List<ContractDecisionRow>): Set<String> =
    decisions.filter { it.answer.isEmpty() && it.row.isNotEmpty() }.map { it.row }.toSet()

// The kinds of what is left, as Contracts.Get names them.
private const val LEFT_QUESTION = "question"
private const val LEFT_DECISION = "decision"
private const val LEFT_ADDITION = "addition"
private const val LEFT_REFUSED = "refused"
private const val LEFT_REVISING = "revising"
private const val LEFT_NOT_SHOWN = "not_shown"

/**
 * What a contract still asks before it can be accepted, from its Get's left, grouped: the [decisions] it carries (the
 * design's questions and its own decisions) and the [additions] not yet kept or struck, each by id; the release steps not
 * yet shown, [unshown], by the ids the server names them by (S1…Sn); whether a working copy is being written, [revising];
 * and the fields of a [refused] write.
 */
data class ContractLeft(
    val decisions: List<String>,
    val additions: List<String>,
    val unshown: List<String>,
    val revising: Boolean,
    val refused: List<String>,
)

/** Groups a Get's [left], in the order the server gives each kind. */
fun leftOf(left: List<ContractLeftRow>): ContractLeft {
    fun of(vararg kinds: String): List<String> = left.filter { it.kind in kinds }.map { it.ref }
    return ContractLeft(
        decisions = of(LEFT_QUESTION, LEFT_DECISION),
        additions = of(LEFT_ADDITION),
        unshown = of(LEFT_NOT_SHOWN),
        revising = left.any { it.kind == LEFT_REVISING },
        refused = of(LEFT_REFUSED),
    )
}

/** A count in words: "1 decision" or "2 decisions". */
private fun counted(count: Int, one: String, many: String): String = "$count ${if (count == 1) one else many}"

/**
 * Each thing left, as the accept bar lists it: the decisions and the added rows with their ids, then the irreversible
 * section to read, then a working copy being written and a refused write. A contract with nothing left has no words.
 */
fun leftWords(left: ContractLeft): List<String> = buildList {
    if (left.decisions.isNotEmpty()) {
        add("${counted(left.decisions.size, "decision", "decisions")} (${left.decisions.joinToString(", ")})")
    }
    if (left.additions.isNotEmpty()) {
        add("${counted(left.additions.size, "added row", "added rows")} (${left.additions.joinToString(", ")})")
    }
    if (left.unshown.isNotEmpty()) add("read “can’t be undone”")
    if (left.revising) add("the version being written")
    if (left.refused.isNotEmpty()) add("the refused ${left.refused.joinToString(", ")}")
}

/** The bar's sentence for the things left: how many, each, and that each can be said in the conversation. */
fun leftSentence(words: List<String>): String =
    "${words.size} left: ${words.joinToString("; ")}. Each can be said in the conversation."

/**
 * Whether Accept is offered for the version [drawn]: the contract is proposed, the drawn version is the newest, nothing
 * is left to settle by its Get, and nothing is being sent. What is left is the server's, so an open decision, a carried
 * question, an addition neither kept nor struck, an unshown release step, a working copy and a refused write each keep
 * Accept closed. A send that failed opens nothing.
 */
fun acceptable(record: ContractRecordRow, drawn: Long, sending: Boolean): Boolean {
    val newest = newestVersion(record) ?: return false
    if (sending || record.contract.state != "proposed" || newest.version != drawn) return false
    return record.stage.left.isEmpty()
}

/** What the Accept press does after its re-read: send the Accept, or redraw the newer answer instead. */
sealed interface AcceptStep {
    data object Send : AcceptStep

    data class Redraw(val record: ContractRecordRow) : AcceptStep
}

/** Sends the Accept only while the contract is still proposed at the version [drawn]. */
fun acceptStep(drawn: Long, reread: ContractRecordRow): AcceptStep {
    val contract = reread.contract
    return if (contract.state == "proposed" && contract.version == drawn) AcceptStep.Send else AcceptStep.Redraw(reread)
}

/**
 * The refusals the newest version has not answered: those of a version newer than the newest stored one, oldest first. A
 * contract with no version yet has every refusal unanswered.
 */
fun refusalsOf(record: ContractRecordRow): List<ContractRefusalRow> {
    val newest = newestVersion(record)?.version ?: 0L
    return record.stage.refusals.filter { it.version > newest }
}

/** The steelman pass that read a version: closure, discovery, a pass the design's record does not name, or none. */
enum class Pass { CLOSURE, DISCOVERY, A_PASS, NONE }

/**
 * The steelman pass that read a version, from the ids of the steps that read it, [readBy], and the design's [steps]:
 * closure when a closure step read it, else discovery, else a pass when a step the steps do not name read it, else none.
 */
fun passOf(readBy: List<String>, steps: List<DesignStepRow>): Pass {
    val kinds = readBy.map { id -> steps.firstOrNull { it.step == id }?.kind.orEmpty() }
    return when {
        "closure" in kinds -> Pass.CLOSURE
        "discovery" in kinds -> Pass.DISCOVERY
        readBy.isNotEmpty() -> Pass.A_PASS
        else -> Pass.NONE
    }
}

/** The versions table's steelman words for a pass: which pass read the version, or that none did. */
fun passWords(pass: Pass): String = when (pass) {
    Pass.CLOSURE -> "read by closure"
    Pass.DISCOVERY -> "read by discovery"
    Pass.A_PASS -> "read by a steelman pass"
    Pass.NONE -> "no pass read it"
}

/** A change's time as the clock reads it in [zone]: no time reads as nothing. */
internal fun contractClock(time: Long, zone: ZoneId): String =
    if (time <= 0L) "" else Instant.ofEpochSecond(time).atZone(zone).format(CLOCK_TIME)

/** The last change of [states], oldest first, to [state]. */
private fun lastChange(states: List<ContractStateRow>, state: String): ContractStateRow? = states.lastOrNull { it.state == state }

/** A contract's reopen: the set-aside it reopened, and the reopen itself. */
data class Reopened(val aside: ContractStateRow, val reopen: ContractStateRow)

/**
 * The reopen that the contract's last state change is, with the set-aside it reopened: a proposed change that follows a
 * set-aside, made after the newest version was stored. A contract whose last change is anything else, or that a newer
 * version has proposed again since, was not just reopened.
 */
fun reopenedOf(record: ContractRecordRow): Reopened? {
    val newest = newestVersion(record) ?: return null
    val reopen = record.states.lastOrNull() ?: return null
    val aside = record.states.getOrNull(record.states.size - 2) ?: return null
    if (reopen.state != "proposed" || aside.state != "set_aside" || reopen.time < newest.time) return null
    return Reopened(aside, reopen)
}

/**
 * The decision line's record words. Proposed: the version and when, then the steelman pass that read it before it was
 * proposed ("v1 · proposed 15:03, after the steelman’s closure"), or that none read it ("v2 · proposed 15:07 · no
 * steelman pass read v2"); just reopened: when it was set aside and reopened. Accepted or set aside: the version and when.
 * Not proposed yet, with a refusal: when the checks refused it.
 */
fun recordWords(record: ContractRecordRow, steps: List<DesignStepRow>, zone: ZoneId = ZoneId.systemDefault()): String {
    val newest = newestVersion(record)
    if (newest == null) {
        val refused = record.stage.refusals.lastOrNull() ?: return "not proposed yet"
        return "not proposed · refused ${contractClock(refused.time, zone)}"
    }
    val state = record.contract.state
    if (state == "accepted" || state == "set_aside") {
        val verb = if (state == "accepted") "accepted" else "set aside"
        val change = lastChange(record.states, state) ?: return "v${newest.version} · $verb"
        return "v${change.version} · $verb ${contractClock(change.time, zone)}"
    }
    reopenedOf(record)?.let { reopened ->
        return "v${newest.version} · set aside ${contractClock(reopened.aside.time, zone)} · " +
            "reopened ${contractClock(reopened.reopen.time, zone)}"
    }
    val proposed = "v${newest.version} · proposed ${contractClock(newest.time, zone)}"
    return when (passOf(newest.readBy, steps)) {
        Pass.NONE -> "$proposed · no steelman pass read v${newest.version}"
        Pass.A_PASS -> "$proposed, after a steelman pass"
        Pass.CLOSURE -> "$proposed, after the steelman’s closure"
        Pass.DISCOVERY -> "$proposed, after the steelman’s discovery"
    }
}

/** Who made a change of a contract: you, or the Director, the three makers' two names on a contract. */
enum class Who { YOU, DIRECTOR }

/**
 * Who made a change of a contract and the evidence it rests on, as the page draws it (O.by in design.js): [who]; the
 * [verb]; when, [at]; [where], for a change you made in the conversation; and the [words], yours quoted, or the
 * Director's reason with the words of yours it decided under. [via] is where the change was made, as the accept bar says
 * it: "the app", "the conversation", or none for the Director's.
 */
data class ByMark(
    val who: Who,
    val verb: String,
    val at: String,
    val where: String,
    val words: String,
    val via: String,
)

/**
 * When the owner gave the words a decision made for him rests on: the time of the design's delegation whose message holds
 * them, or "" when no delegation the design holds does.
 */
private fun delegationTime(words: String, delegations: List<DesignDelegationRow>, zone: ZoneId): String {
    val delegation = delegations.firstOrNull { words.isNotEmpty() && it.message.contains(words) } ?: return ""
    return contractClock(delegation.time, zone)
}

/**
 * What the Director says for a change it made for the owner: that it was for him, under which of his words and when he
 * gave them, then its reason.
 */
private fun directorWords(maker: RecordMakerRow, delegations: List<DesignDelegationRow>, zone: ZoneId): String {
    val time = delegationTime(maker.delegation, delegations, zone)
    val under = if (maker.delegation.isEmpty()) {
        "for you"
    } else {
        "for you, under your words${if (time.isEmpty()) "" else " of $time"}: “${maker.delegation}”"
    }
    if (maker.reason.isEmpty()) return under
    // A quote that ends its own sentence needs no stop after it before the reason.
    val ended = maker.delegation.lastOrNull()?.let { it in ".!?" } == true
    return if (ended) "$under ${maker.reason}" else "$under. ${maker.reason}"
}

/**
 * Who made a change, from its [maker]: you in the app, you in the conversation with the words you said there, or the
 * Director for you, with its reason and your words of delegation. A change recorded with no maker reads from whether the
 * [owner] made it: the owner is you in the app, and anything else is the Director, never "the session" or orreryd.
 */
private fun markOf(
    maker: RecordMakerRow?,
    owner: Boolean,
    time: Long,
    words: String,
    verb: String,
    delegations: List<DesignDelegationRow>,
    zone: ZoneId,
): ByMark {
    val at = contractClock(time, zone)
    return when (maker?.kind ?: if (owner) "owner_serve" else "conversation") {
        "owner_serve" -> ByMark(Who.YOU, verb, at, where = "", words = words, via = "the app")
        "owner_conversation" -> ByMark(
            Who.YOU,
            verb,
            at,
            where = "in the conversation",
            words = maker?.quote?.takeIf { it.isNotEmpty() } ?: words,
            via = "the conversation",
        )
        else -> ByMark(
            Who.DIRECTOR,
            verb,
            at,
            where = "",
            words = if (maker == null) words else directorWords(maker, delegations, zone),
            via = "",
        )
    }
}

/** Who made a state [change] of a contract, from its maker, with the words it was made with. */
fun byMarkOf(
    change: ContractStateRow,
    verb: String,
    delegations: List<DesignDelegationRow>,
    zone: ZoneId = ZoneId.systemDefault(),
): ByMark = markOf(change.maker, change.by == "owner", change.time, change.words, verb, delegations, zone)

/**
 * Who made a [write] to a row, a keep or a strike of an addition, from its maker, with its words. A write with no maker is
 * the writing session's own, the Director's.
 */
fun writeMark(
    write: ContractRowWriteRow,
    verb: String,
    delegations: List<DesignDelegationRow>,
    zone: ZoneId = ZoneId.systemDefault(),
): ByMark = markOf(write.maker, owner = false, write.time, write.words, verb, delegations, zone)

/** The by-mark of the last change of [record] to [state], or null when it has none. */
fun changeMark(
    record: ContractRecordRow,
    state: String,
    verb: String,
    delegations: List<DesignDelegationRow>,
    zone: ZoneId = ZoneId.systemDefault(),
): ByMark? = lastChange(record.states, state)?.let { byMarkOf(it, verb, delegations, zone) }

/** The tone a rating takes: limited is plain, serious live and severe bad. */
fun ratingTone(rating: String): ChipTone = when (rating) {
    "severe" -> ChipTone.Bad
    "serious" -> ChipTone.Live
    else -> ChipTone.Neutral
}

/** How long a contract is, as its meter words it: ok below the warning, warn from it, and crit from the strong count. */
internal enum class LengthLevel { OK, WARN, CRIT }

/**
 * A contract's length as the decision line's meter draws it: its [value] ("31 lines · long"), its [level], the [percent]
 * its bar is filled to, and the [title] that says what is counted and that length never refuses.
 */
internal data class LengthStat(val value: String, val level: LengthLevel, val percent: Int, val title: String)

/**
 * A contract's length as the meter draws it, from the length its Get carries: its lines, with "long" from the warning and
 * "very long" from the strong one; the bar full past the strong warning by as much again as the warning is below it, so a
 * contract at the strong warning fills most of the bar and one past it fills the rest.
 */
internal fun lengthStatOf(length: ContractLengthRow): LengthStat {
    val level = when {
        length.lines >= length.strong -> LengthLevel.CRIT
        length.lines >= length.warn -> LengthLevel.WARN
        else -> LengthLevel.OK
    }
    val words = when (level) {
        LengthLevel.CRIT -> " · very long"
        LengthLevel.WARN -> " · long"
        LengthLevel.OK -> ""
    }
    val full = length.strong + (length.strong - length.warn)
    val percent = if (full > 0) minOf(100L, Math.round(100.0 * length.lines / full)).toInt() else 0
    return LengthStat(
        value = "${length.lines} lines$words",
        level = level,
        percent = percent,
        title = "${length.lines} lines of rows and prose above the checks. " +
            "Long from ${length.warn}, very long from ${length.strong}; never refused.",
    )
}

/** The message sent with a row's About: the row's name and text, then the draft. */
fun aboutMessage(id: String, text: String, draft: String): String = "About $id: $text\n\n$draft"

/** Where a contract of a design stands, in the band's short words, and its tone. */
data class ChipState(val word: String, val tone: ChipTone)

// The phases an epic ends in having shipped, and those it ends in without shipping.
private val SHIPPED_PHASES = setOf("released", "done", "closed_shipped")
private val LOST_PHASES = setOf("ended_with_gaps", "closed_abandoned", "closed_superseded")

/** The small counts a band chip says in words. */
private val NUMBER_WORDS = listOf("no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine")

/** A small count in words, or its figure past nine. */
internal fun numberWord(count: Int): String = NUMBER_WORDS.getOrNull(count) ?: count.toString()

/** The contracts of [design] that [contract] starts after, by the ids its after names, in its order. */
private fun predecessorsOf(contract: DesignContractRow, design: DesignRow): List<DesignContractRow> =
    contract.after.flatMap { id -> design.contracts.filter { it.id == id } }

/** Whether a contract will not ship: set aside, or its epic ended without shipping. */
private fun lost(contract: DesignContractRow): Boolean = contract.state == "set_aside" || contract.epicPhase in LOST_PHASES

/**
 * Where an accepted contract's epic stands, by its phase: waiting its turn after the contracts it starts after, or unable
 * to start when one of them will not ship; building; releasing; released; ended with gaps; stopped.
 */
private fun epicState(contract: DesignContractRow, design: DesignRow): ChipState {
    val phase = contract.epicPhase
    if (phase == "held") {
        val before = predecessorsOf(contract, design)
        if (before.any(::lost)) return ChipState("cannot start", ChipTone.Attention)
        val waiting = before.filter { it.epicPhase !in SHIPPED_PHASES }
        return when {
            waiting.size == 1 -> ChipState("waits for ${contractSlug(waiting.single().id)}", ChipTone.Neutral)
            waiting.size > 1 -> ChipState("waits for ${numberWord(waiting.size)}", ChipTone.Neutral)
            else -> ChipState("waits its turn", ChipTone.Neutral)
        }
    }
    return when (phase) {
        in SHIPPED_PHASES -> ChipState("released", ChipTone.Ok)
        "ended_with_gaps" -> ChipState("ended with gaps", ChipTone.Attention)
        "stopped", "closed_abandoned", "closed_superseded" -> ChipState("stopped", ChipTone.Neutral)
        "clean", "releasing" -> ChipState("releasing", ChipTone.Engine)
        else -> ChipState("building", ChipTone.Live)
    }
}

/**
 * Where a proposed contract stands, from its own Get when one was read: refused by the checks while a refusal is
 * unanswered, being revised while a working copy is written, "proposed · nothing left" when nothing is left to settle, and
 * proposed otherwise or with no Get.
 */
fun proposedState(record: ContractRecordRow?): ChipState = when {
    record == null -> ChipState("proposed", ChipTone.Attention)
    refusalsOf(record).isNotEmpty() -> ChipState("refused by the checks", ChipTone.Bad)
    record.stage.working != null -> ChipState("being revised", ChipTone.Live)
    record.stage.left.isEmpty() -> ChipState("proposed · nothing left", ChipTone.Attention)
    else -> ChipState("proposed", ChipTone.Attention)
}

/**
 * Where a contract of [design] stands, as its band chip says it: proposed, from its Get when one was read; set aside;
 * accepted with no epic yet; or its epic's state once it has one.
 */
fun chipStateOf(contract: DesignContractRow, design: DesignRow, record: ContractRecordRow?): ChipState = when (contract.state) {
    "set_aside" -> ChipState("set aside", ChipTone.Neutral)
    "accepted" -> if (contract.epicPhase.isEmpty()) ChipState("accepted", ChipTone.Ok) else epicState(contract, design)
    else -> proposedState(record)
}

/** A design's contracts in their start order, by position. */
fun inStartOrder(design: DesignRow): List<DesignContractRow> = design.contracts.sortedBy { it.position }

/**
 * One contract another starts after: its [id], its short [name], and whether the wait is [met] (its epic shipped) or
 * [broken] (it will not ship).
 */
data class AfterChip(val id: String, val name: String, val met: Boolean, val broken: Boolean)

/**
 * What [contract] of [design] starts after, as chips in its after's order. A contract the design does not hold is named
 * by its id, neither met nor broken.
 */
fun afterChipsOf(contract: DesignContractRow, design: DesignRow): List<AfterChip> = contract.after.map { id ->
    val predecessor = design.contracts.firstOrNull { it.id == id }
    AfterChip(
        id = id,
        name = contractSlug(id),
        met = predecessor != null && predecessor.epicPhase in SHIPPED_PHASES,
        broken = predecessor != null && lost(predecessor),
    )
}

private const val ASIDE_LEAD = "Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again."

/** "a", "a and b", "a, b and c". */
internal fun listWords(names: List<String>): String = when (names.size) {
    0 -> ""
    1 -> names.single()
    else -> "${names.dropLast(1).joinToString(", ")} and ${names.last()}"
}

/**
 * What setting the contract [id] aside does, as its sheet says it: nothing is built from it and it keeps its versions,
 * then what follows for the [design]'s contracts that start after it, or that none does.
 */
fun asideSentence(id: String, design: DesignRow?): String {
    if (design == null) return ASIDE_LEAD
    val others = design.contracts.filter { it.id != id && it.state != "set_aside" }
    val after = others.filter { id in it.after }.map { contractSlug(it.id) }
    if (after.isEmpty()) {
        if (others.isEmpty()) return ASIDE_LEAD
        val count = if (others.size == 1) "The other contract does not" else "The other ${numberWord(others.size)} contracts do not"
        return "$ASIDE_LEAD $count start after it."
    }
    val verb = if (after.size == 1) "starts" else "start"
    return "$ASIDE_LEAD ${listWords(after)} $verb after it, and cannot start while it is set aside."
}

/**
 * The band line's words for a contract Contracts.List holds, which carries no Get: its open decisions, and at severe care
 * that its irreversible section is read before Accept.
 */
fun listedLeftWords(openDecisions: Int, care: String): String {
    val items = buildList {
        if (openDecisions > 0) add(if (openDecisions == 1) "1 decision is yours" else "$openDecisions decisions are yours")
        if (care == "severe") add("read “can’t be undone” before Accept")
    }
    return if (items.isEmpty()) "nothing left to settle" else items.joinToString("; ")
}
