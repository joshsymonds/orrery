package io.github.joshsymonds.vada.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import io.github.joshsymonds.vada.api.ConversationContext
import io.github.joshsymonds.vada.ui.theme.VadaTokens

/**
 * A conversation's title row, as round 8 draws it on touch (D7, D9, shell.js titleRow): the raised Back, then the project
 * line over the title, then the bare context meter when there is a figure, the usage readout when there is one, and the
 * raised More. The project line is the project in small regular type in the place colour, then " · on" and the [host]
 * while the head names it (it does not while the machine's band is drawn, which names the machine), with the words
 * [presence] gives it at [nowSeconds] after it. The title is bold
 * body type, cut short at its second line. The bare meter names the context and its tokens of the window to the reader,
 * as the web's tooltip does. More opens a menu holding Find and then [items]. A non-empty [note] draws under the row, in
 * the crit colour.
 *
 * [usage] is the conversation's list cost in nano US dollars, which the readout draws as "usage $x.xx"; null draws no
 * readout. A tap on the readout calls [onUsage]. When [onGoal] adds another touch target, stack the percentage and
 * cost in a single bounded column so Back, Goal and More all keep their touch areas, even with large text.
 */
@Composable
internal fun HeadTitleRow(
    dir: String,
    title: String,
    context: ConversationContext?,
    note: String,
    onBack: () -> Unit,
    onMore: () -> Unit,
    moreOpen: Boolean,
    onDismissMore: () -> Unit,
    items: List<MenuEntry>,
    host: String = "",
    presence: HostPresence? = null,
    nowSeconds: Long = 0L,
    onFind: () -> Unit = {},
    usage: Long? = null,
    onUsage: () -> Unit = {},
    onGoal: (() -> Unit)? = null,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .then(if (note.isEmpty()) Modifier.stationEdge(compact = true) else Modifier)
            .padding(
                start = VadaTokens.Space.four,
                end = VadaTokens.Space.four,
                top = VadaTokens.Space.four,
                bottom = VadaTokens.Space.four,
            ),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().testTag("head-title"),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(VadaTokens.Space.four),
        ) {
            RaisedIconButton(Glyph.BACK, "Back", onBack, Modifier.testTag("head-back"))
            Column(modifier = Modifier.weight(1f).padding(horizontal = VadaTokens.Space.four)) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(VadaTokens.Space.four),
                ) {
                    Text(
                        text = buildAnnotatedString {
                            withStyle(SpanStyle(color = VadaTokens.Role.place)) { append(if (host.isEmpty()) dir else "$dir · on $host") }
                        },
                        modifier = Modifier.testTag("head-dir").weight(1f, fill = false),
                        style = VadaTokens.Type.small,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (host.isNotEmpty() && presence != null) PresenceMarks(presence, nowSeconds)
                }
                Text(
                    text = title,
                    modifier = Modifier.testTag("head-text"),
                    color = LocalOpenTab.current?.color ?: VadaTokens.Ink.one,
                    style = vadaTitle,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            if (onGoal == null) {
                HeadReadouts(context, usage, onUsage, compact = false)
            } else {
                if (context != null || usage != null) {
                    Column(
                        Modifier.widthIn(max = VadaTokens.Size.controlTouch * 1.75f),
                        horizontalAlignment = Alignment.End,
                    ) {
                        HeadReadouts(context, usage, onUsage, compact = true)
                    }
                }
                RaisedIconButton(Glyph.TARGET, "Goal", onGoal, Modifier.testTag("head-goal"))
            }
            MoreMenu(open = moreOpen, onMore = onMore, onDismiss = onDismissMore, onFind = onFind) {
                items.forEach { item ->
                    DropdownMenuItem(
                        text = { Text(item.label) },
                        onClick = {
                            onDismissMore()
                            item.run()
                        },
                        modifier = Modifier.testTag(item.tag),
                    )
                }
            }
        }
        if (note.isNotEmpty()) {
            Text(
                text = note,
                modifier = Modifier
                    .padding(start = VadaTokens.Space.eight, end = VadaTokens.Space.eight, top = VadaTokens.Space.four)
                    .testTag("head-note"),
                color = VadaTokens.Role.bad,
                style = VadaTokens.Type.small,
            )
        }
    }
}

