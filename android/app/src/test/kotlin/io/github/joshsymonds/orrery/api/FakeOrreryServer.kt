package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import com.google.protobuf.MessageLite
import com.sun.net.httpserver.HttpExchange
import com.sun.net.httpserver.HttpServer
import org.json.JSONObject
import java.io.IOException
import java.io.OutputStream
import java.net.InetAddress
import java.net.InetSocketAddress
import java.nio.ByteBuffer
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executors
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger

private const val STREAM_CONTENT_TYPE = "application/connect+proto"

/**
 * The header a fake stream's answer carries to say whether the stream ends of its own accord ([STREAM_ENDS]: its end
 * envelope comes and the body closes, as a clean or failed end does, or as a silent stream does once its client
 * closes) or holds open for its client ([STREAM_HOLDS]). Quiescence counts an ending stream's call as in flight until
 * the call ends, and a holding one's only until its headers are in.
 */
internal const val FAKE_STREAM_HEADER = "Orrery-Fake-Stream"
internal const val STREAM_ENDS = "ends"
internal const val STREAM_HOLDS = "holds"
private const val ENVELOPE_MESSAGE_FLAG = 0
private const val ENVELOPE_END_FLAG = 0x02
/** How often a silent or open stream looks whether its client has closed the connection. */
private const val CLIENT_CLOSE_CHECK_MILLIS = 10L
private const val HELD_STREAM_INTERVAL_MILLIS = 50L

data class RecordedRequest(
    val method: String,
    val rawPath: String,
    val headers: Map<String, String>,
    val body: ByteArray,
)

/** What the fake answers one Connect request with. */
sealed interface Reply {
    /** A successful answer: [message] as `application/proto`, sent after [delayMillis]. */
    data class Message(val message: MessageLite, val delayMillis: Long) : Reply

    /** A Connect error: [code] and [message] as `application/json`, sent after [delayMillis]. */
    data class Failure(val code: Code, val message: String, val delayMillis: Long) : Reply

    /** A 200 answer whose body is [body] verbatim, for a body that is not the procedure's message. */
    class Raw(val body: ByteArray) : Reply

    /** The request is read, then the connection closes with no answer. */
    data object Drop : Reply

    /** A Connect server stream: each of [messages] as a message envelope, then the stream ends with [end]. */
    class Stream(val messages: List<MessageLite>, val end: StreamEnd) : Reply

    /** A Connect server stream the test feeds while it is open: see [LiveStream]. */
    class Live(val stream: LiveStream) : Reply
}

/**
 * A server stream the test feeds while it is open, from [FakeOrreryServer.live]: each message [push]ed goes out as the
 * stream's next envelope, and [end] or [fail] ends it. Until it ends, the stream only waits for its client, as a held
 * stream does.
 */
class LiveStream {
    /** What the stream sends next: a message, or the [StreamEnd.Clean] or [StreamEnd.Error] that ends it. */
    internal val outbound = LinkedBlockingQueue<Any>()

    /** Sends [message] as the stream's next message. */
    fun push(message: MessageLite) {
        outbound.add(message)
    }

    /** Ends the stream without error. */
    fun end() {
        outbound.add(StreamEnd.Clean)
    }

    /** Ends the stream with the Connect error [code] and [message]. */
    fun fail(code: Code, message: String = "") {
        outbound.add(StreamEnd.Error(code, message))
    }
}

/** How a [Reply.Stream] ends. */
sealed interface StreamEnd {
    /** An end envelope with the body `{}`: the stream ends without error. */
    data object Clean : StreamEnd

    /** An end envelope carrying the Connect error [code] and [message]. */
    data class Error(val code: Code, val message: String) : StreamEnd

    /**
     * No end envelope: the stream sends nothing more until the client gives up on it and closes the connection (its
     * stream read timeout), then ends. Work in flight until then, so a wait sees the client's timeout through.
     */
    data object Silent : StreamEnd

    /**
     * No end envelope and no keepalives: the stream stays open, quietly, until the client or the server closes it. It
     * only waits, so it is not work in flight: a stream that has said all it will say, as a quiet session's does.
     */
    data object Open : StreamEnd

    /**
     * No end envelope: the stream sends an empty message every 50 ms until a write fails, which
     * means the client closed the connection.
     */
    data object Held : StreamEnd

    /**
     * No end envelope: the stream sends [keepalive] every 50 ms until a write fails, which means the client closed the
     * connection. A keepalive carries the transcript and seq the stream is at, as the server's keepalives do.
     */
    class HeldWith(val keepalive: MessageLite) : StreamEnd
}

