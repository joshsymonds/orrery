package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import io.github.joshsymonds.orrery.api.DesignDecisionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

// Delegated work (round 8, correction C2): the owner hands a design's decisions to the Director in a message, and every
// decision made under it is the Director's, with its reason, wherever it appears. The banner heads the design, and a
// contract decided under it, with his words and what was done; Decided for you lists every decision by kind, each with
// what it chose and why, and the way to the row it touched.

/** The tag of the delegation's banner, which heads the design or a contract decided under it (O.delegated in design.js). */
internal const val DESIGN_DELEGATED_TAG = "design-delegated"

/** The tag prefix of one delegation's ByMark in the banner, followed by the delegation's seq. */
internal const val DESIGN_DELEGATION_TAG_PREFIX = "design-delegation:"

/** The tag of the banner's line that says what the Director did under the delegation. */
internal const val DESIGN_DELEGATED_DID_TAG = "design-delegated-did"

/** The tag of the banner's link to what the Director decided, with its reasons. */
internal const val DESIGN_DELEGATED_GO_TAG = "design-delegated-go"

/** The tag prefix of one kind's table under Decided for you, followed by the kind's first record kind (answer, keep…). */
internal const val DESIGN_DECIDED_KIND_TAG_PREFIX = "design-decided-kind:"

/** The tag prefix of a decision's row under Decided for you, followed by the delegation's seq, a colon and its index. */
internal const val DESIGN_DECISION_TAG_PREFIX = "design-decision:"

// contractDecisionsOf are the decisions made under the delegations that touch one contract: the questions it carries that
// the Director settled, and its acceptance.
private fun contractDecisionsOf(record: DesignRecordRow, contract: String): List<DesignDecisionRow> {
    val carried = record.stage?.questions.orEmpty().filter { it.contract == contract }.map { it.key }.toSet()
    return record.delegations.flatMap { it.decisions }
        .filter { (it.kind == "accept" && it.ref == contract) || (it.kind == "answer" && it.ref in carried) }
}

// contractDidOf says what the Director did to a contract under the delegation: the questions it settled for it, by id,
// and its acceptance, with when.
private fun contractDidOf(decisions: List<DesignDecisionRow>): String {
    val settled = decisions.filter { it.kind == "answer" }.map { it.ref }
    val accepted = decisions.firstOrNull { it.kind == "accept" }
    val parts = listOf(
        if (settled.isEmpty()) "" else "settled ${listWords(settled)}",
        accepted?.let { "accepted this contract${if (it.time == 0L) "" else " at ${recordClock(it.time)}"}" }.orEmpty(),
    ).filter { it.isNotEmpty() }
    return "Under it the Director ${listWords(parts)}."
}

/**
 * The delegation's banner (O.delegated in design.js; delegated-told), the first thing of a design's page or of a contract
 * decided under it: on the engine's rail and fill, "Decided for you by the Director", each of the owner's delegations with
 * when and his words quoted, what the Director did under them, and "What it decided, with its reasons ›", which [onDecided]
 * carries out. It draws nothing for a design with no delegation, and on a [contract] nothing when no decision touched it.
 */
