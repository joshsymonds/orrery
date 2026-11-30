package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.EpicDetail
import java.time.ZoneId

// The words of a held thing's head on the phone sheet (round 8, D7, D11, D15), as web/src/heldhead.ts reads them: where a
// design or a contract stands, said as the pills of the head's second line, the tones of a design's face and of a contract's
// doc, read from how a contract of a design stands (standOf in DesignWords.kt). They are read from what the phone holds: a
// design's listed contracts with their epics' phases, the design's record once it is read, and a contract's listed row with
// its Get once that is read. Nothing here reads the wall clock: a clock is read at the now it is given.

/** One pill of a held head's second line: its [text], and the [tone] its tint takes. [WordTone.QUIET] is the plain pill. */
internal data class HeldPill(val text: String, val tone: WordTone)

/** The tone of one dot of a design's face: one dot per contract, in the contract's colour (round 8, design.js dotOf). */
internal enum class DotTone { DRAFT, QUIET, ATTENTION, LIVE, ENGINE, OK }

/**
 * The tint of a contract's doc mark: attention while it is proposed, live while it is revised, bad once the checks
 * refused it, ok once accepted, and aside, at ink 4, once set aside (round 8's cmark2).
 */
internal enum class ContractTone { ATTENTION, LIVE, BAD, OK, ASIDE }

// The stands of an epic said with "is": it is building, it is releasing.
private val movingStands = setOf(StandKey.BUILDING, StandKey.RELEASING)

// The stands of an accepted contract's epic a design's pills name one by one, after its count of what released and what
// is building.
private val namedStands = setOf(StandKey.RELEASING, StandKey.GAPS, StandKey.BLOCKED, StandKey.STOPPED, StandKey.CLOSED)

private const val STATE_PROPOSED = "proposed"
private const val STATE_ACCEPTED = "accepted"
private const val STATE_SET_ASIDE = "set_aside"
private const val MAKER_CONVERSATION = "conversation"

/**
 * Whether [design] is the stand-in the server makes for a contract proposed with no design: a design of one whose one
 * contract has the design's own id. A real design with one contract is not one (web/src/tree.ts standIn).
 */
internal fun isStandIn(design: DesignRow): Boolean =
    design.ofOne && design.contracts.size == 1 && design.contracts[0].id == design.id

/** A design's short name: its id past the last slash, as round 8 names a design by its face and its name (D22). */
internal fun designShortNameOf(design: DesignRow): String = design.id.substringAfterLast('/')

// A contract's dot from the tone of its node (round 8's dotOf): set aside, stopped or closed is hollow, refused is
// attention, and every other tone is its own.
private fun dotOfNode(node: NodeTone): DotTone = when (node) {
    NodeTone.ASIDE -> DotTone.DRAFT
    NodeTone.BAD, NodeTone.ATTENTION -> DotTone.ATTENTION
    NodeTone.LIVE -> DotTone.LIVE
    NodeTone.ENGINE -> DotTone.ENGINE
    NodeTone.OK -> DotTone.OK
    NodeTone.QUIET -> DotTone.QUIET
}

/** The dots of a design's face: one per contract, in position order, each in its contract's tone as listed. */
internal fun designDots(design: DesignRow): List<DotTone> =
    design.contracts.sortedBy { it.position }.map { dotOfNode(standOf(it, design.contracts).key.node) }

/** The tone a contract's doc takes in its work link: attention while proposed, ok once accepted, aside once set aside. */
internal fun contractFaceTone(contract: ContractRow): ContractTone = when (contract.state) {
    STATE_ACCEPTED -> ContractTone.OK
    STATE_SET_ASIDE -> ContractTone.ASIDE
    else -> ContractTone.ATTENTION
}

/** A held contract as its design holds it, with every contract of that design; one proposed with no design is held alone. */
internal class HeldContract(val contract: DesignContractRow, val contracts: List<DesignContractRow>)

// How a held contract stands, read as the design page reads it, with its Get when it is read. A contract no design holds
// stands by its listed state alone.
private fun standOfHeld(contract: ContractRow, get: ContractRecordRow?, held: HeldContract?): Stand {
    val listed = held?.contract ?: DesignContractRow(
        id = contract.id,
        title = contract.title,
        repository = contract.repository,
        state = contract.state,
        position = 1L,
        after = emptyList(),
        epic = "",
        epicPhase = "",
    )
    val gets = if (get == null) emptyMap() else mapOf(contract.id to get)
    return standOf(listed, held?.contracts ?: listOf(listed), gets)
}

