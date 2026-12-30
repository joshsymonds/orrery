package io.github.joshsymonds.vada.ui

import android.content.Context
import android.content.SharedPreferences
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import io.github.joshsymonds.vada.api.DeviceIdentity
import io.github.joshsymonds.vada.api.Pane
import io.github.joshsymonds.vada.gen.vada.v1.ClientMessage
import io.github.joshsymonds.vada.ui.theme.VadaTokens
import io.github.joshsymonds.vada.ui.theme.tabAccents
import io.github.joshsymonds.vada.ui.theme.tabAssignmentOrder
import io.github.joshsymonds.vada.ui.theme.tabPalette
import io.github.joshsymonds.vada.gen.vada.v1.SharedTab
import io.github.joshsymonds.vada.gen.vada.v1.TabTarget
import io.github.joshsymonds.vada.gen.vada.v1.TabsSyncRequest
import io.github.joshsymonds.vada.gen.vada.v1.TabsSyncResponse
import java.util.UUID
import kotlinx.coroutines.channels.Channel
import java.io.IOException
import java.util.Base64
import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject

internal data class Destination(val id: String, val host: String? = null) {
    val key: String get() = if (host == null) "session:$id" else "pane:$host:$id"
}

internal val Pane.destination get() = Destination(id, host.takeUnless { headless })

private fun sharedTab(target: Destination, tint: Int, session: String): SharedTab {
    val address = TabTarget.newBuilder()
    if (target.host == null) address.session = target.id
    else address.setHost(target.host).setPane(target.id).setSession(session)
    return SharedTab.newBuilder().setId(UUID.randomUUID().toString()).addTargets(address).setAccent(tabAccents[tint]).build()
}

internal fun TabTarget.address(rows: TreeData?): Destination {
    if (inbox) return Destination("")
    if (session.isNotEmpty()) {
        rows?.panes?.firstOrNull { it.vadaId == session || (it.headless && it.id == session) }?.let { return it.destination }
    }
    return if (pane.isEmpty()) Destination(session) else Destination(pane, host)
}

internal data class OpenTab(
    val target: Destination,
    val tint: Int,
    val title: String = "Conversation",
    val directory: String = "",
    val session: String = "",
    val shared: SharedTab = sharedTab(target, tint, session),
) {
    val id get() = shared.id
    val destination get() = target.takeIf { it.id.isNotEmpty() }
    fun targets(rows: TreeData?) = shared.targetsList.map { it.address(rows) }
    val color get() = if (shared.accent.isEmpty()) VadaTokens.Ink.one else tabPalette[tint].color
    fun describe(pane: Pane) = copy(
        title = pane.roleTitle ?: shared.label.ifBlank { pane.label.ifBlank { pane.command.ifBlank { title } } },
        directory = pane.cwd.ifBlank { directory },
        session = pane.vadaId.ifBlank { session },
    )
}

internal fun TreeData.pendingConversations() = panes.filter {
    waitsOnYou(it) && !archivedOf(it, archived)
}.distinctBy { it.destination }

internal data class ReadingPlace(val key: String, val offset: Int, val transcript: String = "", val oldest: Long = 0L)

internal val LocalWorkspace = compositionLocalOf<WorkspaceBook?> { null }
internal val LocalOpenTab = compositionLocalOf<OpenTab?> { null }

/** Share open tabs with the controller. Selection, drafts and reading positions stay on this phone. */
internal class WorkspaceBook(context: Context, private val controller: String) {
    private val store: SharedPreferences = context.getSharedPreferences("vada-workspace", Context.MODE_PRIVATE)
    private val prefix = "${controller.length}:$controller:"
    private val device = DeviceIdentity(context).id
    private val drafts = mutableMapOf<Destination, DockDraft>()
    private val saved = json("tabs")
    var tabs by mutableStateOf(readTabs(saved?.optJSONArray("open")))
        private set
    var selectedId by mutableStateOf(saved?.optString("selectedId")?.takeIf { it.isNotEmpty() }
        ?: tabs.firstOrNull { it.target.key == saved?.optString("selected") }?.id)
        private set
    val active get() = tabs.find { it.id == selectedId }
    val selected get() = active?.destination
    val edits = Channel<Unit>(Channel.CONFLATED)
    var syncFailed by mutableStateOf(false)
        private set

    fun disconnected() {
        syncFailed = true
    }

    private var checkpoint = decode(saved?.optString("checkpoint"))
    private fun decode(data: String?): TabsSyncResponse? = try {
        data?.takeIf { it.isNotEmpty() }?.let { TabsSyncResponse.parseFrom(Base64.getDecoder().decode(it)) }
    } catch (_: IOException) { null } catch (_: IllegalArgumentException) { null }
    var scale by mutableStateOf(store.getFloat(prefix + "scale", 1f))
        private set
    var rows by mutableStateOf<TreeData?>(null)
        private set

    private fun json(key: String) = try {
        store.getString(prefix + key, null)?.let(::JSONObject)
    } catch (_: JSONException) {
        null
    }

