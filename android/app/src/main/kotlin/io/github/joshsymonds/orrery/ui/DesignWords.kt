package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.DesignApproachRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject
import org.json.JSONTokener
import java.time.Instant
import java.time.ZoneId

// The words a design's page composes from the record (round 8, the design page), as web/src/designwords.ts composes them:
// where the design is on its strip and what each stage says, how each of its contracts stands, what each section's head
// counts, the Now sentence and what waits on the owner, a research step's state and report, the steelman's passes, and a
// sentence for each line of its log. The record holds facts; these are the words round 8 draws for them. Nothing here
// reads the wall clock: a running clock is read at the now it is given.

/**
 * What a design's words are read from: its [record] with the record's [stage], each contract's Contracts.Get answer by
 * its id ([gets], absent while unread), and [now], in unix seconds.
 */
internal class DesignFacts(
    val record: DesignRecordRow,
    val stage: DesignStageRow,
    val gets: Map<String, ContractRecordRow>,
    val now: Long,
) {
    val contracts: List<DesignContractRow> get() = record.design.contracts
}

/** A tone a pill, a chip, a stage or a word takes: live, attention, ok, bad, the engine's, or none. */
internal enum class Tone { NONE, LIVE, ATTENTION, OK, BAD, ENGINE }

/** The chip tone of a [Tone]. */
internal fun chipToneOf(tone: Tone): ChipTone = when (tone) {
    Tone.NONE -> ChipTone.Neutral
    Tone.LIVE -> ChipTone.Live
    Tone.ATTENTION -> ChipTone.Attention
    Tone.OK -> ChipTone.Ok
    Tone.BAD -> ChipTone.Bad
    Tone.ENGINE -> ChipTone.Engine
}

// ---------- numbers in words ----------

private val NUMBER_WORDS = listOf("no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten")

/** A count as a sentence says it: one to ten in words, larger counts in digits. */
internal fun countWord(count: Int): String = NUMBER_WORDS.getOrNull(count) ?: count.toString()

/** A count and its noun, the noun made plural past one: "1 finding", "6 findings". */
internal fun pluralOf(count: Int, one: String, many: String = "${one}s"): String = "$count ${if (count == 1) one else many}"

/** Names joined as a sentence lists them: "a", "a and b", "a, b and c". */
internal fun listWords(names: List<String>): String =
    if (names.size <= 1) names.firstOrNull().orEmpty() else "${names.dropLast(1).joinToString(", ")} and ${names.last()}"

/** Text with its first letter upper case, as a sentence begins. */
internal fun capital(text: String): String = text.replaceFirstChar { it.uppercaseChar() }

/** The parts that are not empty, joined with a middle dot. */
internal fun dotted(vararg parts: String): String = parts.filter { it.isNotEmpty() }.joinToString(" · ")

// sentenceOf joins clauses as a sentence: "a", "a and b", "a, b, and c", with the serial comma round 8's sentences use.
private fun sentenceOf(clauses: List<String>): String =
    if (clauses.size <= 2) {
        "${capital(clauses.joinToString(" and "))}."
    } else {
        "${capital("${clauses.dropLast(1).joinToString(", ")}, and ${clauses.last()}")}."
    }

private fun isAre(count: Int): String = if (count == 1) "is" else "are"

/** A contract's or a design's short name: its id past the last slash, as round 8 names it in a line (D22). */
internal fun slugOf(id: String): String = id.substringAfterLast('/')

/** A text's first line, which names a question in a line of its own. */
internal fun firstLine(text: String): String = text.substringBefore('\n')

/** A record's time as the clock reads it in the device's zone, "13:04", or "" for a time that is not set. */
internal fun recordClock(time: Long): String =
    if (time <= 0L) "" else Instant.ofEpochSecond(time).atZone(ZoneId.systemDefault()).format(CLOCK_TIME)

/**
 * Where the owner said a log line's thing: in the conversation when a session logged it, and in Orrery when none did,
 * which is a call through serve. A line the owner did not make says nowhere (whereOfLog in web/src/stagewho.ts).
 */
internal fun whereOfLog(line: DesignLogRow): String = when {
    line.maker?.kind != "owner" -> ""
    line.session.isEmpty() -> "in Orrery"
    else -> "in the conversation"
}

/** A step's running clock at [now]: m:ss from when it started. */
internal fun clockOf(step: DesignStepRow, now: Long): String = elapsedText(now - step.created)

// ---------- the research steps ----------

/** How a research or steelman step stands: running, returned with its report, blocked, or failed with no return. */
internal enum class ResearchEnd { RUNNING, RETURNED, BLOCKED, FAILED }

/** How a step stands from its status: running until it ends, then returned, blocked, or failed for an end with no status. */
internal fun stepEndOf(step: DesignStepRow): ResearchEnd = when (step.status) {
    "running" -> ResearchEnd.RUNNING
    "done", "returned" -> ResearchEnd.RETURNED
    "blocked" -> ResearchEnd.BLOCKED
    else -> ResearchEnd.FAILED
}

/** A design's research and reproduce steps, oldest first. */
internal fun researchStepsOf(stage: DesignStageRow): List<DesignStepRow> =
    stage.steps.filter { it.kind == "research" || it.kind == "reproduce" }

/**
 * A scout's return as internal/stage/scout.json names its fields: its status, its answer, its evidence one line per claim,
 * what it did not inspect, and on a bug's path the reproduction and the root cause.
 */
internal data class ScoutReport(
    val status: String,
    val answer: String,
    val evidence: List<String>,
    val notInspected: String,
    val reproduction: String,
    val rootCause: String,
)

// objectOf is [text] decoded as a JSON object, or null for text that is not one.
private fun objectOf(text: String): JSONObject? = try {
    JSONTokener(text).nextValue() as? JSONObject
} catch (_: JSONException) {
    null
}

// textOf is a field of [json] when it is text, and "" when it is absent or not text.
private fun textOf(json: JSONObject, key: String): String = json.opt(key) as? String ?: ""

/**
 * [text] read as the scout's return: an object whose status is done or blocked, whose answer is text and whose evidence
 * is a list of text. Null for any text that is not that return.
 */
internal fun scoutReportOf(text: String): ScoutReport? {
    val json = objectOf(text) ?: return null
    val status = json.opt("status") as? String
    val answer = json.opt("answer") as? String
    val evidence = json.opt("evidence") as? JSONArray
    if ((status != "done" && status != "blocked") || answer == null || evidence == null) return null
    val lines = (0 until evidence.length()).map { evidence.opt(it) as? String ?: return null }
    return ScoutReport(
        status = status,
        answer = answer,
        evidence = lines,
        notInspected = textOf(json, "not_inspected"),
        reproduction = textOf(json, "bug_reproduction"),
        rootCause = textOf(json, "root_cause"),
    )
}

/** The scout's word for a fact it looked for and did not find (internal/stage/scout.md). */
internal const val NOT_FOUND = "NOT FOUND"

/** What a returned scout did not find: whether its answer is NOT FOUND, and how many evidence lines say it. */
internal data class NotFounds(val answer: Boolean, val evidence: Int)

internal fun notFoundsOf(report: ScoutReport?): NotFounds =
    if (report == null) {
        NotFounds(false, 0)
    } else {
        NotFounds(report.answer.startsWith(NOT_FOUND), report.evidence.count { it.contains(NOT_FOUND) })
    }

