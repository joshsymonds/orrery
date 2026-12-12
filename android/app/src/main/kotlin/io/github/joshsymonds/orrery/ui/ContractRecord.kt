package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import io.github.joshsymonds.orrery.api.ContractCallResult
import io.github.joshsymonds.orrery.api.ContractDecisionRow
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRowWriteRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDelegationRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicContractRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryRecord
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException
import java.time.ZoneId

// A contract's record, as round 8's contract page draws it (web/src/contractrecord.tsx): what the page draws from one
// Contracts.Get, worked out by contractViewOf, and ContractRecord, which reads the contract, sends the owner's presses and
// reads it again after each.

/** What the Director is doing to a row while it writes the next version: revising it, writing it, or removing it. */
internal enum class RowPending { CHANGING, ADDING, REMOVING }

/**
 * The body the page draws: a stored version's, or the [working] copy the Director is writing over [version]: its
 * [contract], its [requirements] and its [decisions].
 */
internal data class DrawnBody(
    val version: Long,
    val contract: EpicContractRow,
    val requirements: List<EpicRequirementRow>,
    val decisions: List<ContractDecisionRow>,
    val working: Boolean,
)

/**
 * The marks the drawn body wears: the rows open decisions [concerned]; whether the irreversible section is still
 * [unread], or was [read]; the rows the [version] changed, [changedRows]; what the Director is doing to each row,
 * [pending]; and the checks' refusals, by the row or field each concerns, [refused].
 */
internal data class DocMarks(
    val concerned: Set<String> = emptySet(),
    val unread: Boolean = false,
    val read: Boolean = false,
    val changedRows: Set<String> = emptySet(),
    val version: Long = 0L,
    val pending: Map<String, RowPending> = emptyMap(),
    val refused: Map<String, String> = emptyMap(),
)

/**
 * What the record holds of one addition of the version drawn: kept, or struck with the rows the version [removed] with
 * it, which the Director removes as the next version; each [by] who did it, when and in what words.
 */
internal sealed interface AdditionDecision {
    val by: MadeBy

    data class Kept(override val by: MadeBy) : AdditionDecision

    data class Struck(override val by: MadeBy, val removed: List<String>) : AdditionDecision
}

/** One version as the versions table draws it: its number, when, what changed, its words, its pass, and its marks. */
internal data class VersionLine(
    val version: Long,
    val at: String,
    val changedRows: List<String>,
    val words: String,
    val pass: VersionPass,
    val newest: Boolean,
    val drawn: Boolean,
)

/**
 * The decision line under the title (O.dline in contract.js): the [title]; the level of [care] and the failures that
 * set it, [careBy]; how many decisions are [open]; the [record] words, the base [commit] and [by] who
 * accepted or set it aside; the conversation that wrote it, [writer]; its [versions]; what it starts [after], null for a
 * contract in no design; and its epic's words, [epic], once accepted and made.
 */
internal data class DecisionLineView(
    val title: String,
    val care: String,
    val careBy: List<String>,
    val open: Int,
    val record: String,
    val commit: String,
    val by: MadeBy?,
    val writer: String?,
    val versions: List<VersionLine>,
    val after: List<AfterChip>?,
    val epic: String?,
)

/**
 * One chip of the band of a design's contracts (contract.js contractBand): the contract's [id], its short [name], the
 * short [words] of its stand in their [tone] (standOf), whether it is the [current] one, and the [rim] of its epic once
 * it has one.
 */
internal data class BandChip(
    val id: String,
    val name: String,
    val words: String,
    val tone: WordTone,
    val current: Boolean,
    val rim: EpicMarkModel?,
)

/**
 * Everything the contract page draws from one read. [body] is null when no version is proposed and nothing is being
 * written. [watch] is the version and the release steps, by the ids the server leaves them under, to mark shown once the
 * irreversible section is on screen; null when the server leaves none or the newest version is not drawn. [older] is the
 * version drawn and the newest while an older one is drawn. [conversation] is the conversation that wrote the contract.
 * [rated] is who set each failure row's rating, by the row's id: the newest of the ratings the record holds for it.
 */
internal data class ContractView(
    val id: String,
    val conversation: String,
    val body: DrawnBody?,
    val attending: Boolean,
    val frozen: Boolean,
    val drafting: Boolean,
    val marks: DocMarks,
    val additions: List<AdditionDecision?>,
    val asked: List<String>,
    val keeping: Boolean,
    val talking: Boolean,
    val questions: List<DesignQuestionRow>,
    val open: Int,
    val line: DecisionLineView,
    val reopened: String?,
    val older: Pair<Long, Long>?,
    val watch: Pair<Long, List<String>>?,
    val foot: FootState,
    val canSetAside: Boolean,
    val canReopen: Boolean,
    val band: List<BandChip>,
    val delegated: DelegatedView?,
    val rated: Map<String, MadeBy>,
)

/**
 * What [contractViewOf] reads: the contract's [record]; the [design] it belongs to as Designs.Get serves it and as the
 * designs list holds it, [listed]; the Gets of the design's other proposed contracts, [siblings]; the version the owner
 * [picked] to read, null for the newest; whether its conversation is [live]; whether a press is [sending] and whether that
 * press is an Accept, [accepting]; the [newer] version an Accept found, as the version read and the newest; whether the
 * contract has an epic, [epic], with the epic's detail when read; and the conversation's name, [writer]. [rimOf] and
 * [releaseTagOf] are the rim and the release tag of an epic, by its id, that the band's chips read.
 */