/** The tint of a held contract's doc mark, as its stand's node reads. */
internal fun contractTone(contract: ContractRow, get: ContractRecordRow?, held: HeldContract?): ContractTone =
    when (standOfHeld(contract, get, held).key.node) {
        NodeTone.ATTENTION -> ContractTone.ATTENTION
        NodeTone.LIVE -> ContractTone.LIVE
        NodeTone.BAD -> ContractTone.BAD
        NodeTone.ASIDE -> ContractTone.ASIDE
        else -> ContractTone.OK
    }

// Whether the newest change of a Get's contract to accepted was made by the conversation for the owner, under his delegation.
private fun acceptedForYou(get: ContractRecordRow?): Boolean =
    get?.states?.lastOrNull { it.state == STATE_ACCEPTED }?.maker?.kind == MAKER_CONVERSATION

/**
 * The pills of a held contract's head: one pill, its stand, its version and how long ago it last changed, as "proposed ·
 * v1 · 6m". An accepted contract says, in place of the age, where its epic stands ("accepted · v2 · its epic is
 * building"), and "accepted for you" when the conversation accepted it under his delegation. A proposal the checks
 * refused says it was not proposed. [held] is the contract as its design holds it, when a design holds it. [now] is unix
 * seconds.
 */
internal fun contractPills(contract: ContractRow, get: ContractRecordRow?, held: HeldContract?, now: Long): List<HeldPill> {
    val stand = standOfHeld(contract, get, held)
    if (stand.key == StandKey.REFUSED) return listOf(HeldPill("${stand.words} · not proposed", stand.tone))
    val version = if (contract.version > 0) listOf("v${contract.version}") else emptyList()
    if (contract.state == STATE_ACCEPTED) {
        val epic = if (stand.key == StandKey.ACCEPTED) {
            emptyList()
        } else {
            listOf("its epic ${if (stand.key in movingStands) "is " else ""}${stand.words}")
        }
        val words = listOf(if (acceptedForYou(get)) "accepted for you" else "accepted") + version + epic
        return listOf(HeldPill(words.joinToString(" · "), WordTone.OK))
    }
    val age = ageWords(contract.changed, now)
    val words = listOf(stand.words) + version + listOfNotNull(age.takeIf { it.isNotEmpty() })
    return listOf(HeldPill(words.joinToString(" · "), stand.tone))
}

// The ids of the contracts the conversation accepted for the owner, under any of a design's delegations.
private fun acceptedByConversation(record: DesignRecordRow?): Set<String> =
    record?.delegations.orEmpty().flatMap { delegation ->
        delegation.decisions.filter { it.kind == "accept" }.map { it.ref }
    }.toSet()

