package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** Semantics key: the id kind of an id chip, which is the id's first letter. */
val IdKindKey = SemanticsPropertyKey<String>("IdKind")

/**
 * Round 8's IdChip: a row's short id (R4, F2, P1, A1, Q3) in bold small type on a square-cornered fill, coloured by its
 * kind, the id's first letter, as components.css and design.css colour `.idc` (O.idc in prims.js). An id of another kind
 * is plain. The node is tagged "idc:" and the id, and carries its kind as [IdKindKey].
 */
@Composable
internal fun IdChip(id: String, modifier: Modifier = Modifier) {
    val (ink, fill) = idColoursOf(id.take(1))
    Text(
        id,
        modifier = modifier
            .testTag("idc:$id")
            .semantics { set(IdKindKey, id.take(1)) }
            .background(fill, RoundedCornerShape(OrreryTokens.Radius.one))
            .padding(horizontal = OrreryTokens.Space.four),
        color = ink,
        style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
        maxLines = 1,
    )
}

// idColoursOf is the ink and fill of an id of [kind]: requirements in series 4, failures 3, premises 1, additions 2 and
// questions 5; any other id in the second ink on the raised surface.
private fun idColoursOf(kind: String): Pair<Color, Color> = when (kind) {
    "R" -> OrreryTokens.Series.four to OrreryTokens.Series.fourFill
    "F" -> OrreryTokens.Series.three to OrreryTokens.Series.threeFill
    "P" -> OrreryTokens.Series.one to OrreryTokens.Series.oneFill
    "A" -> OrreryTokens.Series.two to OrreryTokens.Series.twoFill
    "Q" -> OrreryTokens.Series.five to OrreryTokens.Series.fiveFill
    else -> OrreryTokens.Ink.two to OrreryTokens.Surface.raised
}
