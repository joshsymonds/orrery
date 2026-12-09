package io.github.joshsymonds.orrery.magnum.ask

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag

/** The Ask's entry point: a placeholder until the Ask's epic draws an Ask. */
@Composable
fun AskEntry() {
    Text("Magnum ask", modifier = Modifier.testTag("magnum-ask"))
}