    private fun readTabs(array: JSONArray?) = buildList {
        if (array != null) for (i in 0 until array.length()) {
            val item = array.optJSONObject(i) ?: continue
            val id = item.optString("id")
            val shared = decode(item.optString("layout"))?.tabsList?.singleOrNull()
            if (id.isBlank() && shared == null) continue
            val target = Destination(id, if (item.has("host")) item.optString("host") else null)
            val tint = item.optInt("color").mod(tabPalette.size)
            val session = item.optString("session")
            add(OpenTab(target, tint, item.optString("title"), item.optString("directory"), session,
                shared ?: sharedTab(target, tint, session)))
        }
    }.distinctBy { it.id }

    private fun save() {
        val open = JSONArray()
        for (tab in tabs) open.put(JSONObject().put("id", tab.target.id).put("host", tab.target.host)
            .put("layout", encode(layout(listOf(tab.shared))))
            .put("color", tab.tint).put("title", tab.title).put("directory", tab.directory).put("session", tab.session))
        val value = JSONObject().put("open", open).put("selectedId", selectedId)
            .put("checkpoint", checkpoint?.let(::encode))
        store.edit().putString(prefix + "tabs", value.toString()).apply()
    }

    fun resize(value: Float) {
        scale = value
        store.edit().putFloat(prefix + "scale", value).apply()
    }

    fun select(target: Destination?) {
        if (target == selected) return
        var tab = if (target == null) null else tabs.firstOrNull { target in it.targets(rows) }
        if (target != null && tab == null) {
            val color = tabAssignmentOrder.minBy { index -> tabs.count { it.tint == index } }
            val row = rows?.panes?.find { it.destination == target }
            val opened = OpenTab(target, color, session = row?.vadaId.orEmpty())
            tab = row?.let(opened::describe) ?: opened
            tabs = tabs + tab
            edits.trySend(Unit)
        }
        choose(tab, target)
    }

    fun choose(tab: OpenTab?, target: Destination? = tab?.destination) {
        selectedId = tab?.id
        if (tab != null && target != null && tab.target != target) {
            val side = tab.copy(target = target, session = "")
            val row = rows?.panes?.find { it.destination == target }
            tabs = tabs.map { if (it.id == tab.id) row?.let(side::describe) ?: side else it }
        }
        save()
    }

    fun refresh(data: TreeData) {
        rows = data
        refreshTitles(data)
    }

    // A partial Inbox response can still name a newly synced tab. Keep the
    // last complete list for waiting and activity indicators.
    fun refreshTitles(data: TreeData) {
        val byTarget = data.panes.associateBy { it.destination }
        val next = tabs.map { tab ->
            val row = byTarget[tab.target]
            if (row == null || tab.session.isNotEmpty() && row.vadaId != tab.session) tab else tab.describe(row)
        }
        if (next != tabs) {
            tabs = next
            save()
        }
    }

    // Archive names the durable session. Older pane tabs can have only a host and pane address.
    fun archived(pane: Pane) {
        val (_, id) = archiveTargetOf(pane)
        if (id.isBlank()) return
        val index = tabs.indexOfFirst { it.id == selectedId }
        val previous = tabs.take(index.coerceAtLeast(0))
        val next = tabs.mapNotNull { tab ->
            val kept = tab.shared.targetsList.filterNot { side ->
                when {
                    side.inbox -> false
                    side.session.isNotEmpty() -> side.session == id
                    pane.headless -> false
                    side.pane != pane.id -> false
                    side.host != pane.host -> false
                    tab.target == pane.destination && tab.session.isNotEmpty() -> tab.session == id
                    else -> true
                }
            }
            when (kept.size) {
                tab.shared.targetsCount -> tab
                0 -> null
                else -> {
                    val layout = tab.shared.toBuilder().clearTargets().addAllTargets(kept).build()
                    tab.withLayout(layout, tab.tint)
                }
            }
        }
        if (next == tabs) return
        tabs = next
        if (index >= 0 && active == null) {
            selectedId = previous.lastOrNull { old -> tabs.any { it.id == old.id } }?.id ?: tabs.firstOrNull()?.id
        }
        save()
        edits.trySend(Unit)
    }

    fun close(target: Destination) {
        tabs.firstOrNull { it.target == target }?.let { close(it) }
    }

    fun close(tab: OpenTab) {
        val index = tabs.indexOfFirst { it.id == tab.id }
        if (index < 0 || tab.shared.pinned) return
        tabs = tabs.filterNot { it.id == tab.id }
        if (selectedId == tab.id) selectedId = (tabs.getOrNull(index - 1) ?: tabs.firstOrNull())?.id
        save()
        edits.trySend(Unit)
    }

    private fun layout(items: List<SharedTab>) = TabsSyncResponse.newBuilder().addAllTabs(items).build()
    private fun encode(value: TabsSyncResponse) = Base64.getEncoder().encodeToString(value.toByteArray())
    fun projection() = tabs.map { it.shared }

