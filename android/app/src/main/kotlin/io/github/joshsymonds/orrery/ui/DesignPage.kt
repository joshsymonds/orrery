package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.PlainTooltip
import androidx.compose.material3.Text
import androidx.compose.material3.TooltipBox
import androidx.compose.material3.TooltipDefaults
import androidx.compose.material3.rememberTooltipState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignApproachRow
import io.github.joshsymonds.orrery.api.DesignChoiceRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDraftRow
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepBecameRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryRecord
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException

/** The tag of a design page's root node (O.designPage and O.designBody in design.js). */
internal const val DESIGN_PAGE_TAG = "design-page"

/** The tag prefix of a stage of the design's stage strip, followed by the stage's name (O.dtrack in design.js). */
internal const val DESIGN_STAGE_TAG_PREFIX = "design-stage:"

/** The tag of the phone's line under the strip, which names the current stage and its words. */
internal const val DESIGN_STAGE_LINE_TAG = "design-stage-line"

/**
 * The tag prefix of a section of the design page, followed by the section's name: now, decided, contracts, steelman,
 * approach, questions, research or log (the sections of O.designBody in design.js).
 */
internal const val DESIGN_SECTION_TAG_PREFIX = "design-section:"

/** The tag of a section's head, followed by the section's name. */
internal const val DESIGN_HEAD_TAG_PREFIX = "design-head:"

/** The tag of the one note drawn in place of the stage parts when the design's stage is not served. */
internal const val DESIGN_STAGE_NOTE_TAG = "design-stage-note"

/** The tag of the Now section's sentence, composed from the record. */
internal const val DESIGN_NOW_TAG = "design-now"

/** The tag prefix of a need line under Now, followed by its place in the list, counted from 0 (O.needs in design.js). */
internal const val DESIGN_NEED_TAG_PREFIX = "design-need:"

/** The tag of the lede's idea: what the owner asked for, as the Director wrote it (O.designBody's idea in design.js). */
internal const val DESIGN_IDEA_TAG = "design-idea"

/** The tag of the lede's door to the conversation that works the design. */
internal const val DESIGN_DOOR_TAG = "design-door"

/** The tag prefix of a contract's row, followed by the contract's id. Tapping the row opens the contract. */
internal const val DESIGN_CONTRACT_TAG_PREFIX = "design-contract:"

/** The tag prefix of a draft's row, being drafted, followed by the draft's id. Tapping the row opens the contract. */
internal const val DESIGN_DRAFT_TAG_PREFIX = "design-draft:"

/** The tag prefix of the well under an accepted contract's row that holds its epic's row, followed by the contract's id. */
internal const val DESIGN_EPIC_WELL_TAG_PREFIX = "design-epic-well:"

/** The tag of the note under the contracts that says the Director set their division and order. */
internal const val DESIGN_ORDER_NOTE_TAG = "design-order-note"

/** The tag prefix of an approach's card, followed by the approach's seq (O.approaches in design.js). */
internal const val DESIGN_APPROACH_TAG_PREFIX = "design-approach:"

/** The tag of the line under the approaches: put to you, or who chose one and why. */
internal const val DESIGN_CHOSEN_TAG = "design-chosen"

/** The tag prefix of a research or reproduce step's row, followed by the step's id (O.researchList in design.js). */
internal const val DESIGN_RESEARCH_TAG_PREFIX = "design-research:"

/** The tag prefix of an open research row's report, followed by the step's id (O.report in design.js). */
internal const val DESIGN_REPORT_TAG_PREFIX = "design-report:"

/**
 * The tag prefix of a contract row a research or reproduce step became, under its report, followed by the contract's id, a
 * colon and the row's id (the Became field of O.report in design.js).
 */
internal const val DESIGN_BECAME_TAG_PREFIX = "design-became:"

/** The tag prefix of a running research or reproduce step's second line, what it is doing, followed by the step's id. */
internal const val DESIGN_DOING_TAG_PREFIX = "design-doing:"

/** The tag prefix of a log line, followed by the line's seq (O.dlog in design.js). */
internal const val DESIGN_LOG_TAG_PREFIX = "design-log:"

/** The tag of the log's fold, "N earlier", once the design is done. */
internal const val DESIGN_LOG_FOLD_TAG = "design-log-fold"

/** The tag of the Now section's row, and of the foot's bar, that continue a design whose conversation has ended. */
internal const val DESIGN_CONTINUE_TAG = "design-continue"
internal const val DESIGN_CONTINUE_BAR_TAG = "design-continue-bar"

/** The tag of the read note, loading or unavailable, drawn in the page's place, and of its Try again. */
internal const val DESIGN_READ_NOTE_TAG = "design-read-note"
internal const val DESIGN_RETRY_TAG = "design-retry"

/** Semantics key: the tone of the strip's current stage, attention while the design waits on the owner and live otherwise. */
internal val StageToneKey = SemanticsPropertyKey<WordTone>("StageTone")

/** Semantics key: a contract row's stand, as [StandKey]. */
internal val StandKeyKey = SemanticsPropertyKey<StandKey>("Stand")


/**
 * The conversation that works a design, as the lede's door names it: its [label], when it ended ([endedAt], null while it
 * runs and 0 when the time is not known), and [onOpen], which goes to it.
 */
internal class DesignDoor(val label: String, val endedAt: Long?, val onOpen: () -> Unit)

/** The way on of a design whose conversation has ended: what its call is doing, and [run], which continues the design. */
internal class DesignContinuation(val send: ThreadSend, val run: () -> Unit)

/**
 * What the contracts' rows draw beside the design itself: the [listed] contracts, which give a row its version and level
 * of care, each contract's Contracts.Get ([gets]), which say what it leaves the owner, and an accepted
 * contract's epic as the inbox hangs it ([epicOf], by the epic's id), whose row [onOpenEpic] opens by its key.
 */
internal class DesignCardFacts(
    val listed: List<ContractRow> = emptyList(),
    val gets: Map<String, ContractRecordRow> = emptyMap(),
    val epicOf: (String) -> EpicNode? = { null },
    val onOpenEpic: (String) -> Unit = {},
)

