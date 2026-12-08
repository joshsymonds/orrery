package io.github.joshsymonds.orrery.magnum

import com.connectrpc.ResponseMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldClientInterface
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldEvent
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldWatchRequest
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.withContext

/**
 * One project's field as the live model holds it: the snapshot Field.Get gave, the events applied on top of it in
 * sequence order, and [seq], the sequence the model has reached. Field.Get carries no sequence, so a model that has
 * only loaded holds 0 and takes every event of the stream.
 */
data class LiveField(
    val field: FieldGetResponse,
    val seq: Long,
    val events: List<FieldEvent>,
)

/**
 * The live model of one project's field. [load] reads the whole field with Field.Get. [follow] opens Field.Watch after
 * the sequence the model holds and applies each event it sends, in order, to the model. An event at or below that
 * sequence is a repeat and is not applied again. A stream that ends is resumed by calling [follow] again, which
 * starts after the last sequence applied; the caller decides when. Entry points read [state].
 */
class MagnumModel(
    private val field: FieldClientInterface,
    private val project: String,
) {
    private val model = MutableStateFlow<LiveField?>(null)

    /** The model, or null until [load] has read the field. */
    val state: StateFlow<LiveField?> = model.asStateFlow()

    /** Reads the project's whole field with Field.Get, and holds it at sequence 0. */
    suspend fun load() {
        val request = FieldGetRequest.newBuilder().setProject(project).build()
        val snapshot = when (val response = field.get(request)) {
            is ResponseMessage.Success -> response.message
            is ResponseMessage.Failure -> throw response.cause
        }
        model.value = LiveField(field = snapshot, seq = 0L, events = emptyList())
    }

    /**
     * Opens Field.Watch after the sequence the model holds, and applies each event the stream sends until the stream
     * ends. Throws the stream's failure when it fails. Calling it again resumes from the last sequence applied.
     */
    suspend fun follow() {
        val start = checkNotNull(model.value) { "the field is not loaded; call load first" }
        val stream = field.watch()
        val responses = stream.responseChannel()
        try {
            val request = FieldWatchRequest.newBuilder().setProject(project).setAfterSeq(start.seq).build()
            withContext(Dispatchers.IO) { stream.sendAndClose(request) }.getOrThrow()
            for (response in responses) {
                apply(response.event)
            }
        } finally {
            withContext(NonCancellable + Dispatchers.IO) { responses.cancel() }
        }
    }

    private fun apply(event: FieldEvent) {
        model.update { held ->
            val current = checkNotNull(held) { "the field is not loaded; call load first" }
            if (event.seq <= current.seq) {
                current
            } else {
                current.copy(seq = event.seq, events = current.events + event)
            }
        }
    }
}