/**
 * A loopback server that speaks Connect unary over HTTP/1.1 and records every request. A
 * procedure with no script answers `not_found`, as an unscripted route answered 404 before the port.
 */
class FakeOrreryServer : AutoCloseable {
    private val server: HttpServer =
        HttpServer.create(InetSocketAddress(InetAddress.getByName("127.0.0.1"), 0), 0)
    private val routes = ConcurrentHashMap<String, (RecordedRequest) -> Reply>()
    private val recorded = ArrayList<RecordedRequest>()
    private val streamsClosedByClient = LinkedBlockingQueue<String>()

    /** Handlers run on daemon threads, so a held stream does not block the other procedures. */
    private val workers = Executors.newCachedThreadPool { task ->
        Thread(task, "$SERVER_THREAD_PREFIX${threadNumbers.incrementAndGet()}").apply { isDaemon = true }
    }

    /** Handlers at work: everything but a stream holding for its client to close, which only waits. */
    private val busy = AtomicInteger()

    /** Keepalives written on held streams, for [awaitStreamClosedByClient]. */
    private val keepalivesWritten = AtomicInteger()

    val baseUrl: String = "http://127.0.0.1:${server.address.port}"

    val requests: List<RecordedRequest>
        get() = synchronized(recorded) { recorded.toList() }

    init {
        Quiescence.install()
        // The first fake server a test opens begins its count; a second one inside the same test keeps it.
        if (live.isEmpty()) Quiescence.newTest()
        live += this
        server.executor = workers
        server.createContext("/") { exchange -> handle(exchange) }
        server.start()
    }

    /**
     * Waits for a [StreamEnd.Held] stream whose client closed the connection, and fails if the client keeps it open
     * through [KEEPALIVES_BEFORE_CLOSE_FAILS] more keepalives: a close the client has made shows at the next write
     * or two, so by then it is not coming. Counted in keepalives, not time, so a loaded machine only makes it slower.
     */
    fun awaitStreamClosedByClient() {
        val from = keepalivesWritten.get()
        while (streamsClosedByClient.poll(HELD_STREAM_INTERVAL_MILLIS, TimeUnit.MILLISECONDS) == null) {
            check(keepalivesWritten.get() - from < KEEPALIVES_BEFORE_CLOSE_FAILS) {
                "the client kept its held stream open through $KEEPALIVES_BEFORE_CLOSE_FAILS keepalives; ${describe()}"
            }
        }
    }

    /** This server's requests so far, by path, and its handlers at work. */
    fun describe(): String {
        val counts = requests.groupingBy { it.rawPath }.eachCount()
        return "fake server $baseUrl: ${busy.get()} handler(s) at work, requests $counts"
    }

    /** Answers [procedure], a path such as `/orrery.v1.Panes/List`, with [message]. */
    fun respond(procedure: String, message: MessageLite, delayMillis: Long = 0L) {
        route(procedure) { Reply.Message(message, delayMillis) }
    }

    /** Answers [procedure] with the Connect error [code] and [message]. */
    fun fail(procedure: String, code: Code, message: String = "", delayMillis: Long = 0L) {
        route(procedure) { Reply.Failure(code, message, delayMillis) }
    }

    /** Reads each request to [procedure], then closes its connection with no answer. */
    fun drop(procedure: String) {
        route(procedure) { Reply.Drop }
    }

    /** Scripts [procedure] with [script], which picks the reply for each request it receives. */
    fun route(procedure: String, script: (RecordedRequest) -> Reply) {
        routes[procedure] = script
    }

    /** Answers [procedure] with a stream the test feeds, and returns the [LiveStream] the test pushes into. */
    fun live(procedure: String): LiveStream {
        val stream = LiveStream()
        route(procedure) { Reply.Live(stream) }
        return stream
    }

    /**
     * Closes the server. Closing a test's last open server ends the test's work first: it waits, the server still
     * answering, for the test's BackgroundWork to finish, and fails naming any the test left running.
     */
    override fun close() {
        try {
            if (live == setOf(this)) Quiescence.endTest()
        } finally {
            live -= this
            stop()
        }
    }

    private fun stop() {
        server.stop(0)
        workers.shutdownNow()
    }

