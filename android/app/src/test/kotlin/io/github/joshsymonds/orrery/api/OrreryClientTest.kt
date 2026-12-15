package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.AnswerRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InterruptRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InterruptResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RegisterResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UnregisterResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationContext as ConversationContextProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStat as HostStatProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ProposeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ProposeResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.RegisterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SayRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SeenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SendKeysRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SendTextRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StartProposal as StartProposalProto
import io.github.joshsymonds.orrery.gen.orrery.v1.StartRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StartResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.StopRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StopResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UnregisterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.WaitingMessage
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test
import java.io.IOException
import java.util.concurrent.CountDownLatch
import java.net.SocketTimeoutException

/** The scaled standard tier: shorter than [TIER_ANSWER_MILLIS], so a standard call times out on that answer. */
private const val SHORT_TIER_MILLIS = 100

/** The scaled compose and picker tiers: far longer than [TIER_ANSWER_MILLIS], so a loaded machine still sees the answer. */
private const val LONG_TIER_MILLIS = 5_000

/** When the fake server answers a tier test: after the short tier, well before the long one. */
private const val TIER_ANSWER_MILLIS = 400L

/** The receipt the server answers [message] with, in [state]; a failed one carries [code] and [reason]. */
private fun receiptFor(
    message: ClientMessage,
    state: ReceiptStateProto,
    code: String = "",
    reason: String = "",
): MessageReceiptProto = MessageReceiptProto.newBuilder()
    .setId(message.id)
    .setState(state)
    .setCode(code)
    .setReason(reason)
    .build()

class OrreryClientTest {
    @Test
    fun workspaceImagesUseTheRegisteredDevice() {
        FakeOrreryServer().use { server ->
            server.route("/conversation-image") { Reply.Raw("bytes".toByteArray()) }
            val client = OrreryClient(server.baseUrl, device = device)
            val data = client.conversationImage("session", "", "", "desktop view.png")
            assertEquals("bytes", data?.decodeToString())
            val request = server.requests.single()
            assertEquals("GET", request.method)
            assertEquals(device.id, request.headers["x-orrery-device"])
            assertEquals("orrery-android", request.headers["x-orrery-client"])
        }
    }

    /** The device the client names. It counts its device_seq up from 1, as a phone's sends do. */
    private val device = object : ClientDevice {
        private var seq = 0L
        override val id = "example-device"
        override val name = "example phone"

        override fun nextDeviceSeq(): Long {
            seq += 1
            return seq
        }
    }

    /**
     * A client whose tiers keep the app's order (standard, then compose and picker far longer) at scales the tests can
     * wait out: an answer at [TIER_ANSWER_MILLIS] times out the standard tier and is waited for by the others.
     */
    private fun tieredClient(server: FakeOrreryServer) = OrreryClient(
        server.baseUrl,
        device = device,
        composeReadTimeoutMillis = LONG_TIER_MILLIS,
        pickerReadTimeoutMillis = LONG_TIER_MILLIS,
        standardReadTimeoutMillis = SHORT_TIER_MILLIS,
    )

    private val panesProto = PanesListResponse.newBuilder()
        .addPanes(
            PaneProto.newBuilder()
                .setId("%3")
                .setHost("example-host")
                .setSession("example-session")
                .setWindow(1)
                .setPane(2)
                .setCwd("/home/user/project")
                .setCommand("claude")
                .setState("waiting")
                .setSummary("Example summary.")
                .setLabel("example-label")
                .setChanged(4102444800L)
                .setSeen(4102444900L)
                .setQuestion("Example question?")
                .setQuestionHash("abc123")
                .setNewestReply(4102444950L),
        )
        .addPanes(
            PaneProto.newBuilder()
                .setId("%4")
                .setHost("example-host")
                .setSession("other-session")
                .setWindow(0)
                .setPane(0)
                .setCwd("/home/user/other")
                .setCommand("zsh"),
        )
        .build()

    private fun paneWithTool(tool: String): PanesListResponse =
        PanesListResponse.newBuilder()
            .addPanes(
                PaneProto.newBuilder()
                    .setId("%3")
                    .setHost("example-host")
                    .setSession("example-session")
                    .setWindow(1)
                    .setPane(2)
                    .setCwd("/home/user/project")
                    .setCommand("claude")
                    .setState("working")
                    .setTool(tool),
            )
            .build()

    private fun assertConnectRequest(procedure: String, request: RecordedRequest) {
        assertEquals("POST", request.method)
        assertEquals(procedure, request.rawPath)
        assertEquals("application/proto", request.headers["content-type"])
        assertEquals("orrery-android", request.headers["x-orrery-client"])
    }