/**
 * A design's page, the record round 8 draws for a design (O.designPage and O.designBody in design.js), in its order: the
 * delegation's banner, what the owner asked for, and the door to the conversation that works it; the stage strip with the phone's line under it;
 * Now, with its sentence and what waits on the owner; what the Director decided for him; the contracts in start order,
 * then the drafts being drafted; the steelman; the approach; the questions; the research; the log. A part the record does not hold is not drawn. [record]
 * is the design and what it holds, read at [now] in unix seconds. [thread] draws a question's thread, [onOpenContract]
 * opens a contract by its id, [onOpenRow] opens a contract at one of its rows, by the contract's id and the row's, which a
 * research report's Became links do (they are drawn as plain rows when it is absent), [card] is what the contracts' rows
 * draw beside it, [door] the conversation that works it,
 * [continuation] the way on once that conversation has ended (null while it runs or when the design is not open), and
 * [onAbout] makes an open finding the composer's About, absent when the conversation cannot take one, and [decide] decides
 * a finding on the page, absent when the page offers no decision. [reveal] is an
 * anchor of the page to bring into view once drawn, a question's key or a section, and [onRevealed] hears it done. The
 * root node carries [DESIGN_PAGE_TAG].
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun DesignPage(
    record: DesignRecordRow,
    now: Long,
    thread: @Composable (DesignQuestionRow) -> Unit,
    onOpenContract: (String) -> Unit,
    modifier: Modifier = Modifier,
    onOpenRow: ((String, String) -> Unit)? = null,
    card: DesignCardFacts = DesignCardFacts(),
    door: DesignDoor? = null,
    continuation: DesignContinuation? = null,
    onAbout: ((RowAbout) -> Unit)? = null,
    decide: FindingDecide? = null,
    reveal: String? = null,
    client: OrreryClient? = null,
    onRevealed: () -> Unit = {},
) {
    val stage = record.stage
    val shownStage = stage ?: DesignStageRow()
    val facts = DesignFacts(record, shownStage, card.gets, now)
    val contracts = record.design.contracts
    var delivery by remember(client, record.design) { mutableStateOf<DeliveryRecord?>(null) }
    var deliveryError by remember(client, record.design) { mutableStateOf("") }
    LaunchedEffect(client, record.design) {
        // A historical design with several contracts has no single root. Its rows open their own records.
        val agreement = contracts.singleOrNull() ?: return@LaunchedEffect
        if (client == null) return@LaunchedEffect
        val request = DeliveryGetRequest.newBuilder().setDesign(record.design.id).build()
        try {
            delivery = withContext(Dispatchers.IO) { client.delivery(request) }?.takeIf { it.contract == agreement.id && it.hasPlan() }
        } catch (failure: IOException) {
            deliveryError = failure.message ?: "Plan unavailable"
        }
    }
    val plan = delivery
    val reached = reachedOf(shownStage, record.approaches, contracts)
    val anchors = remember { PageAnchors() }
    val scope = rememberCoroutineScope()
    val goTo: (String) -> Unit = { anchor -> scope.launch { anchors.requester(anchor).bringIntoView() } }
    val wayOn = continuation != null && door?.endedAt != null
    LaunchedEffect(reveal) {
        if (reveal != null) {
            anchors.requester(reveal).bringIntoView()
            onRevealed()
        }
    }
    Column(modifier = modifier.fillMaxSize().testTag(DESIGN_PAGE_TAG)) {
        Column(
            modifier = Modifier.weight(1f, fill = false).fillMaxWidth().verticalScroll(rememberScrollState()),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.sixteen),
        ) {
            designDelegatedOf(record)?.let { delegated ->
                val decided = record.delegations.any { it.decisions.isNotEmpty() }
                DelegatedBanner(delegated, onDecided = if (decided) ({ goTo(ANCHOR_DECIDED) }) else null)
            }
            if (record.design.idea.isNotEmpty()) IdeaBlock(record.design)
            if (door != null) DesignDoorLine(door, now)
            if (stage == null) {
                Text(STAGE_NOT_SERVED, modifier = Modifier.testTag(DESIGN_STAGE_NOTE_TAG), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small)
            } else {
                DesignStageStrip(reached, if (waitsOnOwner(facts)) WordTone.ATTENTION else WordTone.LIVE, stageWordsOf(facts, reached))
                DesignSection("now", Glyph.CLOCK, SectionHue.LIVE, "Now", anchors) {
                    Text(
                        plan?.summary() ?: deliveryStatus(record.design.state)?.sentence ?: nowSentenceOf(facts, reached, door?.endedAt),
                        modifier = Modifier.testTag(DESIGN_NOW_TAG),
                        color = OrreryTokens.Ink.one,
                        style = OrreryTokens.Type.body,
                    )
                    needsOf(facts).forEachIndexed { index, need ->
                        NeedLine(index, need) {
                            when (val go = need.go) {
                                is NeedGo.Anchor -> goTo(go.anchor)
                                is NeedGo.Contract -> onOpenContract(go.id)
                            }
                        }
                    }
                    if (wayOn && continuation != null) EndedHint(continuation)
                }
            }
            DecidedForYou(record, anchors, onOpenContract = onOpenContract, onGo = goTo)
            if (deliveryError.isNotEmpty()) InlineNote(deliveryError, NoteTone.Error)
            if (plan != null) {
                DesignSection("contracts", Glyph.DOC, SectionHue.FOUR, "Agreement and Plan", anchors) {
                    Text(plan.title, style = OrreryTokens.Type.body)
                    val pending = plan.pendingSeq != 0L
                    if (pending) {
                        val question = plan.decisionsList.lastOrNull { it.action == "ask" }
                        Text(question?.reason.orEmpty(), color = OrreryTokens.Role.attention, style = OrreryTokens.Type.body)
                    }
                    val action = when {
                        pending -> "Review proposal"
                        plan.state == "proposed" -> "Review agreement"
                        else -> "Read progress and evidence"
                    }
                    val count = plan.plan.changesCount
                    Btn(
                        dotted(action, "Plan ${plan.plan.revision}", if (count == 1) "1 Change" else "$count Changes"),
                        { onOpenContract(plan.contract) }, Modifier.testTag("design-delivery"),
                    )
                }
            } else {
                DesignContracts(record.design, card, now, anchors, onOpenContract)
            }
            if (stage != null) DesignSteelman(stage, record.log, now, anchors, record.design.id, onAbout, decide)
            DesignApproaches(record.approaches, record.choice, shownStage.steps, anchors)
            if (stage != null) DesignQuestions(stage.questions, anchors, thread)
            if (stage != null) DesignResearch(stage, now, anchors, onOpenRow)
            DesignLog(record, reached == REACHED_DONE, anchors)
        }
        if (wayOn && continuation != null) {
            Btn(
                label = CONTINUE_WORDS,
                onClick = continuation.run,
                glyph = Glyph.PLUS,
                enabled = continuation.send != ThreadSend.Sending,
                modifier = Modifier.fillMaxWidth().padding(top = OrreryTokens.Space.eight).testTag(DESIGN_CONTINUE_BAR_TAG),
            )
        }
    }
}

// STAGE_NOT_SERVED is the one note a design draws in place of its stage parts when its stage is not served.
private const val STAGE_NOT_SERVED = "the stage record is unavailable"

private const val CONTINUE_WORDS = "Continue in a new conversation"

/** What the page says when the design's record could not be read: nothing is lost, only the read failed. */
private const val UNAVAILABLE_WORDS = "The server could not read this design’s record. Nothing was lost; it is the reading that failed."