internal data class ContractInput(
    val record: ContractRecordRow,
    val design: DesignRecordRow? = null,
    val listed: DesignRow? = design?.design,
    val siblings: Map<String, ContractRecordRow> = emptyMap(),
    val picked: Long? = null,
    val live: Boolean = true,
    val sending: Boolean = false,
    val accepting: Boolean = false,
    val newer: Pair<Long, Long>? = null,
    val hasEpic: Boolean = false,
    val epic: EpicDetail? = null,
    val writer: String? = null,
    val zone: ZoneId = ZoneId.systemDefault(),
    val rimOf: (String) -> EpicMarkModel? = { null },
    val releaseTagOf: (String) -> String = { "" },
)

/** Each stored version as a body, oldest first. */
private fun bodiesOf(record: ContractRecordRow): List<DrawnBody> = record.versions.map {
    DrawnBody(it.version, it.contract, it.requirements, it.decisions, working = false)
}

/** The working copy as a body, or null when the contract has none. */
private fun workingOf(record: ContractRecordRow): DrawnBody? = record.stage.working?.let {
    DrawnBody(it.version, it.contract, it.requirements, it.decisions, working = true)
}

/**
 * The questions of the design that concern the contract [id]: the ones that name it, and the open ones of the whole
 * design, which name no contract and which the server leaves on every contract until they are answered. A question of the
 * whole design once answered is the design's, and is not drawn on each contract.
 */
internal fun concerningQuestions(questions: List<DesignQuestionRow>, id: String): List<DesignQuestionRow> =
    questions.filter { it.contract == id || (it.contract.isEmpty() && it.answered == 0L && it.answer.isEmpty()) }

/** The ids of a body's failures, requirements, premises and decisions. */
private fun rowIds(body: DrawnBody): List<String> =
    body.contract.failures.map { it.id } + body.requirements.map { it.id } + body.contract.premises.map { it.id } +
        body.decisions.map { it.id }

/** The working copy with the rows of the newest version it drops put back, so the document shows them being removed. */
private fun withRemoved(working: DrawnBody, newest: DrawnBody, removed: Set<String>): DrawnBody = working.copy(
    contract = working.contract.copy(
        failures = working.contract.failures + newest.contract.failures.filter { it.id in removed },
        premises = working.contract.premises + newest.contract.premises.filter { it.id in removed },
    ),
    requirements = working.requirements + newest.requirements.filter { it.id in removed },
    decisions = working.decisions + newest.decisions.filter { it.id in removed },
)

/**
 * What the Director is doing to each row while it writes the working copy over the newest version: the rows the copy
 * [changed] are being revised, the rows only the copy has are being written, and the rows only the newest has are being
 * removed.
 */
private fun pendingOf(working: DrawnBody, newest: DrawnBody?, changed: List<String>): Map<String, RowPending> {
    val pending = LinkedHashMap<String, RowPending>()
    val before = newest?.let(::rowIds).orEmpty().toSet()
    val after = rowIds(working).toSet()
    for (id in after) {
        if (id !in before && newest != null) {
            pending[id] = RowPending.ADDING
        } else if (id in changed) {
            pending[id] = RowPending.CHANGING
        }
    }
    for (id in before) if (id !in after) pending[id] = RowPending.REMOVING
    return pending
}

/**
 * What the record holds of each of [count] additions of [version]: an addition's newest keep or strike on its row A<n>,
 * with who made it, and for a struck addition the removals that name it. An addition with no such write is open, null.
 */
private fun decisionsOfAdditions(
    rows: List<ContractRowWriteRow>,
    version: Long,
    count: Int,
    delegations: List<DesignDelegationRow>,
    zone: ZoneId,
): List<AdditionDecision?> {
    val written = rows.filter { it.version == version }.sortedBy { it.seq }
    return List(count) { index ->
        val row = "A${index + 1}"
        val newest = written.lastOrNull { it.row == row }
        when (newest?.action) {
            "keep" -> AdditionDecision.Kept(writeMark(newest, "Kept", delegations, zone))
            "strike" -> AdditionDecision.Struck(
                writeMark(newest, "Struck", delegations, zone),
                removed = written.filter { it.action == "remove" && it.depends == row }.map { it.row },
            )
            else -> null
        }
    }
}

/**
 * When each addition of [body] was first asked about in the conversation: the time of the first version that held an
 * addition of the same words, or of the body's own version when none did.
 */
private fun askedOf(body: DrawnBody, versions: List<DrawnBody>, times: Map<Long, Long>, zone: ZoneId): List<String> =
    body.contract.additions.map { addition ->
        val first = versions.firstOrNull { version -> version.contract.additions.any { it.what == addition.what } }
        contractClock(times[first?.version ?: body.version] ?: 0L, zone)
    }

/** The checks' refusals of the drawn body, by the row or field each concerns, the field's name taken off the text. */
private fun refusedOf(record: ContractRecordRow): Map<String, String> =
    refusalsOf(record).associate { it.field to it.text.removePrefix("${it.field}: ") }