/** Whether [step] runs again what an earlier step of the same kind and subject failed or was blocked on. */
internal fun startedAgain(step: DesignStepRow, steps: List<DesignStepRow>): Boolean =
    steps.take(steps.indexOf(step).coerceAtLeast(0)).any { earlier ->
        earlier.kind == step.kind && earlier.subject == step.subject &&
            (stepEndOf(earlier) == ResearchEnd.FAILED || stepEndOf(earlier) == ResearchEnd.BLOCKED)
    }

private class ResearchCounts(
    val scouts: Int,
    val reproductions: Int,
    val returned: Int,
    val running: Int,
    val blocked: Int,
    val failed: Int,
    val notFound: Int,
    val again: Int,
)

private fun researchCountsOf(stage: DesignStageRow): ResearchCounts {
    val steps = researchStepsOf(stage)
    val ends = steps.map(::stepEndOf)
    return ResearchCounts(
        scouts = steps.count { it.kind == "research" },
        reproductions = steps.count { it.kind == "reproduce" },
        returned = ends.count { it == ResearchEnd.RETURNED },
        running = ends.count { it == ResearchEnd.RUNNING },
        blocked = ends.count { it == ResearchEnd.BLOCKED },
        failed = ends.count { it == ResearchEnd.FAILED },
        notFound = steps.count { step ->
            val found = notFoundsOf(if (stepEndOf(step) == ResearchEnd.RETURNED) scoutReportOf(step.report) else null)
            found.answer || found.evidence > 0
        },
        again = steps.count { stepEndOf(it) == ResearchEnd.RUNNING && startedAgain(it, steps) },
    )
}

// ---------- the steelman's passes ----------

/** One of the steelman's two passes. */
internal enum class Pass(val kind: String, val title: String) { DISCOVERY("discovery", "Discovery"), CLOSURE("closure", "Closure") }

/** A design's steps of one steelman pass, oldest first. */
internal fun passStepsOf(stage: DesignStageRow, pass: Pass): List<DesignStepRow> = stage.steps.filter { it.kind == pass.kind }

/** One row of a steelman return's ledger: an item's id, closure's word on it and its note. */
internal data class ReturnLedgerRow(val id: String, val word: String, val note: String)

/** One concern a closure return raised: its id, the contract it concerns and its text. */
internal data class ReturnConcern(val id: String, val contract: String, val text: String)

/** A steelman pass's return as internal/stage/steelman.json names its fields. */
internal data class SteelmanReturn(
    val verdict: String,
    val strongestCase: String,
    val strongestAlternative: String,
    val evidenceAndCoverage: String,
    val ledger: List<ReturnLedgerRow>,
    val concerns: List<ReturnConcern>,
)

// objectsOf are the objects of a decoded array, each read by its fields; an entry that is not an object is left out.
private fun <T> objectsOf(value: Any?, read: (JSONObject) -> T): List<T> {
    val array = value as? JSONArray ?: return emptyList()
    return (0 until array.length()).mapNotNull { array.opt(it) as? JSONObject }.map(read)
}

/** [text] read as the steelman's return: an object with a verdict. Null for any text that is not that return. */
internal fun steelmanReturnOf(text: String): SteelmanReturn? {
    val json = objectOf(text) ?: return null
    val verdict = json.opt("verdict") as? String ?: return null
    return SteelmanReturn(
        verdict = verdict,
        strongestCase = textOf(json, "strongest_case"),
        strongestAlternative = textOf(json, "strongest_alternative"),
        evidenceAndCoverage = textOf(json, "evidence_and_coverage"),
        ledger = objectsOf(json.opt("ledger")) { ReturnLedgerRow(textOf(it, "id"), textOf(it, "word"), textOf(it, "note")) },
        concerns = objectsOf(json.opt("concerns")) { ReturnConcern(textOf(it, "id"), textOf(it, "contract"), textOf(it, "text")) },
    )
}

/** The verdict of a pass that examined nothing: it does not use the budget. */
internal const val BLOCKED_VERDICT = "BLOCKED"

/**
 * How one steelman pass stands, and the step it reads from: not run; running, again after a step of it that failed or
 * came back blocked; used with its verdict; come back blocked; or failed with no return.
 */
internal sealed interface PassStand {
    data object None : PassStand
    data class Running(val step: DesignStepRow, val again: Again) : PassStand
    data class Used(val step: DesignStepRow, val verdict: String) : PassStand
    data class Blocked(val step: DesignStepRow) : PassStand
    data class Failed(val step: DesignStepRow) : PassStand

    /** What a running pass runs again after: nothing, a failed step, or one that came back blocked. */
    enum class Again { NONE, FAILED, BLOCKED }
}

/**
 * How a pass stands: used once a step of it counted, whatever ran after; else by its newest step, running, come back
 * blocked, or failed; and none with no step.
 */
internal fun passStandOf(stage: DesignStageRow, pass: Pass): PassStand {
    val steps = passStepsOf(stage, pass)
    steps.firstOrNull { it.counted }?.let { return PassStand.Used(it, it.verdict) }
    val newest = steps.lastOrNull() ?: return PassStand.None
    val end = stepEndOf(newest)
    if (end == ResearchEnd.RUNNING) {
        val before = steps.getOrNull(steps.size - 2)
        val again = when {
            before == null -> PassStand.Again.NONE
            before.verdict == BLOCKED_VERDICT -> PassStand.Again.BLOCKED
            else -> PassStand.Again.FAILED
        }
        return PassStand.Running(newest, again)
    }
    if (newest.verdict == BLOCKED_VERDICT || end == ResearchEnd.BLOCKED) return PassStand.Blocked(newest)
    return PassStand.Failed(newest)
}

/** A steelman verdict in plain words, as round 8 words it, with its chip's tone and icon (O.VERDICTS in design.js). */
internal data class VerdictLook(val word: String, val tone: Tone, val glyph: Glyph)

internal val VERDICT_LOOKS: Map<String, VerdictLook> = mapOf(
    "READY" to VerdictLook("ready", Tone.OK, Glyph.CHECK),
    "REVISE" to VerdictLook("revise", Tone.NONE, Glyph.EDIT),
    "NEEDS_DECISION" to VerdictLook("needs your decision", Tone.ATTENTION, Glyph.QUESTION),
    "BLOCKED" to VerdictLook("blocked", Tone.BAD, Glyph.CROSS),
    "STILL_OPEN" to VerdictLook("still open", Tone.NONE, Glyph.QUESTION),
    "CHANGE_INDUCED_CONCERN" to VerdictLook("a change raised a concern", Tone.NONE, Glyph.WARN),
)

/** A verdict in plain words, or as it is when round 8 does not name it. */
internal fun verdictWord(verdict: String): String = VERDICT_LOOKS[verdict]?.word ?: verdict

/** A ledger's findings counted by disposition and by who decided them. */
internal class LedgerCounts(
    val findings: Int,
    val open: Int,
    val adopted: Int,
    val rejected: Int,
    val deferred: Int,
    val byYou: Int,
    val byDirector: Int,
)

internal fun ledgerCountsOf(items: List<DesignLedgerItemRow>): LedgerCounts = LedgerCounts(
    findings = items.size,
    open = items.count { it.disposition == "open" },
    adopted = items.count { it.disposition == "adopted" },
    rejected = items.count { it.disposition == "rejected" },
    deferred = items.count { it.disposition == "deferred" },
    byYou = items.count { it.disposition != "open" && whoOf(it.maker) == WHO_YOU },
    byDirector = items.count { it.disposition != "open" && whoOf(it.maker) == WHO_DIRECTOR },
)

/** A ledger's findings from discovery. */
internal fun discoveryItemsOf(stage: DesignStageRow): List<DesignLedgerItemRow> = stage.ledger.filter { it.origin != "closure" }

