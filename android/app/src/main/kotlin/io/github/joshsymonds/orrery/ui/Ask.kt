package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.IconButton
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

/** Where a session's or pane's answer stands: open, sent and waiting for the stream, or refused. */
internal enum class AskPhase { OPEN, SENDING, ERROR }

private const val UNANSWERABLE = "This question cannot be answered from here. Reply in words below."

/**
 * An Ask as its owner sees it: its head with the controls that answer, put off or decline it, its question and options
 * (drawn with their markup when the model's question is markdown), and the notes. It holds no answer of its own: [picked]
 * is the option in flight or refused, [note] its refusal, and a tap calls [onAnswer] with the option's number. A control
 * whose callback is null is not drawn.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun Ask(
    model: AskModel,
    now: Long,
    phase: AskPhase,
    picked: Int?,
    note: String,
    onAnswer: ((Int) -> Unit)?,
    onNotNow: (() -> Unit)?,
    onBringBack: (() -> Unit)?,
    onDecline: (() -> Unit)?,
    onArchive: (() -> Unit)?,
    modifier: Modifier = Modifier,
) {
    var moreOpen by remember(model) { mutableStateOf(false) }

    val sending = phase == AskPhase.SENDING
    val stale = if (model.putOff) null else staleWords(model.asked, now)

    Column(
        modifier = modifier.fillMaxWidth().testTag("ask"),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        val cardShape = RoundedCornerShape(OrreryTokens.Radius.three)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(cardShape)
                .background(if (model.putOff) OrreryTokens.Surface.well else OrreryTokens.Role.attentionFill)
                .border(
                    OrreryTokens.Size.hairline,
                    if (model.putOff) OrreryTokens.Line.soft else OrreryTokens.Role.attentionLine,
                    cardShape,
                )
                .padding(OrreryTokens.Space.twelve),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                Text(
                    (if (model.putOff) "Put off" else "Asks you").inLabelCase(),
                    style = OrreryTokens.Type.label,
                    color = if (model.putOff) OrreryTokens.Ink.three else OrreryTokens.Role.attention,
                    modifier = Modifier.testTag("ask-label"),
                )
                Text(
                    model.who,
                    style = OrreryTokens.Type.small,
                    color = OrreryTokens.Ink.two,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f).testTag("ask-who"),
                )
                if (model.asked > 0L) {
                    Text(
                        "· ${agoText(model.asked, now)}",
                        style = OrreryTokens.Type.small,
                        color = OrreryTokens.Ink.three,
                        modifier = Modifier.testTag("ask-age"),
                    )
                }
                if (model.kind == AskKind.PERMISSION) {
                    Chip(text = "permission", tone = ChipTone.Attention)
                }
                if (!sending) {
                    if (model.putOff) {
                        if (onBringBack != null) {
                            TextButton(
                                onClick = onBringBack,
                                modifier = Modifier.heightIn(min = OrreryTokens.Size.controlTouch).testTag("ask-bring-back"),
                            ) {
                                Text("Bring it back")
                            }
                        }
                    } else if (onNotNow != null) {
                        TextButton(
                            onClick = onNotNow,
                            modifier = Modifier.heightIn(min = OrreryTokens.Size.controlTouch).testTag("ask-not-now"),
                        ) {
                            Text("Not now")
                        }
                    }
                    if (onDecline != null) {
                        IconButton(
                            onClick = { moreOpen = true },
                            modifier = Modifier.testTag("ask-more").semantics {
                                contentDescription = "More for this question"
                            },
                        ) {
                            Text("⋯", color = OrreryTokens.Ink.two, style = OrreryTokens.Type.title)
                        }
                    }
                }
            }

            if (model.markdown) {
                MarkdownBody(
                    blocks = remember(model.question) { parseMarkdown(model.question) },
                    modifier = Modifier.testTag("ask-question"),
                )
            } else {
                Text(model.question, style = OrreryTokens.Type.body, modifier = Modifier.testTag("ask-question"))
            }

            model.command?.let { command ->
                Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
                    Text(toolLabel(command.tool), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.three)
                    Text(
                        command.text,
                        style = OrreryTokens.Type.code,
                        color = OrreryTokens.Ink.one,
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(OrreryTokens.Radius.two))
                            .background(OrreryTokens.Surface.well)
                            .padding(OrreryTokens.Space.eight),
                    )
                }
            }

            if (model.options.isEmpty()) {
                Text(UNANSWERABLE, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two, modifier = Modifier.testTag("ask-unanswerable"))
            }

            Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
                model.options.forEach { option ->
                    val pressable = option.answerable && onAnswer != null
                    AskOptionRow(
                        tag = "ask-option:${option.n}",
                        name = option.name,
                        does = option.does,
                        held = picked == option.n,
                        markdown = model.markdown,
                        enabled = !sending,
                        onClick = if (pressable) ({ onAnswer?.invoke(option.n) }) else null,
                    )
                }
            }

            if (sending) {
                Text("sending…", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three, modifier = Modifier.testTag("ask-sending"))
            }
            if (note.isNotEmpty()) {
                Text(note, style = OrreryTokens.Type.small, color = OrreryTokens.Role.bad, modifier = Modifier.testTag("ask-note"))
            }

            if (stale != null) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                ) {
                    Text(
                        "Asked $stale ago and still waiting.",
                        style = OrreryTokens.Type.small,
                        color = OrreryTokens.Ink.three,
                        modifier = Modifier.weight(1f).testTag("ask-stale"),
                    )
                    if (model.archive != null && onArchive != null) {
                        TextButton(
                            onClick = onArchive,
                            modifier = Modifier.heightIn(min = OrreryTokens.Size.controlTouch).testTag("ask-archive"),
                        ) {
                            Text("Archive this session")
                        }
                    }
                }
            }
        }

        if (moreOpen && !sending && onDecline != null) {
            ModalBottomSheet(onDismissRequest = { moreOpen = false }) {
                Column(
                    modifier = Modifier.fillMaxWidth().padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
                ) {
                    TextButton(
                        onClick = {
                            moreOpen = false
                            onDecline()
                        },
                        modifier = Modifier.fillMaxWidth().heightIn(min = OrreryTokens.Size.controlTouch).testTag("ask-decline"),
                    ) {
                        Column(modifier = Modifier.fillMaxWidth()) {
                            Text("Decline and end the turn", color = OrreryTokens.Role.bad)
                            Text("denies the request", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
                        }
                    }
                }
            }
        }
    }
}

/** An option's text as the assistant wrote it: its inline markup styled, its links not tappable inside the row. */
private fun markedUp(text: String, markdown: Boolean): AnnotatedString =
    if (markdown) parseInline(text, links = false) else AnnotatedString(text)

