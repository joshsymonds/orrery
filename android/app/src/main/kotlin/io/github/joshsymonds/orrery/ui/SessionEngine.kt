package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

internal enum class HarnessChoice(val id: String, val label: String) {
    DEFAULT("", "Default"),
    CLAUDE("claude", "Claude Code"),
    CODEX("codex", "Codex"),
    ANTIGRAVITY("antigravity", "Google Antigravity"),
    MUSE("muse", "Meta Muse Code"),
}

/** Only the starter offers a default. Show what the stream reports. */
internal fun engineLabel(pane: Pane?): String {
    val harness = pane?.harness.orEmpty()
    val model = pane?.model.orEmpty()
    val name = HarnessChoice.entries.find { it.id == harness && it != HarnessChoice.DEFAULT }?.label ?: harness
    return listOf(name, model).filter { it.isNotEmpty() }.joinToString(" · ")
}

@Composable
internal fun EngineLine(text: String) {
    if (text.isNotEmpty()) {
        Text(
            text,
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.two,
            modifier = Modifier.padding(horizontal = OrreryTokens.Space.twelve, vertical = OrreryTokens.Space.four),
        )
    }
}