/** The concerns closure raised. */
internal fun closureItemsOf(stage: DesignStageRow): List<DesignLedgerItemRow> = stage.ledger.filter { it.origin == "closure" }

/** The findings that wait on the owner: open, in a ledger that is not frozen. */
internal fun waitingFindingsOf(stage: DesignStageRow): List<DesignLedgerItemRow> =
    if (stage.frozen) emptyList() else stage.ledger.filter { it.disposition == "open" }

/** The newest log line whose what is [what], among those naming [id] when it is given. */
internal fun lineOfWhat(log: List<DesignLogRow>, what: String, id: String = ""): DesignLogRow? =
    log.lastOrNull { it.what == what && (id.isEmpty() || id in it.ids) }

/** The log line that recorded the closure skip: its time, its maker and its reason. */
internal fun skipLineOf(log: List<DesignLogRow>): DesignLogRow? = lineOfWhat(log, "closure skipped")

/** Who skipped closure, from its log line: you, or the Director. */
internal fun whoSkipped(log: List<DesignLogRow>): String =
    if (skipLineOf(log)?.let { whoOf(it.maker) } == WHO_YOU) "you" else "the Director"

// ---------- the contracts of a design ----------

/** How a contract of a design stands, before and after acceptance, by its epic once it has one. */
internal enum class StandKey(val words: String, val tone: Tone, val node: NodeTone) {
    PROPOSED("proposed", Tone.ATTENTION, NodeTone.ATTENTION),
    READY("proposed · nothing left", Tone.ATTENTION, NodeTone.ATTENTION),
    REVISING("being revised", Tone.LIVE, NodeTone.LIVE),
    REFUSED("refused by the checks", Tone.BAD, NodeTone.BAD),
    ASIDE("set aside", Tone.NONE, NodeTone.ASIDE),
    ACCEPTED("accepted", Tone.OK, NodeTone.OK),
    WAITING("waits its turn", Tone.NONE, NodeTone.QUIET),
    BLOCKED("cannot start", Tone.ATTENTION, NodeTone.ATTENTION),
    BUILDING("building", Tone.LIVE, NodeTone.LIVE),
    RELEASING("releasing", Tone.ENGINE, NodeTone.ENGINE),
    RELEASED("released", Tone.OK, NodeTone.OK),
    GAPS("ended with gaps", Tone.ATTENTION, NodeTone.ATTENTION),
    STOPPED("stopped", Tone.NONE, NodeTone.ASIDE),
    CLOSED("closed", Tone.NONE, NodeTone.ASIDE),
}

/** The tone of a contract's doc mark: its state's colour, grey when set aside, quiet while it waits its turn. */
internal enum class NodeTone { ATTENTION, LIVE, BAD, OK, ASIDE, QUIET, ENGINE }

/** A contract's stand: its key, its pill's words, and the line in attention that says what blocks it, "" when nothing does. */
internal data class Stand(val key: StandKey, val words: String, val blocker: String) {
    val tone: Tone get() = key.tone
}

// epicStandOf is the stand of an accepted contract's epic by its phase: held waits its turn, the track's phases build or
// release, and its ends say how it ended. An accepted contract with no epic phase yet is accepted.
private fun epicStandOf(phase: String): StandKey = when (phase) {
    "" -> StandKey.ACCEPTED
    "held" -> StandKey.WAITING
    "accepted", "built", "reviewing", "correcting" -> StandKey.BUILDING
    "clean", "releasing" -> StandKey.RELEASING
    "stopped" -> StandKey.STOPPED
    "released", "done", "met_at_base", "closed_shipped" -> StandKey.RELEASED
    "ended_with_gaps" -> StandKey.GAPS
    "closed_superseded", "closed_abandoned" -> StandKey.CLOSED
    else -> StandKey.BUILDING
}

// The stands of a predecessor that will not release: a contract after one of them cannot start.
private val BROKEN_STANDS = setOf(StandKey.ASIDE, StandKey.GAPS, StandKey.STOPPED, StandKey.CLOSED)

private fun brokenWords(key: StandKey): String = when (key) {
    StandKey.ASIDE -> "which is set aside"
    StandKey.GAPS -> "which ended with gaps"
    StandKey.STOPPED -> "which stopped"
    else -> "which was closed"
}

/**
 * What a proposed contract's Contracts.Get leaves for the owner: its decisions (its own and the design questions it
 * carries), its added rows, and a step that cannot be undone and is not read yet.
 */
internal fun leftWords(get: ContractRecordRow?): String {
    if (get == null) return ""
    val kinds = get.stage.left.map { it.kind }
    val decisions = kinds.count { it == "decision" || it == "question" }
    val additions = kinds.count { it == "addition" }
    return dotted(
        if (decisions == 0) "" else pluralOf(decisions, "decision"),
        if (additions == 0) "" else pluralOf(additions, "added row"),
        if ("not_shown" in kinds) "read “can’t be undone”" else "",
    )
}

// standKeyOf is a contract's own stand, before what it starts after is read.
private fun standKeyOf(contract: DesignContractRow, get: ContractRecordRow?): StandKey {
    if (contract.state == "set_aside") return StandKey.ASIDE
    if (contract.state == "accepted") return epicStandOf(contract.epicPhase)
    if (get == null) return StandKey.PROPOSED
    val kinds = get.stage.left.map { it.kind }
    return when {
        "refused" in kinds -> StandKey.REFUSED
        "revising" in kinds -> StandKey.REVISING
        kinds.isEmpty() -> StandKey.READY
        else -> StandKey.PROPOSED
    }
}

/**
 * How a contract of a design stands, read against the contracts it starts after. One that would wait its turn, or is still
 * proposed, after a predecessor that will not release cannot start, and says which one and why; a waiting one says what
 * it waits for; a proposed one what is left for the owner.
 */
internal fun standOf(contract: DesignContractRow, contracts: List<DesignContractRow>, gets: Map<String, ContractRecordRow>): Stand {
    var key = standKeyOf(contract, gets[contract.id])
    val predecessors = contract.after.mapNotNull { id -> contracts.firstOrNull { it.id == id } }
        .map { slugOf(it.id) to standKeyOf(it, gets[it.id]) }
    val broken = predecessors.firstOrNull { it.second in BROKEN_STANDS }
    var blocker = ""
    if (broken != null && (key == StandKey.WAITING || key == StandKey.PROPOSED || key == StandKey.READY)) {
        blocker = "starts after ${broken.first}, ${brokenWords(broken.second)}"
        if (key == StandKey.WAITING) key = StandKey.BLOCKED
    } else if (key == StandKey.PROPOSED) {
        blocker = leftWords(gets[contract.id])
    }
    var words = key.words
    if (key == StandKey.WAITING) {
        val waited = predecessors.filter { it.second != StandKey.RELEASED }.map { it.first }
        words = when {
            waited.isEmpty() -> key.words
            waited.size <= 2 -> "waits for ${listWords(waited)}"
            else -> "waits for ${waited.size}"
        }
    }
    return Stand(key, words, blocker)
}

/** One contract a contract starts after: its id and short name, and whether that line is met or broken. */
internal data class AfterChip(val id: String, val name: String, val met: Boolean, val broken: Boolean)

internal fun afterChipsOf(
    contract: DesignContractRow,
    contracts: List<DesignContractRow>,
    gets: Map<String, ContractRecordRow>,
): List<AfterChip> = contract.after.map { id ->
    val predecessor = contracts.firstOrNull { it.id == id }
    val key = predecessor?.let { standKeyOf(it, gets[it.id]) } ?: StandKey.PROPOSED
    AfterChip(id, slugOf(id), met = key == StandKey.RELEASED, broken = key in BROKEN_STANDS)
}

