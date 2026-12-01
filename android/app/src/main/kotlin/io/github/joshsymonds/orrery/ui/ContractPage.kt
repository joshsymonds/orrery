package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withStyle
import io.github.joshsymonds.orrery.api.ContractDecisionRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

/** The tag of a contract page's scrolling body (O.contractPage and O.contractBody in contract.js). */
internal const val CONTRACT_PAGE_TAG = "contract-page"

/**
 * The tag prefix of a section of the contract page, followed by the section's key, in the document's order (the ten
 * sections of O.contractBody in contract.js).
 */
internal const val CONTRACT_SECTION_TAG_PREFIX = "contract-section:"

/** The tag of the contract's length meter's value, on the decision line (O.lengthMeter in design.js). */
internal const val CONTRACT_LENGTH_TAG = "contract-length"

/** The tag of the decision line: the title, the level of care, the decisions needed, the record and its links (O.dline). */
internal const val CONTRACT_DLINE_TAG = "contract-dline"

/** The tag of the decision line's record words: the version, when, and the pass that read it (O.dline's record). */
internal const val CONTRACT_RECORD_TAG = "contract-record"

/** The tag of the decision line's by-mark: who accepted or set the contract aside (O.dline's ByMark). */
internal const val CONTRACT_BY_TAG = "contract-by"

/** The tag of the decision line's writer link, the conversation that wrote the contract (O.dline's by-line). */
internal const val CONTRACT_WRITER_TAG = "contract-writer"

/** The tag of the decision line's versions toggle, which opens the versions table (O.dline and O.versionList). */
internal const val CONTRACT_VERSIONS_TAG = "contract-versions"

/** The tag prefix of a row of the versions table, followed by the version's number (O.versionList in contract.js). */
internal const val CONTRACT_VERSION_TAG_PREFIX = "contract-version:"

/** The tag of the decision line's start order: "starts first", or "after" and a chip for each (O.afterChips). */
internal const val CONTRACT_AFTER_TAG = "contract-after"

/** The tag prefix of one after chip, followed by the id of the contract it starts after (O.afterChips). */
internal const val CONTRACT_AFTER_CHIP_TAG_PREFIX = "contract-after:"

/** The tag of the decision line's epic link, its epic and where it stands (O.dline's epic). */
internal const val CONTRACT_EPIC_TAG = "contract-epic"

/** The tag of the band of the design's contracts at the page's top (O.contractBand in contract.js). */
internal const val CONTRACT_BAND_TAG = "contract-band"

/** The tag prefix of one chip of the band, followed by its contract's id (O.contractBand's tchip). */
internal const val CONTRACT_BAND_CHIP_TAG_PREFIX = "contract-band:"

/** The tag of the note at the top of a reopened contract (contract-reopened). */
internal const val CONTRACT_REOPENED_TAG = "contract-reopened"

/** The tag of the banner over an older version the owner picked, with Read the newest (contract-versions). */
internal const val CONTRACT_OLDER_TAG = "contract-older"

/** The tag of the older banner's Read the newest link. */
internal const val CONTRACT_READ_NEWEST_TAG = "contract-read-newest"

/** The tag of the care note under the failures: the level of care in its tone, and the failures that set it. */
internal const val CONTRACT_CARE_TAG = "contract-care"

/**
 * The tag prefix of a failure, requirement, premise or release step's row, followed by the row's id (the rows of
 * O.contractBody in contract.js). A release step's id is S and its position, as the server names it.
 */
internal const val CONTRACT_ROW_TAG_PREFIX = "contract-row:"

/** The tag prefix of an addition's row, followed by the addition's id, A<n> counted from 1 (O.contractBody's additions). */
internal const val ADDITION_ROW_TAG_PREFIX = "contract-addition:"

/** The tag prefix of an addition's Keep control, followed by the addition's id (the Keep of O.contractBody in contract.js). */
internal const val ADDITION_KEEP_TAG_PREFIX = "addition-keep:"

/** The tag prefix of an addition's Strike control, followed by the addition's id (the Strike of O.contractBody in contract.js). */
internal const val ADDITION_STRIKE_TAG_PREFIX = "addition-strike:"

/** The tag prefix of an addition's decided chip, kept or struck, followed by the addition's id. */
internal const val ADDITION_DECIDED_TAG_PREFIX = "addition-decided:"

/** The tag prefix of an addition's by-mark, who kept or struck it, followed by the addition's id (O.by). */
internal const val ADDITION_BY_TAG_PREFIX = "addition-by:"

/** The tag prefix of an addition's asked line, when it was asked in the conversation, followed by the addition's id. */
internal const val ADDITION_ASKED_TAG_PREFIX = "addition-asked:"

/**
 * The tag prefix of a step's "none" undo chip, followed by the step's position, counted from 1 as the step is numbered,
 * on a step that cannot be undone (the undo column of O.contractBody in contract.js).
 */
internal const val STEP_UNDO_NONE_TAG_PREFIX = "step-undo-none:"

/** The tag of the release steps section's word at its head's end: read this before Accept, or you read this. */
internal const val STEPS_READ_TAG = "contract-steps-read"

/** The tag prefix of an alternative's row, followed by its index counted from 0 (the approach table of O.contractBody). */
internal const val CONTRACT_ALTERNATIVE_TAG_PREFIX = "contract-alternative:"

/** The tag prefix of a contract decision's block, followed by the decision's id, D<n> (O.contractBody's decisions). */
internal const val CONTRACT_DECISION_TAG_PREFIX = "contract-decision:"

/**
 * The tag prefix of one option of a decision, followed by the decision's id, a colon and the option's index counted
 * from 0, which carries a "recommended" chip when it is the recommendation.
 */
internal const val CONTRACT_OPTION_TAG_PREFIX = "contract-option:"

/** The tag prefix of a decision's answer box, followed by the decision's id. */
internal const val DECISION_BOX_TAG_PREFIX = "decision-box:"

/** The tag prefix of a decision's icon-only Send, which answers it with the box's words, followed by the decision's id. */
internal const val DECISION_SEND_TAG_PREFIX = "decision-send:"

/** The tag prefix of a decision's Accept, which answers it with its recommendation, followed by the decision's id. */
internal const val DECISION_ACCEPT_TAG_PREFIX = "decision-accept:"

/** The tag prefix of the reason an answer to a decision did not land, followed by the decision's id. */
internal const val DECISION_REFUSAL_TAG_PREFIX = "decision-refused:"

/** The tag prefix of a failure's response, "what we do", led by its verb in bold, followed by the failure's id. */
internal const val FAILURE_RESPONSE_TAG_PREFIX = "failure-response:"

