package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import io.github.joshsymonds.orrery.api.ContractRequirementTaskRow
import io.github.joshsymonds.orrery.api.ContractRequirementWorkRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** The tag of the work's root node, the section of a contract that shows its epic's work (O.contractWork in contract.js). */
internal const val CONTRACT_WORK_TAG = "contract-work"

/** The tag of the work's door to its epic: the epic's rim, name and state, a sentence, and "open the epic". */
internal const val WORK_DOOR_TAG = "work-door"

/** The tag prefix of one requirement's row in the work, followed by the requirement's id (O.contractWork in contract.js). */
internal const val WORK_ROW_TAG_PREFIX = "work-row:"

/** Semantics key: where the work on a requirement stands, on its row's state chip. */
internal val ReachedKey = SemanticsPropertyKey<WorkReached>("WorkReached")

/**
 * Where the work on a requirement stands: the five states an epic's rim is toned by (DECISIONS C6), so a segment of the
 * rim and a row of the work are the same fact. Each has its [word], [tone] and [glyph] (contract.js RSTATE).
 */
internal enum class WorkReached(val word: String, val tone: ChipTone, val glyph: Glyph?) {
    PROVEN("proven", ChipTone.Ok, Glyph.CHECK),
    FLIGHT("being worked", ChipTone.Live, null),
    HELD("held on you", ChipTone.Attention, Glyph.QUESTION),
    FAILED("failed", ChipTone.Bad, Glyph.CROSS),
    NOT_REACHED("not reached", ChipTone.Neutral, null),
}

/**
 * Where a requirement stands: from the epic's detail when it holds the requirement, which alone says it is held on the
 * owner, and else from the state serve gives its work.
 */
internal fun workReachedOf(work: ContractRequirementWorkRow, requirement: EpicRequirementRow?): WorkReached =
    when (requirement?.state?.takeIf { it.isNotEmpty() } ?: work.state) {
        "proven" -> WorkReached.PROVEN
        "in_flight", "being worked" -> WorkReached.FLIGHT
        "held" -> WorkReached.HELD
        "failed" -> WorkReached.FAILED
        else -> WorkReached.NOT_REACHED
    }

/**
 * How the requirements stand, in one sentence: how many are proven, being worked on, held on the owner, failed and not
 * started, in that order, the states with none left out. "One requirement is proven, two are being worked on, and one has
 * not started."
 */
internal fun workSentence(states: List<WorkReached>): String {
    val parts = listOf(
        Triple(states.count { it == WorkReached.PROVEN }, "is proven", "are proven"),
        Triple(states.count { it == WorkReached.FLIGHT }, "is being worked on", "are being worked on"),
        Triple(states.count { it == WorkReached.HELD }, "waits on you", "wait on you"),
        Triple(states.count { it == WorkReached.FAILED }, "failed", "failed"),
        Triple(states.count { it == WorkReached.NOT_REACHED }, "has not started", "have not started"),
    )
    val said = parts.filter { it.first > 0 }.mapIndexed { index, (count, one, many) ->
        val subject = if (index == 0) "${countWord(count)} ${if (count == 1) "requirement" else "requirements"}" else countWord(count)
        "$subject ${if (count == 1) one else many}"
    }
    if (said.isEmpty()) return "No requirement yet."
    val first = said.first().replaceFirstChar { it.uppercase() }
    val all = listOf(first) + said.drop(1)
    return if (all.size == 1) "${all.single()}." else "${all.dropLast(1).joinToString(", ")}, and ${all.last()}."
}

/** One proof cell's word and tone, which the cell carries in its semantics, and whether it leads with a check or a cross. */
internal data class ProofWord(val word: String, val tone: ChipTone)

/** The newest of [runs] in [phase], by creation time, or null when there is none. */
private fun newestOf(requirement: EpicRequirementRow, phase: String) =
    requirement.runs.filter { it.phase == phase }.maxByOrNull { it.created }

/**
 * The red proof from the newest red run: running while it has not ended, "fails at base" when it passed, else "passes at
 * base". With no red run, "no test yet", or "by review" for a review.
 */
