package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

/** The tag of a question thread's root node, followed by the question's key, Q and its id (O.qthread in design.js). */
internal const val QUESTION_THREAD_TAG_PREFIX = "question-thread:"

/** The tag prefix of one option of a question, followed by the option's index, counted from 0 (O.qthread's options in design.js). */
internal const val QUESTION_OPTION_TAG_PREFIX = "question-option:"

/** The tag of a question thread's answer box, where the owner types an answer. */
internal const val QUESTION_BOX_TAG = "question-box"

/** The tag of a question thread's icon-only Send, which sends what is typed as the answer. */
internal const val QUESTION_SEND_TAG = "question-send"

/** The tag of a question thread's Accept control, which takes the recommendation and is the same as typing it. */
internal const val QUESTION_ACCEPT_TAG = "question-accept"

/** The tag of a settled question's one line: who settled it, the id, the question, the answer and when. */
internal const val QUESTION_ANSWER_TAG = "question-answer"

/** The tag of the open head's line that says who asked the question, when, and the contract it concerns. */
internal const val QUESTION_ASKED_TAG = "question-asked"

/** The tag of the line under a settled question that says how it was settled; it carries the maker. */
internal const val QUESTION_MAKER_TAG = "question-maker"

/** The tag of the line that says a send is on its way to the server. */
internal const val QUESTION_SENDING_TAG = "question-sending"

/** The tag of the reason a send did not land, drawn under the answer box. */
internal const val QUESTION_ERROR_TAG = "question-error"

/** The tag of the open head's chip that says how the back and forth stands. */
internal const val QUESTION_STATE_TAG = "question-state"

/** The tag of the head's link that shows the same thread in the other place it is drawn. */
internal const val QUESTION_OTHER_TAG = "question-other"

/** The tag prefix of one message of a thread, followed by its log line's seq. */
internal const val QUESTION_MESSAGE_TAG_PREFIX = "question-message:"

/** The tag of a settled question's fold, "N messages about it", which opens and shuts its thread. */
internal const val QUESTION_FOLD_TAG = "question-fold"

/** Semantics key: whether a question's Send or Accept is the primary control now. */
internal val QuestionPrimaryKey = SemanticsPropertyKey<Boolean>("QuestionPrimary")

/** The what of the log line that asked a question: its words are the question, which the block draws above its thread. */
private const val ASKED_WHAT = "asked"

/**
 * One design question as its own small conversation, the thread round 8 draws for a question wherever it is asked (O.qthread
 * in design.js; DECISIONS.md F2): in the conversation that asked it, in its design and on the contract that carries it,
 * the same block from the same data. [lines] are the design's log lines that name it, oldest first, its messages but the
 * ask. While it is open its head says it asks you, its id, the state of its back and forth and the way to the other place
 * ([onOther], absent when that place draws no thread for it); under it who asked, when, and the contract it concerns. Then
 * the question, each option a row whose press puts it in the box, the thread, and the foot: a one-line box, an icon-only
 * Send that is primary only with a draft, and "Accept: ‹recommendation›" on a line of its own, primary while the box is
 * empty. [send] is what the last send is doing; [onAnswer] receives the box's words, trimmed, and [onAccept] takes the
 * recommendation. Settled, it is one line on the ok rail (the engine's when the Director settled it), how it was settled,
 * and its thread folded behind "N messages about it". The root node carries [QUESTION_THREAD_TAG_PREFIX] and its key.
 */
@Composable
internal fun QuestionThread(
    question: DesignQuestionRow,
    lines: List<DesignLogRow>,
    place: ThreadPlace,
    send: ThreadSend,
    onAnswer: (String) -> Unit,
    onAccept: () -> Unit,
    onOther: (() -> Unit)?,
    modifier: Modifier = Modifier,
) {
    val messages = lines.filter { it.what != ASKED_WHAT }
    if (question.answer.isNotEmpty()) {
        SettledThread(question, messages, modifier)
    } else {
        OpenThread(question, messages, place, send, onAnswer, onAccept, onOther, modifier)
    }
}

