package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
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
import io.github.joshsymonds.orrery.api.ConversationContext
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/**
 * A conversation's title row, as round 8 draws it on touch (D7, D9, shell.js titleRow): the raised Back, then the project
 * line over the title, then the bare context meter when there is a figure, the usage readout when there is one, and the
 * raised More. The project line is the project in small regular type in the place colour, then " · on" and the [host]
 * while the head names it (it does not while the machine's band is drawn, which names the machine), with the words
 * [presence] gives it at [nowSeconds] after it, then a "·" in ink 4 and the conversation's [work] links. The title is bold
 * body type, cut short at its second line. The bare meter names the context and its tokens of the window to the reader,
 * as the web's tooltip does. More opens a menu holding Find and then [items]. A non-empty [note] draws under the row, in
 * the crit colour.
 *
 * [usage] is the conversation's list cost in nano US dollars, which the readout draws as "usage $x.xx"; null draws no
 * readout. A tap on the readout calls [onUsage]. The row draws the readout open or folded alike.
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
    work: List<WorkLink> = emptyList(),
    workLit: String? = null,
    onOpenWork: (WorkLink) -> Unit = {},
    onAllWork: () -> Unit = {},
    usage: Long? = null,
    onUsage: () -> Unit = {},
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(
                start = OrreryTokens.Space.four,
                end = OrreryTokens.Space.four,
                top = OrreryTokens.Space.four,
                bottom = OrreryTokens.Space.four,
            ),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().testTag("head-title"),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        ) {
            RaisedIconButton(Glyph.BACK, "Back", onBack, Modifier.testTag("head-back"))
            Column(modifier = Modifier.weight(1f).padding(horizontal = OrreryTokens.Space.four)) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                ) {
                    Text(
                        text = buildAnnotatedString {
                            withStyle(SpanStyle(color = OrreryTokens.Role.place)) { append(if (host.isEmpty()) dir else "$dir · on $host") }
                        },
                        modifier = Modifier.testTag("head-dir").weight(1f, fill = false),
                        style = OrreryTokens.Type.small,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (host.isNotEmpty() && presence != null) PresenceMarks(presence, nowSeconds)
                    if (work.isNotEmpty()) {
                        Text("·", modifier = Modifier.testTag("head-work-sep"), color = OrreryTokens.Ink.four, style = OrreryTokens.Type.small)
                        WorkLinks(links = work, lit = workLit, onOpen = onOpenWork, onAll = onAllWork)
                    }
                }
                Text(
                    text = title,
                    modifier = Modifier.testTag("head-text"),
                    color = LocalOpenTab.current?.color ?: OrreryTokens.Ink.one,
                    style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            BareContextMeter(context, Modifier.testTag("head-context"))
            usage?.let { list ->
                Text(
                    text = "usage ${dollars(list)}",
                    modifier = Modifier.testTag("head-usage").clickable(onClick = onUsage),
                    color = OrreryTokens.Ink.two,
                    style = OrreryTokens.Type.small,
                    maxLines = 1,
                )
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
                    .padding(start = OrreryTokens.Space.eight, end = OrreryTokens.Space.eight, top = OrreryTokens.Space.four)
                    .testTag("head-note"),
                color = OrreryTokens.Role.bad,
                style = OrreryTokens.Type.small,
            )
        }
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
internal fun BareContextMeter(context: ConversationContext?, modifier: Modifier = Modifier) {
    val meter = bareContext(context) ?: return
    Text(
        text = buildAnnotatedString { withStyle(SpanStyle(color = meter.color)) { append(meter.text) } },
        modifier = modifier.semantics { contentDescription = meter.words },
        style = OrreryTokens.Type.small,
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
private fun bareContext(context: ConversationContext?): HeadContext? {
    if (context == null || context.tokens <= 0 || context.window <= 0) return null
    val percent = (100 * context.tokens / context.window).coerceIn(0L, 100L).toInt()
    val count = OrreryTokens.Rule.Context.blocks
    val perBlock = OrreryTokens.Rule.Context.percentPerBlock
    // round(percent / perBlock) in integers: a half rounds up.
    val rounded = (2 * percent + perBlock) / (2 * perBlock)
    val filled = minOf(count, maxOf(if (percent > 0) 1 else 0, rounded))
    val color = when {
        percent < OrreryTokens.Rule.Context.limits[0] -> OrreryTokens.Level.ok
        percent < OrreryTokens.Rule.Context.limits[1] -> OrreryTokens.Level.warn
        else -> OrreryTokens.Level.crit
    }
    val bar = "▰".repeat(filled) + "▱".repeat(count - filled)
    val words = "context: ${tokensText(context.tokens)} of a ${tokensText(context.window)} window"
    return HeadContext("$bar $percent%", color, words)
}

/**
 * A token count as the context meter says it: thousands under a million, as 152k, and millions from there, as 1M, in
 * whole numbers, as the web client writes it.
 */
private fun tokensText(tokens: Long): String {
    val thousands = Math.round(tokens / 1_000.0)
    return if (thousands < 1_000) "${thousands}k" else "${Math.round(tokens / 1_000_000.0)}M"
}
