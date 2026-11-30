package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

/** Semantics key: true on a row or section head that wears an attention mark, something in it waiting on the owner. */
val AttentionKey = SemanticsPropertyKey<Boolean>("Attention")

/** Semantics key: the id kind of an id chip, which is the id's first letter. */
val IdKindKey = SemanticsPropertyKey<String>("IdKind")

/**
 * The rail a record's row stands on (design.css .tr.attn, .tr.pending, .tr.refused): none; attention, for a row an open
 * decision concerns or an addition no one decided; pending, a dashed live rail for a row the Director is writing; refused,
 * the bad rail for a row the checks refused.
 */
enum class RowRail { NONE, ATTENTION, PENDING, REFUSED }

/** Semantics key: the [RowRail] a record's row stands on. */
val RowRailKey = SemanticsPropertyKey<RowRail>("RowRail")

/**
 * A section head of a record page (O.sec in prims.js): its [glyph] and name in its [hue], its [count], and [rest] at its
 * far end. A head with something in it waiting on the owner, [attention], takes the attention hue and carries
 * [AttentionKey].
 */
@Composable
internal fun RecordSectionHead(
    name: String,
    glyph: Glyph,
    hue: Color,
    modifier: Modifier = Modifier,
    count: String = "",
    attention: Boolean = false,
    rest: @Composable (() -> Unit)? = null,
) {
    val ink = if (attention) OrreryTokens.Role.attention else hue
    FlowRow(
        modifier = modifier
            .fillMaxWidth()
            .then(if (attention) Modifier.semantics { set(AttentionKey, true) } else Modifier),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
        itemVerticalAlignment = Alignment.CenterVertically,
    ) {
        GlyphIcon(glyph, ink)
        Text(name.inLabelCase(), style = OrreryTokens.Type.label, color = ink)
        if (count.isNotEmpty()) Text(count, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
        rest?.invoke()
    }
}

/**
 * One row of a record's table as the phone draws it (design.css §11 under 760): a short block, its parts stacked, on the
 * [rail] its state gives it at its leading edge. The node carries the rail as [RowRailKey], and [AttentionKey] on the
 * attention rail.
 */
@Composable
internal fun RecordRow(
    rail: RowRail,
    modifier: Modifier = Modifier,
    content: @Composable ColumnScope.() -> Unit,
) {
    Column(
        modifier = modifier
            .fillMaxWidth()
            .drawBehind { drawRail(rail) }
            .semantics {
                set(RowRailKey, rail)
                if (rail == RowRail.ATTENTION) set(AttentionKey, true)
            }
            .padding(
                start = if (rail == RowRail.NONE) 0.dp else OrreryTokens.Space.twelve,
                top = OrreryTokens.Space.four,
                bottom = OrreryTokens.Space.four,
            ),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        content = content,
    )
}

// The dashes of the pending rail, in rails.
private const val DASH_RAILS = 2f

private fun DrawScope.drawRail(rail: RowRail) {
    val width = OrreryTokens.Size.rail.toPx()
    val x = width / 2f
    when (rail) {
        RowRail.NONE -> Unit
        RowRail.ATTENTION -> drawLine(OrreryTokens.Role.attention, Offset(x, 0f), Offset(x, size.height), width)
        RowRail.REFUSED -> drawLine(OrreryTokens.Role.bad, Offset(x, 0f), Offset(x, size.height), width)
        RowRail.PENDING -> drawLine(
            OrreryTokens.Role.live,
            Offset(x, 0f),
            Offset(x, size.height),
            width,
            cap = StrokeCap.Butt,
            pathEffect = PathEffect.dashPathEffect(floatArrayOf(width * DASH_RAILS, width * DASH_RAILS)),
        )
    }
}
