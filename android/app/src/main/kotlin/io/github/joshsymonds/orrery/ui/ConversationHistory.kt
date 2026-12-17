package io.github.joshsymonds.orrery.ui

import android.util.LruCache
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ConversationDelta
import io.github.joshsymonds.orrery.api.OrreryCallException
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.SessionOlderPage
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withContext
import java.io.IOException

/** The cache belongs to one controller. Evicting a reader never trims the open transcript. */
internal class RecentConversations : LruCache<String, StreamedConversation>(8 * 1024 * 1024) {
    override fun sizeOf(key: String, value: StreamedConversation): Int =
        1 + value.conversation.items.sumOf { 256 + 2 * (it.text.length + it.input.length + it.command.length) }
}

internal val LocalRecentConversations = staticCompositionLocalOf<RecentConversations?> { null }

/** A reset invalidates outstanding page reads even if it reuses the same cursor. */
internal class ConversationHistory(
    val key: String,
    private val cache: RecentConversations?,
    private val fetch: (StreamedConversation) -> SessionOlderPage,
) {
    var resume = cache?.get(key)
        private set
    var current by mutableStateOf<StreamedConversation?>(null)
        private set
    var generation by mutableStateOf(Any())
        private set

    private fun hold(value: StreamedConversation) {
        current = value
        resume = value
        cache?.put(key, value)
    }

    fun accept(delta: ConversationDelta): StreamedConversation {
        if (delta.reset) generation = Any()
        return resume.applyDelta(delta).also(::hold)
    }

    fun forget() {
        generation = Any()
        current = null
        resume = null
        cache?.remove(key)
    }

    suspend fun older() {
        val asked = current ?: return
        if (asked.oldest <= 0) return
        val start = generation
        val page = try {
            withContext(Dispatchers.IO) { fetch(asked) }
        } catch (failure: OrreryCallException) {
            if (failure.code != Code.FAILED_PRECONDITION) throw failure
            // A pane switched transcripts. Its next reset supplies the new cursor.
            SessionOlderPage(emptyList(), 0, false)
        }
        val latest = current ?: return
        if (start !== generation || asked.transcript != latest.transcript || asked.oldest != latest.oldest) return
        // Append deltas may have arrived during the read. Prepend to the latest answer.
        hold(latest.copy(
            oldest = page.oldest.takeIf { page.more && it > 0 && it < asked.oldest } ?: 0L,
            conversation = latest.conversation.copy(items = page.items + latest.conversation.items),
        ))
    }
}

/** A short first screen can page until it fills. A longer one pages only when the reader moves up. */
@Composable
internal fun EarlierMessages(history: ConversationHistory, list: LazyListState, following: Boolean, padding: PaddingValues) {
    val followingEnd by rememberUpdatedState(following)
    val nearTop by remember(list) {
        derivedStateOf {
            val layout = list.layoutInfo
            // Keep roughly two screens ahead even when the visible entries are short.
            layout.viewportSize.height > 0 && list.firstVisibleItemIndex < maxOf(4, layout.visibleItemsInfo.size * 2) &&
                (!followingEnd || (!list.canScrollForward && !list.canScrollBackward))
        }
    }
    val cursor = history.current?.oldest ?: 0L
    if (cursor <= 0) return
    var failed by remember(history, history.generation, cursor) { mutableStateOf(false) }
    if (failed) {
        if (nearTop) {
            TextButton(onClick = { failed = false }, modifier = Modifier.padding(padding)) {
                Text("Retry earlier messages")
            }
        }
    } else {
        LaunchedEffect(history, history.generation, cursor, list) {
            // Let LazyColumn anchor the previous page by key. Moving away during a read does not restart it.
            withFrameNanos { }
            snapshotFlow { nearTop }.first { it }
            try {
                history.older()
            } catch (_: IOException) {
                failed = true
            }
        }
    }
}

/** A saved transcript is read-only until the first fresh delta. It sends no seen mark or acknowledgement. */
@Composable
internal fun ConversationPreview(client: OrreryClient, history: ConversationHistory, now: Long) {
    var items by remember(history) { mutableStateOf(history.resume?.shownItems().orEmpty()) }
    LaunchedEffect(history) {
        if (items.isEmpty()) items = withContext(Dispatchers.IO) { client.preview(history.key) }
    }
    if (items.isNotEmpty()) {
        Column(Modifier.fillMaxWidth()) {
            Text("Saved messages · refreshing…")
            ConversationView(entries = remember(items) { foldConversation(items, now) })
        }
    }
}
