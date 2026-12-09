package io.github.joshsymonds.orrery.magnum.cards

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag

/** The cards' entry point: a placeholder until the cards' epic draws a piece's card. */
@Composable
fun CardsEntry() {
    Text("Magnum cards", modifier = Modifier.testTag("magnum-cards"))
}
