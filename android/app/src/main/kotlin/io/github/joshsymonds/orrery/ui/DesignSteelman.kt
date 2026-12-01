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
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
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
import io.github.joshsymonds.orrery.api.DesignDispositionRow
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepReadRow
import io.github.joshsymonds.orrery.api.DesignSteelmanReturnRow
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

/** The tag prefix of a finding's "Waits on Q‹n›", followed by the finding's id. */
internal const val DESIGN_FINDING_WAITS_TAG_PREFIX = "design-finding-waits:"

/** The tag prefix of a finding's Affects, followed by the finding's id. */
internal const val DESIGN_FINDING_AFFECTS_TAG_PREFIX = "design-finding-affects:"

/** The tag prefix of a settled finding's revision note, followed by the finding's id. */
internal const val DESIGN_FINDING_REVISED_TAG_PREFIX = "design-finding-revised:"

/** The tag prefix of a disposition a finding had before its newest, followed by the finding's id, a colon and its index. */
internal const val DESIGN_FINDING_EARLIER_TAG_PREFIX = "design-finding-earlier:"

/** The tag prefix of a finding's After closure row, followed by the finding's id. */
internal const val DESIGN_FINDING_AFTER_TAG_PREFIX = "design-finding-after:"

/** The tag prefix of a finding's "Decide it here" or "Decide it differently", followed by the finding's id. */
internal const val DESIGN_FINDING_DECIDE_TAG_PREFIX = "design-finding-decide:"

/**
 * The tag prefix of one choice a finding offers, in its menu before the freeze or beside its talk after it, followed by the
 * finding's id, a colon and the disposition it gives: adopted, rejected, deferred, accepted_as_risk or
 * revised_after_closure.
 */
internal const val DESIGN_FINDING_CHOICE_TAG_PREFIX = "design-finding-choice:"

/** The tag prefix of the menu a finding's "Decide it here" opens, followed by the finding's id. */
internal const val DESIGN_FINDING_MENU_TAG_PREFIX = "design-finding-menu:"

/** The tag prefix of a finding's form for a choice's words, followed by the finding's id. */
internal const val DESIGN_FINDING_FORM_TAG_PREFIX = "design-finding-form:"

/** The tag prefix of the words box of a finding's form, followed by the finding's id. */
internal const val DESIGN_FINDING_BOX_TAG_PREFIX = "design-finding-box:"

/** The tag prefix of the primary button of a finding's form, "Reject S1", followed by the finding's id. */
internal const val DESIGN_FINDING_SEND_TAG_PREFIX = "design-finding-send:"

/** The tag prefix of a finding's form's Cancel, followed by the finding's id. */
internal const val DESIGN_FINDING_CANCEL_TAG_PREFIX = "design-finding-cancel:"

/** The tag prefix of the refusal a decision of a finding met, drawn under the finding, followed by the finding's id. */
internal const val DESIGN_FINDING_REFUSAL_TAG_PREFIX = "design-finding-refusal:"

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
 * The owner's decision of a design's findings on its page, as Designs.Dispose takes it: [sendOf] is what the last
 * disposition of a finding, by its id, is doing; [dispose] gives a finding, by its id, a disposition with its reason, or its
 * boundary when it is deferred (DisposeFinding in web/src/designsteelman.tsx).
 */
internal class FindingDecide(
    val sendOf: (String) -> ThreadSend,
    val dispose: (item: String, disposition: String, reason: String, boundary: String) -> Unit,
)

/** The findings of [design] decided through the design stages: each disposition sent and followed there. */
internal fun DesignStages.decideOf(design: String): FindingDecide =
    FindingDecide(sendOf = { item -> disposeOf(design, item) }) { item, disposition, reason, boundary -> dispose(design, item, disposition, reason, boundary) }

/**
 * A design's Steelman section (round 8, the steelman; designsteelman.tsx). Nothing on it starts a pass: the Director runs
 * discovery and closure (C4). Its head counts the passes used and what waits on the owner, in attention while a finding
 * does. Under it the budget's two cells; discovery's pass line, its strongest case and alternative, the ledger and its
 * evidence and coverage; then closure under its own sub-head, with what it was told changed, the concerns the changes
 * raised, what it asks for, and its coverage; then the steelman's last line. Each pass is drawn from its kept typed return.
 * A pass that came back blocked or failed says so, and that the pass is still left. A stage with no steelman step, no
 * finding and no skip draws nothing. [design] names a finding in the composer's About, with [onAbout], absent when none can
 * be made; [decide] decides a finding on the page, absent when the page offers no decision.
 */
