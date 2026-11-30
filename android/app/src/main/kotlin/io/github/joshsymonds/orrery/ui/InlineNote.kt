package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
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

/**
 * A line of small text in the tone's colour, for a note under a control or a section. With [icon], an ok note leads with a
 * check and an error with the warn mark, as round 8's notes do inside a page or a bar (O.inote in prims.js, .inote in
 * components.css); the note is then one node that merges its text, carrying its tone. A quiet note has no icon.
 */
@Composable
fun InlineNote(text: String, tone: NoteTone, modifier: Modifier = Modifier, icon: Boolean = false) {
    val glyph = when {
        !icon -> null
        tone == NoteTone.Ok -> Glyph.CHECK
        tone == NoteTone.Error -> Glyph.WARN
        else -> null
    }
    if (glyph != null) {
        Row(
            modifier = modifier.semantics(mergeDescendants = true) { set(NoteToneKey, tone) },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            GlyphIcon(glyph, noteColor(tone))
            Text(text, color = noteColor(tone), style = OrreryTokens.Type.small)
        }
        return
    }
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

