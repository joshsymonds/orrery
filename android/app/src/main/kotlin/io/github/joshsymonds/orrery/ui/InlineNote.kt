package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** A note's tone: Quiet is plain, Ok a success, Error a failure. */
enum class NoteTone { Quiet, Ok, Error }

/** Semantics key: the tone of an [InlineNote], on its text node. */
val NoteToneKey = SemanticsPropertyKey<NoteTone>("NoteTone")

/** A line of small text in the tone's colour, for a note under a control or a section. */
@Composable
fun InlineNote(text: String, tone: NoteTone, modifier: Modifier = Modifier) {
    Text(
        text,
        modifier = modifier.semantics { set(NoteToneKey, tone) },
        color = noteColor(tone),
        style = OrreryTokens.Type.small,
    )
}

private fun noteColor(tone: NoteTone): Color = when (tone) {
    NoteTone.Quiet -> OrreryTokens.Ink.three
    NoteTone.Ok -> OrreryTokens.Role.ok
    NoteTone.Error -> OrreryTokens.Role.bad
}

/**
 * A note with its icon, as round 8 draws a note inside a page or a bar: the ok note leads with a check, the error with the
 * warn sign, and a quiet one with none. The note is one node with its words and [NoteToneKey].
 */
@Composable
fun IconNote(text: String, tone: NoteTone, modifier: Modifier = Modifier) {
    val glyph = when (tone) {
        NoteTone.Ok -> Glyph.CHECK
        NoteTone.Error -> Glyph.WARN
        NoteTone.Quiet -> null
    }
    Row(
        modifier = modifier.semantics(mergeDescendants = true) { set(NoteToneKey, tone) },
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalAlignment = Alignment.Top,
    ) {
        if (glyph != null) GlyphIcon(glyph, noteColor(tone), Modifier.padding(top = OrreryTokens.Space.two))
        Text(text, color = noteColor(tone), style = OrreryTokens.Type.small)
    }
}