    fun request(sent: List<SharedTab>): TabsSyncRequest {
        val base = checkpoint
        if (base?.tabsList == sent) return TabsSyncRequest.getDefaultInstance()
        return TabsSyncRequest.newBuilder().setInitial(base == null)
            .addAllBefore(base?.tabsList.orEmpty()).addAllAfter(sent).build()
    }

    // Sync protects pinned tabs from deletion. Only an archive can remove one locally.
    // Derive the unpin from the saved checkpoint so a restart can finish either step.
    fun unpinBeforeClose(sent: List<SharedTab>): TabsSyncRequest? {
        val before = checkpoint?.tabsList ?: return null
        val dropping = before.filter { old -> old.pinned && sent.none { it.id == old.id } }
        if (dropping.isEmpty()) return null
        return TabsSyncRequest.newBuilder().addAllBefore(dropping)
            .addAllAfter(dropping.map { it.toBuilder().setPinned(false).build() }).build()
    }

    private fun OpenTab?.withLayout(item: SharedTab, tint: Int): OpenTab {
        val targets = item.targetsList.map { it.address(rows) }
        val target = this?.target?.takeIf { it in targets } ?: targets.first()
        val old = this?.takeIf { it.target == target }
        val fallback = old?.title ?: if (target.id.isEmpty()) "Inbox" else "Conversation"
        val tab = OpenTab(target, tint, item.label.ifBlank { fallback }, old?.directory.orEmpty(),
            item.targetsList[targets.indexOf(target)].session, item)
        return rows?.panes?.find { it.destination == target }?.let(tab::describe) ?: tab
    }

    // Apply only to the layout we sent. A close while the request was in
    // flight must be sent on the next pass, even if the app restarts first.
    fun receive(sent: List<SharedTab>, reply: TabsSyncResponse) {
        syncFailed = false
        if (sent != projection()) {
            checkpoint = layout(sent)
            save()
            return
        }
        if (checkpoint == reply && sent == reply.tabsList) return
        val previous = tabs.associateBy { it.id }
        val reading = selected
        val index = tabs.indexOfFirst { it.id == selectedId }
        tabs = reply.tabsList.mapIndexed { i, item ->
            val tint = tabAccents.indexOf(item.accent.lowercase()).takeIf { it >= 0 } ?: (i % tabPalette.size)
            previous[item.id].withLayout(item, tint)
        }
        if (index >= 0 && active == null) {
            selectedId = (tabs.firstOrNull { it.target == reading } ?: tabs.getOrNull(index - 1) ?: tabs.firstOrNull())?.id
        }
        checkpoint = reply
        save()
    }

    fun draft(target: Destination): DockDraft = drafts.getOrPut(target) {
        val key = "draft:" + target.key
        val value = json(key)?.takeIf { it.optString("device", device) == device }
        val pending = value?.optString("say")?.takeIf { it.isNotEmpty() }?.let { readSay(target, it) }
        val ids = value?.optJSONArray("held")
        val held = List(ids?.length() ?: 0) { ids!!.getString(it) }.toSet()
        DockDraft().also { draft ->
            draft.restore(value?.optString("text").orEmpty(), held, pending, value?.optString("observed").orEmpty()) { text, replies, say ->
                val editor = store.edit()
                val updated = JSONObject().put("held", JSONArray(replies)).put("device", device)
                if (say == null) {
                    if (draft.observedPromptId.isNotEmpty()) updated.put("observed", draft.observedPromptId)
                    val saved = if (text.isEmpty()) null else updated.put("text", text).toString()
                    editor.putString(prefix + key, saved).apply()
                } else {
                    if (say.device != device || say.controller != controller || target != Destination(say.message.say.id)) {
                        throw IOException("session draft changed target")
                    }
                    // Commit on the send's IO thread before Inbox.Send can reach the server.
                    updated.put("say", Base64.getEncoder().encodeToString(say.message.toByteArray()))
                    if (!editor.putString(prefix + key, updated.toString()).commit()) throw IOException("cannot save send")
                }
            }
        }
    }

    private fun readSay(target: Destination, encoded: String): PendingSay? {
        val message = try {
            ClientMessage.parseFrom(Base64.getDecoder().decode(encoded))
        } catch (_: IllegalArgumentException) {
            return null
        } catch (_: IOException) {
            return null
        }
        if (!message.hasSay() || target != Destination(message.say.id) || message.id.isEmpty() ||
            message.id != message.say.promptId || message.deviceSeq < 1) return null
        return PendingSay(controller, device, message)
    }

    fun place(target: Destination): ReadingPlace? = json("place:" + target.key)?.let {
        ReadingPlace(it.optString("key"), it.optInt("offset"), it.optString("transcript"), it.optLong("oldest"))
    }

    fun bookmark(target: Destination, place: ReadingPlace?) {
        if (tabs.none { it.target == target }) return
        val json = place?.let { JSONObject().put("key", it.key).put("offset", it.offset)
            .put("transcript", it.transcript).put("oldest", it.oldest).toString() }
        store.edit().putString(prefix + "place:" + target.key, json).apply()
    }
}
