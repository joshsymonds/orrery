package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStepRow

// The words a design and the things it owns read in the inbox's tree and its project's page (round 8, section 4), read
// from the design as Designs.List gives it and, when the inbox holds it, the design's record from Designs.Get.

// The state a design's contract waits in to be read and accepted, and the one it was set aside in.
private const val PROPOSED = "proposed"
private const val SET_ASIDE = "set_aside"

// The phase of an epic that waits on its design's start order: the contracts it starts after have not all shipped.
private const val HELD_PHASE = "held"

// The phases an epic ends in having shipped, as the server's design state reads them.
private val SHIPPED_PHASES = setOf("released", "done", "closed_shipped")

// The phases an epic ends in without shipping, each with the words that say so after the contract's name.
private val LOST_PHASE_WORDS = mapOf(
    "ended_with_gaps" to "ended with gaps",
    "closed_superseded" to "was superseded",
    "closed_abandoned" to "was abandoned",
)

// The status a step of a design's stage has until it ends.
private const val RUNNING = "running"

// The kinds of a steelman's pass, whose step reads as the steelman's.
private val PASS_KINDS = setOf("discovery", "closure")

// The word each kind of step goes by in a running line: a research step is a scout, and a pass is the steelman's.
private val STEP_WHO = mapOf(
    "research" to "scout",
    "reproduce" to "reproduce",
    "discovery" to "steelman",
    "closure" to "steelman",
)

// The server's phrases for a design that is done: every contract shipped, or every one set aside. Such a design runs no
// step and asks nothing, so the inbox reads no record of it.
private val FINISHED_STATES = setOf("released", "set aside")

/** Whether an epic's phase is one it ends in having shipped. */
internal fun shippedPhase(phase: String): Boolean = phase in SHIPPED_PHASES

/**
 * Whether [design] is the stand-in the server makes for a contract proposed with no design: a design of one whose id is
 * its one contract's own. A real design with one contract is a design like any other, and is drawn (round 8).
 */
internal fun standIn(design: DesignRow): Boolean =
    design.ofOne && design.contracts.size == 1 && design.contracts[0].id == design.id

/** A design's short name, its id past its last slash: "orrery-0668c87/hosts-cutover" is "hosts-cutover". */
internal fun designShortName(id: String): String = id.substringAfterLast('/')

/** Whether the inbox reads [design]'s record: it is not finished, so it may run a step or ask something. */
internal fun readsRecord(design: DesignRow): Boolean = design.state !in FINISHED_STATES

/** A count of a thing in words: "1 question", "3 questions". */
internal fun thingsOf(count: Int, one: String, many: String = "${one}s"): String = "$count ${if (count == 1) one else many}"

/** Names joined as a sentence lists them: "a", "a and b", "a, b and c". */
internal fun listWords(names: List<String>): String =
    if (names.size <= 1) names.firstOrNull().orEmpty() else names.dropLast(1).joinToString(", ") + " and " + names.last()

/** The questions a design's record asks that are still open, oldest first. A record not held, or one with no stage, asks none. */
internal fun recordQuestionsOf(record: DesignRecordRow?): List<DesignQuestionRow> =
    record?.stage?.questions.orEmpty().filter { it.answered == 0L }

/**
 * A running step of a design's stage, as a line and a row draw it: its [key] in the tree, running:<id>; its [id], which is
 * also the id of the background task its conversation's stream reports for it; [who] it goes by; [what] it looks into, a
 * pass led by its kind; when it [started], in unix seconds; and the [design] it runs for.
 */
internal data class RunningStep(
    val key: String,
    val id: String,
    val who: String,
    val what: String,
    val started: Long,
    val design: String,
)

/** The prefix of a running thing's key in the tree and on the sheet: running:<id>. */
internal const val RUNNING_KEY_PREFIX = "running:"

/**
 * What a step of a design's stage looks into, in full: a research step's question, a reproduction's command. A pass of the
 * steelman has its design's id as its subject, which the design's block already names, so it looks into nothing more.
 */
internal fun stepSubject(step: DesignStepRow, design: String): String = if (step.subject == design) "" else step.subject

/**
 * Who a step of a design goes by and what it is for: a scout looking into the first line of its question, a reproduction
 * running the first line of its command, a pass of the steelman as its kind with the first line of its subject after a
 * middot when the subject is not its design. A kind it does not name goes by its own name.
 */
internal fun stepWords(step: DesignStepRow, design: String): Pair<String, String> {
    val line = stepSubject(step, design).substringBefore('\n')
    val who = STEP_WHO[step.kind] ?: step.kind
    val what = if (step.kind in PASS_KINDS) listOf(step.kind, line).filter { it.isNotEmpty() }.joinToString(" · ") else line
    return who to what
}

/** The steps of a design's record that are running, in the order they started. A record not held runs none. */
internal fun runningStepsOf(design: String, record: DesignRecordRow?): List<RunningStep> =
    record?.stage?.steps.orEmpty()
        .filter { it.status == RUNNING }
        .sortedBy { it.created }
        .map { step ->
            val (who, what) = stepWords(step, design)
            RunningStep("$RUNNING_KEY_PREFIX${step.step}", step.step, who, what, step.created, design)
        }