@Composable
private fun OpenThread(
    question: DesignQuestionRow,
    messages: List<DesignLogRow>,
    place: ThreadPlace,
    send: ThreadSend,
    onAnswer: (String) -> Unit,
    onAccept: () -> Unit,
    onOther: (() -> Unit)?,
    modifier: Modifier,
) {
    var typed by rememberSaveable(question.design, question.id) { mutableStateOf("") }
    RailRow(rail = Rail.ATTENTION, modifier = modifier.testTag(QUESTION_THREAD_TAG_PREFIX + question.key)) {
        OpenHead(question, messages, place, onOther)
        Text(codeSpans(question.text), style = OrreryTokens.Type.body, color = OrreryTokens.Ink.one)
        question.options.forEachIndexed { index, option ->
            OptionRow(
                tag = QUESTION_OPTION_TAG_PREFIX + index,
                text = option,
                recommended = question.recommendation.isNotEmpty() && option == question.recommendation,
                onPick = { typed = option },
            )
        }
        if (messages.isNotEmpty()) ThreadMessages(messages)
        Foot(question, typed, { typed = it }, send, onAnswer, onAccept)
    }
}

// OpenHead is the open thread's head, wrapped as the phone wraps it: "ASKS YOU", the id, the state chip and the way to the
// other place on its first line, and "the Director · 13:04 · office-alerts" on its own line under it.
@Composable
private fun OpenHead(question: DesignQuestionRow, messages: List<DesignLogRow>, place: ThreadPlace, onOther: (() -> Unit)?) {
    FlowRow(
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        itemVerticalAlignment = Alignment.CenterVertically,
    ) {
        Text("Asks you".inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Role.attention)
        IdChip(question.key)
        StateChip(messages)
        if (onOther != null) {
            Text(
                if (place == ThreadPlace.DESIGN) "also in the conversation" else "also in the design",
                modifier = Modifier
                    .testTag(QUESTION_OTHER_TAG)
                    .clickable(role = Role.Button, onClick = onOther),
                color = OrreryTokens.Role.ref,
                style = OrreryTokens.Type.small,
            )
        }
    }
    Text(
        dotted("the Director", contractClock(question.asked), if (question.contract.isEmpty()) "" else contractSlug(question.contract)),
        modifier = Modifier.testTag(QUESTION_ASKED_TAG),
        color = OrreryTokens.Ink.three,
        style = OrreryTokens.Type.small,
    )
}

// StateChip says how the back and forth stands (stateChip in web/src/questionthread.tsx): that the Director answered him,
// in attention, when the Director said the last word; that the Director is reading his answer, live, when he did; and
// nothing with no message.
@Composable
private fun StateChip(messages: List<DesignLogRow>) {
    val last = messages.lastOrNull() ?: return
    if (whoOf(last.maker) == WHO_DIRECTOR) {
        Chip("the Director answered you", ChipTone.Attention, Modifier.testTag(QUESTION_STATE_TAG))
    } else {
        Chip("the Director is reading your answer", ChipTone.Live, Modifier.testTag(QUESTION_STATE_TAG))
    }
}

// OptionRow is one option of a question as a press that puts the option in the box (F2, question-typing), with
// "recommended" beside the one the Director recommends. The phone draws no key caps.
@Composable
private fun OptionRow(tag: String, text: String, recommended: Boolean, onPick: () -> Unit) {
    val shape = RoundedCornerShape(OrreryTokens.Radius.two)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(tag)
            .clip(shape)
            .background(OrreryTokens.Surface.raised)
            .border(OrreryTokens.Size.hairline, OrreryTokens.Line.firm, shape)
            .clickable(role = Role.Button, onClick = onPick)
            .semantics(mergeDescendants = true) {}
            .heightIn(min = OrreryTokens.Size.controlTouch)
            .padding(horizontal = OrreryTokens.Space.twelve, vertical = OrreryTokens.Space.eight),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Text(codeSpans(text), modifier = Modifier.weight(1f), style = OrreryTokens.Type.small, color = OrreryTokens.Ink.one)
        if (recommended) Chip(text = "recommended", tone = ChipTone.Neutral)
    }
}

