package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** The three makers round 8 names, as [whoOf] words them: the owner, the Director and orreryd. */
internal const val WHO_YOU = "you"
internal const val WHO_DIRECTOR = "director"
internal const val WHO_ORRERYD = "orreryd"

/** A maker's name as round 8 gives it (MAKER in design.js): you, the Director, or orreryd. */
internal fun whoNameOf(who: String): String = when (who) {
    WHO_YOU -> "you"
    WHO_DIRECTOR -> "the Director"
    else -> "orreryd"
}

// whoGlyphOf is a maker's icon: you as a person, the Director as the agent's star, orreryd as the gear.
internal fun whoGlyphOf(who: String): Glyph = when (who) {
    WHO_YOU -> Glyph.PERSON
    WHO_DIRECTOR -> Glyph.AGENT
    else -> Glyph.GEAR
}

// whoInkOf is a maker's ink: the Director's in the engine's colour, yours and orreryd's in the second ink, so the names
// form a straight edge and differ by icon.
internal fun whoInkOf(who: String): Color = if (who == WHO_DIRECTOR) OrreryTokens.Role.engine else OrreryTokens.Ink.two

/**
 * Round 8's WhoTag (O.who in design.js; DECISIONS.md F4): one of the three makers as a tag of one shape, its icon and its
 * name in bold, so a column of them lines up. The Director's is in the engine's colour. Its name's node carries the maker
 * as [MakerKey], so a line that merges its parts reads the name with the rest.
 */
@Composable
internal fun WhoTag(who: String, modifier: Modifier = Modifier) {
    val ink = whoInkOf(who)
    Row(
        modifier = modifier,
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        GlyphIcon(whoGlyphOf(who), ink)
        Text(
            whoNameOf(who),
            modifier = Modifier.semantics { maker = who },
            color = ink,
            style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
        )
    }
}

/**
 * The words of a ByMark's first line: "‹Verb› by ‹who›", then when and where, each left out when it is empty (O.by in
 * design.js): "Accepted by you · 15:04 · in the conversation".
 */
internal fun byLineOf(who: String, verb: String, at: String = "", where: String = ""): String =
    listOf(if (verb.isEmpty()) whoNameOf(who) else "$verb by ${whoNameOf(who)}", at, where)
        .filter { it.isNotEmpty() }
        .joinToString(" · ")

/** A ByMark's words under its line: the owner's quoted, the Director's and orreryd's as they were given. */
internal fun byWordsOf(who: String, words: String): String = if (words.isEmpty() || who != WHO_YOU) words else "“$words”"

/**
 * Round 8's ByMark (O.by in design.js): who made a decision, with its icon, "‹Verb› by ‹who› · ‹time›", and under it the
 * [words]: the owner's quoted, the Director's reason as it gave it. The Director's mark is in the engine's colour, since a
 * decision made for the owner is the thing to look for. The node carries the maker as [MakerKey].
 */
@Composable
internal fun ByMark(
    who: String,
    verb: String,
    modifier: Modifier = Modifier,
    at: String = "",
    where: String = "",
    words: String = "",
) {
    val ink = whoInkOf(who)
    Column(
        modifier = modifier.semantics(mergeDescendants = true) { maker = who },
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
            GlyphIcon(whoGlyphOf(who), ink)
            Text(byLineOf(who, verb, at, where), color = ink, style = OrreryTokens.Type.small)
        }
        if (words.isNotEmpty()) {
            Text(byWordsOf(who, words), color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small)
        }
    }
}