/** The tag prefix of who rated a failure, "Rated by you · 13:21" with its words, followed by the failure's id. */
internal const val FAILURE_RATED_TAG_PREFIX = "failure-rated:"

/** The tag prefix of a premise's survival chip, followed by the premise's id (O.contractBody's premises). */
internal const val PREMISE_SURVIVES_TAG_PREFIX = "premise-survives:"

/** The tag prefix of one piece of a requirement's evidence item drawn in code, a test file or its command, followed by the requirement's id. */
internal const val REQUIREMENT_ITEM_TAG_PREFIX = "requirement-item:"

/** The tag of the decisions section's note when none is open: "None." or "None. Settled:". */
internal const val CONTRACT_DECISIONS_NONE_TAG = "contract-decisions-none"

/** The tag prefix of a row's Talk control, followed by the row's id (the rowCtl of O.contractBody in contract.js). */
internal const val CONTRACT_TALK_TAG_PREFIX = "contract-talk:"

/** The tag prefix of a "Refused by the checks" line, followed by the row or field it refused (O.contractBody). */
internal const val CONTRACT_REFUSAL_TAG_PREFIX = "contract-refused:"

/** The tag prefix of a row's pending chip, what the Director is doing to it, followed by the row's id. */
internal const val CONTRACT_PENDING_TAG_PREFIX = "contract-pending:"

/** The tag prefix of one keyed line of the checks section, followed by its key (O.contractBody's checks-list). */
internal const val CONTRACT_CHECK_TAG_PREFIX = "contract-check:"

/** Semantics key: the level of the length meter, on its value's node (O.lengthMeter in design.js). */
internal val LengthLevelKey = SemanticsPropertyKey<LengthLevel>("LengthLevel")

/**
 * How the page answers the contract's open decisions (DecisionAnswering in web/src/contract.tsx): whether a call is
 * [sending], the [refusal] the last answer drew, as the decision it concerns and its words, and the calls that answer a
 * decision with the owner's words, [onWords], or with its recommendation, [onAccept].
 */
internal class DecisionAnswering(
    val sending: Boolean,
    val refusal: Pair<String, String>?,
    val onWords: (decision: String, words: String) -> Unit,
    val onAccept: (decision: String) -> Unit,
)

/**
 * What a contract page draws besides its record: [thread] draws one of the design's questions; [onKeep] and [onStrike]
 * take an addition's position, counted from 0, while [sending] holds them; [additionRefusal] is the refusal an addition's
 * row draws, by its position; [answering] answers the contract's open decisions on the page, null where they are drawn to
 * read only; [onShown] is told the version and rows to mark shown once the irreversible section is on screen; [onPick]
 * draws a version of the versions table and [onReadNewest] the newest again; [ways] are the record's ways out; [work]
 * draws the work of an accepted contract and [foot] the accept bar. [reveal] is the id of the failure, requirement or
 * premise the page was opened at, brought into view once it is drawn, as a research report's Became link opens it; null
 * opens the page at its top.
 */
internal class PageParts(
    val thread: @Composable (DesignQuestionRow) -> Unit = {},
    val onKeep: (Int) -> Unit = {},
    val onStrike: (Int) -> Unit = {},
    val sending: Boolean = false,
    val additionRefusal: Pair<Int, String>? = null,
    val answering: DecisionAnswering? = null,
    val onShown: (Long, List<String>) -> Unit = { _, _ -> },
    val onPick: (Long) -> Unit = {},
    val onReadNewest: () -> Unit = {},
    val ways: RecordWays = RecordWays(),
    val work: (@Composable () -> Unit)? = null,
    val foot: @Composable () -> Unit = {},
    val reveal: String? = null,
)

// The sections' names, in the document's order, with the key each is tagged by, and its icon and hue (contract.js LOOK).
private const val INTENT = "What you asked for"
private const val FAILURES = "What could go wrong, and how much we care"
private const val ADDITIONS = "Things you did not ask for"
private const val REQUIREMENTS = "What will be true when done"
private const val PREMISES = "What I’m assuming"
private const val EXCLUSIONS = "What we won’t do"
private const val APPROACH = "How, and why not the other ways"
private const val RELEASE = "What leaves this machine or can’t be undone"
private const val DECISIONS = "Decisions I need from you"
private const val CHECKS = "Checks the machines run"

/** One section's key, icon and hue. */
private data class SectionLook(val key: String, val glyph: Glyph, val hue: SectionHue)

private val LOOKS = mapOf(
    INTENT to SectionLook("intent", Glyph.PERSON, SectionHue.REF),
    FAILURES to SectionLook("failures", Glyph.WARN, SectionHue.THREE),
    ADDITIONS to SectionLook("additions", Glyph.PLUS, SectionHue.TWO),
    REQUIREMENTS to SectionLook("requirements", Glyph.CHECK, SectionHue.FOUR),
    PREMISES to SectionLook("premises", Glyph.QUESTION, SectionHue.ONE),
    EXCLUSIONS to SectionLook("exclusions", Glyph.CROSS, SectionHue.HALT),
    APPROACH to SectionLook("approach", Glyph.GEAR, SectionHue.FIVE),
    RELEASE to SectionLook("steps", Glyph.OPEN, SectionHue.ENGINE),
    DECISIONS to SectionLook("decisions", Glyph.QUESTION, SectionHue.REF),
    CHECKS to SectionLook("checks", Glyph.SHELL, SectionHue.OK),
)

/** The section a refused write's field belongs to, by the body field the checks name. */
private val SECTION_OF_FIELD = mapOf(
    "intent" to INTENT,
    "failures" to FAILURES,
    "care" to FAILURES,
    "additions" to ADDITIONS,
    "requirements" to REQUIREMENTS,
    "premises" to PREMISES,
    "exclusions" to EXCLUSIONS,
    "approach" to APPROACH,
    "alternatives" to APPROACH,
    "release_steps" to RELEASE,
    "release_then" to RELEASE,
    "decisions" to DECISIONS,
    "checks" to CHECKS,
)

/** The fixed line every contract's checks carry for the Quality Bar, in round 8's words. */
internal const val QUALITY_BAR =
    "Fixed for every epic: failing, low-quality or bad code is unacceptable; missing a platonic ideal is not a defect."

/** The keys of a contract's checks the page draws as their own lines, in the order it draws them (O.contractBody). */
private val CHECK_KEYS = listOf("Done", "Evidence", "Steps")
private const val QUALITY_BAR_KEY = "Quality bar"
private const val REVIEW_GATE_KEY = "Review gate"

