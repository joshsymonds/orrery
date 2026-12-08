package io.github.joshsymonds.orrery.magnum

import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.MagnumClients
import io.github.joshsymonds.orrery.api.MagnumFixtures
import io.github.joshsymonds.orrery.api.RecordedRequest
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldWatchRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldWatchResponse
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Test
import java.nio.ByteBuffer
import java.util.concurrent.atomic.AtomicInteger

private const val PROJECT = "orrery"
private const val WATCH_PATH = "/orrery.v1.Field/Watch"
private const val WATCH_FIXTURE = "field_watch_since.binpb"

class MagnumShellModelTest {
    /** The everyday field the wireframe draws, as Field.Get answers it. */
    private val everyday = MagnumFixtures.load("field_everyday.binpb").single() as FieldGetResponse

    /** The wireframe's Watch stream, one response per event, in sequence order: seq 1 to 4. */
    private val watchResponses = MagnumFixtures.load(WATCH_FIXTURE).map { it as FieldWatchResponse }

    private val watched = watchResponses.map { it.event }

    @Test
    fun theModelIsBuiltFromTheEverydayField() {
        FakeOrreryServer().use { server ->
            MagnumFixtures.answer(server)
            val model = modelOf(server)

            runBlocking { model.load() }

            assertEquals(LiveField(everyday, seq = 0L, events = emptyList()), model.state.value)
        }
    }

    @Test
    fun eventsAreAppliedInSequenceOrder() {
        FakeOrreryServer().use { server ->
            MagnumFixtures.answer(server)
            val model = modelOf(server)

            runBlocking {
                model.load()
                model.follow()
            }

            assertEquals(LiveField(everyday, seq = watched.last().seq, events = watched), model.state.value)
        }
    }

    @Test
    fun aRepeatedEventIsNotAppliedTwice() {
        FakeOrreryServer().use { server ->
            MagnumFixtures.answer(server)
            // Every event of the stream arrives twice, the second at the sequence the model already holds.
            server.route(WATCH_PATH) { Reply.Stream(watchResponses.flatMap { listOf(it, it) }, StreamEnd.Clean) }
            val model = modelOf(server)

            runBlocking {
                model.load()
                model.follow()
            }

            assertEquals(LiveField(everyday, seq = watched.last().seq, events = watched), model.state.value)
        }
    }

    @Test
    fun aResumeStartsAfterTheLastSequenceApplied() {
        FakeOrreryServer().use { server ->
            MagnumFixtures.answer(server)
            val streams = AtomicInteger()
            // The first stream stops after two events, as a stream that drops does. Each later stream sends the events
            // after the sequence its request names, as the server does.
            server.route(WATCH_PATH) { request ->
                val sent = watchResponses.filter { it.event.seq > watchRequestOf(request).afterSeq }
                val firstStream = streams.incrementAndGet() == 1
                Reply.Stream(if (firstStream) sent.take(2) else sent, StreamEnd.Clean)
            }
            val model = modelOf(server)

            runBlocking {
                model.load()
                model.follow()
            }
            assertEquals(LiveField(everyday, seq = 2L, events = watched.take(2)), model.state.value)

            runBlocking { model.follow() }

            assertEquals(LiveField(everyday, seq = 4L, events = watched), model.state.value)
            val afterSeqs = server.requests.filter { it.rawPath == WATCH_PATH }.map { watchRequestOf(it).afterSeq }
            assertEquals(listOf(0L, 2L), afterSeqs)
        }
    }

    private fun modelOf(server: FakeOrreryServer): MagnumModel =
        MagnumModel(MagnumClients(server.baseUrl).field, PROJECT)

    /** The FieldWatchRequest a Watch stream was opened with: its body is one envelope holding the message. */
    private fun watchRequestOf(request: RecordedRequest): FieldWatchRequest {
        val body = request.body
        val length = ByteBuffer.wrap(body, 1, 4).int
        assertEquals(5 + length, body.size)
        return FieldWatchRequest.parseFrom(body.copyOfRange(5, body.size))
    }
}
