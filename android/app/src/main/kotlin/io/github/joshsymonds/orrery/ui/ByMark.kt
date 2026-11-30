package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** The words of a mark's head: "Accepted by you · 15:04 · in the conversation", each part left out when it is empty. */
internal fun byMarkHead(mark: ByMark): String {
    val who = if (mark.who == Who.DIRECTOR) "the Director" else "you"
    return listOf("${mark.verb} by $who", mark.at, mark.where).filter { it.isNotEmpty() }.joinToString(" · ")
}

/** The words under a mark's head: yours quoted, the Director's as it gave them, nothing when there are none. */
internal fun byMarkWords(mark: ByMark): String = when {
    mark.words.isEmpty() -> ""
    mark.who == Who.DIRECTOR -> mark.words
    else -> "“${mark.words}”"
}

/**
 * Who made a change of a contract, as round 8 draws it (O.by in design.js): yours quiet with the person mark, the
 * Director's in the engine's colour with the agent mark, since a decision made for the owner is the thing to look for; then
 * the words. The node carries the maker as [MakerKey], "you" or "director".
 */
@Composable
internal fun ByMarkLine(mark: ByMark, modifier: Modifier = Modifier) {
    val director = mark.who == Who.DIRECTOR
    val ink = if (director) OrreryTokens.Role.engine else OrreryTokens.Ink.two
    Column(
        modifier = modifier.semantics(mergeDescendants = true) { maker = if (director) "director" else "you" },
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        ) {
            GlyphIcon(if (director) Glyph.AGENT else Glyph.PERSON, ink)
            Text(byMarkHead(mark), style = OrreryTokens.Type.small, color = ink)
        }
        val words = byMarkWords(mark)
        if (words.isNotEmpty()) {
            Text(words, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
        }
    }
}
