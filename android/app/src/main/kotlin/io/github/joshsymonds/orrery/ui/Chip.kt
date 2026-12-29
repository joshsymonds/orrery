package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.ui.theme.VadaTokens

/** A state's tone: Neutral is plain, the others take their role's colours. */
enum class ChipTone { Neutral, Ok, Bad, Attention, Live, Engine, New }

/** Semantics key: the tone of a [Chip], on its node. */
val ChipToneKey = SemanticsPropertyKey<ChipTone>("ChipTone")

/**
 * A state as a small rounded label: its text in the tone's colour, on the tone's fill with its line. The chip is one node
 * that holds its words and carries its tone.
 */
@Composable
fun Chip(text: String, tone: ChipTone, modifier: Modifier = Modifier) {
    val shape = RoundedCornerShape(VadaTokens.Radius.round)
    Text(
        text,
        modifier = modifier
            .clip(shape)
            .border(VadaTokens.Size.hairline, chipLine(tone), shape)
            .background(chipFill(tone))
            .padding(horizontal = VadaTokens.Space.eight)
            .semantics { set(ChipToneKey, tone) },
        color = chipInk(tone),
        style = VadaTokens.Type.small,
    )
}

private fun chipInk(tone: ChipTone): Color = when (tone) {
    ChipTone.Neutral -> VadaTokens.Ink.two
    ChipTone.Ok -> VadaTokens.Role.ok
    ChipTone.Bad -> VadaTokens.Role.bad
    ChipTone.Attention -> VadaTokens.Role.attention
    ChipTone.Live -> VadaTokens.Role.live
    ChipTone.Engine -> VadaTokens.Role.engine
    ChipTone.New -> VadaTokens.Role.new
}

private fun chipFill(tone: ChipTone): Color = when (tone) {
    ChipTone.Neutral -> VadaTokens.Surface.raised
    ChipTone.Ok -> VadaTokens.Role.okFill
    ChipTone.Bad -> VadaTokens.Role.badFill
    ChipTone.Attention -> VadaTokens.Role.attentionFill
    ChipTone.Live -> VadaTokens.Role.liveFill
    ChipTone.Engine -> VadaTokens.Role.engineFill
    ChipTone.New -> VadaTokens.Role.newFill
}

private fun chipLine(tone: ChipTone): Color = when (tone) {
    ChipTone.Neutral -> VadaTokens.Line.firm
    ChipTone.Ok -> VadaTokens.Role.okLine
    ChipTone.Bad -> VadaTokens.Role.badLine
    ChipTone.Attention -> VadaTokens.Role.attentionLine
    ChipTone.Live -> VadaTokens.Role.liveLine
    ChipTone.Engine -> VadaTokens.Role.engineLine
    ChipTone.New -> VadaTokens.Role.newLine
}
