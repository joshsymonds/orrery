package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/**
 * The rail a row of the phone's table draws at its left (design.css `.tr.attn`, `.tr.pending`, `.tr.refused`, the
 * finding's and the settled question's rails): none; attention for a row that waits on the owner; a dashed live rail for
 * one being written; bad for one the checks refused; the engine's for one the Director decided; ok for one settled; and
 * yours for words the owner said.
 */
internal enum class Rail { NONE, ATTENTION, LIVE_DASHED, BAD, ENGINE, OK, YOU }

/** Semantics key: the rail a [RailRow] draws, on its node. */
internal val RailKey = SemanticsPropertyKey<Rail>("Rail")

/** Semantics key: true on a [RailRow] that is lit, the one row of its table that is open. */
internal val RailLitKey = SemanticsPropertyKey<Boolean>("RailLit")

// The dash and gap of the live rail of a row being written.
private const val DASH_ON = 6f
private const val DASH_OFF = 4f

/**
 * The phone's table row (design.css §11 under 760): a short block on its [rail], its parts stacked in [content], so a
 * row's state pill takes a line of its own under it. A [lit] row is the open one of its table, on the raised ground. With
 * [onClick] the whole block is one press. The node carries [RailKey] and [RailLitKey].
 */
@Composable
internal fun RailRow(
    rail: Rail,
    modifier: Modifier = Modifier,
    lit: Boolean = false,
    onClick: (() -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    val color = railColorOf(rail)
    val pressed = if (onClick == null) {
        Modifier
    } else {
        Modifier.heightIn(min = OrreryTokens.Size.controlTouch).clickable(role = Role.Button, onClick = onClick)
    }
    Column(
        modifier = modifier
            .fillMaxWidth()
            .semantics {
                set(RailKey, rail)
                set(RailLitKey, lit)
            }
            .then(pressed)
            .then(if (lit) Modifier.background(OrreryTokens.Surface.raised) else Modifier)
            .drawBehind {
                if (color != null) {
                    val width = OrreryTokens.Size.rail.toPx()
                    val dash = if (rail == Rail.LIVE_DASHED) PathEffect.dashPathEffect(floatArrayOf(DASH_ON * density, DASH_OFF * density)) else null
                    drawLine(color, Offset(width / 2, 0f), Offset(width / 2, size.height), width, pathEffect = dash)
                }
            }
            .padding(start = OrreryTokens.Space.twelve, top = OrreryTokens.Space.eight, bottom = OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        content = content,
    )
}

// railColorOf is the colour a rail is drawn in, or null for a row with none.
private fun railColorOf(rail: Rail): Color? = when (rail) {
    Rail.NONE -> null
    Rail.ATTENTION -> OrreryTokens.Role.attention
    Rail.LIVE_DASHED -> OrreryTokens.Role.live
    Rail.BAD -> OrreryTokens.Role.bad
    Rail.ENGINE -> OrreryTokens.Role.engine
    Rail.OK -> OrreryTokens.Role.ok
    Rail.YOU -> OrreryTokens.Role.you
}