/** Whether every release step of [version], S1 to S[steps], was shown to the owner, by the Get's shown rows. */
private fun shownAll(record: ContractRecordRow, version: Long, steps: Int): Boolean {
    if (steps == 0) return false
    val shown = record.stage.shown.filter { it.version == version }.map { it.row }.toSet()
    return (1..steps).all { "S$it" in shown }
}

/** The decisions under the delegations that touch [contract]: the questions it carries the Director settled, and its acceptance. */
private fun contractDecisionsOf(design: DesignRecordRow, contract: String) = run {
    val carried = design.stage?.questions.orEmpty().filter { it.contract == contract }.map { it.key }.toSet()
    design.delegations.flatMap { it.decisions }
        .filter { (it.kind == "accept" && it.ref == contract) || (it.kind == "answer" && it.ref in carried) }
}

/**
 * The delegation banner on [contract], or null when no decision under the design's delegations touched it: each
 * delegation of the owner's with when and his words, then what the Director did to this contract.
 */
private fun delegatedOf(design: DesignRecordRow?, contract: String, zone: ZoneId): DelegatedView? {
    if (design == null || design.delegations.isEmpty()) return null
    val touched = contractDecisionsOf(design, contract)
    if (touched.isEmpty()) return null
    val settled = touched.filter { it.kind == "answer" }.map { it.ref }
    val accepted = touched.firstOrNull { it.kind == "accept" }
    val parts = listOfNotNull(
        settled.takeIf { it.isNotEmpty() }?.let { "settled ${listWords(it)}" },
        accepted?.let { "accepted this contract${if (it.time == 0L) "" else " at ${contractClock(it.time, zone)}"}" },
    )
    val marks = design.delegations.map {
        DelegationMark(it.seq, MadeBy(WHO_YOU, "Delegated", contractClock(it.time, zone), where = "", words = it.message, via = ""))
    }
    return DelegatedView(marks, "Under it the Director ${listWords(parts)}.")
}

/**
 * The band of the [listed] design's contracts in start order, with [id] current; each proposed one stands by its Get, and
 * a released one says the release tag its epic holds ([releaseTagOf], by the epic's id).
 */
private fun bandOf(
    listed: DesignRow?,
    id: String,
    record: ContractRecordRow?,
    siblings: Map<String, ContractRecordRow>,
    rimOf: (String) -> EpicMarkModel?,
    releaseTagOf: (String) -> String,
): List<BandChip> {
    // The stand-in of a contract proposed with no design is no design: its contract has no band (audit 1 H12).
    val design = listed?.takeUnless(::isStandIn) ?: return emptyList()
    val gets = if (record == null) siblings else siblings + (id to record)
    return inStartOrder(design).map { contract ->
        val stand = standOf(contract, design.contracts, gets, contract.epic.takeIf { it.isNotEmpty() }?.let(releaseTagOf).orEmpty())
        val rim = contract.epic.takeIf { it.isNotEmpty() }?.let { epic -> rimOf(epic) ?: epicMarkOf(emptyList(), "") }
        BandChip(contract.id, contractSlug(contract.id), stand.words, stand.tone, contract.id == id, rim)
    }
}

/**
 * What the contract page draws from [input] (web/src/contractrecord.tsx). It draws the working copy while the Director
 * writes one, with the rows it revises, writes and removes marked, the newest version otherwise, or an older version the
 * owner picked, read-only. What is left to settle is the server's: the bar's words and whether Accept opens come from the
 * Get's left, and the release steps to mark shown are the ones it leaves, by the ids it names them by.
 */