@Composable
internal fun DesignSteelman(
    stage: DesignStageRow,
    log: List<DesignLogRow>,
    now: Long,
    anchors: PageAnchors,
    design: String,
    onAbout: ((RowAbout) -> Unit)?,
    decide: FindingDecide? = null,
) {
    if (passStepsOf(stage, Pass.DISCOVERY).isEmpty() && passStepsOf(stage, Pass.CLOSURE).isEmpty() && stage.ledger.isEmpty() && !stage.closureSkipped) {
        return
    }
    val head = steelmanNoteOf(stage)
    val discovery = passStandOf(stage, Pass.DISCOVERY)
    val closure = passStandOf(stage, Pass.CLOSURE)
    val found = (discovery as? PassStand.Used)?.step?.steelman
    val closed = (closure as? PassStand.Used)?.step?.steelman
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
        }
        if (discovery is PassStand.Used && discovery.verdict == "READY" && findings.isEmpty()) {
            InlineNote("No findings. Nothing to change, and closure has nothing to check.", NoteTone.Ok, icon = true)
        }
        Ledger(stage, findings, log, anchors, talk, decide)
        if (found != null) Coverage("coverage:discovery", found)
        if (closure != PassStand.None) ClosurePart(stage, log, now, anchors, closure, closed, decide)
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

