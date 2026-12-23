package io.github.joshsymonds.orrery.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import io.github.joshsymonds.orrery.api.LlmAccount
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** The confirm sheet's root node: the scrim and the sheet over the inbox, which Use opens. */
internal const val USAGE_CONFIRM_TAG = "usage-confirm"

/** The confirm sheet's Cancel, which dismisses it. */
internal const val USAGE_CONFIRM_CANCEL_TAG = "usage-confirm-cancel"

/** The confirm sheet's Make default button, which makes the target the default account. */
internal const val USAGE_CONFIRM_DEFAULT_TAG = "usage-confirm-default"

/** The line a refused Use leaves in the sheet. */
internal const val USAGE_CONFIRM_REFUSAL_TAG = "usage-confirm-refusal"

/**
 * The confirm sheet Use opens: a scrim over the inbox, and the sheet on the side's ground under its grab bar. It asks
 * "Make <target> the default?", and says that directories without a pin send their requests from the target. [refusal]
 * is what a Use that did not land said, shown under those lines. Cancel, a tap on the scrim and the back gesture call
 * [onCancel]; Make default calls [onMakeDefault].
 */
@Composable
internal fun UsageConfirmSheet(
    target: LlmAccount,
    refusal: String?,
    onCancel: () -> Unit,
    onMakeDefault: () -> Unit,
    modifier: Modifier = Modifier,
    clear: Boolean = false,
    saving: Boolean = false,
) {
    val name = target.name
    BackHandler(onBack = onCancel)
    Column(modifier = modifier.fillMaxSize().testTag(USAGE_CONFIRM_TAG)) {
        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .background(Color.Black.copy(alpha = OrreryTokens.Alpha.scrim))
                .clickable(onClick = onCancel),
        )
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .background(
                    OrreryTokens.Surface.overlay,
                    RoundedCornerShape(topStart = OrreryTokens.Radius.three, topEnd = OrreryTokens.Radius.three),
                )
                .padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.sixteen),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            Box(
                modifier = Modifier
                    .align(Alignment.CenterHorizontally)
                    .size(OrreryTokens.Size.controlDesk, OrreryTokens.Size.meterBarHeight)
                    .clip(CircleShape)
                    .background(OrreryTokens.Line.firm),
            )
            Text(if (clear) "Clear the default account?" else "Make $name the default?", style = OrreryTokens.Type.title, color = OrreryTokens.Ink.one)
            Text(
                if (clear) "$name will stay in Orrery. Unpinned directories will use your own login. You can then remove $name."
                else "Directories without a pin send their requests from $name.",
                style = OrreryTokens.Type.body,
                color = OrreryTokens.Ink.two,
            )
            refusal?.let { line ->
                Text(
                    line,
                    style = OrreryTokens.Type.small,
                    color = OrreryTokens.Role.attention,
                    modifier = Modifier.testTag(USAGE_CONFIRM_REFUSAL_TAG),
                )
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.End,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                TextButton(onClick = onCancel, enabled = !saving, modifier = Modifier.testTag(USAGE_CONFIRM_CANCEL_TAG)) {
                    Text("Cancel")
                }
                Button(onClick = onMakeDefault, enabled = !saving, modifier = Modifier.testTag(USAGE_CONFIRM_DEFAULT_TAG)) {
                    Text(if (clear) "Clear default" else "Make default")
                }
            }
        }
    }
}
