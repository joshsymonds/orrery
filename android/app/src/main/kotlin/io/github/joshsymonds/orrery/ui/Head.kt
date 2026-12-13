package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import io.github.joshsymonds.orrery.api.ConversationContext
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.StepCallResult
import java.io.IOException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * What the head's More holds past Find (round 8, D7): whether the machine's band is [machineShown] and the [onToggleMachine]
 * that hides or shows it, and the [onArchive] of a conversation the inbox can archive, null for one it cannot.
 */
internal class HeadMenu(
    val machineShown: Boolean,
    val onToggleMachine: () -> Unit,
    val onArchive: (() -> Unit)?,
)

/**
 * The conversation's header on a phone (round 8, D7 and D9). Open, it is the title row and, under it, the machine's band
 * while there is a [machine] and the owner has not hidden it, or while its host is down. Folded (reading or hidden), it is
 * the title row alone: nothing under the title row names what waits on the owner, which reaches him in the chat and on
 * the inbox's row. The host is named once: by the machine's band while that is drawn, and after the project only while
 * it is not. More holds Find, Hide or Show the machine, Archive when [menu] offers it, and Hide the header while the head
 * is open or Show the header while it is folded.
 */
@Composable
internal fun Head(
    dir: String,
    host: String,
    title: String,
    context: ConversationContext?,
    note: String,
    fold: HeadFold,
    onBack: () -> Unit,
    onHide: () -> Unit,
    onShow: () -> Unit,
    modifier: Modifier = Modifier,
    machine: MachineView? = null,
    menu: HeadMenu = HeadMenu(machineShown = true, onToggleMachine = {}, onArchive = null),
    onFind: () -> Unit = {},
    work: List<WorkLink> = emptyList(),
    workLit: String? = null,
    onOpenWork: (WorkLink) -> Unit = {},
    onAllWork: () -> Unit = {},
    usage: Long? = null,
    onUsage: () -> Unit = {},
    presence: HostPresence? = null,
    nowSeconds: Long = 0L,
    engine: String = "",
) {
    var moreOpen by remember { mutableStateOf(false) }
    val open = fold == HeadFold.OPEN
    val band = machine?.takeIf { open && (menu.machineShown || it.down) }
    Column(
        modifier = modifier
            .testTag("head")
            .semantics { stateDescription = fold.name.lowercase() },
    ) {
        HeadTitleRow(
            dir = dir,
            title = title,
            host = if (band == null) host else "",
            presence = presence,
            nowSeconds = nowSeconds,
            context = context,
            note = note,
            onBack = onBack,
            onMore = { moreOpen = true },
            moreOpen = moreOpen,
            onDismissMore = { moreOpen = false },
            onFind = onFind,
            items = headMenuItems(open, menu, onHide, onShow),
            work = work,
            workLit = workLit,
            onOpenWork = onOpenWork,
            onAllWork = onAllWork,
            usage = usage,
            onUsage = onUsage,
        )
        if (open) EngineLine(engine)
        band?.let { MachineBand(it) }
    }
}

/**
 * The kind and id the head's Archive archives [pane] by, as the inbox's sheet archives it, or null while the inbox offers
 * no Archive for it: a tmux pane with no orrery_id, or a conversation already archived.
 */
internal fun headArchiveOf(pane: Pane): Pair<String, String>? {
    val row = SheetRow.Conversation(pane)
    return if (SheetItem.ARCHIVE in sheetItemsOf(row)) archiveTargetOf(row) else null
}

/**
 * The head's Archive for [pane], or null while the inbox offers none for it. Run, it archives the conversation in [scope]:
 * once it landed it shows [toast] for it, with Undo, and clears the note through [onNote]; one that did not land gives
 * [onNote] the words saying why.
 */
internal fun headArchiveOf(
    pane: Pane?,
    client: OrreryClient,
    scope: CoroutineScope,
    toast: ArchiveToastState,
    onNote: (String) -> Unit,
): (() -> Unit)? {
    val shown = pane ?: return null
    val (kind, id) = headArchiveOf(shown) ?: return null
    return {
        scope.launch {
            val failed = archiveFromHead(client, kind, id)
            onNote(failed.orEmpty())
            if (failed == null) toast.show(shown.label.ifEmpty { shown.command }, kind, id)
        }
    }
}

/**
 * Archives the conversation by [kind] and [id] through Epics.Archive, off the main thread: null once it landed, else the
 * note the head shows under its title row, which says why and that nothing changed.
 */
internal suspend fun archiveFromHead(client: OrreryClient, kind: String, id: String): String? {
    val reason = try {
        when (val result = withContext(Dispatchers.IO) { client.archive(kind, id) }) {
            StepCallResult.Landed -> return null
            is StepCallResult.Refused -> result.message
        }
    } catch (error: IOException) {
        "the server did not answer"
    }
    return "Could not archive this conversation: $reason. Nothing changed."
}

/** One item of the head's More past Find: its [label], its [tag], and what it [run]s. */
internal class MenuEntry(val label: String, val tag: String, val run: () -> Unit)

// The items of the head's More past Find, in the web's order: the machine's, Archive when it is offered, then the header's.
private fun headMenuItems(open: Boolean, menu: HeadMenu, onHide: () -> Unit, onShow: () -> Unit): List<MenuEntry> =
    listOfNotNull(
        MenuEntry(
            if (menu.machineShown) "Hide the machine" else "Show the machine",
            "head-menu-machine",
            menu.onToggleMachine,
        ),
        menu.onArchive?.let { MenuEntry("Archive", "head-menu-archive", it) },
        if (open) MenuEntry("Hide the header", "head-menu-hide", onHide) else MenuEntry("Show the header", "head-menu-show", onShow),
    )