/**
 * What a design's sheet draws while its record is read: "Loading ‹short name›…" alone (round 8, design-loading). The node
 * carries [DESIGN_READ_NOTE_TAG].
 */
@Composable
internal fun DesignLoadingNote(design: String, modifier: Modifier = Modifier) {
    InlineNote("Loading ${contractSlug(design)}…", NoteTone.Quiet, modifier.testTag(DESIGN_READ_NOTE_TAG))
}

/**
 * What a design's sheet draws when its record could not be read (round 8, design-unavailable): that nothing was lost and
 * only the reading failed, with the warn sign, and Try again, which [onRetry] carries out by reading it again.
 */
@Composable
internal fun DesignUnavailable(onRetry: () -> Unit, modifier: Modifier = Modifier) {
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        InlineNote(UNAVAILABLE_WORDS, NoteTone.Error, Modifier.testTag(DESIGN_READ_NOTE_TAG), icon = true)
        Btn(label = "Try again", onClick = onRetry, glyph = Glyph.RETRY, modifier = Modifier.testTag(DESIGN_RETRY_TAG))
    }
}

/** The page's anchors: one bring-into-view requester per section or row a need, a banner or a reveal goes to. */
@OptIn(ExperimentalFoundationApi::class)
internal class PageAnchors {
    private val requesters = HashMap<String, BringIntoViewRequester>()

    fun requester(anchor: String): BringIntoViewRequester = requesters.getOrPut(anchor) { BringIntoViewRequester() }
}

/** [this], made the place [anchor] of the page brings into view. */
@OptIn(ExperimentalFoundationApi::class)
internal fun Modifier.anchoredAt(anchors: PageAnchors, anchor: String): Modifier = bringIntoViewRequester(anchors.requester(anchor))

/**
 * A section of the page: its head with its icon, hue, count in words and attention, then what the section draws. The
 * section is the place [name] brings into view, and carries [DESIGN_SECTION_TAG_PREFIX] and its name.
 */
@Composable
internal fun DesignSection(
    name: String,
    glyph: Glyph,
    hue: SectionHue,
    title: String,
    anchors: PageAnchors,
    note: AnnotatedString = AnnotatedString(""),
    attention: Boolean = false,
    rest: (@Composable () -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    Column(
        modifier = Modifier.fillMaxWidth().anchoredAt(anchors, name).testTag(DESIGN_SECTION_TAG_PREFIX + name),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        PageSectionHead(title, glyph, hue, Modifier.testTag(DESIGN_HEAD_TAG_PREFIX + name), note, attention, rest)
        content()
    }
}

// ---------- the lede ----------

// DesignDoorLine is the lede's door: "Worked in · ‹conversation› ›", and "· ended 2d ago" once it ended; a press goes to it.
@Composable
private fun DesignDoorLine(door: DesignDoor, now: Long) {
    val ended = door.endedAt?.let { if (it > 0) " · ended ${agoText(it, now)}" else " · ended" }.orEmpty()
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(DESIGN_DOOR_TAG)
            .clickable(role = Role.Button, onClick = door.onOpen)
            .semantics(mergeDescendants = true) {}
            .heightIn(min = OrreryTokens.Size.controlTouch),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        GlyphIcon(Glyph.CHAT, OrreryTokens.Ink.two)
        Text(
            buildAnnotatedString {
                withStyle(BOLD_SPAN_STYLE) { append("Worked in") }
                append(" ${door.label}$ended")
            },
            modifier = Modifier.weight(1f),
            color = OrreryTokens.Ink.one,
            style = OrreryTokens.Type.small,
        )
        GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three)
    }
}

// ---------- the strip ----------

// DesignStageStrip draws the six stages as six narrow columns in one row (round 8 on touch, `.touch .track.six`): a stage
// before the reached one is done and carries a check; the reached one is current, toned attention while the design waits
// on the owner and live otherwise; each after it says not reached unless it has words of its own. Under every stage its
// words, wrapping. Under the strip, the phone's line names the current stage and its words.
@Composable
private fun DesignStageStrip(reached: String, tone: WordTone, words: Map<String, String>) {
    val current = if (reached == REACHED_DONE) DESIGN_STAGE_NAMES.size else DESIGN_STAGE_NAMES.indexOf(reached)
    Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
            DESIGN_STAGE_NAMES.forEachIndexed { index, name ->
                val state = when {
                    index < current -> StageState.DONE
                    index == current -> StageState.NOW
                    else -> StageState.AHEAD
                }
                DesignStageCell(name, state, tone, words[name] ?: if (state == StageState.AHEAD) "not reached" else "", Modifier.weight(1f))
            }
        }
        val currentWords = words[reached].orEmpty()
        if (reached != REACHED_DONE && currentWords.isNotEmpty()) {
            Text(
                buildAnnotatedString {
                    withStyle(BOLD_SPAN_STYLE) { append(reached) }
                    append(" · $currentWords")
                },
                modifier = Modifier.testTag(DESIGN_STAGE_LINE_TAG),
                color = OrreryTokens.Ink.two,
                style = OrreryTokens.Type.small,
            )
        }
    }
}

@Composable
private fun DesignStageCell(name: String, state: StageState, tone: WordTone, words: String, modifier: Modifier) {
    val ink = when (state) {
        StageState.NOW -> if (tone == WordTone.ATTENTION) OrreryTokens.Role.attention else OrreryTokens.Role.live
        StageState.DONE -> OrreryTokens.Ink.two
        StageState.AHEAD -> OrreryTokens.Ink.four
    }
    Column(
        modifier = modifier
            .testTag(DESIGN_STAGE_TAG_PREFIX + name)
            .semantics(mergeDescendants = true) {
                stateDescription = state.name.lowercase()
                if (state == StageState.NOW) set(StageToneKey, tone)
            },
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (state == StageState.DONE) GlyphIcon(Glyph.CHECK, ink)
            Text(name, color = ink, style = OrreryTokens.Type.label, maxLines = 1)
        }
        if (words.isNotEmpty()) Text(words, color = ink, style = OrreryTokens.Type.small)
    }
}

// ---------- now ----------