/**
 * A contract's checks as the page draws them: its keyed lines (Done, Evidence, Steps, then the fixed Quality bar, then the
 * Review gate) each under its key, and any other line under "Checks". The Quality Bar line the checks carry verbatim is
 * the fixed line's, and is not drawn twice.
 */
internal fun checksLinesOf(checks: String): List<Pair<String, String>> {
    val keyed = LinkedHashMap<String, MutableList<String>>()
    val loose = mutableListOf<String>()
    for (raw in checks.lines()) {
        val line = raw.trim()
        if (line.isEmpty() || line.startsWith("Quality Bar:", ignoreCase = true)) continue
        val key = (CHECK_KEYS + REVIEW_GATE_KEY).firstOrNull { line.startsWith("$it:", ignoreCase = true) }
        if (key == null) {
            loose += line
        } else {
            keyed.getOrPut(key) { mutableListOf() } += line.substring(key.length + 1).trim()
        }
    }
    return buildList {
        if (loose.isNotEmpty()) add("Checks" to loose.joinToString("\n"))
        CHECK_KEYS.forEach { key -> keyed[key]?.let { add(key to it.joinToString("\n")) } }
        add(QUALITY_BAR_KEY to QUALITY_BAR)
        keyed[REVIEW_GATE_KEY]?.let { add(REVIEW_GATE_KEY to it.joinToString("\n")) }
    }
}

/**
 * A contract's page, round 8's one contract page (O.contractPage and O.contractBody in contract.js, web/src/contract.tsx):
 * the band of its design's contracts, the delegation banner when the Director decided it, the decision line, the work once
 * accepted, then the ten sections of its document in order, each row on its rail with its controls and refusals; and the
 * accept bar at its foot, which stays in place while the body scrolls. Everything is drawn from [view]; [parts] are what
 * the page draws besides and how its presses go out. The scrolling body carries [CONTRACT_PAGE_TAG].
 */
@Composable
internal fun ContractPage(view: ContractView, parts: PageParts, modifier: Modifier = Modifier) {
    Column(modifier = modifier.fillMaxWidth()) {
        Column(
            modifier = Modifier
                .weight(1f, fill = false)
                .fillMaxWidth()
                .testTag(CONTRACT_PAGE_TAG)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.sixteen),
        ) {
            if (view.band.isNotEmpty()) ContractBand(view.band, parts.ways.onOpenContract)
            view.delegated?.let { DelegatedBanner(it, onDecided = parts.ways.onOpenDesign) }
            view.reopened?.let { InlineNote(it, NoteTone.Quiet, Modifier.testTag(CONTRACT_REOPENED_TAG)) }
            view.older?.let { (drawn, newest) -> OlderBanner(drawn, newest, parts.onReadNewest) }
            DecisionLine(view, parts)
            parts.work?.invoke()
            val body = view.body
            if (body == null) {
                InlineNote(NOT_PROPOSED, NoteTone.Quiet)
            } else {
                Body(view, body, parts)
            }
        }
        Box(modifier = Modifier.padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight)) {
            parts.foot()
        }
    }
}

/**
 * The band of the design's contracts (O.contractBand in contract.js): on the phone the chips alone, since the sheet's
 * head names the design. One chip per contract in start order, its short name and short state in its tone, an accepted
 * one led by its epic's rim, the one open marked current; a press on another opens it.
 */
@Composable
internal fun ContractBand(chips: List<BandChip>, onOpen: ((String) -> Unit)?) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState())
            .testTag(CONTRACT_BAND_TAG),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        chips.forEach { chip ->
            val shape = RoundedCornerShape(OrreryTokens.Radius.two)
            Row(
                modifier = Modifier
                    .clip(shape)
                    .then(
                        if (chip.current) {
                            Modifier
                                .background(OrreryTokens.Surface.raised, shape)
                                .border(OrreryTokens.Size.hairline, OrreryTokens.Role.focus, shape)
                        } else if (onOpen != null) {
                            Modifier.clickable(role = Role.Button) { onOpen(chip.id) }
                        } else {
                            Modifier
                        },
                    )
                    .semantics(mergeDescendants = true) {
                        selected = chip.current
                        set(ChipToneKey, chipToneOf(chip.tone))
                    }
                    .testTag(CONTRACT_BAND_CHIP_TAG_PREFIX + chip.id)
                    .padding(horizontal = OrreryTokens.Space.eight, vertical = OrreryTokens.Space.four),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            ) {
                chip.rim?.let { EpicMark(chip.id, it, OrreryTokens.Size.glyph) }
                Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
                    Text(
                        chip.name,
                        style = OrreryTokens.Type.small.copy(
                            fontWeight = if (chip.current) OrreryTokens.Font.Weight.bold else OrreryTokens.Font.Weight.regular,
                        ),
                        color = if (chip.current) OrreryTokens.Ink.one else OrreryTokens.Ink.three,
                        maxLines = 1,
                    )
                    Text(chip.words, style = OrreryTokens.Type.small, color = toneColourOf(chip.tone), maxLines = 1)
                }
            }
        }
    }
}

/** The banner over an older version: which version of how many, that it is not the newest, and Read the newest. */
@Composable
private fun OlderBanner(drawn: Long, newest: Long, onReadNewest: () -> Unit) {
    FlowRow(
        modifier = Modifier.fillMaxWidth().testTag(CONTRACT_OLDER_TAG),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Text("v$drawn of $newest · not the newest", style = OrreryTokens.Type.small, color = OrreryTokens.Role.attention)
        Text(
            "Read the newest",
            modifier = Modifier.clickable(role = Role.Button, onClick = onReadNewest).testTag(CONTRACT_READ_NEWEST_TAG),
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Role.ref,
        )
    }
}

/**
 * The decision line (O.dline in contract.js): the title; the level of care with the failures that set it, the decisions
 * needed and the length meter; the record words, the base and the by-mark; then the conversation that wrote it, the
 * versions toggle, what it starts after and its epic. The versions table opens under it.
 */