// ThreadMessages is a question's messages, oldest first (Thread in web/src/questionthread.tsx): each line's WhoTag, its
// time and where it was said, and what was said at body size, the owner's on his rail. A line with no words says its what.
@Composable
private fun ThreadMessages(messages: List<DesignLogRow>) {
    Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
        messages.forEach { line ->
            val who = whoOf(line.maker)
            RailRow(
                rail = if (who == WHO_YOU) Rail.YOU else Rail.NONE,
                modifier = Modifier.testTag(QUESTION_MESSAGE_TAG_PREFIX + line.seq).semantics(mergeDescendants = true) { maker = who },
            ) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
                    WhoTag(who)
                    Text(dotted(contractClock(line.time), whereOfLog(line)), color = OrreryTokens.Ink.three, style = OrreryTokens.Type.small)
                }
                Text(codeSpans(line.words.ifEmpty { line.what }), color = OrreryTokens.Ink.one, style = OrreryTokens.Type.body)
            }
        }
    }
}

// Foot is the open thread's foot (O.qthread's box): a one-line box with the icon-only Send at its end, primary only with a
// draft, then "Accept: ‹recommendation›" with its check across the whole width, primary while the box is empty, and
// "sending…" while a send is out. The box says only what it does: anything sent here is stored as the answer and settles
// the question, so it reads "Answer Q‹n›" until a call that asks back exists (round8-question-threads R2). A reason a send
// did not land is drawn under it with the warn sign; the box keeps its words, so a failed answer can be sent again.
@Composable
private fun Foot(
    question: DesignQuestionRow,
    typed: String,
    onType: (String) -> Unit,
    send: ThreadSend,
    onAnswer: (String) -> Unit,
    onAccept: () -> Unit,
) {
    val words = typed.trim()
    val sending = send == ThreadSend.Sending
    val failure = (send as? ThreadSend.Failed)?.reason.orEmpty()
    Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            OutlinedTextField(
                value = typed,
                onValueChange = onType,
                enabled = !sending,
                singleLine = true,
                placeholder = { Text("Answer ${question.key}") },
                modifier = Modifier.weight(1f).testTag(QUESTION_BOX_TAG),
            )
            Btn(
                label = "Send",
                onClick = { onAnswer(words) },
                variant = if (words.isEmpty()) BtnVariant.PLAIN else BtnVariant.PRIMARY,
                glyph = Glyph.SEND,
                iconOnly = true,
                enabled = words.isNotEmpty() && !sending,
                modifier = Modifier.testTag(QUESTION_SEND_TAG).semantics { set(QuestionPrimaryKey, words.isNotEmpty()) },
            )
        }
        if (question.recommendation.isNotEmpty()) {
            Btn(
                label = "Accept: ${question.recommendation}",
                onClick = onAccept,
                variant = if (words.isEmpty()) BtnVariant.PRIMARY else BtnVariant.PLAIN,
                glyph = Glyph.CHECK,
                enabled = !sending,
                modifier = Modifier.fillMaxWidth().testTag(QUESTION_ACCEPT_TAG).semantics { set(QuestionPrimaryKey, words.isEmpty()) },
            )
        }
        if (sending) {
            Text("sending…", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three, modifier = Modifier.testTag(QUESTION_SENDING_TAG))
        }
        if (failure.isNotEmpty()) {
            InlineNote(failure, NoteTone.Error, Modifier.testTag(QUESTION_ERROR_TAG), icon = true)
        }
    }
}

/**
 * The press a design's thread draws as "also in the conversation": it folds the sheet ([fold]) and asks the conversation
 * to bring into view the entry where the Director asked Q‹n› of [design] ([reveal], given the entry's key). Null when the
 * conversation's [entries] draw no thread for it, so the thread offers no way there.
 */