// NeedLine is one thing that waits on the owner (O.needs): its icon, the ids it concerns, the contract it names in bold
// and its words, then its act with a chevron. A press carries it out.
@Composable
private fun NeedLine(index: Int, need: DesignNeed, onGo: () -> Unit) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(DESIGN_NEED_TAG_PREFIX + index)
            .clickable(role = Role.Button, onClick = onGo)
            .semantics(mergeDescendants = true) {}
            .heightIn(min = OrreryTokens.Size.controlTouch),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        GlyphIcon(need.glyph, OrreryTokens.Role.attention)
        FlowRow(
            modifier = Modifier.weight(1f),
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            need.ids.forEach { IdChip(it) }
            Text(
                buildAnnotatedString {
                    if (need.bold.isNotEmpty()) withStyle(BOLD_SPAN_STYLE) { append(need.bold) }
                    append(need.text)
                },
                color = OrreryTokens.Ink.one,
                style = OrreryTokens.Type.small,
            )
        }
        Text(need.act, color = OrreryTokens.Role.ref, style = OrreryTokens.Type.small)
        GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Role.ref)
    }
}

// EndedHint is Now's row when the design's conversation has ended (round 8, design-convo-ended): what can still be done
// in the app, and the way on, which continues the design in a new conversation; then a refusal, when one came back.
@Composable
private fun EndedHint(continuation: DesignContinuation) {
    InlineNote(
        "You can still accept a contract or set it aside. Nothing can be answered or revised until a conversation works the design again.",
        NoteTone.Quiet,
    )
    Btn(
        label = CONTINUE_WORDS,
        onClick = continuation.run,
        variant = BtnVariant.PRIMARY,
        glyph = Glyph.PLUS,
        enabled = continuation.send != ThreadSend.Sending,
        modifier = Modifier.fillMaxWidth().testTag(DESIGN_CONTINUE_TAG),
    )
    (continuation.send as? ThreadSend.Failed)?.let { InlineNote(it.reason, NoteTone.Error, icon = true) }
}

// ---------- what was asked ----------

/**
 * When a design's idea was written, for its why line: the newest of the owner's messages it came from, or the time it was
 * written when it names no message (ideaTimeOf in web/src/designpage.tsx).
 */
internal fun ideaTimeOf(design: DesignRow): Long = design.ideaMessages.maxOrNull() ?: design.ideaTime

// IdeaBlock draws a design's idea in the lede (round 8, the idea block): on the owner's rail, its label, what was asked,
// with its code drawn as code, and a why line that says the Director wrote it from this conversation, and when.
@Composable
private fun IdeaBlock(design: DesignRow) {
    RailRow(rail = Rail.YOU, modifier = Modifier.testTag(DESIGN_IDEA_TAG).semantics(mergeDescendants = true) {}) {
        Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
            Text("What you asked for".inLabelCase(), color = OrreryTokens.Role.you, style = OrreryTokens.Type.label)
            Text(codeSpans(design.idea), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.body)
            Text(
                "written by the Director from this conversation, ${contractClock(ideaTimeOf(design))}",
                color = OrreryTokens.Ink.three,
                style = OrreryTokens.Type.small,
            )
        }
    }
}

// ---------- the contracts ----------

/**
 * The contracts section's note: the contracts counted by their state, then the drafts as being drafted (round 8's
 * contractsNote), each part left out when there are none of it.
 */
internal fun contractsSectionNoteOf(design: DesignRow, gets: Map<String, ContractRecordRow>): String = dotted(
    if (design.contracts.isEmpty()) "" else contractsNoteOf(design.contracts, gets),
    if (design.drafts.isEmpty()) "" else "${design.drafts.size} being drafted",
)

// DesignContracts draws the design's contracts in start order (round 8, "Contracts and their epics"): each a short block
// on the phone, with no heads, then the design's drafts, each a row being drafted, then the order note. An accepted
// contract's row heads its epic's row in a well. A design with neither contracts nor drafts draws no section.
@Composable
private fun DesignContracts(
    design: DesignRow,
    card: DesignCardFacts,
    now: Long,
    anchors: PageAnchors,
    onOpenContract: (String) -> Unit,
) {
    val contracts = design.contracts
    if (contracts.isEmpty() && design.drafts.isEmpty()) return
    val ordered = contracts.sortedBy { it.position }
    DesignSection(
        name = "contracts",
        glyph = Glyph.DOC,
        hue = SectionHue.FOUR,
        title = if (contracts.any { it.epic.isNotEmpty() }) "Contracts and their Changes" else "Contracts",
        anchors = anchors,
        note = AnnotatedString(contractsSectionNoteOf(design, card.gets)),
    ) {
        ordered.forEach { contract ->
            DesignContractRowBlock(contract, ordered, card, now, onOpenContract)
        }
        design.drafts.forEach { draft -> DraftRowBlock(draft, ordered, onOpenContract) }
        Text(
            "The Director set this division and this order. To change either, say so in the conversation.",
            modifier = Modifier.testTag(DESIGN_ORDER_NOTE_TAG),
            color = OrreryTokens.Ink.three,
            style = OrreryTokens.Type.small,
        )
    }
}

// DesignContractRowBlock is one contract's row (O.contractRows on touch): its mark, its short name and version in bold,
// its title, what blocks it in attention; its level of care; what it starts
// after; then its state as a toned pill on a line of its own, with a chevron. The row opens its contract. A set-aside
// contract's name and title are in the third ink (design.css .tr.asided). An accepted contract's row heads its epic, whose row hangs under it in a well.
@Composable
private fun DesignContractRowBlock(
    contract: DesignContractRow,
    ordered: List<DesignContractRow>,
    card: DesignCardFacts,
    now: Long,
    onOpenContract: (String) -> Unit,
) {
    val epic = if (contract.epic.isEmpty()) null else card.epicOf(contract.epic)
    val stand = standOf(contract, ordered, card.gets, epic?.epic?.releaseTag.orEmpty())
    val listed = card.listed.firstOrNull { it.id == contract.id } ?: card.gets[contract.id]?.contract
    val aside = stand.key == StandKey.ASIDE
    Column {
        RailRow(
            rail = Rail.NONE,
            modifier = Modifier
                .testTag(DESIGN_CONTRACT_TAG_PREFIX + contract.id)
                .semantics(mergeDescendants = true) { set(StandKeyKey, stand.key) },
            onClick = { onOpenContract(contract.id) },
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight), verticalAlignment = Alignment.Top) {
                ContractRowMark(stand, epic, now)
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        buildAnnotatedString {
                            withStyle(BOLD_SPAN_STYLE) { append(contractSlug(contract.id)) }
                            if (listed != null) append(" v${listed.version}")
                        },
                        color = if (aside) OrreryTokens.Ink.three else OrreryTokens.Ink.one,
                        style = OrreryTokens.Type.body,
                    )
                    if (contract.title.isNotEmpty()) {
                        Text(contract.title, color = if (aside) OrreryTokens.Ink.three else OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
                    }
                    if (stand.blocker.isNotEmpty()) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
                            GlyphIcon(Glyph.QUESTION, OrreryTokens.Role.attention)
                            Text(stand.blocker, color = OrreryTokens.Role.attention, style = OrreryTokens.Type.small)
                        }
                    }
                }
            }
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                itemVerticalAlignment = Alignment.CenterVertically,
            ) {
                val care = listed?.care.orEmpty()
                if (care.isEmpty()) {
                    Text("not yet rated", color = OrreryTokens.Ink.four, style = OrreryTokens.Type.small)
                } else {
                    Chip(care, careToneOf(care))
                }
                AfterChips(afterChipsOf(contract, ordered))
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
                Chip(stand.words, chipToneOf(stand.tone))
                GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three)
            }
        }
        if (epic != null) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = OrreryTokens.Space.twentyFour)
                    .background(OrreryTokens.Surface.well, RoundedCornerShape(OrreryTokens.Radius.two))
                    .padding(OrreryTokens.Space.eight)
                    .testTag(DESIGN_EPIC_WELL_TAG_PREFIX + contract.id),
            ) {
                HungRow(epic, now, onOpen = card.onOpenEpic, onLongPress = {}, inDesign = true)
            }
        }
    }
}