internal fun contractViewOf(input: ContractInput): ContractView {
    val record = input.record
    val zone = input.zone
    val contract = record.contract
    val proposed = contract.state == "proposed"
    val accepted = contract.state == "accepted"
    val versions = bodiesOf(record)
    val newestBody = versions.lastOrNull()
    val newest = newestVersion(record)
    val pickedBody = input.picked?.let { picked -> versions.firstOrNull { it.version == picked } }
    val working = if (proposed) workingOf(record) else null
    val shown = pickedBody ?: working ?: newestBody
    val isNewest = pickedBody == null || pickedBody.version == newestBody?.version
    val left = leftOf(record.stage.left)
    val attending = proposed && isNewest && shown != null
    val steps = input.design?.stage?.steps.orEmpty()
    val delegations = input.design?.delegations.orEmpty()
    val member = input.listed?.contracts?.firstOrNull { it.id == contract.id }
    // An epic's release tag: the contract's own epic's from its detail when read, any other's as the caller holds it.
    val releaseTagOf: (String) -> String = { epic -> input.epic?.epic?.takeIf { it.id == epic }?.releaseTag ?: input.releaseTagOf(epic) }

    val struckRemoving = decisionsOfAdditions(
        record.stage.writes,
        newest?.version ?: 0L,
        newestBody?.contract?.additions?.size ?: 0,
        delegations,
        zone,
    ).filterIsInstance<AdditionDecision.Struck>().flatMap { it.removed }
    var drawn = shown
    var pending: Map<String, RowPending> = emptyMap()
    if (shown != null && shown.working) {
        pending = pendingOf(shown, newestBody, record.stage.working?.changedRows.orEmpty())
        val removed = pending.filterValues { it == RowPending.REMOVING }.keys
        drawn = if (newestBody == null) shown else withRemoved(shown, newestBody, removed)
    } else if (attending) {
        pending = struckRemoving.associateWith { RowPending.REMOVING }
    }
    val changedRows = if (shown == null || shown.working) {
        emptyList()
    } else {
        record.versions.firstOrNull { it.version == shown.version }?.changedRows.orEmpty()
    }
    val marks = DocMarks(
        concerned = drawn?.let { concernedRows(it.decisions) }.orEmpty(),
        unread = attending && left.unshown.isNotEmpty(),
        read = shown != null && drawn != null && shownAll(record, shown.version, drawn.contract.releaseSteps.size),
        changedRows = changedRows.toSet(),
        version = shown?.version ?: 0L,
        pending = pending,
        refused = if (attending || newest == null) refusedOf(record) else emptyMap(),
    )
    val questions = concerningQuestions(input.design?.stage?.questions.orEmpty(), contract.id)
    val additions = drawn?.let {
        decisionsOfAdditions(
            record.stage.writes,
            pickedBody?.version ?: newest?.version ?: 0L,
            it.contract.additions.size,
            delegations,
            zone,
        )
    }.orEmpty()
    val times = record.versions.associate { it.version to it.time }
    val waitsForNext = attending && shown?.working == false && additions.any { it is AdditionDecision.Struck }
    // The decisions still open: the drawn body's own and the questions it carries, and never fewer than the server leaves,
    // which counts a carried question before the design's record is read.
    val openDrawn = (drawn?.decisions?.count { it.answer.isEmpty() } ?: 0) + questions.count { it.answer.isEmpty() }
    val open = if (attending) maxOf(openDrawn, left.decisions.size) else 0
    val careBy = drawn?.contract?.failures?.filter { it.rating == drawn.contract.care }?.map { it.id }.orEmpty()

    val byMark = when (contract.state) {
        "accepted" -> changeMark(record, "accepted", "Accepted", delegations, zone)
        "set_aside" -> changeMark(record, "set_aside", "Set aside", delegations, zone)
        else -> null
    }
    val epicWords = if (accepted && input.hasEpic) epicLineWords(member, input.listed, record, input.epic) else null
    val line = DecisionLineView(
        title = drawn?.contract?.title ?: contract.title,
        care = drawn?.contract?.care ?: contract.care,
        careBy = careBy,
        open = open,
        record = recordWords(record, steps, zone),
        commit = drawn?.contract?.base.orEmpty(),
        by = byMark,
        writer = if (versions.isEmpty() && record.stage.working == null) null else input.writer,
        versions = record.versions.reversed().map { version ->
            VersionLine(
                version = version.version,
                at = contractClock(version.time, zone),
                changedRows = version.changedRows,
                words = version.words,
                pass = passOf(version.readBy, steps),
                newest = version.version == newest?.version,
                drawn = shown?.working == false && version.version == shown.version,
            )
        },
        after = if (member != null && input.listed != null) afterChipsOf(member, input.listed.contracts) else null,
        epic = epicWords,
    )

    val lastAside = record.states.lastOrNull { it.state == "set_aside" }
    val lastAccept = record.states.lastOrNull { it.state == "accepted" }
    val ready = shown != null && acceptable(record, shown.version, input.sending)
    val foot = when {
        accepted -> FootState.Accepted(lastAccept?.version ?: newest?.version ?: 0L, byMark, input.hasEpic)
        contract.state == "set_aside" -> FootState.Aside(contractClock(lastAside?.time ?: 0L, zone), byMark)
        input.newer != null -> FootState.Newer(input.newer.first, input.newer.second)
        newest == null -> FootState.Drafting
        input.accepting -> FootState.Sending(newest.version)
        left.revising || shown?.working == true || waitsForNext -> FootState.Revising(newest.version)
        !input.live -> FootState.Ended(newest.version, ready)
        ready -> FootState.Ready(newest.version)
        else -> FootState.Closed(if (isNewest) leftWords(left) else emptyList())
    }
    val watching = attending && working == null && left.unshown.isNotEmpty() && newestBody != null

    return ContractView(
        id = contract.id,
        conversation = contract.conversation,
        body = drawn,
        attending = attending,
        frozen = !proposed,
        drafting = newest == null,
        marks = marks,
        additions = additions,
        asked = drawn?.let { askedOf(it, versions, times, zone) }.orEmpty(),
        keeping = input.live && attending && shown?.working == false,
        talking = input.live && attending,
        questions = questions,
        open = open,
        line = line,
        reopened = reopenedOf(record)?.let { reopenedWords(it, zone) },
        older = if (!isNewest && pickedBody != null && newest != null) pickedBody.version to newest.version else null,
        watch = if (watching && newestBody != null) newestBody.version to left.unshown else null,
        foot = foot,
        canSetAside = isNewest && (proposed || (accepted && !input.hasEpic)) && newest != null,
        canReopen = isNewest && contract.state == "set_aside",
        band = bandOf(input.listed, contract.id, record, input.siblings, input.rimOf, releaseTagOf),
        delegated = delegatedOf(input.design, contract.id, zone),
        rated = record.stage.rated.associate { it.row to ratedMarkOf(it, zone) },
    )
}