    private fun handle(exchange: HttpExchange) {
        busy.incrementAndGet()
        val holding = AtomicBoolean(false)
        try {
            answer(exchange, holding)
        } finally {
            if (!holding.get()) busy.decrementAndGet()
        }
    }

    private fun answer(exchange: HttpExchange, holding: AtomicBoolean) {
        val rawPath = exchange.requestURI.rawPath
        val body = exchange.requestBody.use { it.readBytes() }
        val headers = exchange.requestHeaders.entries.associate { entry ->
            entry.key.lowercase() to entry.value.joinToString(", ")
        }
        val request = RecordedRequest(exchange.requestMethod, rawPath, headers, body)
        synchronized(recorded) { recorded.add(request) }

        val reply = routes[rawPath]?.invoke(request) ?: Reply.Failure(Code.NOT_FOUND, "", 0L)
        when (reply) {
            is Reply.Drop -> throw IOException("dropped without an answer")
            is Reply.Message -> {
                Thread.sleep(reply.delayMillis)
                send(exchange, 200, "application/proto", reply.message.toByteArray())
            }
            is Reply.Raw -> send(exchange, 200, "application/proto", reply.body)
            is Reply.Failure -> {
                Thread.sleep(reply.delayMillis)
                val json = JSONObject().put("code", reply.code.codeName).put("message", reply.message)
                send(exchange, reply.code.httpStatus(), "application/json", json.toString().toByteArray(Charsets.UTF_8))
            }
            is Reply.Stream -> stream(exchange, reply, holding)
            is Reply.Live -> feed(exchange, reply.stream, holding)
        }
    }

    /**
     * Answers 200 with a chunked body of envelopes, as a Connect server stream does, saying in [FAKE_STREAM_HEADER]
     * whether the stream ends of its own accord or holds open for its client.
     */
    private fun stream(exchange: HttpExchange, reply: Reply.Stream, holding: AtomicBoolean) {
        exchange.responseHeaders.add("Content-Type", STREAM_CONTENT_TYPE)
        val holds = reply.end is StreamEnd.Open || reply.end is StreamEnd.Held || reply.end is StreamEnd.HeldWith
        exchange.responseHeaders.add(FAKE_STREAM_HEADER, if (holds) STREAM_HOLDS else STREAM_ENDS)
        exchange.sendResponseHeaders(200, 0)
        exchange.responseBody.use { body ->
            for (message in reply.messages) {
                body.writeEnvelope(ENVELOPE_MESSAGE_FLAG, message.toByteArray())
            }
            when (val end = reply.end) {
                StreamEnd.Clean -> body.writeEnvelope(ENVELOPE_END_FLAG, "{}".toByteArray(Charsets.UTF_8))
                is StreamEnd.Error -> {
                    val json = JSONObject().put("error", JSONObject().put("code", end.code.codeName).put("message", end.message))
                    body.writeEnvelope(ENVELOPE_END_FLAG, json.toString().toByteArray(Charsets.UTF_8))
                }
                StreamEnd.Silent -> waitForClientToClose(exchange)
                StreamEnd.Open -> {
                    // From here the stream only waits, so it no longer counts as work in flight.
                    if (holding.compareAndSet(false, true)) busy.decrementAndGet()
                    waitForClientToClose(exchange)
                }
                StreamEnd.Held -> holdUntilClientCloses(exchange, body, ByteArray(0), holding)
                is StreamEnd.HeldWith -> holdUntilClientCloses(exchange, body, end.keepalive.toByteArray(), holding)
            }
        }
    }

    /**
     * Answers 200 with a stream the test feeds: each message pushed into [stream] goes out as it is pushed, until the test
     * ends it or its client closes the connection. Its headers say it holds, so it is not work in flight.
     */
    private fun feed(exchange: HttpExchange, stream: LiveStream, holding: AtomicBoolean) {
        exchange.responseHeaders.add("Content-Type", STREAM_CONTENT_TYPE)
        exchange.responseHeaders.add(FAKE_STREAM_HEADER, STREAM_HOLDS)
        exchange.sendResponseHeaders(200, 0)
        exchange.responseBody.use { body ->
            // Once its headers are out, the stream only waits for the test: no longer work in flight.
            if (holding.compareAndSet(false, true)) busy.decrementAndGet()
            val port = exchange.remoteAddress.port
            try {
                while (true) {
                    when (val next = stream.outbound.poll(HELD_STREAM_INTERVAL_MILLIS, TimeUnit.MILLISECONDS)) {
                        null -> if (!Quiescence.clientConnectionOpen(port)) return
                        is MessageLite -> body.writeEnvelope(ENVELOPE_MESSAGE_FLAG, next.toByteArray())
                        StreamEnd.Clean -> {
                            body.writeEnvelope(ENVELOPE_END_FLAG, "{}".toByteArray(Charsets.UTF_8))
                            return
                        }
                        is StreamEnd.Error -> {
                            val json = JSONObject().put(
                                "error",
                                JSONObject().put("code", next.code.codeName).put("message", next.message),
                            )
                            body.writeEnvelope(ENVELOPE_END_FLAG, json.toString().toByteArray(Charsets.UTF_8))
                            return
                        }
                        else -> error("a live stream sends messages and its ends, not $next")
                    }
                }
            } catch (e: IOException) {
                // The client closed the connection, so the stream ends with it, as a held stream's does.
            }
        }
    }

