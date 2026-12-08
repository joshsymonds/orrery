package io.github.joshsymonds.orrery.magnum.arrange

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag

/** The arrange's entry point: a placeholder until the arrange's epic draws the clusters and their moves. */
@Composable
fun ArrangeEntry() {
    Text("Magnum arrange", modifier = Modifier.testTag("magnum-arrange"))
}