// DraftRowBlock is one draft's row (round 8's drafting row): its document mark in the fourth ink, its short id in bold and
// its title, and its foot, when it was first written and that it is not proposed yet; its level of care, or not yet rated,
// with what it starts after as a contract's row draws it, and nothing for a draft ordered after nothing, whose order is
// not said yet; then "being drafted" as a live pill with a chevron. It has no start-order position. It opens its contract
// as a contract's row does.
@Composable
private fun DraftRowBlock(draft: DesignDraftRow, ordered: List<DesignContractRow>, onOpenContract: (String) -> Unit) {
    val chips = afterChipsOf(draft, ordered)
    RailRow(
        rail = Rail.NONE,
        modifier = Modifier.testTag(DESIGN_DRAFT_TAG_PREFIX + draft.id).semantics(mergeDescendants = true) {},
        onClick = { onOpenContract(draft.id) },
    ) {
        Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight), verticalAlignment = Alignment.Top) {
            GlyphIcon(Glyph.DOC, OrreryTokens.Ink.four)
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    contractSlug(draft.id),
                    color = OrreryTokens.Ink.one,
                    style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                )
                if (draft.title.isNotEmpty()) Text(draft.title, color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
                Text(
                    "being drafted since ${contractClock(draft.created)} · not proposed yet",
                    color = OrreryTokens.Ink.three,
                    style = OrreryTokens.Type.small,
                )
            }
        }
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            if (draft.care.isEmpty()) {
                Text("not yet rated", color = OrreryTokens.Ink.four, style = OrreryTokens.Type.small)
            } else {
                Chip(draft.care, careToneOf(draft.care))
            }
            if (chips.isNotEmpty()) AfterChips(chips)
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            Chip("being drafted", ChipTone.Live)
            GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three)
        }
    }
}

// ContractRowMark leads a contract's row: its epic's rim once accepted and held, else its doc mark in its state's colour.
@Composable
private fun ContractRowMark(stand: Stand, epic: EpicNode?, now: Long) {
    val mark = epic?.let { epicRowWords(it, now).mark }
    if (epic != null && mark != null) {
        EpicMark(epic.epic.id, mark, OrreryTokens.Size.gauge)
        return
    }
    GlyphIcon(Glyph.DOC, nodeColorOf(stand.key.node))
}

private fun nodeColorOf(node: NodeTone): Color = when (node) {
    NodeTone.ATTENTION -> OrreryTokens.Role.attention
    NodeTone.LIVE -> OrreryTokens.Role.live
    NodeTone.BAD -> OrreryTokens.Role.bad
    NodeTone.OK -> OrreryTokens.Role.ok
    NodeTone.ENGINE -> OrreryTokens.Role.engine
    NodeTone.ASIDE -> OrreryTokens.Ink.four
    NodeTone.QUIET -> OrreryTokens.Ink.three
}

/** A level of care's chip tone, or a failure's rating's: limited plain, serious live, severe bad (O.careChip). */
internal fun careToneOf(care: String): ChipTone = when (care) {
    "severe" -> ChipTone.Bad
    "serious" -> ChipTone.Live
    else -> ChipTone.Neutral
}

/**
 * What a contract starts after (O.afterChips): "starts first", or "after" and a chip per contract, met (it released) with
 * a check in ok, broken (it will not release) in attention, otherwise with the after glyph. A chip with a reason has it
 * as its tip, which touch shows on a long press (round 8's Tip).
 */
@Composable
internal fun AfterChips(chips: List<AfterChip>) {
    if (chips.isEmpty()) {
        Text("starts first", color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small)
        return
    }
    Text("after", color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small)
    chips.forEach { chip ->
        Tipped(chip.reason) {
            Chip(
                chip.name,
                when {
                    chip.met -> ChipTone.Ok
                    chip.broken -> ChipTone.Attention
                    else -> ChipTone.Neutral
                },
                Modifier.testTag(CONTRACT_AFTER_CHIP_TAG_PREFIX + chip.id),
                glyph = if (chip.met) Glyph.CHECK else Glyph.AFTER,
            )
        }
    }
}