/** A contract's length from its Contracts.Get, with its level against the server's thresholds and its words and title. */
internal data class LengthWords(val lines: Long, val level: LengthLevel, val words: String, val title: String)

internal fun lengthOf(get: ContractRecordRow?): LengthWords? {
    val length = get?.stage?.length ?: return null
    val level = when {
        length.lines >= length.strong -> LengthLevel.CRIT
        length.lines >= length.warn -> LengthLevel.WARN
        else -> LengthLevel.OK
    }
    val words = "${length.lines} lines" + when (level) {
        LengthLevel.WARN -> " · long"
        LengthLevel.CRIT -> " · very long"
        LengthLevel.OK -> ""
    }
    val title = "${length.lines} lines of rows and prose above the checks. Long from ${length.warn}, very long from " +
        "${length.strong}; never refused."
    return LengthWords(length.lines, level, words, title)
}

/** Whether every one of a design's contracts is accepted: the design is done, and has one at least. */
internal fun allAccepted(contracts: List<DesignContractRow>): Boolean = contracts.isNotEmpty() && contracts.all { it.state == "accepted" }

/**
 * The count in words beside the contracts' head. Before every contract is accepted it counts them by state; after, by how
 * their epics stand, or "N released" once all have.
 */
internal fun contractsNoteOf(contracts: List<DesignContractRow>, gets: Map<String, ContractRecordRow>): String {
    val stands = contracts.map { standOf(it, contracts, gets).key }
    fun count(vararg keys: StandKey) = stands.count { it in keys }
    if (!allAccepted(contracts)) {
        val accepted = contracts.count { it.state == "accepted" }
        val aside = count(StandKey.ASIDE)
        val proposed = contracts.size - accepted - aside
        if (aside == 0) return "$proposed proposed · $accepted accepted"
        return dotted("$accepted accepted", "$aside set aside", if (proposed == 0) "" else "$proposed proposed")
    }
    val released = count(StandKey.RELEASED)
    if (released == contracts.size) return "$released released"
    val waits = count(StandKey.WAITING, StandKey.ACCEPTED)
    val parts = listOf(
        if (released == 0) "" else "$released released",
        if (count(StandKey.GAPS) == 0) "" else "${count(StandKey.GAPS)} ended with gaps",
        if (count(StandKey.BLOCKED) == 0) "" else "${count(StandKey.BLOCKED)} cannot start",
        if (count(StandKey.BUILDING) == 0) "" else "${count(StandKey.BUILDING)} building",
        if (count(StandKey.RELEASING) == 0) "" else "${count(StandKey.RELEASING)} releasing",
        if (count(StandKey.STOPPED, StandKey.CLOSED) == 0) "" else "${count(StandKey.STOPPED, StandKey.CLOSED)} stopped",
        when (waits) {
            0 -> ""
            1 -> "1 waits"
            else -> "$waits wait their turn"
        },
    ).filter { it.isNotEmpty() }
    val ended = count(StandKey.GAPS, StandKey.BLOCKED) > 0
    return if (ended) parts.joinToString(" · ") else (listOf("${contracts.size} accepted") + parts).joinToString(" · ")
}

/** Whether a design is still being worked: not every contract is accepted, and not every one is set aside. */
internal fun designStillOpen(contracts: List<DesignContractRow>): Boolean =
    !allAccepted(contracts) && (contracts.isEmpty() || contracts.any { it.state != "set_aside" })

// ---------- the stage strip ----------

/** The design's six stages, in the order a design reaches them, as round 8 names them. */
internal val DESIGN_STAGE_NAMES = listOf("Research", "Questions", "Design", "Steelman", "Closure", "Proposed")

/** The name the strip gives a design whose contracts are all accepted: every stage is done. */
internal const val REACHED_DONE = "done"

/**
 * The stage a design is at, by the first rule that holds: done when every contract is accepted; Proposed when any is
 * proposed or set aside; Closure when closure was skipped or a closure step exists; Steelman when a discovery step exists;
 * Design when an approach or a contract exists; Questions when a question exists, unless a scout still runs, when Research
 * stays current with its questions out (round 8, design-questions); else Research.
 */
internal fun reachedOf(stage: DesignStageRow, approaches: List<DesignApproachRow>, contracts: List<DesignContractRow>): String = when {
    allAccepted(contracts) -> REACHED_DONE
    contracts.any { it.state == "proposed" || it.state == "set_aside" } -> "Proposed"
    stage.closureSkipped || stage.steps.any { it.kind == "closure" } -> "Closure"
    stage.steps.any { it.kind == "discovery" } -> "Steelman"
    approaches.isNotEmpty() || contracts.isNotEmpty() -> "Design"
    stage.questions.isNotEmpty() && researchStepsOf(stage).none { stepEndOf(it) == ResearchEnd.RUNNING } -> "Questions"
    else -> "Research"
}

/** A design's questions still open, oldest first. */
internal fun openQuestionsOf(stage: DesignStageRow): List<DesignQuestionRow> = stage.questions.filter { it.answer.isEmpty() }

/** The log lines that name a question, its thread's lines, in the log's order. */
internal fun linesOfQuestion(log: List<DesignLogRow>, question: DesignQuestionRow): List<DesignLogRow> =
    log.filter { question.key in it.ids }.sortedBy { it.seq }

/** Whether the Director said the last word in an open question's thread: its newest line, other than its ask, is his. */
internal fun directorAnsweredLast(question: DesignQuestionRow, log: List<DesignLogRow>): Boolean =
    linesOfQuestion(log, question).lastOrNull { it.what != "asked" }?.let { whoOf(it.maker) == WHO_DIRECTOR } == true

/**
 * Whether the design waits on the owner: an open question, a finding that waits on him, a contract proposed for him, or
 * approaches compared with none chosen, which the Director put to him.
 */
internal fun waitsOnOwner(facts: DesignFacts): Boolean =
    openQuestionsOf(facts.stage).isNotEmpty() ||
        waitingFindingsOf(facts.stage).isNotEmpty() ||
        facts.contracts.any { it.state == "proposed" } ||
        (facts.record.approaches.isNotEmpty() && facts.record.choice == null)

private fun researchWords(stage: DesignStageRow, current: Boolean): String {
    val counts = researchCountsOf(stage)
    val total = counts.scouts + counts.reproductions
    if (current) {
        if (total == 0) return "starting"
        if (counts.running == total && counts.scouts == total) return "${pluralOf(counts.running, "scout")} out"
        return dotted(
            if (counts.returned == 0) "" else "${counts.returned} back",
            if (counts.running == 0) "" else "${counts.running} running",
            if (counts.blocked == 0) "" else "${counts.blocked} blocked",
            when {
                counts.failed == 0 -> ""
                counts.again > 0 -> "${counts.failed} failed, started again"
                else -> "${counts.failed} failed"
            },
        )
    }
    return dotted(
        if (counts.scouts == 0) "" else pluralOf(counts.scouts, "scout"),
        if (counts.reproductions == 0) "" else pluralOf(counts.reproductions, "reproduction"),
        if (counts.notFound == 0) "" else "${counts.notFound} not found",
        if (counts.blocked == 0) "" else "${counts.blocked} blocked",
        if (counts.failed == 0) "" else "${counts.failed} failed",
    )
}