/** The step with [id] among [records], with the id of the design it belongs to, or null when no record holds it. */
internal fun stepOfRecords(records: Map<String, DesignRecordRow>, id: String): Pair<String, DesignStepRow>? {
    for ((design, record) in records) {
        record.stage?.steps?.firstOrNull { it.step == id }?.let { return design to it }
    }
    return null
}

// What a design's proposed contracts ask of the owner, "" when none is proposed: each of them, when every contract not set
// aside is proposed, and else how many.
private fun contractsAsk(contracts: List<DesignContractRow>): String {
    val open = contracts.count { it.state != SET_ASIDE }
    val proposed = contracts.count { it.state == PROPOSED }
    return when {
        proposed == 0 -> ""
        proposed == open -> if (open == 1) "its contract has something for you" else "each contract has something for you"
        proposed == 1 -> "1 contract has something for you"
        else -> "$proposed contracts have something for you"
    }
}

/**
 * What a design that owns contracts or epics asks of the owner, under its summary: its open questions, then what its
 * proposed contracts ask, joined by middots. Empty when it asks nothing.
 */
internal fun designAsks(design: DesignRow, record: DesignRecordRow?): String {
    val questions = recordQuestionsOf(record).size
    return listOf(if (questions == 0) "" else "${thingsOf(questions, "question")} open", contractsAsk(design.contracts))
        .filter { it.isNotEmpty() }
        .joinToString(" · ")
}

/** One part of a design's state line: its [text], and whether it [asks] something of the owner, which draws in attention. */
internal data class StatePart(val text: String, val asks: Boolean)

/**
 * Where a design that owns no contract or epic stands, as its state line says it at [now], in unix seconds: researching
 * while a scout or a reproduction runs, the steelman's pass while one runs, and how many questions it has for the owner;
 * with none of these, when it started, "started just now" or "started 5m ago".
 */
internal fun ownsNothingState(design: DesignRow, record: DesignRecordRow?, now: Long): List<StatePart> {
    val running = record?.stage?.steps.orEmpty().filter { it.status == RUNNING }
    val parts = mutableListOf<StatePart>()
    if (running.any { it.kind !in PASS_KINDS }) parts += StatePart("researching", asks = false)
    for (kind in listOf("discovery", "closure")) {
        if (running.any { it.kind == kind }) parts += StatePart("steelman: $kind running", asks = false)
    }
    val questions = recordQuestionsOf(record).size
    if (questions > 0) parts += StatePart("${thingsOf(questions, "question")} for you", asks = true)
    if (parts.isEmpty()) parts += StatePart("started ${agoText(design.created, now)}", asks = false)
    return parts
}

/** The contract of [design] that a thing in the tree with [id] is: the contract of that id, or whose epic is. */
internal fun designContractOf(design: DesignRow, id: String): DesignContractRow? =
    design.contracts.firstOrNull { it.id == id || (it.epic.isNotEmpty() && it.epic == id) }

/**
 * What an epic of [design] waits on while its design's start order holds it, or "" when the order does not hold it. An
 * epic whose contract starts after one that was set aside, or whose epic ended without shipping, cannot start: "cannot
 * start: pilot-push ended with gaps". Otherwise it waits for the contracts it starts after that have not shipped: "waits
 * for office-alerts and pilot-push", or, with each of them shipped, "waits its turn".
 */
internal fun orderWaitOf(design: DesignRow, id: String): String {
    val contract = designContractOf(design, id) ?: return ""
    if (contract.epicPhase != HELD_PHASE) return ""
    val before = contract.after.mapNotNull { after -> design.contracts.firstOrNull { it.id == after } }
    val lost = before.firstOrNull { it.state == SET_ASIDE || it.epicPhase in LOST_PHASE_WORDS }
    if (lost != null) {
        val why = if (lost.state == SET_ASIDE) "was set aside" else LOST_PHASE_WORDS.getValue(lost.epicPhase)
        return "cannot start: ${contractSlug(lost.id)} $why"
    }
    val pending = before.filterNot { shippedPhase(it.epicPhase) }
    return if (pending.isEmpty()) "waits its turn" else "waits for ${listWords(pending.map { contractSlug(it.id) })}"
}

/** The tone a contract's or its epic's state is drawn in on a design's card. */
internal enum class ChildTone { ATTENTION, LIVE, OK, QUIET }

/** Where one contract of a design stands, in its card's [words] and [tone]. */
internal data class ChildState(val words: String, val tone: ChildTone)

/**
 * Where one contract of [design] stands: proposed; accepted, before its epic is made; then its epic: what the start order
 * holds it for, released once it shipped, ended with gaps, ended for another phase that closes it, else building; and set
 * aside.
 */
