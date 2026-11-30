package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

/**
 * Semantics key: whether a section is in attention, which is when something in it waits on the owner. A [PageSectionHead]
 * carries it always; a record page's section carries it, true, while it is in attention.
 */
val AttentionKey = SemanticsPropertyKey<Boolean>("Attention")

/**
 * A section head's hue, as round 8's `.sec[data-hue]` gives it: one of the five series, a role's, or the third ink when
 * none is named.
 */
internal enum class SectionHue(val color: Color) {
    PLAIN(OrreryTokens.Ink.three),
    ONE(OrreryTokens.Series.one),
    TWO(OrreryTokens.Series.two),
    THREE(OrreryTokens.Series.three),
    FOUR(OrreryTokens.Series.four),
    FIVE(OrreryTokens.Series.five),
    LIVE(OrreryTokens.Role.live),
    OK(OrreryTokens.Role.ok),
    ENGINE(OrreryTokens.Role.engine),
    HALT(OrreryTokens.Role.halt),
    REF(OrreryTokens.Role.ref),
}

/**
 * Round 8's section head (O.sec in prims.js): the section's [glyph] and its [title] in label case in its [hue], the count
 * in words beside it ([note], which may carry bold parts), and [rest] at its far right, which draws its own words (the
 * steps' "read this before Accept" is attention's). While [attention] is set the hue is attention's. The node merges its
 * parts and carries [AttentionKey].
 */
@Composable
internal fun PageSectionHead(
    title: String,
    glyph: Glyph?,
    hue: SectionHue,
    modifier: Modifier = Modifier,
    note: AnnotatedString = AnnotatedString(""),
    attention: Boolean = false,
    rest: (@Composable () -> Unit)? = null,
) {
    val color = if (attention) OrreryTokens.Role.attention else hue.color
    Row(
        modifier = modifier.fillMaxWidth().semantics(mergeDescendants = true) { set(AttentionKey, attention) },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        if (glyph != null) GlyphIcon(glyph, color)
        Text(title.inLabelCase(), color = color, style = OrreryTokens.Type.label)
        if (note.isNotEmpty()) {
            Text(
                note,
                modifier = Modifier.weight(1f, fill = rest != null),
                color = OrreryTokens.Ink.three,
                style = OrreryTokens.Type.small,
            )
        }
        rest?.invoke()
    }
}