// The pills of a design that has contracts, read from them and their epics. While any is proposed: how many are proposed
// when none is accepted, else how many are accepted and how many proposed. Once none is: released and the count when every
// accepted one has shipped, else how many released (or, with none released, accepted), then what is being built, and, by
// name, what is releasing or cannot go on. A contract set aside is named. Those the conversation accepted for the owner are
// counted as accepted for him, in the engine's tone.
private fun contractsPills(design: DesignRow, record: DesignRecordRow?): List<HeldPill> {
    val all = design.contracts
    val total = all.size
    val stands = all.map { it to standOf(it, all) }
    val proposed = all.count { it.state == STATE_PROPOSED }
    val accepted = all.filter { it.state == STATE_ACCEPTED }
    val forYou = accepted.count { it.id in acceptedByConversation(record) }
    val acceptedPill = if (forYou > 0) {
        HeldPill("$forYou accepted for you", WordTone.ENGINE)
    } else {
        HeldPill("${accepted.size} of $total accepted", WordTone.OK)
    }
    val asidePills = all.filter { it.state == STATE_SET_ASIDE }.map { HeldPill("${contractSlug(it.id)} set aside", WordTone.QUIET) }
    if (accepted.isEmpty() && proposed == 0) return listOf(HeldPill("set aside", WordTone.QUIET))
    if (proposed > 0) {
        if (accepted.isEmpty()) return listOf(HeldPill("${pluralOf(proposed, "contract")} proposed", WordTone.ATTENTION)) + asidePills
        return listOf(acceptedPill, HeldPill("$proposed proposed", WordTone.ATTENTION)) + asidePills
    }
    val released = stands.count { it.second.key == StandKey.RELEASED }
    if (released == accepted.size) return listOf(HeldPill("released · $released of $total", WordTone.OK)) + asidePills
    val pills = mutableListOf(if (released > 0) HeldPill("$released of $total released", WordTone.OK) else acceptedPill)
    val building = stands.filter { it.second.key == StandKey.BUILDING }
    when {
        building.size == 1 -> pills += HeldPill("${contractSlug(building[0].first.id)} is building", WordTone.LIVE)
        building.size > 1 -> pills += HeldPill("${building.size} building", WordTone.LIVE)
    }
    for ((contract, stand) in stands) {
        if (stand.key in namedStands) {
            val verb = if (stand.key in movingStands) "is " else ""
            pills += HeldPill("${contractSlug(contract.id)} $verb${stand.words}", stand.tone)
        }
    }
    return pills + asidePills
}

// The pills of a steelman pass, as it stands. Running, it is the pass and its clock; running after a step of it failed or
// came back blocked, it is that end and "running again". Used, its verdict in words: ready, a revision under way, or, for a
// discovery that asks for decisions, his decision while findings wait on him and the revision once none does. Come back
// blocked, or ended with no return, it says so.
private fun passPills(pass: Pass, stand: PassStand, stage: DesignStageRow, now: Long): List<HeldPill> {
    val name = if (pass == Pass.CLOSURE) "closure" else "steelman"
    return when (stand) {
        PassStand.None -> emptyList()
        is PassStand.Running -> if (stand.again == PassStand.Again.NONE) {
            listOf(HeldPill("steelman: ${pass.kind} · ${elapsedText(now - stand.step.created)}", WordTone.LIVE))
        } else {
            listOf(
                HeldPill(if (stand.again == PassStand.Again.BLOCKED) "$name: blocked" else "$name: the step failed", WordTone.BAD),
                HeldPill("running again", WordTone.LIVE),
            )
        }
        is PassStand.Blocked -> listOf(HeldPill("$name: blocked", WordTone.BAD))
        is PassStand.Failed -> listOf(HeldPill("$name: the step failed", WordTone.BAD))
        is PassStand.Used -> when (stand.verdict) {
            "READY" -> listOf(HeldPill("steelman: ready", WordTone.OK))
            "REVISE" -> listOf(HeldPill("revising after ${pass.kind}", WordTone.LIVE))
            "NEEDS_DECISION" -> if (waitingFindingsOf(stage).isNotEmpty()) {
                listOf(HeldPill("$name: needs your decision", WordTone.ATTENTION))
            } else {
                listOf(HeldPill("revising after ${pass.kind}", WordTone.LIVE))
            }
            else -> {
                val look = VERDICT_LOOKS[stand.verdict]
                val word = look?.word ?: stand.verdict
                val tone = look?.tone ?: WordTone.QUIET
                listOf(HeldPill("$name: $word", tone))
            }
        }
    }
}

// The pills of a design's research: how long it has run while a scout is out, and how many scouts ended with no return,
// saying they were started again when a later scout asks the same question. A design whose research has not begun says
// when it started, at the clock of [zone].
private fun researchPills(stage: DesignStageRow, created: Long, now: Long, zone: ZoneId): List<HeldPill> {
    val research = stage.steps.filter { it.kind == "research" || it.kind == "reproduce" }
    if (research.isEmpty()) return listOf(HeldPill("started ${noticeClockOf(created, zone)}", WordTone.LIVE))
    val pills = mutableListOf<HeldPill>()
    if (research.any { stepEndOf(it) == ResearchEnd.RUNNING }) {
        pills += HeldPill("research · ${ageWords(research.minOf { it.created }, now)}", WordTone.LIVE)
    }
    val failed = research.filter { stepEndOf(it) == ResearchEnd.FAILED }
    if (failed.isNotEmpty()) {
        val again = failed.all { step ->
            research.any { later -> later.kind == step.kind && later.subject == step.subject && later.created > step.created }
        }
        pills += HeldPill("${pluralOf(failed.size, "step")} failed${if (again) " · started again" else ""}", WordTone.BAD)
    }
    return pills
}

