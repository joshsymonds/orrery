package io.github.joshsymonds.orrery.push

import android.content.Context
import java.util.UUID
import org.json.JSONArray
import org.json.JSONObject

/** One shade reply the receiver did not see land, kept on this phone under the id of the message it was sent as. */
data class KeptReply(val id: String, val text: String)

/**
 * The shade replies this phone keeps, by host and conversation. A conversation is a pane or a session, named by its
 * kind ("pane" or "session") and its id. Entries for different hosts, kinds or ids never mix.
 */
class KeptReplies(context: Context) {
    private val preferences = context.getSharedPreferences(PREFERENCES_NAME, Context.MODE_PRIVATE)

    /**
     * Appends one reply to the conversation's entries under [entryId], the id of the message the reply went as, and
     * returns whether the phone stored it. A caller that names no id gets a minted one.
     */
    fun keep(
        host: String,
        kind: String,
        id: String,
        text: String,
        entryId: String = UUID.randomUUID().toString(),
    ): Boolean {
        synchronized(LOCK) {
            val entries = entries(host, kind, id)
            entries.put(JSONObject().put(ENTRY_ID, entryId).put(ENTRY_TEXT, text))
            return preferences.edit().putString(keyOf(host, kind, id), entries.toString()).commit()
        }
    }

    /** Lets go of the conversation's entries with [entryIds], and returns whether the phone stored the change. */
    fun release(host: String, kind: String, id: String, entryIds: Set<String>): Boolean = synchronized(LOCK) {
        val entries = entries(host, kind, id)
        val kept = JSONArray()
        for (index in 0 until entries.length()) {
            val entry = entries.getJSONObject(index)
            if (entry.getString(ENTRY_ID) !in entryIds) kept.put(entry)
        }
        preferences.edit().putString(keyOf(host, kind, id), kept.toString()).commit()
    }

    /** The replies kept for the conversation, in the order kept. */
    fun kept(host: String, kind: String, id: String): List<KeptReply> {
        val entries = entries(host, kind, id)
        return List(entries.length()) { index ->
            val entry = entries.getJSONObject(index)
            KeptReply(entry.getString(ENTRY_ID), entry.getString(ENTRY_TEXT))
        }
    }

    private fun entries(host: String, kind: String, id: String): JSONArray {
        val stored = preferences.getString(keyOf(host, kind, id), null) ?: return JSONArray()
        return JSONArray(stored)
    }

    private companion object {
        const val PREFERENCES_NAME = "orrery-kept-replies"
        const val ENTRY_ID = "id"
        const val ENTRY_TEXT = "text"
        val LOCK = Any()

        /** A JSON array of the three parts, so no host, kind or id can run into another's key. */
        fun keyOf(host: String, kind: String, id: String): String = JSONArray(listOf(host, kind, id)).toString()
    }
}
