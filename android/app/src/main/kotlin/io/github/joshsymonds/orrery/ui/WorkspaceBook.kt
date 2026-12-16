package io.github.joshsymonds.orrery.ui

import android.content.Context
import android.content.SharedPreferences
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import io.github.joshsymonds.orrery.api.DeviceIdentity
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.ui.theme.tabPalette
import java.io.IOException
import java.util.Base64
import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject

internal data class Destination(val id: String, val host: String? = null) {
    val key: String get() = if (host == null) "session:$id" else "pane:$host:$id"
}

internal val Pane.destination get() = Destination(id, host.takeUnless { headless })

internal data class OpenTab(
    val target: Destination,
    val tint: Int,
    val title: String = "Conversation",
    val directory: String = "",
    val session: String = "",
) {
    val color get() = tabPalette[tint]
    fun describe(pane: Pane) = copy(
        title = pane.label.ifBlank { pane.command.ifBlank { title } },
        directory = pane.cwd.ifBlank { directory },
        session = pane.orreryId.ifBlank { session },
    )
}

internal fun TreeData.pendingConversations() = panes.filter {
    waitsOnYou(it) && !archivedOf(it, archived)
}.distinctBy { it.destination }

internal data class ReadingPlace(val key: String, val offset: Int, val transcript: String = "", val oldest: Long = 0L)

internal val LocalWorkspace = compositionLocalOf<WorkspaceBook?> { null }
internal val LocalOpenTab = compositionLocalOf<OpenTab?> { null }

/** The selected tab and its neighbors belong to this phone and controller. Closing never sends a server command. */
internal class WorkspaceBook(context: Context, private val controller: String) {
    private val store: SharedPreferences = context.getSharedPreferences("orrery-workspace", Context.MODE_PRIVATE)
    private val prefix = "${controller.length}:$controller:"
    private val device = DeviceIdentity(context).id
    private val drafts = mutableMapOf<Destination, DockDraft>()
    private val saved = json("tabs")
    var tabs by mutableStateOf(readTabs(saved?.optJSONArray("open")))
        private set
    var selected by mutableStateOf(tabs.firstOrNull { it.target.key == saved?.optString("selected") }?.target)
        private set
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
            if (id.isBlank()) continue
            val target = Destination(id, if (item.has("host")) item.optString("host") else null)
            add(OpenTab(target, item.optInt("color").mod(tabPalette.size), item.optString("title"),
                item.optString("directory"), item.optString("session")))
        }
    }.distinctBy { it.target }

    private fun save() {
        val open = JSONArray()
        for (tab in tabs) open.put(JSONObject().put("id", tab.target.id).put("host", tab.target.host)
            .put("color", tab.tint).put("title", tab.title).put("directory", tab.directory).put("session", tab.session))
        val value = JSONObject().put("open", open).put("selected", selected?.key)
        store.edit().putString(prefix + "tabs", value.toString()).apply()
    }

    fun resize(value: Float) {
        scale = value
        store.edit().putFloat(prefix + "scale", value).apply()
    }

    fun select(target: Destination?) {
        if (target == selected) return
        if (target != null && tabs.none { it.target == target }) {
            val color = tabPalette.indices.minBy { index -> tabs.count { it.tint == index } }
            val tab = OpenTab(target, color)
            tabs = tabs + (rows?.panes?.find { it.destination == target }?.let(tab::describe) ?: tab)
        }
        selected = target
        save()
    }

    fun refresh(data: TreeData) {
        rows = data
        val byTarget = data.panes.associateBy { it.destination }
        val next = tabs.map { tab ->
            val row = byTarget[tab.target]
            if (row == null || tab.session.isNotEmpty() && row.orreryId != tab.session) tab else tab.describe(row)
        }
        if (next != tabs) {
            tabs = next
            save()
        }
    }

    fun close(target: Destination) {
        val index = tabs.indexOfFirst { it.target == target }
        if (index < 0) return
        tabs = tabs.filterNot { it.target == target }
        if (selected == target) selected = tabs.getOrNull(index - 1)?.target ?: tabs.firstOrNull()?.target
        drafts.remove(target)
        store.edit().remove(prefix + "place:" + target.key).apply()
        save()
    }

    fun draft(target: Destination): DockDraft = drafts.getOrPut(target) {
        val key = "draft:" + target.key
        val value = json(key)?.takeIf { it.optString("device", device) == device }
        val pending = value?.optString("say")?.takeIf { it.isNotEmpty() }?.let { readSay(target, it) }
        val ids = value?.optJSONArray("held")
        val held = List(ids?.length() ?: 0) { ids!!.getString(it) }.toSet()
        DockDraft().also { draft ->
            draft.restore(value?.optString("text").orEmpty(), held, pending) { text, replies, say ->
                val editor = store.edit()
                val updated = JSONObject().put("held", JSONArray(replies)).put("device", device)
                if (say == null) {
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