/**
 * One option of an Ask: its name and what it does. It is a button when [onClick] is set, and
 * [held] marks the one the owner has picked. Its name and what it does are drawn with their inline markup when [markdown]
 * is set. Its texts merge into one node under [tag].
 */
@Composable
private fun AskOptionRow(
    tag: String,
    name: String,
    does: String,
    held: Boolean,
    markdown: Boolean,
    enabled: Boolean,
    onClick: (() -> Unit)?,
) {
    val shape = RoundedCornerShape(OrreryTokens.Radius.two)
    val tap = if (onClick != null) {
        Modifier.clickable(enabled = enabled, role = Role.Button, onClick = onClick)
    } else {
        Modifier
    }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(tag)
            .semantics(mergeDescendants = true) { selected = held }
            .clip(shape)
            .background(OrreryTokens.Surface.raised)
            .border(OrreryTokens.Size.hairline, if (held) OrreryTokens.Role.focus else OrreryTokens.Line.firm, shape)
            .heightIn(min = OrreryTokens.Size.controlTouch)
            .then(tap)
            .padding(horizontal = OrreryTokens.Space.twelve, vertical = OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
    ) {
        Text(
            markedUp(name, markdown),
            style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
            color = OrreryTokens.Ink.one,
        )
        if (does.isNotEmpty()) {
            Text(markedUp(does, markdown), style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
        }
    }
}

/**
 * The line an Ask folds to once its question is answered: "You answered", the option's name, then "· question". Its
 * number has no key cap on the phone, so it is the row's description for assistive technology.
 */
@Composable
internal fun AskAnsweredLine(n: Int, name: String, question: String) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag("ask-answered")
            .semantics { contentDescription = "Answered option $n" },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Text("You answered".inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.three)
        Text(name, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.one)
        Text(
            "· $question",
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.three,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
    }
}