/**
 * Round 8's Tip on touch: [content] with [tip] shown over it on a long press, in small type on the pressed surface
 * (components.css .tip). An empty tip draws [content] alone.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun Tipped(tip: String, content: @Composable () -> Unit) {
    if (tip.isEmpty()) {
        content()
        return
    }
    TooltipBox(
        positionProvider = TooltipDefaults.rememberPlainTooltipPositionProvider(),
        tooltip = {
            PlainTooltip(containerColor = OrreryTokens.Surface.pressed, contentColor = OrreryTokens.Ink.one) {
                Text(tip, style = OrreryTokens.Type.small)
            }
        },
        state = rememberTooltipState(),
        content = content,
    )
}

// ---------- approaches ----------

// DesignApproaches draws the approaches the Director compared as raised cards, then before a choice that they were put to
// the owner in the conversation and when, and that the Director goes on with the recommended one; after it, who chose it,
// when, and his words or the Director's reason once.
@Composable
private fun DesignApproaches(approaches: List<DesignApproachRow>, choice: DesignChoiceRow?, steps: List<DesignStepRow>, anchors: PageAnchors) {
    if (approaches.isEmpty()) return
    DesignSection(
        name = ANCHOR_APPROACH,
        glyph = Glyph.GEAR,
        hue = SectionHue.FIVE,
        title = "Approach",
        anchors = anchors,
        note = AnnotatedString(if (choice == null) "${approaches.size} compared" else ""),
    ) {
        approaches.forEach { approach ->
            ApproachCard(approach, chosen = choice?.approach == approach.seq, lost = choice != null && choice.approach != approach.seq, steps = steps)
        }
        if (choice == null) {
            val asked = contractClock(approaches.maxOf { it.time })
            Text(
                "Put to you in the conversation${if (asked.isEmpty()) "" else " $asked"}. The Director goes on with the recommended one " +
                    "unless you say otherwise.",
                modifier = Modifier.testTag(DESIGN_CHOSEN_TAG),
                color = OrreryTokens.Ink.three,
                style = OrreryTokens.Type.small,
            )
        } else {
            // A choice with no maker recorded is the owner's, made through serve, as the web reads it.
            val who = if (choice.maker == null) WHO_YOU else whoOf(choice.maker)
            ByMark(
                who = who,
                verb = "Chosen",
                at = contractClock(choice.time),
                words = if (who == WHO_DIRECTOR) choice.maker?.reason.orEmpty() else choice.words,
                modifier = Modifier.testTag(DESIGN_CHOSEN_TAG),
            )
        }
    }
}

// ApproachCard draws one approach as a raised card (ApproachCompare): its name in bold, marked recommended and chosen,
// then its facts with their names in the label face, and the research it rests on as chips naming each step's subject.
// The recommended card has the primary hairline; the chosen one the focus hairline; once one is chosen the others lie on
// the well's ground in the second ink.
@Composable
private fun ApproachCard(approach: DesignApproachRow, chosen: Boolean, lost: Boolean, steps: List<DesignStepRow>) {
    val shape = RoundedCornerShape(OrreryTokens.Radius.two)
    val line = when {
        chosen -> OrreryTokens.Role.focus
        approach.recommended && !lost -> OrreryTokens.Role.primary
        else -> OrreryTokens.Line.soft
    }
    val ink = if (lost) OrreryTokens.Ink.two else OrreryTokens.Ink.one
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(DESIGN_APPROACH_TAG_PREFIX + approach.seq)
            .semantics(mergeDescendants = true) {}
            .background(if (lost) OrreryTokens.Surface.well else OrreryTokens.Surface.raised, shape)
            .border(OrreryTokens.Size.hairline, line, shape)
            .padding(OrreryTokens.Space.twelve),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        FlowRow(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight), itemVerticalAlignment = Alignment.CenterVertically) {
            Text(approach.name, color = ink, style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold))
            if (approach.recommended) Chip("recommended", ChipTone.Neutral)
            if (chosen) Chip("chosen", ChipTone.Ok, glyph = Glyph.CHECK)
        }
        FactRow("Shape", approach.shape, ink)
        FactRow("Costs", approach.cost, ink)
        FactRow("Why this one", approach.wins, ink)
        FactRow("Where it loses", approach.loses, ink)
        FactRow("Reconsider when", approach.reconsider, ink)
        if (approach.research.isNotEmpty()) {
            Text("From research".inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four), verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
                approach.research.forEach { id ->
                    Chip(steps.firstOrNull { it.step == id }?.subject ?: id, ChipTone.Neutral, glyph = Glyph.SEARCH)
                }
            }
        }
    }
}

// FactRow is one fact of an approach: its name in the label face, then its value with its code in mono; nothing when empty.
@Composable
private fun FactRow(label: String, value: String, ink: Color) {
    if (value.isEmpty()) return
    Text(label.inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
    Text(codeSpans(value), color = ink, style = OrreryTokens.Type.small)
}

// ---------- questions ----------

// DesignQuestions draws each of the design's questions as its own thread (F2), the open ones first and then the settled
// ones, under a head that counts the settled ones and is in attention while one is open. Each thread is the place its
// key brings into view.
@Composable
private fun DesignQuestions(questions: List<DesignQuestionRow>, anchors: PageAnchors, thread: @Composable (DesignQuestionRow) -> Unit) {
    if (questions.isEmpty()) return
    val open = questions.filter { it.answer.isEmpty() }
    val settled = questions.filter { it.answer.isNotEmpty() }
    DesignSection(
        name = ANCHOR_QUESTIONS,
        glyph = Glyph.QUESTION,
        hue = SectionHue.THREE,
        title = "Questions",
        anchors = anchors,
        note = AnnotatedString("${settled.size} of ${questions.size} settled"),
        attention = open.isNotEmpty(),
    ) {
        (open + settled).forEach { question ->
            Column(modifier = Modifier.anchoredAt(anchors, question.key)) {
                // The thread is invoked through invoke: the app's scan for thread starts reads a call by the bare name as one.
                thread.invoke(question)
            }
        }
    }
}

// ---------- research ----------

// The state glyph each research step's stand draws.
private fun researchGlyphOf(end: ResearchEnd): String = when (end) {
    ResearchEnd.RUNNING -> "working"
    ResearchEnd.RETURNED -> "done"
    ResearchEnd.BLOCKED -> "held"
    ResearchEnd.FAILED -> "failed"
}

// What a blocked scout did, when its return does not say (internal/stage/scout.md).
private const val BLOCKED_WORDS = "a required action was not performed"

// notFoundRest is an answer past its NOT FOUND, with the punctuation after the word dropped.
private fun notFoundRest(answer: String): String = answer.removePrefix(NOT_FOUND).trimStart(' ', '.', ':', '—', '-')

/** A reproduce step's report as testrunner renders it: its first line, "exit N: summary", and the output after it. */
internal data class Reproduction(val exit: String, val output: String)

internal fun reproductionOf(report: String): Reproduction =
    if ('\n' in report) Reproduction(report.substringBefore('\n'), report.substringAfter('\n')) else Reproduction(report, "")

// endClockOf is when a research or reproduce step ended, as the page draws a time; a step the record holds no end for shows
// when it started.
private fun endClockOf(step: DesignStepRow): String = contractClock(if (step.ended > 0L) step.ended else step.created)

// DesignResearch draws the research as the phone's table (O.researchList): one row per research or reproduce step, oldest
// first, each a press with its state glyph, the question in bold (a reproduction's command in code) and its second line,
// its end chips, its running clock or the time it ended, and a chevron. One row opens at a time, lit, to its report, whose
// Became rows open their rows on their contracts through onOpenRow.
@Composable
private fun DesignResearch(stage: DesignStageRow, now: Long, anchors: PageAnchors, onOpenRow: ((String, String) -> Unit)?) {
    val steps = researchStepsOf(stage)
    if (steps.isEmpty()) return
    var open by remember { mutableStateOf<String?>(null) }
    DesignSection("research", Glyph.SEARCH, SectionHue.ONE, "Research", anchors, note = AnnotatedString(researchNoteOf(stage))) {
        steps.forEach { step ->
            val lit = open == step.step
            ResearchRow(step, steps, now, lit, onOpenRow) { open = if (lit) null else step.step }
        }
    }
}

