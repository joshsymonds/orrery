package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.api.OrreryClient
import java.io.IOException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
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

internal data class HeadWork(
    val epics: HeadEpics = HeadEpics(emptyList(), emptyMap()),
    val designs: List<DesignRow> = emptyList(),
    val contracts: List<ContractRow> = emptyList(),
)

/** Global work lists change independently of the live transcript and the machine meters.
 * Read them on entry and resume, then at the foreground presence cadence. */
@Composable
internal fun rememberHeadWork(client: OrreryClient, conversationId: String): HeadWork {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    var work by remember(client, conversationId) { mutableStateOf(HeadWork()) }
    LaunchedEffect(client, conversationId, lifecycle) {
        if (conversationId.isEmpty()) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) {
                work = HeadWork(
                    fetchHeadEpics(client, conversationId) ?: work.epics,
                    fetchHeadDesigns(client) ?: work.designs,
                    fetchHeadContracts(client) ?: work.contracts,
                )
                delay(30_000L)
            }
        }
    }
    return work
}