    /** The receipt the server answers a send of message [id] with: sent. */
    private fun sentReceipt(id: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder().setId(id).setState(ReceiptStateProto.RECEIPT_STATE_SENT).build()

    /**
     * Holds each Inbox.Send of [inbox] unanswered until the returned latch counts down, then answers it as sent. A test
     * counts the latch down in a finally, so no held answer outlives it.
     */
    private fun holdSends(inbox: FakeInbox): CountDownLatch {
        val released = CountDownLatch(1)
        inbox.answerSends { message ->
            released.await()
            sentReceipt(message.id)
        }
        return released
    }

    /**
     * Runs [call] after a read has left a keep-alive connection in the pool, so the write travels on
     * that pooled connection, the one a retry would resend on. The server reads the write and closes
     * the connection unanswered.
     */
    private fun assertDroppedWriteIsNoAnswerAndSentOnce(
        procedure: String,
        device: ClientDevice? = null,
        call: (OrreryClient) -> Unit,
    ) {
        FakeOrreryServer().use { server ->
            server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
            server.drop(procedure)
            val client = OrreryClient(server.baseUrl, device = device)
            client.panes()

            assertThrows(NoAnswerException::class.java) {
                call(client)
            }

            assertEquals(1, server.requests.count { it.rawPath == procedure })
        }
    }

    @Test
    fun panesParsesEveryField() {
        FakeOrreryServer().use { server ->
            server.respond(PANES_LIST, panesProto)

            val panes = OrreryClient(server.baseUrl).panes()

            assertEquals(
                listOf(
                    Pane(
                        id = "%3",
                        host = "example-host",
                        session = "example-session",
                        window = 1,
                        pane = 2,
                        cwd = "/home/user/project",
                        command = "claude",
                        state = "waiting",
                        summary = "Example summary.",
                        label = "example-label",
                        changed = 4102444800L,
                        seen = 4102444900L,
                        question = "Example question?",
                        questionHash = "abc123",
                        newestReply = 4102444950L,
                    ),
                    Pane(
                        id = "%4",
                        host = "example-host",
                        session = "other-session",
                        window = 0,
                        pane = 0,
                        cwd = "/home/user/other",
                        command = "zsh",
                        state = "",
                        summary = "",
                        label = "",
                        changed = 0L,
                        seen = 0L,
                        question = "",
                        questionHash = "",
                        newestReply = 0L,
                    ),
                ),
                panes,
            )
            assertConnectRequest(PANES_LIST, server.requests.single())
        }
    }

    @Test
    fun panesUnsetNewestReplyReadsZero() {
        FakeOrreryServer().use { server ->
            server.respond(
                PANES_LIST,
                PanesListResponse.newBuilder().addPanes(PaneProto.newBuilder().setId("%3").setPane(2)).build(),
            )

            val panes = OrreryClient(server.baseUrl).panes()

            assertEquals(1, panes.size)
            assertEquals("%3", panes.single().id)
            assertEquals(0L, panes.single().newestReply)
        }
    }

    @Test
    fun panesReadsLastTurnEnd() {
        FakeOrreryServer().use { server ->
            server.respond(
                PANES_LIST,
                PanesListResponse.newBuilder()
                    .addPanes(PaneProto.newBuilder().setId("%3").setLastTurnEnd(4102444970L))
                    .build(),
            )

            val panes = OrreryClient(server.baseUrl).panes()

            assertEquals(1, panes.size)
            assertEquals("%3", panes.single().id)
            assertEquals(4102444970L, panes.single().lastTurnEnd)
        }
    }

    @Test
    fun panesUnsetLastTurnEndReadsZero() {
        FakeOrreryServer().use { server ->
            server.respond(
                PANES_LIST,
                PanesListResponse.newBuilder().addPanes(PaneProto.newBuilder().setId("%3").setPane(2)).build(),
            )

            val panes = OrreryClient(server.baseUrl).panes()

            assertEquals(1, panes.size)
            assertEquals("%3", panes.single().id)
            assertEquals(0L, panes.single().lastTurnEnd)
        }
    }

    @Test
    fun trailingSlashOnBaseUrlIsIgnored() {
        FakeOrreryServer().use { server ->
            server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())

            assertEquals(emptyList<Pane>(), OrreryClient("${server.baseUrl}/").panes())
            assertEquals(PANES_LIST, server.requests.single().rawPath)
        }
    }

    @Test
    fun sendTextPostsExactMessageWithBothHeaders() {
        FakeOrreryServer().use { server ->
            FakeInbox(server)

            OrreryClient(server.baseUrl, device = device).sendText("%3", "example-host", "echo hi")

            val request = server.requests.single()
            assertConnectRequest(INBOX_SEND, request)
            assertEquals(
                SendTextRequest.newBuilder().setPane("%3").setHost("example-host").setText("echo hi").build(),
                InboxSendRequest.parseFrom(request.body).message.sendText,
            )
        }
    }

    @Test
    fun sendComposedPostsWhatSendTextPosts() {
        FakeOrreryServer().use { server ->
            FakeInbox(server)
            val client = OrreryClient(server.baseUrl, device = device)

            client.sendText("%3", "example-host", "echo hi")
            client.sendComposed("%3", "example-host", "echo hi")

            val (plain, composed) = server.requests
            assertConnectRequest(INBOX_SEND, composed)
            assertEquals(plain.rawPath, composed.rawPath)

            assertEquals(
                InboxSendRequest.parseFrom(plain.body).message.sendText,
                InboxSendRequest.parseFrom(composed.body).message.sendText,
            )
        }
    }

