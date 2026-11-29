package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import com.connectrpc.ConnectException
import com.connectrpc.ServerOnlyStreamInterface
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchConversationRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchConversationResponse
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertThrows
import org.junit.Test
import java.io.IOException
import java.net.ConnectException as TransportConnectException

class OrreryClientStreamDeltasTest {
    @Test
    fun sendOnAStreamClosedBeforeItWritesThrowsTheFailureTheStreamClosedWith() {
        val transport = TransportConnectException("Connection refused")
        val stream = FakeStream(
            sendFailure = IllegalStateException("cannot send. underlying stream is closed"),
            closeCause = ConnectException(Code.UNAVAILABLE, "Connection refused", transport, emptyMap()),
        )

        val error = assertThrows(IOException::class.java) { streamDeltas(stream) }

        assertSame(transport, error)
    }

    @Test
    fun sendThatFailsClosedThrowsAnIOExceptionWhenTheStreamClosesWithNoCause() {
        val stream = FakeStream(sendFailure = IllegalStateException("closed"), closeCause = null)

        val error = assertThrows(IOException::class.java) { streamDeltas(stream) }

        assertFalse(error is OrreryCallException)
    }

    @Test
    fun otherSendFailuresMapAsACallsFailureDoes() {
        val transport = TransportConnectException("Connection refused")
        val stream = FakeStream(
            sendFailure = ConnectException(Code.UNAVAILABLE, "Connection refused", transport, emptyMap()),
            closeCause = null,
        )

        val error = assertThrows(IOException::class.java) { streamDeltas(stream) }

        assertSame(transport, error)
    }

    @Test
    fun theSendAndTheClosingCancelRunOffTheCallersThread() {
        val stream = ThreadRecordingStream()
        val caller = Thread.currentThread()

        assertThrows(DeltaSeen::class.java) {
            runBlocking {
                OrreryClient("http://localhost").streamDeltas(
                    stream,
                    WatchConversationRequest.getDefaultInstance(),
                    { ConversationDelta(transcript = "", seq = 0L, reset = false, items = emptyList(), state = null) },
                    { throw DeltaSeen() },
                )
            }
        }

        assertNotNull(stream.sentOn)
        assertNotEquals(caller, stream.sentOn)
        assertNotNull(stream.closedOn)
        assertNotEquals(caller, stream.closedOn)
    }

    private class DeltaSeen : RuntimeException()

    /**
     * A stream holding one answer, which records the thread its send ran on and the thread its answer channel was
     * closed on: connect-kotlin closes the HTTP call from the channel's close handler, so both write to the socket.
     */
    private class ThreadRecordingStream : ServerOnlyStreamInterface<WatchConversationRequest, WatchConversationResponse> {
        private val responses = Channel<WatchConversationResponse>(Channel.UNLIMITED).also {
            it.trySend(WatchConversationResponse.getDefaultInstance())
            it.invokeOnClose { closedOn = Thread.currentThread() }
        }

        @Volatile var sentOn: Thread? = null

        @Volatile var closedOn: Thread? = null

        override fun responseChannel(): ReceiveChannel<WatchConversationResponse> = responses

        override fun responseHeaders(): Deferred<Map<String, List<String>>> =
            CompletableDeferred(emptyMap())

        override fun responseTrailers(): Deferred<Map<String, List<String>>> =
            CompletableDeferred(emptyMap())

        override suspend fun sendAndClose(input: WatchConversationRequest): Result<Unit> {
            sentOn = Thread.currentThread()
            return Result.success(Unit)
        }

        override suspend fun receiveClose() {}

        override fun isReceiveClosed(): Boolean = false

        override fun isClosed(): Boolean = false
    }

    private fun streamDeltas(stream: FakeStream) {
        runBlocking {
            // The answer channel closes only after the send has failed. This coroutine runs when streamDeltas
            // first suspends, which is when it waits on the channel after the send's failure.
            launch { stream.closeAnswers() }
            OrreryClient("http://localhost").streamDeltas(
                stream,
                WatchConversationRequest.getDefaultInstance(),
                { error("no answer was expected") },
                { },
            )
        }
    }

    /** A stream whose send fails with [sendFailure] and whose answer channel closes with [closeCause] after it. */
    private class FakeStream(
        private val sendFailure: Throwable,
        private val closeCause: Throwable?,
    ) : ServerOnlyStreamInterface<WatchConversationRequest, WatchConversationResponse> {
        private val responses = Channel<WatchConversationResponse>(Channel.UNLIMITED)

        /** Closes the answer channel with [closeCause], as the connection does once its send has failed. */
        fun closeAnswers() {
            responses.close(closeCause)
        }

        override fun responseChannel(): ReceiveChannel<WatchConversationResponse> = responses

        override fun responseHeaders(): Deferred<Map<String, List<String>>> =
            CompletableDeferred(emptyMap())

        override fun responseTrailers(): Deferred<Map<String, List<String>>> =
            CompletableDeferred(emptyMap())

        override suspend fun sendAndClose(input: WatchConversationRequest): Result<Unit> =
            Result.failure(sendFailure)

        override suspend fun receiveClose() {}

        override fun isReceiveClosed(): Boolean = true

        override fun isClosed(): Boolean = true
    }
}