@Composable
private fun ResearchRow(
    step: DesignStepRow,
    steps: List<DesignStepRow>,
    now: Long,
    lit: Boolean,
    onOpenRow: ((String, String) -> Unit)?,
    onPress: () -> Unit,
) {
    val end = stepEndOf(step)
    val report = scoutReportOf(step.report)
    val found = notFoundsOf(if (end == ResearchEnd.RETURNED) report else null)
    Column {
        RailRow(
            rail = Rail.NONE,
            lit = lit,
            onClick = onPress,
            modifier = Modifier
                .testTag(DESIGN_RESEARCH_TAG_PREFIX + step.step)
                .semantics(mergeDescendants = true) { stateDescription = end.name.lowercase() },
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight), verticalAlignment = Alignment.Top) {
                StateGlyph(researchGlyphOf(end))
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        if (step.kind == "reproduce") codeText(step.subject) else AnnotatedString(step.subject),
                        color = OrreryTokens.Ink.one,
                        style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                    )
                    ResearchLine(step, end, report)
                }
            }
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                itemVerticalAlignment = Alignment.CenterVertically,
            ) {
                if (found.answer) {
                    Chip("not found", ChipTone.Attention)
                } else if (found.evidence > 0) {
                    Chip("${found.evidence} not found", ChipTone.Attention)
                }
                if (startedAgain(step, steps)) Chip("started again", ChipTone.Live)
                Text(
                    if (end == ResearchEnd.RUNNING) clockOf(step, now) else endClockOf(step),
                    color = OrreryTokens.Ink.three,
                    style = OrreryTokens.Type.code,
                )
                GlyphIcon(if (lit) Glyph.CHEVRON_DOWN else Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three)
            }
        }
        if (lit) ResearchReport(step, end, report, onOpenRow)
    }
}

// ResearchLine is a research step's second line: what it is doing while it runs (live), its current tool call as the
// step reports it ("Read push/send.go"), else that it is reading or running; that it is blocked and why (attention), that
// it failed or ended with no return and why (bad), NOT FOUND (attention) and what was not found, or its answer in a line.
@Composable
private fun ResearchLine(step: DesignStepRow, end: ResearchEnd, report: ScoutReport?) {
    val style = OrreryTokens.Type.small
    when {
        end == ResearchEnd.RUNNING -> Text(
            step.doing.ifEmpty { if (step.kind == "reproduce") "running" else "reading" },
            modifier = Modifier.testTag(DESIGN_DOING_TAG_PREFIX + step.step),
            color = OrreryTokens.Role.live,
            style = OrreryTokens.Type.code,
        )
        end == ResearchEnd.BLOCKED ->
            Text("Blocked: ${report?.answer?.ifEmpty { null } ?: BLOCKED_WORDS}", color = OrreryTokens.Role.attention, style = style)
        end == ResearchEnd.FAILED ->
            Text("The step failed: ${step.reason.ifEmpty { "no report" }}", color = OrreryTokens.Role.bad, style = style)
        step.kind == "reproduce" -> Text(reproductionOf(step.report).exit, color = OrreryTokens.Ink.two, style = style)
        report == null -> Text(firstLine(step.report), color = OrreryTokens.Ink.two, style = style)
        report.answer.startsWith(NOT_FOUND) -> Text(
            buildAnnotatedString {
                withStyle(SpanStyle(color = OrreryTokens.Role.attention)) { append("NOT FOUND.") }
                append(" ")
                append(codeSpans(notFoundRest(report.answer)))
            },
            color = OrreryTokens.Ink.two,
            style = style,
        )
        else -> Text(codeSpans(report.answer), color = OrreryTokens.Ink.two, style = style)
    }
}

// ReportField is one key and its value in a report's list: the key in the label face above the value.
@Composable
private fun ReportField(label: String, content: @Composable ColumnScope.() -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
        Text(label.inLabelCase(), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.label)
        content()
    }
}

@Composable
private fun ReportText(label: String, text: String, color: Color = OrreryTokens.Ink.one) {
    if (text.isEmpty()) return
    ReportField(label) { Text(codeSpans(text), color = color, style = OrreryTokens.Type.small) }
}

// ResearchReport draws a step's report when its row is opened (O.report; ResearchReport in web/src/designpage.tsx), as
// its fields, never its JSON: the answer, NOT FOUND in attention; each evidence line; what was not inspected; the
// reproduction and the root cause, each a field of its own (D22); that it was blocked (attention) or failed (bad); and the
// contract rows it became. A reproduce step's report is its command, its exit and its output; a report that is not the
// scout's return is its text.
@Composable
private fun ResearchReport(step: DesignStepRow, end: ResearchEnd, report: ScoutReport?, onOpenRow: ((String, String) -> Unit)?) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(DESIGN_REPORT_TAG_PREFIX + step.step)
            .padding(start = OrreryTokens.Space.twelve, top = OrreryTokens.Space.eight, bottom = OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        when {
            step.kind == "reproduce" -> {
                val run = reproductionOf(step.report)
                ReportField("Reproduction") {
                    Text(
                        buildAnnotatedString {
                            append(codeText(step.subject))
                            if (run.exit.isNotEmpty()) append(" ${run.exit}")
                        },
                        color = OrreryTokens.Ink.two,
                        style = OrreryTokens.Type.small,
                    )
                }
                if (run.output.isNotEmpty()) ReportField("Output") { Text(run.output, color = OrreryTokens.Ink.one, style = OrreryTokens.Type.code) }
                if (end == ResearchEnd.RUNNING) ReportText("Output", "Not back yet.")
            }
            report == null -> {
                if (step.report.isNotEmpty()) ReportField("Report") { Text(step.report, color = OrreryTokens.Ink.one, style = OrreryTokens.Type.code) }
                if (end == ResearchEnd.RUNNING) ReportText("Answer", "Not back yet.")
            }
            else -> ScoutFields(report, end)
        }
        if (end == ResearchEnd.FAILED) ReportText("Failed", "The step ended with no report.", OrreryTokens.Role.bad)
        BecameField(step.became, onOpenRow)
    }
}

// BecameField lists the contract rows a step became, under its report (the Became field of O.report; BecameField in
// web/src/designpage.tsx): each row's contract by its short name, the row's id chip and its current text, in the order the
// rows were written, each a link that opens the row on its contract when [onOpenRow] is given. A step that became no row
// draws nothing.
@Composable
private fun BecameField(became: List<DesignStepBecameRow>, onOpenRow: ((String, String) -> Unit)?) {
    if (became.isEmpty()) return
    ReportField("Became") {
        became.forEach { row ->
            FlowRow(
                modifier = Modifier
                    .then(if (onOpenRow != null) Modifier.clickable(role = Role.Button) { onOpenRow(row.contract, row.row) } else Modifier)
                    .semantics(mergeDescendants = true) {}
                    .testTag("$DESIGN_BECAME_TAG_PREFIX${row.contract}:${row.row}"),
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                itemVerticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    contractSlug(row.contract),
                    color = if (onOpenRow != null) OrreryTokens.Role.ref else OrreryTokens.Ink.three,
                    style = OrreryTokens.Type.small,
                )
                IdChip(row.row)
                Text(codeSpans(row.text), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
            }
        }
    }
}

