package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepReadRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

/** The tag prefix of a budget cell of the steelman, followed by discovery or closure (O.budget in design.js). */
internal const val DESIGN_BUDGET_TAG_PREFIX = "design-budget:"

/** The tag prefix of a pass line of the steelman, followed by discovery or closure (O.steelman's passLine in design.js). */
internal const val DESIGN_PASS_TAG_PREFIX = "design-pass:"

/** The tag prefix of a pass's note that it examined nothing and is still left, followed by discovery or closure. */
internal const val DESIGN_NOT_USED_TAG_PREFIX = "design-not-used:"

/** The tag prefix of a quiet block of a pass's return, followed by case, alternative or coverage and the pass. */
internal const val DESIGN_RETURN_TAG_PREFIX = "design-return:"

/** The tag of the ledger's heading, which counts its findings and says whether and when it froze. */
internal const val DESIGN_LEDGER_TAG = "design-ledger"

/** The tag prefix of a finding, followed by the finding's id (O.finding in design.js). */
internal const val DESIGN_LEDGER_ITEM_TAG_PREFIX = "design-ledger-item:"

/** The tag prefix of a finding's head, which opens and shuts a settled finding, followed by the finding's id. */
internal const val DESIGN_FINDING_HEAD_TAG_PREFIX = "design-finding-head:"

/** The tag prefix of a finding's "Talk about this finding", followed by the finding's id. */
internal const val DESIGN_FINDING_TALK_TAG_PREFIX = "design-finding-talk:"

/** The tag of the steelman's closure part, under its own sub-head. */
internal const val DESIGN_CLOSURE_TAG = "design-closure"

/** The tag of the steelman's last line. */
internal const val DESIGN_STEELMAN_END_TAG = "design-steelman-end"

/** Semantics key: the machine's word of a verdict chip, its title on the web ("the steelman returned READY"). */
internal val VerdictKey = SemanticsPropertyKey<String>("Verdict")

/** Semantics key: a finding's disposition chip's word, on the finding's node. */
internal val DispositionKey = SemanticsPropertyKey<String>("Disposition")

// What each pass reads, by its role (internal/stage/steelman.md): discovery the drafts, closure the revised drafts and the
// frozen ledger.
private fun readsOf(pass: Pass): String = when (pass) {
    Pass.DISCOVERY -> "the drafts"
    Pass.CLOSURE -> "the drafts as revised, and the ledger"
}

/**
 * A design's Steelman section (round 8, the steelman; designsteelman.tsx). Nothing on it starts a pass: the Director runs
 * discovery and closure (C4). Its head counts the passes used and what waits on the owner, in attention while a finding
 * does. Under it the budget's two cells; discovery's pass line, its strongest case and alternative, the ledger and its
 * evidence and coverage; then closure under its own sub-head, with what it was told changed, the concerns the changes
 * raised, and its coverage; then the steelman's last line. A pass that came back blocked or failed says so, and that the
 * pass is still left. A stage with no steelman step, no finding and no skip draws nothing. [design] names a finding in the composer's About, with [onAbout], absent when none can be made.
 */