private fun questionsWords(stage: DesignStageRow, log: List<DesignLogRow>): String {
    val total = stage.questions.size
    val open = openQuestionsOf(stage)
    val settled = total - open.size
    if (total == 0) return "none asked"
    if (settled == 0) return "$total asked · 0 settled"
    if (open.isEmpty()) {
        val byDirector = stage.questions.count { whoOf(it.maker) == WHO_DIRECTOR }
        return if (byDirector == 0) "$total settled" else "$total settled · $byDirector by the Director"
    }
    val only = open.singleOrNull()
    val openPart = when {
        only == null -> "${open.size} open"
        directorAnsweredLast(only, log) -> "${only.key}: the Director answered you"
        else -> "${only.key} open"
    }
    return "$settled of $total settled · $openPart"
}

private fun designStageWords(record: DesignRecordRow, current: Boolean): String {
    val approaches = record.approaches
    val chosen = approaches.firstOrNull { it.seq == record.choice?.approach }
    val recommended = approaches.firstOrNull { it.recommended }
    val words = when {
        chosen != null -> chosen.name
        approaches.isNotEmpty() -> dotted(
            pluralOf(approaches.size, "approach", "approaches"),
            recommended?.let { "${"ABCDEFGHIJ"[approaches.indexOf(it)]} recommended" }.orEmpty(),
        )
        else -> ""
    }
    val contracts = record.design.contracts
    return if (!current && contracts.isNotEmpty()) dotted(words, pluralOf(contracts.size, "contract")) else words
}

private fun againWords(again: PassStand.Again): String =
    "${if (again == PassStand.Again.BLOCKED) "blocked" else "the step failed"} · running again"

private fun steelmanStageWords(stage: DesignStageRow, current: Boolean, now: Long): String {
    when (val stand = passStandOf(stage, Pass.DISCOVERY)) {
        PassStand.None -> return ""
        is PassStand.Running -> return if (stand.again == PassStand.Again.NONE) "discovery running · ${clockOf(stand.step, now)}" else againWords(stand.again)
        is PassStand.Blocked -> return "blocked · the pass is still left"
        is PassStand.Failed -> return "the step failed · the pass is still left"
        is PassStand.Used -> {
            val counts = ledgerCountsOf(discoveryItemsOf(stage))
            if (counts.findings == 0) return if (stand.verdict == "READY") "ready · no findings" else verdictWord(stand.verdict)
            val findings = pluralOf(counts.findings, "finding")
            return when {
                counts.byDirector == counts.findings ->
                    if (current) "$findings · all handled by the Director" else "$findings · all decided by the Director"
                !current -> if (counts.byYou == 0) "discovery: $findings" else "discovery: $findings · ${counts.byYou} were yours"
                counts.open > 0 -> "$findings · ${counts.findings - counts.open} handled · ${counts.open} ${isAre(counts.open)} yours"
                else -> "$findings · all decided"
            }
        }
    }
}

private fun closureStageWords(stage: DesignStageRow, log: List<DesignLogRow>, now: Long): String {
    if (stage.closureSkipped) return "skipped by ${whoSkipped(log)}"
    return when (val stand = passStandOf(stage, Pass.CLOSURE)) {
        PassStand.None -> ""
        is PassStand.Running -> if (stand.again == PassStand.Again.NONE) "running · ${clockOf(stand.step, now)}" else againWords(stand.again)
        is PassStand.Blocked -> "blocked · the pass is still left"
        is PassStand.Failed -> "the step failed · the pass is still left"
        is PassStand.Used -> when (stand.verdict) {
            "STILL_OPEN" -> {
                val open = stage.ledger.filter { it.closureWord == "not_satisfied" }.map { it.id }
                if (open.isEmpty()) "still open" else "still open · ${open.joinToString(", ")}"
            }
            "CHANGE_INDUCED_CONCERN" -> pluralOf(closureItemsOf(stage).size, "concern")
            else -> verdictWord(stand.verdict)
        }
    }
}

private fun proposedStageWords(facts: DesignFacts): String {
    val contracts = facts.contracts
    val accepted = contracts.count { it.state == "accepted" }
    val forYou = facts.record.delegations.flatMap { it.decisions }.count { it.kind == "accept" }
    val stands = contracts.map { standOf(it, contracts, facts.gets).key }
    val aside = stands.count { it == StandKey.ASIDE }
    val revising = stands.count { it == StandKey.REVISING }
    val released = stands.count { it == StandKey.RELEASED }
    return dotted(
        "$accepted of ${contracts.size} accepted",
        if (forYou == 0) "" else "$forYou for you",
        if (aside == 0) "" else "$aside set aside",
        if (revising == 0) "" else "$revising being revised",
        if (released > 0 && released == contracts.size) "$released released" else "",
    )
}

/**
 * The words under each stage of the strip: every stage reached and the current one, and Questions while Research is
 * current with questions out. A stage with nothing to say has no entry; the strip says "not reached" under one ahead.
 */
internal fun stageWordsOf(facts: DesignFacts, reached: String): Map<String, String> {
    val stage = facts.stage
    val at = if (reached == REACHED_DONE) DESIGN_STAGE_NAMES.size else DESIGN_STAGE_NAMES.indexOf(reached)
    fun index(name: String) = DESIGN_STAGE_NAMES.indexOf(name)
    return buildMap {
        fun say(name: String, text: String) {
            if (text.isNotEmpty()) put(name, text)
        }
        if (at >= index("Research")) say("Research", researchWords(stage, at == index("Research")))
        if (at >= index("Questions") || stage.questions.isNotEmpty()) say("Questions", questionsWords(stage, facts.record.log))
        if (at >= index("Design")) say("Design", designStageWords(facts.record, at == index("Design")))
        if (at >= index("Steelman")) say("Steelman", steelmanStageWords(stage, at == index("Steelman"), facts.now))
        if (at >= index("Closure")) say("Closure", closureStageWords(stage, facts.record.log, facts.now))
        if (at >= index("Proposed")) say("Proposed", proposedStageWords(facts))
    }
}

// ---------- section heads ----------

/** The count beside Research's head: returned, failed, running (again, when it reruns a failed step) and blocked. */
internal fun researchNoteOf(stage: DesignStageRow): String {
    val counts = researchCountsOf(stage)
    val running = counts.running - counts.again
    return dotted(
        if (counts.returned == 0) "" else "${counts.returned} returned",
        if (counts.failed == 0) "" else "${counts.failed} failed",
        if (counts.again == 0) "" else "${counts.again} running again",
        if (running <= 0) "" else "$running running",
        if (counts.blocked == 0) "" else "${counts.blocked} blocked",
    )
}

/** The count beside the Steelman's head, and whether it is in attention, which is while a finding waits on the owner. */
internal data class SteelmanNote(val note: String, val attention: Boolean)

internal fun steelmanNoteOf(stage: DesignStageRow): SteelmanNote {
    val discovery = passStandOf(stage, Pass.DISCOVERY)
    val closure = passStandOf(stage, Pass.CLOSURE)
    val waiting = waitingFindingsOf(stage).size
    val used = when {
        discovery is PassStand.Used && closure is PassStand.Used -> "discovery and closure used"
        discovery is PassStand.Used -> "discovery used"
        else -> ""
    }
    val rest = when {
        waiting > 0 -> "${pluralOf(waiting, "finding")} ${if (waiting == 1) "waits" else "wait"} on you"
        discovery is PassStand.Running -> "discovery running"
        discovery is PassStand.Blocked -> "discovery came back blocked"
        discovery is PassStand.Failed -> "the discovery step failed"
        stage.closureSkipped -> "closure skipped"
        closure is PassStand.Running -> "closure running"
        closure is PassStand.Blocked -> "closure came back blocked"
        closure is PassStand.Failed -> "the closure step failed"
        closure is PassStand.Used ->
            if (closure.verdict == "CHANGE_INDUCED_CONCERN") pluralOf(closureItemsOf(stage).size, "concern") else verdictWord(closure.verdict)
        discovery is PassStand.Used -> "closure left"
        else -> ""
    }
    return SteelmanNote(dotted(used, rest), waiting > 0)
}

