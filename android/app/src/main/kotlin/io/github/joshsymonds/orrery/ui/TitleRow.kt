package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.style.TextOverflow
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** Back's width: a touch target for its one glyph, not a button's 58 dp minimum. */
private val BACK_WIDTH = OrreryTokens.Size.controlTouch

/** A tappable crumb's padding: a button's height, with little beside the text so the crumbs keep the row's width. */
private val CRUMB_PADDING = PaddingValues(horizontal = OrreryTokens.Space.four, vertical = OrreryTokens.Space.eight)

/** One crumb of a title row: its [label], and the [onGo] that tapping it calls. */
data class Crumb(val label: String, val onGo: (() -> Unit)? = null)

/**
 * The title row a plain page has, sized for a phone. Back, when [onBack] is given, leads the first line, and the
 * crumbs follow it, each on one line with the separator before it. A crumb that does not fit beside the ones before it
 * starts the next line whole, and only a crumb wider than the row on its own ends in an ellipsis. Back and every crumb
 * but the last are tappable; the last crumb is the page itself. A null [onBack] draws no Back. A non-empty [host] draws
 * its [HostLabel] after the crumbs, and an empty one draws none; its label carries the words [presence] gives at
 * [nowSeconds], an offline host's offline words and when it was last heard among them.
 * Under them, [actions] wrap onto as many lines as they need.
 */
@Composable
fun TitleRow(
    crumbs: List<Crumb>,
    onBack: (() -> Unit)?,
    host: String = "",
    presence: HostPresence? = null,
    nowSeconds: Long = 0L,
    actions: @Composable RowScope.() -> Unit = {},
) {
    val last = crumbs.lastIndex
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .stationEdge()
            .padding(horizontal = OrreryTokens.Space.eight, vertical = OrreryTokens.Space.four),
    ) {
        Row(modifier = Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            if (onBack != null) {
                TextButton(
                    onClick = onBack,
                    contentPadding = CRUMB_PADDING,
                    modifier = Modifier.width(BACK_WIDTH).testTag("title-back"),
                ) {
                    Text("‹")
                }
            }
            FlowRow(
                modifier = Modifier.weight(1f),
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                itemVerticalAlignment = Alignment.CenterVertically,
            ) {
                crumbs.forEachIndexed { index, crumb ->
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        if (index > 0) {
                            Text("›", modifier = Modifier.padding(end = OrreryTokens.Space.four))
                        }
                        // The separator keeps its width; a crumb wider than the row gives way and ends in an ellipsis.
                        val room = Modifier.weight(1f, fill = false).testTag("crumb:$index")
                        if (index == last) {
                            Text(crumb.label, style = vadaTitle, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = room)
                        } else {
                            TextButton(
                                onClick = { crumb.onGo?.invoke() },
                                contentPadding = CRUMB_PADDING,
                                modifier = room,
                            ) {
                                Text(crumb.label, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
                if (host.isNotEmpty()) HostLabel(name = host, presence = presence, nowSeconds = nowSeconds)
            }
        }
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            actions()
        }
    }
}