    @Test
    fun sendTextAnsweredAfterTheStandardTimeoutIsNoAnswer() {
        FakeOrreryServer().use { server ->
            val released = holdSends(FakeInbox(server))
            try {
                assertThrows(NoAnswerException::class.java) {
                    tieredClient(server).sendText("%3", "example-host", "echo hi")
                }
            } finally {
                released.countDown()
            }
        }
    }

    @Test
    fun panesAnsweredAfterTheStandardTimeoutTimesOut() {
        FakeOrreryServer().use { server ->
            server.respond(PANES_LIST, PanesListResponse.getDefaultInstance(), delayMillis = TIER_ANSWER_MILLIS)

            assertThrows(SocketTimeoutException::class.java) {
                tieredClient(server).panes()
            }
        }
    }

    @Test
    fun sendComposedWithNoAnswerInTimeThrowsNoAnswerAndSendsOnce() {
        FakeOrreryServer().use { server ->
            val released = holdSends(FakeInbox(server))
            try {
                val client = OrreryClient(server.baseUrl, device = device, standardReadTimeoutMillis = SHORT_TIER_MILLIS)
                assertThrows(NoAnswerException::class.java) {
                    client.sendComposed("%3", "example-host", "echo hi")
                }

                assertEquals(1, server.requests.size)
            } finally {
                released.countDown()
            }
        }
    }

    @Test
    fun sendComposedRefusedConnectionThrowsIOExceptionThatIsNotNoAnswer() {
        val server = FakeOrreryServer()
        val baseUrl = server.baseUrl
        server.close()

        val error = assertThrows(IOException::class.java) {
            OrreryClient(baseUrl, device = device).sendComposed("%3", "example-host", "echo hi")
        }

        assertFalse(error is NoAnswerException)
    }

    @Test
    fun sendComposedServerErrorThrowsCallExceptionCarryingCode() {
        FakeOrreryServer().use { server ->
            server.fail(INBOX_SEND, Code.INTERNAL_ERROR, "boom")

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl, device = device).sendComposed("%3", "example-host", "echo hi")
            }