// ---------- now, and what waits on you ----------

/** Where a need goes when pressed: an anchor of the page (a section or a row), or a contract by its id. */
internal sealed interface NeedGo {
    data class Anchor(val anchor: String) : NeedGo
    data class Contract(val id: String) : NeedGo
}

/**
 * One line of what waits on the owner: its icon, the ids it concerns, the name it leads with in bold, its words, what
 * pressing it does, and where it goes.
 */
internal data class DesignNeed(val glyph: Glyph, val ids: List<String>, val bold: String, val text: String, val act: String, val go: NeedGo)

// contractNeedOf is what a proposed contract waits on the owner for, from what its Contracts.Get leaves. One the stage is
// revising, or whose write the checks refused, waits on the Director, not him.
private fun contractNeedOf(contract: DesignContractRow, get: ContractRecordRow?, questions: List<DesignQuestionRow>): DesignNeed? {
    val name = slugOf(contract.id)
    val go = NeedGo.Contract(contract.id)
    if (get == null) return DesignNeed(Glyph.DOC, emptyList(), name, " is proposed: read it", "Read", go)
    val left = get.stage.left
    if (left.any { it.kind == "revising" || it.kind == "refused" }) return null
    if (left.isEmpty()) return DesignNeed(Glyph.DOC, emptyList(), name, " has nothing left: accept it", "Read", go)
    val decisions = left.filter { it.kind == "question" || it.kind == "decision" }
    val additions = left.filter { it.kind == "addition" }
    val unread = left.filter { it.kind == "not_shown" }
    val also = listOf(
        when (additions.size) {
            0 -> ""
            1 -> "one added row"
            else -> "${countWord(additions.size)} added rows"
        },
        when (unread.size) {
            0 -> ""
            1 -> "a step that cannot be undone"
            else -> "${countWord(unread.size)} steps that cannot be undone"
        },
    ).filter { it.isNotEmpty() }
    if (decisions.isNotEmpty()) {
        val carried = questions.firstOrNull { question -> decisions.any { it.ref == question.key } }
        val lead = if (decisions.size == 1 && carried != null) firstLine(carried.text) else pluralOf(decisions.size, "decision")
        val alsoWords = if (also.isEmpty()) "" else " Also ${listWords(also)}"
        return DesignNeed(Glyph.QUESTION, decisions.map { it.ref }, name, ": $lead$alsoWords", "Read and decide", go)
    }
    if (additions.isNotEmpty()) {
        val ask = if (additions.size == 1) "Keep it or strike it" else "Keep or strike each"
        return DesignNeed(Glyph.PLUS, additions.map { it.ref }, name, ": ${listWords(also)}. $ask", "Decide", go)
    }
    return DesignNeed(Glyph.WARN, emptyList(), name, ": ${listWords(also)}, not read yet", "Read", go)
}

/**
 * What in the design waits on the owner, one line each with where to settle it: its open questions, under Questions; the
 * findings that wait on him, in the ledger; and each proposed contract with what it leaves him.
 */
internal fun needsOf(facts: DesignFacts): List<DesignNeed> = buildList {
    val open = openQuestionsOf(facts.stage)
    val only = open.singleOrNull()
    if (only != null) {
        val bold = if (only.contract.isEmpty()) "" else slugOf(only.contract)
        val text = if (only.contract.isEmpty()) firstLine(only.text) else ": ${firstLine(only.text)}"
        add(DesignNeed(Glyph.QUESTION, listOf(only.key), bold, text, "Go to it", NeedGo.Anchor(only.key)))
    } else if (open.size > 1) {
        add(DesignNeed(Glyph.QUESTION, open.map { it.key }, "", "each has its own box under Questions", "Go to them", NeedGo.Anchor(ANCHOR_QUESTIONS)))
    }
    val findings = waitingFindingsOf(facts.stage)
    if (findings.isNotEmpty()) {
        val one = findings.size == 1
        add(
            DesignNeed(
                Glyph.STEEL,
                findings.map { it.id },
                "",
                if (one) "a finding the steelman raised waits on you" else "${countWord(findings.size)} findings the steelman raised wait on you",
                if (one) "Go to it" else "Go to them",
                NeedGo.Anchor(if (one) findings.first().id else ANCHOR_LEDGER),
            ),
        )
    }
    facts.contracts.filter { it.state == "proposed" }.forEach { contract ->
        contractNeedOf(contract, facts.gets[contract.id], facts.stage.questions)?.let { add(it) }
    }
}

/** The anchor of the page's Questions section, the ledger, the steelman, the approach and Decided for you. */
internal const val ANCHOR_QUESTIONS = "questions"
internal const val ANCHOR_LEDGER = "ledger"
internal const val ANCHOR_STEELMAN = "steelman"
internal const val ANCHOR_APPROACH = "approach"
internal const val ANCHOR_DECIDED = "decided"

private fun researchSentence(stage: DesignStageRow): String {
    val counts = researchCountsOf(stage)
    val clauses = listOf(
        if (counts.returned == 0) "" else "${countWord(counts.returned)} ${if (counts.returned == 1) "scout is" else "scouts are"} back",
        if (counts.running == 0) "" else "${countWord(counts.running)} ${isAre(counts.running)} still reading",
        if (counts.blocked == 0) "" else "${countWord(counts.blocked)} could not run",
        if (counts.failed == 0) "" else "${countWord(counts.failed)} failed before it reported",
    ).filter { it.isNotEmpty() }
    val research = if (clauses.isEmpty()) "No scout is out yet." else sentenceOf(clauses)
    val open = openQuestionsOf(stage).size
    return if (open == 0) {
        research
    } else {
        "$research ${capital(countWord(open))} ${if (open == 1) "question is" else "questions are"} open in the conversation."
    }
}

private fun questionsSentence(stage: DesignStageRow, log: List<DesignLogRow>): String {
    val open = openQuestionsOf(stage)
    val settled = stage.questions.size - open.size
    val settledPart = if (settled == 0) {
        ""
    } else {
        "${capital(countWord(settled))} ${if (settled == 1) "question is" else "questions are"} settled, each in its own thread."
    }
    val only = open.singleOrNull()
    val openPart = when {
        only != null && directorAnsweredLast(only, log) ->
            "On ${only.key} the Director answered you there, and it stays open until you say."
        open.isNotEmpty() ->
            "${capital(countWord(open.size))} ${isAre(open.size)} open, each with its own box here and in the conversation."
        else -> ""
    }
    return listOf(settledPart, openPart).filter { it.isNotEmpty() }.joinToString(" ")
}