@Composable
private fun DecisionLine(view: ContractView, parts: PageParts) {
    val line = view.line
    var versionsOpen by remember(view.id) { mutableStateOf(false) }
    Column(
        modifier = Modifier.fillMaxWidth().testTag(CONTRACT_DLINE_TAG),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Text(line.title, style = OrreryTokens.Type.display, color = OrreryTokens.Ink.one)
        Facts {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
                Text("Level of care", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
                if (line.care.isEmpty()) {
                    Text("not yet rated", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.four)
                } else {
                    Chip(line.care, careToneOf(line.care))
                }
                if (line.careBy.isNotEmpty()) {
                    Text("set by", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
                    line.careBy.forEach { IdChip(it) }
                }
            }
            Text(
                buildAnnotatedString {
                    append("Decisions needed: ")
                    withStyle(
                        SpanStyle(
                            fontWeight = OrreryTokens.Font.Weight.bold,
                            color = if (line.open > 0) OrreryTokens.Role.attention else OrreryTokens.Ink.one,
                        ),
                    ) { append(if (line.open > 0) "${line.open}" else "none") }
                },
                style = OrreryTokens.Type.small,
                color = OrreryTokens.Ink.two,
            )
            line.length?.let { LengthMeter(it) }
        }
        if (line.record.isNotEmpty() || line.by != null) {
            Facts {
                if (line.record.isNotEmpty()) {
                    Text(line.record, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three, modifier = Modifier.testTag(CONTRACT_RECORD_TAG))
                }
                if (line.commit.isNotEmpty()) {
                    Text(
                        "⎇ ${line.commit.take(COMMIT_SHOWN)}",
                        style = OrreryTokens.Type.code,
                        color = OrreryTokens.Ink.three,
                        modifier = Modifier.testTag("contract-base").semantics { contentDescription = line.commit },
                    )
                }
                line.by?.let { ByMark(it.who, it.verb, Modifier.testTag(CONTRACT_BY_TAG), at = it.at, where = it.where, words = it.words) }
            }
        }
        Facts {
            line.writer?.let { writer -> WriterLink(writer, parts.ways.onOpenWriter?.let { open -> { open(view.conversation) } }) }
            if (line.versions.isNotEmpty()) {
                Row(
                    modifier = Modifier
                        .clickable(role = Role.Button) { versionsOpen = !versionsOpen }
                        .semantics(mergeDescendants = true) { selected = versionsOpen }
                        .testTag(CONTRACT_VERSIONS_TAG),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                ) {
                    GlyphIcon(if (versionsOpen) Glyph.CHEVRON_DOWN else Glyph.CHEVRON_RIGHT, OrreryTokens.Role.ref)
                    val count = line.versions.size
                    Text(if (count == 1) "1 version" else "$count versions", style = OrreryTokens.Type.small, color = OrreryTokens.Role.ref)
                }
            }
            line.after?.let { chips ->
                Row(
                    modifier = Modifier.testTag(CONTRACT_AFTER_TAG),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                ) { AfterChips(chips) }
            }
            line.epic?.let { words -> EpicLink(words, parts.ways.onOpenEpic?.let { open -> { open(view.id) } }) }
        }
    }
    if (versionsOpen) VersionsTable(line.versions, parts.onPick)
}

private const val COMMIT_SHOWN = 7

/** A line of the decision line's facts, which wrap on the phone. */
@Composable
private fun Facts(content: @Composable () -> Unit) {
    FlowRow(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.twelve),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        itemVerticalAlignment = Alignment.CenterVertically,
    ) { content() }
}

/** The length meter (O.lengthMeter in design.js): "length", its bar in its level's colour, its value, and its title. */
@Composable
private fun LengthMeter(length: LengthStat) {
    val hue = when (length.level) {
        LengthLevel.OK -> OrreryTokens.Series.five
        LengthLevel.WARN -> OrreryTokens.Level.warn
        LengthLevel.CRIT -> OrreryTokens.Level.crit
    }
    val ink = if (length.level == LengthLevel.OK) OrreryTokens.Ink.two else hue
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
        Text("length".inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.three)
        MeterBar(length.percent / PERCENT, hue, Modifier.width(OrreryTokens.Size.meterBarWidth))
        Text(
            length.value,
            modifier = Modifier.testTag(CONTRACT_LENGTH_TAG).semantics {
                set(LengthLevelKey, length.level)
                contentDescription = length.title
            },
            style = OrreryTokens.Type.small,
            color = ink,
        )
    }
}

private const val PERCENT = 100f

/** "written by the Director in ‹conversation›", the conversation a link while [onOpen] is given. */
@Composable
private fun WriterLink(writer: String, onOpen: (() -> Unit)?) {
    Row(
        modifier = Modifier
            .then(if (onOpen != null) Modifier.clickable(role = Role.Button, onClick = onOpen) else Modifier)
            .semantics(mergeDescendants = true) {}
            .testTag(CONTRACT_WRITER_TAG),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        GlyphIcon(Glyph.CHAT, OrreryTokens.Ink.three)
        Text(
            buildAnnotatedString {
                append("written by the Director in ")
                withStyle(SpanStyle(color = if (onOpen != null) OrreryTokens.Role.ref else OrreryTokens.Ink.one)) { append(writer) }
            },
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.three,
        )
    }
}


/** "its epic · building · 0 of 3 proven" with the pools icon, which opens the epic while [onOpen] is given. */
@Composable
private fun EpicLink(words: String, onOpen: (() -> Unit)?) {
    Row(
        modifier = Modifier
            .then(if (onOpen != null) Modifier.clickable(role = Role.Button, onClick = onOpen) else Modifier)
            .semantics(mergeDescendants = true) {}
            .testTag(CONTRACT_EPIC_TAG),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        val ink = if (onOpen != null) OrreryTokens.Role.ref else OrreryTokens.Ink.two
        GlyphIcon(Glyph.POOLS, ink)
        Text("its epic · $words", style = OrreryTokens.Type.small, color = ink)
    }
}

/**
 * The versions table (O.versionList, contract-versions), newest first and with no heads on the phone: each version a short
 * block, its number (new on the newest), when, "the Director", what changed with the changed rows' ids and the version's
 * words, and which steelman pass read it, or warn that none did. A press draws that version.
 */
@Composable
private fun VersionsTable(versions: List<VersionLine>, onPick: (Long) -> Unit) {
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
        versions.forEach { version ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(
                        if (version.drawn) OrreryTokens.Surface.raised else OrreryTokens.Surface.well,
                        RoundedCornerShape(OrreryTokens.Radius.two),
                    )
                    .clickable(role = Role.Button) { onPick(version.version) }
                    .semantics { selected = version.drawn }
                    .testTag(CONTRACT_VERSION_TAG_PREFIX + version.version)
                    .padding(OrreryTokens.Space.eight),
                verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            ) {
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                    itemVerticalAlignment = Alignment.CenterVertically,
                ) {
                    Chip("v${version.version}", if (version.newest) ChipTone.New else ChipTone.Neutral)
                    if (version.at.isNotEmpty()) Text(version.at, style = OrreryTokens.Type.code, color = OrreryTokens.Ink.three)
                    Text("the Director", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
                }
                if (version.changedRows.isNotEmpty() || version.words.isNotEmpty()) {
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                        itemVerticalAlignment = Alignment.CenterVertically,
                    ) {
                        version.changedRows.forEach { IdChip(it) }
                        if (version.words.isNotEmpty()) Text(version.words, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.one)
                    }
                }
                Chip(
                    passWords(version.pass),
                    if (version.pass == VersionPass.NONE) ChipTone.Attention else ChipTone.Neutral,
                    glyph = if (version.pass == VersionPass.NONE) Glyph.WARN else Glyph.STEEL,
                )
            }
        }
    }
}