internal fun threadInConversation(
    entries: List<ConvoEntry>,
    design: String,
    question: String,
    fold: () -> Unit,
    reveal: (String) -> Unit,
): (() -> Unit)? {
    val asked = entries.any { it is ConvoEntry.DesignQuestion && it.design == design && it.question == question }
    if (!asked) return null
    return {
        fold()
        reveal("design-question:$design:$question")
    }
}

/**
 * The press a conversation's thread draws as "also in the design": it opens the design's page on the sheet ([open]) and
 * asks the page to bring Q‹n› into view. Null when no work link of the conversation opens that design.
 */
internal fun threadInDesign(
    work: List<WorkLink>,
    stages: DesignStages,
    design: String,
    question: String,
    open: (SheetSubject) -> Unit,
): (() -> Unit)? {
    val link = work.firstOrNull { it.kind == WorkKind.DESIGN && it.id == design } ?: return null
    return {
        stages.revealInDesign(design, question)
        open(SheetSubject.Thing(link))
    }
}

// settledHow says how a settled question was settled (settledHow in web/src/questionthread.tsx): the Director's reason
// for one it settled; that you accepted the recommendation, and where; or your words, quoted, and where you gave them:
// in Orrery through its own call, or in your reply in the conversation.
private fun settledHow(question: DesignQuestionRow): String {
    val maker = question.maker
    val kind = maker?.kind.orEmpty()
    if (kind == "conversation") return maker?.reason.orEmpty()
    val where = if (kind == "owner_conversation") "in the conversation" else "in Orrery"
    if (question.accepted) return "you accepted the recommendation, $where"
    if (kind == "owner_conversation") {
        val quote = maker?.quote.orEmpty().ifEmpty { question.answer }
        return "from your reply in the conversation: “$quote”"
    }
    return "from your answer $where: “${question.answer}”"
}

// SettledThread is a settled question as one line on the ok rail, the engine's when the Director settled it (Settled in
// web/src/questionthread.tsx): who settled it, the id, the short question, the answer in bold and when; under it how;
// then its thread folded behind "N messages about it", which opens and shuts it.
@Composable
private fun SettledThread(question: DesignQuestionRow, messages: List<DesignLogRow>, modifier: Modifier) {
    var open by remember(question.design, question.id) { mutableStateOf(false) }
    val who = whoOf(question.maker)
    val director = who == WHO_DIRECTOR
    RailRow(
        rail = if (director) Rail.ENGINE else Rail.OK,
        modifier = modifier.testTag(QUESTION_THREAD_TAG_PREFIX + question.key),
    ) {
        FlowRow(
            modifier = Modifier.testTag(QUESTION_ANSWER_TAG).semantics(mergeDescendants = true) {},
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                (if (director) "The Director settled" else "You settled").inLabelCase(),
                style = OrreryTokens.Type.label,
                color = if (director) OrreryTokens.Role.engine else OrreryTokens.Role.ok,
            )
            IdChip(question.key)
            Text(
                buildAnnotatedString {
                    append(firstLine(question.text))
                    append(" ")
                    withStyle(BOLD_SPAN_STYLE) { append(question.answer) }
                    if (question.answered > 0L) append(" · ${contractClock(question.answered)}")
                },
                style = OrreryTokens.Type.small,
                color = OrreryTokens.Ink.one,
            )
        }
        Text(
            settledHow(question),
            modifier = Modifier.testTag(QUESTION_MAKER_TAG).semantics { maker = who },
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.two,
        )
        if (messages.isNotEmpty()) {
            Row(
                modifier = Modifier
                    .testTag(QUESTION_FOLD_TAG)
                    .clickable(role = Role.Button) { open = !open }
                    .semantics(mergeDescendants = true) { stateDescription = if (open) "open" else "folded" }
                    .heightIn(min = OrreryTokens.Size.controlTouch),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            ) {
                GlyphIcon(if (open) Glyph.CHEVRON_DOWN else Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three)
                Text(
                    "${messages.size} ${if (messages.size == 1) "message" else "messages"} about it",
                    style = OrreryTokens.Type.small,
                    color = OrreryTokens.Ink.three,
                )
            }
            if (open) ThreadMessages(messages)
        }
    }
}
