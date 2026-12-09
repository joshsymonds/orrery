package io.github.joshsymonds.orrery.magnum.field

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag

/** The field's entry point: a placeholder until the field's epic draws the field. */
@Composable
fun FieldEntry() {
    Text("Magnum field", modifier = Modifier.testTag("magnum-field"))
}
