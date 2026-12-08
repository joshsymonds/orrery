package io.github.joshsymonds.orrery.magnum.surfaces

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag

/** The surfaces' entry point: a placeholder until the surfaces' epic draws the notification, widget and tile. */
@Composable
fun SurfacesEntry() {
    Text("Magnum surfaces", modifier = Modifier.testTag("magnum-surfaces"))
}