// The pills of a design that has no contracts yet, read from its record: what it is doing, then what it asks. What it is
// doing is its closure pass once it has one, else a closure the conversation skipped, else its discovery pass, else the
// drafting once an approach is chosen, else the approaches it compared, else its research. What it asks is its one open
// question by id, or how many are open.
private fun stagePills(design: DesignRow, record: DesignRecordRow, now: Long, zone: ZoneId): List<HeldPill> {
    val stage = record.stage ?: return emptyList()
    val closure = passStandOf(stage, Pass.CLOSURE)
    val discovery = passStandOf(stage, Pass.DISCOVERY)
    val doing = when {
        closure != PassStand.None -> passPills(Pass.CLOSURE, closure, stage, now)
        stage.closureSkipped -> listOf(HeldPill("closure: skipped", WordTone.QUIET))
        discovery != PassStand.None -> passPills(Pass.DISCOVERY, discovery, stage, now)
        record.choice != null -> listOf(HeldPill("drafting", WordTone.LIVE))
        record.approaches.isNotEmpty() ->
            listOf(HeldPill("${pluralOf(record.approaches.size, "approach", "approaches")} compared", WordTone.ATTENTION))
        else -> researchPills(stage, design.created, now, zone)
    }
    val open = stage.questions.filter { it.answered == 0L }
    val asks = when {
        open.size == 1 -> listOf(HeldPill("Q${open[0].id} is open", WordTone.ATTENTION))
        open.size > 1 -> listOf(HeldPill("${open.size} questions for you", WordTone.ATTENTION))
        else -> emptyList()
    }
    return doing + asks
}

/**
 * The pills of a held design's head, as the wireframe's designPills draws them: "decisions delegated", in the engine's
 * tone, first while he has handed its decisions to the conversation and nothing is accepted for him yet; then, with
 * contracts, where they and their epics stand, and without, what its stage is doing and what it asks. A design with no
 * contracts whose [record] is not read yet says nothing. [conversationEnded] adds that its conversation has ended while a
 * contract still waits on him. [now] is unix seconds; [zone] is the clock a start time is read in.
 */
internal fun designPills(
    design: DesignRow,
    record: DesignRecordRow?,
    now: Long,
    conversationEnded: Boolean,
    zone: ZoneId = ZoneId.systemDefault(),
): List<HeldPill> {
    val delegated = if (record != null && record.delegations.isNotEmpty() && acceptedByConversation(record).isEmpty()) {
        listOf(HeldPill("decisions delegated", WordTone.ENGINE))
    } else {
        emptyList()
    }
    if (design.contracts.isNotEmpty()) {
        val ended = if (conversationEnded && design.contracts.any { it.state == STATE_PROPOSED }) {
            listOf(HeldPill("its conversation ended", WordTone.QUIET))
        } else {
            emptyList()
        }
        return delegated + contractsPills(design, record) + ended
    }
    return if (record == null) emptyList() else delegated + stagePills(design, record, now, zone)
}

/** The pills of a held epic's head, as the wireframe's epicState draws them: its state, then what blocks it when something does. */
internal fun epicPills(detail: EpicDetail, now: Long): List<HeldPill> {
    val state = statePillOf(detail, now)
    val blocker = blockerPillOf(detail, now)
    return listOfNotNull(HeldPill(state.word, state.tone), blocker?.let { HeldPill(it.word, it.tone) })
}

/** How long ago [changed] was at [now], both unix seconds, in its largest whole unit: "30s", "6m", "3h", "2d"; empty for none. */
internal fun ageWords(changed: Long, now: Long): String {
    if (changed <= 0L) return ""
    val seconds = (now - changed).coerceAtLeast(0L)
    return when {
        seconds < 60 -> "${seconds}s"
        seconds < 3_600 -> "${seconds / 60}m"
        seconds < 86_400 -> "${seconds / 3_600}h"
        else -> "${seconds / 86_400}d"
    }
}