@Composable
internal fun DelegatedBanner(record: DesignRecordRow, modifier: Modifier = Modifier, contract: String? = null, onDecided: (() -> Unit)? = null) {
    if (record.delegations.isEmpty()) return
    val touched = contract?.let { contractDecisionsOf(record, it) }
    if (touched != null && touched.isEmpty()) return
    val decided = record.delegations.any { it.decisions.isNotEmpty() }
    RailRow(
        rail = Rail.ENGINE,
        modifier = modifier.testTag(DESIGN_DELEGATED_TAG).background(OrreryTokens.Role.engineFill),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
            GlyphIcon(Glyph.AGENT, OrreryTokens.Role.engine)
            Text("Decided for you by the Director".inLabelCase(), color = OrreryTokens.Role.engine, style = OrreryTokens.Type.label)
        }
        record.delegations.forEach { delegation ->
            ByMark(
                who = WHO_YOU,
                verb = "Delegated",
                at = recordClock(delegation.time),
                words = delegation.message,
                modifier = Modifier.testTag(DESIGN_DELEGATION_TAG_PREFIX + delegation.seq),
            )
        }
        Text(
            if (touched == null) delegatedDidOf(record) else contractDidOf(touched),
            modifier = Modifier.testTag(DESIGN_DELEGATED_DID_TAG),
            color = OrreryTokens.Ink.one,
            style = OrreryTokens.Type.small,
        )
        if (decided && onDecided != null) {
            Text(
                "What it decided, with its reasons ›",
                modifier = Modifier
                    .testTag(DESIGN_DELEGATED_GO_TAG)
                    .clickable(role = Role.Button, onClick = onDecided)
                    .heightIn(min = OrreryTokens.Size.controlTouch)
                    .padding(top = OrreryTokens.Space.twelve),
                color = OrreryTokens.Role.ref,
                style = OrreryTokens.Type.small,
            )
        }
    }
}

/** Where a decision's row goes when pressed: an anchor of the page, a contract by its id, or nowhere the record names. */
internal sealed interface DecidedGo {
    data class Anchor(val anchor: String) : DecidedGo
    data class Contract(val id: String) : DecidedGo
}

/** One decision as its kind's table draws it: the id it touched, what that is and the contract it is of, what it chose, why. */
internal data class DecidedRow(val id: String, val what: String, val of: String, val choice: String, val why: String, val go: DecidedGo?)

// dispositionChoice is a disposition as the column of what it chose says it: "Adopted".
private fun dispositionChoice(disposition: String): String = capital(disposition)

/**
 * One decision read against the record (decidedRowOf in web/src/designdelegated.tsx): a question it settled, by its text
 * and contract; a finding it decided, by its impact; an added row it kept or struck; a contract it accepted or set aside;
 * the approach it chose; closure it skipped.
 */
internal fun decidedRowOf(decision: DesignDecisionRow, record: DesignRecordRow): DecidedRow {
    val why = decision.reason
    return when (decision.kind) {
        "answer" -> {
            val question = record.stage?.questions?.firstOrNull { it.key == decision.ref }
            DecidedRow(
                id = decision.ref,
                what = question?.let { firstLine(it.text) } ?: decision.ref,
                of = question?.contract?.takeIf { it.isNotEmpty() }?.let(::slugOf).orEmpty(),
                choice = decision.text,
                why = why,
                go = DecidedGo.Anchor(decision.ref),
            )
        }
        "disposition" -> {
            val item = record.stage?.ledger?.firstOrNull { it.id == decision.ref }
            DecidedRow(decision.ref, item?.impact ?: decision.ref, "", dispositionChoice(decision.text), why, DecidedGo.Anchor(decision.ref))
        }
        "keep", "strike" -> DecidedRow(decision.ref, "an added row", "", if (decision.kind == "keep") "Kept" else "Struck", why, null)
        "accept" -> DecidedRow(
            "",
            slugOf(decision.ref),
            "",
            if (decision.time == 0L) "Accepted" else "Accepted ${recordClock(decision.time)}",
            why,
            DecidedGo.Contract(decision.ref),
        )
        "set_aside" -> DecidedRow(
            "",
            slugOf(decision.ref),
            "",
            if (decision.time == 0L) "Set aside" else "Set aside ${recordClock(decision.time)}",
            why,
            DecidedGo.Contract(decision.ref),
        )
        "choice" -> {
            val approach = record.approaches.firstOrNull { it.seq.toString() == decision.ref }
            DecidedRow("", approach?.name ?: decision.ref, "", "Chosen", why, DecidedGo.Anchor(ANCHOR_APPROACH))
        }
        "closure_skip" -> DecidedRow("", "the steelman’s closure", "", "Skipped", why.ifEmpty { decision.text }, DecidedGo.Anchor(ANCHOR_STEELMAN))
        else -> DecidedRow(decision.ref, decision.text, "", decision.kind, why, null)
    }
}