@Composable
internal fun DesignSteelman(
    stage: DesignStageRow,
    log: List<DesignLogRow>,
    now: Long,
    anchors: PageAnchors,
    design: String,
    onAbout: ((RowAbout) -> Unit)?,
) {
    if (passStepsOf(stage, Pass.DISCOVERY).isEmpty() && passStepsOf(stage, Pass.CLOSURE).isEmpty() && stage.ledger.isEmpty() && !stage.closureSkipped) {
        return
    }
    val head = steelmanNoteOf(stage)
    val discovery = passStandOf(stage, Pass.DISCOVERY)
    val closure = passStandOf(stage, Pass.CLOSURE)
    val found = (discovery as? PassStand.Used)?.let { steelmanReturnOf(it.step.report) }
    val closed = (closure as? PassStand.Used)?.let { steelmanReturnOf(it.step.report) }
    val findings = discoveryItemsOf(stage)
    val talk: ((DesignLedgerItemRow) -> Unit)? = onAbout?.let { about -> { item -> about(RowAbout("${contractSlug(design)} ${item.id}", item.impact)) } }
    DesignSection(
        name = ANCHOR_STEELMAN,
        glyph = Glyph.STEEL,
        hue = SectionHue.TWO,
        title = "Steelman",
        anchors = anchors,
        note = AnnotatedString(head.note),
        attention = head.attention,
    ) {
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            BudgetCell(Pass.DISCOVERY, "Discovery · 1", stage, log, now)
            BudgetCell(Pass.CLOSURE, "Closure · at most 1", stage, log, now)
        }
        if (discovery == PassStand.None) {
            InlineNote("The Director runs discovery when the drafts are whole.", NoteTone.Quiet)
        }
        NotUsed(stage, Pass.DISCOVERY, discovery)
        PassLine(Pass.DISCOVERY, discovery, now)
        if (found != null) {
            QuoteBlock("case:discovery", "Strongest case for this design", found.strongestCase)
            QuoteBlock("alternative:discovery", "Strongest alternative, and when it wins", found.strongestAlternative)
            if (found.verdict == "READY" && findings.isEmpty()) {
                InlineNote("No findings. Nothing to change, and closure has nothing to check.", NoteTone.Ok, icon = true)
            }
        }
        Ledger(stage, findings, log, anchors, talk)
        if (found != null) Coverage("coverage:discovery", found.evidenceAndCoverage)
        if (closure != PassStand.None) ClosurePart(stage, log, now, anchors, closure, closed)
        EndLine(stage, log)
    }
}

// ---------- the budget ----------

/** How a budget cell looks: left, running, used and done, used and spent, come back blocked or failed, or not used. */
private enum class CellLook { LEFT, RUNNING, DONE, SPENT, BAD, UNUSED }

// BudgetWords is a budget cell's look, its glyph, its words, and its state as its state description: left, running,
// used, blocked, failed or not used.
private class BudgetWords(val look: CellLook, val glyph: Glyph?, val words: String, val state: String)

// endedAtWords is when a step ended, as a time with a space before it, or nothing when the record holds no end for it.
private fun endedAtWords(step: DesignStepRow): String = if (step.ended > 0L) " ${contractClock(step.ended)}" else ""

// budgetWordsOf is one pass's cell (SteelmanBudget; budgetCellOf in designsteelman.tsx): left, and when the Director runs
// it; running with its clock; used with when it ended and how it came back, done when ready and spent otherwise; come back
// blocked or failed, in red with when it ended and the pass still left; or closure skipped, locked, with the reason the
// skip was logged with.
private fun budgetWordsOf(stage: DesignStageRow, log: List<DesignLogRow>, pass: Pass, now: Long): BudgetWords {
    if (pass == Pass.CLOSURE && stage.closureSkipped) {
        val reason = skipLineOf(log)?.words.orEmpty()
        return BudgetWords(CellLook.UNUSED, Glyph.LOCK, if (reason.isEmpty()) "not used · skipped" else "not used: $reason", "not used")
    }
    return when (val stand = passStandOf(stage, pass)) {
        is PassStand.Running -> BudgetWords(CellLook.RUNNING, null, "running · ${clockOf(stand.step, now)}", "running")
        is PassStand.Used -> BudgetWords(
            if (stand.verdict == "READY") CellLook.DONE else CellLook.SPENT,
            Glyph.CHECK,
            "used${endedAtWords(stand.step)} · ${verdictWord(stand.verdict)}",
            "used",
        )
        is PassStand.Blocked -> BudgetWords(CellLook.BAD, null, "came back blocked${endedAtWords(stand.step)} · still 1 left", "blocked")
        is PassStand.Failed -> BudgetWords(CellLook.BAD, null, "the step failed${endedAtWords(stand.step)} · still 1 left", "failed")
        PassStand.None -> BudgetWords(
            CellLook.LEFT,
            null,
            when {
                pass == Pass.DISCOVERY -> "1 left · the Director runs it when the drafts are whole"
                passStandOf(stage, Pass.DISCOVERY) is PassStand.Used -> "1 left · the Director runs it after revising"
                else -> "1 left · after discovery"
            },
            "left",
        )
    }
}