// Coverage draws what a pass inspected and did not: its return's evidence and coverage, then, when the return names one,
// what it did not inspect.
@Composable
private fun Coverage(key: String, pass: DesignSteelmanReturnRow) {
    if (pass.evidenceAndCoverage.isEmpty() && pass.notInspected.isEmpty()) return
    Column(modifier = Modifier.testTag(DESIGN_RETURN_TAG_PREFIX + key).semantics(mergeDescendants = true) {}) {
        if (pass.evidenceAndCoverage.isNotEmpty()) {
            Text("Evidence and coverage".inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
            Text(codeSpans(pass.evidenceAndCoverage), color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
        }
        if (pass.notInspected.isNotEmpty()) {
            Text("Not inspected".inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
            Text(codeSpans(pass.notInspected), color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
        }
    }
}

// NotUsed draws a pass whose step examined nothing, in red: that it came back blocked, and what blocked it, which the
// steelman's return names as blocked on; or that its step failed, when it ended, and why, or that it ended with no return. Then that the pass is still left and,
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
    val blockedOn = if (blocked) before.steelman?.blockedOn.orEmpty() else ""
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

/** A disposition's chip and by-line: its word, the verb its by-line takes, its tone and icon (DISP in design.js). */
private data class DispositionLook(val word: String, val verb: String, val tone: ChipTone, val glyph: Glyph)

/** The dispositions an item takes once closure has run: revised with no pass reading the revision, or accepted as a risk. */
private val AFTER_CLOSURE = listOf("revised_after_closure", "accepted_as_risk")

private fun dispositionLookOf(disposition: String): DispositionLook = when (disposition) {
    "open" -> DispositionLook("open", "Open", ChipTone.Attention, Glyph.QUESTION)
    "adopted" -> DispositionLook("adopted", "Adopted", ChipTone.Neutral, Glyph.CHECK)
    "rejected" -> DispositionLook("rejected", "Rejected", ChipTone.Neutral, Glyph.CROSS)
    "deferred" -> DispositionLook("deferred", "Deferred", ChipTone.Neutral, Glyph.CLOCK)
    "revised_after_closure" -> DispositionLook("revised; no pass read it", "Revised", ChipTone.Neutral, Glyph.STEEL)
    "accepted_as_risk" -> DispositionLook("accepted as a risk", "Accepted", ChipTone.Neutral, Glyph.WARN)
    else -> DispositionLook(disposition, capital(disposition), ChipTone.Neutral, Glyph.CHECK)
}

// whyOf says why a finding was settled: a rejection's reason, a deferral's boundary, then the Director's reason, or his
// words when he settled it in the conversation. After closure the Director's reason is the after-closure row's instead.
private fun whyOf(item: DesignLedgerItemRow): List<String> {
    val who = whoOf(item.maker)
    val own = when {
        item.disposition == "rejected" && item.reason.isNotEmpty() -> "Rejected because: ${item.reason}"
        item.disposition == "deferred" && item.boundary.isNotEmpty() -> "Deferred until ${item.boundary}"
        else -> ""
    }
    val quote = item.maker?.quote.orEmpty()
    val makerReason = if (item.disposition in AFTER_CLOSURE) "" else item.maker?.reason.orEmpty()
    val maker = if (who == WHO_DIRECTOR) makerReason else if (quote.isEmpty()) "" else "“$quote”"
    return listOf(own, maker).filter { it.isNotEmpty() }
}

// withConcern gives a closure concern the evidence, the smallest change and, when the item names none, the rows its
// closure pass returned for it: the ledger holds only the concern's text. An item no return names is drawn as it is.
private fun withConcern(item: DesignLedgerItemRow, closed: DesignSteelmanReturnRow?): DesignLedgerItemRow {
    val concern = closed?.concerns?.firstOrNull { it.id == item.id } ?: return item
    return item.copy(evidence = concern.evidence, change = concern.change, affects = item.affects.ifEmpty { concern.affects })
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
    decide: FindingDecide?,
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
        items.forEach { item -> Finding(item, stage.frozen, anchors, unfolded = false, talk = talk, decide = decide) }
    }
}

/**
 * A choice on a finding that opens a form for its words (formChoices in web/src/designsteelman.tsx): the [disposition] it
 * gives, whether its words are the [boundary] or the reason, the [label] over its box, and its [primary] button's words,
 * which name the finding.
 */
private enum class FormChoice(val disposition: String, val boundary: Boolean, val label: String, val primary: (String) -> String) {
    REJECT("rejected", false, "Why it is rejected", { "Reject $it" }),
    DEFER("deferred", true, "Deferred until: the boundary that reopens it", { "Defer $it" }),
    RISK("accepted_as_risk", false, "Why it is accepted as a risk", { "Accept $it as a risk" }),
    REVISED("revised_after_closure", false, "What was revised, and why", { "Mark $it revised" }),
}

/** One of the two choices an open finding offers once the ledger has frozen, in the order they are offered. */
private class AfterChoice(val choice: FormChoice, val label: String, val glyph: Glyph)

private val AFTER_CHOICES = listOf(
    AfterChoice(FormChoice.RISK, "Accept as a risk, with a reason…", Glyph.WARN),
    AfterChoice(FormChoice.REVISED, "Revised after closure, with a reason…", Glyph.EDIT),
)

/** What a finding's decision controls have open: nothing, the menu of its choices before the freeze, or one choice's form. */
private sealed interface Decide {
    data object None : Decide
    data object Menu : Decide
    data class Form(val choice: FormChoice) : Decide
}

/**
 * One of the steelman's findings (O.finding) on the well's ground: on the attention rail while open, on the engine's when
 * the Director decided it; its id chip, its impact, a lock while the ledger is frozen, and its disposition as a toned chip
 * with its icon. Once settled, who settled it and when, why, the revision note with the edit icon, and the dispositions it
 * had before, oldest first; while it waits on a question, that it does. Then what it affects, its evidence in mono, its
 * smallest change, closure's word and note, and, once closure has run, the after-closure row. A settled finding folds to
 * its head and by-line, and its head opens and shuts the rest. An open finding offers "Talk about this finding" while the
 * ledger is not frozen and [talk] is given. A concern closure raised is drawn open ([unfolded]). The finding is the place
 * its id brings into view.
 *
 * With [decide], the finding's decision sits beside its talk: before the freeze, "Decide it here" (or "Decide it
 * differently", once settled) opens a menu of Adopt, Reject with a reason and Defer with a boundary; after it, an open
 * finding offers Accept as a risk and Revised after closure, each with its reason, and a settled one offers nothing. A form
 * sends only with words, and Cancel shuts it. A decision that lands shuts its form; a refused one keeps the form and its
 * words and shows the refusal under the finding.
 */
@Composable
private fun Finding(
    item: DesignLedgerItemRow,
    frozen: Boolean,
    anchors: PageAnchors,
    unfolded: Boolean,
    talk: ((DesignLedgerItemRow) -> Unit)?,
    decide: FindingDecide?,
) {
    val settled = item.disposition != "open"
    var open by remember(item.id) { mutableStateOf(!settled || unfolded) }
    val look = dispositionLookOf(item.disposition)
    val who = whoOf(item.maker)
    val send = decide?.sendOf?.invoke(item.id) ?: ThreadSend.Idle
    val sending = send == ThreadSend.Sending
    var chosen by remember(item.id) { mutableStateOf<Decide>(Decide.None) }
    var draft by remember(item.id) { mutableStateOf("") }
    var refusal by remember(item.id) { mutableStateOf("") }
    // Whether a decision of this finding is out: once its send ends, a landed one shuts the form and a refused one shows why.
    var asked by remember(item.id) { mutableStateOf(false) }
    LaunchedEffect(send) {
        if (!asked || send == ThreadSend.Sending) return@LaunchedEffect
        if (send is ThreadSend.Failed) {
            refusal = send.reason
        } else {
            chosen = Decide.None
            draft = ""
        }
        asked = false
    }
    // offered is whether the decision controls are drawn: before the freeze on any finding, after it on an open one only.
    // current is the choice whose menu or form is open, unless the freeze has overtaken it: before the freeze an
    // after-closure form has no place, and after it neither the menu nor a form for the choices before it.
    val offered = open && decide != null && (!frozen || !settled)
    val current = when (val held = chosen) {
        Decide.None -> Decide.None
        Decide.Menu -> if (frozen) Decide.None else Decide.Menu
        is Decide.Form -> if (AFTER_CHOICES.any { it.choice == held.choice } == frozen) held else Decide.None
    }
    val choose = { next: Decide ->
        chosen = next
        draft = ""
        refusal = ""
    }
    val decideWith = { disposition: String, reason: String, boundary: String ->
        if (decide != null && !sending) {
            refusal = ""
            asked = true
            decide.dispose(item.id, disposition, reason, boundary)
        }
    }
    val talkOffered = !settled && !frozen && talk != null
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
        if (settled) ByLines(item, who, look)
        if (!settled && item.question > 0L) WaitsOn(item)
        if (open) FindingBody(item, who, look)
        if (open && (talkOffered || offered)) {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.twelve), itemVerticalAlignment = Alignment.CenterVertically) {
                if (talkOffered) FindingControl(DESIGN_FINDING_TALK_TAG_PREFIX + item.id, Glyph.CHAT, "Talk about this finding") { talk(item) }
                if (offered && !frozen) {
                    FindingControl(DESIGN_FINDING_DECIDE_TAG_PREFIX + item.id, Glyph.EDIT, if (settled) "Decide it differently" else "Decide it here") {
                        choose(if (current == Decide.Menu) Decide.None else Decide.Menu)
                    }
                }
                if (offered && frozen) {
                    AFTER_CHOICES.forEach { after ->
                        FindingControl(choiceTagOf(item, after.choice.disposition), after.glyph, after.label) { choose(Decide.Form(after.choice)) }
                    }
                }
            }
        }
        if (offered && current == Decide.Menu) {
            DecideMenu(
                item,
                onAdopt = { decideWith("adopted", "", "") },
                onForm = { choice -> choose(Decide.Form(choice)) },
            )
        }
        if (offered && current is Decide.Form) {
            val choice = current.choice
            FindingForm(item, choice, draft, { draft = it }, sending, onCancel = { choose(Decide.None) }) {
                val words = draft.trim()
                decideWith(choice.disposition, if (choice.boundary) "" else words, if (choice.boundary) words else "")
            }
        }
        if (refusal.isNotEmpty()) InlineNote(refusal, NoteTone.Error, Modifier.testTag(DESIGN_FINDING_REFUSAL_TAG_PREFIX + item.id), icon = true)
    }
}