@Composable
private fun HeadReadouts(context: ConversationContext?, usage: Long?, onUsage: () -> Unit, compact: Boolean) {
    BareContextMeter(context, Modifier.testTag("head-context"), compact)
    if (usage != null) {
        val label = "usage ${dollars(usage)}"
        Text(
            text = if (compact) dollars(usage) else label,
            modifier = Modifier.testTag("head-usage").clickable(onClick = onUsage)
                .semantics { if (compact) contentDescription = label },
            color = VadaTokens.Ink.two,
            style = VadaTokens.Type.small,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * A title row's More: the raised button with round 8's more icon (D7: Back and More on the phone are raised), which opens
 * a menu holding Find and then [items]. Find closes the menu, then calls [onFind]; each of [items] closes it the same way
 * through [onDismiss].
 */
@Composable
fun MoreMenu(
    open: Boolean,
    onMore: () -> Unit,
    onDismiss: () -> Unit,
    onFind: () -> Unit,
    items: @Composable ColumnScope.() -> Unit = {},
) {
    Box {
        RaisedIconButton(Glyph.MORE, "More", onMore, Modifier.testTag("head-more"))
        DropdownMenu(
            expanded = open,
            onDismissRequest = onDismiss,
            modifier = Modifier.testTag("head-menu"),
        ) {
            DropdownMenuItem(
                text = { Text("Find") },
                onClick = {
                    onDismiss()
                    onFind()
                },
                modifier = Modifier.testTag("head-menu-find"),
            )
            items()
        }
    }
}

/**
 * The bare context meter of [context], as round 8's ctx bare draws it in a conversation's head and on a project's row: its
 * block bar and percent in the level's colour, named for the reader with its tokens of the window. Nothing when there is
 * no figure.
 */
@Composable
internal fun BareContextMeter(context: ConversationContext?, modifier: Modifier = Modifier, compact: Boolean = false) {
    val meter = bareContext(context, compact) ?: return
    Text(
        text = buildAnnotatedString { withStyle(SpanStyle(color = meter.color)) { append(meter.text) } },
        modifier = modifier.semantics { contentDescription = meter.words },
        style = VadaTokens.Type.small,
        maxLines = 1,
    )
}

/**
 * A bare context meter: its block bar and percent as [text], the level [color] the percent falls in, and the [words]
 * that name it and its tokens of the window, as "context: 86k of a 1M window".
 */
private class HeadContext(val text: String, val color: Color, val words: String)

/**
 * The context meter for [context] without its label or token counts: the percent of the window in use, clamped to
 * 0..100, drawn as five blocks. Blocks round to the nearest, with any use showing at least one. Coloured ok below the
 * first limit, warn below the second and crit from there. Null when there is no figure: no context, or no tokens or
 * window.
 */
private fun bareContext(context: ConversationContext?, compact: Boolean): HeadContext? {
    if (context == null || context.tokens <= 0 || context.window <= 0) return null
    val percent = (100 * context.tokens / context.window).coerceIn(0L, 100L).toInt()
    val count = VadaTokens.Rule.Context.blocks
    val perBlock = VadaTokens.Rule.Context.percentPerBlock
    // round(percent / perBlock) in integers: a half rounds up.
    val rounded = (2 * percent + perBlock) / (2 * perBlock)
    val filled = minOf(count, maxOf(if (percent > 0) 1 else 0, rounded))
    val color = when {
        percent < VadaTokens.Rule.Context.limits[0] -> VadaTokens.Level.ok
        percent < VadaTokens.Rule.Context.limits[1] -> VadaTokens.Level.warn
        else -> VadaTokens.Level.crit
    }
    val bar = "▰".repeat(filled) + "▱".repeat(count - filled)
    val words = "context: ${tokensText(context.tokens)} of a ${tokensText(context.window)} window"
    return HeadContext(if (compact) "$percent%" else "$bar $percent%", color, words)
}

/**
 * A token count as the context meter says it: thousands under a million, as 152k, and millions from there, as 1M, in
 * whole numbers, as the web client writes it.
 */
private fun tokensText(tokens: Long): String {
    val thousands = Math.round(tokens / 1_000.0)
    return if (thousands < 1_000) "${thousands}k" else "${Math.round(tokens / 1_000_000.0)}M"
}