internal fun childState(design: DesignRow, contract: DesignContractRow): ChildState {
    if (contract.state == SET_ASIDE) return ChildState("set aside", ChildTone.QUIET)
    if (contract.state == PROPOSED) return ChildState("proposed", ChildTone.ATTENTION)
    if (contract.epicPhase.isEmpty()) return ChildState("accepted", ChildTone.OK)
    val wait = orderWaitOf(design, contract.id)
    if (wait.isNotEmpty()) {
        return ChildState(wait, if (wait.startsWith("cannot start")) ChildTone.ATTENTION else ChildTone.QUIET)
    }
    if (shippedPhase(contract.epicPhase)) return ChildState("released", ChildTone.OK)
    LOST_PHASE_WORDS[contract.epicPhase]?.let { lost ->
        return ChildState(lost, if (contract.epicPhase == "ended_with_gaps") ChildTone.ATTENTION else ChildTone.QUIET)
    }
    return ChildState("building", ChildTone.LIVE)
}

/** When a contract starts in its design's order: "starts first", or "after" the contracts it starts after. */
internal fun startWords(contract: DesignContractRow): String =
    if (contract.after.isEmpty()) "starts first" else "after ${contract.after.joinToString(", ") { contractSlug(it) }}"

/** A design's contracts in its start order. */
internal fun inStartOrder(design: DesignRow): List<DesignContractRow> = design.contracts.sortedBy { it.position }

/**
 * A design's state as its card's pill says it: with no contract, where it stands ([ownsNothingState]); with contracts all
 * proposed, "4 contracts proposed"; otherwise how many of its contracts are released, building, ended with gaps, cannot
 * start, wait, accepted, proposed and set aside, each count that is not zero, in that order.
 */
internal fun designStateWords(design: DesignRow, record: DesignRecordRow?, now: Long): String {
    if (design.contracts.isEmpty()) return ownsNothingState(design, record, now).joinToString(" · ") { it.text }
    val states = design.contracts.map { childState(design, it).words }
    val proposed = states.count { it == "proposed" }
    if (proposed == design.contracts.size) return if (proposed == 1) "1 contract proposed" else "$proposed contracts proposed"
    val waits = states.count { it.startsWith("waits") }
    return listOf(
        states.count { it == "released" } to "released",
        states.count { it == "building" } to "building",
        states.count { it == "ended with gaps" } to "ended with gaps",
        states.count { it.startsWith("cannot start") } to "cannot start",
        waits to if (waits == 1) "waits" else "wait",
        states.count { it == "accepted" } to "accepted",
        proposed to "proposed",
        states.count { it == "set aside" } to "set aside",
    ).filter { it.first > 0 }.joinToString(" · ") { "${it.first} ${it.second}" }
}

/**
 * What a design is doing, in a sentence, as its card's first line: what of its stage runs, then where its contracts stand:
 * the ones released, the ones building, the ones that ended with gaps, what each epic the order holds waits for, and,
 * while some are proposed, that nothing is built until one is accepted. A design that owns nothing and runs nothing says
 * nothing.
 */
internal fun designNowSentence(design: DesignRow, record: DesignRecordRow?): String {
    val clauses = mutableListOf<String>()
    val running = runningStepsOf(design.id, record)
    val scouts = running.count { it.who == "scout" }
    if (scouts > 0) clauses += if (scouts == 1) "A scout is out" else "$scouts scouts are out"
    if (running.any { it.who == "reproduce" }) clauses += "A reproduction is running"
    for (kind in listOf("discovery", "closure")) {
        if (running.any { it.what.startsWith(kind) }) clauses += "The steelman's $kind is running"
    }
    val contracts = inStartOrder(design)
    fun named(match: (String) -> Boolean) =
        contracts.filter { match(childState(design, it).words) }.map { contractSlug(it.id) }
    val released = named { it == "released" }
    val building = named { it == "building" }
    val gaps = named { it == "ended with gaps" }
    if (released.isNotEmpty()) clauses += "${listWords(released)} released"
    if (building.isNotEmpty()) clauses += "${listWords(building)} ${if (building.size == 1) "is" else "are"} building"
    if (gaps.isNotEmpty()) clauses += "${listWords(gaps)} ended with gaps"
    for (contract in contracts) {
        val wait = orderWaitOf(design, contract.id)
        if (wait.isNotEmpty()) clauses += "${contractSlug(contract.id)} $wait"
    }
    val proposed = named { it == "proposed" }
    val open = contracts.count { it.state != SET_ASIDE }
    if (proposed.isNotEmpty() && proposed.size == open) {
        val are = if (proposed.size == 1) "1 contract is" else "${proposed.size} contracts are"
        clauses += "$are proposed, and nothing is built until one is accepted"
    } else if (proposed.isNotEmpty()) {
        clauses += "${listWords(proposed)} ${if (proposed.size == 1) "is" else "are"} still proposed"
    }
    return clauses.joinToString(" ") { "$it." }
}

/** How many of a design's open questions concern the contract [id]. */
internal fun contractQuestionsOf(record: DesignRecordRow?, id: String): Int = recordQuestionsOf(record).count { it.contract == id }