/** The note at the top of a reopened contract: when it was reopened, and when it was set aside with what words. */
private fun reopenedWords(reopened: Reopened, zone: ZoneId): String {
    val words = reopened.aside.words
    return "Reopened ${contractClock(reopened.reopen.time, zone)}. It was set aside at " +
        "${contractClock(reopened.aside.time, zone)}${if (words.isEmpty()) "." else ": “$words”"}"
}

/**
 * The epic's words in the decision line: where it stands, by its design's listing, with how many of its requirements are
 * proven, or, for a contract its design does not list, the epic's own state; a released epic with the release tag it holds.
 */
private fun epicLineWords(
    member: DesignContractRow?,
    listed: DesignRow?,
    record: ContractRecordRow,
    epic: EpicDetail?,
): String {
    val requirements = epic?.requirements.orEmpty()
    val proven = if (requirements.isEmpty()) "" else " · ${requirements.count { it.state == "proven" }} of ${requirements.size} proven"
    val releaseTag = epic?.epic?.releaseTag.orEmpty()
    if (member == null || listed == null) {
        val state = epic?.let(::epicStateOf).orEmpty()
        return "${if (state == "released") releasedWordsOf(releaseTag) else state.ifEmpty { "accepted" }}$proven"
    }
    val state = standOf(member, listed.contracts, mapOf(member.id to record), releaseTag).words
    return if (state.startsWith("waits")) state else "$state$proven"
}

/** What a contract's read on its page has found: nothing yet, its record with its epic once accepted, none, or a failure. */
private sealed interface RecordRead {
    data object Loading : RecordRead

    data class Read(val record: ContractRecordRow, val epic: EpicDetail?, val delivery: DeliveryRecord?) : RecordRead

    data object Missing : RecordRead

    data class Failed(val reason: String) : RecordRead
}

/** What the record says while no version is proposed and nothing is being written. */
internal const val NOT_PROPOSED = "Not proposed yet. The Director is still drafting it; it can be read here once it is proposed."

/** What the record says while its first read is out. */
internal const val READING_CONTRACT = "Reading the contract…"

/** What the record says when its read failed. */
internal const val CONTRACT_UNAVAILABLE = "contract unavailable"

/** The writer's name while the conversation that wrote the contract is not listed. */
private const val WRITER_UNNAMED = "its conversation"

private const val MILLIS_PER_SECOND = 1000L

/**
 * The ways out of a contract's record: the conversation about it, [onTalk], while that conversation is live; a row's About,
 * [onAbout], named by its row across the design, with the row whose About the dock holds, [aboutId], drawn lit; the epic
 * it became, [onOpenEpic]; the conversation that wrote it, [onOpenWriter]; another contract of its design, [onOpenContract];
 * and its design, [onOpenDesign], which the delegation banner's link opens.
 */
internal class RecordWays(
    val onTalk: (() -> Unit)? = null,
    val onAbout: ((RowAbout) -> Unit)? = null,
    val aboutId: String? = null,
    val onOpenEpic: ((String) -> Unit)? = null,
    val onOpenWriter: ((String) -> Unit)? = null,
    val onOpenContract: ((String) -> Unit)? = null,
    val onOpenDesign: (() -> Unit)? = null,
    val openDesignById: ((String) -> Unit)? = null,
)

/**
 * A contract drawn as round 8's contract page, read from Contracts.Get (web/src/contractrecord.tsx): its band, its decision
 * line, its work once accepted, its document, and the accept bar that accepts it, sets it aside or reopens it. It is read
 * again each time [stamp] changes, as when a question it carries is answered in its design. [design] is the design it
 * belongs to, as Designs.Get serves it, and [listed] as the designs list holds it; [thread] draws one of the design's
 * questions. [live] is whether the conversation that works it is live; [writerOf] names the conversation that wrote it, by
 * its id, and is called off the main thread. [now], in unix seconds, is what a held requirement's wait reads. [missing],
 * when given, is drawn in place of the not-proposed note for a contract Contracts.Get does not hold. [onRead] is given each
 * Get as it lands, so what holds the contract's head reads the same one. [rimOf] is the rim of an epic, by its id, that
 * a band chip leads with, when the caller holds its detail, and [releaseTagOf] the release tag that epic holds. [reveal]
 * is the row the page opens at, brought into view once drawn in place of an accepted contract's work; null opens it as it
 * always opens.
 *
 * Accept re-reads the contract at the press and sends one Accept only while it is still proposed at the version drawn; a
 * newer version sends nothing and says so. Set aside, Reopen, Keep, Strike and an answer to one of its own decisions each
 * send one call, nothing shows done until it answers, and a refusal's reason is shown in the bar, in the addition's row
 * for a Keep or Strike, or in the decision's block for an answer. The release steps
 * the server leaves unshown are marked shown once the irreversible section is on screen.
 */