private fun steelmanSentence(stage: DesignStageRow): String {
    when (val stand = passStandOf(stage, Pass.DISCOVERY)) {
        PassStand.None -> return ""
        is PassStand.Running -> return if (stand.again == PassStand.Again.NONE) {
            "The steelman’s discovery is reading the drafts as one design."
        } else {
            val how = if (stand.again == PassStand.Again.BLOCKED) "came back blocked" else "failed before it returned"
            "The steelman’s last discovery $how, so the pass is still left. The Director has started it again."
        }
        is PassStand.Blocked -> return "Discovery came back blocked. Nothing was examined, so the pass is still left."
        is PassStand.Failed -> return "The steelman’s step failed before it returned. Nothing was read, and the pass is still left."
        is PassStand.Used -> Unit
    }
    val items = discoveryItemsOf(stage)
    val counts = ledgerCountsOf(items)
    if (counts.findings == 0) return "Discovery found nothing to change."
    val returned = "Discovery returned ${countWord(counts.findings)} ${if (counts.findings == 1) "finding" else "findings"}."
    fun director(disposition: String) = items.count { it.disposition == disposition && whoOf(it.maker) == WHO_DIRECTOR }
    val decided = listOf(
        if (director("adopted") == 0) "" else "adopted ${countWord(director("adopted"))}",
        if (director("rejected") == 0) "" else "rejected ${countWord(director("rejected"))}",
        if (director("deferred") == 0) "" else "deferred ${countWord(director("deferred"))}",
    ).filter { it.isNotEmpty() }
    val directorPart = if (decided.isEmpty()) "" else "The Director ${listWords(decided)}."
    val waiting = waitingFindingsOf(stage).size
    val rest = when {
        waiting > 0 -> "${capital(countWord(waiting))} ${if (waiting == 1) "waits" else "wait"} on you."
        counts.open == 0 -> "Every finding has its disposition."
        else -> ""
    }
    return listOf(returned, directorPart, rest).filter { it.isNotEmpty() }.joinToString(" ")
}

private fun closureSentence(stage: DesignStageRow, log: List<DesignLogRow>): String {
    if (stage.closureSkipped) {
        val reason = skipLineOf(log)?.words.orEmpty()
        val who = if (whoSkipped(log) == "you") "You" else "The Director"
        return if (reason.isEmpty()) "$who skipped closure." else "$who skipped closure: $reason"
    }
    return when (val stand = passStandOf(stage, Pass.CLOSURE)) {
        PassStand.None -> ""
        is PassStand.Running -> "The steelman’s closure is checking the revisions against the ledger."
        is PassStand.Blocked -> "Closure came back blocked. Nothing was checked, so the pass is still left."
        is PassStand.Failed -> "The closure step failed before it returned. Nothing was read, and the pass is still left."
        is PassStand.Used -> when (stand.verdict) {
            "READY" -> "Closure came back ready."
            "STILL_OPEN" -> {
                val open = stage.ledger.count { it.closureWord == "not_satisfied" }
                "Closure found ${countWord(maxOf(open, 1))} ${if (open <= 1) "finding" else "findings"} still open."
            }
            "CHANGE_INDUCED_CONCERN" -> {
                val concerns = closureItemsOf(stage).size
                "Closure raised ${countWord(maxOf(concerns, 1))} ${if (concerns <= 1) "concern" else "concerns"} about a revision."
            }
            else -> "Closure came back: ${verdictWord(stand.verdict)}."
        }
    }
}

private fun proposedSentence(facts: DesignFacts): String {
    val contracts = facts.contracts
    val proposed = contracts.filter { it.state == "proposed" }
    val accepted = contracts.count { it.state == "accepted" }
    val aside = contracts.filter { it.state == "set_aside" }.map { slugOf(it.id) }
    val lead = when {
        contracts.size == 1 && proposed.size == 1 -> "${slugOf(proposed.first().id)} is proposed."
        accepted == 0 && aside.isEmpty() -> "All ${countWord(contracts.size)} contracts are proposed."
        else -> "${capital(countWord(accepted))} of ${countWord(contracts.size)} contracts ${isAre(accepted)} accepted."
    }
    val asidePart = if (aside.isEmpty()) "" else "${listWords(aside)} ${isAre(aside.size)} set aside."
    val each = if (proposed.isEmpty()) "" else "Each is accepted on its own: here, or by saying so in the conversation."
    return listOf(lead, asidePart, each).filter { it.isNotEmpty() }.joinToString(" ")
}

private fun doneSentence(facts: DesignFacts): String {
    val contracts = facts.contracts
    fun named(vararg keys: StandKey) = contracts.filter { standOf(it, contracts, facts.gets).key in keys }.map { slugOf(it.id) }
    val released = named(StandKey.RELEASED)
    if (released.size == contracts.size) return "Every contract of this design has released."
    fun verb(names: List<String>, one: String, many: String) = "${listWords(names)} ${if (names.size == 1) one else many}"
    val parts = listOf(
        if (released.isEmpty()) "" else "${verb(released, "released", "released")}.",
        named(StandKey.GAPS).let { if (it.isEmpty()) "" else "${verb(it, "ended with gaps", "ended with gaps")}." },
        named(StandKey.BLOCKED).let { if (it.isEmpty()) "" else "${verb(it, "cannot start", "cannot start")}." },
        named(StandKey.BUILDING, StandKey.RELEASING).let { if (it.isEmpty()) "" else "${verb(it, "is building", "are building")}." },
        named(StandKey.WAITING, StandKey.ACCEPTED).let {
            if (it.isEmpty()) "" else "${verb(it, "starts", "start")} when what it waits for has released."
        },
    ).filter { it.isNotEmpty() }
    val lead = if (contracts.size == 1) "Its contract is accepted." else "All ${countWord(contracts.size)} contracts are accepted."
    // A contract is named as it is written, lower case even where it starts a sentence, as round 8 names it.
    return (listOf(lead) + parts).joinToString(" ")
}

/** How long ago something happened as a sentence says it: "just now", "five minutes ago", "two days ago". */
internal fun agoSentence(then: Long, now: Long): String {
    val seconds = (now - then).coerceAtLeast(0L)
    listOf(86_400L to "day", 3_600L to "hour", 60L to "minute").forEach { (size, unit) ->
        val count = (seconds / size).toInt()
        if (count >= 1) return "${countWord(count)} ${if (count == 1) unit else "${unit}s"} ago"
    }
    return "just now"
}

/**
 * The Now section's sentence, composed from the record for the stage the design is at; and, when its conversation has
 * ended ([endedAt] not null, 0 when the time is not known), when it ended.
 */
internal fun nowSentenceOf(facts: DesignFacts, reached: String, endedAt: Long?): String {
    val record = facts.record
    val sentence = when (reached) {
        "Research" -> researchSentence(facts.stage)
        "Questions" -> questionsSentence(facts.stage, record.log)
        "Design" -> {
            val recommended = record.approaches.firstOrNull { it.recommended }
            val compared = countWord(record.approaches.size)
            when {
                record.choice != null -> "The approach is chosen. The Director is drafting."
                recommended == null -> "The Director compared $compared approaches."
                else -> "The Director compared $compared approaches and recommends ${recommended.name}. It goes on with that one " +
                    "unless you say otherwise."
            }
        }
        "Steelman" -> steelmanSentence(facts.stage)
        "Closure" -> closureSentence(facts.stage, record.log)
        "Proposed" -> proposedSentence(facts)
        else -> doneSentence(facts)
    }
    return when {
        endedAt == null -> sentence
        endedAt > 0 -> "$sentence The conversation that worked this design ended ${agoSentence(endedAt, facts.now)}."
        else -> "$sentence The conversation that worked this design has ended."
    }
}

// ---------- the log ----------

/** A part of a log line's sentence: plain words, an id in bold, or a command in code. */
internal sealed interface Phrase {
    data class Words(val text: String) : Phrase
    data class Bold(val text: String) : Phrase
    data class Code(val text: String) : Phrase
}