/** The ten sections of the document, in order. A section of a first draft with nothing written in it yet is not drawn. */
@Composable
private fun Body(view: ContractView, body: DrawnBody, parts: PageParts) {
    val contract = body.contract
    val drafting = view.drafting
    Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.twentyFour)) {
        if (!(drafting && contract.intent.isEmpty())) {
            Section(view, INTENT) { Text(contract.intent, style = OrreryTokens.Type.body, color = OrreryTokens.Ink.two) }
        }
        if (!(drafting && contract.failures.isEmpty())) {
            Section(view, FAILURES, count = countOf(contract.failures.size)) { Failures(view, body, parts) }
        }
        if (!(drafting && contract.additions.isEmpty())) {
            val undecided = contract.additions.indices.count { view.additions.getOrNull(it) == null }
            Section(
                view,
                ADDITIONS,
                count = countOf(contract.additions.size),
                attention = view.attending && !view.frozen && undecided > 0,
            ) { Additions(view, body, parts) }
        }
        if (!(drafting && body.requirements.isEmpty())) {
            Section(view, REQUIREMENTS, count = countOf(body.requirements.size)) { Requirements(view, body, parts) }
        }
        if (!(drafting && contract.premises.isEmpty())) {
            Section(view, PREMISES, count = countOf(contract.premises.size)) { Premises(view, body, parts) }
        }
        if (!(drafting && contract.exclusions.isEmpty())) {
            Section(view, EXCLUSIONS) {
                contract.exclusions.forEach { Text("· $it", style = OrreryTokens.Type.body, color = OrreryTokens.Ink.one) }
            }
        }
        if (!(drafting && contract.approach.isEmpty() && contract.alternatives.isEmpty())) {
            Section(view, APPROACH) { Approach(body) }
        }
        if (!(drafting && contract.releaseSteps.isEmpty())) Steps(view, body, parts)
        if (!(drafting && body.decisions.isEmpty() && view.questions.isEmpty())) Decisions(view, body, parts)
        if (!(drafting && contract.checks.isEmpty())) {
            Section(view, CHECKS) { Checks(contract.checks) }
        }
    }
}

/** A section head's count: its rows, or none when it has none. */
private fun countOf(rows: Int): String = if (rows > 0) "$rows" else ""

/**
 * One section of the document: its head in its icon and hue, with its [count], [attention] and [rest]; its body; then the
 * checks' refusals of its fields. The section is tagged by its key.
 */
@Composable
private fun Section(
    view: ContractView,
    name: String,
    modifier: Modifier = Modifier,
    count: String = "",
    attention: Boolean = false,
    rest: @Composable (() -> Unit)? = null,
    content: @Composable () -> Unit,
) {
    val look = LOOKS.getValue(name)
    Column(
        modifier = modifier
            .fillMaxWidth()
            .testTag(CONTRACT_SECTION_TAG_PREFIX + look.key)
            .then(if (attention) Modifier.semantics { set(AttentionKey, true) } else Modifier),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        PageSectionHead(name, look.glyph, look.hue, note = AnnotatedString(count), attention = attention, rest = rest)
        content()
        view.marks.refused.filterKeys { SECTION_OF_FIELD[it] == name }.forEach { (field, why) -> Refused(field, why) }
    }
}

/** The checks' refusal of a row or a field, in a sentence in the bad role with the warn mark. */
@Composable
private fun Refused(key: String, why: String) {
    InlineNote("Refused by the checks: $why", NoteTone.Error, Modifier.testTag(CONTRACT_REFUSAL_TAG_PREFIX + key), icon = true)
}

/** The rail a row stands on: refused over pending over attention. */
private fun railOf(view: ContractView, id: String, attention: Boolean = view.attending && id in view.marks.concerned): Rail = when {
    id in view.marks.refused -> Rail.BAD
    id in view.marks.pending -> Rail.LIVE_DASHED
    attention -> Rail.ATTENTION
    else -> Rail.NONE
}

/** A row's lead: its id chip and its text in bold, then what the Director is doing to it and the version that changed it. */
@Composable
private fun RowLead(view: ContractView, id: String, text: String, struck: Boolean = false, tail: String = "") {
    FlowRow(
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
        itemVerticalAlignment = Alignment.CenterVertically,
    ) {
        IdChip(id)
        Text(
            buildAnnotatedString {
                withStyle(SpanStyle(fontWeight = OrreryTokens.Font.Weight.bold)) { append(text) }
                if (tail.isNotEmpty()) withStyle(SpanStyle(color = OrreryTokens.Ink.three)) { append(" $tail") }
            },
            style = OrreryTokens.Type.body.copy(textDecoration = if (struck) TextDecoration.LineThrough else null),
            color = if (struck) OrreryTokens.Ink.four else OrreryTokens.Ink.one,
        )
        view.marks.pending[id]?.let { pending ->
            Chip(
                when (pending) {
                    RowPending.CHANGING -> "being revised"
                    RowPending.ADDING -> "being written"
                    RowPending.REMOVING -> "being removed"
                },
                ChipTone.Live,
                Modifier.testTag(CONTRACT_PENDING_TAG_PREFIX + id),
            )
        }
        if (id in view.marks.changedRows) Chip("changed in v${view.marks.version}", ChipTone.New)
    }
}

/**
 * A row's modifier when it is the row the page was opened at ([on]): it brings the row into view once, when the row is
 * first drawn. Any other row's is this modifier unchanged.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun Modifier.revealedAt(on: Boolean): Modifier {
    if (!on) return this
    val requester = remember { BringIntoViewRequester() }
    LaunchedEffect(requester) { requester.bringIntoView() }
    return bringIntoViewRequester(requester)
}

/** The row's refusal under it, when the checks refused it. */
@Composable
private fun RowRefusal(view: ContractView, id: String) {
    view.marks.refused[id]?.let { Refused(id, it) }
}