@Composable
internal fun ContractRecord(
    client: OrreryClient,
    id: String,
    design: DesignRecordRow?,
    listed: DesignRow?,
    live: Boolean,
    writerOf: (String) -> String?,
    ways: RecordWays,
    thread: @Composable (DesignQuestionRow) -> Unit,
    modifier: Modifier = Modifier,
    stamp: Any? = null,
    now: () -> Long = { System.currentTimeMillis() / MILLIS_PER_SECOND },
    missing: (@Composable () -> Unit)? = null,
    onRead: (ContractRecordRow) -> Unit = {},
    rimOf: (String) -> EpicMarkModel? = { null },
    releaseTagOf: (String) -> String = { "" },
    reveal: String? = null,
) {
    val scope = rememberCoroutineScope()
    var read by remember(id) { mutableStateOf<RecordRead>(RecordRead.Loading) }
    var writer by remember(id) { mutableStateOf<String?>(null) }
    var siblings by remember(id) { mutableStateOf<Map<String, ContractRecordRow>>(emptyMap()) }
    var picked by remember(id) { mutableStateOf<Long?>(null) }
    var sending by remember(id) { mutableStateOf(false) }
    var accepting by remember(id) { mutableStateOf(false) }
    var error by remember(id) { mutableStateOf("") }
    var newer by remember(id) { mutableStateOf<Pair<Long, Long>?>(null) }
    var additionRefusal by remember(id) { mutableStateOf<Pair<Int, String>?>(null) }
    var decisionRefusal by remember(id) { mutableStateOf<Pair<String, String>?>(null) }
    var asideOpen by remember(id) { mutableStateOf(false) }
    var words by remember(id) { mutableStateOf("") }
    // The version and rows a mark was sent for, so a section that stays on screen marks them once.
    var marked by remember(id) { mutableStateOf<Pair<Long, List<String>>?>(null) }

    LaunchedEffect(id, stamp) { read = readRecord(client, id) }
    val proposedSiblings = listed?.contracts.orEmpty().filter { it.id != id && it.state == "proposed" }.map { it.id }
    LaunchedEffect(id, proposedSiblings, stamp) {
        siblings = proposedSiblings.mapNotNull { sibling ->
            try {
                withContext(Dispatchers.IO) { client.contract(sibling) }?.let { sibling to it }
            } catch (_: IOException) {
                null
            }
        }.toMap()
    }

    // reload draws the contract again, at its newest, once a write has changed it.
    suspend fun reload() {
        read = readRecord(client, id)
    }

    // send runs one press: nothing shows done until it answers, and a refusal's reason shows in the bar.
    fun send(what: String, call: suspend () -> Unit) {
        if (sending) return
        sending = true
        error = ""
        scope.launch {
            try {
                call()
            } catch (refused: CallRefused) {
                error = refusalWords(what, refused.reason)
            } catch (failure: IOException) {
                error = refusalWords(what, failure.message)
            } finally {
                sending = false
                accepting = false
            }
        }
    }

    val current = read
    val conversation = (current as? RecordRead.Read)?.record?.contract?.conversation.orEmpty()
    LaunchedEffect(conversation) {
        writer = if (conversation.isEmpty()) {
            null
        } else {
            try {
                withContext(Dispatchers.IO) { writerOf(conversation) } ?: WRITER_UNNAMED
            } catch (_: IOException) {
                WRITER_UNNAMED
            }
        }
    }
    if (current !is RecordRead.Read) {
        // The band is read from the design's listing, so it stands while the contract is read, or cannot be.
        val band = bandOf(listed, id, null, siblings, rimOf, releaseTagOf)
        val note: @Composable (Modifier) -> Unit = { noteModifier ->
            if (current == RecordRead.Missing && missing != null) missing() else ContractPageNote(current, noteModifier, ways.onTalk)
        }
        if (band.isEmpty()) {
            note(modifier)
        } else {
            Column(modifier = modifier) {
                Box(Modifier.padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight)) { ContractBand(band, ways.onOpenContract) }
                note(Modifier)
            }
        }
        return
    }
    val record = current.record
    val epic = current.epic
    val delivery = current.delivery
    val plan = delivery?.plan?.takeIf {
        it.revision > 0 && it.changesCount > 0 && it.version == record.contract.version && delivery.version == it.version
    }
    // An exception belongs to exactly this Plan and the wording the owner saw. A new record starts unchecked.
    var selected by remember(delivery) { mutableStateOf(emptySet<String>()) }
    val exceptions = if (plan == null) emptyList() else delivery?.openItemsList.orEmpty().map { it.ref }
    val acceptedOpen = exceptions.filter { it in selected }
    val outstanding = exceptions.filterNot { it in selected }
    // Only a Design question can appear in both reads. Decisions, additions, refused writes and unread steps
    // remain in the normal acceptance check even when their displayed ref matches a ledger id.
    val left = record.stage.left.filterNot { it.kind == "question" && it.ref in acceptedOpen }
    val shownRecord = if (left == record.stage.left) record else record.copy(stage = record.stage.copy(left = left))
    LaunchedEffect(record) { onRead(record) }
    val view = contractViewOf(
        ContractInput(
            record = shownRecord,
            design = design,
            listed = listed,
            siblings = siblings,
            picked = picked,
            live = live,
            sending = sending,
            accepting = accepting,
            newer = newer,
            hasEpic = epic != null,
            epic = epic,
            writer = writer,
            rimOf = rimOf,
            releaseTagOf = releaseTagOf,
        ),
    )

    // The server checks both versions and the pending question. Re-read on a refusal or a lost response;
    // never infer that an unanswered write did or did not land.
    suspend fun settle(shown: DeliveryRecord, action: String, reason: String, quote: String = "") {
        try {
            val open = if (action == "begin") acceptedOpen else emptyList()
            withContext(Dispatchers.IO) { client.decideDelivery(shown, action, reason, quote, open) }
        } catch (failure: IOException) {
            error = "Decision not confirmed: ${failureWords(failure.message)}"
        }
        reload()
    }

    val accept: () -> Unit = {
        if (!sending && delivery != null && plan != null && outstanding.isEmpty()) {
            val drawn = view.body?.version ?: 0L
            accepting = true
            send("Not accepted") {
                val reread = withContext(Dispatchers.IO) { client.contract(id) } ?: throw IOException(CONTRACT_UNAVAILABLE)
                when (val step = acceptStep(drawn, reread)) {
                    is AcceptStep.Redraw -> if (step.record.contract.state == "proposed") {
                        read = readDelivery(client, step.record)
                        picked = drawn
                        val arrived = newestVersion(step.record)?.version ?: drawn
                        newer = if (arrived == drawn) null else drawn to arrived
                    } else {
                        reload()
                    }
                    AcceptStep.Send -> if (reread.stage.left != record.stage.left) {
                        read = readDelivery(client, reread)
                        error = "Open items changed. Review them before accepting."
                    } else {
                        settle(delivery, "begin", "Accept agreement v$drawn and start Plan ${plan.revision}")
                    }
                }
            }
        }
    }
    val decide: (Int, (String) -> ContractCallResult) -> Unit = { index, call ->
        if (!sending) {
            sending = true
            error = ""
            additionRefusal = null
            scope.launch {
                try {
                    when (val result = withContext(Dispatchers.IO) { call("A${index + 1}") }) {
                        is ContractCallResult.Refused -> additionRefusal = index to failureWords(result.reason)
                        is ContractCallResult.Done -> reload()
                    }
                } catch (failure: IOException) {
                    additionRefusal = index to failureWords(failure.message)
                } finally {
                    sending = false
                }
            }
        }
    }
    // answerDecision answers one open decision through Contracts.Answer, with the owner's words or, with accept, its
    // recommendation, then reads the record again, so the decision draws settled. A refusal is drawn in that decision's
    // block, and nothing shows done until the call answers.
    val answerDecision: (String, String, Boolean) -> Unit = { decision, answer, accept ->
        if (!sending) {
            sending = true
            error = ""
            decisionRefusal = null
            scope.launch {
                try {
                    when (val result = withContext(Dispatchers.IO) { client.answerContractDecision(id, decision, answer, accept) }) {
                        is ContractCallResult.Refused -> decisionRefusal = decision to refusalWords(NOT_ANSWERED, result.reason)
                        is ContractCallResult.Done -> reload()
                    }
                } catch (failure: IOException) {
                    decisionRefusal = decision to refusalWords(NOT_ANSWERED, failure.message)
                } finally {
                    sending = false
                }
            }
        }
    }
    val markShown: (Long, List<String>) -> Unit = { version, rows ->
        if (marked != version to rows) {
            marked = version to rows
            scope.launch {
                try {
                    val done = withContext(Dispatchers.IO) { client.markShown(id, version, rows) }
                    if (done.isEmpty()) error = refusalWords("Not marked as read", null) else reload()
                } catch (failure: IOException) {
                    error = refusalWords("Not marked as read", failure.message)
                }
            }
        }
    }
    val readNewest: () -> Unit = {
        picked = null
        newer = null
    }
    val name = contractSlug(id)
    val proposed = record.contract.state == "proposed"
    val startAccepted = record.contract.state == "accepted" && plan != null && delivery?.acceptedPlan == 0L && view.older == null
    val actions = FootActions(
        onTalk = if (live && proposed) ways.onTalk else null,
        onSetAside = if (view.canSetAside && !sending && (proposed || plan == null)) {
            { asideOpen = true }
        } else {
            null
        },
        onAccept = when {
            proposed -> accept
            startAccepted && delivery != null && plan != null -> {
                { send("Start not confirmed") { settle(delivery, "begin", "Start Plan ${plan.revision} for accepted agreement v${delivery.version}") } }
            }
            else -> null
        },
        planRevision = if (proposed || startAccepted) plan?.revision ?: 0L else null,
        sending = sending,
        deliveryStatus = if (delivery != null && plan != null && !proposed) delivery.summary() else null,
        outstanding = outstanding,
        acceptedOpen = acceptedOpen,
        onRefreshPlan = { send("Refresh failed") { reload() } },
        onReadNewer = readNewest,
        onOpenEpic = if (epic != null) ways.onOpenEpic?.let { open -> { open(id) } } else null,
        onReopen = if (view.canReopen && !sending) {
            {
                send("Not reopened") {
                    landed(withContext(Dispatchers.IO) { client.reopenContract(id) })
                    reload()
                }
            }
        } else {
            null
        },
        onAsideWords = { words = it },
        onAsideCancel = {
            asideOpen = false
            words = ""
            error = ""
        },
        onAsideSend = {
            send("Not set aside") {
                landed(withContext(Dispatchers.IO) { client.setAsideContract(id, words.trim()) })
                asideOpen = false
                words = ""
                reload()
            }
        },
    )
    ContractPage(
        view = view,
        parts = PageParts(
            thread = thread,
            onKeep = { index -> decide(index) { addition -> client.keepAddition(id, addition) } },
            onStrike = { index -> decide(index) { addition -> client.strikeAddition(id, addition) } },
            sending = sending,
            additionRefusal = additionRefusal,
            answering = if (live && view.attending) {
                DecisionAnswering(
                    sending = sending,
                    refusal = decisionRefusal,
                    onWords = { decision, words -> answerDecision(decision, words, false) },
                    onAccept = { decision -> answerDecision(decision, "", true) },
                )
            } else {
                null
            },
            onShown = markShown,
            onPick = { version ->
                picked = if (version == newestVersion(record)?.version) null else version
                newer = null
            },
            onReadNewest = readNewest,
            ways = ways,
            work = if (delivery != null && delivery.hasPlan() && view.older == null && plan != null) {
                {
                    DeliveryPanel(
                        client = client,
                        record = delivery,
                        versions = record.versions,
                        proposed = proposed,
                        selected = selected,
                        toggle = { ref -> selected = if (ref in selected) selected - ref else selected + ref },
                        ways = ways,
                        sending = sending,
                        refresh = { send("Refresh failed") { reload() } },
                        answer = { action, reason, quote -> send("Decision not confirmed") { settle(delivery, action, reason, quote) } },
                    )
                }
            } else if (record.contract.state == "accepted" && record.stage.work.isNotEmpty()) {
                {
                    val work: @Composable () -> Unit = {
                        ContractWork(
                            work = record.stage.work,
                            epic = epic?.let { WorkEpic(name, statePillOf(it, now()), onOpen = actions.onOpenEpic) },
                            detail = epic,
                            now = now(),
                        )
                    }
                    if (reveal == null) OpensHere(work) else work()
                }
            } else {
                null
            },
            foot = {
                ContractAcceptBar(
                    state = view.foot,
                    actions = actions,
                    error = error,
                    aside = if (asideOpen) AsideForm(name, asideSentence(id, listed), words, sending) else null,
                )
            },
            reveal = reveal,
        ),
        modifier = modifier,
    )
}