internal fun redProofOf(requirement: EpicRequirementRow): ProofWord {
    val run = newestOf(requirement, "red")
        ?: return ProofWord(if (requirement.kind == "review") "by review" else "no test yet", ChipTone.Neutral)
    return when {
        run.state != "ended" -> ProofWord("running", ChipTone.Live)
        run.passed -> ProofWord("fails at base", ChipTone.Ok)
        else -> ProofWord("passes at base", ChipTone.Bad)
    }
}

/**
 * The green proof from the newest green run: running while it has not ended, "passes" when it passed, else "fails". With
 * no green run, "not yet", or "by review" for a review.
 */
internal fun greenProofOf(requirement: EpicRequirementRow): ProofWord {
    val run = newestOf(requirement, "green")
        ?: return ProofWord(if (requirement.kind == "review") "by review" else "not yet", ChipTone.Neutral)
    return when {
        run.state != "ended" -> ProofWord("running", ChipTone.Live)
        run.passed -> ProofWord("passes", ChipTone.Ok)
        else -> ProofWord("fails", ChipTone.Bad)
    }
}

/** A requirement's green cell from its work alone, when the epic's detail does not hold it: passes once a green run proves it. */
private fun greenOfWork(work: ContractRequirementWorkRow): ProofWord =
    if (work.proof?.passed == true) ProofWord("passes", ChipTone.Ok) else ProofWord("not yet", ChipTone.Neutral)

/** The contract's epic as the work's door draws it: its [name], where it stands as its state [pill], and the press [onOpen]. */
internal data class WorkEpic(val name: String, val pill: Pill, val onOpen: (() -> Unit)?)

/**
 * The work on an accepted contract, seen from the contract's side (O.contractWork in contract.js,
 * web/src/contractwork.tsx): "The work" with the pools icon in the live hue and how many requirements are proven; the
 * epic's door, its rim drawn large, its name and its state, a sentence of how its requirements stand, and "open the
 * epic"; then a short block per requirement in the order serve gives, its id and text, what it waits on when it is held on
 * the owner, its state with its icon and tone, the tasks working it with their pips and what each is doing, and its red and
 * green proof. A press on the door or on a row opens the epic. [detail] is the epic's, which gives each requirement's
 * state and runs and each task's cells, when it is read; [now], in unix seconds, is what a held requirement's wait reads.
 */
@Composable
internal fun ContractWork(
    work: List<ContractRequirementWorkRow>,
    epic: WorkEpic?,
    detail: EpicDetail?,
    now: Long,
    modifier: Modifier = Modifier,
) {
    val requirementOf: (String) -> EpicRequirementRow? = { id -> detail?.requirements?.firstOrNull { it.id == id } }
    val tasks = detail?.let(::recordTasksOf).orEmpty()
    val states = work.map { workReachedOf(it, requirementOf(it.id)) }
    val proven = states.count { it == WorkReached.PROVEN }
    val held = detail?.let(::blockerOf)?.let { if (it.since > 0L) "${it.text} · ${durationText(now - it.since)}" else it.text }
    val open = epic?.onOpen
    Column(
        modifier = modifier.fillMaxWidth().testTag(CONTRACT_WORK_TAG),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        PageSectionHead("The work", Glyph.POOLS, SectionHue.LIVE, note = AnnotatedString("$proven of ${work.size} requirements proven"))
        if (epic != null) WorkDoor(epic, detail, workSentence(states))
        work.forEachIndexed { index, row ->
            val state = states[index]
            WorkRow(
                row = row,
                state = state,
                note = if (state == WorkReached.HELD) held else null,
                requirement = requirementOf(row.id),
                tasks = tasks,
                onOpen = open,
            )
        }
    }
}

