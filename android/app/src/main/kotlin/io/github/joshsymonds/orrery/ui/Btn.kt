package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** A button's role (round 6's Btn variants): the primary press, a plain one, a quiet one, or one that destroys. */
internal enum class BtnVariant { PRIMARY, PLAIN, QUIET, DANGER }

/**
 * Round 6's Btn on touch, as round 8's pages draw it: [label] with its [glyph] before it, a touch control high, in its
 * [variant]'s colours (components.css .btn: only the primary's label is bold). An [iconOnly] button shows its glyph alone and
 * is named [label] for the reader. A disabled button is drawn in the fourth ink on no ground and does nothing. A primary
 * one carries [PrimaryAction].
 */
@Composable
internal fun Btn(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    variant: BtnVariant = BtnVariant.PLAIN,
    glyph: Glyph? = null,
    iconOnly: Boolean = false,
    enabled: Boolean = true,
) {
    val shape = RoundedCornerShape(OrreryTokens.Radius.two)
    val ink = if (enabled) btnInkOf(variant) else OrreryTokens.Ink.four
    Row(
        modifier = modifier
            .heightIn(min = OrreryTokens.Size.controlTouch)
            .widthIn(min = if (iconOnly) OrreryTokens.Size.controlTouch else OrreryTokens.Space.fortyEight)
            .clip(shape)
            .background(btnFillOf(variant, enabled))
            .then(btnLineOf(variant)?.let { Modifier.border(OrreryTokens.Size.hairline, it, shape) } ?: Modifier)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .semantics(mergeDescendants = true) {
                if (iconOnly) contentDescription = label
                if (variant == BtnVariant.PRIMARY) set(PrimaryAction, true)
            }
            .padding(horizontal = if (iconOnly) OrreryTokens.Space.twelve else OrreryTokens.Space.sixteen),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight, Alignment.CenterHorizontally),
    ) {
        if (glyph != null) GlyphIcon(glyph, ink)
        if (!iconOnly) {
            val weight = if (variant == BtnVariant.PRIMARY) OrreryTokens.Font.Weight.bold else OrreryTokens.Font.Weight.regular
            Text(label, color = ink, style = OrreryTokens.Type.small.copy(fontWeight = weight))
        }
    }
}

private fun btnInkOf(variant: BtnVariant): Color = when (variant) {
    BtnVariant.PRIMARY -> OrreryTokens.Ink.onAccent
    BtnVariant.PLAIN -> OrreryTokens.Ink.one
    BtnVariant.QUIET -> OrreryTokens.Ink.two
    BtnVariant.DANGER -> OrreryTokens.Role.bad
}

private fun btnFillOf(variant: BtnVariant, enabled: Boolean): Color = when {
    !enabled || variant == BtnVariant.QUIET -> Color.Transparent
    variant == BtnVariant.PRIMARY -> OrreryTokens.Role.primary
    variant == BtnVariant.DANGER -> OrreryTokens.Role.badFill
    else -> OrreryTokens.Surface.raised
}

private fun btnLineOf(variant: BtnVariant): Color? = when (variant) {
    BtnVariant.PRIMARY, BtnVariant.QUIET -> null
    BtnVariant.PLAIN -> OrreryTokens.Line.firm
    BtnVariant.DANGER -> OrreryTokens.Role.badLine
}