// BudgetCell draws one cell of the budget, stage-shaped: its name, with the check once used or the lock once it will not
// be, and its words, in the look's ink. Its state description is the look's word.
@Composable
private fun RowScope.BudgetCell(pass: Pass, name: String, stage: DesignStageRow, log: List<DesignLogRow>, now: Long) {
    val cell = budgetWordsOf(stage, log, pass, now)
    val ink: Color = when (cell.look) {
        CellLook.RUNNING -> OrreryTokens.Role.live
        CellLook.BAD -> OrreryTokens.Role.bad
        CellLook.DONE -> OrreryTokens.Role.ok
        CellLook.SPENT, CellLook.UNUSED -> OrreryTokens.Ink.two
        CellLook.LEFT -> OrreryTokens.Ink.three
    }
    val shape = RoundedCornerShape(OrreryTokens.Radius.two)
    Column(
        modifier = Modifier
            .weight(1f)
            .testTag(DESIGN_BUDGET_TAG_PREFIX + pass.kind)
            .semantics(mergeDescendants = true) { stateDescription = cell.state }
            .border(OrreryTokens.Size.hairline, if (cell.look == CellLook.BAD) OrreryTokens.Role.badLine else OrreryTokens.Line.soft, shape)
            .padding(OrreryTokens.Space.eight),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
            if (cell.glyph != null) GlyphIcon(cell.glyph, ink)
            Text(name, color = ink, style = OrreryTokens.Type.label)
        }
        Text(cell.words, color = ink, style = OrreryTokens.Type.small)
    }
}

// ---------- a pass ----------

/** A verdict as a chip: its plain words in its tone with its icon, the machine's word as its [VerdictKey] (O.verdict). */
@Composable
internal fun VerdictChip(verdict: String) {
    val look = VERDICT_LOOKS[verdict]
    Chip(
        verdictWord(verdict),
        chipToneOf(look?.tone ?: WordTone.QUIET),
        modifier = Modifier.semantics {
            set(VerdictKey, verdict)
            contentDescription = "the steelman returned $verdict"
        },
        glyph = look?.glyph,
    )
}

/**
 * What a pass's step read, as its pass line says it after it returned (round 8's passline): the drafts it read, "the two
 * drafts: change-feed and office-alerts", or each contract with the version it read, "change-feed v2 and office-alerts",
 * a draft by its short name alone. Empty when the record holds no reads for it.
 */
internal fun stepReadsWords(reads: List<DesignStepReadRow>): String {
    if (reads.isEmpty()) return ""
    val names = reads.map { read -> if (read.version == 0L) contractSlug(read.contract) else "${contractSlug(read.contract)} v${read.version}" }
    if (reads.any { it.version != 0L }) return listWords(names)
    return if (names.size == 1) "the draft ${names[0]}" else "the ${countWord(names.size)} drafts: ${listWords(names)}"
}

// PassLine says one pass's result: running, with the working glyph, what it reads and its clock, live; or returned with
// its verdict as a chip, then, when the record holds what it read, when it ended and what it read, or was given when it
// came back blocked, in the third ink.
@Composable
private fun PassLine(pass: Pass, stand: PassStand, now: Long) {
    val modifier = Modifier.testTag(DESIGN_PASS_TAG_PREFIX + pass.kind).semantics(mergeDescendants = true) {}
    when (stand) {
        is PassStand.Running -> FlowRow(
            modifier = modifier,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            Text(pass.title, color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold))
            StateGlyph("working")
            Text("is reading ${readsOf(pass)} · ${clockOf(stand.step, now)}", color = OrreryTokens.Role.live, style = OrreryTokens.Type.small)
        }
        is PassStand.Used, is PassStand.Blocked -> FlowRow(
            modifier = modifier,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            Text(pass.title, color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold))
            Text("returned", color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
            val (step, verdict) = if (stand is PassStand.Used) stand.step to stand.verdict else (stand as PassStand.Blocked).step to BLOCKED_VERDICT
            VerdictChip(verdict)
            val read = stepReadsWords(step.reads)
            if (read.isNotEmpty()) {
                val verb = if (verdict == BLOCKED_VERDICT) "was given" else "read"
                Text(dotted(contractClock(step.ended), "$verb $read"), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small)
            }
        }
        else -> Unit
    }
}