@Composable
private fun Failures(view: ContractView, body: DrawnBody, parts: PageParts) {
    val contract = body.contract
    contract.failures.forEach { failure ->
        RailRow(railOf(view, failure.id), Modifier.revealedAt(parts.reveal == failure.id).testTag(CONTRACT_ROW_TAG_PREFIX + failure.id)) {
            RowLead(view, failure.id, failure.text)
            Chip(failure.rating, careToneOf(failure.rating))
            Text(
                buildAnnotatedString {
                    if (failure.verb.isNotEmpty()) {
                        withStyle(SpanStyle(fontWeight = OrreryTokens.Font.Weight.bold, color = OrreryTokens.Ink.one)) { append("${failure.verb}:") }
                        append(" ")
                    }
                    append(failure.response)
                },
                modifier = Modifier.testTag(FAILURE_RESPONSE_TAG_PREFIX + failure.id),
                style = OrreryTokens.Type.small,
                color = OrreryTokens.Ink.two,
            )
            Talk(view, failure.id, failure.text, parts.ways)
            view.rated[failure.id]?.let { ByMark(it.who, it.verb, Modifier.testTag(FAILURE_RATED_TAG_PREFIX + failure.id), at = it.at, words = it.words) }
            RowRefusal(view, failure.id)
        }
    }
    FlowRow(
        modifier = Modifier.testTag(CONTRACT_CARE_TAG).semantics(mergeDescendants = true) {},
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        itemVerticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            buildAnnotatedString {
                append("Level of care: ")
                withStyle(SpanStyle(fontWeight = OrreryTokens.Font.Weight.bold, color = careInk(contract.care))) { append(contract.care) }
                if (view.line.careBy.isNotEmpty()) append(", set by")
            },
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.three,
        )
        view.line.careBy.forEach { IdChip(it) }
    }
}

/** The ink of a level of care: severe bad, serious live, limited plain. */
private fun careInk(care: String): Color = when (care) {
    "severe" -> OrreryTokens.Role.bad
    "serious" -> OrreryTokens.Role.live
    else -> OrreryTokens.Ink.one
}

