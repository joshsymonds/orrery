package io.github.joshsymonds.vada.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import io.github.joshsymonds.vada.api.Pane
import io.github.joshsymonds.vada.ui.theme.VadaTokens as T

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun GoalSheet(pane: Pane, pending: Boolean, issue: String?, onAction: (String) -> Unit, onClose: () -> Unit) {
    var expanded by remember { mutableStateOf(false) }
    ModalBottomSheet(
        onDismissRequest = onClose,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        containerColor = T.Surface.page,
    ) {
        MobileSheetTitle(pane.goalSummary.substringBefore('\n', "Goal"), "goal-title", onClose = onClose)
        Column(
            Modifier.fillMaxWidth().weight(1f, fill = false).verticalScroll(rememberScrollState())
                .padding(horizontal = T.Space.sixteen, vertical = T.Space.eight),
            verticalArrangement = Arrangement.spacedBy(T.Space.eight),
        ) {
            Text(pane.goalSummary.substringAfter('\n'), style = T.Type.body, color = T.Ink.one)
            if (pane.goalHistory.isNotEmpty()) {
                TextButton(onClick = { expanded = !expanded }) {
                    Text(if (expanded) "Hide history" else "Recent history")
                }
                if (expanded) pane.goalHistory.forEach { Text(it, style = T.Type.small, color = T.Ink.two) }
            }
        }
        if (issue != null) Text(issue, Modifier.padding(horizontal = T.Space.sixteen), color = T.Role.bad)
        if (pane.goalActions.isNotEmpty()) {
            Row(Modifier.fillMaxWidth().padding(horizontal = T.Space.eight), horizontalArrangement = Arrangement.End) {
                pane.goalActions.forEach { action ->
                    TextButton(enabled = !pending, onClick = { onAction(action) }) {
                        if (action == "cancel") Text("Cancel goal", color = T.Role.bad)
                        else Text(action.replaceFirstChar { it.uppercase() })
                    }
                }
            }
        }
    }
}
