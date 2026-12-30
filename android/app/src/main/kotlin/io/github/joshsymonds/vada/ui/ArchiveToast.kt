package io.github.joshsymonds.vada.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.platform.testTag
import io.github.joshsymonds.vada.api.CallResult
import io.github.joshsymonds.vada.api.Pane
import io.github.joshsymonds.vada.api.VadaClient
import io.github.joshsymonds.vada.ui.theme.VadaTokens
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException

/** The line under the toast when Undo's call does not answer. */
private const val UNDO_NO_ANSWER = "Could not bring it back: the server did not answer."

/** The line under the toast when Undo's call is refused. */
private const val UNDO_REFUSED = "Could not bring it back: the server refused it."

/**
 * One archive the toast is for: the row's title, the kind and id Control.Unarchive names the row by, and the [key] the row
 * is drawn by, which Undo hands back to the page that keeps the moves ("" when the row has none). Each archive is told
 * apart by identity, so an Undo ends only the toast it was taken from.
 */
internal class ArchivedRow(val title: String, val kind: String, val id: String, val key: String)

/**
 * The toast's state: the archive the foot shows, null when none shows, and the line a failed Undo left under it. A
 * [archived] replaces both, so one archive's failure never carries over to another. An answer that moved rows shows nothing
 * here: the moved rows are marked in the list, and nothing is drawn over the page.
 */
class ArchiveToastState internal constructor(private val onArchived: (Pane) -> Unit = {}) {
    internal var shown by mutableStateOf<ArchivedRow?>(null)
    internal var failure by mutableStateOf<String?>(null)

    /** Called only after Control.Archive succeeds. Keep the original target for Undo. */
    internal fun archived(pane: Pane, kind: String, id: String, title: String = pane.label.ifEmpty { pane.command }, key: String = "") {
        onArchived(pane)
        shown = ArchivedRow(title, kind, id, key)
        failure = null
    }

    /** Takes [entry] away when it still shows: its Undo landed. */
    internal fun ended(entry: ArchivedRow) {
        if (shown === entry) {
            shown = null
            failure = null
        }
    }

    /** Shows [line] under the entry when it still shows [entry], an Undo that did not go through. */
    internal fun failed(entry: ArchivedRow, line: String) {
        if (shown === entry) failure = line
    }
}

// The workspace hands Undo to the screen selected after closing the archived tab.
internal val LocalArchiveToast = compositionLocalOf<ArchiveToastState?> { null }

@Composable
internal fun rememberArchiveToast(vararg keys: Any?) =
    LocalArchiveToast.current ?: remember(*keys) { ArchiveToastState() }

/**
 * The toast an archive from a row's sheet shows: one line, `Archived “<title>”.`, and Undo at its end. Undo makes
 * Control.Unarchive for the archived row. A landed Undo ends the toast, hands the row's key to [onRowsBack] and runs
 * [onUndone], which reads the list again so the row returns. An Undo that does not land keeps the toast and its Undo, and
 * says why under the line.
 *
 * Nothing ends the toast on a timer: it stays until an Undo lands, another archive replaces it, or the page that shows it
 * is left.
 */
@Composable
internal fun ArchiveToast(
    state: ArchiveToastState,
    client: VadaClient,
    onUndone: () -> Unit,
    modifier: Modifier = Modifier,
    onRowsBack: (keys: List<String>) -> Unit = {},
) {
    val scope = rememberCoroutineScope()
    val shown = state.shown ?: return
    val failure = state.failure
    ArchiveLine(shown, failure, state, client, scope, onUndone, onRowsBack, modifier)
}

/** The archive toast's line: `Archived “<title>”.` and Undo, with the failure of an Undo under it. */
@Composable
private fun ArchiveLine(
    shown: ArchivedRow,
    failure: String?,
    state: ArchiveToastState,
    client: VadaClient,
    scope: CoroutineScope,
    onUndone: () -> Unit,
    onRowsBack: (keys: List<String>) -> Unit,
    modifier: Modifier,
) {
    ToastFrame(tag = "archive-toast", modifier = modifier) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(
                "Archived “${shown.title}”.",
                style = VadaTokens.Type.small,
                color = VadaTokens.Ink.one,
                modifier = Modifier.weight(1f).testTag("archive-toast-line"),
            )
            TextButton(
                onClick = {
                    scope.launch {
                        val line = withContext(Dispatchers.IO) { unarchiveLineOf(client, shown.kind, shown.id) }
                        if (line == null) {
                            state.ended(shown)
                            onRowsBack(listOf(shown.key))
                            onUndone()
                        } else {
                            state.failed(shown, line)
                        }
                    }
                },
                modifier = Modifier.testTag("archive-toast-undo"),
            ) {
                Text("Undo")
            }
        }
        failure?.let { line ->
            FailureLine(line, tag = "archive-toast-failed")
        }
    }
}

/** The frame the toast draws in: the card at the foot, tagged [tag], with its content in a column. */
@Composable
private fun ToastFrame(tag: String, modifier: Modifier, content: @Composable ColumnScope.() -> Unit) {
    val shape = RoundedCornerShape(VadaTokens.Radius.two)
    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(start = VadaTokens.Space.sixteen, end = VadaTokens.Space.sixteen, bottom = VadaTokens.Space.sixteen)
            .testTag(tag)
            .shadow(
                elevation = VadaTokens.Elevation.Overlay.y,
                shape = shape,
                ambientColor = VadaTokens.Elevation.Overlay.color.copy(alpha = VadaTokens.Elevation.Overlay.alpha),
                spotColor = VadaTokens.Elevation.Overlay.color.copy(alpha = VadaTokens.Elevation.Overlay.alpha),
            )
            .background(VadaTokens.Surface.pressed, shape)
            .padding(horizontal = VadaTokens.Space.sixteen, vertical = VadaTokens.Space.twelve),
        verticalArrangement = Arrangement.spacedBy(VadaTokens.Space.four),
        content = content,
    )
}

/** The line a failed Undo leaves under the toast's line, in the attention role. */
@Composable
private fun FailureLine(line: String, tag: String) {
    Text(
        line,
        style = VadaTokens.Type.small,
        color = VadaTokens.Role.attention,
        modifier = Modifier.testTag(tag),
    )
}

/**
 * Makes Control.Unarchive for the row of [kind] named [id] on the calling thread. Null when it landed; otherwise the line
 * the toast shows under its line.
 */
private fun unarchiveLineOf(client: VadaClient, kind: String, id: String): String? = try {
    when (client.unarchive(kind, id)) {
        CallResult.Landed -> null
        is CallResult.Refused -> UNDO_REFUSED
    }
} catch (error: IOException) {
    UNDO_NO_ANSWER
}