    /** Returns once the client has closed the connection [exchange] arrived on, or the server is closing. */
    private fun waitForClientToClose(exchange: HttpExchange) {
        val port = exchange.remoteAddress.port
        while (Quiescence.clientConnectionOpen(port)) {
            Thread.sleep(CLIENT_CLOSE_CHECK_MILLIS)
        }
    }

    private fun holdUntilClientCloses(exchange: HttpExchange, body: OutputStream, keepalive: ByteArray, holding: AtomicBoolean) {
        try {
            while (true) {
                Thread.sleep(HELD_STREAM_INTERVAL_MILLIS)
                body.writeEnvelope(ENVELOPE_MESSAGE_FLAG, keepalive)
                keepalivesWritten.incrementAndGet()
                // Once its first keepalive is out, the stream only waits for its client: no longer work in flight.
                if (holding.compareAndSet(false, true)) busy.decrementAndGet()
            }
        } catch (e: IOException) {
            streamsClosedByClient.add(exchange.requestURI.rawPath)
        }
    }

    /** One Connect envelope: a flag byte, the big-endian payload length, then the payload. */
    private fun OutputStream.writeEnvelope(flag: Int, payload: ByteArray) {
        write(ByteBuffer.allocate(5).put(flag.toByte()).putInt(payload.size).array())
        write(payload)
        flush()
    }

    private fun send(exchange: HttpExchange, status: Int, contentType: String, bytes: ByteArray) {
        exchange.responseHeaders.add("Content-Type", contentType)
        if (bytes.isEmpty()) {
            exchange.sendResponseHeaders(status, -1)
            exchange.close()
        } else {
            exchange.sendResponseHeaders(status, bytes.size.toLong())
            exchange.responseBody.use { it.write(bytes) }
        }
    }

    companion object {
        private const val SERVER_THREAD_PREFIX = "fake-orrery-server-"
        private const val KEEPALIVES_BEFORE_CLOSE_FAILS = 20
        private val threadNumbers = AtomicInteger()
        private val live: MutableSet<FakeOrreryServer> = ConcurrentHashMap.newKeySet()

        /** Handlers at work across every open fake server. */
        internal fun busyHandlers(): Int = live.sumOf { it.busy.get() }

        /** Whether [thread] is one of the fake servers' own: their waiting is the server's, counted by [busyHandlers]. */
        internal fun isServerThread(thread: Thread): Boolean =
            thread.name.startsWith(SERVER_THREAD_PREFIX) || thread.name.startsWith("HTTP-Dispatcher")

        /** Every open fake server's state, for a failure message. */
        internal fun describeLive(): String = live.joinToString("; ") { it.describe() }.ifEmpty { "no fake server open" }
    }

    /** The HTTP status Connect sends for this code. */
    private fun Code.httpStatus(): Int = when (this) {
        Code.CANCELED -> 499
        Code.UNKNOWN -> 500
        Code.INVALID_ARGUMENT -> 400
        Code.DEADLINE_EXCEEDED -> 504
        Code.NOT_FOUND -> 404
        Code.ALREADY_EXISTS -> 409
        Code.PERMISSION_DENIED -> 403
        Code.RESOURCE_EXHAUSTED -> 429
        Code.FAILED_PRECONDITION -> 400
        Code.ABORTED -> 409
        Code.OUT_OF_RANGE -> 400
        Code.UNIMPLEMENTED -> 404
        Code.INTERNAL_ERROR -> 500
        Code.UNAVAILABLE -> 503
        Code.DATA_LOSS -> 500
        Code.UNAUTHENTICATED -> 401
    }
}