@Composable
private fun ScoutFields(report: ScoutReport, end: ResearchEnd) {
    if (report.answer.startsWith(NOT_FOUND)) {
        ReportField("Answer") {
            Text(
                buildAnnotatedString {
                    withStyle(BOLD_SPAN_STYLE) { append("NOT FOUND.") }
                    append(" ")
                    append(codeSpans(notFoundRest(report.answer)))
                },
                color = OrreryTokens.Role.attention,
                style = OrreryTokens.Type.small,
            )
        }
    } else {
        ReportText("Answer", report.answer)
    }
    if (report.evidence.isNotEmpty()) {
        ReportField("Evidence") { report.evidence.forEach { EvidenceLine(it) } }
    }
    ReportText("Not inspected", report.notInspected)
    if (report.reproduction.isNotEmpty()) {
        ReportField("Reproduction") { Text(codeText(report.reproduction), style = OrreryTokens.Type.small) }
    }
    ReportText("Root cause", report.rootCause)
    if (end == ResearchEnd.BLOCKED) ReportText("Blocked", "A required action was not performed.", OrreryTokens.Role.attention)
}

// A line that cites a file and line, `path:12` or path:12-20, then what it shows.
private val CITED = Regex("""^`?([\w./-]+:\d+(?:-\d+)?)`?\s*(?:[—–:-]\s*)?(.*)$""")

// What a NOT FOUND line says it checked, "(checked: `cmd`)".
private val CHECKED = Regex("""\(?\s*checked:?\s*(.+?)\)?\s*$""", RegexOption.IGNORE_CASE)

/** One evidence line of a scout's report, read as round 8 draws it: a NOT FOUND, a file and line cited, or the line. */
internal sealed interface EvidenceWords {
    data class NotFound(val what: String, val checked: String) : EvidenceWords
    data class Cited(val at: String, val source: String) : EvidenceWords
    data class Plain(val text: String) : EvidenceWords
}

internal fun evidenceWordsOf(line: String): EvidenceWords {
    if (NOT_FOUND in line) {
        val rest = line.substring(line.indexOf(NOT_FOUND) + NOT_FOUND.length).trimStart(' ', '.', ':', '—', '-')
        val checked = CHECKED.find(rest)
        val what = if (checked == null) rest else rest.substring(0, checked.range.first).trim()
        return EvidenceWords.NotFound(what, checked?.groupValues?.get(1)?.removePrefix("`")?.removeSuffix("`").orEmpty())
    }
    val cited = CITED.find(line) ?: return EvidenceWords.Plain(line)
    return EvidenceWords.Cited(cited.groupValues[1], cited.groupValues[2])
}

// EvidenceLine draws one evidence line: a NOT FOUND chip with what was not found and, when it says, what was checked; a
// file and line in code in the link colour, then its source in mono; or the line as it is. Code in backticks is code.
@Composable
private fun EvidenceLine(line: String) {
    when (val words = evidenceWordsOf(line)) {
        is EvidenceWords.NotFound -> Column {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four), itemVerticalAlignment = Alignment.CenterVertically) {
                Chip(NOT_FOUND, ChipTone.Attention)
                Text(codeSpans(words.what), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
            }
            if (words.checked.isNotEmpty()) {
                Text(
                    buildAnnotatedString {
                        append("checked: ")
                        append(codeText(words.checked))
                    },
                    color = OrreryTokens.Ink.three,
                    style = OrreryTokens.Type.small,
                )
            }
        }
        is EvidenceWords.Cited -> Column {
            Text(words.at, color = OrreryTokens.Role.ref, style = OrreryTokens.Type.code)
            if (words.source.isNotEmpty()) Text(codeSpans(words.source), color = OrreryTokens.Ink.two, style = OrreryTokens.Type.code)
        }
        is EvidenceWords.Plain -> Text(codeSpans(words.text), color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
    }
}

// ---------- the log ----------

// sentenceText is a log line's phrases as one text: words, ids in bold, commands in code.
private fun sentenceText(phrases: List<Phrase>): AnnotatedString = buildAnnotatedString {
    phrases.forEach { phrase ->
        when (phrase) {
            is Phrase.Words -> append(phrase.text)
            is Phrase.Bold -> withStyle(BOLD_SPAN_STYLE) { append(phrase.text) }
            is Phrase.Code -> append(codeText(phrase.text))
        }
    }
}

// DesignLog draws the log newest first (F4): on the phone each line's time and its WhoTag on one line, its sentence with
// its ids in bold under them, then its reason: his words quoted on his rail, or the Director's reason plain. Once the design
// is done only the newest five are drawn, the rest folded behind "N earlier", which opens them.
@Composable
private fun DesignLog(record: DesignRecordRow, done: Boolean, anchors: PageAnchors) {
    val log = record.log
    if (log.isEmpty()) return
    var unfolded by remember { mutableStateOf(false) }
    val newest = log.sortedByDescending { it.seq }
    val shown = if (unfolded) newest.size else logShownOf(newest.size, done)
    DesignSection("log", Glyph.RETRY, SectionHue.ONE, "Log", anchors) {
        newest.take(shown).forEach { DesignLogLine(it, record) }
        if (shown < newest.size) {
            Row(
                modifier = Modifier
                    .testTag(DESIGN_LOG_FOLD_TAG)
                    .clickable(role = Role.Button) { unfolded = true }
                    .semantics(mergeDescendants = true) {}
                    .heightIn(min = OrreryTokens.Size.controlTouch),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            ) {
                GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three)
                Text("${newest.size - shown} earlier", color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small)
            }
        }
    }
}

@Composable
private fun DesignLogLine(line: DesignLogRow, record: DesignRecordRow) {
    val words = logLineWordsOf(line, record)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(DESIGN_LOG_TAG_PREFIX + line.seq)
            .semantics(mergeDescendants = true) { maker = words.who },
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            Text(contractClock(line.time), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.code)
            WhoTag(words.who)
        }
        Text(sentenceText(words.sentence), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.small)
        if (words.reason.isNotEmpty()) {
            if (words.who == WHO_YOU) {
                RailRow(rail = Rail.YOU) { Text("“${words.reason}”", color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small) }
            } else {
                Text(words.reason, color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
            }
        }
    }
}
