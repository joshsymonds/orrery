package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** Semantics key: the dots a design's face draws, in order, read by tests from the face's node. */
internal val DesignDotsKey = SemanticsPropertyKey<List<DotTone>>("DesignDots")

/** Semantics key: the tone a contract's doc face is drawn in, read by tests from the doc's node. */
internal val ContractToneKey = SemanticsPropertyKey<ContractTone>("ContractTone")

// How many dots a face draws at most: three rows of three.
private const val FACE_DOTS = 9

// The grid's columns for [count] dots: one for one dot, two for up to four, three past that (design.js designFace).
private fun columnsOf(count: Int): Int = when {
    count == 1 -> 1
    count <= 4 -> 2
    else -> 3
}

/**
 * A design's face, as round 8 draws it wherever a design is named by its face (D9, design.js designFace): a grid of one
 * dot per contract, each in its contract's tone, three to a row at most and nine at most, or the design's icon while it
 * has no contract. A draft or set-aside contract's dot is hollow in ink 4; one waiting its turn is ink 4. The face is
 * decoration beside the design's name: it carries its dots as [DesignDotsKey] and says nothing to the reader.
 */
@Composable
internal fun DesignFace(dots: List<DotTone>, modifier: Modifier = Modifier) {
    if (dots.isEmpty()) {
        GlyphIcon(Glyph.DESIGN, OrreryTokens.Ink.one, modifier.testTag("design-face").semantics { set(DesignDotsKey, dots) })
        return
    }
    val shown = dots.take(FACE_DOTS)
    Column(
        modifier = modifier.testTag("design-face").semantics { set(DesignDotsKey, shown) },
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        shown.chunked(columnsOf(shown.size)).forEach { row ->
            Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
                row.forEach { tone -> Dot(tone) }
            }
        }
    }
}

@Composable
private fun Dot(tone: DotTone) {
    val dot = Modifier.size(OrreryTokens.Space.eight)
    if (tone == DotTone.DRAFT) {
        Box(dot.border(OrreryTokens.Size.hairline, OrreryTokens.Ink.four, CircleShape))
    } else {
        Box(dot.background(dotColourOf(tone), CircleShape))
    }
}

private fun dotColourOf(tone: DotTone): Color = when (tone) {
    DotTone.ATTENTION -> OrreryTokens.Role.attention
    DotTone.LIVE -> OrreryTokens.Role.live
    DotTone.ENGINE -> OrreryTokens.Role.engine
    DotTone.OK -> OrreryTokens.Role.ok
    DotTone.DRAFT, DotTone.QUIET -> OrreryTokens.Ink.four
}

/**
 * A contract's doc, as round 8 faces a contract in a work link and on the sheet's head (contract.js cmark2): the doc icon
 * in its [tone]'s colour, tagged by the contract's [key] and carrying its tone as [ContractToneKey].
 */
@Composable
internal fun ContractDoc(key: String, tone: ContractTone, modifier: Modifier = Modifier) {
    GlyphIcon(
        Glyph.DOC,
        contractColourOf(tone),
        modifier.testTag("doc:$key").semantics { set(ContractToneKey, tone) },
    )
}

/** The colour a contract's doc takes in [tone]: attention, live, bad, ok, or ink 4 once set aside. */
internal fun contractColourOf(tone: ContractTone): Color = when (tone) {
    ContractTone.ATTENTION -> OrreryTokens.Role.attention
    ContractTone.LIVE -> OrreryTokens.Role.live
    ContractTone.BAD -> OrreryTokens.Role.bad
    ContractTone.OK -> OrreryTokens.Role.ok
    ContractTone.ASIDE -> OrreryTokens.Ink.four
}
