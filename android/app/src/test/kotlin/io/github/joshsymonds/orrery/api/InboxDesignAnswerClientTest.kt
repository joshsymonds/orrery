package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignLogLine
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignQuestion
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStage
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsAnswerRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsSayRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import java.io.IOException
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

private const val INBOX_SEND = "/orrery.v1.Inbox/Send"
private const val DESIGNS_GET = "/orrery.v1.Designs/Get"

private const val DESIGN = "example-owner/example-design"
private const val QUESTION = 3L
private const val WORDS = "what does the office do today?"
private const val PLACE = "phone"
private const val SAID = "said"

/** The refusal codes an answer or a say is refused with, as a failed receipt names them. */
private val REFUSAL_CODES = listOf(Code.FAILED_PRECONDITION, Code.INVALID_ARGUMENT, Code.PERMISSION_DENIED, Code.NOT_FOUND)

private val device: ClientDevice = object : ClientDevice {
    override val id = "example-device"
    override val name = "example phone"
    override fun nextDeviceSeq(): Long = 1L
}

private fun receipt(id: String, state: ReceiptStateProto, code: String = "", reason: String = ""): MessageReceiptProto =
    MessageReceiptProto.newBuilder().setId(id).setState(state).setCode(code).setReason(reason).build()

/** Answers each Inbox.Send as delivered, so its final receipt is in hand when the send returns. */
private fun FakeInbox.answerSendsDelivered() {
    answerSends { message -> receipt(message.id, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }
}

/** Answers each Inbox.Send as failed with [code] and [reason], as a failed message's receipt names them. */
private fun FakeInbox.answerSendsFailed(code: Code, reason: String) {
    answerSends { message -> receipt(message.id, ReceiptStateProto.RECEIPT_STATE_FAILED, code.codeName, reason) }
}

/** Serves Designs.Get with [design]'s stage and log, which is the read an answer or a say is read back with. */
private fun serveDesignRead(server: FakeOrreryServer, stage: DesignStage, log: List<DesignLogLine> = emptyList()) {
    server.respond(
        DESIGNS_GET,
        DesignsGetResponse.newBuilder()
            .setDesign(Design.newBuilder().setId(DESIGN))
            .setStage(stage)
            .addAllLog(log)
            .build(),
    )
}

private fun saidLine(seq: Long, ids: List<String>, words: String, place: String = PLACE): DesignLogLine =
    DesignLogLine.newBuilder()
        .setSeq(seq)
        .setWhat(SAID)
        .addAllIds(ids)
        .setWords(words)
        .setPlace(place)
        .build()

class InboxDesignAnswerClientTest {
    private val answeredStage: DesignStage = DesignStage.newBuilder()
        .addQuestions(DesignQuestion.newBuilder().setId(QUESTION).setAnswer("Option A").setAccepted(true))
        .build()

    @Test
    fun anAnswerIsOneInboxSendCarryingItsDesignAnswerAndNoDesignsAnswerCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSendsDelivered()
            serveDesignRead(server, answeredStage)

            OrreryClient(server.baseUrl, device = device).answerDesignQuestion(DESIGN, QUESTION, "", accept = true, place = PLACE)

            assertEquals(listOf(INBOX_SEND, DESIGNS_GET), server.requests.map { it.rawPath })
            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.DESIGN_ANSWER, sent.bodyCase)
            assertEquals(
                DesignsAnswerRequest.newBuilder()
                    .setDesign(DESIGN)
                    .setQuestion(QUESTION)
                    .setAnswer("")
                    .setAccept(true)
                    .setPlace(PLACE)
                    .build(),
                sent.designAnswer,
            )
        }
    }

    @Test
    fun aDeliveredAnswerIsDoneWithTheQuestionAsTheStageHoldsItAfterTheAnswer() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSendsDelivered()
            serveDesignRead(server, answeredStage)

            val result = OrreryClient(server.baseUrl, device = device).answerDesignQuestion(DESIGN, QUESTION, "", accept = true)

            assertEquals(
                DesignAnswerResult.Done(
                    DesignQuestionRow(design = DESIGN, id = QUESTION, answer = "Option A", accepted = true),
                ),
                result,
            )
        }
    }

    @Test
    fun aFailedAnswerWithARefusalCodeIsRefusedWithTheReceiptsReason() {
        for (code in REFUSAL_CODES) {
            FakeOrreryServer().use { server ->
                FakeInbox(server).answerSendsFailed(code, "example refusal ${code.name}")

                val result = OrreryClient(server.baseUrl, device = device).answerDesignQuestion(DESIGN, QUESTION, "", accept = true)

                assertEquals(DesignAnswerResult.Refused("example refusal ${code.name}"), result)
                assertEquals(listOf(INBOX_SEND), server.requests.map { it.rawPath })
            }
        }
    }

    @Test
    fun anAnswerWithNoAnswerThrowsNoAnswerExceptionAndReadsNothingBack() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND)

            assertThrows(NoAnswerException::class.java) {
                OrreryClient(server.baseUrl, device = device).answerDesignQuestion(DESIGN, QUESTION, "", accept = true)
            }

            assertEquals(listOf(INBOX_SEND), server.requests.map { it.rawPath })
        }
    }

    @Test
    fun aSayIsOneInboxSendCarryingItsDesignSayAndNoDesignsSayCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSendsDelivered()
            serveDesignRead(server, DesignStage.getDefaultInstance(), listOf(saidLine(4L, listOf("Q$QUESTION"), WORDS)))

            OrreryClient(server.baseUrl, device = device).sayInDesignQuestion(DESIGN, QUESTION, WORDS, PLACE)

            assertEquals(listOf(INBOX_SEND, DESIGNS_GET), server.requests.map { it.rawPath })
            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.DESIGN_SAY, sent.bodyCase)
            assertEquals(
                DesignsSayRequest.newBuilder().setDesign(DESIGN).setQuestion(QUESTION).setWords(WORDS).setPlace(PLACE).build(),
                sent.designSay,
            )
        }
    }

    @Test
    fun aDeliveredSayIsDoneWithTheNewestSaidLineOfTheQuestionWithTheSameWordsAndPlaceReadBack() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSendsDelivered()
            val log = listOf(
                saidLine(4L, listOf("Q$QUESTION"), WORDS),
                saidLine(5L, listOf("Q$QUESTION"), "example other words"),
                saidLine(6L, listOf("Q${QUESTION + 1}"), WORDS),
                saidLine(7L, listOf("Q$QUESTION"), WORDS),
            )
            serveDesignRead(server, DesignStage.getDefaultInstance(), log)

            val result = OrreryClient(server.baseUrl, device = device).sayInDesignQuestion(DESIGN, QUESTION, WORDS, PLACE)

            assertEquals(
                DesignSayResult.Done(DesignLogRow(seq = 7L, what = SAID, ids = listOf("Q$QUESTION"), words = WORDS, place = PLACE)),
                result,
            )
        }
    }

    @Test
    fun aDeliveredSayWhoseLineIsNotInTheReadBackThrows() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSendsDelivered()
            serveDesignRead(server, DesignStage.getDefaultInstance(), listOf(saidLine(4L, listOf("Q$QUESTION"), "example other words")))

            assertThrows(IOException::class.java) {
                OrreryClient(server.baseUrl, device = device).sayInDesignQuestion(DESIGN, QUESTION, WORDS, PLACE)
            }
        }
    }

    @Test
    fun aFailedSayWithARefusalCodeIsRefusedWithTheReceiptsReason() {
        for (code in REFUSAL_CODES) {
            FakeOrreryServer().use { server ->
                FakeInbox(server).answerSendsFailed(code, "Q$QUESTION is settled")

                val result = OrreryClient(server.baseUrl, device = device).sayInDesignQuestion(DESIGN, QUESTION, WORDS, PLACE)

                assertEquals(DesignSayResult.Refused("Q$QUESTION is settled"), result)
                assertEquals(listOf(INBOX_SEND), server.requests.map { it.rawPath })
            }
        }
    }

    @Test
    fun aFailedSayWithAnotherCodeThrowsItsCode() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSendsFailed(Code.UNAVAILABLE, "unavailable")

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl, device = device).sayInDesignQuestion(DESIGN, QUESTION, WORDS, PLACE)
            }

            assertEquals(Code.UNAVAILABLE, error.code)
        }
    }

    @Test
    fun aSayWithNoAnswerThrowsNoAnswerExceptionAndReadsNothingBack() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND)

            assertThrows(NoAnswerException::class.java) {
                OrreryClient(server.baseUrl, device = device).sayInDesignQuestion(DESIGN, QUESTION, WORDS, PLACE)
            }

            assertEquals(listOf(INBOX_SEND), server.requests.map { it.rawPath })
        }
    }
}
