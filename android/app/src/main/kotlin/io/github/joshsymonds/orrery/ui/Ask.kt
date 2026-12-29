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
import io.github.joshsymonds.orrery.ui.theme.VadaTokens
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
        verticalArrangement = Arrangement.spacedBy(VadaTokens.Space.eight),
    ) {
        val cardShape = RoundedCornerShape(VadaTokens.Radius.three)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(cardShape)
                .background(if (model.putOff) VadaTokens.Surface.well else VadaTokens.Role.attentionFill)
                .border(
                    VadaTokens.Size.hairline,
                    if (model.putOff) VadaTokens.Line.soft else VadaTokens.Role.attentionLine,
                    cardShape,
                )
                .padding(VadaTokens.Space.twelve),
            verticalArrangement = Arrangement.spacedBy(VadaTokens.Space.eight),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(VadaTokens.Space.eight),
            ) {
                Text(
                    (if (model.putOff) "Put off" else "Asks you").inLabelCase(),
                    style = VadaTokens.Type.label,
                    color = if (model.putOff) VadaTokens.Ink.three else VadaTokens.Role.attention,
                    modifier = Modifier.testTag("ask-label"),
                )
                Text(
                    model.who,
                    style = VadaTokens.Type.small,
                    color = VadaTokens.Ink.two,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f).testTag("ask-who"),
                )
                if (model.asked > 0L) {
                    Text(
                        "· ${agoText(model.asked, now)}",
                        style = VadaTokens.Type.small,
                        color = VadaTokens.Ink.three,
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
                                modifier = Modifier.heightIn(min = VadaTokens.Size.controlTouch).testTag("ask-bring-back"),
                            ) {
                                Text("Bring it back")
                            }
                        }
                    } else if (onNotNow != null) {
                        TextButton(
                            onClick = onNotNow,
                            modifier = Modifier.heightIn(min = VadaTokens.Size.controlTouch).testTag("ask-not-now"),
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
                            Text("⋯", color = VadaTokens.Ink.two, style = VadaTokens.Type.title)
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
                Text(model.question, style = VadaTokens.Type.body, modifier = Modifier.testTag("ask-question"))
            }

            model.command?.let { command ->
                Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(VadaTokens.Space.two)) {
                    Text(toolLabel(command.tool), style = VadaTokens.Type.label, color = VadaTokens.Ink.three)
                    Text(
                        command.text,
                        style = VadaTokens.Type.code,
                        color = VadaTokens.Ink.one,
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(VadaTokens.Radius.two))
                            .background(VadaTokens.Surface.well)
                            .padding(VadaTokens.Space.eight),
                    )
                }
            }

            if (model.options.isEmpty()) {
                Text(UNANSWERABLE, style = VadaTokens.Type.small, color = VadaTokens.Ink.two, modifier = Modifier.testTag("ask-unanswerable"))
            }

            Column(verticalArrangement = Arrangement.spacedBy(VadaTokens.Space.eight)) {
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
                Text("sending…", style = VadaTokens.Type.small, color = VadaTokens.Ink.three, modifier = Modifier.testTag("ask-sending"))
            }
            if (note.isNotEmpty()) {
                Text(note, style = VadaTokens.Type.small, color = VadaTokens.Role.bad, modifier = Modifier.testTag("ask-note"))
            }

            if (stale != null) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(VadaTokens.Space.eight),
                ) {
                    Text(
                        "Asked $stale ago and still waiting.",
                        style = VadaTokens.Type.small,
                        color = VadaTokens.Ink.three,
                        modifier = Modifier.weight(1f).testTag("ask-stale"),
                    )
                    if (model.archive != null && onArchive != null) {
                        TextButton(
                            onClick = onArchive,
                            modifier = Modifier.heightIn(min = VadaTokens.Size.controlTouch).testTag("ask-archive"),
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
                    modifier = Modifier.fillMaxWidth().padding(horizontal = VadaTokens.Space.sixteen, vertical = VadaTokens.Space.eight),
                ) {
                    TextButton(
                        onClick = {
                            moreOpen = false
                            onDecline()
                        },
                        modifier = Modifier.fillMaxWidth().heightIn(min = VadaTokens.Size.controlTouch).testTag("ask-decline"),
                    ) {
                        Column(modifier = Modifier.fillMaxWidth()) {
                            Text("Decline and end the turn", color = VadaTokens.Role.bad)
                            Text("denies the request", style = VadaTokens.Type.small, color = VadaTokens.Ink.two)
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
    val shape = RoundedCornerShape(VadaTokens.Radius.two)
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
            .background(VadaTokens.Surface.raised)
            .border(VadaTokens.Size.hairline, if (held) VadaTokens.Role.focus else VadaTokens.Line.firm, shape)
            .heightIn(min = VadaTokens.Size.controlTouch)
            .then(tap)
            .padding(horizontal = VadaTokens.Space.twelve, vertical = VadaTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(VadaTokens.Space.two),
    ) {
        Text(
            markedUp(name, markdown),
            style = VadaTokens.Type.body.copy(fontWeight = VadaTokens.Font.Weight.bold),
            color = VadaTokens.Ink.one,
        )
        if (does.isNotEmpty()) {
            Text(markedUp(does, markdown), style = VadaTokens.Type.small, color = VadaTokens.Ink.two)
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
        horizontalArrangement = Arrangement.spacedBy(VadaTokens.Space.eight),
    ) {
        Text("You answered".inLabelCase(), style = VadaTokens.Type.label, color = VadaTokens.Ink.three)
        Text(name, style = VadaTokens.Type.small, color = VadaTokens.Ink.one)
        Text(
            "· $question",
            style = VadaTokens.Type.small,
            color = VadaTokens.Ink.three,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
    }
}