/** What the page opens on, brought into view once: an accepted contract's work. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun OpensHere(content: @Composable () -> Unit) {
    val requester = remember { BringIntoViewRequester() }
    LaunchedEffect(Unit) { requester.bringIntoView() }
    Box(modifier = Modifier.bringIntoViewRequester(requester)) { content() }
}

/** What a decision's block says when an answer to it did not land, before the reason. */
private const val NOT_ANSWERED = "Not answered"

/** A call the server refused, with its [reason]. */
private class CallRefused(val reason: String) : Exception(reason)

/** Throws the refusal of a refused [result], so the press that sent it says why. */
private fun landed(result: ContractCallResult) {
    if (result is ContractCallResult.Refused) throw CallRefused(result.reason)
}

/** What the bar says when a press was refused: what was not done, the server's reason, and that nothing changed. */
private fun refusalWords(what: String, reason: String?): String {
    val why = reason.orEmpty().trim().removeSuffix(".")
    return if (why.isEmpty()) "$what. Nothing changed." else "$what: $why. Nothing changed."
}

/** The words a failed call shows: its own message, or that the contract is unavailable without one. */
private fun failureWords(message: String?): String = if (message.isNullOrEmpty()) CONTRACT_UNAVAILABLE else message

/** Reads the contract [id] off the main thread: its record, and its epic once it is accepted, the epic it became. */
private suspend fun readRecord(client: OrreryClient, id: String): RecordRead = try {
    withContext(Dispatchers.IO) {
        val record = client.contract(id) ?: return@withContext RecordRead.Missing
        readDelivery(client, record)
    }
} catch (failure: IOException) {
    RecordRead.Failed(failure.message.orEmpty())
}