/**
 * Decided for you (O.decided in design.js; delegated-read-after): every decision the Director made for the owner under
 * his delegations, under a head in the engine's hue with the agent icon that counts them, then one table per kind (D22:
 * every kind handed to the Director), each under a sub-head with the agent icon and its count, each row its id chip, what
 * it touched, what it chose in bold in the engine's colour and why, and a chevron; a press goes to the row it touched,
 * or [onOpenContract] opens the contract. On the phone the tables have no heads. Nothing is drawn when no decision was
 * made for him.
 */
@Composable
internal fun DecidedForYou(
    record: DesignRecordRow,
    anchors: PageAnchors,
    onOpenContract: (String) -> Unit,
    onGo: (String) -> Unit,
) {
    val decisions = record.delegations.flatMap { delegation -> delegation.decisions.mapIndexed { index, decision -> Triple(delegation.seq, index, decision) } }
    if (decisions.isEmpty()) return
    DesignSection(
        name = ANCHOR_DECIDED,
        glyph = Glyph.AGENT,
        hue = SectionHue.ENGINE,
        title = "Decided for you",
        anchors = anchors,
        note = AnnotatedString(decisions.size.toString()),
    ) {
        DECIDED_KINDS.forEach { kind ->
            val rows = decisions.filter { it.third.kind in kind.kinds }
            if (rows.isEmpty()) return@forEach
            Column(
                modifier = Modifier.testTag(DESIGN_DECIDED_KIND_TAG_PREFIX + kind.kinds.first()),
                verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            ) {
                PageSectionHead(kind.name, Glyph.AGENT, SectionHue.ENGINE, note = AnnotatedString(rows.size.toString()))
                rows.forEach { (seq, index, decision) ->
                    DecidedRowLine("$DESIGN_DECISION_TAG_PREFIX$seq:$index", decidedRowOf(decision, record)) { go ->
                        when (go) {
                            is DecidedGo.Anchor -> onGo(go.anchor)
                            is DecidedGo.Contract -> onOpenContract(go.id)
                        }
                    }
                }
            }
        }
    }
}

// DecidedRowLine is one decision's row as the phone's table draws it, a short block: its id chip and what it touched,
// with the contract it is of, then what it chose in bold in the engine's colour and why, and a chevron when it goes
// somewhere. Its maker is the Director's.
@Composable
private fun DecidedRowLine(tag: String, row: DecidedRow, onGo: (DecidedGo) -> Unit) {
    val go = row.go
    RailRow(
        rail = Rail.NONE,
        modifier = Modifier.testTag(tag).semantics(mergeDescendants = true) { maker = WHO_DIRECTOR },
        onClick = go?.let { { onGo(it) } },
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            if (row.id.isNotEmpty()) IdChip(row.id)
            Text(
                buildAnnotatedString {
                    withStyle(BOLD_SPAN_STYLE) { append(row.what) }
                    if (row.of.isNotEmpty()) withStyle(SpanStyle(color = OrreryTokens.Ink.three)) { append(" · ${row.of}") }
                },
                modifier = Modifier.weight(1f),
                color = OrreryTokens.Ink.one,
                style = OrreryTokens.Type.small,
            )
            if (go != null) GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three)
        }
        Text(
            buildAnnotatedString {
                withStyle(SpanStyle(color = OrreryTokens.Role.engine, fontWeight = OrreryTokens.Font.Weight.bold)) { append(row.choice) }
                if (row.why.isNotEmpty()) append(" ${row.why}")
            },
            modifier = Modifier.fillMaxWidth(),
            color = OrreryTokens.Ink.two,
            style = OrreryTokens.Type.small,
        )
    }
}