// choiceTagOf is the tag of the choice of [item] that gives [disposition].
private fun choiceTagOf(item: DesignLedgerItemRow, disposition: String): String = "$DESIGN_FINDING_CHOICE_TAG_PREFIX${item.id}:$disposition"

// ByLines is a settled finding's by-line: who settled it and when, from when its newest disposition was given; why; the
// revision note with the edit icon; and each disposition it had before its newest, oldest first, with its verb, who and when.
@Composable
private fun ByLines(item: DesignLedgerItemRow, who: String, look: DispositionLook) {
    ByMark(who = who, verb = look.verb, at = contractClock(item.disposed))
    whyOf(item).forEach { Text(it, color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small) }
    if (item.revised.isNotEmpty()) {
        Row(
            modifier = Modifier.testTag(DESIGN_FINDING_REVISED_TAG_PREFIX + item.id).semantics(mergeDescendants = true) {},
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        ) {
            GlyphIcon(Glyph.EDIT, OrreryTokens.Ink.two)
            Text(codeSpans(item.revised), color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
        }
    }
    item.dispositions.dropLast(1).forEachIndexed { index, earlier: DesignDispositionRow ->
        ByMark(
            who = whoOf(earlier.maker),
            verb = dispositionLookOf(earlier.disposition).verb,
            at = contractClock(earlier.time),
            modifier = Modifier.testTag("$DESIGN_FINDING_EARLIER_TAG_PREFIX${item.id}:$index"),
        )
    }
}

// WaitsOn says an open finding waits on the question raised for it, which has its own box, and that the Director
// recommends an answer.
@Composable
private fun WaitsOn(item: DesignLedgerItemRow) {
    FlowRow(
        modifier = Modifier.testTag(DESIGN_FINDING_WAITS_TAG_PREFIX + item.id).semantics(mergeDescendants = true) {},
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        itemVerticalAlignment = Alignment.CenterVertically,
    ) {
        GlyphIcon(Glyph.QUESTION, OrreryTokens.Ink.two)
        Text("Waits on", color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
        IdChip("Q${item.question}")
        Text(
            ", which has its own box under Questions and in the conversation. The Director recommends an answer.",
            color = OrreryTokens.Ink.two,
            style = OrreryTokens.Type.small,
        )
    }
}

// FindingControl is one quiet control of a finding, its glyph and its words, a touch control high.
@Composable
private fun FindingControl(tag: String, glyph: Glyph, label: String, onClick: () -> Unit) {
    Row(
        modifier = Modifier
            .testTag(tag)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics(mergeDescendants = true) {}
            .heightIn(min = OrreryTokens.Size.controlTouch),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        GlyphIcon(glyph, OrreryTokens.Ink.two)
        Text(label, color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
    }
}

// DecideMenu is the menu a finding's "Decide it here" opens before the freeze: Adopt, which decides it at once; and Reject,
// with a reason, and Defer, with a boundary, each of which opens its form.
@Composable
private fun DecideMenu(item: DesignLedgerItemRow, onAdopt: () -> Unit, onForm: (FormChoice) -> Unit) {
    val shape = RoundedCornerShape(OrreryTokens.Radius.two)
    Column(
        modifier = Modifier
            .testTag(DESIGN_FINDING_MENU_TAG_PREFIX + item.id)
            .clip(shape)
            .background(OrreryTokens.Surface.raised)
            .border(OrreryTokens.Size.hairline, OrreryTokens.Line.firm, shape),
    ) {
        MenuRow(choiceTagOf(item, "adopted"), Glyph.CHECK, "Adopt", onAdopt)
        MenuRow(choiceTagOf(item, FormChoice.REJECT.disposition), Glyph.CROSS, "Reject, with a reason…") { onForm(FormChoice.REJECT) }
        MenuRow(choiceTagOf(item, FormChoice.DEFER.disposition), Glyph.CLOCK, "Defer, with a boundary…") { onForm(FormChoice.DEFER) }
    }
}

@Composable
private fun MenuRow(tag: String, glyph: Glyph, label: String, onClick: () -> Unit) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(tag)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics(mergeDescendants = true) {}
            .heightIn(min = OrreryTokens.Size.controlTouch)
            .padding(horizontal = OrreryTokens.Space.twelve),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        GlyphIcon(glyph, OrreryTokens.Ink.two)
        Text(label, color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
    }
}

// FindingForm is the form of a choice that takes words: its label over its box, its primary button named for the finding,
// which sends only with words and while nothing is out, and Cancel.
@Composable
private fun FindingForm(
    item: DesignLedgerItemRow,
    choice: FormChoice,
    draft: String,
    onType: (String) -> Unit,
    sending: Boolean,
    onCancel: () -> Unit,
    onSend: () -> Unit,
) {
    Column(modifier = Modifier.testTag(DESIGN_FINDING_FORM_TAG_PREFIX + item.id), verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        Text(choice.label.inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
        OutlinedTextField(
            value = draft,
            onValueChange = onType,
            enabled = !sending,
            modifier = Modifier.fillMaxWidth().testTag(DESIGN_FINDING_BOX_TAG_PREFIX + item.id),
        )
        Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            Btn(
                label = choice.primary(item.id),
                onClick = onSend,
                variant = BtnVariant.PRIMARY,
                enabled = !sending && draft.isNotBlank(),
                modifier = Modifier.testTag(DESIGN_FINDING_SEND_TAG_PREFIX + item.id),
            )
            Btn(label = "Cancel", onClick = onCancel, variant = BtnVariant.QUIET, modifier = Modifier.testTag(DESIGN_FINDING_CANCEL_TAG_PREFIX + item.id))
        }
    }
}

// FindingBody is a finding's labelled list: Affects, each contract its rows are in as a chip with the doc icon and the
// rows' id chips after it, or, naming no row, its contract as a chip or a row by its id; Evidence in mono; Smallest
// change; Closure as a chip, satisfied or still open, with its note; and, once closure has run, After closure: how the
// item was left, by whom and why.
@Composable
private fun FindingBody(item: DesignLedgerItemRow, who: String, look: DispositionLook) {
    Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
        if (item.affects.isNotEmpty() || item.contract.isNotEmpty()) {
            FindingField("Affects", Modifier.testTag(DESIGN_FINDING_AFFECTS_TAG_PREFIX + item.id).semantics(mergeDescendants = true) {}) {
                if (item.affects.isNotEmpty()) {
                    affectsGroupsOf(item.affects).forEach { group ->
                        FlowRow(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four), itemVerticalAlignment = Alignment.CenterVertically) {
                            Chip(contractSlug(group.contract), ChipTone.Neutral, glyph = Glyph.DOC)
                            group.rows.forEach { IdChip(it) }
                        }
                    }
                } else {
                    when {
                        '/' in item.contract -> Chip(contractSlug(item.contract), ChipTone.Neutral, glyph = Glyph.DOC)
                        ROW_ID.matches(item.contract) -> IdChip(item.contract)
                        else -> Text(item.contract, color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
                    }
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
        if (item.disposition in AFTER_CLOSURE) {
            FindingField("After closure", Modifier.testTag(DESIGN_FINDING_AFTER_TAG_PREFIX + item.id).semantics(mergeDescendants = true) {}) {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four), itemVerticalAlignment = Alignment.CenterVertically) {
                    Chip(look.word, look.tone, glyph = look.glyph)
                    GlyphIcon(whoGlyphOf(who), whoInkOf(who))
                    Text("by ${whoNameOf(who)}", color = whoInkOf(who), style = OrreryTokens.Type.small)
                    if (item.reason.isNotEmpty()) Text(item.reason, color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
                }
            }
        }
    }
}

// A row's short id, R4 or F2, as an Affects names a row of the contract.
private val ROW_ID = Regex("^[A-Z]\\d+$")

@Composable
private fun FindingField(label: String, modifier: Modifier = Modifier, content: @Composable () -> Unit) {
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
        Text(label.inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
        content()
    }
}

// ---------- closure ----------

// ClosurePart draws closure under its own sub-head: its pass line, or that it examined nothing; what it was told changed
// (the words of the log line that started it); the concerns the changes raised, drawn open, each with the evidence and
// smallest change its return gave it; what it asks for; with READY that every adopted finding is satisfied; and its
// coverage.
@Composable
private fun ClosurePart(
    stage: DesignStageRow,
    log: List<DesignLogRow>,
    now: Long,
    anchors: PageAnchors,
    closure: PassStand,
    closed: DesignSteelmanReturnRow?,
    decide: FindingDecide?,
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
            concerns.forEach { Finding(withConcern(it, closed), frozen = true, anchors = anchors, unfolded = true, talk = null, decide = decide) }
        }
        if (closed != null && closed.asksFor.isNotEmpty()) {
            Column(modifier = Modifier.testTag(DESIGN_RETURN_TAG_PREFIX + "asks:closure").semantics(mergeDescendants = true) {}) {
                Text("What it asks for".inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
                Text(codeSpans(closed.asksFor), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
            }
        }
        if (closure is PassStand.Used && closure.verdict == "READY") {
            InlineNote("Every adopted finding is satisfied, nothing is left open, and the changes raised no concern.", NoteTone.Ok, icon = true)
        }
        if (closed != null) Coverage("coverage:closure", closed)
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