private suspend fun readDelivery(client: OrreryClient, record: ContractRecordRow): RecordRead.Read = withContext(Dispatchers.IO) {
    val id = record.contract.id
    val delivery = if (record.contract.version > 0L) {
        client.delivery(DeliveryGetRequest.newBuilder().setContract(id).build())
    } else {
        null
    }
    val epic = if (record.contract.state == "accepted" && delivery?.hasPlan() != true) client.epic(id) else null
    RecordRead.Read(record, epic, delivery)
}

/**
 * The page while there is no record to draw: reading it; not proposed yet, with the drafting bar, for a contract the
 * server does not hold proposed; or unavailable, with the read's reason.
 */
@Composable
private fun ContractPageNote(read: RecordRead, modifier: Modifier, onTalk: (() -> Unit)?) {
    Column(
        modifier = modifier.padding(OrreryTokens.Space.sixteen).testTag(CONTRACT_PAGE_TAG),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.twelve),
    ) {
        when (read) {
            RecordRead.Loading -> InlineNote(READING_CONTRACT, NoteTone.Quiet)
            RecordRead.Missing -> {
                InlineNote(NOT_PROPOSED, NoteTone.Quiet)
                ContractAcceptBar(FootState.Drafting, FootActions(onTalk = onTalk, onAccept = {}))
            }
            is RecordRead.Failed -> InlineNote(
                listOf(CONTRACT_UNAVAILABLE, read.reason).filter { it.isNotEmpty() }.joinToString(" "),
                NoteTone.Error,
                icon = true,
            )
            is RecordRead.Read -> Unit
        }
    }
}
