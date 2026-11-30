package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.api.OrreryClient
import java.io.IOException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * The epics that the conversation [conversationId] steers: the live ones first, then those that have ended, each in listing
 * order, so an ended epic the conversation steered stays reachable from it. An empty id steers nothing.
 */
fun steeredEpics(conversationId: String, epics: List<EpicRow>): List<EpicRow> {
    if (conversationId.isEmpty()) return emptyList()
    val steered = epics.filter { it.steering == conversationId }
    return steered.filter { it.live } + steered.filterNot { it.live }
}

/** The epics a conversation steers, live ones first, and the Get detail of each one that has a detail. */
data class HeadEpics(val steered: List<EpicRow>, val details: Map<String, EpicDetail>) {
    /** The release tag the epic [id] holds, from its detail or its listing; empty when it holds none or is not held here. */
    fun releaseTagOf(id: String): String = details[id]?.epic?.releaseTag ?: steered.firstOrNull { it.id == id }?.releaseTag.orEmpty()
}

/**
 * The head's read for one refresh: the listing's epics that [conversationId] steers, each with its Get detail. An empty
 * id steers nothing, so it makes no call. Null when a call fails, so the head keeps what it showed.
 */
suspend fun fetchHeadEpics(client: OrreryClient, conversationId: String): HeadEpics? {
    if (conversationId.isEmpty()) return HeadEpics(emptyList(), emptyMap())
    return withContext(Dispatchers.IO) {
        try {
            val steered = steeredEpics(conversationId, client.epics())
            val details = steered.mapNotNull { epic -> client.epic(epic.id)?.let { epic.id to it } }.toMap()
            HeadEpics(steered, details)
        } catch (e: IOException) {
            null
        }
    }
}
