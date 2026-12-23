package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import io.github.joshsymonds.orrery.api.CallResult
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException

/** The line under a sheet's head when Panes.MarkSeen or Control.Seen does not go through. */
private const val MARK_SEEN_FAILED = "could not mark seen"

/** The line under a sheet's head when Panes.Rename or Control.Rename does not go through. */
private const val RENAME_FAILED = "could not rename"

/** The line under a sheet's head when Control.Archive or Control.Unarchive does not go through. */
private const val ARCHIVE_FAILED = "could not change archive"

/** The words Rename is offered under, and the label of the field it opens. */
private const val RENAME_OFFER = "Rename"
private const val RENAME_FIELD_LABEL = "Title"

/** What a row's sheet offers, each with the words it shows. */
internal enum class SheetItem(val label: String) {
    MARK_SEEN("Mark seen"),
    ARCHIVE("Archive"),
    UNARCHIVE("Unarchive"),
}

/**
 * The items [pane]'s sheet offers, in order. Mark seen is offered for an unseen conversation. Archive, or Unarchive for
 * an archived one, is offered for a headless session and a tmux pane with an orrery_id, the id it archives by.
 */
internal fun sheetItemsOf(pane: Pane): List<SheetItem> = buildList {
    if (pane.unread()) add(SheetItem.MARK_SEEN)
    if (pane.headless || pane.orreryId.isNotEmpty()) add(archiveItemOf(pane.archived))
}

private fun archiveItemOf(archived: Boolean): SheetItem = if (archived) SheetItem.UNARCHIVE else SheetItem.ARCHIVE

/**
 * Whether [pane]'s sheet offers Rename: it is a headless session, or a tmux pane with an orrery_id, the id it is renamed
 * by. Rename is not one of [sheetItemsOf]'s items: it opens a field rather than making a call, so the sheet offers it
 * beside them.
 */
internal fun renamable(pane: Pane): Boolean = pane.headless || pane.orreryId.isNotEmpty()

/**
 * The sheet a long press on the inbox opens: [pane]'s title, a line under it when a call did not go through, and the
 * items [sheetItemsOf] offers. An item makes its call with the pane's own kind and id, then runs [onLanded], which reads
 * the tree again. A landed archive first runs [onArchived] with the row's title and the kind and id it was archived by.
 * A call that does not land keeps the sheet open with its line. A [renamable] pane offers Rename, which
 * opens a field holding the row's title; Save makes the rename, and a landed one runs [onRenamed] with the title saved.
 * A refused or unanswered rename keeps the field open with its line. [onClose] dismisses the sheet.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun InboxSheet(
    pane: Pane,
    client: OrreryClient,
    onArchived: (title: String, kind: String, id: String) -> Unit,
    onLanded: () -> Unit,
    onRenamed: (title: String) -> Unit = {},
    onClose: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    var failure by remember { mutableStateOf<String?>(null) }
    var renaming by remember { mutableStateOf(false) }
    val title = inboxTitleOf(pane)
    val renames = renamable(pane)
    ModalBottomSheet(onDismissRequest = onClose) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            Text(title, style = OrreryTokens.Type.title, modifier = Modifier.testTag("sheet-title"))
            failure?.let { line ->
                Text(line, style = OrreryTokens.Type.small, color = OrreryTokens.Role.attention, modifier = Modifier.testTag("sheet-failed"))
            }
            if (renames && renaming) {
                RenameField(
                    current = title,
                    onSave = { renamed ->
                        scope.launch {
                            val failed = withContext(Dispatchers.IO) { renameCallOf(client, pane, renamed) }
                            if (failed == null) {
                                onRenamed(renamed)
                            } else {
                                failure = failed
                            }
                        }
                    },
                    onCancel = {
                        failure = null
                        renaming = false
                    },
                )
            } else {
                for (item in sheetItemsOf(pane)) {
                    TextButton(
                        onClick = {
                            scope.launch {
                                val failed = withContext(Dispatchers.IO) { sendOf(client, pane, item) }
                                if (failed == null) {
                                    if (item == SheetItem.ARCHIVE) {
                                        val (kind, id) = archiveTargetOf(pane)
                                        onArchived(title, kind, id)
                                    }
                                    onLanded()
                                } else {
                                    failure = failed
                                }
                            }
                        },
                        modifier = Modifier.fillMaxWidth().testTag("sheet:${item.name}"),
                    ) {
                        Text(item.label)
                    }
                }
                if (renames) {
                    TextButton(
                        onClick = {
                            failure = null
                            renaming = true
                        },
                        modifier = Modifier.fillMaxWidth().testTag("sheet:RENAME"),
                    ) {
                        Text(RENAME_OFFER)
                    }
                }
            }
        }
    }
}

/**
 * The field Rename opens, holding [current]: Save is off while the title is blank, and saves the title trimmed. Save and
 * Cancel are the field's own buttons; [onCancel] returns the sheet to its items.
 */
@Composable
private fun RenameField(current: String, onSave: (String) -> Unit, onCancel: () -> Unit) {
    var draft by remember { mutableStateOf(current) }
    Field(
        value = draft,
        onValueChange = { draft = it },
        label = RENAME_FIELD_LABEL,
        modifier = Modifier.testTag("rename-field"),
        error = draft.isBlank(),
    )
    Row(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        TextButton(onClick = onCancel, modifier = Modifier.testTag("rename-cancel")) {
            Text("Cancel")
        }
        TextButton(
            onClick = { onSave(draft.trim()) },
            enabled = draft.isNotBlank(),
            modifier = Modifier.testTag("rename-save"),
        ) {
            Text("Save")
        }
    }
}

/**
 * Makes [item]'s call for [pane] on the calling thread. Null when it landed; otherwise the line the sheet shows under its
 * head.
 */
private fun sendOf(client: OrreryClient, pane: Pane, item: SheetItem): String? = try {
    when (item) {
        SheetItem.MARK_SEEN -> {
            // A tmux pane is marked seen through the time of its newest change; a headless session by Control.Seen.
            if (pane.headless) client.sessionSeen(pane.id) else client.markSeen(pane.id, pane.host, pane.changed)
            null
        }
        SheetItem.ARCHIVE, SheetItem.UNARCHIVE -> {
            val (kind, id) = archiveTargetOf(pane)
            val result = if (item == SheetItem.ARCHIVE) client.archive(kind, id) else client.unarchive(kind, id)
            when (result) {
                CallResult.Landed -> null
                is CallResult.Refused -> "$ARCHIVE_FAILED: ${result.message}"
            }
        }
    }
} catch (error: IOException) {
    if (item == SheetItem.MARK_SEEN) MARK_SEEN_FAILED else ARCHIVE_FAILED
}

/**
 * Makes the rename of [pane] to [title] on the calling thread: Control.Rename for a headless session, Panes.Rename for a
 * tmux pane. Null when it landed; otherwise the line the sheet shows under its head, with the field still open.
 */
private fun renameCallOf(client: OrreryClient, pane: Pane, title: String): String? = try {
    val result = if (pane.headless) {
        client.renameSession(pane.id, title)
    } else {
        client.renamePane(pane.host, pane.id, title)
    }
    when (result) {
        CallResult.Landed -> null
        is CallResult.Refused -> "$RENAME_FAILED: ${result.message}"
    }
} catch (error: IOException) {
    RENAME_FAILED
}

/** The kind and id an archive names [pane] by: a tmux pane by its orrery_id, a headless session by its id. */
internal fun archiveTargetOf(pane: Pane): Pair<String, String> =
    if (pane.headless) "headless" to pane.id else "session" to pane.orreryId