/** A log line as round 8 draws it: who made it, its sentence, and its reason under it. */
internal data class LogLineWords(val who: String, val sentence: List<Phrase>, val reason: String)

private fun slugsOf(ids: List<String>): String = listWords(ids.map(::slugOf))

private fun boldIds(ids: List<String>): List<Phrase> = buildList {
    ids.forEachIndexed { index, id ->
        if (index > 0) add(Phrase.Words(if (index == ids.lastIndex) " and " else ", "))
        add(Phrase.Bold(id))
    }
}

private val DISPOSITION_VERBS = mapOf("adopted" to "Adopted", "rejected" to "Rejected", "deferred" to "Deferred", "open" to "Reopened")

private val REVISED = Regex("^revised to version (\\d+)$")

/**
 * A log line as a sentence with its ids in bold, by what it records, and its reason: his words for a line he made, the
 * Director's reason for one it made. A line whose what this does not know says its what with its ids.
 */
internal fun logLineWordsOf(line: DesignLogRow, record: DesignRecordRow): LogLineWords {
    val who = whoOf(line.maker)
    val stage = record.stage
    val forYou = if (who == WHO_DIRECTOR) " for you" else ""
    val id = line.ids.firstOrNull().orEmpty()
    var reason = line.words
    fun words(text: String) = Phrase.Words(text)
    val sentence: List<Phrase> = when (line.what) {
        "asked" -> {
            reason = ""
            val asked = if (line.ids.isEmpty()) listOf(words("Asked a question")) else listOf(words("Asked ")) + boldIds(line.ids)
            asked + words(if (line.words.isEmpty()) "." else ": ${firstLine(line.words)}")
        }
        "answered" -> {
            val question = stage?.questions?.firstOrNull { it.key == id }
            val answer = question?.answer ?: line.words
            val settled = mutableListOf<Phrase>(words("Settled "), Phrase.Bold(id), words(": $answer."))
            if (question?.accepted == true && who == WHO_YOU) {
                settled += words(" You accepted the recommendation.")
                reason = ""
            } else if (who == WHO_YOU) {
                val quote = if (question?.maker?.kind == "owner_conversation") question.maker.quote else ""
                reason = if (quote.isNotEmpty() && quote != answer) quote else ""
            }
            settled
        }
        "approach recorded" -> {
            reason = ""
            listOf(words("Recorded an approach: ${line.words}."))
        }
        "approach chosen" -> {
            val approach = record.approaches.firstOrNull { it.seq.toString() == id }
            listOf(words("Chose the approach$forYou: ${approach?.name ?: id}."))
        }
        "delegated" -> listOf(words("Delegated this design’s decisions to the Director."))
        "disposed" -> {
            val item = stage?.ledger?.firstOrNull { it.id == id }
            val verb = DISPOSITION_VERBS[item?.disposition.orEmpty()] ?: "Decided"
            listOf(words("$verb ")) + boldIds(line.ids) + words("$forYou.")
        }
        "kept" -> listOf(words("Kept "), Phrase.Bold(id), words("$forYou."))
        "struck" -> {
            val removed = line.ids.drop(1)
            val struck = mutableListOf<Phrase>(words("Struck "), Phrase.Bold(id), words(forYou))
            if (removed.isNotEmpty()) {
                struck += words("; ")
                struck += boldIds(removed)
                struck += words(if (removed.size == 1) " goes with it." else " go with it.")
            } else {
                struck += words(".")
            }
            struck
        }
        "row written" -> listOf(words("Wrote ")) + boldIds(line.ids) + words(".")
        "row removed" -> listOf(words("Removed ")) + boldIds(line.ids) + words(".")
        "research started" -> {
            reason = ""
            listOf(words("Sent a scout: ${line.words}"))
        }
        "reproduce started" -> {
            reason = ""
            listOf(words("Started a reproduction: "), Phrase.Code(line.words))
        }
        "closure skipped" -> listOf(words("Skipped the steelman’s closure$forYou."))
        "steelman started" -> {
            val step = stage?.steps?.firstOrNull { it.step == id }
            listOf(words(if (step?.kind == "closure") "Started the steelman’s closure." else "Started the steelman’s discovery."))
        }
        "continued" -> {
            reason = ""
            listOf(words("Continued the design in a new conversation."))
        }
        "drafted" -> listOf(words("Drafted ${slugsOf(line.ids)}."))
        "proposed" -> listOf(words("Proposed ${slugsOf(line.ids)}."))
        "refused" -> listOf(words("The checks refused a write to ${slugsOf(line.ids)}."))
        "accepted" -> listOf(words("Accepted ${slugsOf(line.ids)}$forYou."))
        "set aside" -> listOf(words("Set ${slugsOf(line.ids)} aside$forYou."))
        "reopened" -> listOf(words("Reopened ${slugsOf(line.ids)}$forYou."))
        else -> {
            val revised = REVISED.find(line.what)
            if (revised != null) {
                listOf(words("Revised ${slugsOf(line.ids)} to v${revised.groupValues[1]}."))
            } else {
                listOf(words("${capital(line.what)}${if (line.ids.isEmpty()) "" else " "}")) + boldIds(line.ids) + words(".")
            }
        }
    }
    return LogLineWords(who, sentence, reason)
}

/** How many of a done design's newest log lines are drawn before the fold. */
internal const val DONE_LOG_LINES = 5

/** How many of a log's newest lines are drawn: all while the design is worked, the newest five once it is done. */
internal fun logShownOf(lines: Int, done: Boolean): Int = if (done) minOf(lines, DONE_LOG_LINES) else lines

// ---------- the delegation ----------

/** One table of Decided for you: its heading and the decision kinds of the record (internal/store/delegations.go) it holds. */
internal data class DecidedKind(val name: String, val kinds: List<String>)

/**
 * The tables of Decided for you, in round 8's order, then the two kinds round 8's scenarios did not draw, which D22's last
 * bullet adds: an approach it chose and closure it skipped. No decision made for him is left out.
 */
internal val DECIDED_KINDS = listOf(
    DecidedKind("Questions it settled", listOf("answer")),
    DecidedKind("Findings it decided", listOf("disposition")),
    DecidedKind("Added rows it kept or struck", listOf("keep", "strike")),
    DecidedKind("Contracts it accepted or set aside", listOf("accept", "set_aside")),
    DecidedKind("Approaches it chose", listOf("choice")),
    DecidedKind("Passes it skipped", listOf("closure_skip")),
)

/** What the Director did under the owner's delegations, or that nothing is decided under them yet. */
internal fun delegatedDidOf(record: DesignRecordRow): String {
    val decisions = record.delegations.flatMap { it.decisions }
    if (decisions.isEmpty()) return "Nothing is decided under it yet."
    fun count(vararg kinds: String) = decisions.count { it.kind in kinds }
    fun counted(count: Int, one: String, many: String) = "${countWord(count)} ${if (count == 1) one else many}"
    val parts = listOf(
        if (count("answer") == 0) "" else "settled ${counted(count("answer"), "question", "questions")}",
        if (count("disposition") == 0) "" else "decided ${counted(count("disposition"), "finding", "findings")}",
        if (count("keep", "strike") == 0) "" else "kept or struck ${counted(count("keep", "strike"), "added row", "added rows")}",
        if (count("accept") == 0) "" else "accepted ${counted(count("accept"), "contract", "contracts")}",
        if (count("choice") == 0) "" else "chose the approach",
        if (count("closure_skip") == 0) "" else "skipped closure",
    ).filter { it.isNotEmpty() }
    return "Under it the Director ${listWords(parts)}."
}