@Composable
private fun Additions(view: ContractView, body: DrawnBody, parts: PageParts) {
    val additions = body.contract.additions
    if (additions.isEmpty()) {
        InlineNote("Nothing was added. Every row traces to something you said.", NoteTone.Quiet)
        return
    }
    additions.forEachIndexed { index, addition ->
        val id = "A${index + 1}"
        val decision = view.additions.getOrNull(index)
        val deciding = view.keeping && decision == null
        val rail = railOf(view, id, attention = view.attending && !view.frozen && decision == null)
        RailRow(rail, Modifier.testTag(ADDITION_ROW_TAG_PREFIX + id)) {
            val struck = decision is AdditionDecision.Struck
            RowLead(view, id, addition.what, struck = struck, tail = if (addition.location.isEmpty()) "" else "at ${addition.location}")
            Text(addition.why, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
            Text(addition.cost, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                itemVerticalAlignment = Alignment.CenterVertically,
            ) {
                when {
                    decision is AdditionDecision.Kept ->
                        Chip("kept", ChipTone.Neutral, Modifier.testTag(ADDITION_DECIDED_TAG_PREFIX + id), glyph = Glyph.CHECK)
                    decision is AdditionDecision.Struck ->
                        Chip("struck", ChipTone.Neutral, Modifier.testTag(ADDITION_DECIDED_TAG_PREFIX + id), glyph = Glyph.CROSS)
                    deciding -> {
                        Btn("Keep", { parts.onKeep(index) }, Modifier.testTag(ADDITION_KEEP_TAG_PREFIX + id), enabled = !parts.sending)
                        Btn(
                            "Strike",
                            { parts.onStrike(index) },
                            Modifier.testTag(ADDITION_STRIKE_TAG_PREFIX + id),
                            variant = BtnVariant.QUIET,
                            enabled = !parts.sending,
                        )
                    }
                    view.frozen -> Chip("not decided", ChipTone.Neutral)
                }
                Talk(view, id, addition.what, parts.ways)
            }
            decision?.let { ByMark(it.by.who, it.by.verb, Modifier.testTag(ADDITION_BY_TAG_PREFIX + id), at = it.by.at, where = it.by.where, words = it.by.words) }
            if (deciding) {
                val asked = view.asked.getOrNull(index).orEmpty()
                InlineNote(
                    "Asked in the conversation${if (asked.isEmpty()) "" else " $asked"}. Say “keep it” or “strike it” there, " +
                        "or press here.",
                    NoteTone.Quiet,
                    Modifier.testTag(ADDITION_ASKED_TAG_PREFIX + id),
                )
            }
            if (decision is AdditionDecision.Struck) InlineNote(removedWords(decision.removed), NoteTone.Quiet)
            parts.additionRefusal?.takeIf { it.first == index }?.let { InlineNote(it.second, NoteTone.Error, icon = true) }
            RowRefusal(view, id)
        }
    }
}

/**
 * What a struck addition takes with it: the rows the Director removes as the next version, or that the next version comes
 * without it when no row goes with it.
 */
internal fun removedWords(removed: List<String>): String = when (removed.size) {
    0 -> "No row goes with it. The next version is coming without it."
    1 -> "${removed.single()} goes with it. The Director is removing it as the next version."
    else -> "${removed.joinToString(", ")} go with it. The Director is removing them as the next version."
}

@Composable
private fun Requirements(view: ContractView, body: DrawnBody, parts: PageParts) {
    body.requirements.forEach { requirement ->
        RailRow(
            railOf(view, requirement.id),
            Modifier.revealedAt(parts.reveal == requirement.id).testTag(CONTRACT_ROW_TAG_PREFIX + requirement.id),
        ) {
            RowLead(view, requirement.id, requirement.text)
            Evidence(requirement)
            Talk(view, requirement.id, requirement.text, parts.ways)
            RowRefusal(view, requirement.id)
        }
    }
}

/**
 * How a requirement will be known (Evidence in web/src/contract.tsx): a check's evidence in code, or a review's in words,
 * the test files its evidence item names and the command it runs, each in code, then the conclusion it is judged against
 * under it. A requirement that names neither an item nor evidence says so in the bad role.
 */
@Composable
private fun Evidence(requirement: EpicRequirementRow) {
    val item = requirement.tests.isNotEmpty() || requirement.capture.isNotEmpty()
    if (requirement.evidence.isEmpty() && !item) {
        Text("no evidence named", style = OrreryTokens.Type.small, color = OrreryTokens.Role.bad)
        return
    }
    if (requirement.evidence.isNotEmpty()) {
        if (requirement.kind == "review") {
            Text(requirement.evidence, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
        } else {
            Text(requirement.evidence, style = OrreryTokens.Type.code, color = OrreryTokens.Prose.code)
        }
    }
    val code = requirement.tests + listOfNotNull(requirement.capture.takeIf { it.isNotEmpty() }?.joinToString(" "))
    code.forEach { piece ->
        Text(
            piece,
            modifier = Modifier.testTag(REQUIREMENT_ITEM_TAG_PREFIX + requirement.id),
            style = OrreryTokens.Type.code,
            color = OrreryTokens.Prose.code,
        )
    }
    if (requirement.conclusion.isNotEmpty()) {
        Text(requirement.conclusion, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
    }
}

@Composable
private fun Premises(view: ContractView, body: DrawnBody, parts: PageParts) {
    body.contract.premises.forEach { premise ->
        RailRow(railOf(view, premise.id), Modifier.revealedAt(parts.reveal == premise.id).testTag(CONTRACT_ROW_TAG_PREFIX + premise.id)) {
            RowLead(view, premise.id, premise.text)
            Text(premise.ifWrong, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
            when (premise.survives) {
                true -> Chip("what you asked for survives", ChipTone.Ok, Modifier.testTag(PREMISE_SURVIVES_TAG_PREFIX + premise.id))
                false -> Chip("cannot survive", ChipTone.Bad, Modifier.testTag(PREMISE_SURVIVES_TAG_PREFIX + premise.id), glyph = Glyph.WARN)
                null -> Unit
            }
            Talk(view, premise.id, premise.text, parts.ways)
            RowRefusal(view, premise.id)
        }
    }
}

@Composable
private fun Approach(body: DrawnBody) {
    Text(body.contract.approach, style = OrreryTokens.Type.body, color = OrreryTokens.Ink.two)
    body.contract.alternatives.forEachIndexed { index, alternative ->
        RailRow(Rail.NONE, Modifier.testTag(CONTRACT_ALTERNATIVE_TAG_PREFIX + index)) {
            Text(
                alternative.alternative,
                style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                color = OrreryTokens.Ink.one,
            )
            Text(alternative.whyNot, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
            Text(alternative.reconsider, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
        }
    }
}

/**
 * The release steps (O.contractBody's leaves): each step S<n> a short block with its number, the step in bold, its target
 * and its undo, the undo-none chip with the warn mark on a step that cannot be undone. While the server leaves a step
 * unshown the head is in attention and says "read this before Accept"; once every step was shown it says "you read this".
 * [ContractView.watch] is reported through [PageParts.onShown] once the section's bounds are inside the page's view, and
 * not while the section is composed below or above it.
 */
@Composable
private fun Steps(view: ContractView, body: DrawnBody, parts: PageParts) {
    val steps = body.contract.releaseSteps
    val irreversible = steps.count { it.undo == "none" }
    val unread = view.attending && view.marks.unread
    val count = if (steps.isEmpty()) {
        ""
    } else {
        "${if (steps.size == 1) "1 step" else "${steps.size} steps"}${if (irreversible > 0) " · $irreversible cannot be undone" else ""}"
    }
    val read = view.attending && !view.frozen && irreversible > 0 && view.marks.read
    val watch by rememberUpdatedState(view.watch)
    val report by rememberUpdatedState(parts.onShown)
    Section(
        view,
        RELEASE,
        modifier = Modifier.onGloballyPositioned { coordinates ->
            val seen = watch ?: return@onGloballyPositioned
            val bounds = coordinates.boundsInRoot()
            if (bounds.width > 0f && bounds.height > 0f) report(seen.first, seen.second)
        },
        count = count,
        attention = unread,
        rest = when {
            unread -> {
                { Text("read this before Accept", style = OrreryTokens.Type.small, color = OrreryTokens.Role.attention, modifier = Modifier.testTag(STEPS_READ_TAG)) }
            }
            read -> {
                { Text("you read this", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three, modifier = Modifier.testTag(STEPS_READ_TAG)) }
            }
            else -> null
        },
    ) {
        steps.forEachIndexed { index, step ->
            val position = index + 1
            val id = "S$position"
            RailRow(railOf(view, id), Modifier.testTag(CONTRACT_ROW_TAG_PREFIX + id)) {
                Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
                    Text("$position", style = OrreryTokens.Type.code, color = OrreryTokens.Ink.three)
                    Text(
                        step.step,
                        style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                        color = OrreryTokens.Ink.one,
                    )
                }
                Text(step.target, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
                if (step.undo == "none") {
                    Chip("none: cannot be undone", ChipTone.Bad, Modifier.testTag(STEP_UNDO_NONE_TAG_PREFIX + position), glyph = Glyph.WARN)
                } else {
                    Text(step.undo, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
                }
                RowRefusal(view, id)
            }
        }
        if (body.contract.releaseThen.isNotEmpty()) {
            InlineNote("Then: ${body.contract.releaseThen}", NoteTone.Quiet)
        }
    }
}

/**
 * Decisions I need from you (O.contractBody's decisions, web/src/contract.tsx): while the newest version is decided, its
 * own open decisions as question blocks and the design's open questions that concern it as their threads; "None." in the
 * ok tone when none is open, or "None. Settled:"; then the settled ones, the contract's as one line each and the design's
 * as their threads.
 */
@Composable
private fun Decisions(view: ContractView, body: DrawnBody, parts: PageParts) {
    val openDecisions = body.decisions.filter { it.answer.isEmpty() }
    val settledDecisions = body.decisions.filter { it.answer.isNotEmpty() }
    val openQuestions = view.questions.filter { it.answer.isEmpty() }
    val settledQuestions = view.questions.filter { it.answer.isNotEmpty() }
    val open = view.open
    Section(view, DECISIONS, count = if (open > 0) "$open" else "", attention = open > 0) {
        if (view.attending) {
            openDecisions.forEach { DecisionThread(it, attention = true, answering = parts.answering) }
            openQuestions.forEach { parts.thread.invoke(it) }
        }
        val settled = settledDecisions.size + settledQuestions.size
        if (open == 0) {
            InlineNote(
                if (settled > 0) "None. Settled:" else "None.",
                NoteTone.Ok,
                Modifier.testTag(CONTRACT_DECISIONS_NONE_TAG),
                icon = true,
            )
        } else if (settled > 0) {
            InlineNote("Settled:", NoteTone.Quiet)
        }
        settledDecisions.forEach { DecisionThread(it, attention = false) }
        settledQuestions.forEach { parts.thread.invoke(it) }
    }
}

/**
 * One of the contract's own decisions as a question's block (DecisionThread in web/src/contract.tsx). Open: "ASKS YOU ·
 * [D1] · the Director", its question, its reason, the row it concerns, and its options with the recommended one marked.
 * With [answering] it is answered on the page: each option is a press that answers with it, a one-line box "Answer D1"
 * with an icon-only Send gives an answer of the owner's own, primary only with a draft, and "Accept: ‹recommendation›"
 * takes the recommendation, primary while the box is empty; "sending…" while a call is out, and a refused answer under
 * it. Settled: one line, its id, the question and the answer.
 */
@Composable
private fun DecisionThread(decision: ContractDecisionRow, attention: Boolean, answering: DecisionAnswering? = null) {
    val tag = Modifier.testTag(CONTRACT_DECISION_TAG_PREFIX + decision.id)
    if (decision.answer.isNotEmpty()) {
        FlowRow(
            modifier = tag,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Settled".inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Role.ok)
            IdChip(decision.id)
            Text(decision.question, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
            Text(
                decision.answer,
                style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                color = OrreryTokens.Ink.one,
            )
        }
        return
    }
    RailRow(if (attention) Rail.ATTENTION else Rail.NONE, tag) {
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Asks you".inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Role.attention)
            IdChip(decision.id)
            Text("the Director", style = OrreryTokens.Type.small, color = OrreryTokens.Role.engine)
        }
        Text(decision.question, style = OrreryTokens.Type.body, color = OrreryTokens.Ink.one)
        if (decision.reason.isNotEmpty()) {
            Text(decision.reason, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
        }
        if (decision.row.isNotEmpty()) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
                Text("concerns", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
                IdChip(decision.row)
            }
        }
        val sending = answering?.sending == true
        decision.options.forEachIndexed { index, option ->
            val press = if (answering == null) {
                Modifier
            } else {
                Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(OrreryTokens.Radius.two))
                    .background(OrreryTokens.Surface.raised)
                    .border(OrreryTokens.Size.hairline, OrreryTokens.Line.firm, RoundedCornerShape(OrreryTokens.Radius.two))
                    .clickable(enabled = !sending, role = Role.Button) { answering.onWords(decision.id, option) }
                    .heightIn(min = OrreryTokens.Size.controlTouch)
                    .padding(horizontal = OrreryTokens.Space.twelve, vertical = OrreryTokens.Space.eight)
            }
            Row(
                modifier = Modifier
                    .testTag(CONTRACT_OPTION_TAG_PREFIX + "${decision.id}:$index")
                    .then(press)
                    .semantics(mergeDescendants = true) {},
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                Text(option, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.one)
                if (option == decision.recommendation) Chip("recommended", ChipTone.Neutral)
            }
        }
        if (decision.recommendation.isNotEmpty() && decision.recommendation !in decision.options) {
            InlineNote("Recommended: ${decision.recommendation}", NoteTone.Quiet)
        }
        if (answering != null) DecisionFoot(decision, answering)
    }
}

/**
 * The foot of an open decision answered on the page: a one-line box "Answer D‹n›" with the icon-only Send at its end,
 * primary only with a draft, then "Accept: ‹recommendation›" across the whole width, primary while the box is empty;
 * "sending…" while a call is out, and the reason the last answer to this decision did not land.
 */
@Composable
private fun DecisionFoot(decision: ContractDecisionRow, answering: DecisionAnswering) {
    var typed by remember(decision.id) { mutableStateOf("") }
    val words = typed.trim()
    val sending = answering.sending
    val send = { if (words.isNotEmpty() && !sending) answering.onWords(decision.id, words) }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        OutlinedTextField(
            value = typed,
            onValueChange = { typed = it },
            enabled = !sending,
            singleLine = true,
            placeholder = { Text("Answer ${decision.id}") },
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
            keyboardActions = KeyboardActions(onSend = { send() }),
            modifier = Modifier.weight(1f).testTag(DECISION_BOX_TAG_PREFIX + decision.id),
        )
        Btn(
            label = "Send",
            onClick = send,
            variant = if (words.isEmpty()) BtnVariant.PLAIN else BtnVariant.PRIMARY,
            glyph = Glyph.SEND,
            iconOnly = true,
            enabled = words.isNotEmpty() && !sending,
            modifier = Modifier.testTag(DECISION_SEND_TAG_PREFIX + decision.id).semantics { set(QuestionPrimaryKey, words.isNotEmpty()) },
        )
    }
    if (decision.recommendation.isNotEmpty()) {
        Btn(
            label = "Accept: ${decision.recommendation}",
            onClick = { answering.onAccept(decision.id) },
            variant = if (words.isEmpty()) BtnVariant.PRIMARY else BtnVariant.PLAIN,
            glyph = Glyph.CHECK,
            enabled = !sending,
            modifier = Modifier
                .fillMaxWidth()
                .testTag(DECISION_ACCEPT_TAG_PREFIX + decision.id)
                .semantics { set(QuestionPrimaryKey, words.isEmpty()) },
        )
    }
    if (sending) Text("sending…", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
    answering.refusal?.takeIf { it.first == decision.id }?.let { (_, why) ->
        InlineNote(why, NoteTone.Error, Modifier.testTag(DECISION_REFUSAL_TAG_PREFIX + decision.id), icon = true)
    }
}

/** The checks (O.contractBody's checks-list): each keyed line under its key, the Quality bar's fixed line among them. */
@Composable
private fun Checks(checks: String) {
    checksLinesOf(checks).forEach { (key, value) ->
        Column(
            modifier = Modifier.testTag(CONTRACT_CHECK_TAG_PREFIX + key),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
        ) {
            Text(key.inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.three)
            Text(value, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.one)
        }
    }
}

/**
 * A row's control (O.contractBody's rowCtl): the chat icon alone, named Talk about this row, which puts the row on the
 * next message as what it is about, named across the design ("office-alerts R4"). It is lit while the dock's About names
 * its row, and drawn only while the newest version is decided in a live conversation.
 */
@Composable
private fun Talk(view: ContractView, row: String, text: String, ways: RecordWays) {
    val onAbout = ways.onAbout ?: return
    if (!view.talking) return
    val about = RowAbout(rowName(view.id, row), text)
    val lit = ways.aboutId == about.id
    Box(
        modifier = Modifier
            .size(OrreryTokens.Size.controlTouch)
            .clickable(role = Role.Button) { onAbout(about) }
            .semantics {
                contentDescription = "Talk about this row"
                selected = lit
            }
            .testTag(CONTRACT_TALK_TAG_PREFIX + row),
        contentAlignment = Alignment.Center,
    ) {
        GlyphIcon(Glyph.CHAT, if (lit) OrreryTokens.Role.focus else OrreryTokens.Ink.three)
    }
}