// QuoteBlock draws one of the steelman's own words, quiet, under its label, on the well's ground.
@Composable
private fun QuoteBlock(key: String, label: String, text: String) {
    if (text.isEmpty()) return
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(DESIGN_RETURN_TAG_PREFIX + key)
            .semantics(mergeDescendants = true) {}
            .background(OrreryTokens.Surface.well, RoundedCornerShape(OrreryTokens.Radius.two))
            .padding(OrreryTokens.Space.twelve),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        Text(label.inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
        Text(codeSpans(text), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
    }
}

// Coverage draws what a pass inspected and did not, as its return's evidence and coverage says it.
@Composable
private fun Coverage(key: String, text: String) {
    if (text.isEmpty()) return
    Column(modifier = Modifier.testTag(DESIGN_RETURN_TAG_PREFIX + key).semantics(mergeDescendants = true) {}) {
        Text("Evidence and coverage".inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
        Text(codeSpans(text), color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
    }
}

// NotUsed draws a pass whose step examined nothing, in red: that it came back blocked, and what blocked it, which the
// steelman names in its return's evidence and coverage until a field of its own is served (round8-steelman-records R1);
// or that its step failed, when it ended, and why, or that it ended with no return. Then that the pass is still left and,
// once a later step of it runs, that the Director started it again. It draws the newest step's end, or the end of the
// step before the one running again.
@Composable
private fun NotUsed(stage: DesignStageRow, pass: Pass, stand: PassStand) {
    val before = when (stand) {
        is PassStand.Blocked -> stand.step
        is PassStand.Failed -> stand.step
        is PassStand.Running -> if (stand.again != PassStand.Again.NONE) passStepsOf(stage, pass).getOrNull(passStepsOf(stage, pass).size - 2) else null
        else -> null
    } ?: return
    val blocked = before.verdict == BLOCKED_VERDICT || stepEndOf(before) == ResearchEnd.BLOCKED
    val blockedOn = if (blocked) steelmanReturnOf(before.report)?.evidenceAndCoverage.orEmpty() else ""
    val what = when {
        !blocked -> "The ${pass.kind} step failed${endedAtWords(before)}: ${before.reason.ifEmpty { "it ended with no return." }}"
        blockedOn.isEmpty() -> "${pass.title} came back blocked: it examined nothing."
        else -> "Blocked on: $blockedOn"
    }
    val again = if (stand is PassStand.Running) " The Director has started it again." else ""
    Column(
        modifier = Modifier.testTag(DESIGN_NOT_USED_TAG_PREFIX + pass.kind).semantics(mergeDescendants = true) {},
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        InlineNote(what, NoteTone.Error, icon = true)
        InlineNote("Nothing was ${if (pass == Pass.DISCOVERY) "examined" else "checked"}, so the pass is still left.$again", NoteTone.Quiet)
    }
}

// ---------- the ledger ----------

/** A disposition's chip: its word, tone and icon (DISP in design.js). */
private data class DispositionLook(val word: String, val tone: ChipTone, val glyph: Glyph)

private fun dispositionLookOf(disposition: String): DispositionLook = when (disposition) {
    "open" -> DispositionLook("open", ChipTone.Attention, Glyph.QUESTION)
    "adopted" -> DispositionLook("adopted", ChipTone.Neutral, Glyph.CHECK)
    "rejected" -> DispositionLook("rejected", ChipTone.Neutral, Glyph.CROSS)
    "deferred" -> DispositionLook("deferred", ChipTone.Neutral, Glyph.CLOCK)
    else -> DispositionLook(disposition, ChipTone.Neutral, Glyph.CHECK)
}

// whyOf says why a finding was settled: a rejection's reason, a deferral's boundary, then the Director's reason, or his
// words when he settled it in the conversation.
private fun whyOf(item: DesignLedgerItemRow): List<String> {
    val who = whoOf(item.maker)
    val own = when {
        item.disposition == "rejected" && item.reason.isNotEmpty() -> "Rejected because: ${item.reason}"
        item.disposition == "deferred" && item.boundary.isNotEmpty() -> "Deferred until ${item.boundary}"
        else -> ""
    }
    val quote = item.maker?.quote.orEmpty()
    val maker = if (who == WHO_DIRECTOR) item.maker?.reason.orEmpty() else if (quote.isEmpty()) "" else "“$quote”"
    return listOf(own, maker).filter { it.isNotEmpty() }
}

// frozenWhy says when the ledger froze and why: when closure started, or when closure was skipped and by whom.
private fun frozenWhy(stage: DesignStageRow, log: List<DesignLogRow>): String {
    if (!stage.frozen) return ""
    val skip = skipLineOf(log)
    if (stage.closureSkipped && skip != null) {
        val by = if (whoOf(skip.maker) == WHO_YOU) "you" else "the Director"
        return "frozen ${contractClock(skip.time)}, when $by skipped closure"
    }
    val closure = passStepsOf(stage, Pass.CLOSURE).firstOrNull()
    val started = closure?.let { lineOfWhat(log, "steelman started", it.step) }
    return if (started == null) "frozen when closure started" else "frozen ${contractClock(started.time)}, when closure started"
}

// Ledger draws the steelman's findings under their own head (Ledger): a lock and "Ledger, frozen" once frozen, the count
// of findings and of each disposition, those that wait on the owner in attention, those he decided, and at its far right
// when it froze and why; then each finding. The ledger is the place the "ledger" anchor brings into view.
@Composable
private fun Ledger(
    stage: DesignStageRow,
    items: List<DesignLedgerItemRow>,
    log: List<DesignLogRow>,
    anchors: PageAnchors,
    talk: ((DesignLedgerItemRow) -> Unit)?,
) {
    if (items.isEmpty()) return
    val counts = ledgerCountsOf(items)
    val waiting = if (stage.frozen) 0 else counts.open
    val note = buildAnnotatedString {
        append(
            dotted(
                pluralOf(counts.findings, "finding"),
                if (counts.adopted == 0) "" else "${counts.adopted} adopted",
                if (counts.rejected == 0) "" else "${counts.rejected} rejected",
                if (counts.deferred == 0) "" else "${counts.deferred} deferred",
                if (stage.frozen && counts.open > 0) "${counts.open} open" else "",
            ),
        )
        if (waiting > 0) {
            append(" · ")
            withStyle(SpanStyle(color = OrreryTokens.Role.attention, fontWeight = OrreryTokens.Font.Weight.bold)) { append("$waiting wait on you") }
        }
        if (counts.byYou > 0) append(" · ${counts.byYou} decided by you")
    }
    Column(modifier = Modifier.anchoredAt(anchors, ANCHOR_LEDGER), verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        PageSectionHead(
            if (stage.frozen) "Ledger, frozen" else "Ledger",
            if (stage.frozen) Glyph.LOCK else Glyph.DOC,
            SectionHue.PLAIN,
            Modifier.testTag(DESIGN_LEDGER_TAG),
            note = note,
            attention = waiting > 0,
            rest = frozenWhy(stage, log).takeIf { it.isNotEmpty() }?.let { why -> { Text(why, color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small) } },
        )
        items.forEach { item -> Finding(item, log, stage.frozen, anchors, unfolded = false, talk = talk) }
    }
}

/**
 * One of the steelman's findings (O.finding) on the well's ground: on the attention rail while open, on the engine's when
 * the Director decided it; its id chip, its impact, a lock while the ledger is frozen, and its disposition as a toned chip
 * with its icon; who settled it, when and why; then what it affects, its evidence in mono, its smallest change, and
 * closure's word and note. A settled finding folds to its head and by-line, and its head opens and shuts the rest. An open
 * finding offers "Talk about this finding" while the ledger is not frozen and [talk] is given. A concern closure raised is
 * drawn open ([unfolded]). The finding is the place its id brings into view.
 */
@Composable
private fun Finding(
    item: DesignLedgerItemRow,
    log: List<DesignLogRow>,
    frozen: Boolean,
    anchors: PageAnchors,
    unfolded: Boolean,
    talk: ((DesignLedgerItemRow) -> Unit)?,
) {
    val settled = item.disposition != "open"
    var open by remember(item.id) { mutableStateOf(!settled || unfolded) }
    val look = dispositionLookOf(item.disposition)
    val who = whoOf(item.maker)
    val disposed = lineOfWhat(log, "disposed", item.id)
    val rail = when {
        !settled -> Rail.ATTENTION
        who == WHO_DIRECTOR -> Rail.ENGINE
        else -> Rail.NONE
    }
    RailRow(
        rail = rail,
        modifier = Modifier
            .anchoredAt(anchors, item.id)
            .testTag(DESIGN_LEDGER_ITEM_TAG_PREFIX + item.id)
            .semantics {
                set(DispositionKey, look.word)
                stateDescription = if (open) "open" else "folded"
                if (settled) maker = who
            }
            .background(OrreryTokens.Surface.well),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .testTag(DESIGN_FINDING_HEAD_TAG_PREFIX + item.id)
                .then(if (settled) Modifier.clickable(role = Role.Button) { open = !open }.heightIn(min = OrreryTokens.Size.controlTouch) else Modifier)
                .semantics(mergeDescendants = true) {},
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            IdChip(item.id)
            Text(codeSpans(item.impact), modifier = Modifier.weight(1f), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
            if (frozen) GlyphIcon(Glyph.LOCK, OrreryTokens.Ink.three, Modifier.semantics { contentDescription = "frozen" })
            Chip(look.word, look.tone, glyph = look.glyph)
        }
        if (settled) {
            ByMark(who = who, verb = capital(look.word), at = disposed?.let { contractClock(it.time) }.orEmpty())
            whyOf(item).forEach { Text(it, color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small) }
        }
        if (open) FindingBody(item)
        if (!settled && !frozen && talk != null) {
            Row(
                modifier = Modifier
                    .testTag(DESIGN_FINDING_TALK_TAG_PREFIX + item.id)
                    .clickable(role = Role.Button) { talk(item) }
                    .semantics(mergeDescendants = true) {}
                    .heightIn(min = OrreryTokens.Size.controlTouch),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            ) {
                GlyphIcon(Glyph.CHAT, OrreryTokens.Ink.two)
                Text("Talk about this finding", color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
            }
        }
    }
}

// FindingBody is a finding's labelled list: Affects, the contract as a chip with the doc icon or a row by its id; Evidence
// in mono; Smallest change; and Closure as a chip, satisfied or still open, with its note.
@Composable
private fun FindingBody(item: DesignLedgerItemRow) {
    Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
        if (item.contract.isNotEmpty()) {
            FindingField("Affects") {
                when {
                    '/' in item.contract -> Chip(contractSlug(item.contract), ChipTone.Neutral, glyph = Glyph.DOC)
                    ROW_ID.matches(item.contract) -> IdChip(item.contract)
                    else -> Text(item.contract, color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
                }
            }
        }
        if (item.evidence.isNotEmpty()) {
            FindingField("Evidence") { Text(item.evidence, color = OrreryTokens.Ink.two, style = OrreryTokens.Type.code) }
        }
        if (item.change.isNotEmpty()) {
            FindingField("Smallest change") { Text(codeSpans(item.change), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small) }
        }
        if (item.closureWord.isNotEmpty()) {
            FindingField("Closure") {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four), itemVerticalAlignment = Alignment.CenterVertically) {
                    if (item.closureWord == "satisfied") {
                        Chip("satisfied", ChipTone.Ok, glyph = Glyph.CHECK)
                    } else {
                        Chip("still open", ChipTone.Neutral, glyph = Glyph.QUESTION)
                    }
                    if (item.closureNote.isNotEmpty()) Text(item.closureNote, color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
                }
            }
        }
    }
}

// A row's short id, R4 or F2, as an Affects names a row of the contract.
private val ROW_ID = Regex("^[A-Z]\\d+$")

@Composable
private fun FindingField(label: String, content: @Composable () -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
        Text(label.inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
        content()
    }
}

// ---------- closure ----------

// ClosurePart draws closure under its own sub-head: its pass line, or that it examined nothing; what it was told changed
// (the words of the log line that started it); the concerns the changes raised, drawn open; with READY that every adopted
// finding is satisfied; and its coverage.
@Composable
private fun ClosurePart(
    stage: DesignStageRow,
    log: List<DesignLogRow>,
    now: Long,
    anchors: PageAnchors,
    closure: PassStand,
    closed: SteelmanReturn?,
) {
    val steps = passStepsOf(stage, Pass.CLOSURE)
    val delta = steps.firstOrNull()?.let { lineOfWhat(log, "steelman started", it.step) }?.words.orEmpty()
    val concerns = closureItemsOf(stage)
    Column(modifier = Modifier.testTag(DESIGN_CLOSURE_TAG), verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        PageSectionHead("Closure", Glyph.STEEL, SectionHue.PLAIN)
        NotUsed(stage, Pass.CLOSURE, closure)
        PassLine(Pass.CLOSURE, closure, now)
        if (delta.isNotEmpty()) {
            Column(modifier = Modifier.semantics(mergeDescendants = true) {}) {
                Text("What it was told changed".inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
                Text(codeSpans(delta), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
            }
        }
        if (concerns.isNotEmpty()) {
            PageSectionHead("Concerns the changes raised", Glyph.WARN, SectionHue.PLAIN, note = AnnotatedString(concerns.size.toString()))
            concerns.forEach { Finding(it, log, frozen = true, anchors = anchors, unfolded = true, talk = null) }
        }
        if (closed?.verdict == "READY") {
            InlineNote("Every adopted finding is satisfied, nothing is left open, and the changes raised no concern.", NoteTone.Ok, icon = true)
        }
        if (closed != null) Coverage("coverage:closure", closed.evidenceAndCoverage)
    }
}

// ---------- the end ----------

/** The steelman's last line, and whether it is the ok one (endLineOf in web/src/designsteelman.tsx). */
internal data class SteelmanEnd(val text: String, val ok: Boolean)

/**
 * The steelman's last line: finished, with both passes used and closure ready; both used with what closure left; closure
 * skipped and why; or, with every finding decided and closure still to run, that the Director is revising first.
 */
internal fun steelmanEndOf(stage: DesignStageRow, log: List<DesignLogRow>): SteelmanEnd? {
    val discovery = passStandOf(stage, Pass.DISCOVERY)
    val closure = passStandOf(stage, Pass.CLOSURE)
    if (stage.closureSkipped) {
        val skip = skipLineOf(log)
        val by = if (skip != null && whoOf(skip.maker) == WHO_YOU) "you" else "the Director"
        val reason = skip?.words.orEmpty()
        return SteelmanEnd("Closure was skipped by $by${if (reason.isEmpty()) "" else ": “$reason”"}. No pass read the revisions.", false)
    }
    if (discovery is PassStand.Used && closure is PassStand.Used) {
        return when (closure.verdict) {
            "READY" -> SteelmanEnd("The steelman is finished. Both passes are used.", true)
            "STILL_OPEN" -> {
                val open = stage.ledger.filter { it.closureWord == "not_satisfied" }.map { it.id }
                SteelmanEnd("Both passes are used. Closure left ${if (open.isEmpty()) "a finding" else listWords(open)} still open.", false)
            }
            "CHANGE_INDUCED_CONCERN" -> {
                val concerns = closureItemsOf(stage).size
                SteelmanEnd("Both passes are used. Closure raised ${pluralOf(maxOf(concerns, 1), "concern")} about a revision.", false)
            }
            else -> SteelmanEnd("Both passes are used.", false)
        }
    }
    val items = discoveryItemsOf(stage)
    if (discovery is PassStand.Used && closure == PassStand.None && items.isNotEmpty() && items.all { it.disposition != "open" }) {
        return SteelmanEnd(
            "Every finding has its disposition. The Director is revising the drafts; closure runs by itself when they are revised.",
            false,
        )
    }
    return null
}

@Composable
private fun EndLine(stage: DesignStageRow, log: List<DesignLogRow>) {
    val end = steelmanEndOf(stage, log) ?: return
    InlineNote(end.text, if (end.ok) NoteTone.Ok else NoteTone.Quiet, Modifier.testTag(DESIGN_STEELMAN_END_TAG), icon = true)
}