/** The work's door to its epic: the rim drawn large, the name in bold and its state pill, a sentence, and "open the epic ›". */
@Composable
private fun WorkDoor(epic: WorkEpic, detail: EpicDetail?, sentence: String) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .background(OrreryTokens.Surface.raised, RoundedCornerShape(OrreryTokens.Radius.two))
            .then(if (epic.onOpen != null) Modifier.clickable(role = Role.Button, onClick = epic.onOpen) else Modifier)
            .semantics(mergeDescendants = true) {}
            .testTag(WORK_DOOR_TAG)
            .padding(OrreryTokens.Space.twelve),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.twelve),
    ) {
        EpicMark(detail?.epic?.id ?: epic.name, epicMarkOf(detail?.requirements.orEmpty(), detail?.centre.orEmpty()), OrreryTokens.Size.mark)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                itemVerticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    epic.name,
                    style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                    color = OrreryTokens.Ink.one,
                )
                if (epic.pill.word.isNotEmpty()) {
                    Text(epic.pill.word, style = OrreryTokens.Type.small, color = toneColourOf(epic.pill.tone))
                }
            }
            Text(sentence, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
        }
        if (epic.onOpen != null) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("open the Change", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
                GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three)
            }
        }
    }
}

/**
 * One requirement's row as the phone draws it (contract-work): its id and text, what it waits on when it is held on the
 * owner, in attention; its state with its icon and tone; its tasks on a line of their own; then its red and green proof.
 */
@Composable
private fun WorkRow(
    row: ContractRequirementWorkRow,
    state: WorkReached,
    note: String?,
    requirement: EpicRequirementRow?,
    tasks: List<RecordTask>,
    onOpen: (() -> Unit)?,
) {
    RailRow(
        if (state == WorkReached.HELD) Rail.ATTENTION else Rail.NONE,
        Modifier.testTag(WORK_ROW_TAG_PREFIX + row.id),
        onClick = onOpen,
    ) {
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            IdChip(row.id)
            Text(
                row.text,
                style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                color = OrreryTokens.Ink.one,
            )
        }
        if (!note.isNullOrEmpty()) Text(note, style = OrreryTokens.Type.small, color = OrreryTokens.Role.attention)
        // The state is read as a node of its own, with its reach, though the row that opens the epic merges what it holds.
        Chip(
            state.word,
            state.tone,
            Modifier.testTag("work-state:${row.id}").semantics(mergeDescendants = true) { set(ReachedKey, state) },
            glyph = state.glyph,
        )
        TaskList(row.id, row.tasks, tasks)
        Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.twelve)) {
            ProofCell("work-red:${row.id}", requirement?.let(::redProofOf) ?: ProofWord("no test yet", ChipTone.Neutral))
            ProofCell("work-green:${row.id}", requirement?.let(::greenProofOf) ?: greenOfWork(row))
        }
    }
}

/**
 * The tasks working a requirement, each with its pips and what it is doing from the epic's detail, then its title; with
 * no detail, its title and its place. "no task yet" when none works it.
 */
@Composable
private fun TaskList(requirement: String, tasks: List<ContractRequirementTaskRow>, records: List<RecordTask>) {
    if (tasks.isEmpty()) {
        Text("no task yet", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.four)
        return
    }
    Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
        tasks.forEach { task ->
            val record = records.firstOrNull { it.task == task.id }
            Row(
                modifier = Modifier.testTag("work-task:$requirement:${task.id}"),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                if (record != null) Pips(record.cells)
                Text(task.title, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.one)
                Text(record?.words ?: task.place, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
            }
        }
    }
}

/** One proof cell: its check or cross in its tone, then its words; the cell carries its tone as [ChipToneKey]. */
@Composable
private fun ProofCell(tag: String, proof: ProofWord) {
    val ink = proofInk(proof.tone)
    Row(
        modifier = Modifier.testTag(tag).semantics(mergeDescendants = true) { set(ChipToneKey, proof.tone) },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
    ) {
        when (proof.tone) {
            ChipTone.Ok -> GlyphIcon(Glyph.CHECK, ink)
            ChipTone.Bad -> GlyphIcon(Glyph.CROSS, ink)
            else -> Unit
        }
        Text(proof.word, color = ink, style = OrreryTokens.Type.small)
    }
}

private fun proofInk(tone: ChipTone): Color = when (tone) {
    ChipTone.Ok -> OrreryTokens.Role.ok
    ChipTone.Bad -> OrreryTokens.Role.bad
    ChipTone.Live -> OrreryTokens.Role.live
    else -> OrreryTokens.Ink.four
}