            assertEquals(Code.INTERNAL_ERROR, error.code)
            assertEquals("boom", error.message)
        }
    }

    @Test
    fun sendKeysOmitsExpectQuestionWhenUnguarded() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptFor(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }

            val result = OrreryClient(server.baseUrl, device = device).sendKeys("%3", "example-host", listOf("Enter", "Down"), null)

            assertEquals(KeysResult.Sent, result)
            val request = server.requests.single()
            assertConnectRequest(INBOX_SEND, request)
            assertEquals(
                SendKeysRequest.newBuilder().setPane("%3").setHost("example-host").addKeys("Enter").addKeys("Down").build(),
                inbox.sent.single().sendKeys,
            )
        }
    }

    @Test
    fun sendKeysSendsExpectQuestionWhenGiven() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> receiptFor(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }

            val result = OrreryClient(server.baseUrl, device = device).sendKeys("%3", "example-host", listOf("1"), "abc123")

            assertEquals(KeysResult.Sent, result)
            assertEquals(
                SendKeysRequest.newBuilder().setPane("%3").setHost("example-host").addKeys("1").setExpectQuestion("abc123").build(),
                inbox.sent.single().sendKeys,
            )
        }
    }

    @Test
    fun sendKeysReturnsPromptChangedOnAborted() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message ->
                receiptFor(message, ReceiptStateProto.RECEIPT_STATE_FAILED, Code.ABORTED.codeName, "question refused")
            }

            val result = OrreryClient(server.baseUrl, device = device).sendKeys("%3", "example-host", listOf("1"), "stale")

            assertEquals(KeysResult.PromptChanged, result)
        }
    }

    @Test
    fun markSeenPostsReadUpToWithBothHeaders() {
        FakeOrreryServer().use { server ->
            server.respond(MARK_SEEN, MarkSeenResponse.getDefaultInstance())

            OrreryClient(server.baseUrl).markSeen("%3", "example-host", 1_700_000_500L)

            val request = server.requests.single()
            assertConnectRequest(MARK_SEEN, request)
            assertEquals(
                MarkSeenRequest.newBuilder().setPane("%3").setHost("example-host").setReadUpTo(1_700_000_500L).build(),
                MarkSeenRequest.parseFrom(request.body),
            )
        }
    }

    @Test
    fun registerPushPostsSubscriptionWithBothHeaders() {
        FakeOrreryServer().use { server ->
            server.respond(PUSH_REGISTER, RegisterResponse.getDefaultInstance())

            OrreryClient(server.baseUrl).registerPush(
                endpoint = "https://push.example.com/send/abc",
                p256dh = "example-p256dh",
                auth = "example-auth",
            )

            val request = server.requests.single()
            assertConnectRequest(PUSH_REGISTER, request)
            assertEquals(
                RegisterRequest.newBuilder()
                    .setEndpoint("https://push.example.com/send/abc")
                    .setP256Dh("example-p256dh")
                    .setAuth("example-auth")
                    .build(),
                RegisterRequest.parseFrom(request.body),
            )
        }
    }

    @Test
    fun unregisterPushDeletesEndpointWithBothHeaders() {
        FakeOrreryServer().use { server ->
            server.respond(PUSH_UNREGISTER, UnregisterResponse.getDefaultInstance())

            OrreryClient(server.baseUrl).unregisterPush("https://push.example.com/send/abc")

            val request = server.requests.single()
            assertConnectRequest(PUSH_UNREGISTER, request)
            assertEquals(
                UnregisterRequest.newBuilder().setEndpoint("https://push.example.com/send/abc").build(),
                UnregisterRequest.parseFrom(request.body),
            )
        }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsSendSendText() {
        assertDroppedWriteIsNoAnswerAndSentOnce(INBOX_SEND, device) { it.sendText("%3", "example-host", "echo hi") }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsSendComposed() {
        assertDroppedWriteIsNoAnswerAndSentOnce(INBOX_SEND, device) { it.sendComposed("%3", "example-host", "echo hi") }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsSendKeys() {
        assertDroppedWriteIsNoAnswerAndSentOnce(INBOX_SEND, device) { it.sendKeys("%3", "example-host", listOf("1"), null) }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsMarkSeen() {
        assertDroppedWriteIsNoAnswerAndSentOnce(MARK_SEEN) { it.markSeen("%3", "example-host", 1_700_000_500L) }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsRegisterPush() {
        assertDroppedWriteIsNoAnswerAndSentOnce(PUSH_REGISTER) { it.registerPush("https://push.example.com/send/abc", "p", "a") }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsUnregisterPush() {
        assertDroppedWriteIsNoAnswerAndSentOnce(PUSH_UNREGISTER) { it.unregisterPush("https://push.example.com/send/abc") }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsPropose() {
        assertDroppedWriteIsNoAnswerAndSentOnce(PICKER_PROPOSE) { it.propose("example request") }
    }

    @Test
    fun sayPostsExactMessageWithBothHeaders() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)

            OrreryClient(server.baseUrl, device = device).say("session-1", "echo hi", "prompt-1")

            val request = server.requests.single()
            assertConnectRequest(INBOX_SEND, request)
            val message = inbox.sent.single()
            assertEquals("prompt-1", message.id)
            assertEquals(
                SayRequest.newBuilder().setId("session-1").setText("echo hi").setPromptId("prompt-1").build(),
                message.say,
            )
        }
    }

    @Test
    fun sayAnswerThatOutlastsTheStandardTimeoutIsNoAnswerAsAnyInboxSendIs() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).replySends { message ->
                val receipt = MessageReceiptProto.newBuilder()
                    .setId(message.id)
                    .setState(ReceiptStateProto.RECEIPT_STATE_SENT)
                    .build()
                Reply.Message(InboxSendResponse.newBuilder().setReceipt(receipt).build(), TIER_ANSWER_MILLIS)
            }

            assertThrows(NoAnswerException::class.java) {
                tieredClient(server).say("session-1", "echo hi", "prompt-1")
            }

            assertEquals(1, server.requests.size)
        }
    }

    @Test
    fun sayResourceExhaustedSurfacesCallExceptionCarryingCode() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).replySends { Reply.Failure(Code.RESOURCE_EXHAUSTED, "request body over 1 MiB", 0L) }

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl, device = device).say("session-1", "echo hi", "prompt-1")
            }

            assertEquals(Code.RESOURCE_EXHAUSTED, error.code)
            assertEquals("request body over 1 MiB", error.message)
        }
    }

    @Test
    fun startPostsExactRequestWithBothHeadersAndReturnsTheAnsweredId() {
        FakeOrreryServer().use { server ->
            server.respond(CONTROL_START, StartResponse.newBuilder().setId(ANSWERED_ID).build())

            val id = OrreryClient(server.baseUrl).start("/home/user/project", "echo hi", SESSION_ID)

            val request = server.requests.single()
            assertConnectRequest(CONTROL_START, request)
            assertEquals(
                StartRequest.newBuilder()
                    .setDir("/home/user/project")
                    .setPrompt("echo hi")
                    .setId(SESSION_ID)
                    .build(),
                StartRequest.parseFrom(request.body),
            )
            assertEquals(ANSWERED_ID, id)
        }
    }

    @Test
    fun startOutlastsTheStandardTimeout() {
        FakeOrreryServer().use { server ->
            server.respond(
                CONTROL_START,
                StartResponse.newBuilder().setId(SESSION_ID).build(),
                delayMillis = TIER_ANSWER_MILLIS,
            )

            val id = tieredClient(server).start("/home/user/project", "echo hi", SESSION_ID)

            assertEquals(SESSION_ID, id)
            assertEquals(1, server.requests.size)
        }
    }

    @Test
    fun startServerErrorSurfacesCallExceptionCarryingCodeAndMessage() {
        FakeOrreryServer().use { server ->
            server.fail(CONTROL_START, Code.RESOURCE_EXHAUSTED, "request body over 1 MiB")

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl).start("/home/user/project", "echo hi", SESSION_ID)
            }

            assertEquals(Code.RESOURCE_EXHAUSTED, error.code)
            assertEquals("request body over 1 MiB", error.message)
        }
    }

    @Test
    fun answerPostsExactMessageWithBothHeaders() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { message -> receiptFor(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }

            OrreryClient(server.baseUrl, device = device).answer("session-1", "request-1", "allow")

            val request = server.requests.single()
            assertConnectRequest(INBOX_SEND, request)
            assertEquals(
                AnswerRequest.newBuilder().setId("session-1").setRequestId("request-1").setAnswer("allow").build(),
                InboxSendRequest.parseFrom(request.body).message.answer,
            )
        }
    }

    @Test
    fun interruptPostsExactMessageWithBothHeaders() {
        FakeOrreryServer().use { server ->
            server.respond(CONTROL_INTERRUPT, InterruptResponse.getDefaultInstance())

            OrreryClient(server.baseUrl).interrupt("session-1")

            val request = server.requests.single()
            assertConnectRequest(CONTROL_INTERRUPT, request)
            assertEquals(
                InterruptRequest.newBuilder().setId("session-1").build(),
                InterruptRequest.parseFrom(request.body),
            )
        }
    }

    @Test
    fun stopPostsExactMessageWithBothHeaders() {
        FakeOrreryServer().use { server ->
            server.respond(CONTROL_STOP, StopResponse.getDefaultInstance())

            OrreryClient(server.baseUrl).stop("session-1")

            val request = server.requests.single()
            assertConnectRequest(CONTROL_STOP, request)
            assertEquals(
                StopRequest.newBuilder().setId("session-1").build(),
                StopRequest.parseFrom(request.body),
            )
        }
    }

    @Test
    fun stopNotFoundSurfacesCallExceptionCarryingCode() {
        FakeOrreryServer().use { server ->
            server.fail(CONTROL_STOP, Code.NOT_FOUND, "no such session")

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl).stop("session-1")
            }

            assertEquals(Code.NOT_FOUND, error.code)
        }
    }

    @Test
    fun sessionSeenPostsExactMessageWithBothHeaders() {
        FakeOrreryServer().use { server ->
            server.respond(CONTROL_SEEN, SeenResponse.getDefaultInstance())

            OrreryClient(server.baseUrl).sessionSeen("session-1")

            val request = server.requests.single()
            assertConnectRequest(CONTROL_SEEN, request)
            assertEquals(
                SeenRequest.newBuilder().setId("session-1").build(),
                SeenRequest.parseFrom(request.body),
            )
        }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsSay() {
        assertDroppedWriteIsNoAnswerAndSentOnce(INBOX_SEND, device) { it.say("session-1", "echo hi", "prompt-1") }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsStart() {
        assertDroppedWriteIsNoAnswerAndSentOnce(CONTROL_START) {
            it.start("/home/user/project", "echo hi", SESSION_ID)
        }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsAnswer() {
        assertDroppedWriteIsNoAnswerAndSentOnce(INBOX_SEND, device) { it.answer("session-1", "request-1", "allow") }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsInterrupt() {
        assertDroppedWriteIsNoAnswerAndSentOnce(CONTROL_INTERRUPT) { it.interrupt("session-1") }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsStop() {
        assertDroppedWriteIsNoAnswerAndSentOnce(CONTROL_STOP) { it.stop("session-1") }
    }

    @Test
    fun writeCallsNeverRetryAfterAConnectionDropsSessionSeen() {
        assertDroppedWriteIsNoAnswerAndSentOnce(CONTROL_SEEN) { it.sessionSeen("session-1") }
    }

    @Test
    fun panesServerErrorThrowsCallExceptionCarryingCode() {
        FakeOrreryServer().use { server ->
            server.fail(PANES_LIST, Code.INTERNAL_ERROR, "boom")

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl).panes()
            }

            assertEquals(Code.INTERNAL_ERROR, error.code)
        }
    }

    @Test
    fun panesReadsToolAndCurrentToolDecodesEveryField() {
        val tool = """{"id":"example-tool-use","name":"Bash","input":"example command","start":1700000250}"""
        FakeOrreryServer().use { server ->
            server.respond(PANES_LIST, paneWithTool(tool))

            val pane = OrreryClient(server.baseUrl).panes().single()

            assertEquals(tool, pane.tool)
            assertEquals(
                PaneTool("example-tool-use", "Bash", "example command", 1700000250L),
                pane.currentTool(),
            )
        }
    }

    @Test
    fun panesWithoutToolHaveEmptyToolAndNoCurrentTool() {
        FakeOrreryServer().use { server ->
            server.respond(PANES_LIST, panesProto)

            val panes = OrreryClient(server.baseUrl).panes()

            assertEquals(listOf("", ""), panes.map { it.tool })
            assertNull(panes[0].currentTool())
            assertNull(panes[1].currentTool())
        }
    }

    @Test
    fun malformedOrNonObjectToolTextHasNoCurrentTool() {
        FakeOrreryServer().use { server ->
            server.respond(PANES_LIST, paneWithTool("{not json"))
            val malformed = OrreryClient(server.baseUrl).panes().single()
            assertEquals("{not json", malformed.tool)
            assertNull(malformed.currentTool())

            server.respond(PANES_LIST, paneWithTool("[1]"))
            val notObject = OrreryClient(server.baseUrl).panes().single()
            assertEquals("[1]", notObject.tool)
            assertNull(notObject.currentTool())
        }
    }

    @Test
    fun conversationParsesOriginAndEveryItemFieldAndAsksForFiftyItems() {
        val response = ConversationResponse.newBuilder()
            .setOrigin("Example opening prompt.")
            .addItems(ConversationItemProto.newBuilder().setKind("prompt").setTime(1700000000L).setText("Example prompt."))
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("tool")
                    .setTime(1700000200L)
                    .setTool("Bash")
                    .setInput("example command")
                    .setId("example-tool-use"),
            )
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("result")
                    .setTime(1700000210L)
                    .setText("Example output.")
                    .setId("example-tool-use"),
            )
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("result")
                    .setTime(1700000220L)
                    .setText("Example failure.")
                    .setId("example-tool-use-2")
                    .setError(true),
            )
            .build()
        FakeOrreryServer().use { server ->
            server.respond(CONVERSATION, response)

            val conversation = OrreryClient(server.baseUrl).conversation("%3", "example-host")

            assertEquals(
                Conversation(
                    origin = "Example opening prompt.",
                    items = listOf(
                        ConversationItem("prompt", 1700000000L, "Example prompt.", "", "", "", false),
                        ConversationItem("tool", 1700000200L, "", "Bash", "example command", "example-tool-use", false),
                        ConversationItem("result", 1700000210L, "Example output.", "", "", "example-tool-use", false),
                        ConversationItem("result", 1700000220L, "Example failure.", "", "", "example-tool-use-2", true),
                    ),
                ),
                conversation,
            )
            val request = server.requests.single()
            assertConnectRequest(CONVERSATION, request)
            assertEquals(
                ConversationRequest.newBuilder().setPane("%3").setHost("example-host").setLimit(50).build(),
                ConversationRequest.parseFrom(request.body),
            )
        }
    }

    @Test
    fun conversationNoticeItemsKeepTheirSortAndErrorFlag() {
        val response = ConversationResponse.newBuilder()
            .addItems(ConversationItemProto.newBuilder().setKind("notice").setTime(1700000010L).setNotice("compaction"))
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("notice")
                    .setTime(1700000020L)
                    .setText("Example task ran.")
                    .setNotice("task"),
            )
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("notice")
                    .setTime(1700000030L)
                    .setText("Example task broke.")
                    .setError(true)
                    .setNotice("task"),
            )
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("notice")
                    .setTime(1700000040L)
                    .setText("Example summary one.\nExample summary two.")
                    .setNotice("teammate"),
            )
            .addItems(ConversationItemProto.newBuilder().setKind("notice").setTime(1700000050L).setNotice("interrupted"))
            .addItems(ConversationItemProto.newBuilder().setKind("reply").setTime(1700000060L).setText("Example reply."))
            .build()
        FakeOrreryServer().use { server ->
            server.respond(CONVERSATION, response)

            val items = requireNotNull(OrreryClient(server.baseUrl).conversation("%3", "example-host")).items

            assertEquals(
                listOf(
                    ConversationItem("notice", 1700000010L, "", "", "", "", false, "compaction"),
                    ConversationItem("notice", 1700000020L, "Example task ran.", "", "", "", false, "task"),
                    ConversationItem("notice", 1700000030L, "Example task broke.", "", "", "", true, "task"),
                    ConversationItem("notice", 1700000040L, "Example summary one.\nExample summary two.", "", "", "", false, "teammate"),
                    ConversationItem("notice", 1700000050L, "", "", "", "", false, "interrupted"),
                    ConversationItem("reply", 1700000060L, "Example reply.", "", "", "", false, ""),
                ),
                items,
            )
        }
    }

    @Test
    fun conversationReadsCompactionTriggerTokensAndContext() {
        val response = ConversationResponse.newBuilder()
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("compaction")
                    .setTime(1700000070L)
                    .setText("Example summary.")
                    .setTrigger("auto")
                    .setTokens(4200L),
            )
            .setContext(ConversationContextProto.newBuilder().setTokens(61000L).setWindow(200000L))
            .build()
        FakeOrreryServer().use { server ->
            server.respond(CONVERSATION, response)

            val conversation = requireNotNull(OrreryClient(server.baseUrl).conversation("%3", "example-host"))

            assertEquals(
                listOf(ConversationItem("compaction", 1700000070L, "Example summary.", "", "", "", false, "", "auto", 4200L)),
                conversation.items,
            )
            assertEquals(ConversationContext(tokens = 61000L, window = 200000L), conversation.context)
        }
    }

    @Test
    fun conversationWithoutTriggerTokensOrContextParsesWithDefaults() {
        val response = ConversationResponse.newBuilder()
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("notice")
                    .setTime(1700000080L)
                    .setText("Example summary.")
                    .setNotice("compaction"),
            )
            .build()
        FakeOrreryServer().use { server ->
            server.respond(CONVERSATION, response)

            val conversation = requireNotNull(OrreryClient(server.baseUrl).conversation("%3", "example-host"))

            assertEquals(
                listOf(ConversationItem("notice", 1700000080L, "Example summary.", "", "", "", false, "compaction", "", 0L)),
                conversation.items,
            )
            assertNull(conversation.context)
        }
    }

    private fun conversationGoal(goal: String): String =
        FakeOrreryServer().use { server ->
            server.respond(CONVERSATION, ConversationResponse.newBuilder().setGoal(goal).build())
            requireNotNull(OrreryClient(server.baseUrl).conversation("%3", "example-host")).goal
        }

    @Test
    fun conversationReadsAPresentGoal() {
        assertEquals("Example goal text.", conversationGoal("Example goal text."))
    }

    @Test
    fun conversationEmptyGoalIsNone() {
        assertEquals("", conversationGoal(""))
    }

    private fun conversationWaiting(vararg rows: WaitingMessage): List<WaitingItem> =
        FakeOrreryServer().use { server ->
            server.respond(CONVERSATION, ConversationResponse.newBuilder().addAllWaiting(rows.toList()).build())
            requireNotNull(OrreryClient(server.baseUrl).conversation("%3", "example-host")).waiting
        }

    @Test
    fun conversationReadsPresentWaitingRowsInOrder() {
        val waiting = conversationWaiting(
            WaitingMessage.newBuilder().setText("Example queued message.").setTime(1700000250L).setCanceled(false).build(),
            WaitingMessage.newBuilder().setText("Example cleared message.").setTime(1700000260L).setCanceled(true).build(),
        )

        assertEquals(
            listOf(
                WaitingItem("Example queued message.", 1700000250L, false),
                WaitingItem("Example cleared message.", 1700000260L, true),
            ),
            waiting,
        )
    }

    @Test
    fun conversationWithoutWaitingRowsHasNoWaitingRows() {
        assertEquals(emptyList<WaitingItem>(), conversationWaiting())
    }

    @Test
    fun waitingRowWithoutCanceledParsesAsNotCanceled() {
        val waiting = conversationWaiting(
            WaitingMessage.newBuilder().setText("Example queued message.").setTime(1700000250L).build(),
        )

        assertEquals(listOf(WaitingItem("Example queued message.", 1700000250L, false)), waiting)
    }

    @Test
    fun waitingRowWithoutTimeParsesAsTimeZero() {
        val waiting = conversationWaiting(
            WaitingMessage.newBuilder().setText("Example queued message.").setCanceled(true).build(),
        )

        assertEquals(listOf(WaitingItem("Example queued message.", 0L, true)), waiting)
    }

    @Test
    fun conversationItemWithoutNoticeParsesWithEmptyNotice() {
        val response = ConversationResponse.newBuilder()
            .addItems(ConversationItemProto.newBuilder().setKind("reply").setTime(1).setText("Example reply."))
            .build()
        FakeOrreryServer().use { server ->
            server.respond(CONVERSATION, response)

            val item = requireNotNull(OrreryClient(server.baseUrl).conversation("%3", "example-host")).items.single()

            assertEquals("", item.notice)
        }
    }

    @Test
    fun conversationNotFoundReturnsNull() {
        FakeOrreryServer().use { server ->
            server.fail(CONVERSATION, Code.NOT_FOUND)

            assertNull(OrreryClient(server.baseUrl).conversation("%3", "example-host"))
        }
    }

    @Test
    fun conversationServerErrorThrowsCallExceptionCarryingCode() {
        FakeOrreryServer().use { server ->
            server.fail(CONVERSATION, Code.INTERNAL_ERROR, "boom")

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl).conversation("%3", "example-host")
            }

            assertEquals(Code.INTERNAL_ERROR, error.code)
        }
    }

    @Test
    fun hostParsesStatsWithAndWithoutPercent() {
        val response = HostStatusResponse.newBuilder()
            .setHost("example-host")
            .addStats(HostStatProto.newBuilder().setLabel("example-cpu").setValue("12%").setPercent(12.0).setLevel("ok"))
            .addStats(HostStatProto.newBuilder().setLabel("example-disk").setValue("example-value").setLevel("warn"))
            .build()
        FakeOrreryServer().use { server ->
            server.respond(HOST_STATUS, response)

            val status = OrreryClient(server.baseUrl).host()

            assertEquals(
                HostStatus(
                    host = "example-host",
                    stats = listOf(
                        HostStat("example-cpu", "12%", 12.0, "ok"),
                        HostStat("example-disk", "example-value", null, "warn"),
                    ),
                ),
                status,
            )
            assertConnectRequest(HOST_STATUS, server.requests.single())
        }
    }

    @Test
    fun hostNotFoundReturnsNull() {
        FakeOrreryServer().use { server ->
            server.fail(HOST_STATUS, Code.NOT_FOUND)

            assertNull(OrreryClient(server.baseUrl).host())
        }
    }

    @Test
    fun hostUnavailableThrowsCallExceptionCarryingCodeAndMessage() {
        FakeOrreryServer().use { server ->
            server.fail(HOST_STATUS, Code.UNAVAILABLE, "bad status")

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl).host()
            }

            assertEquals(Code.UNAVAILABLE, error.code)
            assertEquals("bad status", error.message)
        }
    }

    @Test
    fun proposePostsExactTextWithBothHeadersAndParsesEveryProposalField() {
        val response = ProposeResponse.newBuilder()
            .addProposals(StartProposalProto.newBuilder().setHost("example-remote").setDir("/home/user/project"))
            .addProposals(StartProposalProto.newBuilder().setHost("example-controller").setDir("/home/user/other"))
            .build()
        FakeOrreryServer().use { server ->
            server.respond(PICKER_PROPOSE, response)

            val proposals = OrreryClient(server.baseUrl).propose("example request")

            assertEquals(
                listOf(
                    StartProposal("example-remote", "/home/user/project"),
                    StartProposal("example-controller", "/home/user/other"),
                ),
                proposals,
            )
            val request = server.requests.single()
            assertConnectRequest(PICKER_PROPOSE, request)
            assertEquals(
                ProposeRequest.newBuilder().setText("example request").build(),
                ProposeRequest.parseFrom(request.body),
            )
        }
    }

    @Test
    fun proposeOutlastsTheStandardTimeout() {
        FakeOrreryServer().use { server ->
            server.respond(PICKER_PROPOSE, ProposeResponse.getDefaultInstance(), delayMillis = TIER_ANSWER_MILLIS)

            assertEquals(emptyList<StartProposal>(), tieredClient(server).propose("example request"))
        }
    }

    @Test
    fun theTiersDefaultToTenTwentyFiveAndNinetySeconds() {
        // The tier tests above run on scaled timeouts; these are the ones the app uses. An answer at 11 s times out a
        // standard call and is waited for by the compose (send, say, start) and picker (propose) calls.
        assertEquals(
            mapOf("standard" to 10_000, "compose" to 25_000, "picker" to 90_000, "stream" to 10_000),
            OrreryClient("http://127.0.0.1:1").readTimeoutsMillis,
        )
    }

    @Test
    fun proposeServerErrorThrowsCallExceptionCarryingReason() {
        FakeOrreryServer().use { server ->
            server.fail(PICKER_PROPOSE, Code.UNAVAILABLE, "model failed: example reason")

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl).propose("example request")
            }

            assertEquals(Code.UNAVAILABLE, error.code)
            assertEquals("model failed: example reason", error.message)
        }
    }

    @Test
    fun pickerErrorWithEmptyMessageFallsBackToCodeName() {
        FakeOrreryServer().use { server ->
            server.fail(PICKER_PROPOSE, Code.NOT_FOUND)

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl).propose("example request")
            }

            assertEquals(Code.NOT_FOUND, error.code)
            assertEquals("not_found", error.message)
        }
    }

    /**
     * A saved address the client cannot use must not crash its construction. Every call on it raises
     * an IOException, so the screens' IOException handling applies.
     */
    private fun assertUnusableAddressConstructsAndEveryCallRaisesIOException(address: String) {
        val client = OrreryClient(address, device = device)

        assertThrows(IOException::class.java) { client.panes() }
        assertThrows(IOException::class.java) { client.sendText("%3", "example-host", "example") }
    }

    @Test
    fun ftpSchemeConstructsAndEveryCallRaisesIOException() {
        assertUnusableAddressConstructsAndEveryCallRaisesIOException("ftp://example")
    }

    @Test
    fun schemeLessAddressConstructsAndEveryCallRaisesIOException() {
        assertUnusableAddressConstructsAndEveryCallRaisesIOException("host.example:8490")
    }

    @Test
    fun notAUrlConstructsAndEveryCallRaisesIOException() {
        assertUnusableAddressConstructsAndEveryCallRaisesIOException("not a url")
    }

    @Test
    fun nonNumericPortConstructsAndEveryCallRaisesIOException() {
        assertUnusableAddressConstructsAndEveryCallRaisesIOException("http://example-host:abc")
    }

    @Test
    fun spaceInHostConstructsAndEveryCallRaisesIOException() {
        assertUnusableAddressConstructsAndEveryCallRaisesIOException("https://example host:8490")
    }

    private companion object {
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val CONVERSATION = "/orrery.v1.Panes/Conversation"
        const val INBOX_SEND = "/orrery.v1.Inbox/Send"
        const val MARK_SEEN = "/orrery.v1.Panes/MarkSeen"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val PUSH_REGISTER = "/orrery.v1.Push/Register"
        const val PUSH_UNREGISTER = "/orrery.v1.Push/Unregister"
        const val PICKER_PROPOSE = "/orrery.v1.Picker/Propose"
        const val CONTROL_START = "/orrery.v1.Control/Start"
        const val SESSION_ID = "0123456789abcdef0123456789abcdef"
        const val ANSWERED_ID = "fedcba9876543210fedcba9876543210"
        const val CONTROL_INTERRUPT = "/orrery.v1.Control/Interrupt"
        const val CONTROL_STOP = "/orrery.v1.Control/Stop"
        const val CONTROL_SEEN = "/orrery.v1.Control/Seen"
    }
}
